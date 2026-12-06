package recipes

import (
	"fmt"
	"hash/crc32"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
)

const testCatalogue = `{"top":["Google"],"aliases":{"HRT":"Hudson River Trading","Alphabet":"Google"},"boards":[
 {"name":"Stripe","ats":"greenhouse","slug":"stripe"},
 {"name":"Nvidia","ats":"workday","url":"https://nvidia.wd5.myworkdayjobs.com/wday/cxs/nvidia/Site/jobs","pages":2},
 {"name":"Meta","ats":"meta","every":10}
]}`

// boards is the fake internet for swejobs: every job board, list and Meta.
type boards struct {
	mu            sync.Mutex
	simplify      string
	nuft          string
	vansh         string
	speedy        string
	canadian      string
	shortLinks    map[string]string // go.vansh.nyc path -> where it points
	greenhouse    string
	workday       int // status
	metaJobs      string
	eightfoldDown bool   // Eightfold answers 429 to everyone
	sessions      int    // Eightfold sessions handed out
	wdSessions    int    // Workday sessions handed out
	deadSession   string // a Workday session cookie the board now refuses
	cfColdBlocks  int    // Cloudflare challenges this many more visitors without a good __cf_bm
	cfBots        int    // bot __cf_bm cookies handed out
	srv           *fakeServer
}

func (b *boards) set(fn func(b *boards)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	fn(b)
}

func etagged(r seen, body string) (int, string, map[string]string) {
	tag := fmt.Sprintf(`"%08x"`, crc32.ChecksumIEEE([]byte(body)))
	if r.Header.Get("if-none-match") == tag {
		return 304, "", nil
	}
	return 200, body, map[string]string{"ETag": tag}
}

func newBoards(t *testing.T) *boards {
	b := &boards{workday: 429, nuft: "# NUFT\n", simplify: "[]", vansh: "[]", speedy: "# speedyapply\n", canadian: "# Canada\n",
		shortLinks: map[string]string{},
		greenhouse: `{"jobs":[{"title":"Software Engineer Intern","absolute_url":"https://stripe.com/jobs?gh_jid=1","location":{"name":"Toronto"}}]}`,
		metaJobs:   `[{"id":"1","title":"Software Engineer Intern","locations":["Menlo Park, CA"]}]`,
	}
	b.srv = newFake(t, func(r seen) (int, string, map[string]string) {
		b.mu.Lock()
		defer b.mu.Unlock()
		switch r.Host + r.Path {
		case "raw.githubusercontent.com/SimplifyJobs/Summer2027-Internships/dev/.github/scripts/listings.json":
			return etagged(r, b.simplify)
		case "raw.githubusercontent.com/northwesternfintech/2027QuantInternships/main/README.md":
			return 200, b.nuft, nil
		case "raw.githubusercontent.com/vanshb03/Summer2027-Internships/dev/.github/scripts/listings.json":
			return etagged(r, b.vansh)
		case "raw.githubusercontent.com/speedyapply/2027-SWE-College-Jobs/main/README.md":
			return etagged(r, b.speedy)
		case "raw.githubusercontent.com/speedyapply/2027-SWE-College-Jobs/main/INTERN_INTL.md":
			return etagged(r, "# International\n")
		case "raw.githubusercontent.com/negarprh/Canadian-Tech-Internships-2027/main/README.md":
			return etagged(r, b.canadian)
		case "boards-api.greenhouse.io/v1/boards/stripe/jobs":
			return etagged(r, b.greenhouse)
		case "nvidia.wd5.myworkdayjobs.com/wday/cxs/nvidia/Site/jobs":
			if b.workday == 303 {
				return 303, "", map[string]string{"Location": "https://community.workday.com/maintenance-page"}
			}
			if b.workday != 200 {
				return b.workday, "slow down", nil
			}
			cookie := r.Header.Get("cookie")
			if b.deadSession != "" && strings.Contains(cookie, b.deadSession) {
				return 429, "slow down", nil
			}
			var h map[string]string
			if cookie == "" {
				b.wdSessions++
				h = map[string]string{"Set-Cookie": fmt.Sprintf("PLAY_SESSION=w%d; Path=/", b.wdSessions)}
			}
			return 200, `{"jobPostings":[{"title":"Software Engineering Intern","externalPath":"/job/X_1","postedOn":"Posted Today"}]}`, h
		case "adobe.wd5.myworkdayjobs.com/wday/cxs/adobe/Site/jobs":
			// Cloudflare passes a __cf_bm it set on a served page and challenges any other,
			// handing out a new bot cookie each time.
			if cookie := r.Header.Get("cookie"); cookie != "__cf_bm=good" {
				if cookie != "" || b.cfColdBlocks > 0 {
					b.cfColdBlocks--
					b.cfBots++
					return 429, "<!DOCTYPE html>", map[string]string{"cf-mitigated": "challenge", "Set-Cookie": fmt.Sprintf("__cf_bm=bot%d; Path=/", b.cfBots)}
				}
			}
			return 200, `{"jobPostings":[]}`, map[string]string{"Set-Cookie": "__cf_bm=good; Path=/"}
		case "community.workday.com/maintenance-page":
			return 302, "", map[string]string{"Location": "https://static.community.workday.com/maintenance-page.html"}
		case "static.community.workday.com/maintenance-page.html":
			return 200, "<!DOCTYPE html><title>Workday Maintenance</title>", nil
		case "apply.careers.microsoft.com/api/pcsx/search":
			if b.eightfoldDown {
				return 429, "", nil
			}
			// Eightfold turns away a visitor without its session cookie.
			want := fmt.Sprintf("_vs=s%d", b.sessions)
			if b.sessions == 0 || !strings.Contains(r.Header.Get("cookie"), want) {
				b.sessions++
				return 429, "", map[string]string{"Set-Cookie": fmt.Sprintf("_vs=s%d; Domain=microsoft.com; Path=/", b.sessions)}
			}
			return 200, `{"data":{"positions":[{"name":"Software Engineer Intern","positionUrl":"/careers/job/1","locations":["Redmond"]}]}}`, nil
		case "www.metacareers.com/jobsearch/":
			return 200, `<script src="https://static.xx.fbcdn.net/a.js?x=1&amp;y=2"></script>["LSD",[],{"token":"LSD1"},1]`, nil
		case "static.xx.fbcdn.net/a.js":
			return 200, `__d("CareersJobSearchResultsDataQuery_candidate_portalRelayOperation",[],(function(t,n){a.exports="9990001234"}),null);`, nil
		case "www.metacareers.com/graphql":
			q, _ := url.ParseQuery(r.Body)
			if q.Get("doc_id") != "9990001234" {
				return 200, `{"errors":[1]}`, nil
			}
			return 200, `{"data":{"job_search_with_featured_jobs":{"all_jobs":` + b.metaJobs + `}}}` + "\n{}", nil
		}
		if r.Host == "go.vansh.nyc" {
			if to, ok := b.shortLinks[r.Path]; ok {
				return 302, "", map[string]string{"Location": to}
			}
		}
		return 404, "", nil
	})
	return b
}

