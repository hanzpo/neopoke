package recipes

import (
	"strings"
	"testing"
	"time"
)

func date(s string) time.Time { t, _ := parseDay(s); return t }

// Ovulation on Thu Oct 8 2026 with a 28-day cycle: the period began Sep 24.
var hers = Cycle{LastPeriod: date("2026-09-24"), Length: 28}

func TestCycleLandmarks(t *testing.T) {
	cases := map[string]string{
		"2026-10-02": "",
		"2026-10-03": "🌸 Her fertile window starts today and runs through Thu, Oct 8, when ovulation is expected.",
		"2026-10-07": "🌸 Her ovulation is expected tomorrow (Thu, Oct 8). The fertile window runs through then.",
		"2026-10-08": "🌸 Her ovulation is expected today, the last day of the fertile window. Her next period should start around Thu, Oct 22.",
		"2026-10-09": "",
		"2026-10-17": "🩸 Her period should start in about 5 days (Thu, Oct 22). PMS may show up around now.",
		"2026-10-21": "🩸 Her period should start tomorrow (Thu, Oct 22).",
		"2026-10-22": "🩸 Her period should start today. When it does, tell me (\"her period started today\") so I keep the dates right.",
		// With no new start logged, the cycle rolls forward on its own.
		"2026-11-04": "🌸 Her ovulation is expected tomorrow (Thu, Nov 5). The fertile window runs through then.",
	}
	for day, want := range cases {
		if got := hers.Notice(date(day)); got != want {
			t.Errorf("%s:\n got %q\nwant %q", day, got, want)
		}
	}
	// The day Hanz logs a start, there is nothing to predict.
	if got := (Cycle{LastPeriod: date("2026-10-20"), Length: 28}).Notice(date("2026-10-20")); got != "" {
		t.Fatal(got)
	}
	named := hers
	named.Name = "Mia"
	if got := named.Notice(date("2026-10-07")); !strings.HasPrefix(got, "🌸 Mia's ovulation is expected tomorrow") {
		t.Fatal(got)
	}
}

func TestCycleNextDatesAndOtherLengths(t *testing.T) {
	n := hers.Next(date("2026-10-07"))
	if n.Ovulation != date("2026-10-08") || n.FertileStart != date("2026-10-03") || n.NextPeriod != date("2026-10-22") {
		t.Fatalf("%+v", n)
	}
	n = hers.Next(date("2026-10-10")) // past ovulation: the next one
	if n.Ovulation != date("2026-11-05") || n.NextPeriod != date("2026-10-22") {
		t.Fatalf("%+v", n)
	}
	long := Cycle{LastPeriod: date("2026-09-24"), Length: 32}
	if got := long.Notice(date("2026-10-12")); !strings.Contains(got, "ovulation is expected today") {
		t.Fatalf("32-day cycle ovulates on day 18: %q", got)
	}
	// Toronto's calendar day, not UTC's: 11pm on Oct 7 in Toronto is still Oct 7.
	if got := day(time.Date(2026, 10, 8, 3, 0, 0, 0, time.UTC)); got != date("2026-10-07") {
		t.Fatal(got)
	}
}

func TestCycleRecipePostsOncePerDay(t *testing.T) {
	te := newTestEnv(t, func(r seen) (int, string, map[string]string) { return 200, `{}`, nil })
	te.Now = func() time.Time { return time.Date(2026, 10, 7, 13, 0, 0, 0, time.UTC) }
	if err := runCycle(te.Env, nil); err != nil {
		t.Fatal(err)
	}
	if len(te.notices()) != 0 || !strings.Contains(te.out.String(), "cycle: off") {
		t.Fatal("posted while off")
	}
	te.set(t, "cycle.enabled", true)
	te.set(t, "cycle.last_period", "2026-09-24")
	te.set(t, "notify.room", "!main")
	te.set(t, "cycle.room", "!cycle")
	if err := runCycle(te.Env, []string{"--dry-run"}); err != nil || len(te.notices()) != 0 {
		t.Fatal("dry run posted", err)
	}
	if err := runCycle(te.Env, nil); err != nil {
		t.Fatal(err)
	}
	if err := runCycle(te.Env, nil); err != nil {
		t.Fatal(err)
	}
	n := te.notices()
	if len(n) != 1 || n[0]["roomId"] != "!cycle" || n[0]["source"] != "recipe:cycle" || !strings.Contains(n[0]["text"].(string), "ovulation is expected tomorrow (Thu, Oct 8)") {
		t.Fatalf("%v", n)
	}
	te.out.Reset()
	if err := runCycle(te.Env, []string{"status"}); err != nil || !strings.Contains(te.out.String(), "day 14 of 28; fertile window Sat, Oct 3 to Thu, Oct 8; ovulation Thu, Oct 8; next period Thu, Oct 22") {
		t.Fatalf("%v %q", err, te.out.String())
	}
	te.set(t, "cycle.last_period", "Sept 24")
	if err := runCycle(te.Env, nil); err == nil || !strings.Contains(err.Error(), "must be a date like") {
		t.Fatal(err)
	}
}
