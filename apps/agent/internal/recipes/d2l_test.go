package recipes

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

// d2lWorld is a fake D2L (through the sidecar), a course website and a daemon.
type d2lWorld struct {
	te      *testEnv
	sidecar *fakeServer
	site    *fakeServer
	mu      sync.Mutex
	// mutable fixtures
	dropbox   string
	siteHTML  string
	enrollErr int // HTTP status for the next enrollments fetch (0 = OK)
	calendar  map[string]string
}

func (w *d2lWorld) lock() func() { w.mu.Lock(); return w.mu.Unlock }

func newD2LWorld(t *testing.T) *d2lWorld {
	w := &d2lWorld{calendar: map[string]string{}}
	w.te = newTestEnv(t, func(r seen) (int, string, map[string]string) {
		defer w.lock()()
		switch {
		case r.Method == "POST" && r.Path == "/calendar/events":
			var body map[string]any
			json.Unmarshal([]byte(r.Body), &body)
			action := w.calendar[body["neoKey"].(string)]
			if action == "" {
				action = `{"action":"created"}`
			}
			return 200, action, nil
		case r.Method == "DELETE" && r.Path == "/calendar/events":
			return 200, `{"ok":true}`, nil
		case r.Path == "/sites/login":
			return 200, `{"ok":true}`, nil
		}
		return 404, `{"error":"no route"}`, nil
	})
	w.sidecar = newFake(t, func(r seen) (int, string, map[string]string) {
		defer w.lock()()
		var req struct{ URL string }
		json.Unmarshal([]byte(r.Body), &req)
		path := strings.TrimPrefix(req.URL, D2LBase)
		reply := func(status int, v any) (int, string, map[string]string) {
			text := v
			if s, ok := v.(string); !ok {
				text = jsonString(v)
			} else {
				text = s
			}
			return 200, jsonString(map[string]any{"status": status, "text": text}), nil
		}
		switch {
		case strings.HasPrefix(path, "/d2l/api/lp/1.63/enrollments/myenrollments/"):
			if w.enrollErr != 0 {
				s := w.enrollErr
				w.enrollErr = 0
				return reply(s, "")
			}
			return reply(200, map[string]any{"Items": []any{
				map[string]any{"OrgUnit": map[string]any{"Id": 111, "Name": "CS 240 - Data Structures"}},
				map[string]any{"OrgUnit": map[string]any{"Id": 222, "Name": "MATH 135 - Algebra"}},
			}})
		case path == "/d2l/api/le/1.97/111/dropbox/folders/":
			return reply(200, w.dropbox)
		case path == "/d2l/api/le/1.97/111/quizzes/":
			return reply(200, map[string]any{"Objects": []any{map[string]any{"QuizId": 9, "Name": "Quiz 1", "EndDate": inHours(20)}}})
		case path == "/d2l/api/le/1.97/111/content/toc":
			return reply(200, map[string]any{"Modules": []any{map[string]any{"ModuleId": 3, "Title": "Week 1", "Topics": []any{
				map[string]any{"TopicId": 4, "Title": "Reading", "DueDate": inHours(-30)},
			}, "Modules": []any{}}}})
		case strings.HasPrefix(path, "/d2l/api/le/1.97/111/calendar/events/"):
			return reply(200, []any{
				map[string]any{"CalendarEventId": 77, "Title": "Quiz 1", "EndDateTime": inHours(20)},                                                                                            // same as the quiz
				map[string]any{"CalendarEventId": 78, "Title": "Reading week", "StartDateTime": inHours(100)},                                                                                   // not a deadline
				map[string]any{"CalendarEventId": 79, "Title": "Quiz 1 closes", "EndDateTime": inHours(21), "AssociatedEntity": map[string]any{"AssociatedEntityType": "D2L.LE.Quizzing.Quiz"}}, // quiz's own event
				map[string]any{"CalendarEventId": 80, "Title": "Midterm", "StartDateTime": inHours(200)},
			})
		}
		return reply(404, "not found")
	})
	w.site = newFake(t, func(r seen) (int, string, map[string]string) {
		defer w.lock()()
		return 200, w.siteHTML, nil
	})
	w.te.SidecarURL = w.sidecar.URL
	w.dropbox = jsonString([]any{map[string]any{"Id": 5, "Name": "A1", "DueDate": inHours(100)}, map[string]any{"Id": 6, "Name": "Undated"}})
	w.siteHTML = siteTable(map[string]string{"Assignment 1": siteDue(150)})
	te := w.te
	te.set(t, "d2l.courses", []string{"CS 240"})
	te.set(t, "courses.sites", []string{"CS 341|" + w.site.URL + "/a.html", "bad entry"})
	te.set(t, "notify.room", "!room")
	return w
}