type swejobsWorld struct {
	te    *testEnv
	b     *boards
	cat   *Catalogue
	now   time.Time
	jev   *fakeJev
	t0    time.Time
	runAt func(min float64) string
}

func newSwejobsWorld(t *testing.T) *swejobsWorld {
	w := &swejobsWorld{b: newBoards(t)}
	w.te = newTestEnv(t, func(seen) (int, string, map[string]string) { return 404, "", nil })
	// The daemon is reached through the same client; send it to the daemon fake.
	w.te.HTTP.Transport = routeDaemon{daemon: mustURL(w.te.DaemonURL), rest: rewrite{target: mustURL(w.b.srv.URL)}}
	w.t0 = time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	w.te.Now = func() time.Time { return w.now }
	w.jev = &fakeJev{configured: true, fn: func(state any, q jev.Questions) (*jev.Result, error) {
		p := map[string]float64{"elite": 0.1, "hot_startup": 0.2, "legacy_enterprise": 0.3, "non_tech": 0.2, "unknown_small": 0.2}
		if strings.Contains(jsonString(state), `"company":"Ramp"`) {
			p = map[string]float64{"elite": 0.3, "hot_startup": 0.6, "legacy_enterprise": 0.05, "non_tech": 0.0, "unknown_small": 0.05}
		}
		return &jev.Result{Answers: jev.Answers{"tier": {Type: "choice", Choice: "hot_startup", Probabilities: p, Confidence: 0.8}}}, nil
	}}
	w.te.Jev = w.jev
	cat, err := ParseCatalogue([]byte(testCatalogue))
	if err != nil {
		t.Fatal(err)
	}
	w.cat = cat
	w.te.set(t, "errors.room", "!errors")
	w.te.set(t, "swejobs.block", []string{"Blocked Co"})
	w.runAt = func(min float64) string {
		t.Helper()
		w.now = w.t0.Add(time.Duration(min * float64(time.Minute)))
		w.te.out.Reset()
		w.te.daemon.reset()
		w.b.srv.reset()
		if err := runSwejobs(w.te.Env, nil, w.cat); err != nil {
			t.Fatalf("run at +%vm: %v", min, err)
		}
		return w.te.out.String()
	}
	return w
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

// routeDaemon keeps loopback daemon calls on the daemon fake and rewrites the rest.
type routeDaemon struct {
	daemon *url.URL
	rest   rewrite
}

func (r routeDaemon) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == r.daemon.Host {
		return http.DefaultTransport.RoundTrip(req)
	}
	return r.rest.RoundTrip(req)
}

