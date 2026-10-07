// Package scheduler runs cron jobs: scripts from the approved scripts directory,
// or agent tasks queued on the task runner.
package scheduler

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ranges = [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 6}}

var months = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
var days = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

// CronSpec is a parsed five-field cron expression.
type CronSpec struct {
	Fields     [5]map[int]bool
	DayAny     bool
	WeekdayAny bool
}

// ---- timezones ----

var (
	locMu    sync.Mutex
	locCache = map[string]*time.Location{}
	zoneOnce sync.Once
	zoneByLC map[string]string
)

var offsetRe = regexp.MustCompile(`^([+-])(\d{2})(?::?(\d{2}))?$`)

// LoadZone resolves a timezone the way Intl.DateTimeFormat accepts it: IANA names
// (case-insensitively), and UTC offsets like "+05:00".
func LoadZone(zone string) (*time.Location, error) {
	locMu.Lock()
	defer locMu.Unlock()
	if l, ok := locCache[zone]; ok {
		return l, nil
	}
	l, err := loadZone(zone)
	if err != nil {
		return nil, err
	}
	locCache[zone] = l
	return l, nil
}

func loadZone(zone string) (*time.Location, error) {
	bad := errors.New("invalid timezone: " + zone)
	// Go accepts "" (UTC) and "Local"; Intl rejects both.
	// Nor does Intl know the zoneinfo housekeeping files.
	if zone == "" || zone == "Local" || strings.TrimSpace(zone) != zone || notZone(zone) {
		return nil, bad
	}
	if m := offsetRe.FindStringSubmatch(zone); m != nil {
		h, _ := strconv.Atoi(m[2])
		mi, _ := strconv.Atoi(m[3])
		if h > 23 || mi > 59 {
			return nil, bad
		}
		secs := h*3600 + mi*60
		if m[1] == "-" {
			secs = -secs
		}
		return time.FixedZone(zone, secs), nil
	}
	if strings.EqualFold(zone, "utc") {
		return time.UTC, nil
	}
	if l, err := time.LoadLocation(zone); err == nil {
		return l, nil
	}
	zoneOnce.Do(indexZones)
	if name, ok := zoneByLC[strings.ToLower(zone)]; ok {
		if l, err := time.LoadLocation(name); err == nil {
			return l, nil
		}
	}
	return nil, bad
}

// notZone is a zoneinfo file that Intl.DateTimeFormat rejects.
func notZone(zone string) bool {
	lc := strings.ToLower(zone)
	switch lc {
	case "posixrules", "factory", "localtime":
		return true
	}
	return strings.HasPrefix(lc, "posix/") || strings.HasPrefix(lc, "right/")
}

// indexZones maps lower-cased zone names to their real spelling, from the
// system zoneinfo, for case-insensitive lookups.
func indexZones() {
	zoneByLC = map[string]string{}
	roots := []string{os.Getenv("ZONEINFO"), "/usr/share/zoneinfo", "/var/db/timezone/zoneinfo"}
	for _, root := range roots {
		if root == "" {
			continue
		}
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil || strings.Contains(rel, ".") {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if notZone(rel) {
				return nil
			}
			if _, ok := zoneByLC[strings.ToLower(rel)]; !ok {
				zoneByLC[strings.ToLower(rel)] = rel
			}
			return nil
		})
	}
}

// ValidateTimezone errors with "invalid timezone: <zone>" when zone is unusable.
func ValidateTimezone(zone string) error {
	_, err := LoadZone(zone)
	return err
}

// ---- parsing ----

var spaceRe = regexp.MustCompile(`\s+`)

