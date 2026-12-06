package recipes

// Recipe: catch new SWE/quant internship postings at top companies within a minute or two
// of going live, and post each one to Matrix.
//
// Runs every minute as a scheduler script job (deploy/scripts/swejobs wraps it).
// Polls ~200 company boards directly (Greenhouse, Lever, Ashby, Workday, ...) listed in
// swejobs-companies.json, plus the community lists on GitHub (Simplify, vanshb03,
// speedyapply, a Canadian list, NUFT) for companies whose own career sites cannot be
// polled (Google, Citadel, ...). Every request is an ETag conditional GET, so a quiet
// minute costs almost nothing. One job on several lists is posted once: postings match
// on their canonical URL, or on company and title (NormCompany, NormTitle).
//
// Only companies at the bar get through: the curated list, plus `swejobs.allow`. A company
// seen for the first time on a community list is scored once by Jev against the bar and
// cached; `swejobs.block` overrides everything. A board or list seen for the first time is
// recorded silently, so adding a company never floods the room with its backlog.
//
//	swejobs            # poll, post new postings
//	swejobs --dry-run  # print what would be posted, change nothing

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
)

const (
	swejobsActor   = "recipe:swejobs"
	concurrency    = 16
	fetchTimeout8s = 8 * time.Second
	// Some career sites (Google) turn away anything that does not look like a browser.
	swejobsUA = "Mozilla/5.0 (compatible; neopoke-swejobs; +https://github.com/hanzpo)"
	// jevPerRun caps Jev calls per run; the rest wait a minute rather than stall this one.
	jevPerRun = 15
	// failAlertMinutes: a source failing for this long is reported once. Measured in
	// time, not runs, since a rate-limited source backs off and is tried less often.
	failAlertMinutes = 60
	// maintenanceAlertMinutes: Workday's weekly maintenance takes a whole data centre
	// (every wd5 tenant) down for hours; only an outage longer than that is news.
	maintenanceAlertMinutes = 12 * 60
	// identWindowDays: same company + title within this window is one job (other
	// locations, other lists). Past it, a reopened "Software Engineering Intern" is a new
	// cycle and news again.
	identWindowDays = 21
)

// listRank orders the community lists after the boards: when two have the same job,
// the first one's link and publish time win. Simplify's links go straight to the board.
var listRank = map[string]int{"simplify": 1, "vansh": 2, "speedyapply": 3, "speedyapply-intl": 3, "canadian": 4, "nuft": 5}

//go:embed swejobs-companies.json
var companiesJSON []byte

// Catalogue is swejobs-companies.json.
type Catalogue struct {
	// Top: companies at the bar that have no pollable board (covered by the community lists).
	Top []string
	// Aliases: alternate name -> canonical name, so "HRT" and "Hudson River Trading" are
	// one company. In file order.
	Aliases [][2]string
	Boards  []Board
}

// LoadCatalogue parses the embedded swejobs-companies.json.
func LoadCatalogue() (*Catalogue, error) { return ParseCatalogue(companiesJSON) }