func (w *swejobsWorld) status(t *testing.T, key string) string {
	return w.te.str(t, "select status from swejobs_postings where key = ?", key)
}

func (w *swejobsWorld) hosts() []string {
	var out []string
	for _, r := range w.b.srv.requests() {
		out = append(out, r.Method+" "+r.Host+r.Path)
	}
	sort.Strings(out)
	return out
}

func TestSwejobsSeedsThenPostsWithDedupeBarAndETags(t *testing.T) {
	w := newSwejobsWorld(t)
	te := w.te

	// Run 1: every source is new, so its postings are recorded silently.
	out := w.runAt(0)
	if out != "sources ok 8, failed 1 (workday:nvidia); new 0, passed 0, seeded 2, jev 0\n" {
		t.Fatalf("%q", out)
	}
	if len(te.notices()) != 0 {
		t.Fatal("seeding posted")
	}
	if w.status(t, "gh:1") != "seeded" || w.status(t, "url:www.metacareers.com/jobs/1") != "seeded" {
		t.Fatal("not seeded")
	}
	// Meta: page, bundle, GraphQL with the discovered doc_id, which is cached.
	var graph seen
	for _, r := range w.b.srv.requests() {
		if r.Host == "www.metacareers.com" && r.Path == "/graphql" {
			graph = r
		}
		if r.Host == "boards-api.greenhouse.io" && (r.Header.Get("user-agent") != swejobsUA || r.Header.Get("accept") != "application/json, text/html, application/xml, */*" || r.Header.Get("if-none-match") != "") {
			t.Fatal(r.Header)
		}
	}
	if graph.Body != MetaSearchBody("LSD1", "9990001234") || graph.Header.Get("x-fb-lsd") != "LSD1" || graph.Header.Get("content-type") != "application/x-www-form-urlencoded" || graph.Header.Get("user-agent") != MetaBrowserUA {
		t.Fatalf("%#v", graph)
	}
	if te.str(t, "select etag from swejobs_sources where source='meta:meta'") != "9990001234" {
		t.Fatal("doc_id not cached")
	}
	if te.str(t, "select next_at from swejobs_sources where source='meta:meta'") != "2026-09-24T12:09:30.000Z" {
		t.Fatal("meta interval")
	}
	if te.str(t, "select next_at from swejobs_sources where source='workday:nvidia'") != "2026-09-24T12:05:00.000Z" {
		t.Fatal("429 backoff")
	}

	// Run 2: new postings on the lists. Stripe is unchanged (304), Meta and Workday wait.
	w.b.set(func(b *boards) {
		b.simplify = mustJSON([]any{
			map[string]any{"company_name": "Stripe", "title": "Software Engineer Intern", "url": "https://simplify.jobs/p/stripe", "active": true, "is_visible": true, "terms": []string{"Summer 2027"}, "category": "Software"},
			map[string]any{"company_name": "Ramp", "title": "Software Engineer Intern", "url": "https://jobs.ashbyhq.com/ramp/abc?utm_source=simplify", "active": true, "is_visible": true, "terms": []string{"Summer 2027"}, "category": "Software", "locations": []string{"NYC"}, "date_posted": float64(w.t0.Add(-2 * time.Minute).Unix())},
			map[string]any{"company_name": "HRT", "title": "Quant Developer Intern", "url": "https://hrt.example/1", "active": true, "is_visible": true, "terms": []string{"Summer 2027"}, "category": "Quant"},
			map[string]any{"company_name": "Blocked Co", "title": "Software Engineer Intern", "url": "https://blocked.example/1", "active": true, "is_visible": true, "terms": []string{"Summer 2027"}, "category": "Software"},
		})
		b.nuft = "## Alphabet\n|Role|Links|\n|SWE|[✅ Summer](https://careers.google.com/x)|\n"
	})
	out = w.runAt(2)
	if out != "bar: Hudson River Trading p=0.30 -> no\nbar: Ramp p=0.90 -> yes\nsources ok 7, failed 0; new 4, passed 2, seeded 0, jev 2\n" &&
		out != "bar: Ramp p=0.90 -> yes\nbar: Hudson River Trading p=0.30 -> no\nsources ok 7, failed 0; new 4, passed 2, seeded 0, jev 2\n" {
		t.Fatalf("%q", out)
	}
	for _, h := range w.hosts() {
		if strings.Contains(h, "metacareers") || strings.Contains(h, "nvidia") {
			t.Fatalf("polled %s before its time", h)
		}
	}
	for _, r := range w.b.srv.requests() {
		if r.Host == "boards-api.greenhouse.io" && r.Header.Get("if-none-match") == "" {
			t.Fatal("greenhouse poll not conditional")
		}
	}
	// Postings that pass the bar wait in the table for the Jobs page; nothing goes to Matrix.
	if n := te.notices(); len(n) != 0 {
		t.Fatalf("posted to Matrix: %v", n)
	}
	for key, status := range map[string]string{
		"url:simplify.jobs/p/stripe": "duplicate",
		"ashby:abc":                  "notified",
		"url:hrt.example/1":          "below_bar",
		"url:blocked.example/1":      "blocked",
		"url:careers.google.com/x":   "notified",
	} {
		if got := w.status(t, key); got != status {
			t.Errorf("%s = %q, want %q", key, got, status)
		}
	}
	if te.str(t, "select company from swejobs_postings where key='url:hrt.example/1'") != "Hudson River Trading" {
		t.Fatal("alias not folded")
	}
	if te.count(t, "select count(*) from swejobs_companies") != 2 {
		t.Fatal("verdicts not cached")
	}
	if b, _ := os.ReadFile(filepath.Join(te.Home, "decisions.jsonl")); strings.Count(string(b), `"site":"swejobs.company"`) != 2 {
		t.Fatal(string(b))
	}

	// Run 3: Meta is due and uses the cached doc_id; Simplify answers 304.
	w.b.set(func(b *boards) {
		b.metaJobs = `[{"id":"1","title":"Software Engineer Intern","locations":["Menlo Park, CA"]},{"id":"2","title":"Production Engineering Intern","locations":["Menlo Park, CA"]}]`
	})
	w.runAt(11)
	for _, h := range w.hosts() {
		if strings.Contains(h, "fbcdn") {
			t.Fatal("rediscovered the doc_id")
		}
	}
	if n := te.notices(); len(n) != 0 {
		t.Fatalf("posted to Matrix: %v", n)
	}
	if te.str(t, "select count(*) from swejobs_postings where status = 'notified' and company = 'Meta'") != "1" {
		t.Fatal("Meta's new posting not passed")
	}
	if w.jev.states != nil && len(w.jev.states) != 2 {
		t.Fatal("re-judged a cached company")
	}
	if te.str(t, "select fails from swejobs_sources where source='workday:nvidia'") != "2" {
		t.Fatal("workday not retried after its backoff")
	}

	// Run 4: workday has failed for an hour: one alert. Run 5: no second alert.
	w.runAt(61)
	n := te.notices()
	if len(n) != 1 || n[0]["text"] != "swejobs: workday:nvidia has failed for an hour (HTTP 429). Its postings are not being watched until it recovers." || n[0]["source"] != swejobsActor {
		t.Fatalf("%v", n)
	}
	// ...and the same outage goes to the daemon's incident tracker, which opens a fix task.
	var incidents []string
	for _, r := range te.daemon.requests() {
		if r.Path == "/incidents" {
			incidents = append(incidents, r.Body)
		}
	}
	if len(incidents) != 1 || !strings.Contains(incidents[0], `"key":"swejobs:source:workday:nvidia"`) {
		t.Fatalf("incidents = %v", incidents)
	}
	w.runAt(125)
	if len(te.notices()) != 0 {
		t.Fatal("alerted twice")
	}

	// Run 6: workday recovers; its first good poll seeds silently (both pages, POSTed).
	w.b.set(func(b *boards) { b.workday = 200 })
	out = w.runAt(200)
	if len(te.notices()) != 0 || !strings.Contains(out, "seeded 1") {
		t.Fatalf("%q", out)
	}
	var bodies []string
	for _, r := range w.b.srv.requests() {
		if r.Host == "nvidia.wd5.myworkdayjobs.com" {
			bodies = append(bodies, r.Method+" "+r.Header.Get("content-type")+" "+r.Body)
		}
	}
	if strings.Join(bodies, "|") != `POST application/json {"appliedFacets":{},"limit":20,"offset":0,"searchText":"intern"}|POST application/json {"appliedFacets":{},"limit":20,"offset":20,"searchText":"intern"}` {
		t.Fatal(bodies)
	}
	if te.str(t, "select alerted from swejobs_sources where source='workday:nvidia'") != "0" || te.str(t, "select first_failed_at from swejobs_sources where source='workday:nvidia'") != "" {
		t.Fatal("failure state not cleared")
	}
}