// ParseCron parses "minute hour day month weekday". Names (jan, mon) are allowed
// in the month and weekday fields; weekday 7 is Sunday.
func ParseCron(expression string) (*CronSpec, error) {
	parts := spaceRe.Split(strings.ToLower(strings.TrimSpace(expression)), -1)
	if len(parts) != 5 {
		return nil, errors.New("cron must have 5 fields: minute hour day month weekday")
	}
	spec := &CronSpec{DayAny: parts[2] == "*", WeekdayAny: parts[4] == "*"}
	for i, part := range parts {
		var names map[string]int
		switch i {
		case 3:
			names = months
		case 4:
			names = days
		}
		f, err := parseField(part, ranges[i][0], ranges[i][1], names, i == 4)
		if err != nil {
			return nil, err
		}
		spec.Fields[i] = f
	}
	return spec, nil
}

// jsNumber is JavaScript's Number(string) for the forms cron fields can hold:
// "" is 0, decimal (with exponent or fraction), 0x/0o/0b integers; NaN otherwise.
func jsNumber(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if len(s) > 2 && s[0] == '0' {
		base := 0
		switch s[1] {
		case 'x':
			base = 16
		case 'o':
			base = 8
		case 'b':
			base = 2
		}
		if base != 0 {
			if n, err := strconv.ParseUint(s[2:], base, 64); err == nil && !strings.Contains(s, "_") {
				return float64(n)
			}
			return math.NaN()
		}
	}
	for _, c := range s {
		// strconv also takes "inf", "nan", hex floats and underscores; Number does not
		if !strings.ContainsRune("0123456789+-.e", c) {
			return math.NaN()
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return math.NaN()
	}
	return f
}

func isInt(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) && f == math.Trunc(f) }

func parseField(input string, min, max int, names map[string]int, weekday bool) (map[int]bool, error) {
	out := map[int]bool{}
	value := func(raw string) (int, error) {
		var n float64
		if v, ok := names[raw]; ok {
			n = float64(v)
		} else {
			n = jsNumber(raw)
		}
		if weekday && n == 7 {
			n = 0
		}
		if !isInt(n) || n < float64(min) || n > float64(max) {
			return 0, errors.New("invalid cron field: " + input)
		}
		return int(n), nil
	}
	for _, item := range strings.Split(input, ",") {
		segs := strings.Split(item, "/")
		base := segs[0]
		step := 1.0
		if len(segs) > 1 {
			step = jsNumber(segs[1])
		}
		if !isInt(step) || step < 1 {
			return nil, errors.New("invalid cron step: " + item)
		}
		var lo, hi int
		var err error
		switch {
		case base == "*":
			lo, hi = min, max
		case strings.Contains(base, "-"):
			pair := strings.Split(base, "-")
			if len(pair) != 2 {
				return nil, errors.New("invalid cron range: " + item)
			}
			if lo, err = value(pair[0]); err != nil {
				return nil, err
			}
			if hi, err = value(pair[1]); err != nil {
				return nil, err
			}
			if lo > hi {
				return nil, errors.New("invalid cron range: " + item)
			}
		default:
			if lo, err = value(base); err != nil {
				return nil, err
			}
			hi = lo
		}
		for n := float64(lo); n <= float64(hi); n += step {
			v := int(n)
			if weekday && v == 7 {
				v = 0
			}
			out[v] = true
		}
	}
	return out, nil
}

// Matches reports whether the spec fires at t's minute, read in loc.
func (spec *CronSpec) Matches(t time.Time, loc *time.Location) bool {
	p := t.In(loc)
	basic := spec.Fields[0][p.Minute()] && spec.Fields[1][p.Hour()] && spec.Fields[3][int(p.Month())]
	dom := spec.Fields[2][p.Day()]
	dow := spec.Fields[4][int(p.Weekday())]
	var dayMatch bool
	switch {
	case spec.DayAny:
		dayMatch = dow
	case spec.WeekdayAny:
		dayMatch = dom
	default:
		dayMatch = dom || dow // cron's traditional OR semantics
	}
	return basic && dayMatch
}

// CronMatches is Matches with the zone given by name; false for a bad zone.
func CronMatches(spec *CronSpec, t time.Time, timezone string) bool {
	loc, err := LoadZone(timezone)
	if err != nil {
		return false
	}
	return spec.Matches(t, loc)
}
