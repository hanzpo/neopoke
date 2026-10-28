package google

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

// Google Calendar on Hanz's main calendar. Every event neo creates carries neoBy in its
// private extendedProperties, and recipes add a neoKey so a sync updates rather than
// duplicates. An event that absorbed others in a merge keeps their keys as aliases.

// CalendarBase is the primary calendar's API root.
const CalendarBase = "https://www.googleapis.com/calendar/v3/calendars/primary"

// TZ is the zone events are written in.
const TZ = tz.Name

// EventInput is what POST /calendar/events takes.
type EventInput struct {
	Summary string `json:"summary"`
	// Start is an ISO datetime (with offset) or YYYY-MM-DD for an all-day event.
	Start string `json:"start"`
	// End is an ISO datetime or YYYY-MM-DD; defaults to start + 1h (or same day for all-day).
	End         *string `json:"end,omitempty"`
	Description *string `json:"description,omitempty"`
	Location    *string `json:"location,omitempty"`
	// ReminderMinutes are minutes before start for popup reminders; nil for calendar default.
	ReminderMinutes []float64 `json:"reminderMinutes,omitempty"`
	// NeoKey is a stable id for idempotent upserts by recipes (e.g. "d2l:ECON371:quiz1").
	NeoKey string `json:"neoKey,omitempty"`
}

// EventPatch is a partial update; nil fields are left alone.
type EventPatch struct {
	Summary         *string   `json:"summary,omitempty"`
	Start           *string   `json:"start,omitempty"`
	End             *string   `json:"end,omitempty"`
	Description     *string   `json:"description,omitempty"`
	Location        *string   `json:"location,omitempty"`
	ReminderMinutes []float64 `json:"reminderMinutes,omitempty"`
	NeoKey          string    `json:"neoKey,omitempty"`
	// Aliases are keys of events merged into this one; non-nil also marks the event neo's.
	Aliases []string `json:"-"`
}

// Patch is the input as a full patch (what adopting an event sends).
func (in EventInput) Patch() EventPatch {
	return EventPatch{Summary: &in.Summary, Start: &in.Start, End: in.End, Description: in.Description,
		Location: in.Location, ReminderMinutes: in.ReminderMinutes, NeoKey: in.NeoKey}
}

// EventOut is an event as the daemon API returns it.
type EventOut struct {
	ID      string `json:"id"`
	Summary string `json:"summary"`
	Start   string `json:"start"`
	End     string `json:"end"`
	// StartAt/EndAt are ISO instants (all-day events: local midnight in Toronto).
	StartAt     string  `json:"startAt"`
	EndAt       string  `json:"endAt"`
	AllDay      bool    `json:"allDay"`
	Location    string  `json:"location"`
	Description string  `json:"description"`
	Link        string  `json:"link"`
	NeoKey      *string `json:"neoKey"`
	// Neo is whether neo created or took over the event.
	Neo       bool `json:"neo"`
	Recurring bool `json:"recurring"`
	// Invited is an event someone else organizes.
	Invited bool   `json:"invited"`
	Updated string `json:"updated"`
}

// EventTime is Google's start/end shape.
type EventTime struct {
	Date     string `json:"date,omitempty"`
	DateTime string `json:"dateTime,omitempty"`
	TimeZone string `json:"timeZone,omitempty"`
}

// Event is a Google Calendar event resource (the fields neo reads).
type Event struct {
	ID               string     `json:"id"`
	Summary          *string    `json:"summary"`
	Start            *EventTime `json:"start"`
	End              *EventTime `json:"end"`
	Location         *string    `json:"location"`
	Description      *string    `json:"description"`
	HTMLLink         *string    `json:"htmlLink"`
	Updated          string     `json:"updated"`
	RecurringEventID string     `json:"recurringEventId"`
	Organizer        *struct {
		Self bool `json:"self"`
	} `json:"organizer"`
	ExtendedProperties *struct {
		Private map[string]string `json:"private"`
	} `json:"extendedProperties"`
}

// Reminder is one popup override.
type Reminder struct {
	Method  string  `json:"method"`
	Minutes float64 `json:"minutes"`
}

// Reminders replaces the calendar default.
type Reminders struct {
	UseDefault bool       `json:"useDefault"`
	Overrides  []Reminder `json:"overrides"`
}

// ExtendedProperties carries neo's key.
type ExtendedProperties struct {
	Private map[string]string `json:"private"`
}

// EventBody is the JSON neo sends to create or patch an event.
type EventBody struct {
	Summary            *string             `json:"summary,omitempty"`
	Start              *EventTime          `json:"start,omitempty"`
	End                *EventTime          `json:"end,omitempty"`
	Description        *string             `json:"description,omitempty"`
	Location           *string             `json:"location,omitempty"`
	Reminders          *Reminders          `json:"reminders,omitempty"`
	ExtendedProperties *ExtendedProperties `json:"extendedProperties,omitempty"`
}