func TestSwejobsWorkdayMaintenanceWaitsLongerToAlert(t *testing.T) {
	w := newSwejobsWorld(t)
	te := w.te
	w.b.set(func(b *boards) { b.workday = 303 })
	w.runAt(0)
	if e := te.str(t, "select last_error from swejobs_sources where source='workday:nvidia'"); e != workdayMaintenance {
		t.Fatalf("last_error = %q", e)
	}
	w.runAt(61)
	if len(te.notices()) != 0 {
		t.Fatal("alerted on routine maintenance")
	}
	w.runAt(12*60 + 1)
	n := te.notices()
	if len(n) != 1 || n[0]["text"] != "swejobs: workday:nvidia has failed for 12 hours (Workday is down for maintenance). Its postings are not being watched until it recovers." {
		t.Fatalf("%v", n)
	}
}

func TestSwejobsDryRunAndDisabled(t *testing.T) {
	w := newSwejobsWorld(t)
	w.now = w.t0
	if err := runSwejobs(w.te.Env, []string{"--dry-run"}, w.cat); err != nil {
		t.Fatal(err)
	}
	if w.te.count(t, "select count(*) from swejobs_sources") != 0 || w.te.count(t, "select count(*) from swejobs_postings") != 0 {
		t.Fatal("dry run wrote state")
	}
	if !strings.Contains(w.te.out.String(), "workday:nvidia: HTTP 429\n") {
		t.Fatal(w.te.out.String())
	}
	w.te.set(t, "swejobs.enabled", false)
	w.te.out.Reset()
	if err := runSwejobs(w.te.Env, nil, w.cat); err != nil || w.te.out.String() != "swejobs: disabled\n" {
		t.Fatal(err, w.te.out.String())
	}
}

