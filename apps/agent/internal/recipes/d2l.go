package recipes

// Recipe: watch D2L courses for deadlines and tell Hanz about new or changed ones.
//
// Runs as a scheduler script job (deploy/scripts/d2l-deadlines wraps it).
// Deterministic: no model. Reads courses/room/windows from the settings table,
// resolves them to org units via the enrollments API, pulls every dated item
// from a set of endpoints through the sidecar's logged-in fetch, stores them in
// the shared SQLite, diffs against last run, and posts changes to Matrix.
//
//	d2l-deadlines            # poll, post new/changed/due-soon, sync the calendar
//	d2l-deadlines --dry-run  # print what would be posted, change nothing

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// D2LBase is the D2L host every API path is fetched from (through the sidecar).
const D2LBase = "https://learn.uwaterloo.ca"

const d2lActor = "recipe:d2l-deadlines"

// ReportedError is an error the recipe already printed (as the TS main's catch did);
// the caller should exit 1 without printing it again.
type ReportedError struct{ Err error }

func (e *ReportedError) Error() string { return e.Err.Error() }
func (e *ReportedError) Unwrap() error { return e.Err }

// RunD2L is `d2l-deadlines [--dry-run]`. A failure is printed as
// "d2l-deadlines failed: ..." and returned as a *ReportedError.
func RunD2L(args []string) error {
	return runD2L(DefaultEnv(), args)
}

func runD2L(env *Env, args []string) error {
	if err := (&d2l{env: env, dry: hasFlag(args, "--dry-run")}).main(); err != nil {
		env.errorf("d2l-deadlines failed: %s", err.Error())
		return &ReportedError{err}
	}
	return nil
}

type d2lSite struct{ course, url string }

type d2lConfig struct {
	courses      []string // name prefixes, e.g. "ECON 371", "STAT 231"
	sites        []d2lSite
	syncCalendar bool
	room         string
	remindHours  float64
}

// Item is one dated thing in a course.
type Item struct {
	Course string
	Ou     int64
	Kind   string // dropbox | quiz | content | calendar | site
	Key    string // stable id within course+kind
	Title  string
	Due    string // ISO
	URL    string
}

type d2l struct {
	env   *Env
	dry   bool
	db    *sql.DB
	close func()
}

// ---- config + io -------------------------------------------------------------

var httpURLRe = regexp.MustCompile(`^https?://`)

func (r *d2l) loadConfig() (d2lConfig, error) {
	_, s, closeFn, err := r.env.openState()
	if err != nil {
		return d2lConfig{}, err
	}
	defer closeFn()
	courses := s.Strings("d2l.courses")
	room := s.String("school.room")
	if room == "" {
		room = s.String("notify.room")
	}
	var sites []d2lSite
	for _, e := range s.Strings("courses.sites") {
		p := strings.Split(e, "|")
		if len(p) == 2 && httpURLRe.MatchString(jsTrim(p[1])) {
			sites = append(sites, d2lSite{jsTrim(p[0]), jsTrim(p[1])})
		}
	}
	if (len(courses) == 0 && len(sites) == 0) || room == "" {
		return d2lConfig{}, errors.New("set d2l.courses or courses.sites, and notify.room (neo: settings set ...)")
	}
	return d2lConfig{courses, sites, s.Bool("deadlines.sync_calendar"), room, s.Number("d2l.remind_hours")}, nil
}

