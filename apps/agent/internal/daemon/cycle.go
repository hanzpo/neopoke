package daemon

import (
	"log"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/cycle"
	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

// cycleSummary is the tracker as of today in Toronto.
func (d *Daemon) cycleSummary() (cycle.Summary, error) {
	days, err := d.cycles.Days()
	if err != nil {
		return cycle.Summary{}, err
	}
	now := time.Now().In(tz.Loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	s := cycle.Summarize(days, today, d.settings.Int("cycle.length"))
	return s, nil
}

// adoptCycleSettings moves the old single "last period" setting into the tracker as a
// logged day, once, then drops the setting.
func (d *Daemon) adoptCycleSettings() {
	last := d.settings.String("cycle.last_period")
	if last == "" {
		return
	}
	if days, _ := d.cycles.Days(); len(days) == 0 {
		if _, err := d.cycles.Set(cycle.Day{Day: last, Flow: cycle.FlowMedium}); err != nil {
			log.Printf("[cycle] adopt %s: %v", last, err)
			return
		}
	}
	for _, k := range []string{"cycle.last_period", "cycle.enabled", "cycle.room"} {
		d.settings.Reset(k)
	}
}