func TestBarBudgetAndUnconfiguredJev(t *testing.T) {
	w := newSwejobsWorld(t)
	s := &swejobs{env: w.te.Env}
	if err := s.open(); err != nil {
		t.Fatal(err)
	}
	b := newBar(s, w.cat)
	b.jevCalls = jevPerRun
	if v, _ := b.judge("Somebody", []string{"x"}); v.verdict != "later" {
		t.Fatal(v)
	}
	if v, _ := b.judge("Stripe Inc.", nil); v.verdict != "yes" {
		t.Fatal(v)
	}
	if b.canonical("hrt") != "Hudson River Trading" || b.canonical("stripe") != "Stripe" || b.canonical("Nobody") != "Nobody" {
		t.Fatal("canonical")
	}
	b.jev = &fakeJev{}
	b.jevCalls = 0
	if v, _ := b.judge("Somebody", nil); v.verdict != "no" {
		t.Fatal(v)
	}
	w.te.DB.Exec("insert into swejobs_companies (norm, name, verdict, p) values ('cached', 'Cached', 1, 0.9)")
	if v, _ := b.judge("Cached", nil); v.verdict != "yes" {
		t.Fatal(v)
	}
}

func TestEmbeddedCatalogueLoads(t *testing.T) {
	cat, err := LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Boards) < 100 || len(cat.Top) == 0 || len(cat.Aliases) == 0 || cat.Aliases[0][0] != "HRT" {
		t.Fatalf("%d boards, aliases %v", len(cat.Boards), cat.Aliases[:1])
	}
	ids := map[string]bool{}
	for _, b := range cat.Boards {
		if ids[BoardID(b)] {
			t.Errorf("duplicate board id %s", BoardID(b))
		}
		ids[BoardID(b)] = true
		if b.ATS != "meta" && len(BoardRequests(b)) == 0 {
			t.Errorf("%s has no requests", b.Name)
		}
	}
}

// Boards a company has left answer 404 for good, so a stale entry fails every poll.
func TestCatalogueFollowsMovedBoards(t *testing.T) {
	cat, err := LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	moved := map[string]string{"Old Mission": "ashby:old-mission-capital"}
	for _, b := range cat.Boards {
		if want, ok := moved[b.Name]; ok {
			if BoardID(b) != want {
				t.Errorf("%s is %s, want %s", b.Name, BoardID(b), want)
			}
			delete(moved, b.Name)
		}
	}
	for name := range moved {
		t.Errorf("%s missing from the catalogue", name)
	}

	// Merged away: the old board is gone and its roles are on the parent's.
	merged := map[string]string{"xAI": "SpaceX"}
	for _, b := range cat.Boards {
		if _, ok := merged[b.Name]; ok {
			t.Errorf("%s still polls %s", b.Name, BoardID(b))
		}
	}
	for name, parent := range merged {
		found := false
		for _, a := range cat.Aliases {
			if a[0] == name && a[1] == parent {
				found = true
			}
		}
		if !found {
			t.Errorf("%s is not an alias of %s", name, parent)
		}
	}

	// Closed: the board is gone and nothing replaced it, but community list postings
	// still need the name to pass the bar.
	closed := []string{"Cursor"}
	for _, b := range cat.Boards {
		if slices.Contains(closed, b.Name) {
			t.Errorf("%s still polls %s", b.Name, BoardID(b))
		}
	}
	for _, name := range closed {
		if !slices.Contains(cat.Top, name) {
			t.Errorf("%s is not in the top list", name)
		}
	}
}

