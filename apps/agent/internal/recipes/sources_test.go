package recipes

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func parse(t *testing.T, b Board, text string, now time.Time) []Posting {
	t.Helper()
	ps, err := ParseBoard(b, text, now)
	if err != nil {
		t.Fatalf("ParseBoard(%s): %v", b.ATS, err)
	}
	return ps
}

func TestTitleWanted(t *testing.T) {
	for _, s := range []string{
		"Software Engineering Intern, iOS",
		"Software Engineer Internship, Frontend",
		"Quantitative Trader Intern",
		"Machine Learning Engineer Intern (Summer 2027)",
		"Software Engineering Intern, 2028 Grads",
		"SWE Co-op - Winter 2027",
		"Quantitative Trading Analyst Intern",
		"Software Engineer Intern (Security/Government)",
		"Distributed Systems Software Engineer Intern - Energy Engineering",
		"Forward Deployed Engineer Intern",
		"Data Engineer Intern",
		"Research Engineer Intern, Frontier Speculative Decoding (Summer 2027)",
		"Entry-Level C++ Software Engineer Intern",
		"Machine Learning Research Intern (Summer 2027)",
		"Production Engineering Intern",
		"Software Engineer Intern - Backtesting Platform",
		"Software Engineer Intern, Test Infrastructure",
	} {
		if !TitleWanted(s) {
			t.Errorf("want %q", s)
		}
	}
	for _, s := range []string{
		"Software Engineer, International", // not an internship
		"Internal Tools Engineer",
		"Software Engineering Intern (Summer 2026)", // last cycle
		"Hardware Engineering Intern",
		"Product Designer, Internship",
		"Marketing Intern",
		"University Grad | Customer Experience Associate",
		"Product Security Engineer, Intern (Summer 2027)",
		"Security Engineer Intern, 2027 Summer U.S.",
		"Data Scientist Intern, Product Analytics (Summer 2027)",
		"Summer 2027 - Data Science Intern (R6324)",
		"Quality & Reliability Engineering Intern",
		"Software Engineering Intern, AI Agent Test Development - 2027",
		"Software Development Engineer in Test Intern",
		"Research Scientist Intern, AI Alignment",
		"Thermal Engineering Intern",
		"Display Engineering Intern",
		"ASIC Engineering Intern, Design Verification (Silicon Engineering)",
		"Firmware Engineering Intern [Winter 2027]",
		"IT Engineer Intern - Early Careers",
		"Business Analytics AI Co-op with Drexel University",
		"Trading Operations Co-op with Drexel University",
		"Solution Engineering INTERN",
		"UX Engineering Intern (San Francisco)",
		"Micro-Intern: Research Technology Developer (IAP)",
		"High School Internship, Software Engineering",
		"AI Consulting Associate Program Product Owner Intern",
		"Research Intern - Machine Learning at MSR NYC",
		"Stagiaire en recherche - apprentissage automatique; Research Intern - Machine Learning",
		"Systems Engineer Intern - Autonomous Vehicle Networks & Diagnostics",
		"Deployment Engineering Intern",
		"Production Systems Engineering Intern",
		"Software Engineering Fellowship",
	} {
		if TitleWanted(s) {
			t.Errorf("do not want %q", s)
		}
	}
}

func TestGradOnly(t *testing.T) {
	for _, s := range []string{
		"2027 Summer Intern, MS/PhD, Software Engineer, Onboard Developer Platform",
		"Research Scientist Intern, Robotics - Meta Superintelligence Labs (PhD)",
		"PhD Data Scientist, Intern",
		"Master's Machine Learning Internship 2027 (USA)",
		"Data Scientist Product MS Intern, 2027",
		"Firmware Engineer Intern - M.S. - Summer 2027",
		"Software Engineering Intern (Ph.D.)",
		"Machine Learning Intern, Masters",
	} {
		if !GradOnly(s) {
			t.Errorf("grad only: %q", s)
		}
	}
	for _, s := range []string{
		"Forward Deployed Engineering Intern, BS/MS, 2027",
		"2027 Summer Intern, BS, Software Engineering, Labeling",
		"Software Engineering Intern (Bachelor's/Master's)",
		"Software Engineering Intern, 2028 Grads",
		"Systems Engineer Intern",
		"Platform Engineer Intern, Messaging",
	} {
		if GradOnly(s) {
			t.Errorf("open to undergrads: %q", s)
		}
	}
	if TitleWanted("PhD Research Intern - Programming Systems") {
		t.Error("PhD research intern wanted")
	}
}

