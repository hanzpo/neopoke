// Package settings is the runtime settings table neo can change in conversation.
// Recipes and the daemon read from here, so "remind me 48h before" or "add
// CS 240" is a settings write, not a code push. Known keys carry a type, a
// default and a description; unknown keys are allowed but flagged.
package settings

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/db"
)

// Spec describes one known setting. Type is "number", "string", "boolean" or "string[]".
type Spec struct {
	Key string
	// Label is the setting's name in the board's settings.
	Label       string
	Type        string
	Default     any
	Description string
	Min, Max    *float64
	// OneOf limits a string, or each item of a string list, to these values.
	OneOf []string
	// NonEmpty refuses an empty list.
	NonEmpty bool
}

func f(v float64) *float64 { return &v }

// Catalogue is every known setting, in display order. Add here when a new tunable appears.
var Catalogue = []Spec{
	{Key: "profile.name", Label: "Your name", Type: "string", Default: "Hanz", Description: "What Home calls you"},
	{Key: "model.gatekeeper", Label: "neo's model", Type: "string", Default: "", Description: "Model neo chats with, as provider/model (blank: models.yaml). New conversations pick it up"},
	{Key: "model.ephemeral", Label: "Worker model", Type: "string", Default: "", Description: "Model for quick background workers (blank: models.yaml)"},
	{Key: "model.extract", Label: "Memory model", Type: "string", Default: "", Description: "Model that turns messages into remembered facts (blank: models.yaml)"},
	{Key: "model.title", Label: "Title model", Type: "string", Default: "", Description: "Model that names task cards (blank: models.yaml)"},
	{Key: "thread.idle_minutes", Label: "Conversation reset after", Type: "number", Default: 60.0, Min: f(5), Max: f(1440), Description: "Minutes of silence before a conversation resets on its own"},
	{Key: "workers.max_concurrent", Label: "Workers at once", Type: "number", Default: 3.0, Min: f(1), Max: f(8), Description: "How many background workers may run at once"},
	{Key: "notify.room", Label: "Notification room", Type: "string", Default: "", Description: "Matrix room id where recipes post (defaults to the owner DM)"},
	{Key: "inbox.room", Label: "Inbox room", Type: "string", Default: "", Description: "Matrix room for urgent-email interrupts, the Inbox channel (defaults to notify.room)"},
	{Key: "school.room", Label: "School room", Type: "string", Default: "", Description: "Matrix room for D2L deadlines, the School channel (defaults to notify.room)"},
	{Key: "d2l.courses", Label: "D2L courses", Type: "string[]", Default: []string{}, Description: "D2L course name prefixes to monitor, e.g. ECON 371"},
	{Key: "d2l.remind_hours", Label: "Deadline reminder", Type: "number", Default: 36.0, Min: f(1), Max: f(336), Description: "Post a reminder when a deadline is within this many hours"},
	{Key: "d2l.digest_days", Label: "Deadline digest range", Type: "number", Default: 7.0, Min: f(1), Max: f(60), Description: "How far ahead the morning digest looks"},
	{Key: "email.urgent_interrupt", Label: "Urgent email right away", Type: "boolean", Default: true, Description: "Post right away when an email needs action now (else it waits for the morning brief)"},
	{Key: "email.calendar_events", Label: "Add events from email", Type: "boolean", Default: true, Description: "Add interviews, assessment deadlines and appointments from email to the calendar"},
	{Key: "email.lookback_hours", Label: "Email lookback", Type: "number", Default: 24.0, Min: f(1), Max: f(168), Description: "How far back email triage looks for new mail"},
	{Key: "calendar.remind_minutes", Label: "Event reminder", Type: "number", Default: 30.0, Min: f(0), Max: f(1440), Description: "Minutes before a timed event to post a reminder (0 disables)"},
	{Key: "brief.enabled", Label: "Morning brief", Type: "boolean", Default: true, Description: "Post the 8am brief (today's events, deadlines, mail needing action)"},
	{Key: "courses.sites", Label: "Course pages", Type: "string[]", Default: []string{}, Description: "Public course pages with deadline tables, as 'COURSE|URL', e.g. CS 240|https://student.cs.uwaterloo.ca/~cs240/f26/assignments.phtml"},
	{Key: "deadlines.sync_calendar", Label: "Deadlines on calendar", Type: "boolean", Default: true, Description: "Mirror upcoming deadlines into the main Google Calendar (with 1-day and 2-hour reminders)"},
	{Key: "sites.logins", Label: "Site logins", Type: "string[]", Default: []string{
		"uwaterloo|uwaterloo.ca|https://uwaterloo.ca/final-examination-schedule/saml_login?destination=%2Ffinal-examination-schedule%2F%3Fcheck_logged_in%3D1|https://uwaterloo.ca",
		"uwaterloo-learn|learn.uwaterloo.ca,outline.uwaterloo.ca|https://learn.uwaterloo.ca/d2l/login?target=%2fd2l%2fhome|https://learn.uwaterloo.ca|uwaterloo",
	}, Description: "Sites neo can log into itself, as 'SITE|host1,host2|login URL|done origin|optional credential SITE'; credentials live in secrets/site-SITE.json"},
	{Key: "swejobs.enabled", Label: "Internship alerts", Type: "boolean", Default: true, Description: "Watch company boards for new SWE/quant internships every minute"},
	{Key: "swejobs.room", Label: "Internship room", Type: "string", Default: "", Description: "Matrix room for internship alerts (defaults to notify.room)"},
	{Key: "swejobs.allow", Label: "Always alert on", Type: "string[]", Default: []string{}, Description: "Extra companies to alert on even if not in the curated list or Jev says no, e.g. Rilla"},
	{Key: "swejobs.block", Label: "Never alert on", Type: "string[]", Default: []string{}, Description: "Companies never to alert on, whatever the list or Jev says"},
	{Key: "swejobs.jev_threshold", Label: "New company bar", Type: "number", Default: 0.85, Min: f(0), Max: f(1), Description: "Jev P(elite or hot startup) a new company must reach to count as Shopify/Rilla/Kalshi tier"},
	{Key: "cycle.enabled", Label: "Cycle reminders", Type: "boolean", Default: false, Description: "Post reminders from Hanz's partner's cycle (fertile window, ovulation, period) in the Cycle channel"},
	{Key: "cycle.last_period", Label: "Last period", Type: "string", Default: "", Description: "First day of her most recent period, YYYY-MM-DD; set it whenever Hanz says a new one started"},
	{Key: "cycle.length", Label: "Cycle length", Type: "number", Default: 28.0, Min: f(21), Max: f(45), Description: "Her usual cycle length in days (ovulation is taken as 14 days before the next period)"},
	{Key: "cycle.name", Label: "Her name", Type: "string", Default: "", Description: "Her name, for the cycle reminders (blank: \"her\")"},
	{Key: "errors.room", Label: "Errors room", Type: "string", Default: "", Description: "Matrix room for errors and the fix tasks they open, the Errors channel (defaults to notify.room)"},
	{Key: "cycle.room", Label: "Cycle room", Type: "string", Default: "", Description: "Matrix room for cycle reminders, the Cycle channel (defaults to notify.room)"},
	{Key: "memory.recall_max", Label: "Facts per turn", Type: "number", Default: 5.0, Min: f(0), Max: f(20), Description: "Max remembered facts injected per turn (0 disables recall)"},
	{Key: "memory.recent_turns", Label: "Messages carried over", Type: "number", Default: 20.0, Min: f(0), Max: f(100), Description: "Messages from the end of the chat given to each new conversation thread (0 disables)"},
	{Key: "durable.agents", Label: "Agents offered", Type: "string[]", Default: []string{"claude", "opencode"}, OneOf: []string{"claude", "codex", "opencode"}, NonEmpty: true, Description: "Coding agents new durable tasks can use; the others stay installed but aren't offered"},
	{Key: "durable.agent", Label: "Default agent", Type: "string", Default: "claude", OneOf: []string{"claude", "codex", "opencode"}, Description: "Coding agent for durable tasks that don't name one; the first offered agent when this one is off"},
	{Key: "durable.model.claude", Label: "Claude model", Type: "string", Default: "", Description: "Model for Claude Code tasks (blank: Claude Code's default)"},
	{Key: "durable.model.codex", Label: "Codex model", Type: "string", Default: "", Description: "Model for Codex tasks, e.g. gpt-5.6-luna (blank: Codex's default)"},
	{Key: "durable.model.opencode", Label: "OpenCode model", Type: "string", Default: "", Description: "Model for OpenCode tasks as provider/model, e.g. opencode-go/glm-5.3-flash (blank: OpenCode's default)"},
}