// A paged Eightfold board ranked by relevance needs every page each poll to catch a new
// posting, which is the load that got Microsoft's board rate-limited.
func TestPagedEightfoldBoardsSortByDate(t *testing.T) {
	cat, err := LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range cat.Boards {
		if b.ATS == "eightfold" && b.Pages > 1 && !strings.Contains(b.URL, "sort_by=timestamp") {
			t.Errorf("%s fetches %d pages but does not sort by date", b.Name, b.Pages)
		}
	}
}

// A board with Every set has rate-limited us before. Meta answered 429 at six requests an
// hour and Microsoft after two days of it, so such a board gets at most two an hour.
func TestRateLimitedBoardsStayUnderTwoRequestsAnHour(t *testing.T) {
	cat, err := LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range cat.Boards {
		if b.ATS == "meta" && b.Every == 0 {
			t.Errorf("%s has no poll interval", b.Name)
		}
		if b.Every == 0 {
			continue
		}
		reqs := max(1, len(BoardRequests(b)))
		if perHour := float64(reqs) * 60 / float64(b.Every); perHour > 2 {
			t.Errorf("%s makes %.0f requests an hour", b.Name, perHour)
		}
	}
}

// A rate-limited board that answers 429 is not asked sooner than its interval: LinkedIn's
// hourly board was retried at 5, 10 and 20 minutes and stayed blocked.
func TestRateLimitedBoardKeepsItsIntervalAfterA429(t *testing.T) {
	w := newSwejobsWorld(t)
	cat, err := ParseCatalogue([]byte(`{"boards":[{"name":"Microsoft","ats":"eightfold","url":"https://apply.careers.microsoft.com/api/pcsx/search?domain=microsoft.com&query=intern&start=0&sort_by=timestamp","every":60}]}`))
	if err != nil {
		t.Fatal(err)
	}
	w.cat = cat
	w.b.set(func(b *boards) { b.eightfoldDown = true })
	var polls []float64
	for _, min := range []float64{0, 5, 10, 20, 40, 59, 60, 61, 80, 119, 120} {
		w.runAt(min)
		for _, r := range w.b.srv.requests() {
			if r.Host == "apply.careers.microsoft.com" {
				polls = append(polls, min)
			}
		}
	}
	if fmt.Sprint(polls) != "[0 60 120]" {
		t.Fatalf("polled at %v", polls)
	}
	if got := w.te.str(t, "select next_at from swejobs_sources where source = 'eightfold:microsoft'"); got != "2026-09-24T14:59:30.000Z" {
		t.Fatalf("next_at %s", got)
	}
}

func TestEightfoldKeepsItsSessionCookieAcrossPolls(t *testing.T) {
	w := newSwejobsWorld(t)
	cat, err := ParseCatalogue([]byte(`{"boards":[{"name":"Microsoft","ats":"eightfold","url":"https://apply.careers.microsoft.com/api/pcsx/search?domain=microsoft.com&query=intern&start=0&sort_by=timestamp","every":60}]}`))
	if err != nil {
		t.Fatal(err)
	}
	w.cat = cat
	board := func() []seen {
		var out []seen
		for _, r := range w.b.srv.requests() {
			if r.Host == "apply.careers.microsoft.com" {
				out = append(out, r)
			}
		}
		return out
	}

	// First contact: the 429 hands out a session, and the retry with it gets through.
	w.runAt(0)
	if got := w.te.str(t, "select coalesce(last_error, 'ok') from swejobs_sources where source = 'eightfold:microsoft'"); got != "ok" {
		t.Fatalf("run at +0m: %s", got)
	}
	if reqs := board(); len(reqs) != 2 || reqs[1].Header.Get("cookie") != "_vs=s1" {
		t.Fatalf("first poll: %+v", reqs)
	}
	// An hour later, a new process sends the stored cookie and needs one request.
	w.runAt(60)
	if got := w.te.str(t, "select coalesce(last_error, 'ok') from swejobs_sources where source = 'eightfold:microsoft'"); got != "ok" {
		t.Fatalf("run at +60m: %s", got)
	}
	if reqs := board(); len(reqs) != 1 || reqs[0].Header.Get("cookie") != "_vs=s1" {
		t.Fatalf("second poll: %+v", reqs)
	}
}