// fetchAsHanz fetches a D2L path through the sidecar's logged-in browser.
func (r *d2l) fetchAsHanz(path string) (int, string, error) {
	body := marshal(ordered{{"url", D2LBase + path}})
	req, err := http.NewRequest("POST", r.env.SidecarURL+"/fetch", strings.NewReader(string(body)))
	if err != nil {
		return 0, "", errors.New(fetchFailed)
	}
	req.Header.Set("content-type", "application/json")
	_, raw, err := r.env.do(req, 0)
	if err != nil {
		return 0, "", err
	}
	var d struct {
		Status *float64 `json:"status"`
		Text   *string  `json:"text"`
		Error  any      `json:"error"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return 0, "", err
	}
	if truthy(d.Error) {
		return 0, "", errors.New(strOr(d.Error, ""))
	}
	status, text := 0, ""
	if d.Status != nil {
		status = int(*d.Status)
	}
	if d.Text != nil {
		text = *d.Text
	}
	return status, text, nil
}

var sessionExpiredRe = regexp.MustCompile(`session expired`)

func (r *d2l) json(path string) (any, error) {
	status, text, err := r.fetchAsHanz(path)
	if err != nil {
		return nil, err
	}
	if status == 401 || status == 403 {
		return nil, fmt.Errorf("D2L session expired (HTTP %d) — log in again via chrome://inspect", status)
	}
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		return nil, fmt.Errorf("non-JSON from %s (HTTP %d): %s", path, status, tasks.SliceUTF16(text, 80))
	}
	return v, nil
}

var notDueRe = regexp.MustCompile(`(?i)\b(exam|midterm|final|test|lecture|tutorial)\b`)

// syncCalendar mirrors upcoming deadlines into Google Calendar through the daemon
// (idempotent by neoKey). Notes worth telling Hanz are appended to notes.
func (r *d2l) syncCalendar(items []Item, notes *[]string) string {
	counts := map[string]int{}
	var adopted, duplicates []string
	for _, it := range items {
		if r.dry {
			r.env.logf("[dry-run] would sync to calendar: %s — %s @ %s", it.Course, it.Title, it.Due)
			continue
		}
		// An exam is not "due"; everything else is.
		summary := it.Course + ": " + it.Title + " due"
		if notDueRe.MatchString(it.Title) {
			summary = it.Course + ": " + it.Title
		}
		from := "D2L"
		if it.Kind == "site" {
			from = "the course website"
		}
		start, _ := jsDate(it.Due)
		neoKey := fmt.Sprintf("deadline:%s:%s:%s", it.Course, it.Kind, it.Key)
		res, err := r.env.daemonAPI(d2lActor, "POST", "/calendar/events", ordered{
			{"summary", summary},
			{"start", it.Due},
			{"end", isoString(start.Add(15 * time.Minute))},
			{"description", fmt.Sprintf("%s\n\n(added by neo from %s)", it.URL, from)},
			{"reminderMinutes", []int{1440, 120}},
			{"neoKey", neoKey},
		})
		if err != nil {
			counts["failed"]++
			r.env.errorf("calendar sync failed for %s %s: %s", it.Course, it.Title, err.Error())
			continue
		}
		data := obj(res)
		action := "unchanged"
		if a := data["action"]; a != nil {
			action = settings.JSString(a)
		}
		counts[action]++
		previous, hasPrev := data["previous"]
		if action == "adopted" {
			adopted = append(adopted, fmt.Sprintf("%s — %s: your entry moved from %s to %s", it.Course, it.Title, jsString(previous, hasPrev), fmtDateTimeJS(it.Due)))
		}
		if action == "duplicate" {
			dupID, hasDup := data["duplicateId"]
			first, err := r.firstReportOfDuplicate(neoKey, jsString(dupID, hasDup))
			if err != nil {
				counts["failed"]++
				r.env.errorf("calendar sync failed for %s %s: %s", it.Course, it.Title, err.Error())
				continue
			}
			if first {
				duplicates = append(duplicates, fmt.Sprintf("%s — %s: yours at %s, the real one is %s", it.Course, it.Title, jsString(previous, hasPrev), fmtDateTimeJS(it.Due)))
			}
		}
	}
	bullets := func(xs []string) string {
		out := make([]string, len(xs))
		for i, x := range xs {
			out[i] = "• " + x
		}
		return strings.Join(out, "\n")
	}
	if len(duplicates) > 0 {
		*notes = append(*notes, "👯 You have your own calendar entries for these as well, at different times, so reminders fire twice. Say the word and neo will delete yours:\n"+bullets(duplicates))
	}
	if len(adopted) > 0 {
		*notes = append(*notes, "🗓️ These were already on your calendar at a different time, so neo took them over and corrected them:\n"+bullets(adopted))
	}
	failed := ""
	if counts["failed"] > 0 {
		failed = fmt.Sprintf(", %d failed", counts["failed"])
	}
	return fmt.Sprintf("calendar: %d created, %d updated, %d adopted, %d duplicated, %d unchanged%s",
		counts["created"], counts["updated"], counts["adopted"], counts["duplicate"], counts["unchanged"], failed)
}

// relogin asks the daemon to re-login a host (it holds the credentials); returns when
// the login attempt finished.
func (r *d2l) relogin(host string) error {
	res, err := r.env.daemonAPI(d2lActor, "POST", "/sites/login", ordered{{"host", host}})
	if err != nil {
		return err
	}
	data := obj(res)
	if !truthy(data["ok"]) {
		return fmt.Errorf("re-login failed: %s", strOr(data["message"], "unknown"))
	}
	return nil
}

// unsyncCalendar removes calendar events for retired deadlines (by neoKey).
func (r *d2l) unsyncCalendar(items []Item) string {
	removed := 0
	for _, it := range items {
		if r.dry {
			r.env.logf("[dry-run] would remove from calendar: %s — %s", it.Course, it.Title)
			continue
		}
		key := fmt.Sprintf("deadline:%s:%s:%s", it.Course, it.Kind, it.Key)
		if _, err := r.env.daemonAPI(d2lActor, "DELETE", "/calendar/events?neoKey="+encodeURIComponent(key), nil); err != nil {
			r.env.errorf("calendar unsync failed for %s: %s", it.Title, err.Error())
			continue
		}
		removed++
	}
	return fmt.Sprintf("calendar: %d removed", removed)
}

// ---- D2L sources --------------------------------------------------------------
// Each source lists (kind, path, extractor). Extractors are defensive: D2L
// varies by version and by what a course actually uses.

// d2lISO is a D2L date as an ISO string; "" when absent or unparseable.
func d2lISO(v any) string {
	s, ok := v.(string)
	if !ok || s == "" {
		return ""
	}
	t, ok := jsDate(s)
	if !ok {
		return ""
	}
	return isoString(t)
}

func firstISO(vals ...any) string {
	for _, v := range vals {
		if s := d2lISO(v); s != "" {
			return s
		}
	}
	return ""
}

type d2lSource struct {
	kind    string
	path    func(r *d2l, ou int64) string
	extract func(ou int64, course string, data any) []Item
}

var (
	entityRe     = regexp.MustCompile(`(?i)Quizzing|Dropbox`)
	deadlineish  = regexp.MustCompile(`(?i)\b(due|deadline|exam|midterm|final|test|quiz|assignment|project|lab|submission|hand[- ]?in)\b`)
	d2lShortName = regexp.MustCompile(`\s+-\s+.*$`)
)

func idStr(v any) string {
	if v == nil {
		return "undefined"
	}
	return strOr(v, "")
}

var d2lSources = []d2lSource{
	{
		kind: "dropbox",
		path: func(r *d2l, ou int64) string {
			return fmt.Sprintf("/d2l/api/le/%s/%d/dropbox/folders/", r.env.D2LLE, ou)
		},
		extract: func(ou int64, course string, data any) []Item {
			var out []Item
			for _, x := range arr(data) {
				f := obj(x)
				if due := d2lISO(f["DueDate"]); due != "" {
					out = append(out, Item{course, ou, "dropbox", idStr(f["Id"]), strOr(f["Name"], "assignment"), due,
						fmt.Sprintf("%s/d2l/lms/dropbox/user/folder_submit_files.d2l?ou=%d&db=%s", D2LBase, ou, idStr(f["Id"]))})
				}
			}
			return out
		},
	},
	{
		kind: "quiz",
		path: func(r *d2l, ou int64) string { return fmt.Sprintf("/d2l/api/le/%s/%d/quizzes/", r.env.D2LLE, ou) },
		extract: func(ou int64, course string, data any) []Item {
			list, ok := data.([]any)
			if !ok {
				list = arr(get(data, "Objects"))
			}
			var out []Item
			for _, x := range list {
				q := obj(x)
				if due := firstISO(q["DueDate"], q["EndDate"]); due != "" {
					id := idStr(coalesce(q["QuizId"], q["Id"]))
					out = append(out, Item{course, ou, "quiz", id, strOr(q["Name"], "quiz"), due,
						fmt.Sprintf("%s/d2l/lms/quizzing/user/quiz_summary.d2l?ou=%d&qi=%s", D2LBase, ou, id)})
				}
			}
			return out
		},
	},
	{
		kind: "content",
		path: func(r *d2l, ou int64) string { return fmt.Sprintf("/d2l/api/le/%s/%d/content/toc", r.env.D2LLE, ou) },
		extract: func(ou int64, course string, data any) []Item {
			var out []Item
			var walk func(node any)
			walk = func(node any) {
				n := obj(node)
				if n == nil {
					return
				}
				for _, x := range arr(n["Topics"]) {
					t := obj(x)
					if due := firstISO(t["DueDate"], t["EndDate"]); due != "" {
						id := idStr(coalesce(t["TopicId"], t["Id"]))
						out = append(out, Item{course, ou, "content", id, strOr(t["Title"], "content"), due,
							fmt.Sprintf("%s/d2l/le/content/%d/viewContent/%s/View", D2LBase, ou, id)})
					}
				}
				for _, x := range arr(n["Modules"]) {
					m := obj(x)
					if due := firstISO(m["DueDate"], m["EndDate"]); due != "" {
						out = append(out, Item{course, ou, "content", "m" + idStr(coalesce(m["ModuleId"], m["Id"])), strOr(m["Title"], "module"), due,
							fmt.Sprintf("%s/d2l/le/content/%d/Home", D2LBase, ou)})
					}
					walk(m)
				}
			}
			walk(data)
			return out
		},
	},
	{
		kind: "calendar",
		// Date-range endpoint (the /upcoming/ one is a 404 on this D2L). Keep events
		// that are tied to a quiz/assignment/etc., or whose title reads like a
		// deadline; skip the institutional academic calendar (drop dates, holidays).
		path: func(r *d2l, ou int64) string {
			now := r.env.Now()
			from := isoString(now.Add(-24 * time.Hour))
			to := isoString(now.Add(150 * 24 * time.Hour))
			return fmt.Sprintf("/d2l/api/le/%s/%d/calendar/events/?startDateTime=%s&endDateTime=%s", r.env.D2LLE, ou, encodeURIComponent(from), encodeURIComponent(to))
		},
		extract: func(ou int64, course string, data any) []Item {
			var out []Item
			for _, x := range arr(data) {
				e := obj(x)
				title := jsTrim(strOr(e["Title"], ""))
				entity := strOr(get(e, "AssociatedEntity", "AssociatedEntityType"), "")
				// Quizzes and assignments have their own sources with real due dates; their
				// calendar entries include "opens"/"closes" events that are not deadlines.
				if entityRe.MatchString(entity) {
					continue
				}
				linked := truthy(e["IsAssociatedWithEntity"]) || entity != ""
				if !linked && !deadlineish.MatchString(title) {
					continue
				}
				due := firstISO(e["EndDateTime"], e["StartDateTime"], e["EndDay"], e["StartDay"])
				if due == "" {
					continue
				}
				if title == "" {
					title = "event"
				}
				out = append(out, Item{course, ou, "calendar", idStr(e["CalendarEventId"]), title, due,
					fmt.Sprintf("%s/d2l/le/calendar/%d/event/%s/detailsview", D2LBase, ou, idStr(e["CalendarEventId"]))})
			}
			return out
		},
	},
}

// ---- store ---------------------------------------------------------------------

func (r *d2l) openStore() error {
	var err error
	if r.db, _, r.close, err = r.env.openState(); err != nil {
		return err
	}
	for _, ddl := range []string{DeadlinesDDL, ReportedDDL} {
		if _, err := r.db.Exec(ddl); err != nil {
			return err
		}
	}
	return nil
}

// firstReportOfDuplicate is true the first time this pairing is seen, so later polls
// stay quiet about it.
func (r *d2l) firstReportOfDuplicate(neoKey, duplicateID string) (bool, error) {
	res, err := r.db.Exec("insert or ignore into reported_duplicates (neo_key, duplicate_id) values (?, ?)", neoKey, duplicateID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

type deadlineRow struct {
	Item
	id int64
}

func (r *d2l) items(query string, args ...any) ([]deadlineRow, error) {
	rows, err := r.db.Query("select id, course, ou, kind, key, title, due, url from deadlines where "+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []deadlineRow
	for rows.Next() {
		var d deadlineRow
		var url sql.NullString
		if err := rows.Scan(&d.id, &d.Course, &d.Ou, &d.Kind, &d.Key, &d.Title, &d.Due, &url); err != nil {
			return nil, err
		}
		d.URL = url.String
		out = append(out, d)
	}
	return out, rows.Err()
}

// retireMissing retires items no longer on a page that loaded fine (a tentative row
// commented out again): retired, not deleted, they come back with their history if
// the page changes.
func (r *d2l) retireMissing(course, kind string, liveKeys []string) ([]Item, error) {
	rows, err := r.items("course = ? and kind = ? and retired_at is null", course, kind)
	if err != nil {
		return nil, err
	}
	live := map[string]bool{}
	for _, k := range liveKeys {
		live[k] = true
	}
	var gone []Item
	for _, row := range rows {
		if live[row.Key] {
			continue
		}
		if _, err := r.db.Exec("update deadlines set retired_at = strftime('%Y-%m-%dT%H:%M:%fZ','now') where id = ?", row.id); err != nil {
			return nil, err
		}
		gone = append(gone, row.Item)
	}
	return gone, nil
}

// upsert records it and says whether it is "new", "changed" (due moved) or "same".
func (r *d2l) upsert(it Item) (string, error) {
	var id int64
	var due string
	err := r.db.QueryRow("select id, due, title from deadlines where course=? and kind=? and key=?", it.Course, it.Kind, it.Key).Scan(&id, &due, new(string))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	found := err == nil
	if _, err := r.db.Exec("update deadlines set retired_at = null where course=? and kind=? and key=? and retired_at is not null", it.Course, it.Kind, it.Key); err != nil {
		return "", err
	}
	if !found {
		_, err := r.db.Exec("insert into deadlines (course,ou,kind,key,title,due,url) values (?,?,?,?,?,?,?)", it.Course, it.Ou, it.Kind, it.Key, it.Title, it.Due, it.URL)
		return "new", err
	}
	if _, err := r.db.Exec("update deadlines set title=?, due=?, url=?, last_seen=strftime('%Y-%m-%dT%H:%M:%fZ','now'), reminded_at=case when due<>? then null else reminded_at end where id=?",
		it.Title, it.Due, it.URL, it.Due, id); err != nil {
		return "", err
	}
	if due != it.Due {
		return "changed", nil
	}
	return "same", nil
}

func (r *d2l) dueSoon(hours float64) ([]Item, error) {
	now := r.env.Now()
	until := isoString(now.Add(time.Duration(hours * float64(time.Hour))))
	rows, err := r.items("retired_at is null and due > ? and due <= ? and reminded_at is null order by due", isoString(now), until)
	return plain(rows), err
}

func (r *d2l) markReminded(it Item) error {
	_, err := r.db.Exec("update deadlines set reminded_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') where course=? and kind=? and key=?", it.Course, it.Kind, it.Key)
	return err
}

func (r *d2l) future(days int) ([]Item, error) {
	until := isoString(r.env.Now().Add(time.Duration(days) * 24 * time.Hour))
	rows, err := r.items("retired_at is null and due > strftime('%Y-%m-%dT%H:%M:%fZ','now') and due <= ? order by due", until)
	return plain(rows), err
}

func plain(rows []deadlineRow) []Item {
	out := make([]Item, len(rows))
	for i, r := range rows {
		out[i] = r.Item
	}
	return out
}

// ---- main ----------------------------------------------------------------------

func line(it Item) string {
	return fmt.Sprintf("• **%s** — %s — %s", it.Course, it.Title, fmtDateTimeJS(it.Due))
}

func lines(items []Item) string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = line(it)
	}
	return strings.Join(out, "\n")
}

func (r *d2l) fetchSite(site d2lSite) ([]SiteDeadline, error) {
	req, err := http.NewRequest("GET", site.url, nil)
	if err != nil {
		return nil, errors.New(fetchFailed)
	}
	req.Header.Set("user-agent", "neopoke/1 (+deadline monitor)")
	res, body, err := r.env.do(req, 20*time.Second)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return nil, fmt.Errorf("http %d", res.StatusCode)
	}
	return ParseCoursePage(string(body), r.env.Now()), nil
}

type orgUnit struct {
	ID   int64
	Name string
}

func (r *d2l) enrollments() ([]orgUnit, error) {
	data, err := r.json(fmt.Sprintf("/d2l/api/lp/%s/enrollments/myenrollments/?orgUnitTypeId=3&isActive=true", r.env.D2LLP))
	if err != nil {
		return nil, err
	}
	items, ok := get(data, "Items").([]any)
	if !ok {
		return nil, errors.New("Cannot read properties of undefined (reading 'map')")
	}
	out := make([]orgUnit, 0, len(items))
	for _, x := range items {
		o := obj(get(x, "OrgUnit"))
		if o == nil {
			return nil, errors.New("Cannot read properties of undefined (reading 'Name')")
		}
		id, _ := o["Id"].(float64)
		out = append(out, orgUnit{int64(id), strOr(o["Name"], "")})
	}
	return out, nil
}

func (r *d2l) main() error {
	if err := r.openStore(); err != nil {
		return err
	}
	defer r.close()
	cfg, err := r.loadConfig()
	if err != nil {
		return err
	}
	short := func(n string) string { return d2lShortName.ReplaceAllString(n, "") }
	if r.dry {
		if _, err := r.db.Exec("begin"); err != nil {
			return err
		}
		defer r.db.Exec("rollback")
	}
	var collected []Item
	var problems []string
	siteKeys := map[string][]string{} // course -> keys currently on its page (pages that failed to load are absent)
	var siteOrder []string

	// Source A: public course websites (no login; survives a dead D2L session).
	for _, site := range cfg.sites {
		items, err := r.fetchSite(site)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s/site: %s", site.course, tasks.SliceUTF16(err.Error(), 80)))
			continue
		}
		keys := make([]string, len(items))
		for i, it := range items {
			collected = append(collected, Item{site.course, 0, "site", Slug(it.Title), it.Title, it.Due, site.url})
			keys[i] = Slug(it.Title)
		}
		if _, ok := siteKeys[site.course]; !ok {
			siteOrder = append(siteOrder, site.course)
		}
		siteKeys[site.course] = keys
		if len(items) == 0 {
			problems = append(problems, site.course+"/site: no deadline table found")
		}
	}

	// Source B: D2L (needs the logged-in browser session).
	var targets []orgUnit
	if len(cfg.courses) > 0 {
		err := func() error {
			enr, err := r.enrollments()
			if err != nil {
				if !sessionExpiredRe.MatchString(err.Error()) || r.dry {
					return err
				}
				r.env.logf("d2l session expired; asking the daemon to log in again")
				if err := r.relogin("learn.uwaterloo.ca"); err != nil {
					return err
				}
				if enr, err = r.enrollments(); err != nil {
					return err
				}
			}
			for _, o := range enr {
				for _, c := range cfg.courses {
					if strings.HasPrefix(o.Name, c) {
						targets = append(targets, o)
						break
					}
				}
			}
			if len(targets) == 0 {
				problems = append(problems, fmt.Sprintf("d2l: none of %s found among active enrollments", strings.Join(cfg.courses, ", ")))
			}
			return nil
		}()
		if err != nil {
			if len(cfg.sites) == 0 {
				return err
			}
			problems = append(problems, "d2l: "+tasks.SliceUTF16(err.Error(), 80))
		}
	}
	for _, o := range targets {
		for _, s := range d2lSources {
			data, err := r.json(s.path(r, o.ID))
			if err != nil {
				msg := err.Error()
				if sessionExpiredRe.MatchString(msg) {
					return err
				}
				problems = append(problems, fmt.Sprintf("%s/%s: %s", short(o.Name), s.kind, tasks.SliceUTF16(msg, 80)))
				continue
			}
			collected = append(collected, s.extract(o.ID, short(o.Name), data)...)
		}
	}

	// Dedupe across sources: a quiz shows up in the quiz list and as calendar events.
	seen := map[string]bool{}
	var found []Item
	var byKind []Item
	for _, it := range collected {
		if it.Kind != "calendar" {
			byKind = append(byKind, it)
		}
	}
	for _, it := range collected {
		if it.Kind == "calendar" {
			byKind = append(byKind, it)
		}
	}
	for _, it := range byKind {
		sig := fmt.Sprintf("%s|%s|%s", it.Course, collapse(strings.ToLower(it.Title)), tasks.SliceUTF16(it.Due, 16))
		if seen[sig] {
			continue
		}
		seen[sig] = true
		found = append(found, it)
	}

	var fresh, changed []Item
	nowISO := isoString(r.env.Now())
	for _, it := range found {
		res, err := r.upsert(it)
		if err != nil {
			return err
		}
		if it.Due <= nowISO {
			continue // record history quietly; only announce what is still ahead
		}
		switch res {
		case "new":
			fresh = append(fresh, it)
		case "changed":
			changed = append(changed, it)
		}
	}
	// Items that disappeared from a page that loaded fine (e.g. commented out as
	// tentative) are retired.
	var retired []Item
	for _, course := range siteOrder {
		gone, err := r.retireMissing(course, "site", siteKeys[course])
		if err != nil {
			return err
		}
		retired = append(retired, gone...)
	}
	soon, err := r.dueSoon(cfg.remindHours)
	if err != nil {
		return err
	}
	var parts []string
	if len(fresh) > 0 {
		parts = append(parts, "🆕 New deadlines:\n"+lines(fresh))
	}
	if len(changed) > 0 {
		parts = append(parts, "✏️ Changed deadlines:\n"+lines(changed))
	}
	if len(soon) > 0 {
		parts = append(parts, fmt.Sprintf("⏰ Due within %sh:\n", settings.JSString(cfg.remindHours))+lines(soon))
	}
	if len(retired) > 0 {
		parts = append(parts, "🗑️ No longer listed (removed from the calendar):\n"+lines(retired))
	}

	// Sync before posting, so anything worth telling Hanz about the calendar goes out
	// in the same message rather than silently into the log.
	if cfg.syncCalendar {
		upcoming, err := r.future(120)
		if err != nil {
			return err
		}
		r.env.logf("%s", r.syncCalendar(upcoming, &parts))
		if len(retired) > 0 {
			r.env.logf("%s", r.unsyncCalendar(retired))
		}
	}

	if len(parts) > 0 {
		if err := r.env.postMatrix(cfg.room, strings.Join(parts, "\n\n"), r.dry, d2lActor); err != nil {
			return err
		}
		for _, it := range soon {
			if err := r.markReminded(it); err != nil {
				return err
			}
		}
	}
	skipped := ""
	if len(problems) > 0 {
		skipped = "; skipped: " + strings.Join(problems, "; ")
	}
	r.env.logf("scanned %d D2L course(s) + %d site(s): %d dated item(s), %d new, %d changed, %d due soon%s",
		len(targets), len(cfg.sites), len(found), len(fresh), len(changed), len(soon), skipped)
	return nil
}
