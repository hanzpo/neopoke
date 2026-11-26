// Package tz holds the one timezone Hanz sees everything in, and its formats.
// Nothing in this system is UTC-facing.
package tz

import (
	"os"
	"regexp"
	"time"
)

// Name is the zone every user-facing time is shown in: $NEOPOKE_TZ, else Toronto.
var Name = zoneName()

func zoneName() string {
	if z := os.Getenv("NEOPOKE_TZ"); z != "" {
		return z
	}
	return "America/Toronto"
}

// Loc is Name, loaded once.
var Loc = mustLoad(Name)

func mustLoad(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return l
}

// Load returns the location for name, or Loc when name is empty.
func Load(name string) (*time.Location, error) {
	if name == "" || name == Name {
		return Loc, nil
	}
	return time.LoadLocation(name)
}

// FmtDateTime is "Tue, Sep 29, 11:59 PM": the one format for a deadline or an event.
func FmtDateTime(t time.Time) string { return t.In(Loc).Format("Mon, Jan 2, 3:04 PM") }

// FmtClock is "11:59 PM", for things already known to be today.
func FmtClock(t time.Time) string { return t.In(Loc).Format("3:04 PM") }

// ParseISO parses an ISO-8601 instant as JavaScript's Date would (with or without
// fractional seconds or an offset). Zero time on failure.
func ParseISO(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000Z07:00", "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// ZonedTime converts a wall-clock time in loc to the instant, the same way the TS
// helper did: guess UTC, measure the zone's offset at the guess, subtract it.
// DST-aware away from the transition hour.
func ZonedTime(y, m, d, h, mi int, loc *time.Location) time.Time {
	if loc == nil {
		loc = Loc
	}
	guess := time.Date(y, time.Month(m), d, h, mi, 0, 0, time.UTC)
	p := guess.In(loc)
	asUTC := time.Date(p.Year(), p.Month(), p.Day(), p.Hour(), p.Minute(), p.Second(), 0, time.UTC)
	offset := asUTC.Sub(guess)
	return guess.Add(-offset)
}

var dayRe = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})$`)

// StartOfDay is local midnight in loc for the day containing t.
func StartOfDay(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = Loc
	}
	p := t.In(loc)
	return ZonedTime(p.Year(), int(p.Month()), p.Day(), 0, 0, loc)
}

// StartOfDayString is StartOfDay for "YYYY-MM-DD" (a calendar day) or an ISO instant.
func StartOfDayString(s string, loc *time.Location) time.Time {
	if m := dayRe.FindStringSubmatch(s); m != nil {
		var y, mo, d int
		for i, p := range m[1:] {
			n := 0
			for _, c := range p {
				n = n*10 + int(c-'0')
			}
			switch i {
			case 0:
				y = n
			case 1:
				mo = n
			case 2:
				d = n
			}
		}
		if loc == nil {
			loc = Loc
		}
		return ZonedTime(y, mo, d, 0, 0, loc)
	}
	return StartOfDay(ParseISO(s), loc)
}