func simplifyBase(extra map[string]any) map[string]any {
	m := map[string]any{"active": true, "is_visible": true, "terms": []string{"Summer 2027"}, "category": "Software", "date_posted": 1790000000, "locations": []string{"NYC"}}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestParseSimplifyDropsGradOnlyDegrees(t *testing.T) {
	ps, err := ParseSimplify(mustJSON([]any{
		simplifyBase(map[string]any{"company_name": "Rivian", "title": "Software Engineer Intern Co-op - Applied AI", "url": "https://a.example/1", "degrees": []string{"Master's", "PhD"}}),
		simplifyBase(map[string]any{"company_name": "Ramp", "title": "Software Engineer Intern", "url": "https://a.example/2", "degrees": []string{"Bachelor's", "Master's"}}),
		simplifyBase(map[string]any{"company_name": "Hex", "title": "Product Engineer Intern", "url": "https://a.example/3", "degrees": []string{}}),
	}))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range ps {
		got = append(got, p.Company)
	}
	if !reflect.DeepEqual(got, []string{"Ramp", "Hex"}) {
		t.Fatal(got)
	}
}

func TestCanonicalKey(t *testing.T) {
	cases := map[string]string{
		"https://boards.greenhouse.io/stripe/jobs/123456?gh_src=abc":                                "gh:123456",
		"https://stripe.com/jobs/listing/x?gh_jid=123456":                                           "gh:123456",
		"https://jobs.ashbyhq.com/ramp/b66be397-240b-41a6-9b05-493299b270a9?utm_source=simplify":    "ashby:b66be397-240b-41a6-9b05-493299b270a9",
		"https://jobs.lever.co/palantir/abc-def/apply":                                              "lever:abc-def",
		"https://example.com/careers/42/?utm_campaign=x&id=7":                                       "url:example.com/careers/42?id=7",
		"https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite/job/US-CA-Santa-Clara/X_JR1": "wd:nvidia:X_JR1",
		"/relative/path": "url:/relative/path",
		"https://Example.com/a?b=1&A=2&_x=3&a=0&src=z&q=a+b%21": "url:example.com/a?_x=3&a=0&A=2&b=1&q=a+b%21",
	}
	for in, want := range cases {
		if got := CanonicalKey(in); got != want {
			t.Errorf("CanonicalKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormCompanyAndIdentity(t *testing.T) {
	if got := NormCompany("Citadel LLC"); got != "citadel" {
		t.Error(got)
	}
	if got := NormCompany("The D. E. Shaw Group"); got != "d e shaw" {
		t.Error(got)
	}
	if Identity("Ramp Inc.", "Software  Engineering Intern") != Identity("ramp", "software engineering intern") {
		t.Error("identity differs")
	}
}

func TestParseBoardAshbyGreenhouseLever(t *testing.T) {
	ashby := parse(t, Board{Name: "Ramp", ATS: "ashby", Slug: "ramp"}, mustJSON(map[string]any{"jobs": []any{
		map[string]any{"title": "Software Engineering Intern, iOS", "jobUrl": "https://jobs.ashbyhq.com/ramp/b66", "location": "New York", "publishedAt": "2026-09-24T01:01:49.394+00:00", "isListed": true},
		map[string]any{"title": "Senior Product Marketing Manager", "jobUrl": "https://jobs.ashbyhq.com/ramp/cdc", "publishedAt": "2026-08-06T19:42:50Z"},
		map[string]any{"title": "Software Engineering Intern, Hidden", "jobUrl": "https://jobs.ashbyhq.com/ramp/zzz", "isListed": false},
	}}), time.Now())
	want := []Posting{{Company: "Ramp", Title: "Software Engineering Intern, iOS", Location: "New York", URL: "https://jobs.ashbyhq.com/ramp/b66", PostedAt: "2026-09-24T01:01:49.394Z", Source: "ashby:ramp"}}
	if !reflect.DeepEqual(ashby, want) {
		t.Fatalf("ashby %#v", ashby)
	}
	gh := parse(t, Board{Name: "Stripe", ATS: "greenhouse", Slug: "stripe"}, mustJSON(map[string]any{"jobs": []any{
		map[string]any{"title": "Software Engineer, Intern", "absolute_url": "https://stripe.com/jobs?gh_jid=1", "location": map[string]any{"name": "Toronto"}, "first_published": "2026-09-01T00:00:00-04:00"},
	}}), time.Now())
	if gh[0].PostedAt != "2026-09-01T04:00:00.000Z" {
		t.Fatal(gh[0].PostedAt)
	}
	lever := parse(t, Board{Name: "Palantir", ATS: "lever", Slug: "palantir"}, mustJSON([]any{
		map[string]any{"text": "Software Engineer Intern - Infrastructure", "hostedUrl": "https://jobs.lever.co/palantir/x", "categories": map[string]any{"location": "New York, NY"}, "createdAt": 1790000000000},
	}), time.Now())
	if lever[0].Location != "New York, NY" || lever[0].PostedAt != "2026-09-21T14:13:20.000Z" {
		t.Fatalf("%#v", lever[0])
	}
}

func TestParseBoardWorkday(t *testing.T) {
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	wd := parse(t, Board{Name: "Nvidia", ATS: "workday", URL: "https://nvidia.wd5.myworkdayjobs.com/wday/cxs/nvidia/NVIDIAExternalCareerSite/jobs"}, mustJSON(map[string]any{
		"jobPostings": []any{map[string]any{"title": "Software Engineering Intern - Summer 2027", "externalPath": "/job/US-CA-Santa-Clara/Software-Intern_JR1", "locationsText": "Santa Clara, CA", "postedOn": "Posted Today"}},
	}), now)
	if wd[0].URL != "https://nvidia.wd5.myworkdayjobs.com/NVIDIAExternalCareerSite/job/US-CA-Santa-Clara/Software-Intern_JR1" {
		t.Fatal(wd[0].URL)
	}
	if wd[0].PostedAt != isoString(now) {
		t.Fatal(wd[0].PostedAt)
	}
	if got := WorkdayPosted("Posted 3 Days Ago", now); got != "2026-09-21T12:00:00.000Z" {
		t.Fatal(got)
	}
	if got := WorkdayPosted("Posted 30+ Days Ago", now); got != "2026-08-25T12:00:00.000Z" {
		t.Fatal(got)
	}
	if got := WorkdayPosted("Posted Yesterday", now); got != "2026-09-23T12:00:00.000Z" {
		t.Fatal(got)
	}
}

func TestParseSimplifyActiveVisibleOnly(t *testing.T) {
	rows, err := ParseSimplify(mustJSON([]any{
		map[string]any{"company_name": "Google", "title": "Software Engineering Intern", "active": true, "is_visible": true, "terms": []string{"Summer 2027"}, "category": "Software", "url": "https://g.co/1", "locations": []string{"NYC"}, "date_posted": 1790000000},
		map[string]any{"company_name": "Google", "title": "SWE Intern", "active": true, "is_visible": false, "terms": []string{"Summer 2027"}, "category": "Software", "url": "https://g.co/2"},
		map[string]any{"company_name": "Google", "title": "Hardware Intern", "active": true, "is_visible": true, "terms": []string{"Summer 2027"}, "category": "Hardware", "url": "https://g.co/3"},
		map[string]any{"company_name": "Google", "title": "SWE Intern", "active": false, "is_visible": true, "terms": []string{"Winter 2027"}, "category": "Software", "url": "https://g.co/4"},
		map[string]any{"company_name": "DraftKings", "title": "Analytics Intern", "active": true, "is_visible": true, "terms": []string{"Summer 2027"}, "category": "AI/ML/Data", "url": "https://d.co/6"},
		map[string]any{"company_name": "Citadel", "title": "Quant Research Intern", "active": true, "is_visible": true, "terms": []string{"Winter 2027"}, "category": "Quant", "url": "https://c.co/5"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	var urls []string
	for _, r := range rows {
		urls = append(urls, r.URL)
	}
	if !reflect.DeepEqual(urls, []string{"https://g.co/1", "https://c.co/5"}) {
		t.Fatal(urls)
	}
	if rows[0].PostedAt != isoString(time.Unix(1790000000, 0)) {
		t.Fatal(rows[0].PostedAt)
	}
	if rows[0].Location != "NYC" || rows[1].PostedAt != "" {
		t.Fatalf("%#v", rows)
	}
}

func TestParseSimplifyIgnoresTermsAndCategory(t *testing.T) {
	rows, err := ParseSimplify(mustJSON([]any{
		simplifyBase(map[string]any{"company_name": "Uber", "title": "Software Engineer Intern", "terms": []string{"N/A"}, "url": "https://u.co/1"}),
		simplifyBase(map[string]any{"company_name": "Meta", "title": "Software Engineer Intern - Machine Learning", "terms": []string{"Summer 2026"}, "url": "https://m.co/1"}),
		simplifyBase(map[string]any{"company_name": "Ramp", "title": "Software Engineer Intern", "category": "Product", "url": "https://r.co/1"}),
		simplifyBase(map[string]any{"company_name": "Ramp", "title": "Product Manager Intern", "category": "Product", "url": "https://r.co/2"}),
		simplifyBase(map[string]any{"company_name": "TikTok", "title": "Backend Software Engineer Project Intern - 2026 Start", "url": "https://t.co/1"}),
	}))
	if err != nil {
		t.Fatal(err)
	}
	var urls []string
	for _, r := range rows {
		urls = append(urls, r.URL)
	}
	if !reflect.DeepEqual(urls, []string{"https://u.co/1", "https://m.co/1", "https://r.co/1"}) {
		t.Fatal(urls)
	}
}

func TestLocationWanted(t *testing.T) {
	for _, c := range [][2]string{
		{"Mountain View, CA", ""},
		{"Toronto, ON, Canada; SF; LA; Singapore", ""},
		{"US-CA-Menlo Park", ""},
		{"United States, Washington, Redmond", ""},
		{"Seattle, Washington, USA", ""},
		{"Canada, Québec, Montreal", ""},
		{"Remote in USA", ""},
		{"San Francisco, CA, US; Remote, US", ""},
		{"Los Gatos,California,United States of America", ""},
		{"Cambridge, MA", ""},
		{"Toronto, ON, CA", ""},
		{"NYC", ""},
		{"Lehi", ""},
		{"Waterloo, ON", ""},
		{"Remote", "Software Engineer Intern"},
		{"2 Locations", "Software Engineering Intern, Deep Learning - 2027"},
		{"In-Office", "Software Engineer Intern (2027) - Austin, TX"},
		{"", "Software Engineer Intern - US"},
	} {
		if !LocationWanted(c[0], c[1]) {
			t.Errorf("want %q / %q", c[0], c[1])
		}
	}
	for _, c := range [][2]string{
		{"London, UK", ""},
		{"Cambridge, UK", ""},
		{"Taiwan, Taipei", ""},
		{"Shanghai, China", ""},
		{"Israel, Tel Aviv, Herzliya", ""},
		{"Tel Aviv, IL", ""},
		{"Netherlands, Noord-Holland, Schiphol", ""},
		{"London, England, GBR", ""},
		{"Cape Town, Western Cape, ZAF", ""},
		{"Berlin, Berlin, DEU", ""},
		{"Berlin, DE", ""},
		{"Zurich, CH", ""},
		{"Dublin, IE", ""},
		{"Dublin; Dublin, Ireland", ""},
		{"Gdańsk, Pomeranian Voivodeship, Poland; Warszawa, Masovian Voivodeship, Poland", ""},
		{"Baar, Zug, Switzerland", ""},
		{"Dubai, United Arab Emirates", ""},
		{"Hong Kong, Hong Kong", ""},
		{"Basel", ""},
		{"Singapore", ""},
		{"London", "Software Engineer Intern, Agent (London 2027)"},
		{"In-Office", "Software Engineering Intern (2027 Start) - London"},
		{"2 Locations", "APAC Ecommerce Backend Intern - 2027"},
	} {
		if LocationWanted(c[0], c[1]) {
			t.Errorf("do not want %q / %q", c[0], c[1])
		}
	}
}

func TestParseNuft(t *testing.T) {
	md := "## Citadel\n|Role|Links|\n|-------|-------|\n|QR|[✅ Summer](https://citadel.com/qr) [❌ Winter](https://citadel.com/closed)|\n|HW|[✅](https://citadel.com/hw)|\n## Contributing\n|QR|[✅](https://x.com)|"
	got := ParseNuft(md)
	if len(got) != 1 || got[0].Company != "Citadel" || got[0].Title != "Quant Research Intern (Summer)" || got[0].URL != "https://citadel.com/qr" {
		t.Fatalf("%#v", got)
	}
}

func TestAgo(t *testing.T) {
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"2026-09-24T11:56:00Z": "posted 4m ago",
		"2026-09-24T02:00:00Z": "posted 10h ago",
		"2026-09-01T12:00:00Z": "posted Sep 1",
		"":                     "",
	} {
		if got := Ago(in, now); got != want {
			t.Errorf("Ago(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseBoardJaneStreetSitemapRSS(t *testing.T) {
	js := parse(t, Board{Name: "Jane Street", ATS: "janestreet", URL: "https://www.janestreet.com/jobs/main.json"}, mustJSON([]any{
		map[string]any{"id": 1, "position": "Software Engineer", "availability": "Summer Internship", "city": "NYC"},
		map[string]any{"id": 2, "position": "Software Engineer", "availability": "Full-Time: New Grad", "city": "NYC"},
		map[string]any{"id": 3, "position": "Software Engineer", "availability": "Winter Co-Op", "city": "NYC"},
	}), time.Now())
	if len(js) != 2 || js[0].Title != "Software Engineer (Summer Internship)" || js[1].Title != "Software Engineer (Winter Co-Op)" || js[0].URL != "https://www.janestreet.com/join-jane-street/position/1/" {
		t.Fatalf("%#v", js)
	}
	cit := parse(t, Board{Name: "Citadel", ATS: "sitemap", URL: "https://www.citadel.com/career-sitemap.xml"},
		`<urlset><url><loc>https://www.citadel.com/careers/details/software-engineer-intern-us/</loc><lastmod>2026-09-20T10:00:00+00:00</lastmod></url>
     <url><loc>https://www.citadel.com/careers/details/accountant-us/</loc></url><url><loc>https://www.citadel.com/careers/</loc></url></urlset>`, time.Now())
	if len(cit) != 1 || cit[0].Title != "Software Engineer Intern Us" || cit[0].PostedAt != "2026-09-20T10:00:00.000Z" {
		t.Fatalf("%#v", cit)
	}
	rss := parse(t, Board{Name: "Two Sigma", ATS: "rss", URL: "https://careers.twosigma.com/feed/"},
		`<rss><channel><title>careers</title><item><title><![CDATA[Software Engineering Intern]]></title><description><![CDATA[United States New York]]></description><link>https://careers.twosigma.com/careers/JobDetail/x/1</link><pubDate>Tue, 04 Nov 2025 00:00:00 +0000</pubDate></item></channel></rss>`, time.Now())
	if len(rss) != 1 || rss[0].Title != "Software Engineering Intern" || rss[0].URL != "https://careers.twosigma.com/careers/JobDetail/x/1" || rss[0].Location != "United States New York" || rss[0].PostedAt != "2025-11-04T00:00:00.000Z" {
		t.Fatalf("%#v", rss)
	}
}

func TestPagedBoardsRequestEveryPage(t *testing.T) {
	wd := BoardRequests(Board{Name: "Nvidia", ATS: "workday", URL: "https://nvidia.wd5.myworkdayjobs.com/wday/cxs/nvidia/Site/jobs", Pages: 3})
	var offsets []float64
	for _, r := range wd {
		var b map[string]any
		json.Unmarshal([]byte(r.Body), &b)
		offsets = append(offsets, b["offset"].(float64))
		if r.Method != "POST" {
			t.Fatal(r.Method)
		}
	}
	if !reflect.DeepEqual(offsets, []float64{0, 20, 40}) {
		t.Fatal(offsets)
	}
	if wd[0].Body != `{"appliedFacets":{},"limit":20,"offset":0,"searchText":"intern"}` {
		t.Fatal(wd[0].Body)
	}
	ef := BoardRequests(Board{Name: "Microsoft", ATS: "eightfold", URL: "https://x.com/api/pcsx/search?domain=microsoft.com&query=intern&start=0", Pages: 2})
	var starts []string
	for _, r := range ef {
		starts = append(starts, strings.Split(r.URL, "start=")[1])
	}
	if !reflect.DeepEqual(starts, []string{"0", "10"}) {
		t.Fatal(starts)
	}
	if got := BoardRequests(Board{Name: "Ramp", ATS: "ashby", Slug: "ramp co"}); got[0].URL != "https://api.ashbyhq.com/posting-api/job-board/ramp%20co" {
		t.Fatal(got)
	}
}

func TestMetaExtraction(t *testing.T) {
	html := `<script src="https://static.xx.fbcdn.net/rsrc.php/v4/a.js?_nc_x=1&amp;y=2"></script>["LSD",[],{"token":"AdQ7u89R"},323]`
	if MetaLsd(html) != "AdQ7u89R" {
		t.Fatal(MetaLsd(html))
	}
	if got := MetaScripts(html); !reflect.DeepEqual(got, []string{"https://static.xx.fbcdn.net/rsrc.php/v4/a.js?_nc_x=1&y=2"}) {
		t.Fatal(got)
	}
	if got := MetaDocID(`__d("CareersJobSearchResultsDataQuery_candidate_portalRelayOperation",[],(function(t,n,r,o,a,i){a.exports="27506805582236862"}),null);`); got != "27506805582236862" {
		t.Fatal(got)
	}
	rows := parse(t, Board{Name: "Meta", ATS: "meta"}, mustJSON(map[string]any{"data": map[string]any{"job_search_with_featured_jobs": map[string]any{"all_jobs": []any{
		map[string]any{"id": "1609178343953401", "title": "Production Engineering Intern", "locations": []string{"Bellevue, WA", "Menlo Park, CA"}},
		map[string]any{"id": "1024630157203455", "title": "Program Manager, International Testing", "locations": []string{"Menlo Park, CA"}},
	}}}})+"\n{\"extensions\":{}}", time.Now())
	if len(rows) != 1 || rows[0].Title != "Production Engineering Intern" || rows[0].URL != "https://www.metacareers.com/jobs/1609178343953401/" || rows[0].Location != "Bellevue, WA; Menlo Park, CA" {
		t.Fatalf("%#v", rows)
	}
}

func TestMetaSearchBodyMatchesURLSearchParams(t *testing.T) {
	// Expected string produced by node's URLSearchParams for the same inputs.
	want := "lsd=A%2Fb*c+d~&doc_id=123&fb_api_req_friendly_name=CareersJobSearchResultsDataQuery&variables=%7B%22isLoggedIn%22%3Afalse%2C%22search_input%22%3A%7B%22q%22%3A%22intern%22%2C%22divisions%22%3A%5B%5D%2C%22offices%22%3A%5B%5D%2C%22roles%22%3A%5B%5D%2C%22leadership_levels%22%3A%5B%5D%2C%22saved_jobs%22%3A%5B%5D%2C%22saved_searches%22%3A%5B%5D%2C%22sub_teams%22%3A%5B%5D%2C%22teams%22%3A%5B%5D%2C%22is_leadership%22%3Afalse%2C%22is_remote_only%22%3Afalse%2C%22sort_by_new%22%3Atrue%2C%22results_per_page%22%3Anull%7D%2C%22viewasUserID%22%3Anull%7D"
	if got := MetaSearchBody("A/b*c d~", "123"); got != strings.Replace(want, "d~", "d%7E", 1) {
		t.Fatal(got)
	}
}

func TestBackoffMinutes(t *testing.T) {
	var got []int
	for _, n := range []int{1, 2, 3, 4, 5, 6, 7, 12} {
		got = append(got, BackoffMinutes(n))
	}
	if !reflect.DeepEqual(got, []int{5, 10, 20, 40, 80, 160, 240, 240}) {
		t.Fatal(got)
	}
}

func TestParseBoardOtherShapes(t *testing.T) {
	now := time.Now()
	ef := parse(t, Board{Name: "Microsoft", ATS: "eightfold", URL: "https://jobs.example.com/api/search?start=0"}, mustJSON(map[string]any{"data": map[string]any{"positions": []any{
		map[string]any{"name": "Software Engineer Intern", "positionUrl": "/careers/job/1", "location": "Redmond", "postedTs": 1790000000},
	}}}), now)
	if len(ef) != 1 || ef[0].URL != "https://jobs.example.com/careers/job/1" || ef[0].Location != "Redmond" || ef[0].PostedAt != "2026-09-21T14:13:20.000Z" {
		t.Fatalf("%#v", ef)
	}
	jibe := parse(t, Board{Name: "X", ATS: "jibe", URL: "https://careers.x.com/api/jobs"}, mustJSON(map[string]any{"jobs": []any{
		map[string]any{"data": map[string]any{"title": "Software Engineering Intern", "req_id": 42, "full_location": "Toronto", "posted_date": "2026-09-20"}},
	}}), now)
	if len(jibe) != 1 || jibe[0].URL != "https://careers.x.com/jobs/42" || jibe[0].PostedAt != "2026-09-20T00:00:00.000Z" {
		t.Fatalf("%#v", jibe)
	}
	google := parse(t, Board{Name: "Google", ATS: "google", URL: "https://g"}, `x AF_initDataCallback({key: 'ds:1', hash: '2', data:[[["123","Software Engineering Intern 🎉",null,null,null,null,null,null,null,[["Toronto, ON"],["NYC"]],null,null,[1790000000]]]], sideChannel: {}});`, now)
	if len(google) != 1 || google[0].Title != "Software Engineering Intern" || google[0].Location != "Toronto, ON; NYC" || google[0].URL != "https://www.google.com/about/careers/applications/jobs/results/123" {
		t.Fatalf("%#v", google)
	}
	if _, err := ParseBoard(Board{Name: "Google", ATS: "google"}, "nothing", now); err == nil || err.Error() != "google: results payload not found" {
		t.Fatal(err)
	}
	de := parse(t, Board{Name: "D. E. Shaw", ATS: "deshaw", URL: "https://d"}, `<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"internships":[{"data":{"displayName":"Software Developer Intern","jobUrl":"x-1","jobMetadata":{"jobLocations":[{"name":"New York"},{"name":"Hyderabad"}]}}}]}}}</script>`, now)
	if len(de) != 1 || de[0].URL != "https://www.deshaw.com/careers/x-1" || de[0].Location != "New York; Hyderabad" {
		t.Fatalf("%#v", de)
	}
	wk := parse(t, Board{Name: "W", ATS: "workable", Slug: "w"}, mustJSON(map[string]any{"jobs": []any{
		map[string]any{"title": "Software Engineer Intern", "url": "https://apply.workable.com/w/j/1", "city": "", "country": "Canada", "published_on": "2026-09-01"},
	}}), now)
	if len(wk) != 1 || wk[0].Location != "Canada" {
		t.Fatalf("%#v", wk)
	}
	am := parse(t, Board{Name: "Amazon", ATS: "amazon"}, mustJSON(map[string]any{"jobs": []any{
		map[string]any{"title": "Software Dev Engineer Intern", "job_path": "/en/jobs/1", "location": "Seattle", "posted_date": "September 24, 2026"},
	}}), now)
	if len(am) != 1 || am[0].URL != "https://www.amazon.jobs/en/jobs/1" || am[0].Location != "Seattle" || am[0].PostedAt != isoString(time.Date(2026, 9, 24, 0, 0, 0, 0, time.Local)) {
		t.Fatalf("%#v", am)
	}
	if _, err := ParseBoard(Board{Name: "G", ATS: "greenhouse", Slug: "g"}, "<html>", now); err == nil {
		t.Fatal("bad JSON accepted")
	}
}

func TestParseBoardDirectCareerSites(t *testing.T) {
	now := time.Now()
	uber := parse(t, Board{Name: "Uber", ATS: "uber"}, mustJSON(map[string]any{"jobs": []any{
		map[string]any{"Title": "2027 Software Engineering Intern, US", "Reference": "303922", "DisplayDate": "2026-10-20T22:26:46Z",
			"Urls":      []any{map[string]any{"Url": "/en/jobs/303922/"}},
			"Locations": []any{map[string]any{"Address": "San Francisco, CA, USA"}, map[string]any{"Address": "Seattle, WA, USA"}}},
		map[string]any{"Title": "2027 Sales Intern, Lisbon", "Reference": "303457", "Urls": []any{map[string]any{"Url": "/en/jobs/303457/"}}},
	}}), now)
	if !reflect.DeepEqual(uber, []Posting{{Company: "Uber", Title: "2027 Software Engineering Intern, US", Location: "San Francisco, CA, USA; Seattle, WA, USA",
		URL: "https://jobs.uber.com/en/jobs/303922/", PostedAt: "2026-10-20T22:26:46.000Z", Source: "uber:uber"}}) {
		t.Fatalf("uber %#v", uber)
	}

	tiktok := parse(t, Board{Name: "TikTok", ATS: "tiktok"}, mustJSON(map[string]any{"data": map[string]any{"job_post_list": []any{
		map[string]any{"id": "7667935399050692917", "title": "Software Engineer Intern (TikTok-Social-Friending) - 2027 Summer",
			"city_info": map[string]any{"en_name": "San Jose", "parent": map[string]any{"en_name": "California", "parent": map[string]any{"en_name": "United States of America"}}}},
	}}}), now)
	if len(tiktok) != 1 || tiktok[0].URL != "https://lifeattiktok.com/search/7667935399050692917" || tiktok[0].Location != "San Jose, California, United States of America" {
		t.Fatalf("tiktok %#v", tiktok)
	}
	if reqs := BoardRequests(Board{Name: "TikTok", ATS: "tiktok", Pages: 2}); len(reqs) != 2 || !strings.Contains(reqs[1].Body, `"offset":100`) || reqs[1].Headers[0] != [2]string{"website-path", "tiktok"} {
		t.Fatalf("tiktok requests %#v", reqs)
	}

	linkedin := parse(t, Board{Name: "LinkedIn", ATS: "linkedin"}, `<!DOCTYPE html>
<li><div class="base-card" data-entity-urn="urn:li:jobPosting:4481726850"><h3 class="base-search-card__title">
  Software Engineer Intern, Undergraduate - Summer 2027 (Mountain View, CA)
</h3><span class="job-search-card__location">
  Mountain View, CA
</span><time class="job-search-card__listdate" datetime="2026-10-20">1 day ago</time></div></li>
<li><div data-entity-urn="urn:li:jobPosting:1"><h3 class="base-search-card__title">Account Executive</h3></div></li>`, now)
	if len(linkedin) != 1 || linkedin[0].URL != "https://www.linkedin.com/jobs/view/4481726850/" || linkedin[0].Location != "Mountain View, CA" || linkedin[0].PostedAt != "2026-10-20T00:00:00.000Z" {
		t.Fatalf("linkedin %#v", linkedin)
	}

	bloomberg := parse(t, Board{Name: "Bloomberg", ATS: "avature"}, `<article class="article article--result"><div class="article__header"><div class="article__header__text"><h3 class="article__header__text__title title title--04"> <a class="link" href="https://bloomberg.avature.net/careers/JobDetail/2027-Software-Engineering-Intern/45800"> 2027 Software Engineering Intern &amp; Co-op </a> </h3> <div class="article__header__text__subtitle"> <span class="list-item-location">New York, New York, United States of America</span></div></div></div></article>`, now)
	if len(bloomberg) != 1 || bloomberg[0].Title != "2027 Software Engineering Intern & Co-op" || bloomberg[0].Location != "New York, New York, United States of America" {
		t.Fatalf("bloomberg %#v", bloomberg)
	}
	if reqs := BoardRequests(Board{ATS: "avature", URL: "https://x.avature.net/careers/SearchJobs/?listFilterMode=1&jobOffset=0", Pages: 3}); reqs[2].URL != "https://x.avature.net/careers/SearchJobs/?listFilterMode=1&jobOffset=24" {
		t.Fatal(reqs[2].URL)
	}

	shopify := parse(t, Board{Name: "Shopify", ATS: "shopify"}, `<a class="group" href="/careers/data-and-engineering-internships-fall-2027_9b2afa1b-28fa-4ae4-8f69-80ce64059065"><h4 class="font-bold text-xl grow">Data &amp; Engineering Internships - Fall 2027</h4><div class="flex items-center gap-1 location"><img src="x.svg" alt="" width="12" height="12"/><span class="text-sm uppercase">Remote - Canada</span></div></a>`, now)
	if len(shopify) != 1 || shopify[0].URL != "https://www.shopify.com/careers/data-and-engineering-internships-fall-2027_9b2afa1b-28fa-4ae4-8f69-80ce64059065" || shopify[0].Location != "Remote - Canada" {
		t.Fatalf("shopify %#v", shopify)
	}

	wolverine := parse(t, Board{Name: "Wolverine Trading", ATS: "pinpoint", Slug: "wolve"}, mustJSON(map[string]any{"data": []any{
		map[string]any{"title": "Software Engineer - Summer 2027", "url": "https://careers.wolve.com/en/postings/1", "employment_type_text": "Internship", "location": map[string]any{"name": "Chicago, IL"}},
		map[string]any{"title": "C++ Software Engineer", "url": "https://careers.wolve.com/en/postings/2", "employment_type_text": "Full Time"},
	}}), now)
	if len(wolverine) != 1 || wolverine[0].Title != "Software Engineer - Summer 2027 (Internship)" {
		t.Fatalf("wolverine %#v", wolverine)
	}

	davinci := parse(t, Board{Name: "Da Vinci", ATS: "sitemap", Path: "/job/"}, `<url><loc>https://davincitrading.com/job/quant-trading-intern/</loc><lastmod>2026-10-21T05:00:20+00:00</lastmod></url><url><loc>https://davincitrading.com/about/</loc></url>`, now)
	if len(davinci) != 1 || davinci[0].Title != "Quant Trading Intern" {
		t.Fatalf("davinci %#v", davinci)
	}
}

func TestListsSpellOneJobTheSameWay(t *testing.T) {
	same := [][2][2]string{
		{{"Stripe", "Software Engineering Intern - Summer 2027"}, {"Stripe, Inc.", "Software Engineer Intern"}},
		{{"TikTok", "Backend Software Engineer Intern - Global E-Commerce"}, {"TikTok", "Backend Software Engineer Intern, Global E-Commerce - 2027 Start"}},
		{{"Susquehanna International Group (SIG)", "Quant Trading Internship"}, {"Susquehanna International Group, LLP", "Quant Trading Intern"}},
		{{"Qube Research & Technologies", "Software Engineer Intern"}, {"Qube Research and Technologies", "Software Engineer Intern"}},
		{{"Sun Life", "Software Engineer - 2027 Co-op"}, {"Sun Life", "Software Engineer Co-op (Summer 2027)"}},
		{{"Keysight", "R&D Software Engineer - Intern"}, {"Keysight Technologies", "R and D Software Engineer Intern"}},
	}
	for _, c := range same {
		if a, b := Identity(c[0][0], c[0][1]), Identity(c[1][0], c[1][1]); a != b {
			t.Errorf("%v: %q != %q", c, a, b)
		}
	}
	different := [][2][2]string{
		{{"Ciena", "Software Engineer Intern (Winter 2027)"}, {"Ciena", "Software Engineer Intern (Summer 2027)"}},
		{{"Apple", "Software Engineer Intern"}, {"Apple Bank", "Software Engineer Intern"}},
		{{"Stripe", "Backend Engineer Intern"}, {"Stripe", "Frontend Engineer Intern"}},
	}
	for _, c := range different {
		if Identity(c[0][0], c[0][1]) == Identity(c[1][0], c[1][1]) {
			t.Errorf("%v merged", c)
		}
	}
	if got := NormCompany("Group"); got != "group" {
		t.Errorf("NormCompany(Group) = %q", got)
	}
}

func TestParseSpeedyApply(t *testing.T) {
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	md := "### Quant\n\n| Company | Position | Location | Salary | Posting | Age |\n|---|---|---|---|---|---|\n" +
		`| <a href="https://hrt.com"><strong>Hudson River Trading</strong></a> | Software Engineering Intern | New York, NY | $120/hr | <a href="https://hrt.com/job?a=1&amp;b=2"><img src="apply.png" alt="Apply" width="70"/></a> | 3d |` + "\n" +
		`| <a href="https://x.com"><strong>X</strong></a> | Data Scientist Intern | NYC | $50/hr | <a href="https://x.com/1"><img src="apply.png"/></a> | 1d |` + "\n" +
		"\nText between tables.\n\n| Company | Position | Location | Posting | Age |\n|---|---|---|---|---|\n" +
		`| <a href="https://muon.space"><strong>Muon</strong></a> | Software Engineering Intern - Summer 2027 | San Jose, CA | <a href="https://job-boards.greenhouse.io/muon/jobs/5"><img src="apply.png"/></a> | 0d |` + "\n"
	got := ParseSpeedyApply(md, now)
	if len(got) != 2 {
		t.Fatalf("%#v", got)
	}
	if p := got[0]; p.Company != "Hudson River Trading" || p.Title != "Software Engineering Intern" || p.Location != "New York, NY" ||
		p.URL != "https://hrt.com/job?a=1&b=2" || p.PostedAt != "2026-11-10T12:00:00.000Z" || p.Source != "speedyapply" {
		t.Fatalf("%#v", p)
	}
	if got[1].Company != "Muon" || got[1].URL != "https://job-boards.greenhouse.io/muon/jobs/5" {
		t.Fatalf("%#v", got[1])
	}
}

func TestParseCanadianList(t *testing.T) {
	md := "## 💼 2027 Internship Listings\n\n| Company | Role | Location | Apply | Date Posted |\n|--------|------|----------|:-----:|--------------|\n" +
		"| SOTI | Software Developer Intern (Summer 2027) | Mississauga, ON | [![Apply](https://img.shields.io/badge/-Apply-blue)](https://soti.wd3.myworkdayjobs.com/x/job/Y_R1) | Nov 10, 2026 |\n" +
		"| ↳ | Backend Developer Co-op | Toronto, ON | [![Apply](https://img.shields.io/badge/-Apply-blue)](https://soti.example/2) | Nov 9, 2026 |\n" +
		"| Bank of Montreal | Software Engineer Co-op Intern (Winter 2027) | Toronto, ON | Closed🔒 | Nov 6, 2026 |\n" +
		"| [Ciena](https://ciena.com) | Marketing Intern | Ottawa, ON | [Apply](https://ciena.example/1) | Nov 6, 2026 |\n"
	got := ParseCanadianList(md)
	if len(got) != 2 {
		t.Fatalf("%#v", got)
	}
	if p := got[0]; p.Company != "SOTI" || p.URL != "https://soti.wd3.myworkdayjobs.com/x/job/Y_R1" || p.PostedAt != "2026-11-10T00:00:00.000Z" || p.Source != "canadian" {
		t.Fatalf("%#v", p)
	}
	if p := got[1]; p.Company != "SOTI" || p.Title != "Backend Developer Co-op" {
		t.Fatalf("%#v", p)
	}
}

func TestParseVansh(t *testing.T) {
	got, err := ParseVansh(`[{"company_name":"Envita","title":"Software Engineer Intern","url":"https://go.vansh.nyc/1z8","locations":["Indianapolis, IN"],"active":true,"is_visible":true,"date_posted":1794600434},
		{"company_name":"Envita","title":"Data Scientist Intern","url":"https://go.vansh.nyc/1z9","active":true,"is_visible":true},
		{"company_name":"Gone","title":"Software Engineer Intern","url":"https://go.vansh.nyc/1", "active":false,"is_visible":true}]`)
	if err != nil || len(got) != 1 || got[0].Source != "vansh" || got[0].URL != "https://go.vansh.nyc/1z8" || got[0].PostedAt == "" {
		t.Fatalf("%#v %v", got, err)
	}
}