// ParseCatalogue parses a catalogue, keeping the aliases' order.
func ParseCatalogue(data []byte) (*Catalogue, error) {
	var raw struct {
		Top     []string        `json:"top"`
		Aliases json.RawMessage `json:"aliases"`
		Boards  []Board         `json:"boards"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	cat := &Catalogue{Top: raw.Top, Boards: raw.Boards}
	if len(raw.Aliases) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw.Aliases))
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return nil, err
			}
			var v string
			if err := dec.Decode(&v); err != nil {
				return nil, err
			}
			cat.Aliases = append(cat.Aliases, [2]string{k.(string), v})
		}
	}
	return cat, nil
}

// RunSwejobs is `swejobs [--dry-run]`.
func RunSwejobs(args []string) error {
	env := DefaultEnv()
	env.loadEnv()
	cat, err := LoadCatalogue()
	if err != nil {
		return err
	}
	return runSwejobs(env, args, cat)
}

type fetched struct {
	status  int
	body    *string
	etag    *string
	cookies []*http.Cookie
}

type swejobs struct {
	env      *Env
	dry      bool
	db       *sql.DB
	settings *settings.Store
	close    func()
}

func (s *swejobs) get(url string, etag *string, method, body string, extra [][2]string) (fetched, error) {
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	var req *http.Request
	var err error
	if rd != nil {
		req, err = http.NewRequest(method, url, rd)
	} else {
		req, err = http.NewRequest(method, url, nil)
	}
	if err != nil {
		return fetched{}, errors.New(fetchFailed)
	}
	req.Header.Set("user-agent", swejobsUA)
	req.Header.Set("accept", "application/json, text/html, application/xml, */*")
	if etag != nil && *etag != "" {
		req.Header.Set("if-none-match", *etag)
	}
	if body != "" {
		req.Header.Set("content-type", "application/json")
	}
	for _, h := range extra {
		req.Header.Set(h[0], h[1])
	}
	res, data, err := s.env.doBoard(req, fetchTimeout8s)
	if err != nil {
		return fetched{}, err
	}
	if workdayDown(res.Request.URL) {
		return fetched{}, errors.New(workdayMaintenance)
	}
	// A Cloudflare challenge sets a __cf_bm cookie marked as a bot's, and Cloudflare
	// challenges every request that sends it back: Adobe's Workday did for hours, while
	// the cookie from a page it served passed every time. Keep none of its cookies.
	if res.Header.Get("cf-mitigated") == "challenge" {
		return fetched{status: res.StatusCode}, errors.New(cloudflareChallenge)
	}
	cookies := res.Cookies()
	if res.StatusCode == 304 {
		return fetched{304, nil, etag, cookies}, nil
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fetched{status: res.StatusCode, cookies: cookies}, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	text := string(data)
	var tag *string
	if v := res.Header.Values("etag"); len(v) > 0 {
		t := strings.Join(v, ", ")
		tag = &t
	}
	return fetched{res.StatusCode, &text, tag, cookies}, nil
}

// unshorten follows a list's short link one hop to the job's real URL. ok is false for
// a link that is not short, or one that does not redirect.
func (s *swejobs) unshorten(link string) (string, bool) {
	u, err := url.Parse(link)
	if err != nil || !ShortLinkHosts[strings.ToLower(u.Hostname())] {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout8s)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", link, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("user-agent", swejobsUA)
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if s.env.HTTP != nil {
		client.Transport = s.env.HTTP.Transport
	}
	res, err := client.Do(req)
	if err != nil {
		return "", false
	}
	res.Body.Close()
	if res.StatusCode < 300 || res.StatusCode > 399 {
		return "", false
	}
	to, err := res.Location()
	if err != nil {
		return "", false
	}
	return to.String(), true
}

// mergeCookies applies a response's Set-Cookie headers to a Cookie header value.
func mergeCookies(header string, set []*http.Cookie) string {
	jar, _ := http.ParseCookie(header)
	for _, c := range set {
		i := slices.IndexFunc(jar, func(j *http.Cookie) bool { return j.Name == c.Name })
		gone := c.MaxAge < 0 || c.Value == ""
		switch {
		case i >= 0 && gone:
			jar = slices.Delete(jar, i, i+1)
		case i >= 0:
			jar[i].Value = c.Value
		case !gone:
			jar = append(jar, &http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
	parts := make([]string, len(jar))
	for i, c := range jar {
		parts[i] = c.String()
	}
	return strings.Join(parts, "; ")
}

const workdayMaintenance = "Workday is down for maintenance"

// cloudflareChallenge is not a rate limit: Cloudflare challenges most first visits to a
// Workday board however slowly they come, so it gets no 429 backoff.
const cloudflareChallenge = "Cloudflare challenge"

// workdayDown: during maintenance a Workday tenant redirects to a maintenance or
// outage page, which the client follows to an HTML page.
func workdayDown(u *url.URL) bool {
	return strings.HasSuffix(u.Host, "community.workday.com") && strings.HasPrefix(u.Path, "/maintenance") ||
		strings.HasSuffix(u.Host, ".myworkday.com") && strings.HasPrefix(u.Path, "/wday/drs/outage")
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// fetchMeta: page (for the LSD token) then GraphQL. docID is the cached query id; a
// failure with it triggers one rediscovery from the page's JS bundles. Returns the
// response text and the doc_id that worked, which is cached in the etag column.
func (s *swejobs) fetchMeta(docID *string) (string, string, error) {
	browser := [][2]string{{"user-agent", MetaBrowserUA}, {"accept-language", "en-US,en;q=0.9"}}
	page, err := s.get(MetaPage, nil, "GET", "", append(append([][2]string{}, browser...),
		[2]string{"accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"},
		[2]string{"sec-fetch-mode", "navigate"},
		[2]string{"sec-fetch-dest", "document"},
		[2]string{"sec-fetch-site", "none"}))
	if err != nil {
		return "", "", err
	}
	html := deref(page.body)
	lsd := MetaLsd(html)
	if lsd == "" {
		return "", "", errors.New("meta: no LSD token on the search page")
	}
	search := func(id string) (string, error) {
		r, err := s.get(MetaGraphQL, nil, "POST", MetaSearchBody(lsd, id), append(append([][2]string{}, browser...),
			[2]string{"accept", "*/*"},
			[2]string{"content-type", "application/x-www-form-urlencoded"},
			[2]string{"x-fb-lsd", lsd},
			[2]string{"origin", "https://www.metacareers.com"},
			[2]string{"referer", MetaPage},
			[2]string{"sec-fetch-site", "same-origin"},
			[2]string{"sec-fetch-mode", "cors"},
			[2]string{"sec-fetch-dest", "empty"}))
		if err != nil {
			return "", err
		}
		text := deref(r.body)
		d, err := decode(strings.Split(text, "\n")[0])
		if err != nil {
			return "", err
		}
		if !truthy(get(d, "data", "job_search_with_featured_jobs")) {
			return "", errors.New("meta: unexpected response")
		}
		return text, nil
	}
	if docID != nil && *docID != "" {
		if text, err := search(*docID); err == nil {
			return text, *docID, nil
		}
		// stale doc_id: rediscover below
	}
	for _, src := range MetaScripts(html) {
		js, err := s.get(src, nil, "GET", "", browser)
		if err != nil || js.body == nil {
			continue
		}
		if found := MetaDocID(*js.body); found != "" {
			text, err := search(found)
			if err != nil {
				return "", "", err
			}
			return text, found, nil
		}
	}
	return "", "", errors.New("meta: query doc_id not found in the page's scripts")
}

// ---- state ----------------------------------------------------------------------

const swejobsDDL = `
      create table if not exists swejobs_sources (
        source text primary key, etag text, seeded_at text, fails integer not null default 0,
        last_error text, alerted integer not null default 0, last_ok text,
        next_at text, first_failed_at text, -- next_at: not before (interval or 429 backoff)
        cookies text  -- Cookie header the board's last responses set
      );
      create table if not exists swejobs_postings (
        key text primary key, ident text not null, company text not null, title text not null,
        location text, url text not null, source text not null, posted_at text,
        first_seen text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
        status text not null  -- seeded | notified | duplicate | below_bar | blocked
      );
      create index if not exists swejobs_postings_ident on swejobs_postings(ident);
      create table if not exists swejobs_migrations (name text primary key);
      create table if not exists swejobs_companies (
        norm text primary key, name text not null, verdict integer not null, p real,
        decided_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
      );
    `

func (s *swejobs) open() error {
	var err error
	if s.db, s.settings, s.close, err = s.env.openState(); err != nil {
		return err
	}
	if _, err := s.db.Exec(swejobsDDL); err != nil {
		return err
	}
	rows, err := s.db.Query("pragma table_info(swejobs_sources)")
	if err != nil {
		return err
	}
	cols := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		cols[name] = true
	}
	rows.Close()
	for _, c := range []string{"next_at", "first_failed_at", "cookies"} {
		if !cols[c] {
			if _, err := s.db.Exec("alter table swejobs_sources add column " + c + " text"); err != nil {
				return err
			}
		}
	}
	if s.dry {
		if _, err := s.db.Exec("begin"); err != nil {
			return err
		}
	}
	return s.migrate()
}

// migrate runs one-time state changes, each once.
func (s *swejobs) migrate() error {
	// Simplify listings used to be dropped by their term tags, so the list holds old
	// listings the bot never recorded. Re-seed it once, quietly and in full, so only
	// listings added after this are news.
	res, err := s.db.Exec("insert or ignore into swejobs_migrations (name) values ('simplify-ignores-terms')")
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		if _, err = s.db.Exec("update swejobs_sources set seeded_at = null, etag = null where source = 'simplify'"); err != nil {
			return err
		}
	}
	// Identities now fold title and company spellings (NormTitle, NormCompany). Recompute
	// the stored ones, or a known job spelled the new way would be news again.
	res, err = s.db.Exec("insert or ignore into swejobs_migrations (name) values ('normalized-identity')")
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return s.reidentify()
	}
	return nil
}

func (s *swejobs) reidentify() error {
	rows, err := s.db.Query("select key, company, title from swejobs_postings")
	if err != nil {
		return err
	}
	var updates [][2]string
	for rows.Next() {
		var key, company, title string
		if err := rows.Scan(&key, &company, &title); err != nil {
			rows.Close()
			return err
		}
		updates = append(updates, [2]string{Identity(company, title), key})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// A dry run is already inside the transaction it rolls back.
	if !s.dry {
		if _, err := s.db.Exec("begin"); err != nil {
			return err
		}
	}
	for _, u := range updates {
		if _, err := s.db.Exec("update swejobs_postings set ident = ? where key = ?", u[0], u[1]); err != nil {
			if !s.dry {
				s.db.Exec("rollback")
			}
			return err
		}
	}
	if !s.dry {
		_, err = s.db.Exec("commit")
	}
	return err
}

func (s *swejobs) done() {
	if s.dry {
		s.db.Exec("rollback")
	}
	s.close()
}

// errorsRoom is where a board's outage is reported: the Errors channel. Postings
// themselves go to the Jobs page, which imports them from swejobs_postings.
func (s *swejobs) errorsRoom() (string, error) {
	for _, k := range []string{"errors.room", "notify.room"} {
		if r := s.settings.String(k); r != "" {
			return r, nil
		}
	}
	return "", errors.New("set errors.room or notify.room")
}

type sourceRow struct {
	etag, seededAt, nextAt, cookies *string
	fails, alerted                  int
}

func (s *swejobs) source(name string) (*sourceRow, error) {
	var r sourceRow
	var etag, seeded, next, cookies sql.NullString
	err := s.db.QueryRow("select etag, seeded_at, fails, alerted, next_at, cookies from swejobs_sources where source = ?", name).Scan(&etag, &seeded, &r.fails, &r.alerted, &next, &cookies)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ptr := func(n sql.NullString) *string {
		if !n.Valid {
			return nil
		}
		return &n.String
	}
	r.etag, r.seededAt, r.nextAt, r.cookies = ptr(etag), ptr(seeded), ptr(next), ptr(cookies)
	return &r, nil
}

// sourceOk records a good poll. A source whose first poll failed has a row without
// seeded_at; the first success seeds it (the TS left seeded_at null forever there).
func (s *swejobs) sourceOk(name string, etag *string, nextAt *string) error {
	_, err := s.db.Exec(`insert into swejobs_sources (source, etag, seeded_at, fails, last_ok, next_at) values (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ','now'), 0, strftime('%Y-%m-%dT%H:%M:%fZ','now'), ?)
         on conflict(source) do update set etag = coalesce(excluded.etag, etag), seeded_at = coalesce(seeded_at, excluded.seeded_at), fails = 0, alerted = 0, last_error = null,
           last_ok = excluded.last_ok, next_at = excluded.next_at, first_failed_at = null`, name, nullable(etag), nullable(nextAt))
	return err
}

func (s *swejobs) saveCookies(name, was, now string) error {
	if was == now {
		return nil
	}
	_, err := s.db.Exec("update swejobs_sources set cookies = ? where source = ?", now, name)
	return err
}

func nullable(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

type failState struct {
	fails, alerted int
	firstFailedAt  string
}

// sourceFailed records a failure and when to try again: a board with a poll interval
// keeps it, and a 429 waits out its backoff too. Returns the new state.
func (s *swejobs) sourceFailed(name, msg string, every int, now time.Time) (failState, error) {
	var f failState
	nowISO := isoString(now)
	if _, err := s.db.Exec(`insert into swejobs_sources (source, fails, last_error, first_failed_at) values (?, 1, ?, ?)
         on conflict(source) do update set fails = fails + 1, last_error = excluded.last_error,
           first_failed_at = coalesce(first_failed_at, excluded.first_failed_at)`, name, msg, nowISO); err != nil {
		return f, err
	}
	var first sql.NullString
	if err := s.db.QueryRow("select fails, alerted, first_failed_at from swejobs_sources where source = ?", name).Scan(&f.fails, &f.alerted, &first); err != nil {
		return f, err
	}
	f.firstFailedAt = first.String
	// LinkedIn rate-limits an hourly board; retrying its 429s 5, 10 and 20 minutes later
	// kept it blocked.
	wait := time.Duration(every*60-30) * time.Second
	if strings.Contains(msg, "HTTP 429") {
		wait = max(wait, time.Duration(BackoffMinutes(f.fails))*time.Minute)
	}
	var next any
	if wait > 0 {
		next = isoString(now.Add(wait))
	}
	_, err := s.db.Exec("update swejobs_sources set next_at = ? where source = ?", next, name)
	return f, err
}

// PageGap is the pause between the pages of one paged board.
var PageGap = 1500 * time.Millisecond

// ---- company bar ----------------------------------------------------------------

// A bucket choice separates better than a yes/no "at the bar?": asked directly, Jev
// rated Oracle and Cisco above Rilla and Glean. As buckets, legacy and non-tech firms
// land near 0 and hot startups near 1, so the bar is P(elite) + P(hot_startup).
var barQuestion = jev.Questions{
	"tier": {
		Type:         "choice",
		Instructions: "Which bucket fits this company as an employer of software engineering interns?",
		Criteria: ordered{
			{"elite", "FAANG-class big tech, top quant/trading firm, or top AI lab"},
			{"hot_startup", "well-known, high-growth, venture-backed tech startup or scale-up (e.g. Ramp, Rilla, Kalshi, Notion, Glean, Hebbia, Whatnot)"},
			{"legacy_enterprise", "large established non-elite tech company (e.g. Oracle, Cisco, IBM, Intel, Texas Instruments)"},
			{"non_tech", "bank, insurer, retailer, manufacturer, government, consultancy or other non-tech business"},
			{"unknown_small", "small, obscure or unrecognised company"},
		},
	},
}

type verdict struct {
	verdict string // yes | no | blocked | later (Jev budget spent this run)
	note    string // explains a Jev yes
}

type bar struct {
	s        *swejobs
	top      map[string]string // norm -> display name
	allow    map[string]bool
	block    map[string]bool
	aliases  map[string]string
	jev      jev.Evaluator
	log      *jev.DecisionLog
	jevCalls int
}

func newBar(s *swejobs, cat *Catalogue) *bar {
	b := &bar{s: s, top: map[string]string{}, allow: map[string]bool{}, block: map[string]bool{}, aliases: map[string]string{},
		jev: s.env.jevClient(), log: s.env.decisionLog()}
	for _, a := range cat.Aliases {
		b.aliases[NormCompany(a[0])] = a[1]
	}
	for _, n := range cat.Top {
		b.top[NormCompany(n)] = n
	}
	for _, bd := range cat.Boards {
		b.top[NormCompany(bd.Name)] = bd.Name
	}
	for _, n := range s.settings.Strings("swejobs.allow") {
		b.allow[NormCompany(n)] = true
	}
	for _, n := range s.settings.Strings("swejobs.block") {
		b.block[NormCompany(n)] = true
	}
	return b
}

// canonical is the name we show and key on: aliases folded into one company.
func (b *bar) canonical(company string) string {
	n := NormCompany(company)
	if c, ok := b.aliases[n]; ok {
		return c
	}
	if c, ok := b.top[n]; ok {
		return c
	}
	return company
}

func (b *bar) judge(company string, titles []string) (verdict, error) {
	n := NormCompany(company)
	if b.block[n] {
		return verdict{verdict: "blocked"}, nil
	}
	if _, ok := b.top[n]; ok || b.allow[n] {
		return verdict{verdict: "yes"}, nil
	}
	var cached int
	err := b.s.db.QueryRow("select verdict from swejobs_companies where norm = ?", n).Scan(&cached)
	if err == nil {
		if cached != 0 {
			return verdict{verdict: "yes"}, nil
		}
		return verdict{verdict: "no"}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return verdict{}, err
	}
	if !b.jev.Configured() {
		return verdict{verdict: "no"}, nil
	}
	if b.jevCalls >= jevPerRun {
		return verdict{verdict: "later"}, nil
	}
	b.jevCalls++
	examples := titles
	if len(examples) > 5 {
		examples = examples[:5]
	}
	state := ordered{{"company", company}, {"example_titles", examples}}
	r, err := b.jev.Evaluate(context.Background(), state, barQuestion)
	if err != nil {
		b.s.env.errorf("bar: jev failed for %s: %s", company, err.Error())
		return verdict{verdict: "later"}, nil
	}
	b.log.Record("swejobs.company", state, barQuestion, r, nil)
	probs := r.Answers["tier"].Probabilities
	p := probs["elite"] + probs["hot_startup"]
	yes := p >= b.s.settings.Number("swejobs.jev_threshold")
	v := 0
	if yes {
		v = 1
	}
	if _, err := b.s.db.Exec("insert or replace into swejobs_companies (norm, name, verdict, p) values (?, ?, ?, ?)", n, company, v, p); err != nil {
		b.s.env.errorf("bar: jev failed for %s: %s", company, err.Error())
		return verdict{verdict: "later"}, nil
	}
	word := "no"
	if yes {
		word = "yes"
	}
	b.s.env.logf("bar: %s p=%s -> %s", company, toFixed(p, 2), word)
	if yes {
		return verdict{verdict: "yes", note: "new company, Jev " + toFixed(p, 2)}, nil
	}
	return verdict{verdict: "no"}, nil
}

// ---- run ------------------------------------------------------------------------

type sourceResult struct {
	name     string
	postings []Posting
	seeding  bool
}

type sourceSpec struct {
	name   string
	reqs   []Request
	parse  func(text string) ([]Posting, error)
	custom func(cached *string) (text, cache string, err error)
	every  int
}

func (s *swejobs) collect(cat *Catalogue) ([]sourceResult, []string, error) {
	var (
		mu       sync.Mutex
		results  []sourceResult
		failed   []string
		firstErr error
	)
	now := s.env.Now()
	specs := []sourceSpec{
		{name: "simplify", reqs: []Request{{Method: "GET", URL: SimplifyURL}}, parse: ParseSimplify},
		{name: "nuft", reqs: []Request{{Method: "GET", URL: NuftURL}}, parse: func(t string) ([]Posting, error) { return ParseNuft(t), nil }},
		{name: "vansh", reqs: []Request{{Method: "GET", URL: VanshURL}}, parse: ParseVansh},
		{name: "speedyapply", reqs: []Request{{Method: "GET", URL: SpeedyURL}}, parse: func(t string) ([]Posting, error) { return ParseSpeedyApply(t, now), nil }},
		{name: "speedyapply-intl", reqs: []Request{{Method: "GET", URL: SpeedyIntlURL}}, parse: func(t string) ([]Posting, error) { return ParseSpeedyApply(t, now), nil }},
		{name: "canadian", reqs: []Request{{Method: "GET", URL: CanadianListURL}}, parse: func(t string) ([]Posting, error) { return ParseCanadianList(t), nil }},
	}
	for _, b := range cat.Boards {
		spec := sourceSpec{name: BoardID(b), every: b.Every, parse: func(t string) ([]Posting, error) { return ParseBoard(b, t, now) }}
		if b.ATS == "meta" {
			spec.custom = s.fetchMeta
		} else {
			spec.reqs = BoardRequests(b)
		}
		specs = append(specs, spec)
	}

	one := func(sp sourceSpec) error {
		prev, err := s.source(sp.name)
		if err != nil {
			return err
		}
		if prev != nil && prev.nextAt != nil && *prev.nextAt != "" {
			if t, ok := jsDate(*prev.nextAt); ok && t.After(now) {
				return nil // interval or backoff: not this run
			}
		}
		var prevETag *string
		var jar string
		if prev != nil {
			prevETag, jar = prev.etag, deref(prev.cookies)
		}
		startJar := jar
		postings, etag, err := func() ([]Posting, *string, error) {
			// A single GET is conditional on its ETag; paged or POST boards are fetched in full.
			conditional := len(sp.reqs) == 1 && sp.reqs[0].Method == "GET"
			var postings []Posting
			var etag *string
			if sp.custom != nil {
				// Custom fetchers keep their own cache (Meta: the query doc_id) in the etag column.
				text, cache, err := sp.custom(prevETag)
				if err != nil {
					return nil, nil, err
				}
				ps, err := sp.parse(text)
				if err != nil {
					return nil, nil, err
				}
				postings = append(postings, ps...)
				etag = &cache
			}
			for i, req := range sp.reqs {
				// Paged boards get their pages one at a time with a pause between: a burst
				// of ten is what made Microsoft's Eightfold answer 429 for days on end.
				if i > 0 && PageGap > 0 {
					time.Sleep(PageGap)
				}
				var cond *string
				if conditional {
					cond = prevETag
				}
				// A board is polled as one returning visitor: Microsoft's Eightfold answers
				// 429 to a request without the session cookie it set, and 200 with it.
				// Salesforce's Workday answered 429 for eight hours to a stored session pinned
				// to one backend, and 200 to a new visitor; a 429 or Cloudflare challenge
				// that hands out no new session gets one retry without cookies.
				var r fetched
				var err error
				for try := 0; ; try++ {
					extra := req.Headers
					if jar != "" {
						extra = append(append([][2]string{}, extra...), [2]string{"cookie", jar})
					}
					r, err = s.get(req.URL, cond, req.Method, req.Body, extra)
					merged := mergeCookies(jar, r.cookies)
					fresh := merged != jar
					refused := r.status == 429 || err != nil && err.Error() == cloudflareChallenge
					if !refused || try > 0 || !fresh && jar == "" {
						jar = merged
						break
					}
					if fresh {
						jar = merged
					} else {
						jar = ""
					}
				}
				if err != nil {
					return nil, nil, err
				}
				if r.body != nil {
					ps, err := sp.parse(*r.body)
					if err != nil {
						return nil, nil, err
					}
					postings = append(postings, ps...)
				}
				if conditional {
					etag = r.etag
				}
			}
			return postings, etag, nil
		}()
		if err == nil {
			mu.Lock()
			results = append(results, sourceResult{sp.name, postings, prev == nil || prev.seededAt == nil})
			mu.Unlock()
			if !s.dry {
				var next *string
				if sp.every > 0 {
					n := isoString(now.Add(time.Duration(sp.every*60-30) * time.Second))
					next = &n
				}
				if err := s.sourceOk(sp.name, etag, next); err != nil {
					return err
				}
				return s.saveCookies(sp.name, startJar, jar)
			}
			return nil
		}
		msg := err.Error()
		mu.Lock()
		failed = append(failed, sp.name)
		mu.Unlock()
		if s.dry {
			s.env.logf("%s: %s", sp.name, msg)
			return nil
		}
		f, err := s.sourceFailed(sp.name, msg, sp.every, now)
		if err != nil {
			return err
		}
		if err := s.saveCookies(sp.name, startJar, jar); err != nil {
			return err
		}
		first, _ := jsDate(f.firstFailedAt)
		wait, span := failAlertMinutes*time.Minute, "an hour"
		if msg == workdayMaintenance {
			wait, span = maintenanceAlertMinutes*time.Minute, "12 hours"
		}
		if f.alerted == 0 && now.Sub(first) >= wait {
			room, err := s.errorsRoom()
			if err != nil {
				return err
			}
			// Hand it to the daemon's incident tracker too, so a fix task looks into it.
			// Boards on one provider failing the same way (Workday's maintenance) share a
			// cause, and so one fix task. Best effort: the alert below still goes out if
			// the daemon is unreachable.
			provider, _, _ := strings.Cut(sp.name, ":")
			if _, err := s.env.daemonAPI(swejobsActor, "POST", "/incidents", map[string]any{
				"key":     "swejobs:source:" + sp.name,
				"summary": fmt.Sprintf("the %s job board has failed for %s", sp.name, span),
				"detail":  fmt.Sprintf("swejobs source %s has failed since %s; last error: %s. Its postings are not being watched until it recovers.", sp.name, f.firstFailedAt, msg),
				"cause":   "swejobs " + provider + ": " + msg,
			}); err != nil {
				fmt.Fprintf(os.Stderr, "swejobs: reporting %s: %v\n", sp.name, err)
			}
			// Marked only once it has gone out, so a failed post is tried again next run.
			if err := s.env.postMatrix(room, fmt.Sprintf("swejobs: %s has failed for %s (%s). Its postings are not being watched until it recovers.", sp.name, span, msg), false, swejobsActor); err != nil {
				return err
			}
			_, err = s.db.Exec("update swejobs_sources set alerted = 1 where source = ?", sp.name)
			return err
		}
		return nil
	}

	// A small worker pool; a worker whose source errors stops, like the TS pool.
	var next int
	var wg sync.WaitGroup
	for w := 0; w < min(concurrency, len(specs)); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if next >= len(specs) {
					mu.Unlock()
					return
				}
				sp := specs[next]
				next++
				mu.Unlock()
				if err := one(sp); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	return results, failed, firstErr
}

func runSwejobs(env *Env, args []string, cat *Catalogue) error {
	s := &swejobs{env: env, dry: hasFlag(args, "--dry-run")}
	if err := s.open(); err != nil {
		if s.close != nil {
			s.close()
		}
		return err
	}
	defer s.done()
	return s.run(cat)
}

func (s *swejobs) run(cat *Catalogue) error {
	if !s.settings.Bool("swejobs.enabled") {
		s.env.logf("swejobs: disabled")
		return nil
	}
	b := newBar(s, cat)
	now := s.env.Now()
	results, failed, err := s.collect(cat)
	if err != nil {
		return err
	}

	identCutoff := isoString(now.Add(-identWindowDays * 24 * time.Hour))
	known := func(key string) (bool, error) {
		var one int
		err := s.db.QueryRow("select 1 from swejobs_postings where key = ?", key).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
	knownIdent := func(ident string) (bool, error) {
		var one int
		err := s.db.QueryRow("select 1 from swejobs_postings where ident = ? and first_seen > ? limit 1", ident, identCutoff).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
	record := func(key string, p Posting, status string) error {
		_, err := s.db.Exec("insert or ignore into swejobs_postings (key, ident, company, title, location, url, source, posted_at, status) values (?,?,?,?,?,?,?,?,?)",
			key, Identity(p.Company, p.Title), p.Company, p.Title, p.Location, p.URL, p.Source, db.NullString(p.PostedAt), status)
		return err
	}

	// Direct boards first: when a list and a board both have the job, the board's link
	// and publish time win.
	sort.SliceStable(results, func(i, j int) bool { return listRank[results[i].name] < listRank[results[j].name] })
	type freshPosting struct {
		key string
		p   Posting
	}
	var fresh []freshPosting
	seenThisRun, freshKeys := map[string]bool{}, map[string]bool{}
	seeded := 0
	for _, r := range results {
		for _, raw := range r.postings {
			if !LocationWanted(raw.Location, raw.Title) {
				continue
			}
			p := raw
			p.Company = b.canonical(raw.Company)
			key := CanonicalKey(p.URL)
			ident := Identity(p.Company, p.Title)
			if k, err := known(key); err != nil {
				return err
			} else if k {
				continue
			}
			dup := seenThisRun[ident]
			if !dup {
				if dup, err = knownIdent(ident); err != nil {
					return err
				}
			}
			if dup {
				if err := record(key, p, "duplicate"); err != nil {
					return err
				}
				continue
			}
			if r.seeding {
				seenThisRun[ident] = true
				if err := record(key, p, "seeded"); err != nil {
					return err
				}
				seeded++
				continue
			}
			if real, ok := s.unshorten(p.URL); ok {
				p.URL, key = real, CanonicalKey(real)
				k, err := known(key)
				if err != nil {
					return err
				}
				if k || freshKeys[key] {
					// Recorded under the short link, so it is not followed again.
					if err := record(CanonicalKey(raw.URL), p, "duplicate"); err != nil {
						return err
					}
					continue
				}
			}
			if freshKeys[key] {
				continue
			}
			seenThisRun[ident], freshKeys[key] = true, true
			fresh = append(fresh, freshPosting{key, p})
		}
	}

	var companies []string
	titlesBy := map[string][]string{}
	for _, f := range fresh {
		if _, ok := titlesBy[f.p.Company]; !ok {
			companies = append(companies, f.p.Company)
		}
		titlesBy[f.p.Company] = append(titlesBy[f.p.Company], f.p.Title)
	}
	verdicts := map[string]verdict{}
	for _, c := range companies {
		v, err := b.judge(c, titlesBy[c])
		if err != nil {
			return err
		}
		verdicts[c] = v
	}

	type hit struct {
		p    Posting
		note string
	}
	var hits []hit
	for _, f := range fresh {
		v := verdicts[f.p.Company]
		if v.verdict == "later" {
			continue // not recorded: judged on a later run
		}
		status := "blocked"
		switch v.verdict {
		case "yes":
			hits = append(hits, hit{f.p, v.note})
			status = "notified"
		case "no":
			status = "below_bar"
		}
		if err := record(f.key, f.p, status); err != nil {
			return err
		}
	}

	if len(hits) > 0 || seeded > 0 || len(fresh) > 0 || len(failed) > 0 {
		failList := ""
		if len(failed) > 0 {
			failList = fmt.Sprintf(" (%s)", strings.Join(failed[:min(5, len(failed))], ", "))
		}
		s.env.logf("sources ok %d, failed %d%s; new %d, passed %d, seeded %d, jev %d",
			len(results), len(failed), failList, len(fresh), len(hits), seeded, b.jevCalls)
	}
	return nil
}
