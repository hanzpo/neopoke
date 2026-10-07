package recipes

// Deadlines from a public course web page (e.g. CS 240's assignments table).
// Deterministic: finds tables whose header has a "due" column, reads one deadline per row.

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

// SiteDeadline is one dated item on a course page.
type SiteDeadline struct {
	Title string `json:"title"`
	Due   string `json:"due"` // ISO
}

var months = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8,
	"sep": 9, "sept": 9, "oct": 10, "nov": 11, "dec": 12,
}

var (
	tbaRe       = regexp.MustCompile(`(?i)\btba\b|\btbd\b|\$\(`)
	isoDayRe    = regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})`)
	monthDayRe  = regexp.MustCompile(`(?i)\b(jan|feb|mar|apr|may|jun|jul|aug|sept?|oct|nov|dec)[a-z]*\.?\s+(\d{1,2})(?:st|nd|rd|th)?(?:,?\s+(\d{4}))?`)
	dayMonthRe  = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)?\s+(jan|feb|mar|apr|may|jun|jul|aug|sept?|oct|nov|dec)[a-z]*\.?(?:,?\s+(\d{4}))?`)
	ampmTimeRe  = regexp.MustCompile(`(?i)\b(\d{1,2})(?::(\d{2}))?\s*(am|pm|a\.m\.|p\.m\.)\b`)
	clockTimeRe = regexp.MustCompile(`(?i)\b(\d{1,2}):(\d{2})\b`)
	ampmAfterRe = regexp.MustCompile(`(?i)^\s*(?:am|pm)`)
)

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// ParseDueDate reads "Tuesday, September 22, 2026 at 5pm" | "Sep 22, 2026 11:59 PM" |
// "2026-09-22 17:00" | "Oct 6" (year inferred) as Toronto time. ok is false for
// TBA/unparseable.
func ParseDueDate(text string, now time.Time) (string, bool) {
	t := jsTrim(collapse(text))
	if t == "" || tbaRe.MatchString(t) {
		return "", false
	}
	var y, m, d int
	if iso := isoDayRe.FindStringSubmatch(t); iso != nil {
		y, m, d = atoi(iso[1]), atoi(iso[2]), atoi(iso[3])
	} else {
		md := monthDayRe.FindStringSubmatch(t)
		dm := dayMonthRe.FindStringSubmatch(t)
		hasYear := false
		switch {
		case md != nil:
			m, d = months[strings.ToLower(md[1])], atoi(md[2])
			if md[3] != "" {
				y, hasYear = atoi(md[3]), true
			}
		case dm != nil:
			d, m = atoi(dm[1]), months[strings.ToLower(dm[2])]
			if dm[3] != "" {
				y, hasYear = atoi(dm[3]), true
			}
		default:
			return "", false
		}
		if !hasYear {
			// no year: the nearest occurrence that is not more than ~2 months in the past
			cy := now.In(time.Local).Year()
			cand := time.Date(cy, time.Month(m), d, 0, 0, 0, 0, time.UTC)
			if cand.Before(now.Add(-60 * 24 * time.Hour)) {
				y = cy + 1
			} else {
				y = cy
			}
		}
	}
	if m == 0 || d == 0 || y == 0 || m < 1 || m > 12 || d < 1 || d > 31 {
		return "", false
	}
	// time: "5pm", "5:00 pm", "17:00", "11:59PM"; default end of day
	h, mi := 23, 59
	if tm := ampmTimeRe.FindStringSubmatch(t); tm != nil {
		h, mi = atoi(tm[1]), 0
		if tm[2] != "" {
			mi = atoi(tm[2])
		}
		ap := strings.ReplaceAll(strings.ToLower(tm[3]), ".", "")
		if ap == "pm" && h < 12 {
			h += 12
		}
		if ap == "am" && h == 12 {
			h = 0
		}
	} else {
		// \b(\d{1,2}):(\d{2})\b(?!\s*(?:am|pm)), without lookahead
		for _, loc := range clockTimeRe.FindAllStringSubmatchIndex(t, -1) {
			if ampmAfterRe.MatchString(t[loc[1]:]) {
				continue
			}
			h, mi = atoi(t[loc[2]:loc[3]]), atoi(t[loc[4]:loc[5]])
			break
		}
	}
	if h > 23 || mi > 59 {
		return "", false
	}
	return isoString(tz.ZonedTime(y, m, d, h, mi, tz.Loc)), true
}

