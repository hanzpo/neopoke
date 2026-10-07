package scheduler

import (
	"reflect"
	"sort"
	"testing"
	"time"
)

func mustParse(t *testing.T, expr string) *CronSpec {
	t.Helper()
	s, err := ParseCron(expr)
	if err != nil {
		t.Fatalf("%q: %v", expr, err)
	}
	return s
}

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestCronParsesRangesStepsNamesAndTimezone(t *testing.T) {
	spec := mustParse(t, "*/15 9-17 * jan,mar mon-fri")
	if !CronMatches(spec, at("2025-01-06T14:30:00Z"), "America/Toronto") {
		t.Fatal("want match")
	}
	if CronMatches(spec, at("2025-01-06T14:31:00Z"), "America/Toronto") {
		t.Fatal("want no match")
	}
	if _, err := ParseCron("* * *"); err == nil || err.Error() != "cron must have 5 fields: minute hour day month weekday" {
		t.Fatal(err)
	}
	if err := ValidateTimezone("Mars/Olympus"); err == nil || err.Error() != "invalid timezone: Mars/Olympus" {
		t.Fatal(err)
	}
}

func keys(m map[int]bool) []int {
	out := []int{}
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}

func TestCronFieldParsing(t *testing.T) {
	cases := []struct {
		expr  string
		field int
		want  []int
	}{
		{"0,30 * * * *", 0, []int{0, 30}},
		{"10-20/5 * * * *", 0, []int{10, 15, 20}},
		{"* */6 * * *", 1, []int{0, 6, 12, 18}},
		{"* * * * 7", 4, []int{0}},          // 7 is Sunday
		{"* * * * sun,SAT", 4, []int{0, 6}}, // names, any case
		{"* * * feb-apr * ", 3, []int{2, 3, 4}},
		{"  1   2 3 4 5  ", 0, []int{1}}, // whitespace tolerant
		{"5, * * * *", 0, []int{0, 5}},   // JS quirk: Number("") is 0
		{"0x1f * * * *", 0, []int{31}},   // JS quirk: Number("0x1f") is 31
		{"* * 1-31/10 * *", 2, []int{1, 11, 21, 31}},
		{"1/2/3 * * * *", 0, []int{1}}, // JS quirk: split("/") keeps two parts
	}
	for _, c := range cases {
		spec := mustParse(t, c.expr)
		if got := keys(spec.Fields[c.field]); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q field %d: got %v want %v", c.expr, c.field, got, c.want)
		}
	}
	if s := mustParse(t, "* * * * *"); !s.DayAny || !s.WeekdayAny {
		t.Fatal("any flags")
	}
	if s := mustParse(t, "* * */1 * 1"); s.DayAny || s.WeekdayAny {
		t.Fatal("*/1 is not any")
	}
}

func TestCronRejects(t *testing.T) {
	cases := map[string]string{
		"60 * * * *":          "invalid cron field: 60",
		"* 24 * * *":          "invalid cron field: 24",
		"* * 0 * *":           "invalid cron field: 0",
		"* * * 13 *":          "invalid cron field: 13",
		"* * * * 8":           "invalid cron field: 8",
		"*/0 * * * *":         "invalid cron step: */0",
		"*/x * * * *":         "invalid cron step: */x",
		"*/ * * * *":          "invalid cron step: */",
		"10-5 * * * *":        "invalid cron range: 10-5",
		"1-2-3 * * * *":       "invalid cron range: 1-2-3",
		"* * * * 5-7":         "invalid cron range: 5-7", // 7 becomes 0 first, as in TS
		"1.5 * * * *":         "invalid cron field: 1.5",
		"* * * foo *":         "invalid cron field: foo",
		"* * * * monday":      "invalid cron field: monday",
		"* * * jan-mon *":     "invalid cron field: jan-mon",
		"* * * * * *":         "cron must have 5 fields: minute hour day month weekday",
		"":                    "cron must have 5 fields: minute hour day month weekday",
		"inf * * * *":         "invalid cron field: inf",
		"constructor * * * *": "invalid cron field: constructor",
	}
	for expr, want := range cases {
		if _, err := ParseCron(expr); err == nil || err.Error() != want {
			t.Errorf("%q: got %v want %q", expr, err, want)
		}
	}
}