var (
	reDueWord    = regexp.MustCompile(`\bdue\b|\bdeadline\b`)
	reNonAlnum   = regexp.MustCompile(`[^a-z0-9]+`)
	reCourseCode = regexp.MustCompile(`\b([a-z]{2,4}) (\d{3})\b`)
	reSpaces     = regexp.MustCompile(`\s+`)
)

func isDate(s string) bool { return jsDateOnly.MatchString(s) }

// NormalizeSummary makes two titles that mean the same event equal: "CS 240:
// Assignment 1 due" and "cs240 assignment 1".
func NormalizeSummary(summary string) string {
	s := strings.ToLower(summary)
	s = reDueWord.ReplaceAllString(s, " ")
	s = reNonAlnum.ReplaceAllString(s, " ")
	s = reCourseCode.ReplaceAllString(s, "${1}${2}") // "cs 240" and "cs240" name the same course
	return reSpaces.ReplaceAllString(jsTrim(s), " ")
}

// ParseWhen reads a datetime with no offset as Toronto wall time, so a caller never has
// to pick between -04:00 and -05:00.
func ParseWhen(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if !isDate(s) && !jsHasOffset.MatchString(s) {
		for _, l := range localLayout {
			if t, err := time.ParseInLocation(l, s, tz.Loc); err == nil {
				return t, true
			}
		}
	}
	return parseDate(s)
}

// ToEventTime is a date for all-day events, else a UTC dateTime in Toronto's zone.
func ToEventTime(s string) (EventTime, error) {
	if isDate(s) {
		return EventTime{Date: s}, nil
	}
	t, ok := ParseWhen(s)
	if !ok {
		return EventTime{}, fmt.Errorf("bad datetime: %s", s)
	}
	return EventTime{DateTime: isoString(t), TimeZone: TZ}, nil
}

// DefaultEnd is the same day for all-day events, else start + 1h.
func DefaultEnd(start string) (string, error) {
	if isDate(start) {
		return start, nil
	}
	t, ok := ParseWhen(start)
	if !ok {
		return "", errInvalidTime
	}
	return isoString(t.Add(time.Hour)), nil
}

// FmtTime renders an event time like toLocaleString("en-CA", {weekday: "short",
// month: "short", day: "numeric", hour: "numeric", minute: "2-digit"}) in Toronto:
// "Tue, Sep 29, 11:59 p.m."; all-day events show their date.
func FmtTime(t *EventTime) string {
	if t == nil {
		return ""
	}
	if t.Date != "" {
		return t.Date
	}
	d, ok := parseDate(t.DateTime)
	if !ok {
		return "Invalid Date"
	}
	d = d.In(tz.Loc)
	return d.Format("Mon, Jan 2, 3:04 ") + meridiem(d)
}

func eventISO(t *EventTime) string {
	if t == nil {
		return ""
	}
	if t.DateTime != "" {
		d, _ := parseDate(t.DateTime)
		return isoString(d)
	}
	if t.Date != "" {
		return isoString(tz.StartOfDayString(t.Date, tz.Loc))
	}
	return ""
}

func deref(p *string, def string) string {
	if p == nil {
		return def
	}
	return *p
}

// ToOut is an event as the API returns it.
func ToOut(e *Event) EventOut {
	out := EventOut{
		ID:          e.ID,
		Summary:     deref(e.Summary, "(no title)"),
		Start:       FmtTime(e.Start),
		End:         FmtTime(e.End),
		StartAt:     eventISO(e.Start),
		EndAt:       eventISO(e.End),
		AllDay:      e.Start != nil && e.Start.Date != "",
		Location:    deref(e.Location, ""),
		Description: deref(e.Description, ""),
		Link:        deref(e.HTMLLink, ""),
	}
	if e.ExtendedProperties != nil {
		p := e.ExtendedProperties.Private
		if k, ok := p["neoKey"]; ok {
			out.NeoKey = &k
		}
		out.Neo = out.NeoKey != nil || p["neoBy"] != ""
	}
	out.Recurring = e.RecurringEventID != ""
	out.Invited = e.Organizer != nil && !e.Organizer.Self
	out.Updated = e.Updated
	return out
}

func reminders(mins []float64) *Reminders {
	if mins == nil {
		return nil
	}
	r := &Reminders{Overrides: make([]Reminder, len(mins))}
	for i, m := range mins {
		r.Overrides[i] = Reminder{Method: "popup", Minutes: m}
	}
	return r
}

