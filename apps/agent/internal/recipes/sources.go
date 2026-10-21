package recipes

// Pure pieces of the swejobs recipe: which titles count, how postings are keyed, and
// one parser per job board API. No I/O here, so every rule is unit-tested.

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// Posting is one internship found on a board or list.
type Posting struct {
	Company  string
	Title    string
	Location string
	URL      string
	// PostedAt is the ISO time the employer published it, when the source says ("" if not).
	PostedAt string
	Source   string
}

// Board is a company board polled directly. ATS picks the request and the parser.
type Board struct {
	Name string `json:"name"`
	// ATS is greenhouse | lever | ashby | workday | smartrecruiters | amazon | eightfold |
	// jibe | janestreet | google | sitemap | rss | deshaw | gem | rippling | workable |
	// atlassian | meta | uber | tiktok | linkedin | avature | shopify | pinpoint.
	ATS  string `json:"ats"`
	Slug string `json:"slug,omitempty"`
	// URL is the endpoint, for boards that are not a slug on a shared host (Workday CXS,
	// Eightfold, ...).
	URL string `json:"url,omitempty"`
	// Path: a sitemap URL that holds this is a job page (default "/details/").
	Path string `json:"path,omitempty"`
	// Pages: Workday ranks by relevance, not date, so a new posting can land past page
	// one; fetch this many pages every run. Eightfold boards sort by date instead
	// (sort_by=timestamp): Microsoft answered 429 to all eleven of its relevance pages.
	Pages int `json:"pages,omitempty"`
	// Every: poll at most every N minutes, for sites that rate-limit a per-minute poll.
	// Meta answered 429 after two hours of per-minute polls, then in October 2026 to
	// every-10-minute polls too, again on the first poll after it had recovered.
	// Microsoft's Eightfold limits visitors without its session cookie by user agent and
	// IP; it allowed about two days at six requests an hour and five days at two.
	Every int `json:"every,omitempty"`
}

// BackoffMinutes is how long to leave a source alone after its nth consecutive 429:
// 5, 10, 20, 40, 80, 160, then 240. Hourly retries kept Microsoft's quota from draining.
func BackoffMinutes(n int) int {
	return int(math.Min(240, 5*math.Pow(2, math.Max(0, float64(n-1)))))
}

// Request is one HTTP request a board needs.
type Request struct {
	URL     string
	Method  string
	Body    string
	Headers [][2]string
}

// ---- what counts --------------------------------------------------------------

var (
	// "Intern", "Internship", "Co-op" as whole words ("internal", "international" do not match).
	internRe = regexp.MustCompile(`(?i)\b(intern(ship)?s?|co-?op)\b`)
	// Company boards list every discipline; keep software, quant and ML engineering roles.
	roleRe = regexp.MustCompile(`(?i)` + strings.Join([]string{
		"software",
		`\bswe\b`,
		"quant",
		"trad(?:ing|er)",
		"developer",
		"programm(?:er|ing)",
		`machine\s+learning`,
		`\bml\b`,
		`\bai\b`,
		`artificial\s+intelligence`,
		`data\s+(?:engineer|infrastructure)`,
		`research\s+engineer`,
		"back.?end",
		"front.?end",
		"full.?stack",
		`site\s+reliability`,
		`\bsre\b`,
		"infrastructure",
		"platform",
		"compiler",
		"kernel",
		`computer\s+(?:science|vision)`,
		`\bnlp\b`,
		"devops",
		"mobile",
		`\bios\b`,
		"android",
		`product\s+engineer`,
		`engineering\s+intern`,
		`production\s+engineer`,
		`forward\s+deployed`,
		`member\s+of\s+technical\s+staff`,
	}, "|"))
	// Roles Hanz does not want even when the title also names software or AI.
	notRoleRe = regexp.MustCompile(`(?i)\b(` + strings.Join([]string{
		// hardware and other engineering disciplines
		`hardware`, `mechanical`, `electrical`, `manufacturing`, `firmware`, `asic`, `silicon`, `vlsi`, `fpga`, `rtl`,
		`cad`, `dft`, `dfx`, `thermal`, `optical`, `photonics`, `display`, `packaging`, `process\s+engineer\w*`, `deployment\s+engineer\w*`,
		`cell\s+engineer\w*`, `battery`, `materials`, `product\s+design`, `wireless`, `rf`,
		`analog`, `circuit`, `chemical`, `civil`, `industrial`,
		// security, testing, data and research science, analytics
		`security\s+(?:eng\w*|research\w*|analyst|intern)`, `cyber\w*`, `detection`, `penetration`, `appsec`, `quality`, `qa`, `sdet`, `test\s+(?:engineer\w*|development|automation)`, `in\s+test`, `testing`, `validation`, `verification`,
		`data\s+scien\w*`, `scientist`, `applied\s+scien\w*`, `(?:data|business|financial|finance|risk|investment|credit|operations|product)\s+analyst`, `analytics`, `analysis`, `business\s+intelligence`,
		// business and support
		`sales`, `marketing`, `recruit\w*`, `legal`, `accounting`, `designer`, `ux`, `people`, `operations`, `consult\w*`,
		`business`, `product\s+(?:owner|manager)`, `program\s+manager`, `project\s+manager`, `brokerage`, `venture`,
		`solutions?\s+engineer\w*`, `support`, `technical\s+writer`, `trading\s+services`, `high\s+school`, `micro-intern`, `fellow\w*`,
	}, "|") + `)\b`)
	// "IT Engineer Intern": case-sensitive, so "it" the word does not match.
	itRoleRe = regexp.MustCompile(`\bIT\b`)
	// "Research Intern - Machine Learning" (Microsoft, Meta, Nvidia research labs) is a
	// PhD role in practice even when the title does not say so.
	labInternRe = regexp.MustCompile(`(?i)^(?:\d{4}\s+)?(?:research\s+intern|stagiaire en recherche)`)
	// "Systems Engineer" is hardware unless it is about software systems.
	systemsEngRe  = regexp.MustCompile(`(?i)\bsystems?\s+engineer`)
	softSystemsRe = regexp.MustCompile(`(?i)\b(?:software|distributed|backend|infrastructure)\s+systems?\s+engineer`)
	yearRe        = regexp.MustCompile(`\b(20\d\d)\b`)

	// Hanz is an undergrad. A title that names only graduate degrees ("MS/PhD", "PhD
	// Research Intern", "Master's Data Science Internship") is closed to him; one that
	// also names a bachelor's ("BS/MS") is not. Letters-only boundaries so "M.S." and
	// "Ph.D." match (the TS used lookarounds; a boolean test needs no more).
	gradRe      = regexp.MustCompile(`(?i)(?:^|[^a-z])(ph\.?\s?d|doctoral|doctorate|master'?s|ms|m\.s|msc|mba|postdoc\w*|graduate\s+(?:student|degree|program))(?:[^a-z]|$)`)
	undergradRe = regexp.MustCompile(`(?i)(?:^|[^a-z])(bs|b\.s|bsc|ba|b\.a|bachelor'?s?|undergrad\w*)(?:[^a-z]|$)`)
)

