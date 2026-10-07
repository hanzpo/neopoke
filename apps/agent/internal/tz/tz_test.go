package tz

import (
	"testing"
	"time"
)

func iso(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// Expected values are what the TS helpers printed under Node 26.
func TestFormatsMatchNode(t *testing.T) {
	if got := FmtDateTime(ParseISO("2026-03-08T07:30:00Z")); got != "Sun, Mar 8, 3:30 AM" {
		t.Fatal(got)
	}
	if got := FmtDateTime(ParseISO("2026-09-30T03:59:00Z")); got != "Tue, Sep 29, 11:59 PM" {
		t.Fatal(got)
	}
	if got := FmtClock(ParseISO("2026-11-01T17:05:00Z")); got != "12:05 PM" {
		t.Fatal(got)
	}
}

func TestZonedTimeMatchesNode(t *testing.T) {
	cases := map[string]time.Time{
		"2026-03-08T08:00:00.000Z": ZonedTime(2026, 3, 8, 3, 0, nil),
		"2026-11-01T05:30:00.000Z": ZonedTime(2026, 11, 1, 1, 30, nil),
		"2026-10-07T04:00:00.000Z": StartOfDayString("2026-10-07", nil),
	}
	cases["2026-10-07T04:00:00.000Z "] = StartOfDay(ParseISO("2026-10-08T02:00:00Z"), nil)
	for want, got := range cases {
		if iso(got) != want[:24] {
			t.Errorf("want %s got %s", want, iso(got))
		}
	}
}
