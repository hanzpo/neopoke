// Package cycle is a period tracker: days logged with a flow and symptoms, and what
// follows from them. Logged days are the only stored truth; periods, cycle lengths and
// predictions are worked out from them each time, so fixing a day fixes everything.
package cycle

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

// Flows, lightest first. spotting is logged but doesn't start a period.
const (
	FlowNone     = "none"
	FlowSpotting = "spotting"
	FlowLight    = "light"
	FlowMedium   = "medium"
	FlowHeavy    = "heavy"
)

var Flows = []string{FlowNone, FlowSpotting, FlowLight, FlowMedium, FlowHeavy}

// Symptoms are the ones offered; others are kept as typed.
var Symptoms = []string{"cramps", "headache", "bloating", "tender breasts", "acne", "fatigue", "low mood", "irritable", "cravings", "back pain", "nausea"}

// lutealDays is the usual gap from ovulation to the next period.
const lutealDays = 14

// gapDays is how many days without bleeding still count as one period.
const gapDays = 2

const ddl = `create table if not exists cycle_days (
  day text primary key check (day glob '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'),
  flow text not null default 'none' check (flow in ('none','spotting','light','medium','heavy')),
  symptoms text not null default '[]',
  note text not null default '',
  updated_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
)`

// Day is one logged day.
type Day struct {
	Day      string   `json:"day"`
	Flow     string   `json:"flow"`
	Symptoms []string `json:"symptoms"`
	Note     string   `json:"note"`
}

// Empty is a day with nothing logged, which is stored as no row.
func (d Day) Empty() bool { return d.Flow == FlowNone && len(d.Symptoms) == 0 && d.Note == "" }

func (d Day) bleeding() bool {
	return d.Flow == FlowLight || d.Flow == FlowMedium || d.Flow == FlowHeavy
}

// Store reads and writes cycle_days.
type Store struct{ db *sql.DB }

func New(d *sql.DB) (*Store, error) {
	if err := db.RetryBusy(func() error { _, err := d.Exec(ddl); return err }); err != nil {
		return nil, err
	}
	return &Store{db: d}, nil
}

var ErrBadDay = errors.New("day must be YYYY-MM-DD")

// Set logs a day, replacing what was there; an empty day is deleted.
func (s *Store) Set(d Day) (Day, error) {
	if _, err := time.Parse("2006-01-02", d.Day); err != nil {
		return d, ErrBadDay
	}
	if d.Flow == "" {
		d.Flow = FlowNone
	}
	if !slices.Contains(Flows, d.Flow) {
		return d, fmt.Errorf("flow must be one of %s", strings.Join(Flows, ", "))
	}
	d.Symptoms = cleanSymptoms(d.Symptoms)
	d.Note = strings.TrimSpace(d.Note)
	if d.Empty() {
		_, err := s.db.Exec("delete from cycle_days where day = ?", d.Day)
		return d, err
	}
	b, _ := json.Marshal(d.Symptoms)
	_, err := s.db.Exec(`insert into cycle_days (day, flow, symptoms, note) values (?, ?, ?, ?)
		on conflict(day) do update set flow = excluded.flow, symptoms = excluded.symptoms, note = excluded.note,
		updated_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')`, d.Day, d.Flow, string(b), d.Note)
	return d, err
}