// GradOnly reports whether the title restricts the role to master's/PhD students.
func GradOnly(title string) bool {
	return gradRe.MatchString(title) && !undergradRe.MatchString(title)
}

func maxYear(s string) (int, bool) {
	best, any := 0, false
	for _, m := range yearRe.FindAllStringSubmatch(s, -1) {
		n, _ := strconv.Atoi(m[1])
		if !any || n > best {
			best, any = n, true
		}
	}
	return best, any
}

func unwantedRole(title string) bool {
	return notRoleRe.MatchString(title) || itRoleRe.MatchString(title) || labInternRe.MatchString(title) ||
		systemsEngRe.MatchString(title) && !softSystemsRe.MatchString(title)
}

// TitleWanted: is this an internship we care about (intern + software/quant role +
// open to undergrads + not an old cycle)?
func TitleWanted(title string) bool {
	if !internRe.MatchString(title) || !roleRe.MatchString(title) || unwantedRole(title) || GradOnly(title) {
		return false
	}
	y, any := maxYear(title)
	return !any || y >= 2027
}

// Simplify's titles often omit "intern" (the whole list is internships), so only the
// role is checked. Its category and term tags are not trusted: it tags many new listings
// "N/A" or last year's term (Uber's 2027 SWE intern came in as "N/A"), and the list is
// polled every minute, so a listing the bot has not seen before is news.
var degreeOKRe = regexp.MustCompile(`(?i)bachelor|associate`)

var simplifySWE = map[string]bool{"Software": true, "Software Engineering": true, "Quant": true, "Quantitative Finance": true}