var (
	commentRe  = regexp.MustCompile(`<!--[\s\S]*?-->`)
	tagRe      = regexp.MustCompile(`<[^>]+>`)
	cellOpenRe = regexp.MustCompile(`(?i)<t[hd][^>]*>`)
	cellEndRe  = regexp.MustCompile(`(?i)<t[hd][^>]*>|</tr>`)
	strikeRe   = regexp.MustCompile(`(?i)<(s|del|strike)\b[^>]*>`)
	tableRe    = regexp.MustCompile(`(?i)<table[\s\S]*?</table>`)
	rowSplitRe = regexp.MustCompile(`(?i)<tr[^>]*>`)
	dueHeadRe  = regexp.MustCompile(`\bdue\b|deadline`)
	titleHead  = regexp.MustCompile(`assignment|what|item|name|title|task|assessment`)
	examRe     = regexp.MustCompile(`(?i)\b(exam|midterm|final|test)\b`)
	lineOpenRe = regexp.MustCompile(`(?i)<(li|p|h[2-6]|dt|dd)\b[^>]*>`)
	dueLineRe  = regexp.MustCompile(`(?i)^(.{2,80}?)\s*[(\[\-–—:,]*\s*\bdue\b\s*:?\s*(?:on\s+|by\s+)?(.+?)[)\]]?\s*\.?$`)
	titleTrail = regexp.MustCompile(`(?:` + ws + `|[:\-–—])+$`)
	slugRe     = regexp.MustCompile(`[^a-z0-9]+`)
)

func strip(html string) string {
	s := commentRe.ReplaceAllString(html, "")
	s = tagRe.ReplaceAllString(s, " ")
	for _, r := range [][2]string{{"&nbsp;", " "}, {"&amp;", "&"}, {"&lt;", "<"}, {"&gt;", ">"}, {"&#39;", "'"}, {"&quot;", `"`}} {
		s = strings.ReplaceAll(s, r[0], r[1])
	}
	return jsTrim(collapse(s))
}

// cells are the cells of one <tr>; tolerates unclosed <td>/<tr> (common on
// hand-written course pages).
func cells(row string) []string {
	var out []string
	pos := 0
	for {
		loc := cellOpenRe.FindStringIndex(row[pos:])
		if loc == nil {
			return out
		}
		start := pos + loc[1]
		end := len(row)
		if next := cellEndRe.FindStringIndex(row[start:]); next != nil {
			end = start + next[0]
		}
		out = append(out, strip(row[start:end]))
		pos = end
	}
}

var closers sync.Map // lowercased tag name -> *regexp.Regexp

// closerRe matches </name> case-insensitively (the TS backreference under /i).
func closerRe(name string) *regexp.Regexp {
	name = strings.ToLower(name)
	if re, ok := closers.Load(name); ok {
		return re.(*regexp.Regexp)
	}
	re := regexp.MustCompile(`(?i)</` + regexp.QuoteMeta(name) + `>`)
	closers.Store(name, re)
	return re
}

// pairedElements finds <name ...>inner</name> for the opening tags open matches (the
// TS used a backreference); a tag without its closer is skipped, as the regex
// engine would move on one character.
func pairedElements(html string, open *regexp.Regexp, fn func(inner string)) {
	pos := 0
	for pos < len(html) {
		loc := open.FindStringSubmatchIndex(html[pos:])
		if loc == nil {
			return
		}
		name := html[pos+loc[2] : pos+loc[3]]
		bodyStart := pos + loc[1]
		c := closerRe(name).FindStringIndex(html[bodyStart:])
		if c == nil {
			pos += loc[0] + 1
			continue
		}
		fn(html[bodyStart : bodyStart+c[0]])
		pos = bodyStart + c[1]
	}
}