// Lookup returns the spec for key.
func Lookup(key string) (Spec, bool) {
	for _, s := range Catalogue {
		if s.Key == key {
			return s, true
		}
	}
	return Spec{}, false
}

// Store reads and writes the settings table.
type Store struct{ db *sql.DB }

// New creates the table if needed.
func New(d *sql.DB) (*Store, error) {
	err := db.RetryBusy(func() error {
		_, err := d.Exec(`create table if not exists settings (
			key text primary key,
			value text not null,
			updated_at text not null default (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
		)`)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &Store{db: d}, nil
}

// Get is the stored value (decoded JSON: float64, string, bool, []any, map...) or the default.
func (s *Store) Get(key string) any {
	var raw string
	if err := s.db.QueryRow("select value from settings where key = ?", key).Scan(&raw); err == nil {
		var v any
		if json.Unmarshal([]byte(raw), &v) == nil {
			return v
		}
	}
	if spec, ok := Lookup(key); ok {
		return spec.Default
	}
	return nil
}

// Number is Get as a float64 (0 when not a number).
func (s *Store) Number(key string) float64 {
	switch v := s.Get(key).(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	return 0
}

// Int is Number truncated.
func (s *Store) Int(key string) int { return int(s.Number(key)) }

// String is Get as a string ("" when not a string).
func (s *Store) String(key string) string {
	v, _ := s.Get(key).(string)
	return v
}

// Bool is Get as a bool (false when not a bool).
func (s *Store) Bool(key string) bool {
	v, _ := s.Get(key).(bool)
	return v
}

// Strings is Get as a string list.
func (s *Store) Strings(key string) []string {
	switch v := s.Get(key).(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if str, ok := x.(string); ok {
				out = append(out, str)
			}
		}
		return out
	}
	return []string{}
}

// Set validates against the catalogue (when known) and stores. Returns the stored value.
func (s *Store) Set(key string, raw any) (any, error) {
	value := raw
	if spec, ok := Lookup(key); ok {
		v, err := Coerce(spec, raw)
		if err != nil {
			return nil, err
		}
		value = v
	}
	b, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	_, err = s.db.Exec(`insert into settings (key, value, updated_at) values (?, ?, strftime('%Y-%m-%dT%H:%M:%fZ','now'))
		on conflict(key) do update set value = excluded.value, updated_at = excluded.updated_at`, key, string(b))
	if err != nil {
		return nil, err
	}
	return value, nil
}

// Reset removes an override so the default applies again.
func (s *Store) Reset(key string) (bool, error) {
	r, err := s.db.Exec("delete from settings where key = ?", key)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

// Entry is one row of List. Default is omitted for keys not in the catalogue.
type Entry struct {
	Key         string `json:"key"`
	Value       any    `json:"value"`
	Default     any    `json:"default,omitempty"`
	Description string `json:"description"`
	Overridden  bool   `json:"overridden"`
	known       bool
	spec        Spec
}

// MarshalJSON keeps a known key's default even when it is "" or false, and adds what a
// form needs to edit it: label, type, limits and choices.
func (e Entry) MarshalJSON() ([]byte, error) {
	m := map[string]any{"key": e.Key, "value": e.Value, "description": e.Description, "overridden": e.Overridden}
	order := []string{"key", "value", "default", "description", "overridden"}
	if e.known {
		m["default"] = e.Default
		m["label"], m["type"] = e.spec.Label, e.spec.Type
		order = append(order, "label", "type")
		if e.spec.Min != nil {
			m["min"] = *e.spec.Min
			order = append(order, "min")
		}
		if e.spec.Max != nil {
			m["max"] = *e.spec.Max
			order = append(order, "max")
		}
		if len(e.spec.OneOf) > 0 {
			m["choices"] = e.spec.OneOf
			order = append(order, "choices")
		}
	}
	return marshalOrdered(m, order)
}

// List is every known key with its effective value, plus any unknown overrides.
func (s *Store) List() ([]Entry, error) {
	rows, err := s.db.Query("select key, value from settings order by rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type kv struct {
		k string
		v any
	}
	var over []kv
	overMap := map[string]any{}
	for rows.Next() {
		var k, raw string
		if err := rows.Scan(&k, &raw); err != nil {
			return nil, err
		}
		var v any
		if json.Unmarshal([]byte(raw), &v) != nil {
			v = raw
		}
		over = append(over, kv{k, v})
		overMap[k] = v
	}
	out := make([]Entry, 0, len(Catalogue)+len(over))
	for _, spec := range Catalogue {
		v, ok := overMap[spec.Key]
		if !ok {
			v = spec.Default
		}
		out = append(out, Entry{Key: spec.Key, Value: v, Default: spec.Default, Description: spec.Description, Overridden: ok, known: true, spec: spec})
	}
	for _, o := range over {
		if _, ok := Lookup(o.k); !ok {
			out = append(out, Entry{Key: o.k, Value: o.v, Description: "(not in the catalogue)", Overridden: true})
		}
	}
	return out, nil
}

// Coerce converts raw to the spec's type, as the manager's tool sends strings.
func Coerce(spec Spec, raw any) (any, error) {
	key := spec.Key
	switch spec.Type {
	case "number":
		var n float64
		switch v := raw.(type) {
		case float64:
			n = v
		case int:
			n = float64(v)
		default:
			n = jsNumber(strings.TrimSpace(JSString(raw)))
		}
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, fmt.Errorf("%s must be a number", key)
		}
		if spec.Min != nil && n < *spec.Min {
			return nil, fmt.Errorf("%s must be >= %s", key, JSString(*spec.Min))
		}
		if spec.Max != nil && n > *spec.Max {
			return nil, fmt.Errorf("%s must be <= %s", key, JSString(*spec.Max))
		}
		return n, nil
	case "boolean":
		if b, ok := raw.(bool); ok {
			return b, nil
		}
		switch strings.ToLower(strings.TrimSpace(JSString(raw))) {
		case "true", "on", "yes", "1":
			return true, nil
		case "false", "off", "no", "0":
			return false, nil
		}
		return nil, fmt.Errorf("%s must be true or false", key)
	case "string[]":
		var items []string
		switch v := raw.(type) {
		case []any:
			for _, x := range v {
				items = append(items, JSString(x))
			}
		case []string:
			items = v
		default:
			items = strings.Split(JSString(raw), ",")
		}
		out := []string{}
		for _, x := range items {
			if x = strings.TrimSpace(x); x == "" || slices.Contains(out, x) {
				continue
			}
			if len(spec.OneOf) > 0 && !slices.Contains(spec.OneOf, x) {
				return nil, fmt.Errorf("%s: %q isn't one of %s", key, x, strings.Join(spec.OneOf, ", "))
			}
			out = append(out, x)
		}
		if spec.NonEmpty && len(out) == 0 {
			return nil, fmt.Errorf("%s needs at least one", key)
		}
		return out, nil
	default:
		v := JSString(raw)
		if len(spec.OneOf) > 0 {
			if v = strings.TrimSpace(v); !slices.Contains(spec.OneOf, v) {
				return nil, fmt.Errorf("%s must be one of %s", key, strings.Join(spec.OneOf, ", "))
			}
		}
		return v, nil
	}
}

// jsNumber mimics JavaScript's Number(string): "" is 0, hex/binary/octal prefixes
// parse, anything else unparseable is NaN.
func jsNumber(s string) float64 {
	if s == "" {
		return 0
	}
	if n, err := strconv.ParseFloat(s, 64); err == nil && !strings.ContainsAny(s, "_xXpP") {
		return n
	}
	if len(s) > 2 && s[0] == '0' && strings.ContainsRune("xXbBoO", rune(s[1])) {
		if n, err := strconv.ParseInt(s, 0, 64); err == nil {
			return float64(n)
		}
	}
	switch s {
	case "Infinity", "+Infinity":
		return math.Inf(1)
	case "-Infinity":
		return math.Inf(-1)
	}
	return math.NaN()
}

// JSString mimics JavaScript's String(x) for JSON-ish values.
func JSString(x any) string {
	switch v := x.(type) {
	case nil:
		return "null"
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1e21 {
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
		return strconv.FormatFloat(v, 'g', -1, 64)
	case int:
		return strconv.Itoa(v)
	case []any:
		parts := make([]string, len(v))
		for i, e := range v {
			if e != nil {
				parts[i] = JSString(e)
			}
		}
		return strings.Join(parts, ",")
	case map[string]any:
		return "[object Object]"
	}
	return fmt.Sprint(x)
}

func marshalOrdered(m map[string]any, order []string) ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	first := true
	for _, k := range order {
		v, ok := m[k]
		if !ok {
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		kb, _ := json.Marshal(k)
		vb, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}