func TestWorkdayStartsANewSessionWhenTheStoredOneIsRefused(t *testing.T) {
	w := newSwejobsWorld(t)
	w.b.set(func(b *boards) { b.workday = 200 })
	session := func() string {
		return w.te.str(t, "select cookies from swejobs_sources where source = 'workday:nvidia'")
	}
	w.runAt(0)
	if got := session(); got != "PLAY_SESSION=w1" {
		t.Fatalf("stored cookies after first poll: %q", got)
	}

	// The board now refuses that session without handing out a new one.
	w.b.set(func(b *boards) { b.deadSession = "PLAY_SESSION=w1" })
	w.runAt(1)
	if got := w.te.str(t, "select coalesce(last_error, 'ok') from swejobs_sources where source = 'workday:nvidia'"); got != "ok" {
		t.Fatalf("run at +1m: %s", got)
	}
	if got := session(); got != "PLAY_SESSION=w2" {
		t.Fatalf("stored cookies after refused session: %q", got)
	}
}

func TestWorkdayDropsCloudflareChallengeCookies(t *testing.T) {
	w := newSwejobsWorld(t)
	cat, err := ParseCatalogue([]byte(`{"boards":[{"name":"Adobe","ats":"workday","url":"https://adobe.wd5.myworkdayjobs.com/wday/cxs/adobe/Site/jobs"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	w.cat = cat
	state := func() (string, string) {
		return w.te.str(t, "select coalesce(last_error, 'ok') from swejobs_sources where source = 'workday:adobe'"),
			w.te.str(t, "select coalesce(cookies, '') from swejobs_sources where source = 'workday:adobe'")
	}
	w.b.set(func(b *boards) { b.cfColdBlocks = 1 })
	w.runAt(0)
	if e, c := state(); e != cloudflareChallenge || c != "" {
		t.Fatalf("challenged first visit: %s, cookies %q", e, c)
	}
	// Not a rate limit: tried again the next minute, as a new visitor.
	w.runAt(1)
	if e, c := state(); e != "ok" || c != "__cf_bm=good" {
		t.Fatalf("run at +1m: %s, cookies %q", e, c)
	}
	// A challenge to the stored session drops it and tries once as a new visitor.
	if _, err := w.te.DB.Exec("update swejobs_sources set cookies = '__cf_bm=bot0' where source = 'workday:adobe'"); err != nil {
		t.Fatal(err)
	}
	w.runAt(2)
	if e, c := state(); e != "ok" || c != "__cf_bm=good" {
		t.Fatalf("run at +2m: %s, cookies %q", e, c)
	}
}

// via marks each request it carries, to show which client sent it.
type via struct{ next http.RoundTripper }

func (v via) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("X-Via", "boards")
	return v.next.RoundTrip(req)
}

// Job boards are fetched with Env.Boards, the Chrome-handshake client that Cloudflare
// lets through.
func TestBoardsAreFetchedWithTheBoardsClient(t *testing.T) {
	w := newSwejobsWorld(t)
	w.b.set(func(b *boards) { b.workday = 200 })
	w.te.Boards = &http.Client{Transport: via{rewrite{target: mustURL(w.b.srv.URL)}}}
	w.runAt(0)
	reqs := w.b.srv.requests()
	if len(reqs) == 0 {
		t.Fatal("no board requests")
	}
	for _, r := range reqs {
		if r.Header.Get("X-Via") != "boards" && r.Host != "go.vansh.nyc" {
			t.Errorf("%s%s sent without the boards client", r.Host, r.Path)
		}
	}
}

func TestMergeCookies(t *testing.T) {
	set := []*http.Cookie{{Name: "b", Value: "3"}, {Name: "c", Value: "4"}, {Name: "a", MaxAge: -1}}
	if got := mergeCookies("a=1; b=2", set); got != "b=3; c=4" {
		t.Fatalf("%q", got)
	}
	if got := mergeCookies("", nil); got != "" {
		t.Fatalf("%q", got)
	}
}

// Simplify listings used to be dropped by their term tags. The first run after that
// changed re-seeds the list, so its backlog is recorded quietly instead of posted.
func TestSimplifyReseedsOnceAfterTermsStopMattering(t *testing.T) {
	w := newSwejobsWorld(t)
	w.runAt(0)
	if _, err := w.te.DB.Exec("delete from swejobs_migrations"); err != nil {
		t.Fatal(err)
	}
	listing := func(title, url string) map[string]any {
		return map[string]any{"company_name": "Stripe", "title": title, "url": url, "active": true, "is_visible": true, "terms": []string{"N/A"}, "category": "Software", "locations": []string{"Seattle, WA"}}
	}
	old := listing("Software Engineer Intern, Payments", "https://simplify.jobs/p/old")
	w.b.set(func(b *boards) { b.simplify = mustJSON([]any{old}) })
	w.runAt(1)
	if w.status(t, "url:simplify.jobs/p/old") != "seeded" || len(w.te.notices()) != 0 {
		t.Fatalf("backlog posted: %v", w.te.notices())
	}
	w.b.set(func(b *boards) {
		b.simplify = mustJSON([]any{old, listing("Software Engineer Intern, Billing", "https://simplify.jobs/p/new")})
	})
	w.runAt(2)
	if w.status(t, "url:simplify.jobs/p/new") != "notified" {
		t.Fatal(w.status(t, "url:simplify.jobs/p/new"))
	}
}

func TestOneJobOnSeveralListsIsPassedOnce(t *testing.T) {
	w := newSwejobsWorld(t)
	w.runAt(0)
	simplify := func(title, url string) map[string]any {
		return map[string]any{"company_name": "Stripe, Inc.", "title": title, "url": url, "active": true, "is_visible": true, "category": "Software", "locations": []string{"Seattle, WA"}}
	}
	vansh := func(company, title, url string) map[string]any {
		return map[string]any{"company_name": company, "title": title, "url": url, "active": true, "is_visible": true, "locations": []string{"NYC"}, "season": "Summer"}
	}
	w.b.set(func(b *boards) {
		b.simplify = mustJSON([]any{simplify("Software Engineering Intern, Payments - Summer 2027", "https://job-boards.greenhouse.io/stripe/jobs/77")})
		b.vansh = mustJSON([]any{
			// Spelled differently, behind a short link to the same Greenhouse job.
			vansh("Stripe", "SWE Intern, Payments", "https://go.vansh.nyc/a1"),
			// Only on this list: passed, with the real link.
			vansh("Stripe", "Backend Engineer Intern", "https://go.vansh.nyc/b2"),
		})
		b.shortLinks["/a1"] = "https://job-boards.greenhouse.io/stripe/jobs/77?gh_src=vansh"
		b.shortLinks["/b2"] = "https://jobs.ashbyhq.com/stripe/b2b2"
		b.speedy = "### Other\n\n| Company | Position | Location | Posting | Age |\n|---|---|---|---|---|\n" +
			`| <a href="https://stripe.com"><strong>Stripe</strong></a> | Software Engineer - Intern, Payments (2027 Start) | Seattle, WA | <a href="https://stripe.com/jobs/listing/x/77"><img src="apply.png" alt="Apply"/></a> | 0d |` + "\n"
	})
	w.runAt(1)
	for key, status := range map[string]string{
		"gh:77":                            "notified",
		"url:go.vansh.nyc/a1":              "duplicate",
		"ashby:b2b2":                       "notified",
		"url:stripe.com/jobs/listing/x/77": "duplicate",
	} {
		if got := w.status(t, key); got != status {
			t.Errorf("%s = %q, want %q", key, got, status)
		}
	}
	if got := w.te.count(t, "select count(*) from swejobs_postings where status = 'notified'"); got != 2 {
		t.Fatalf("passed %d postings, want 2", got)
	}
	if got := w.te.str(t, "select url from swejobs_postings where key = 'ashby:b2b2'"); got != "https://jobs.ashbyhq.com/stripe/b2b2" {
		t.Fatalf("stored %q, not the real link", got)
	}
	// Short links already recorded are not followed again.
	w.b.set(func(b *boards) { b.vansh = strings.Replace(b.vansh, "Payments", "Payments ", 1) })
	w.runAt(2)
	for _, h := range w.hosts() {
		if h == "go.vansh.nyc" {
			t.Fatal("followed a known short link again")
		}
	}
}

func TestStoredIdentitiesAreRecomputedOnce(t *testing.T) {
	w := newSwejobsWorld(t)
	w.runAt(0)
	if _, err := w.te.DB.Exec(`insert into swejobs_postings (key, ident, company, title, url, source, first_seen, status)
		values ('url:x.example/1', 'stripe|software engineering intern - summer 2027', 'Stripe', 'Software Engineering Intern - Summer 2027', 'https://x.example/1', 'simplify', ?, 'notified')`, isoString(w.t0)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.te.DB.Exec("delete from swejobs_migrations where name = 'normalized-identity'"); err != nil {
		t.Fatal(err)
	}
	// The same job, spelled another way on a list, a day later.
	w.b.set(func(b *boards) {
		b.vansh = mustJSON([]any{map[string]any{"company_name": "Stripe", "title": "Software Engineer Intern", "url": "https://y.example/1", "active": true, "is_visible": true}})
	})
	w.runAt(24 * 60)
	if got := w.te.str(t, "select ident from swejobs_postings where key = 'url:x.example/1'"); got != "stripe|software engineer intern" {
		t.Fatalf("ident = %q", got)
	}
	if got := w.status(t, "url:y.example/1"); got != "duplicate" {
		t.Fatalf("status = %q", got)
	}
}