var d2lNow = time.Now()

// inHours is an ISO instant h hours from the start of the test, minute-aligned.
func inHours(h float64) string {
	return isoString(d2lNow.Add(time.Duration(h * float64(time.Hour))).Truncate(time.Minute))
}

// siteDue is a course-page date h hours ahead, as Toronto wall-clock text.
func siteDue(h float64) string {
	return d2lNow.Add(time.Duration(h * float64(time.Hour))).In(tz.Loc).Format("January 2, 2006 at 3:04pm")
}

func siteTable(rows map[string]string) string {
	var b strings.Builder
	b.WriteString("<table><tr><th>Assignment</th><th>Due</th></tr>")
	for title, due := range rows {
		fmt.Fprintf(&b, "<tr><td>%s</td><td>%s</td></tr>", title, due)
	}
	b.WriteString("</table>")
	return b.String()
}

func siteISO(h float64) string {
	s, _ := ParseDueDate(siteDue(h), d2lNow)
	return s
}

func TestD2LFirstRunAnnouncesSyncsAndReminds(t *testing.T) {
	w := newD2LWorld(t)
	te := w.te
	if err := runD2L(te.Env, nil); err != nil {
		t.Fatalf("%v\n%s", err, te.errs)
	}
	notices := te.notices()
	if len(notices) != 1 {
		t.Fatalf("notices %v", notices)
	}
	want := strings.Join([]string{
		"🆕 New deadlines:",
		"• **CS 341** — Assignment 1 — " + fmtDateTimeJS(siteISO(150)),
		"• **CS 240** — A1 — " + fmtDateTimeJS(inHours(100)),
		"• **CS 240** — Quiz 1 — " + fmtDateTimeJS(inHours(20)),
		"• **CS 240** — Midterm — " + fmtDateTimeJS(inHours(200)),
		"",
		"⏰ Due within 36h:",
		"• **CS 240** — Quiz 1 — " + fmtDateTimeJS(inHours(20)),
	}, "\n")
	if notices[0]["text"] != want || notices[0]["roomId"] != "!room" || notices[0]["source"] != d2lActor {
		t.Fatalf("notice:\n%s\nwant:\n%s", notices[0]["text"], want)
	}
	// Past items are recorded quietly; duplicates across sources collapse.
	if n := te.count(t, "select count(*) from deadlines"); n != 5 {
		t.Fatalf("deadlines = %d", n)
	}
	if n := te.count(t, "select count(*) from deadlines where kind='content' and key='4'"); n != 1 {
		t.Fatal("past reading not recorded")
	}
	if te.str(t, "select reminded_at from deadlines where kind='quiz'") == "" {
		t.Fatal("quiz not marked reminded")
	}
	// The sidecar is asked for D2L URLs; MATH 135 is not monitored.
	var paths []string
	for _, r := range w.sidecar.requests() {
		var b struct{ URL string }
		json.Unmarshal([]byte(r.Body), &b)
		paths = append(paths, strings.SplitN(strings.TrimPrefix(b.URL, D2LBase), "?", 2)[0])
		if r.Header.Get("content-type") != "application/json" {
			t.Fatal("sidecar content-type")
		}
	}
	wantPaths := []string{"/d2l/api/lp/1.63/enrollments/myenrollments/", "/d2l/api/le/1.97/111/dropbox/folders/", "/d2l/api/le/1.97/111/quizzes/", "/d2l/api/le/1.97/111/content/toc", "/d2l/api/le/1.97/111/calendar/events/"}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Fatal(paths)
	}
	if ua := w.site.requests()[0].Header.Get("user-agent"); ua != "neopoke/1 (+deadline monitor)" {
		t.Fatal(ua)
	}
	// Calendar sync: every upcoming deadline, exact request body and headers.
	var posts []seen
	for _, r := range te.daemon.requests() {
		if r.Path == "/calendar/events" && r.Method == "POST" {
			posts = append(posts, r)
		}
	}
	if len(posts) != 4 {
		t.Fatalf("calendar posts = %d", len(posts))
	}
	end, _ := jsDate(inHours(20))
	wantBody := `{"summary":"CS 240: Quiz 1 due","start":"` + inHours(20) + `","end":"` + isoString(end.Add(15*time.Minute)) +
		`","description":"` + D2LBase + `/d2l/lms/quizzing/user/quiz_summary.d2l?ou=111&qi=9\n\n(added by neo from D2L)","reminderMinutes":[1440,120],"neoKey":"deadline:CS 240:quiz:9"}`
	if posts[0].Body != wantBody {
		t.Fatalf("body\n%s\nwant\n%s", posts[0].Body, wantBody)
	}
	if posts[0].Header.Get("authorization") != "Bearer tok" || posts[0].Header.Get("x-neopoke-actor") != d2lActor {
		t.Fatal(posts[0].Header)
	}
	if !strings.Contains(posts[3].Body, `"summary":"CS 240: Midterm"`) || !strings.Contains(posts[1].Body, "(added by neo from the course website)") && !strings.Contains(posts[2].Body, "(added by neo from the course website)") {
		t.Fatal("summary/description rules")
	}
	if got := outLines(te.out.String()); got[0] != "calendar: 4 created, 0 updated, 0 adopted, 0 duplicated, 0 unchanged" ||
		got[1] != "scanned 1 D2L course(s) + 1 site(s): 5 dated item(s), 4 new, 0 changed, 1 due soon" {
		t.Fatal(got)
	}
}