func cleanSymptoms(in []string) []string {
	out := []string{}
	for _, x := range in {
		x = strings.ToLower(strings.TrimSpace(x))
		if x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

// Days are every logged day, oldest first.
func (s *Store) Days() ([]Day, error) {
	rows, err := s.db.Query("select day, flow, symptoms, note from cycle_days order by day")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Day{}
	for rows.Next() {
		var d Day
		var sym string
		if err := rows.Scan(&d.Day, &d.Flow, &sym, &d.Note); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(sym), &d.Symptoms)
		if d.Symptoms == nil {
			d.Symptoms = []string{}
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Period is a run of bleeding days, at most gapDays apart.
type Period struct {
	Start string `json:"start"`
	End   string `json:"end"`
	Days  int    `json:"days"`
	// Length is the cycle this period starts: days to the next period's start (0 for the latest).
	Length int `json:"length"`
}

// Summary is everything the tracker shows.
type Summary struct {
	Today   string   `json:"today"`
	Days    []Day    `json:"days"`
	Periods []Period `json:"periods"`
	// CycleDay is today's day of the current cycle (1 = the period's first day), 0 with no period logged.
	CycleDay int    `json:"cycle_day"`
	Phase    string `json:"phase"`
	// AvgCycle and AvgPeriod come from the last six cycles; the setting fills in until two are logged.
	AvgCycle  int  `json:"avg_cycle"`
	AvgPeriod int  `json:"avg_period"`
	Spread    int  `json:"spread"`
	Estimated bool `json:"estimated"`
	// Predictions for the next three cycles.
	Next []Prediction `json:"next"`
	// Late is how many days past the predicted start today is, when the period hasn't come.
	Late     int      `json:"late"`
	Symptoms []string `json:"symptom_choices"`
}

// Prediction is one coming cycle.
type Prediction struct {
	PeriodStart  string `json:"period_start"`
	PeriodEnd    string `json:"period_end"`
	Ovulation    string `json:"ovulation"`
	FertileStart string `json:"fertile_start"`
	FertileEnd   string `json:"fertile_end"`
}

const iso = "2006-01-02"

func parse(s string) time.Time   { t, _ := time.Parse(iso, s); return t }
func fmtDay(t time.Time) string  { return t.Format(iso) }
func between(a, b time.Time) int { return int(math.Round(b.Sub(a).Hours() / 24)) }

// Periods groups bleeding days into periods and gives each finished cycle its length.
func Periods(days []Day) []Period {
	var out []Period
	for _, d := range days {
		if !d.bleeding() {
			continue
		}
		t := parse(d.Day)
		if n := len(out); n > 0 && between(parse(out[n-1].End), t) <= gapDays+1 {
			out[n-1].End = d.Day
			out[n-1].Days = between(parse(out[n-1].Start), t) + 1
			continue
		}
		out = append(out, Period{Start: d.Day, End: d.Day, Days: 1})
	}
	for i := 0; i+1 < len(out); i++ {
		out[i].Length = between(parse(out[i].Start), parse(out[i+1].Start))
	}
	return out
}

// Summarize works out the summary for today from the logged days. fallback is the
// cycle length to use until two cycles are logged.
func Summarize(days []Day, today time.Time, fallback int) Summary {
	if fallback < 21 || fallback > 45 {
		fallback = 28
	}
	s := Summary{Today: fmtDay(today), Days: days, Periods: Periods(days), Symptoms: Symptoms}
	if s.Days == nil {
		s.Days = []Day{}
	}
	if s.Periods == nil {
		s.Periods = []Period{}
	}
	var lengths, spans []int
	for i := len(s.Periods) - 1; i >= 0 && len(lengths) < 6; i-- {
		if l := s.Periods[i].Length; l >= 15 && l <= 60 {
			lengths = append(lengths, l)
		}
	}
	for i := len(s.Periods) - 1; i >= 0 && len(spans) < 6; i-- {
		spans = append(spans, s.Periods[i].Days)
	}
	s.AvgCycle, s.Estimated = fallback, len(lengths) < 2
	if !s.Estimated {
		s.AvgCycle = mean(lengths)
		s.Spread = slices.Max(lengths) - slices.Min(lengths)
	}
	s.AvgPeriod = 5
	if len(spans) > 0 && !(len(spans) == 1 && spans[0] == 1) {
		s.AvgPeriod = mean(spans)
	}
	if len(s.Periods) == 0 {
		return s
	}
	last := parse(s.Periods[len(s.Periods)-1].Start)
	s.CycleDay = between(last, today) + 1
	start := last.AddDate(0, 0, s.AvgCycle)
	if d := between(start, today); d > 0 {
		s.Late = d
		start = today.AddDate(0, 0, 1)
	}
	for i := 0; i < 3; i++ {
		ov := start.AddDate(0, 0, -lutealDays)
		s.Next = append(s.Next, Prediction{
			PeriodStart:  fmtDay(start),
			PeriodEnd:    fmtDay(start.AddDate(0, 0, s.AvgPeriod-1)),
			Ovulation:    fmtDay(ov),
			FertileStart: fmtDay(ov.AddDate(0, 0, -5)),
			FertileEnd:   fmtDay(ov.AddDate(0, 0, 1)),
		})
		start = start.AddDate(0, 0, s.AvgCycle)
	}
	s.Phase = phase(s, last, today)
	return s
}

func phase(s Summary, last, today time.Time) string {
	p := s.Periods[len(s.Periods)-1]
	end := parse(p.End)
	if !today.After(end) || (s.CycleDay <= s.AvgPeriod && between(end, today) <= 1) {
		return "period"
	}
	if s.Late > 0 {
		return "late"
	}
	switch d := between(parse(s.Next[0].Ovulation), today); {
	case d < -5:
		return "follicular"
	case d <= 1:
		return "fertile"
	default:
		return "luteal"
	}
}

func mean(xs []int) int {
	t := 0
	for _, x := range xs {
		t += x
	}
	return int(math.Round(float64(t) / float64(len(xs))))
}
