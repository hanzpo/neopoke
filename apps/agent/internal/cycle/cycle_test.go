package cycle

import (
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

func days(spec map[string]string) []Day {
	var out []Day
	for d, f := range spec {
		out = append(out, Day{Day: d, Flow: f})
	}
	return sortDays(out)
}

func sortDays(d []Day) []Day {
	for i := range d {
		for j := i + 1; j < len(d); j++ {
			if d[j].Day < d[i].Day {
				d[i], d[j] = d[j], d[i]
			}
		}
	}
	return d
}

func TestPeriodsJoinShortGapsAndIgnoreSpotting(t *testing.T) {
	p := Periods(days(map[string]string{
		"2026-08-01": "heavy", "2026-08-02": "medium", "2026-08-04": "light", // a day off still one period
		"2026-08-20": "spotting",
		"2026-08-30": "medium", "2026-08-31": "light",
	}))
	if len(p) != 2 || p[0].Start != "2026-08-01" || p[0].End != "2026-08-04" || p[0].Days != 4 || p[0].Length != 29 || p[1].Length != 0 {
		t.Fatalf("%+v", p)
	}
}

func TestSummaryUsesTheSettingUntilTwoCyclesThenTheAverage(t *testing.T) {
	today := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	one := Summarize(days(map[string]string{"2026-09-24": "medium"}), today, 30)
	if !one.Estimated || one.AvgCycle != 30 || one.CycleDay != 17 || one.Next[0].PeriodStart != "2026-10-24" || one.Next[0].Ovulation != "2026-10-10" || one.Phase != "fertile" {
		t.Fatalf("%+v", one)
	}
	three := Summarize(days(map[string]string{
		"2026-08-01": "medium", "2026-08-02": "medium", "2026-08-03": "light",
		"2026-08-27": "heavy", "2026-08-28": "light", "2026-08-29": "light",
		"2026-09-24": "medium", "2026-09-25": "medium", "2026-09-26": "light",
	}), today, 30)
	if three.Estimated || three.AvgCycle != 27 || three.Spread != 2 || three.AvgPeriod != 3 || three.Next[0].PeriodStart != "2026-10-21" {
		t.Fatalf("%+v", three)
	}
	if got := Summarize(days(map[string]string{"2026-09-24": "medium", "2026-09-25": "heavy"}), time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC), 28).Phase; got != "period" {
		t.Fatalf("phase on day 2 = %s", got)
	}
}

func TestLateMovesThePredictionToTomorrow(t *testing.T) {
	s := Summarize(days(map[string]string{"2026-09-01": "medium"}), time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC), 28)
	if s.Late != 4 || s.Phase != "late" || s.Next[0].PeriodStart != "2026-10-04" {
		t.Fatalf("%+v", s)
	}
}

func TestNothingLogged(t *testing.T) {
	s := Summarize(nil, time.Now(), 28)
	if s.CycleDay != 0 || len(s.Next) != 0 || s.Days == nil || s.Periods == nil {
		t.Fatalf("%+v", s)
	}
}

func TestStoreSetsReplacesAndDeletesEmptyDays(t *testing.T) {
	d, _ := db.Open(":memory:")
	defer d.Close()
	s, err := New(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Set(Day{Day: "2026-09-24", Flow: "medium", Symptoms: []string{" Cramps", "cramps", "fatigue"}}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Days()
	if len(got) != 1 || len(got[0].Symptoms) != 2 || got[0].Symptoms[0] != "cramps" {
		t.Fatalf("%+v", got)
	}
	if _, err := s.Set(Day{Day: "2026-09-24", Flow: "gushing"}); err == nil {
		t.Fatal("bad flow accepted")
	}
	if _, err := s.Set(Day{Day: "24/9"}); err != ErrBadDay {
		t.Fatal("bad day accepted")
	}
	s.Set(Day{Day: "2026-09-24"})
	if got, _ := s.Days(); len(got) != 0 {
		t.Fatalf("empty day kept: %+v", got)
	}
}
