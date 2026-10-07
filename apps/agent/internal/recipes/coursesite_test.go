package recipes

import (
	"reflect"
	"testing"
	"time"
)

var siteNow = time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)

func due(t *testing.T, text string) any {
	t.Helper()
	if s, ok := ParseDueDate(text, siteNow); ok {
		return s
	}
	return nil
}

func TestParseDueDateTorontoTime(t *testing.T) {
	cases := []struct {
		in   string
		want any
	}{
		{"Tuesday, September 22, 2026 at 5pm", "2026-09-22T21:00:00.000Z"},
		{"Sep 22, 2026 11:59 PM", "2026-09-23T03:59:00.000Z"},
		{"2026-12-01 17:00", "2026-12-01T22:00:00.000Z"},
		{"Oct 6", "2026-10-07T03:59:00.000Z"},                    // year inferred, end of day
		{"Friday, January 8 at 5pm", "2027-01-08T22:00:00.000Z"}, // rolls to next year, EST
		{"TBA", nil},
		{"When announced on piazza", nil},
		// extra cases, expectations taken from the TS: month-day wins over day-month
		// ("Sept 20" out of "22 Sept 2026"), a clock followed by pm-ish text is ignored,
		// an impossible hour fails, "13pm" stays 13:00.
		{"22 Sept 2026, 09:30", "2026-09-20T13:30:00.000Z"},
		{"Sep 22, 2026 10:00 pmish", "2026-09-23T03:59:00.000Z"},
		{"Sep 22, 2026 25:00", nil},
		{"Sep 22, 2026 13pm", "2026-09-22T17:00:00.000Z"},
	}
	for _, c := range cases {
		if got := due(t, c.in); got != c.want {
			t.Errorf("ParseDueDate(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestParseCourseTablesCS240Shape(t *testing.T) {
	html := `
  <table><thead><tr><th>Assignment</th><th>Release date (Tentative)</th><th>Due date and time</th><th>Files</th></tr></thead>
  <tbody>
  <tr><td>Assignment 1</td><td>Tuesday, September 10, 2026</td><td>Tuesday, September 22, 2026 at 5pm</td><td><a href="A1.pdf">A1.pdf</a> <!-- hidden -->
  <tr><td>Midterm Exam (In-person)</td><td>Thursday, October 22, 2026 at 4:30pm</td><td>Thursday, October 22, 2026 at 6:20pm</td><td></td>
  <tr><td>Final Exam</td><td>TBA</td><td>TBA</td><td></td>
  </table>
  <table><tr><th>What</th><th>When</th></tr><tr><td>Announcements</td><td>Daily</td></tr></table>`
	want := []SiteDeadline{
		{"Assignment 1", "2026-09-22T21:00:00.000Z"},
		{"Midterm Exam (In-person)", "2026-10-22T20:30:00.000Z"}, // exam start, not end
	}
	if got := ParseCourseTables(html, siteNow); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestSlugIsStable(t *testing.T) {
	if got := Slug("Programming Question 1 (PQ1)"); got != "programming-question-1-pq1" {
		t.Fatal(got)
	}
}

func TestStruckOutDatesIgnored(t *testing.T) {
	html := `<table><tr><th>Assignment</th><th>Due Date</th></tr>
  <tr><td><a href="a1.pdf">Assignment 1</a></td><td>Wednesday September 30 &mdash; 10:00 pm</td></tr>
  <tr><td>Assignment 2</td><td><s>Wednesday October 8th</s> Friday October 10th &mdash; 10:00 pm</td></tr>
  <tr><td>ARM Reading</td><td></td></tr></table>`
	want := []SiteDeadline{
		{"Assignment 1", "2026-10-01T02:00:00.000Z"},
		{"Assignment 2", "2026-10-11T02:00:00.000Z"},
	}
	if got := ParseCourseTables(html, siteNow); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}

func TestDueListItemsCS241Style(t *testing.T) {
	html := `<ul>
  <!--<li>No assignments are currently available.</li>-->
  <!--<li><a href="$(x)">Assignment n</a> (due $(date) at $(time))</li>-->
  <li><a href="/~cs241/a1/">Assignment 1</a> (due September 25th at 5:00pm)</li>
  <li><!--<a href="/~cs241/a3/">-->Assignment 3<!--</a>--> (due October 9th at 5:00pm)</li>
  <li>Read the outline.</li></ul>`
	want := []SiteDeadline{
		{"Assignment 1", "2026-09-25T21:00:00.000Z"},
		{"Assignment 3", "2026-10-09T21:00:00.000Z"},
	}
	if got := ParseDueLines(html, siteNow); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
	if n := len(ParseCoursePage(html, siteNow)); n != 2 {
		t.Fatalf("page items = %d", n)
	}
}

func TestCleanAndPairedElementsEdgeCases(t *testing.T) {
	// An unclosed <s> is left alone; <del> and <STRIKE> are removed case-insensitively.
	if got := clean("a <s>x b <del>y</DEL> c <STRIKE>z</strike> d"); got != "a <s>x b  c  d" {
		t.Fatalf("clean = %q", got)
	}
	// <p> without a closer is skipped; the next element still parses.
	html := `<p>Intro <h3>A4 — due Oct 2, 11:59pm</h3><dd>Project: due by Nov 3</dd>`
	got := ParseDueLines(html, siteNow)
	want := []SiteDeadline{{"A4", "2026-10-03T03:59:00.000Z"}, {"Project", "2026-11-04T04:59:00.000Z"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
}