func TestCronDayOfMonthOrWeekday(t *testing.T) {
	// both restricted: either matches (traditional cron OR)
	spec := mustParse(t, "0 12 13 * fri")
	if !CronMatches(spec, at("2025-06-13T12:00:00Z"), "UTC") { // Friday the 13th
		t.Fatal("fri 13")
	}
	if !CronMatches(spec, at("2025-06-20T12:00:00Z"), "UTC") { // a Friday
		t.Fatal("friday")
	}
	if !CronMatches(spec, at("2025-07-13T12:00:00Z"), "UTC") { // a Sunday the 13th
		t.Fatal("13th")
	}
	if CronMatches(spec, at("2025-06-19T12:00:00Z"), "UTC") {
		t.Fatal("thursday 19th")
	}
	// only weekday restricted: day ignored
	spec = mustParse(t, "0 12 * * 0")
	if !CronMatches(spec, at("2025-06-15T12:00:00Z"), "UTC") || CronMatches(spec, at("2025-06-16T12:00:00Z"), "UTC") {
		t.Fatal("sunday only")
	}
	// only day restricted: weekday ignored
	spec = mustParse(t, "0 12 1 * *")
	if !CronMatches(spec, at("2025-06-01T12:00:00Z"), "UTC") || CronMatches(spec, at("2025-06-02T12:00:00Z"), "UTC") {
		t.Fatal("first only")
	}
}

func TestCronTimezones(t *testing.T) {
	spec := mustParse(t, "0 9 * * *")
	// 9:00 in Toronto is 14:00Z in winter, 13:00Z in summer
	if !CronMatches(spec, at("2025-01-15T14:00:00Z"), "America/Toronto") || !CronMatches(spec, at("2025-07-15T13:00:00Z"), "America/Toronto") {
		t.Fatal("toronto 9am")
	}
	if CronMatches(spec, at("2025-07-15T14:00:00Z"), "America/Toronto") {
		t.Fatal("summer 14Z is 10am")
	}
	if !CronMatches(spec, at("2025-07-15T09:00:00Z"), "UTC") || !CronMatches(spec, at("2025-07-15T00:00:00Z"), "Asia/Tokyo") {
		t.Fatal("utc/tokyo")
	}
	// the weekday is read in the zone: Monday 01:00Z is still Sunday in Toronto
	sun := mustParse(t, "0 20 * * sun")
	if !CronMatches(sun, at("2025-06-16T00:00:00Z"), "America/Toronto") {
		t.Fatal("sunday evening in toronto")
	}
	// seconds don't matter: the whole minute matches
	if !CronMatches(spec, at("2025-07-15T09:00:59Z"), "UTC") {
		t.Fatal("whole minute")
	}
	// offset and case-insensitive zones, as Intl accepts them
	if !CronMatches(spec, at("2025-07-15T04:00:00Z"), "+05:00") || !CronMatches(spec, at("2025-07-15T13:00:00Z"), "america/toronto") {
		t.Fatal("offset / lower-case zone")
	}
	if CronMatches(spec, at("2025-07-15T09:00:00Z"), "Mars/Olympus") {
		t.Fatal("bad zone never matches")
	}
}

func TestCronDST(t *testing.T) {
	// spring forward in Toronto, 2025-03-09: 02:00-02:59 does not exist
	spec := mustParse(t, "30 2 * * *")
	for m := at("2025-03-09T05:00:00Z"); m.Before(at("2025-03-09T09:00:00Z")); m = m.Add(time.Minute) {
		if CronMatches(spec, m, "America/Toronto") {
			t.Fatalf("02:30 matched at %v on the spring-forward day", m)
		}
	}
	if !CronMatches(spec, at("2025-03-10T06:30:00Z"), "America/Toronto") {
		t.Fatal("02:30 EDT next day")
	}
	// fall back, 2025-11-02: 01:30 happens twice (EDT then EST)
	spec = mustParse(t, "30 1 * * *")
	var hits []string
	for m := at("2025-11-02T04:00:00Z"); m.Before(at("2025-11-02T08:00:00Z")); m = m.Add(time.Minute) {
		if CronMatches(spec, m, "America/Toronto") {
			hits = append(hits, m.Format(time.RFC3339))
		}
	}
	if !reflect.DeepEqual(hits, []string{"2025-11-02T05:30:00Z", "2025-11-02T06:30:00Z"}) {
		t.Fatal(hits)
	}
}

func TestValidateTimezone(t *testing.T) {
	ok := []string{"UTC", "utc", "America/Toronto", "america/toronto", "America/Argentina/Buenos_Aires", "+05:00", "+0500", "+05", "-23:59", "EST", "GMT", "Etc/GMT+5"}
	bad := []string{"", "Local", "Mars/Olympus", "America/Toronto ", "+24:00", "+05:60", "+5", "Z", "posixrules", "localtime", "posix/America/Toronto"}
	for _, z := range ok {
		if err := ValidateTimezone(z); err != nil {
			t.Errorf("%q: %v", z, err)
		}
	}
	for _, z := range bad {
		if err := ValidateTimezone(z); err == nil {
			t.Errorf("%q: want error", z)
		}
	}
}