func neoProps(key string, aliases []string) *ExtendedProperties {
	p := map[string]string{"neoBy": "neo"}
	if key != "" {
		p["neoKey"] = key
	}
	for _, a := range aliases {
		p[AliasProp(a)] = "1"
	}
	return &ExtendedProperties{Private: p}
}

// AliasProp is the private property marking a key merged into another event.
func AliasProp(key string) string {
	h := sha256.Sum256([]byte(key))
	return "neoAlias" + hex.EncodeToString(h[:12])
}

// ToBody is the create body for an input.
func ToBody(in EventInput) (EventBody, error) {
	start, err := ToEventTime(in.Start)
	if err != nil {
		return EventBody{}, err
	}
	endStr := ""
	if in.End != nil {
		endStr = *in.End
	} else if endStr, err = DefaultEnd(in.Start); err != nil {
		return EventBody{}, err
	}
	end, err := ToEventTime(endStr)
	if err != nil {
		return EventBody{}, err
	}
	summary := in.Summary
	return EventBody{
		Summary:            &summary,
		Start:              &start,
		End:                &end,
		Description:        in.Description,
		Location:           in.Location,
		Reminders:          reminders(in.ReminderMinutes),
		ExtendedProperties: neoProps(in.NeoKey, nil),
	}, nil
}

// Calendar reads and writes Hanz's primary calendar.
type Calendar struct {
	auth *Auth
	// Base is the API root (tests point it at an httptest server).
	Base string
}

// NewCalendar is Calendar on the signed-in account.
func NewCalendar(auth *Auth) *Calendar { return &Calendar{auth: auth, Base: CalendarBase} }

func (c *Calendar) eventURL(id string) string { return c.Base + "/events/" + encodeURIComponent(id) }

// ListMax is List's default max.
const ListMax = 50

// List is events between two ISO instants (or dates), expanded recurrences, ordered by
// start. q filters when non-empty; max is capped at 250.
func (c *Calendar) List(ctx context.Context, timeMin, timeMax, q string, max int) ([]EventOut, error) {
	from, err := toISO(timeMin)
	if err != nil {
		return nil, err
	}
	to, err := toISO(timeMax)
	if err != nil {
		return nil, err
	}
	p := params{{"timeMin", from}, {"timeMax", to}, {"singleEvents", "true"}, {"orderBy", "startTime"}, {"maxResults", strconv.Itoa(min(250, max))}}
	if q != "" {
		p = append(p, [2]string{"q", q})
	}
	var r struct {
		Items []*Event `json:"items"`
	}
	if err := c.auth.API(ctx, "GET", c.Base+"/events?"+p.String(), nil, &r); err != nil {
		return nil, err
	}
	out := make([]EventOut, 0, len(r.Items))
	for _, e := range r.Items {
		out = append(out, ToOut(e))
	}
	return out, nil
}

// Get is one event.
func (c *Calendar) Get(ctx context.Context, id string) (EventOut, error) {
	var e Event
	if err := c.auth.API(ctx, "GET", c.eventURL(id), nil, &e); err != nil {
		return EventOut{}, err
	}
	return ToOut(&e), nil
}

// Create adds an event.
func (c *Calendar) Create(ctx context.Context, in EventInput) (EventOut, error) {
	body, err := ToBody(in)
	if err != nil {
		return EventOut{}, err
	}
	var e Event
	if err := c.auth.API(ctx, "POST", c.Base+"/events", body, &e); err != nil {
		return EventOut{}, err
	}
	return ToOut(&e), nil
}

// Update is a partial update; only given fields change.
func (c *Calendar) Update(ctx context.Context, id string, patch EventPatch) (EventOut, error) {
	body := EventBody{Summary: patch.Summary, Description: patch.Description, Location: patch.Location}
	if patch.Start != nil {
		t, err := ToEventTime(*patch.Start)
		if err != nil {
			return EventOut{}, err
		}
		body.Start = &t
	}
	if patch.End != nil {
		t, err := ToEventTime(*patch.End)
		if err != nil {
			return EventOut{}, err
		}
		body.End = &t
	} else if patch.Start != nil {
		end, err := DefaultEnd(*patch.Start)
		if err != nil {
			return EventOut{}, err
		}
		t, err := ToEventTime(end)
		if err != nil {
			return EventOut{}, err
		}
		body.End = &t
	}
	body.Reminders = reminders(patch.ReminderMinutes)
	if patch.NeoKey != "" || patch.Aliases != nil {
		body.ExtendedProperties = neoProps(patch.NeoKey, patch.Aliases)
	}
	var e Event
	if err := c.auth.API(ctx, "PATCH", c.eventURL(id), body, &e); err != nil {
		return EventOut{}, err
	}
	return ToOut(&e), nil
}