// SimplifyWanted decides one Simplify listing (decoded JSON).
func SimplifyWanted(x map[string]any) bool {
	title := jsString(x["title"], hasKey(x, "title"))
	if unwantedRole(title) || GradOnly(title) {
		return false
	}
	if y, any := maxYear(title); any && y < 2027 {
		return false
	}
	// Simplify tags degrees per listing; an untagged one is left to the title check.
	degrees := arr(x["degrees"])
	if len(degrees) > 0 {
		ok := false
		for _, d := range degrees {
			if degreeOKRe.MatchString(strOr(d, "")) {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	return simplifySWE[strOr(x["category"], "")] || roleRe.MatchString(title)
}

func hasKey(m map[string]any, k string) bool {
	_, ok := m[k]
	return ok
}

// ---- identity -----------------------------------------------------------------

var (
	nonCompanyRe = regexp.MustCompile(`[^a-z0-9 ]`)
	spacesRe     = regexp.MustCompile(`\s+`)
	suffixRe     = regexp.MustCompile(`\b(inc|llc|lp|llp|ltd|corp|corporation|co|group|holdings|technologies|labs)\.?$`)
)

// NormCompany folds a company name for matching: lowercase, no punctuation, no legal
// suffixes, no leading "the".
func NormCompany(name string) string {
	s := strings.TrimSpace(spacesRe.ReplaceAllString(nonCompanyRe.ReplaceAllString(strings.ToLower(name), ""), " "))
	for prev := ""; prev != s; {
		prev = s
		s = strings.TrimSpace(suffixRe.ReplaceAllString(s, ""))
	}
	return strings.TrimSpace(strings.TrimPrefix(s, "the "))
}

var tracking = []string{"utm_", "lever-", "gh_src", "ref", "src", "source"}

// parseURL is new URL(raw): an absolute URL with a scheme, or an error.
func parseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(jsTrim(raw))
	if err != nil || u.Scheme == "" {
		return nil, errors.New("Invalid URL")
	}
	return u, nil
}

// origin is URL.origin.
func origin(u *url.URL) string {
	host := strings.ToLower(u.Host)
	if p := u.Port(); (u.Scheme == "https" && p == "443") || (u.Scheme == "http" && p == "80") {
		host = strings.ToLower(u.Hostname())
	}
	return u.Scheme + "://" + host
}

// queryPairs is URLSearchParams over a query string, in order.
func queryPairs(raw string) [][2]string {
	var out [][2]string
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		dec := func(s string) string {
			s = strings.ReplaceAll(s, "+", " ")
			if d, err := url.PathUnescape(s); err == nil {
				return d
			}
			return s
		}
		out = append(out, [2]string{dec(k), dec(v)})
	}
	return out
}

// collateLess approximates localeCompare (ICU root collation) for query keys:
// punctuation before digits before letters, letters case-insensitively with lowercase
// first on a tie.
func collateLess(a, b string) bool {
	rank := func(r rune) int {
		switch {
		case unicode.IsLetter(r):
			return 2
		case unicode.IsDigit(r):
			return 1
		}
		return 0
	}
	ar, br := []rune(a), []rune(b)
	for i := 0; i < len(ar) && i < len(br); i++ {
		x, y := ar[i], br[i]
		if rank(x) != rank(y) {
			return rank(x) < rank(y)
		}
		if lx, ly := unicode.ToLower(x), unicode.ToLower(y); lx != ly {
			return lx < ly
		}
	}
	if len(ar) != len(br) {
		return len(ar) < len(br)
	}
	for i := range ar {
		if ar[i] != br[i] {
			return unicode.IsLower(ar[i])
		}
	}
	return false
}

var digitsRe = regexp.MustCompile(`^\d+$`)

// CanonicalKey is a stable id for a posting URL. The same job linked from several
// places shares its ATS job id, so prefer that; otherwise the URL without tracking
// parameters.
func CanonicalKey(raw string) string {
	u, err := parseURL(raw)
	if err != nil {
		return "url:" + raw
	}
	host := strings.ToLower(u.Hostname())
	path := u.EscapedPath()
	if path == "" && u.Opaque == "" {
		path = "/"
	}
	var parts []string
	for _, p := range strings.Split(path, "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	params := queryPairs(u.RawQuery)
	for _, p := range params {
		if p[0] == "gh_jid" {
			if p[1] != "" {
				return "gh:" + p[1]
			}
			break
		}
	}
	if strings.Contains(host, "greenhouse.io") {
		for i, p := range parts {
			if p == "jobs" {
				if i+1 < len(parts) && digitsRe.MatchString(parts[i+1]) {
					return "gh:" + parts[i+1]
				}
				break
			}
		}
	}
	if strings.Contains(host, "lever.co") && len(parts) >= 2 {
		return "lever:" + parts[1]
	}
	if strings.Contains(host, "ashbyhq.com") && len(parts) >= 2 {
		return "ashby:" + parts[1]
	}
	if strings.Contains(host, "myworkdayjobs.com") && len(parts) > 0 {
		return "wd:" + strings.Split(host, ".")[0] + ":" + parts[len(parts)-1]
	}
	var kept [][2]string
	for _, p := range params {
		drop := false
		for _, t := range tracking {
			if strings.HasPrefix(strings.ToLower(p[0]), t) {
				drop = true
			}
		}
		if !drop {
			kept = append(kept, p)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool { return collateLess(kept[i][0], kept[j][0]) })
	q := searchParams(kept)
	if q != "" {
		q = "?" + q
	}
	return "url:" + host + strings.TrimSuffix(path, "/") + q
}

// Identity: same company + same title = same job, whichever list or location it came from.
func Identity(company, title string) string {
	return NormCompany(company) + "|" + jsTrim(collapse(strings.ToLower(title)))
}

var emojiRe = regexp.MustCompile(`[\x{1F100}-\x{1FAFF}\x{2600}-\x{27BF}\x{FE0F}]`)

func cleanTitle(s string) string {
	return jsTrim(collapse(emojiRe.ReplaceAllString(s, "")))
}

// postedISO is the TS iso(): a number is epoch seconds (< 1e12) or ms, anything else
// goes through Date parsing; "" when absent or invalid.
func postedISO(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		if x == "" {
			return ""
		}
		if t, ok := jsDate(x); ok {
			return isoString(t)
		}
		return ""
	case float64:
		ms := x
		if x < 1e12 {
			ms = x * 1000
		}
		if t, ok := jsNumberDate(ms); ok {
			return isoString(t)
		}
		return ""
	}
	if t, ok := jsDate(strOr(v, "")); ok {
		return isoString(t)
	}
	return ""
}

// ---- boards -------------------------------------------------------------------

// BoardID is the source name in state and logs: the slug, or the company for one-off
// endpoints.
func BoardID(b Board) string {
	slug := b.Slug
	if slug == "" {
		slug = strings.ReplaceAll(NormCompany(b.Name), " ", "-")
	}
	return b.ATS + ":" + slug
}

var (
	startParamRe     = regexp.MustCompile(`([?&]start=)\d+`)
	jobOffsetParamRe = regexp.MustCompile(`([?&]jobOffset=)\d+`)
)

// TikTok's search filters: undergraduate/master's 2027 interns and the Frontier intern
// programme, in R&D. Without them "intern" matches hundreds of operations roles.
const tiktokSearch = `"subject_id_list":["7602165701485299973","7626270266902989061"],"job_category_id_list":["6704215862603155720"]`

func setParam(u string, re *regexp.Regexp, n int) string {
	if loc := re.FindStringSubmatchIndex(u); loc != nil {
		return u[:loc[0]] + u[loc[2]:loc[3]] + strconv.Itoa(n) + u[loc[1]:]
	}
	return u
}

// BoardRequests is the requests one poll of b makes.
func BoardRequests(b Board) []Request {
	pages := b.Pages
	if pages == 0 {
		pages = 1
	}
	slug := encodeURIComponent(b.Slug)
	get := func(u string) []Request { return []Request{{Method: "GET", URL: u}} }
	switch b.ATS {
	case "greenhouse":
		return get("https://boards-api.greenhouse.io/v1/boards/" + slug + "/jobs")
	case "lever":
		return get("https://api.lever.co/v0/postings/" + slug + "?mode=json")
	case "ashby":
		return get("https://api.ashbyhq.com/posting-api/job-board/" + slug)
	case "smartrecruiters":
		return get("https://api.smartrecruiters.com/v1/companies/" + slug + "/postings?limit=100")
	case "gem":
		return get("https://api.gem.com/job_board/v0/" + slug + "/job_posts/")
	case "rippling":
		return get("https://api.rippling.com/platform/api/ats/v1/board/" + slug + "/jobs")
	case "workable":
		return get("https://apply.workable.com/api/v1/widget/accounts/" + slug)
	case "amazon":
		return get("https://www.amazon.jobs/en/search.json?base_query=intern&category%5B%5D=software-development&result_limit=100&sort=recent")
	case "workday":
		out := make([]Request, pages)
		for i := range out {
			out[i] = Request{Method: "POST", URL: b.URL, Body: fmt.Sprintf(`{"appliedFacets":{},"limit":20,"offset":%d,"searchText":"intern"}`, 20*i)}
		}
		return out
	case "eightfold":
		out := make([]Request, pages)
		for i := range out {
			out[i] = Request{Method: "GET", URL: setParam(b.URL, startParamRe, 10*i)}
		}
		return out
	case "avature":
		// Avature lists 12 postings a page, newest first with listFilterMode=1.
		out := make([]Request, pages)
		for i := range out {
			out[i] = Request{Method: "GET", URL: setParam(b.URL, jobOffsetParamRe, 12*i)}
		}
		return out
	case "uber":
		return get("https://jobs.uber.com/api/jobs/search/?search=intern&pagesize=100")
	case "tiktok":
		out := make([]Request, pages)
		for i := range out {
			out[i] = Request{Method: "POST", URL: "https://api.lifeattiktok.com/api/v1/public/supplier/search/job/posts",
				Body:    fmt.Sprintf(`{"keyword":"","limit":100,"offset":%d,%s}`, 100*i, tiktokSearch),
				Headers: [][2]string{{"website-path", "tiktok"}}}
		}
		return out
	case "pinpoint":
		return get("https://" + slug + ".pinpointhq.com/postings.json")
	}
	return get(b.URL)
}

func decode(text string) (any, error) {
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		return nil, err
	}
	return v, nil
}

func joinStrings(vals []any, sep string, keep func(any) bool) string {
	var out []string
	for _, v := range vals {
		if keep != nil && !keep(v) {
			continue
		}
		if v == nil {
			out = append(out, "")
			continue
		}
		out = append(out, strOr(v, ""))
	}
	return strings.Join(out, sep)
}

var (
	googleRe = regexp.MustCompile(`AF_initDataCallback\(\{key: 'ds:1', hash: '[^']*', data:([\s\S]*?), sideChannel: \{\}\}\);`)
	locRe    = regexp.MustCompile(`<loc>([^<]+)</loc>(?:\s*<lastmod>([^<]+)</lastmod>)?`)
	wordRe   = regexp.MustCompile(`\b\w`)
	itemRe   = regexp.MustCompile(`<item>([\s\S]*?)</item>`)
	nextData = regexp.MustCompile(`<script id="__NEXT_DATA__"[^>]*>([\s\S]*?)</script>`)
	// LinkedIn's guest job search: one <li> card per posting.
	linkedinIDRe    = regexp.MustCompile(`urn:li:jobPosting:(\d+)`)
	linkedinTitleRe = regexp.MustCompile(`base-search-card__title">\s*([\s\S]*?)\s*<`)
	linkedinLocRe   = regexp.MustCompile(`job-search-card__location">\s*([\s\S]*?)\s*<`)
	linkedinDateRe  = regexp.MustCompile(`datetime="([^"]+)"`)
	avatureCardRe   = regexp.MustCompile(`article__header__text__title[^>]*>\s*<a[^>]*href="([^"]+)"[^>]*>\s*([\s\S]*?)\s*</a>[\s\S]*?list-item-location">([^<]*)<`)
	shopifyCardRe   = regexp.MustCompile(`href="(/careers/[a-z0-9-]+_[0-9a-f-]{36})"><h4[^>]*>([^<]*)</h4>(?:<div[^>]*><img[^>]*/><span[^>]*>([^<]*))?`)
	internAvl       = regexp.MustCompile(`(?i)intern|co-?op`)
)

func rssTag(item, t string) string {
	re := regexp.MustCompile(`<` + t + `>(?:<!\[CDATA\[)?([\s\S]*?)(?:\]\]>)?</` + t + `>`)
	if m := re.FindStringSubmatch(item); m != nil {
		return jsTrim(m[1])
	}
	return ""
}

// ParseBoard parses one response from a board into postings we want (titles already
// filtered).
func ParseBoard(b Board, text string, now time.Time) ([]Posting, error) {
	source := BoardID(b)
	out := []Posting{}
	add := func(title any, link any, location any, postedAt string) {
		t := cleanTitle(strOr(title, ""))
		u := strOr(link, "")
		if truthy(link) && TitleWanted(t) {
			out = append(out, Posting{Company: b.Name, Title: t, Location: strOr(location, ""), URL: u, PostedAt: postedAt, Source: source})
		}
	}
	switch b.ATS {
	case "greenhouse":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(get(d, "jobs")) {
			add(get(x, "title"), get(x, "absolute_url"), get(x, "location", "name"), postedISO(coalesce(get(x, "first_published"), get(x, "updated_at"))))
		}
	case "lever":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(d) {
			add(get(x, "text"), get(x, "hostedUrl"), get(x, "categories", "location"), postedISO(get(x, "createdAt")))
		}
	case "ashby":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(get(d, "jobs")) {
			if listed, ok := get(x, "isListed").(bool); ok && !listed {
				continue
			}
			add(get(x, "title"), coalesce(get(x, "jobUrl"), get(x, "applyUrl")), get(x, "location"), postedISO(get(x, "publishedAt")))
		}
	case "smartrecruiters":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(get(d, "content")) {
			add(get(x, "name"), fmt.Sprintf("https://jobs.smartrecruiters.com/%s/%s", b.Slug, strOr(get(x, "id"), "undefined")),
				coalesce(get(x, "location", "fullLocation"), get(x, "location", "city")), postedISO(get(x, "releasedDate")))
		}
	case "gem":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(d) {
			add(get(x, "title"), get(x, "absolute_url"), get(x, "location", "name"), postedISO(coalesce(get(x, "first_published_at"), get(x, "created_at"))))
		}
	case "rippling":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(d) {
			add(get(x, "name"), get(x, "url"), get(x, "workLocation", "label"), "")
		}
	case "meta":
		// One GraphQL response line; ids only, no dates.
		d, err := decode(strings.Split(text, "\n")[0])
		if err != nil {
			return nil, err
		}
		for _, x := range arr(get(d, "data", "job_search_with_featured_jobs", "all_jobs")) {
			add(get(x, "title"), "https://www.metacareers.com/jobs/"+strOr(get(x, "id"), "undefined")+"/", joinStrings(arr(get(x, "locations")), "; ", nil), "")
		}
	case "workable":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(get(d, "jobs")) {
			loc := joinStrings([]any{get(x, "city"), get(x, "country")}, ", ", truthy)
			add(get(x, "title"), get(x, "url"), loc, postedISO(get(x, "published_on")))
		}
	case "atlassian":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(d) {
			add(get(x, "title"), coalesce(get(x, "applyUrl"), get(x, "portalJobPost", "portalUrl")), joinStrings(arr(get(x, "locations")), "; ", nil), "")
		}
	case "amazon":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(get(d, "jobs")) {
			add(get(x, "title"), "https://www.amazon.jobs"+strOr(get(x, "job_path"), "undefined"),
				coalesce(get(x, "normalized_location"), get(x, "location")), postedISO(get(x, "posted_date")))
		}
	case "workday":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		u, err := parseURL(b.URL)
		if err != nil {
			return nil, err
		}
		// .../wday/cxs/{tenant}/{site}/jobs  ->  https://host/{site}{externalPath}
		segs := strings.Split(u.EscapedPath(), "/")
		site := "undefined"
		if len(segs) > 4 {
			site = segs[4]
		}
		for _, x := range arr(get(d, "jobPostings")) {
			add(get(x, "title"), origin(u)+"/"+site+strOr(get(x, "externalPath"), "undefined"), get(x, "locationsText"), WorkdayPosted(str(get(x, "postedOn")), now))
		}
	case "eightfold":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		u, err := parseURL(b.URL)
		if err != nil {
			return nil, err
		}
		o := origin(u)
		positions := coalesce(get(d, "positions"), get(d, "data", "positions"))
		for _, x := range arr(positions) {
			path := strOr(coalesce(get(x, "canonicalPositionUrl"), get(x, "positionUrl")), "")
			link := path
			if !strings.HasPrefix(path, "http") {
				link = o + path
			}
			locs := arr(get(x, "locations"))
			if get(x, "locations") == nil {
				locs = []any{get(x, "location")}
			}
			add(get(x, "name"), link, joinStrings(locs, "; ", truthy), postedISO(coalesce(get(x, "postedTs"), get(x, "t_create"))))
		}
	case "jibe":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		u, err := parseURL(b.URL)
		if err != nil {
			return nil, err
		}
		o := origin(u)
		for _, x := range arr(get(d, "jobs")) {
			j := get(x, "data")
			add(get(j, "title"), o+"/jobs/"+strOr(get(j, "req_id"), "undefined"), get(j, "full_location"), postedISO(get(j, "posted_date")))
		}
	case "janestreet":
		// Intern titles here never say "intern"; the availability field does.
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(d) {
			avail := strOr(get(x, "availability"), "")
			if internAvl.MatchString(avail) {
				add(fmt.Sprintf("%s (%s)", strOr(get(x, "position"), "undefined"), strOr(get(x, "availability"), "undefined")),
					"https://www.janestreet.com/join-jane-street/position/"+strOr(get(x, "id"), "undefined")+"/", get(x, "city"), "")
			}
		}
	case "google":
		m := googleRe.FindStringSubmatch(text)
		if m == nil {
			return nil, errors.New("google: results payload not found")
		}
		d, err := decode(m[1])
		if err != nil {
			return nil, err
		}
		var rows []any
		if a := arr(d); len(a) > 0 {
			rows = arr(a[0])
		}
		for _, x := range rows {
			j := arr(x)
			at := func(i int) any {
				if i < len(j) {
					return j[i]
				}
				return nil
			}
			var locs []string
			for _, l := range arr(at(9)) {
				if la := arr(l); len(la) > 0 {
					locs = append(locs, strOr(la[0], ""))
				} else {
					locs = append(locs, "")
				}
			}
			var posted any
			if p := arr(at(12)); len(p) > 0 {
				posted = p[0]
			}
			add(at(1), "https://www.google.com/about/careers/applications/jobs/results/"+strOr(at(0), "undefined"), strings.Join(locs, "; "), postedISO(posted))
		}
	case "sitemap":
		// Citadel's career sitemap: only a URL slug per job, e.g. .../details/software-engineer-intern-us/
		path := b.Path
		if path == "" {
			path = "/details/"
		}
		for _, m := range locRe.FindAllStringSubmatch(text, -1) {
			loc, lastmod := m[1], m[2]
			slug := ""
			for _, p := range strings.Split(loc, "/") {
				if p != "" {
					slug = p
				}
			}
			if !strings.Contains(loc, path) {
				continue
			}
			title := wordRe.ReplaceAllStringFunc(strings.ReplaceAll(slug, "-", " "), strings.ToUpper)
			var posted any
			if lastmod != "" {
				posted = lastmod
			}
			add(title, loc, "", postedISO(posted))
		}
	case "uber":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(get(d, "jobs")) {
			var locs []any
			for _, l := range arr(get(x, "Locations")) {
				locs = append(locs, get(l, "Address"))
			}
			var path any
			if us := arr(get(x, "Urls")); len(us) > 0 {
				path = get(us[0], "Url")
			}
			add(get(x, "Title"), "https://jobs.uber.com"+strOr(path, "/en/jobs/"+strOr(get(x, "Reference"), "")+"/"), joinStrings(locs, "; ", truthy), postedISO(get(x, "DisplayDate")))
		}
	case "tiktok":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(get(d, "data", "job_post_list")) {
			// city_info nests city -> state -> country.
			var parts []any
			for c := get(x, "city_info"); c != nil; c = get(c, "parent") {
				parts = append(parts, get(c, "en_name"))
			}
			add(get(x, "title"), "https://lifeattiktok.com/search/"+strOr(get(x, "id"), "undefined"), joinStrings(parts, ", ", truthy), "")
		}
	case "linkedin":
		for _, card := range strings.Split(text, "<li>")[1:] {
			id := linkedinIDRe.FindStringSubmatch(card)
			title := linkedinTitleRe.FindStringSubmatch(card)
			if id == nil || title == nil {
				continue
			}
			loc, posted := "", ""
			if m := linkedinLocRe.FindStringSubmatch(card); m != nil {
				loc = m[1]
			}
			if m := linkedinDateRe.FindStringSubmatch(card); m != nil {
				posted = postedISO(m[1])
			}
			add(html.UnescapeString(title[1]), "https://www.linkedin.com/jobs/view/"+id[1]+"/", html.UnescapeString(loc), posted)
		}
	case "avature":
		for _, m := range avatureCardRe.FindAllStringSubmatch(text, -1) {
			add(html.UnescapeString(m[2]), m[1], html.UnescapeString(jsTrim(m[3])), "")
		}
	case "shopify":
		for _, m := range shopifyCardRe.FindAllStringSubmatch(text, -1) {
			add(html.UnescapeString(m[2]), "https://www.shopify.com"+m[1], html.UnescapeString(m[3]), "")
		}
	case "pinpoint":
		d, err := decode(text)
		if err != nil {
			return nil, err
		}
		for _, x := range arr(get(d, "data")) {
			title := strOr(get(x, "title"), "")
			// The employment type can say "Internship" where the title does not.
			if kind := strOr(get(x, "employment_type_text"), ""); internRe.MatchString(kind) && !internRe.MatchString(title) {
				title += " (" + kind + ")"
			}
			add(title, get(x, "url"), get(x, "location", "name"), "")
		}
	case "rss":
		for _, m := range itemRe.FindAllStringSubmatch(text, -1) {
			item := m[1]
			add(rssTag(item, "title"), rssTag(item, "link"), rssTag(item, "description"), postedISO(rssTag(item, "pubDate")))
		}
	case "deshaw":
		m := nextData.FindStringSubmatch(text)
		if m == nil {
			return nil, errors.New("deshaw: __NEXT_DATA__ not found")
		}
		d, err := decode(m[1])
		if err != nil {
			return nil, err
		}
		for _, x := range arr(get(d, "props", "pageProps", "internships")) {
			j := get(x, "data")
			var locs []any
			for _, l := range arr(get(j, "jobMetadata", "jobLocations")) {
				locs = append(locs, get(l, "name"))
			}
			add(get(j, "displayName"), "https://www.deshaw.com/careers/"+strOr(get(j, "jobUrl"), "undefined"), joinStrings(locs, "; ", nil), "")
		}
	}
	return out, nil
}

var (
	todayRe     = regexp.MustCompile(`(?i)today`)
	yesterdayRe = regexp.MustCompile(`(?i)yesterday`)
	daysAgoRe   = regexp.MustCompile(`(?i)(\d+)\+?\s+days?`)
)

// WorkdayPosted reads "Posted Today", "Posted Yesterday", "Posted 3 Days Ago",
// "Posted 30+ Days Ago".
func WorkdayPosted(s string, now time.Time) string {
	if s == "" {
		return ""
	}
	day := 24 * time.Hour
	switch {
	case todayRe.MatchString(s):
		return isoString(now)
	case yesterdayRe.MatchString(s):
		return isoString(now.Add(-day))
	}
	if m := daysAgoRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		return isoString(now.Add(-time.Duration(n) * day))
	}
	return ""
}