func TestD2LSecondRunDiffsRetiresAndReportsDuplicatesOnce(t *testing.T) {
	w := newD2LWorld(t)
	te := w.te
	if err := runD2L(te.Env, nil); err != nil {
		t.Fatal(err)
	}
	te.daemon.reset()
	te.out.Reset()
	func() {
		defer w.lock()()
		w.dropbox = jsonString([]any{map[string]any{"Id": 5, "Name": "A1", "DueDate": inHours(120)}})
		w.siteHTML = siteTable(map[string]string{"Assignment 2": siteDue(170)})
		w.calendar["deadline:CS 240:dropbox:5"] = `{"action":"duplicate","duplicateId":"ev9","previous":"Mon, Oct 5, 9:00 AM"}`
		w.calendar["deadline:CS 240:calendar:80"] = `{"action":"adopted","previous":"Tue, Oct 6, 1:00 PM"}`
	}()
	if err := runD2L(te.Env, nil); err != nil {
		t.Fatal(err)
	}
	text := te.notices()[0]["text"].(string)
	want := strings.Join([]string{
		"🆕 New deadlines:",
		"• **CS 341** — Assignment 2 — " + fmtDateTimeJS(siteISO(170)),
		"",
		"✏️ Changed deadlines:",
		"• **CS 240** — A1 — " + fmtDateTimeJS(inHours(120)),
		"",
		"🗑️ No longer listed (removed from the calendar):",
		"• **CS 341** — Assignment 1 — " + fmtDateTimeJS(siteISO(150)),
		"",
		"👯 You have your own calendar entries for these as well, at different times, so reminders fire twice. Say the word and neo will delete yours:",
		"• CS 240 — A1: yours at Mon, Oct 5, 9:00 AM, the real one is " + fmtDateTimeJS(inHours(120)),
		"",
		"🗓️ These were already on your calendar at a different time, so neo took them over and corrected them:",
		"• CS 240 — Midterm: your entry moved from Tue, Oct 6, 1:00 PM to " + fmtDateTimeJS(inHours(200)),
	}, "\n")
	if text != want {
		t.Fatalf("notice:\n%s\nwant:\n%s", text, want)
	}
	var deletes []string
	for _, r := range te.daemon.requests() {
		if r.Method == "DELETE" {
			deletes = append(deletes, r.URL())
		}
	}
	if !reflect.DeepEqual(deletes, []string{"/calendar/events?neoKey=deadline%3ACS%20341%3Asite%3Aassignment-1"}) {
		t.Fatal(deletes)
	}
	if te.str(t, "select retired_at from deadlines where key='assignment-1'") == "" {
		t.Fatal("not retired")
	}
	if got := outLines(te.out.String()); got[0] != "calendar: 2 created, 0 updated, 1 adopted, 1 duplicated, 0 unchanged" || got[1] != "calendar: 1 removed" {
		t.Fatal(got)
	}

	// Third run: nothing changed, the duplicate is not reported again, the reminder is not repeated.
	func() {
		defer w.lock()()
		delete(w.calendar, "deadline:CS 240:calendar:80") // the daemon adopts once
	}()
	te.daemon.reset()
	if err := runD2L(te.Env, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(te.notices()); n != 0 {
		t.Fatalf("third run posted %v", te.notices())
	}
	// A retired item that comes back is un-retired with its history.
	func() {
		defer w.lock()()
		w.siteHTML = siteTable(map[string]string{"Assignment 1": siteDue(150), "Assignment 2": siteDue(170)})
	}()
	if err := runD2L(te.Env, nil); err != nil {
		t.Fatal(err)
	}
	if te.count(t, "select count(*) from deadlines where key='assignment-1' and retired_at is null") != 1 {
		t.Fatal("not un-retired")
	}
}

func TestD2LExpiredSessionReloginsOnce(t *testing.T) {
	w := newD2LWorld(t)
	w.enrollErr = 401
	w.te.set(t, "deadlines.sync_calendar", false)
	if err := runD2L(w.te.Env, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(w.te.out.String(), "d2l session expired; asking the daemon to log in again\n") {
		t.Fatal(w.te.out.String())
	}
	var login []seen
	for _, r := range w.te.daemon.requests() {
		if r.Path == "/sites/login" {
			login = append(login, r)
		}
	}
	if len(login) != 1 || login[0].Body != `{"host":"learn.uwaterloo.ca"}` {
		t.Fatal(login)
	}
}

func TestD2LDryRunChangesNothing(t *testing.T) {
	w := newD2LWorld(t)
	if err := runD2L(w.te.Env, []string{"--dry-run"}); err != nil {
		t.Fatal(err)
	}
	if n := w.te.count(t, "select count(*) from deadlines"); n != 0 {
		t.Fatalf("dry run wrote %d rows", n)
	}
	if len(w.te.daemon.requests()) != 0 {
		t.Fatal("dry run called the daemon")
	}
	out := w.te.out.String()
	if !strings.Contains(out, "[dry-run] would sync to calendar: CS 240 — Quiz 1 @ "+inHours(20)) || !strings.Contains(out, "[dry-run] would post:\n🆕 New deadlines:") {
		t.Fatal(out)
	}
}

func TestD2LSessionExpiredInDryRunAndConfigErrors(t *testing.T) {
	w := newD2LWorld(t)
	w.enrollErr = 403
	w.te.set(t, "courses.sites", []string{})
	err := runD2L(w.te.Env, []string{"--dry-run"})
	var rep *ReportedError
	if !errors.As(err, &rep) || w.te.errs.String() != "d2l-deadlines failed: D2L session expired (HTTP 403) — log in again via chrome://inspect\n" {
		t.Fatalf("%v %q", err, w.te.errs)
	}

	te := newTestEnv(t, func(seen) (int, string, map[string]string) { return 404, "", nil })
	err = runD2L(te.Env, nil)
	if err == nil || err.Error() != "set d2l.courses or courses.sites, and notify.room (neo: settings set ...)" {
		t.Fatal(err)
	}
}

func TestD2LSiteFailureFallsBackToProblems(t *testing.T) {
	w := newD2LWorld(t)
	w.te.set(t, "d2l.courses", []string{"ECON 371"})
	w.te.set(t, "deadlines.sync_calendar", false)
	w.site.Close()
	if err := runD2L(w.te.Env, nil); err != nil {
		t.Fatal(err)
	}
	if got := w.te.out.String(); got != "scanned 0 D2L course(s) + 1 site(s): 0 dated item(s), 0 new, 0 changed, 0 due soon; skipped: CS 341/site: fetch failed; d2l: none of ECON 371 found among active enrollments\n" {
		t.Fatal(got)
	}
}

func TestD2LExtractors(t *testing.T) {
	var src = map[string]d2lSource{}
	for _, s := range d2lSources {
		src[s.kind] = s
	}
	var data any
	json.Unmarshal([]byte(`[{"Id":5,"Name":null,"DueDate":"2026-10-01T03:59:00.000Z"},{"Id":6,"DueDate":"garbage"}]`), &data)
	got := src["dropbox"].extract(42, "CS 240", data)
	if len(got) != 1 || got[0].Title != "assignment" || got[0].Key != "5" || got[0].URL != D2LBase+"/d2l/lms/dropbox/user/folder_submit_files.d2l?ou=42&db=5" {
		t.Fatalf("%#v", got)
	}
	json.Unmarshal([]byte(`[{"Id":7,"Name":"Q","DueDate":null,"EndDate":"2026-10-01T03:59:00Z"}]`), &data)
	if got := src["quiz"].extract(42, "C", data); len(got) != 1 || got[0].Key != "7" || got[0].Due != "2026-10-01T03:59:00.000Z" {
		t.Fatalf("%#v", got)
	}
	json.Unmarshal([]byte(`{"Modules":[{"ModuleId":1,"Title":"Outer","Topics":[],"Modules":[{"Id":2,"EndDate":"2026-10-02T00:00:00Z","Topics":[{"Id":3,"Title":"Deep","DueDate":"2026-10-03T00:00:00Z"}]}]}]}`), &data)
	got = src["content"].extract(42, "C", data)
	if len(got) != 2 || got[0].Key != "m2" || got[0].Title != "module" || got[1].Key != "3" || got[1].URL != D2LBase+"/d2l/le/content/42/viewContent/3/View" {
		t.Fatalf("%#v", got)
	}
	json.Unmarshal([]byte(`[{"CalendarEventId":1,"Title":"  ","IsAssociatedWithEntity":true,"StartDay":"2026-10-04"},{"CalendarEventId":2,"Title":"Office hours","EndDateTime":"2026-10-04T00:00:00Z"}]`), &data)
	got = src["calendar"].extract(42, "C", data)
	if len(got) != 1 || got[0].Title != "event" || got[0].Due != "2026-10-04T00:00:00.000Z" {
		t.Fatalf("%#v", got)
	}
	r := &d2l{env: &Env{D2LLE: "1.97", Now: func() time.Time { return time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC) }}}
	if p := src["calendar"].path(r, 9); p != "/d2l/api/le/1.97/9/calendar/events/?startDateTime=2026-09-30T12%3A00%3A00.000Z&endDateTime=2027-02-28T12%3A00%3A00.000Z" {
		t.Fatal(p)
	}
}

func TestD2LOpensTheStateFile(t *testing.T) {
	// No injected handle: the recipe opens Home/neopoke.db itself, like the TS.
	w := newD2LWorld(t)
	w.te.DB = nil
	err := runD2L(w.te.Env, nil)
	if err == nil || !strings.Contains(err.Error(), "set d2l.courses") {
		t.Fatal(err) // fresh file: no settings yet
	}
}
