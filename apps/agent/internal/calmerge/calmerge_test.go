package calmerge

import (
	"strings"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/google"
	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

func ev(id, summary, start, end string, neoKey string) google.EventOut {
	e := google.EventOut{ID: id, Summary: summary, StartAt: start, EndAt: end, Updated: "u-" + id}
	if neoKey != "" {
		e.NeoKey, e.Neo = &neoKey, true
	}
	return e
}

func allDay(id, summary, day string) google.EventOut {
	start := tz.StartOfDayString(day, tz.Loc)
	return google.EventOut{ID: id, Summary: summary, Start: day, StartAt: start.UTC().Format(time.RFC3339), EndAt: start.AddDate(0, 0, 1).UTC().Format(time.RFC3339), AllDay: true, Updated: "u-" + id}
}

// From the real calendar, Oct 27 2026. Times are UTC; Toronto is UTC-5 in November.
var (
	a5Stale = ev("a5old", "CS 241: Assignment 5 due", "2026-11-07T20:00:00Z", "2026-11-07T22:00:00Z", "")
	a5Block = ev("a5blk", "CS 241: Assignment 5 due", "2026-11-09T19:00:00Z", "2026-11-09T22:00:00Z", "")
	a5Site  = ev("a5site", "CS 241: Assignment 5 due", "2026-11-09T22:00:00Z", "2026-11-09T22:15:00Z", "deadline:CS 241:site:a5")
	a5Row   = Source{ID: "S1", Kind: "the course website", Text: "the course website lists CS 241: Assignment 5, due Monday, November 9, 2026, 5:00 PM (2026-11-09T22:00:00Z)",
		At: tz.ParseISO("2026-11-09T22:00:00Z"), Events: []string{"a5site"}}

	statEarly = ev("m1", "STAT 231 Assignment #1 due", "2026-11-02T03:59:00Z", "2026-11-02T04:14:00Z", "mail:x1:0")
	statLate  = ev("m2", "STAT 231 Assignment #1 due", "2026-11-02T04:59:00Z", "2026-11-02T05:14:00Z", "mail:x2:0")
	statMail  = Source{ID: "S1", Kind: "an email", Text: "Assignment #1 is due on Sunday, November 1 at 11:59 PM on Crowdmark.", Events: []string{"m2"}}

	pq2Block = ev("pqa", "CS 240: PQ2 due", "2026-12-08T20:00:00Z", "2026-12-08T22:00:00Z", "")
	pq2Site  = ev("pqb", "CS 240: Programming Question 2 (PQ2) due", "2026-12-08T22:00:00Z", "2026-12-08T22:15:00Z", "deadline:CS 240:site:pq2")

	orthoMine  = ev("o1", "ortho", "2026-11-06T15:00:00Z", "2026-11-06T16:00:00Z", "")
	orthoAgent = func() google.EventOut {
		e := ev("o2", "Hanz Nathan — orthodontic appointment", "2026-11-06T15:00:00Z", "2026-11-06T16:00:00Z", "")
		e.Location = "STO Orthodontist Centre"
		return e
	}()
)

func a5Cluster() Cluster {
	return Cluster{IDs: []string{"a5old", "a5blk", "a5site"}, Confidence: 0.95, Kind: "deadline", Summary: "CS 241: Assignment 5 due",
		Claims: map[string]string{"a5old": "2026-11-07T22:00:00Z", "a5blk": "2026-11-09T22:00:00Z", "a5site": "2026-11-09T22:00:00Z"},
		Time:   "2026-11-09T22:00:00Z", TimeFrom: "S1", Quote: "due Monday, November 9, 2026, 5:00 PM", Keep: "a5blk"}
}

var a5All = []google.EventOut{a5Stale, a5Block, a5Site}

func TestSourceBackedTimeBeatsAStaleEarlierEntry(t *testing.T) {
	p, err := Build(a5Cluster(), a5All, []Source{a5Row})
	if err != nil {
		t.Fatal(err)
	}
	if p.Keep != "a5site" || p.Start != "2026-11-09T21:45:00Z" || p.End != "2026-11-09T22:00:00Z" || !p.Deadline || p.Auto() {
		t.Fatalf("%+v", p)
	}
	if len(p.Removed()) != 2 || p.Source != "the course website" {
		t.Fatalf("%+v", p)
	}
}

func TestWithoutASourceTheEarliestClaimWins(t *testing.T) {
	c := a5Cluster()
	c.TimeFrom, c.Quote = "a5blk", ""
	if _, err := Build(c, a5All, []Source{a5Row}); err == nil || !strings.Contains(err.Error(), "earliest") {
		t.Fatal(err)
	}
	c.Time, c.TimeFrom = "2026-11-07T22:00:00Z", "a5old"
	p, err := Build(c, a5All, nil)
	if err != nil || p.End != "2026-11-07T22:00:00Z" {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestTheModelCannotMoveATimeLaterOrInventOne(t *testing.T) {
	for name, mutate := range map[string]func(*Cluster){
		"quote not in the source": func(c *Cluster) { c.Quote = "due Monday, November 9 at 5:00 PM sharp" },
		"quote without the date":  func(c *Cluster) { c.Quote = "Assignment 5" },
		"no quote":                func(c *Cluster) { c.Quote = "" },
		"invented time":           func(c *Cluster) { c.Time = "2026-11-09T23:00:00Z" },
		"claim not on the entry":  func(c *Cluster) { c.Claims["a5old"] = "2026-11-08T22:00:00Z" },
		"claim missing":           func(c *Cluster) { delete(c.Claims, "a5blk") },
		"unknown entry":           func(c *Cluster) { c.IDs = append(c.IDs, "nope") },
		"unknown source":          func(c *Cluster) { c.TimeFrom = "S9" },
	} {
		c := a5Cluster()
		mutate(&c)
		if _, err := Build(c, a5All, []Source{a5Row}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNeverLaterThanTheEntriesOwnStructuredSource(t *testing.T) {
	late := ev("late", "CS 241: Assignment 5 due", "2026-11-10T04:59:00Z", "2026-11-10T05:00:00Z", "")
	other := Source{ID: "S2", Kind: "an email", Text: "Assignment 5 is now due November 9 at 11:59 PM"}
	c := Cluster{IDs: []string{"a5site", "late"}, Kind: "deadline", Confidence: 1,
		Claims: map[string]string{"a5site": "2026-11-09T22:00:00Z", "late": "2026-11-10T04:59:00Z"},
		Time:   "2026-11-10T04:59:00Z", TimeFrom: "S2", Quote: "due November 9 at 11:59 PM"}
	if _, err := Build(c, []google.EventOut{a5Site, late}, []Source{a5Row, other}); err == nil || !strings.Contains(err.Error(), "after S1") {
		t.Fatal(err)
	}
	// A row for some other item does not bind this one.
	a4 := Source{ID: "S3", Kind: "D2L", Text: "A4 due Nov 2", At: tz.ParseISO("2026-11-02T22:00:00Z")}
	c = a5Cluster()
	if _, err := Build(c, a5All, []Source{a5Row, a4}); err != nil {
		t.Fatal(err)
	}
}

func TestTwoEmailsAnHourApartTakeTheTimeTheEmailStates(t *testing.T) {
	c := Cluster{IDs: []string{"m1", "m2"}, Kind: "deadline", Confidence: 0.9, Summary: "STAT 231 Assignment #1 due",
		Claims: map[string]string{"m1": "2026-11-02T03:59:00Z", "m2": "2026-11-02T04:59:00Z"},
		Time:   "2026-11-02T04:59:00Z", TimeFrom: "S1", Quote: "due on Sunday, November 1 at 11:59 PM"}
	p, err := Build(c, []google.EventOut{statEarly, statLate}, []Source{statMail})
	if err != nil || p.End != "2026-11-02T04:59:00Z" || !p.Auto() {
		t.Fatalf("%+v %v", p, err)
	}
	if got := p.Keys(); len(got) != 1 {
		t.Fatal(got)
	}
	// Without the email, the earlier one stands.
	c.Time, c.TimeFrom, c.Quote = "2026-11-02T03:59:00Z", "m1", ""
	if p, err = Build(c, []google.EventOut{statEarly, statLate}, nil); err != nil || p.End != "2026-11-02T03:59:00Z" {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestAppointmentKeepsTheLengthAndALocation(t *testing.T) {
	c := Cluster{IDs: []string{"o1", "o2"}, Kind: "appointment", Confidence: 0.9, Summary: "Orthodontist",
		Claims: map[string]string{"o1": "2026-11-06T15:00:00Z", "o2": "2026-11-06T15:00:00Z"},
		Time:   "2026-11-06T15:00:00Z", TimeFrom: "o1", Keep: "o1"}
	p, err := Build(c, []google.EventOut{orthoMine, orthoAgent}, nil)
	if err != nil || p.Keep != "o1" || p.Start != "2026-11-06T15:00:00Z" || p.End != "2026-11-06T16:00:00Z" || p.Location != "STO Orthodontist Centre" || p.Auto() {
		t.Fatalf("%+v %v", p, err)
	}
	if p.Reminders[1] != 60 {
		t.Fatal(p.Reminders)
	}
}

func TestATimedClaimBeatsAnAllDayOneTheSameDay(t *testing.T) {
	day := allDay("d", "CodeVita registration deadline", "2026-11-12")
	timed := ev("t", "TCS CodeVita registration deadline", "2026-11-12T22:00:00Z", "2026-11-12T22:15:00Z", "")
	c := Cluster{IDs: []string{"d", "t"}, Kind: "deadline", Confidence: 0.9,
		Claims: map[string]string{"d": day.StartAt, "t": timed.StartAt}, Time: day.StartAt, TimeFrom: "d"}
	if _, err := Build(c, []google.EventOut{day, timed}, nil); err == nil {
		t.Fatal("the all-day claim is not the earliest")
	}
	c.Time, c.TimeFrom = timed.StartAt, "t"
	p, err := Build(c, []google.EventOut{day, timed}, nil)
	if err != nil || p.End != "2026-11-12T22:00:00Z" {
		t.Fatalf("%+v %v", p, err)
	}
	// Two all-day claims: the earlier day wins and the entry stays all-day.
	early := allDay("e", "CodeVita registration deadline", "2026-11-11")
	c = Cluster{IDs: []string{"e", "d"}, Kind: "deadline", Confidence: 0.9,
		Claims: map[string]string{"e": early.StartAt, "d": day.StartAt}, Time: early.StartAt, TimeFrom: "e"}
	if p, err = Build(c, []google.EventOut{early, day}, nil); err != nil || p.Start != "2026-11-11" || p.End != "2026-11-11" {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestVetoes(t *testing.T) {
	recurring := ev("r1", "Pay Credit Card", "2026-11-08T05:00:00Z", "2026-11-09T05:00:00Z", "")
	recurring.Recurring = true
	invite := ev("i1", "CS 240: Assignment 3 due", "2026-11-03T22:00:00Z", "2026-11-03T22:15:00Z", "")
	invite.Invited = true
	for name, pair := range map[string][2]google.EventOut{
		"different courses":      {ev("x", "CS 240: Assignment 3 due", "2026-11-03T22:00:00Z", "", ""), ev("y", "CS 251: Assignment 3 due", "2026-11-03T22:00:00Z", "", "")},
		"different numbers":      {ev("x", "CS 240: Assignment 3 due", "2026-11-03T22:00:00Z", "", ""), ev("y", "CS 240: A4 due", "2026-11-04T22:00:00Z", "", "")},
		"quiz vs tutorial quiz":  {ev("x", "Quiz 3 due (Ch 4, Ch 5)", "2026-11-11T03:00:00Z", "", ""), ev("y", "STAT 231 Tutorial Quiz 3", "2026-11-11T15:30:00Z", "", "")},
		"midterm vs midterm 2":   {ev("x", "CS 251: Midterm", "2026-11-12T20:20:00Z", "", ""), ev("y", "CS 251 Midterm 2", "2026-11-12T20:20:00Z", "", "")},
		"midterm vs assignment":  {ev("x", "STAT 231 Midterm", "2026-11-04T00:00:00Z", "", ""), ev("y", "STAT 231 Assignment #1 due", "2026-11-02T04:59:00Z", "", "")},
		"more than a week":       {ev("x", "CS 241: Assignment 5 due", "2026-11-01T22:00:00Z", "", ""), ev("y", "CS 241: Assignment 5 due", "2026-11-09T22:01:00Z", "", "")},
		"recurring":              {recurring, ev("y", "Pay Credit Card", "2026-11-08T14:00:00Z", "", "")},
		"invite":                 {invite, a5Site},
		"all-day on another day": {allDay("x", "Passport form", "2026-11-25"), ev("y", "fill in form for passport renewal", "2026-11-26T23:45:00Z", "", "")},
	} {
		if err := Veto(pair[:]); err == nil {
			t.Errorf("%s: no veto", name)
		}
	}
	for name, pair := range map[string][2]google.EventOut{
		"pq2 spelled two ways": {pq2Block, pq2Site},
		"A3 and Assignment 3":  {ev("x", "CS 240 A3", "2026-11-03T20:00:00Z", "", ""), ev("y", "CS 240: Assignment 3 due", "2026-11-03T22:00:00Z", "", "")},
		"lowercase course":     {ev("x", "cs240 assignment 3", "2026-11-03T20:00:00Z", "", ""), ev("y", "CS 240: Assignment 3 due", "2026-11-03T22:00:00Z", "", "")},
		"no numbers at all":    {orthoMine, orthoAgent},
	} {
		if err := Veto(pair[:]); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestGroupsFindTheRealDuplicatesAndLeaveTheRestAlone(t *testing.T) {
	unrelated := ev("u", "philippine consulate passport renewal visit", "2026-11-27T20:00:00Z", "2026-11-27T22:45:00Z", "")
	stat := ev("s", "STAT 231 Midterm", "2026-11-04T00:00:00Z", "2026-11-04T02:00:00Z", "")
	groups := Groups([]google.EventOut{a5Stale, a5Block, a5Site, orthoMine, orthoAgent, unrelated, stat, pq2Block, pq2Site}, 20)
	var got []string
	for _, g := range groups {
		got = append(got, IDKey(g))
	}
	want := map[string]bool{"a5blk a5old a5site": true, "o1 o2": true, "pqa pqb": true}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for _, g := range got {
		if !want[g] {
			t.Fatal(got)
		}
	}
	if s := Similar("CS 241 A5", tz.ParseISO("2026-11-09T22:00:00Z"), a5All); len(s) != 3 {
		t.Fatal(s)
	}
}

func TestDescriptionKeepsEveryLineOnce(t *testing.T) {
	a := a5Site
	a.Description = "https://student.cs.uwaterloo.ca/~cs241/assignments/\n\n(added by neo from the course website)"
	b := a5Block
	b.Description = "Deadline: November 9, 2026 at 5:00 PM EST.\nhttps://student.cs.uwaterloo.ca/~cs241/assignments/"
	got := describe([]google.EventOut{b, a}, a.ID)
	want := "https://student.cs.uwaterloo.ca/~cs241/assignments/\nDeadline: November 9, 2026 at 5:00 PM EST.\n\n(neo merged 2 calendar entries into this one)"
	if got != want {
		t.Fatalf("%q", got)
	}
}