// Remove deletes an event; one already gone (410) is fine.
func (c *Calendar) Remove(ctx context.Context, id string) error {
	token, err := c.auth.Token(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.eventURL(id), nil)
	if err != nil {
		return err
	}
	req.Header.Set("authorization", "Bearer "+token)
	res, err := c.auth.HTTPClient().Do(req)
	if err != nil {
		return fetchError(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if (res.StatusCode < 200 || res.StatusCode >= 300) && res.StatusCode != 410 {
		return fmt.Errorf("calendar delete %d", res.StatusCode)
	}
	return nil
}

// FindByKey is the event neo created under this key, or the event it was merged into.
// nil when there is none.
func (c *Calendar) FindByKey(ctx context.Context, neoKey string) (*EventOut, error) {
	for _, prop := range []string{"neoKey=" + neoKey, AliasProp(neoKey) + "=1"} {
		p := params{{"privateExtendedProperty", prop}, {"singleEvents", "true"}, {"maxResults", "2"}, {"showDeleted", "false"}}
		var r struct {
			Items []*Event `json:"items"`
		}
		if err := c.auth.API(ctx, "GET", c.Base+"/events?"+p.String(), nil, &r); err != nil {
			return nil, err
		}
		if len(r.Items) > 0 && r.Items[0] != nil {
			out := ToOut(r.Items[0])
			return &out, nil
		}
	}
	return nil, nil
}

// GetRaw is an event exactly as Google returns it, for snapshots.
func (c *Calendar) GetRaw(ctx context.Context, id string) (json.RawMessage, error) {
	var raw json.RawMessage
	if err := c.auth.API(ctx, "GET", c.eventURL(id), nil, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// Restore puts a snapshot back: over the live event, or, once deleted, by undeleting it
// in place and failing that as a new copy.
func (c *Calendar) Restore(ctx context.Context, id string, snapshot json.RawMessage) error {
	var body map[string]any
	if err := json.Unmarshal(snapshot, &body); err != nil {
		return err
	}
	body["status"] = "confirmed"
	if err := c.auth.API(ctx, "PUT", c.eventURL(id), body, nil); err == nil {
		return nil
	}
	for _, k := range []string{"id", "iCalUID", "etag", "htmlLink", "created", "updated", "creator", "organizer", "sequence"} {
		delete(body, k)
	}
	return c.auth.API(ctx, "POST", c.Base+"/events", body, nil)
}

// IsGone is a Google error for an event that no longer exists.
func IsGone(err error) bool {
	return err != nil && (strings.HasPrefix(err.Error(), "google api 404") || strings.HasPrefix(err.Error(), "google api 410"))
}

// Upsert actions.
const (
	Created   = "created"
	Updated   = "updated"
	Unchanged = "unchanged"
)

// UpsertResult is the event and whether it changed.
type UpsertResult struct {
	Event  EventOut `json:"event"`
	Action string   `json:"action"`
}

// Upsert creates or updates by in.NeoKey (which must be set).
func (c *Calendar) Upsert(ctx context.Context, in EventInput) (UpsertResult, error) {
	if in.NeoKey == "" {
		return UpsertResult{}, errors.New("upsert needs a neoKey")
	}
	existing, err := c.FindByKey(ctx, in.NeoKey)
	if err != nil {
		return UpsertResult{}, err
	}
	if existing == nil {
		ev, err := c.Create(ctx, in)
		if err != nil {
			return UpsertResult{}, err
		}
		return UpsertResult{Event: ev, Action: Created}, nil
	}
	want, err := ToBody(in)
	if err != nil {
		return UpsertResult{}, err
	}
	var cur Event
	if err := c.auth.API(ctx, "GET", c.eventURL(existing.ID), nil, &cur); err != nil {
		return UpsertResult{}, err
	}
	var curStart string
	if cur.Start != nil && cur.Start.Date != "" {
		curStart = cur.Start.Date
	} else {
		dt := ""
		if cur.Start != nil {
			dt = cur.Start.DateTime
		}
		if curStart, err = toISO(dt); err != nil {
			return UpsertResult{}, err
		}
	}
	wantStart := want.Start.Date
	if wantStart == "" {
		wantStart = want.Start.DateTime
	}
	if cur.Summary != nil && *cur.Summary == in.Summary && deref(cur.Description, "") == deref(in.Description, "") && curStart == wantStart {
		return UpsertResult{Event: *existing, Action: Unchanged}, nil
	}
	patch := in.Patch()
	if existing.NeoKey == nil || *existing.NeoKey != in.NeoKey {
		patch.NeoKey = ""
	}
	ev, err := c.Update(ctx, existing.ID, patch)
	if err != nil {
		return UpsertResult{}, err
	}
	return UpsertResult{Event: ev, Action: Updated}, nil
}