// clean drops HTML comments and struck-out text (rescheduled dates are often left in
// as <s>old</s> new).
func clean(html string) string {
	s := commentRe.ReplaceAllString(html, "")
	var b strings.Builder
	pos := 0
	for pos < len(s) {
		loc := strikeRe.FindStringSubmatchIndex(s[pos:])
		if loc == nil {
			break
		}
		name := s[pos+loc[2] : pos+loc[3]]
		bodyStart := pos + loc[1]
		c := regexp.MustCompile(`(?i)</` + regexp.QuoteMeta(name) + `>`).FindStringIndex(s[bodyStart:])
		if c == nil {
			b.WriteString(s[pos : pos+loc[0]+1])
			pos += loc[0] + 1
			continue
		}
		b.WriteString(s[pos : pos+loc[0]])
		pos = bodyStart + c[1]
	}
	b.WriteString(s[pos:])
	return b.String()
}

// ParseCourseTables reads one deadline per row of every table with a "due" column.
func ParseCourseTables(html string, now time.Time) []SiteDeadline {
	out := []SiteDeadline{}
	seen := map[string]bool{}
	for _, table := range tableRe.FindAllString(clean(html), -1) {
		rows := rowSplitRe.Split(table, -1)[1:]
		if len(rows) < 2 {
			continue
		}
		header := cells(rows[0])
		dueCol, titleCol := -1, -1
		for i, c := range header {
			c = strings.ToLower(c)
			if dueCol < 0 && dueHeadRe.MatchString(c) {
				dueCol = i
			}
			if titleCol < 0 && titleHead.MatchString(c) {
				titleCol = i
			}
		}
		if dueCol < 0 {
			continue
		}
		titleCol = max(0, titleCol)
		for _, r := range rows[1:] {
			c := cells(r)
			if len(c) <= dueCol {
				continue
			}
			title := ""
			if titleCol < len(c) {
				title = c[titleCol]
			}
			due, ok := ParseDueDate(c[dueCol], now)
			// Exams: the "due" column holds the end time; the start is what matters. Take
			// the earliest time in the row.
			if ok && examRe.MatchString(title) {
				var times []string
				for i, x := range c {
					if i == titleCol {
						continue
					}
					if t, ok := ParseDueDate(x, now); ok {
						times = append(times, t)
					}
				}
				if len(times) > 0 {
					sort.Strings(times)
					due = times[0]
				}
			}
			if title == "" || !ok {
				continue
			}
			key := strings.ToLower(title)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, SiteDeadline{title, due})
		}
	}
	return out
}

// ParseDueLines reads list/paragraph items like "Assignment 1 (due September 25th at
// 5:00pm)" or "A2 — due Oct 2, 11:59pm".
func ParseDueLines(html string, now time.Time) []SiteDeadline {
	out := []SiteDeadline{}
	seen := map[string]bool{}
	pairedElements(clean(html), lineOpenRe, func(inner string) {
		text := strip(inner)
		hit := dueLineRe.FindStringSubmatch(text)
		if hit == nil {
			return
		}
		title := jsTrim(titleTrail.ReplaceAllString(hit[1], ""))
		due, ok := ParseDueDate(hit[2], now)
		if title == "" || !ok || seen[strings.ToLower(title)] {
			return
		}
		seen[strings.ToLower(title)] = true
		out = append(out, SiteDeadline{title, due})
	})
	return out
}

// ParseCoursePage is everything the page says is due: table rows first, then
// list/paragraph items not already covered.
func ParseCoursePage(html string, now time.Time) []SiteDeadline {
	items := ParseCourseTables(html, now)
	have := map[string]bool{}
	for _, i := range items {
		have[strings.ToLower(i.Title)] = true
	}
	for _, it := range ParseDueLines(html, now) {
		if !have[strings.ToLower(it.Title)] {
			items = append(items, it)
		}
	}
	return items
}

// Slug is a stable key for a title: "Assignment 1" -> "assignment-1",
// "Programming Question 1 (PQ1)" -> "programming-question-1-pq1".
func Slug(s string) string {
	s = slugRe.ReplaceAllString(strings.ToLower(s), "-")
	s = strings.TrimPrefix(s, "-")
	s = strings.TrimSuffix(s, "-")
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}
