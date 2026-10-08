package recipes

// cycle posts reminders from Hanz's partner's cycle: the fertile window, ovulation
// and the period, each on the day it matters, in the Cycle channel. Calendar math
// only (no model): ovulation is taken as 14 days before the next period, so the dates
// are estimates. Hanz keeps them honest by telling neo when a period starts, which
// sets cycle.last_period.
//
//	neopoke recipe cycle [--dry-run]   post today's reminder, if today has one
//	neopoke recipe cycle status        print the next dates

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
	"github.com/hanzpo/neopoke/apps/agent/internal/settings"
	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

// lutealDays is the usual gap from ovulation to the next period.
const lutealDays = 14

const cycleDDL = `create table if not exists cycle_posts (
  day text primary key,
  text text not null,
  posted_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
)`

// RunCycle is `neopoke recipe cycle`.
func RunCycle(args []string) error {
	env := DefaultEnv()
	env.loadEnv()
	return runCycle(env, args)
}

// Cycle is the configured cycle.
type Cycle struct {
	// LastPeriod is the first day of the most recent period (a calendar day, UTC midnight).
	LastPeriod time.Time
	Length     int
	Name       string
}

// day is a calendar day in Toronto, as UTC midnight so day arithmetic is exact.
func day(t time.Time) time.Time {
	l := t.In(tz.Loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

func parseDay(s string) (time.Time, error) {
	return time.Parse("2006-01-02", strings.TrimSpace(s))
}

// Dates are the cycle's next landmarks on or after today.
type Dates struct {
	FertileStart, Ovulation, NextPeriod time.Time
}

// dayInCycle is today's position in the cycle, 0 being a period's first day. Cycles
// roll forward on their own when no new start is logged.
func (c Cycle) dayInCycle(today time.Time) int {
	d := int(today.Sub(c.LastPeriod).Hours() / 24)
	return ((d % c.Length) + c.Length) % c.Length
}

// Next is the upcoming fertile window, ovulation and period from today.
func (c Cycle) Next(today time.Time) Dates {
	start := today.AddDate(0, 0, -c.dayInCycle(today)) // this cycle's first day
	ov := start.AddDate(0, 0, c.Length-lutealDays)
	if today.After(ov) {
		ov = ov.AddDate(0, 0, c.Length)
	}
	return Dates{FertileStart: ov.AddDate(0, 0, -5), Ovulation: ov, NextPeriod: start.AddDate(0, 0, c.Length)}
}

func fmtDay(t time.Time) string { return t.Format("Mon, Jan 2") }

// Notice is today's reminder, or "" when today is not a day that matters.
func (c Cycle) Notice(today time.Time) string {
	her := "Her"
	if c.Name != "" {
		her = c.Name + "'s"
	}
	d := c.dayInCycle(today)
	ov := c.Length - lutealDays
	next := c.Next(today)
	periodIn := func(n int) string { return fmtDay(today.AddDate(0, 0, n)) }
	switch d {
	case ov - 5:
		return fmt.Sprintf("🌸 %s fertile window starts today and runs through %s, when ovulation is expected.", her, fmtDay(next.Ovulation))
	case ov - 1:
		return fmt.Sprintf("🌸 %s ovulation is expected tomorrow (%s). The fertile window runs through then.", her, fmtDay(next.Ovulation))
	case ov:
		return fmt.Sprintf("🌸 %s ovulation is expected today, the last day of the fertile window. Her next period should start around %s.", her, periodIn(lutealDays))
	case c.Length - 5:
		return fmt.Sprintf("🩸 %s period should start in about 5 days (%s). PMS may show up around now.", her, periodIn(5))
	case c.Length - 1:
		return fmt.Sprintf("🩸 %s period should start tomorrow (%s).", her, periodIn(1))
	case 0:
		if today.Equal(c.LastPeriod) {
			return "" // just logged: nothing to predict
		}
		return fmt.Sprintf("🩸 %s period should start today. When it does, tell me (\"her period started today\") so I keep the dates right.", her)
	}
	return ""
}

// loadCycle reads the settings; nil (no error) when reminders are off or not set up.
func loadCycle(s *settings.Store) (*Cycle, error) {
	if !s.Bool("cycle.enabled") || strings.TrimSpace(s.String("cycle.last_period")) == "" {
		return nil, nil
	}
	lp, err := parseDay(s.String("cycle.last_period"))
	if err != nil {
		return nil, fmt.Errorf("cycle.last_period must be a date like 2026-09-24, not %q", s.String("cycle.last_period"))
	}
	n := s.Int("cycle.length")
	if n < 21 || n > 45 {
		n = 28
	}
	if n-lutealDays-5 < 1 {
		return nil, errors.New("cycle.length is too short to place a fertile window")
	}
	return &Cycle{LastPeriod: lp, Length: n, Name: strings.TrimSpace(s.String("cycle.name"))}, nil
}

func runCycle(env *Env, args []string) error {
	d, st, closeFn, err := env.openState()
	if err != nil {
		return err
	}
	defer closeFn()
	if err := db.RetryBusy(func() error { _, err := d.Exec(cycleDDL); return err }); err != nil {
		return err
	}
	c, err := loadCycle(st)
	if err != nil {
		return err
	}
	if c == nil {
		env.logf("cycle: off (set cycle.enabled and cycle.last_period)")
		return nil
	}
	today := day(env.Now())
	if len(args) > 0 && args[0] == "status" {
		n := c.Next(today)
		env.logf("day %d of %d; fertile window %s to %s; ovulation %s; next period %s", c.dayInCycle(today)+1, c.Length,
			fmtDay(n.FertileStart), fmtDay(n.Ovulation), fmtDay(n.Ovulation), fmtDay(n.NextPeriod))
		return nil
	}
	text := c.Notice(today)
	if text == "" {
		env.logf("cycle: nothing today (day %d of %d)", c.dayInCycle(today)+1, c.Length)
		return nil
	}
	key := today.Format("2006-01-02")
	var seen string
	if err := d.QueryRow("select text from cycle_posts where day = ?", key).Scan(&seen); err == nil {
		env.logf("cycle: already posted today")
		return nil
	} else if err != sql.ErrNoRows {
		return err
	}
	room := st.String("cycle.room")
	if room == "" {
		room = st.String("notify.room")
	}
	if room == "" {
		return errors.New("set cycle.room or notify.room")
	}
	dry := hasFlag(args, "--dry-run")
	if err := env.postMatrix(room, text, dry, "recipe:cycle"); err != nil {
		return err
	}
	if !dry {
		if _, err := d.Exec("insert into cycle_posts (day, text) values (?, ?)", key, text); err != nil {
			return err
		}
	}
	env.logf("cycle: posted %q", text)
	return nil
}