// ---- Meta ------------------------------------------------------------------------
// metacareers.com has no public API. Its search page carries an anti-CSRF token (LSD),
// and its GraphQL query is addressed by a doc_id that lives in a JS bundle and rotates
// with Meta's deploys, so the recipe caches the doc_id and rediscovers it on failure.

// Meta endpoints; vars so tests can point them elsewhere.
var (
	MetaPage      = "https://www.metacareers.com/jobsearch/?q=intern"
	MetaGraphQL   = "https://www.metacareers.com/graphql"
	MetaBrowserUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36"
)

var (
	lsdRe    = regexp.MustCompile(`"LSD",\[\],\{"token":"([^"]+)"`)
	scriptRe = regexp.MustCompile(`src="(https://static[^"]+\.js[^"]*)"`)
	docIDRe  = regexp.MustCompile(`CareersJobSearchResultsDataQuery_candidate_portalRelayOperation",\[\],\(function\([^)]*\)\{[^}]*?"(\d{10,})"`)
)

// MetaLsd is the page's LSD token ("" if absent).
func MetaLsd(html string) string {
	if m := lsdRe.FindStringSubmatch(html); m != nil {
		return m[1]
	}
	return ""
}

// MetaScripts are the page's static JS bundles, deduplicated in order.
func MetaScripts(html string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range scriptRe.FindAllStringSubmatch(html, -1) {
		s := strings.ReplaceAll(m[1], "&amp;", "&")
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// MetaDocID finds the search query's doc_id in a JS bundle ("" if absent).
func MetaDocID(js string) string {
	if m := docIDRe.FindStringSubmatch(js); m != nil {
		return m[1]
	}
	return ""
}

const metaVariables = `{"isLoggedIn":false,"search_input":{"q":"intern","divisions":[],"offices":[],"roles":[],"leadership_levels":[],"saved_jobs":[],"saved_searches":[],"sub_teams":[],"teams":[],"is_leadership":false,"is_remote_only":false,"sort_by_new":true,"results_per_page":null},"viewasUserID":null}`

// MetaSearchBody is the GraphQL form body.
func MetaSearchBody(lsd, docID string) string {
	return searchParams([][2]string{
		{"lsd", lsd},
		{"doc_id", docID},
		{"fb_api_req_friendly_name", "CareersJobSearchResultsDataQuery"},
		{"variables", metaVariables},
	})
}

// ---- community lists ------------------------------------------------------------

// Community list URLs; vars so tests can point them elsewhere.
var (
	SimplifyURL = "https://raw.githubusercontent.com/SimplifyJobs/Summer2027-Internships/dev/.github/scripts/listings.json"
	NuftURL     = "https://raw.githubusercontent.com/northwesternfintech/2027QuantInternships/main/README.md"
)

// ParseSimplify reads Simplify's listings.json.
func ParseSimplify(text string) ([]Posting, error) {
	d, err := decode(text)
	if err != nil {
		return nil, err
	}
	list, ok := d.([]any)
	if !ok {
		return nil, errors.New("JSON.parse(...) is not iterable")
	}
	out := []Posting{}
	for _, item := range list {
		x := obj(item)
		if x == nil || !truthy(x["active"]) || !truthy(x["is_visible"]) || !SimplifyWanted(x) {
			continue
		}
		out = append(out, Posting{
			Company:  jsTrim(jsString(x["company_name"], hasKey(x, "company_name"))),
			Title:    cleanTitle(str(x["title"])),
			Location: tasks.SliceUTF16(joinStrings(arr(x["locations"]), "; ", nil), 120),
			URL:      strOr(x["url"], ""),
			PostedAt: postedISO(x["date_posted"]),
			Source:   "simplify",
		})
	}
	return out, nil
}

var nuftRoles = map[string]string{
	"QR":  "Quant Research Intern",
	"QD":  "Quant Developer Intern",
	"QT":  "Quant Trading Intern",
	"SWE": "Software Engineering Intern",
}

var (
	tableLineRe = regexp.MustCompile(`^\|.*\|$`)
	mdLinkRe    = regexp.MustCompile(`\[([^\]]*)\]\(([^)]+)\)`)
)

// ParseNuft reads NUFT's generated README: '## Firm' sections, each with a
// |Role|Links| table whose cells hold [✅ label](url) links (❌ = closed). Hardware
// rows are skipped.
func ParseNuft(md string) []Posting {
	out := []Posting{}
	company := ""
	for _, raw := range strings.Split(md, "\n") {
		line := jsTrim(raw)
		if strings.HasPrefix(line, "## ") {
			company = jsTrim(line[3:])
			continue
		}
		if company == "" || company == "Contributing" || company == "Using This Repository" || !tableLineRe.MatchString(line) {
			continue
		}
		split := strings.Split(line, "|")
		cols := split[1 : len(split)-1]
		for i := range cols {
			cols[i] = jsTrim(cols[i])
		}
		role, ok := nuftRoles[cols[0]]
		if len(cols) != 2 || !ok {
			continue
		}
		for _, m := range mdLinkRe.FindAllStringSubmatch(cols[1], -1) {
			label, link := m[1], m[2]
			if strings.Contains(label, "❌") {
				continue
			}
			tag := jsTrim(strings.Replace(label, "✅", "", 1))
			title := role
			if tag != "" {
				title = role + " (" + tag + ")"
			}
			out = append(out, Posting{Company: company, Title: title, URL: jsTrim(link), Source: "nuft"})
		}
	}
	return out
}

// ---- message --------------------------------------------------------------------

// Ago is "posted 4m ago", "posted 10h ago", or "posted Sep 1" ("" when unknown).
func Ago(postedAt string, now time.Time) string {
	if postedAt == "" {
		return ""
	}
	t, ok := jsDate(postedAt)
	if !ok {
		return "posted Invalid Date"
	}
	mins := math.Max(0, jsRound(float64(now.Sub(t).Milliseconds())/60000))
	if mins < 60 {
		return fmt.Sprintf("posted %dm ago", int(mins))
	}
	if mins < 48*60 {
		return fmt.Sprintf("posted %dh ago", int(jsRound(mins/60)))
	}
	return "posted " + t.In(time.Local).Format("Jan 2")
}
