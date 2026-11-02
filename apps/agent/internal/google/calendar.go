package google

import (
	"context"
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

// Google Calendar on Hanz's main calendar. Events neo creates carry a `neo:` marker in
// extendedProperties so recipes (deadline sync) can update rather than duplicate.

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
}

// EventTime is Google's start/end shape.
type EventTime struct {
	Date     string `json:"date,omitempty"`
	DateTime string `json:"dateTime,omitempty"`
	TimeZone string `json:"timeZone,omitempty"`
}

// Event is a Google Calendar event resource (the fields neo reads).
type Event struct {
	ID                 string     `json:"id"`
	Summary            *string    `json:"summary"`
	Start              *EventTime `json:"start"`
	End                *EventTime `json:"end"`
	Location           *string    `json:"location"`
	Description        *string    `json:"description"`
	HTMLLink           *string    `json:"htmlLink"`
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

// patchTime is EventTime as a PATCH sends it. Google merges a patched start or end
// field by field, so moving an event between timed and all-day has to null out the
// other kind's fields; otherwise the merged start carries both a date and a dateTime
// and Google answers 400 "Invalid start time".
type patchTime struct {
	Date     *string `json:"date"`
	DateTime *string `json:"dateTime"`
	TimeZone *string `json:"timeZone"`
}

func (t EventTime) patch() *patchTime {
	nz := func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}
	return &patchTime{Date: nz(t.Date), DateTime: nz(t.DateTime), TimeZone: nz(t.TimeZone)}
}

// patchBody is EventBody for PATCH.
type patchBody struct {
	Summary            *string             `json:"summary,omitempty"`
	Start              *patchTime          `json:"start,omitempty"`
	End                *patchTime          `json:"end,omitempty"`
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

// ToEventTime is a date for all-day events, else a UTC dateTime in Toronto's zone.
func ToEventTime(s string) (EventTime, error) {
	if isDate(s) {
		return EventTime{Date: s}, nil
	}
	t, ok := parseDate(s)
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
	t, ok := parseDate(start)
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
		if k, ok := e.ExtendedProperties.Private["neoKey"]; ok {
			out.NeoKey = &k
		}
	}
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

func neoProps(key string) *ExtendedProperties {
	if key == "" {
		return nil
	}
	return &ExtendedProperties{Private: map[string]string{"neoKey": key}}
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
		ExtendedProperties: neoProps(in.NeoKey),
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
	body := patchBody{Summary: patch.Summary, Description: patch.Description, Location: patch.Location}
	if patch.Start != nil {
		t, err := ToEventTime(*patch.Start)
		if err != nil {
			return EventOut{}, err
		}
		body.Start = t.patch()
	}
	if patch.End != nil {
		t, err := ToEventTime(*patch.End)
		if err != nil {
			return EventOut{}, err
		}
		body.End = t.patch()
	} else if patch.Start != nil {
		end, err := DefaultEnd(*patch.Start)
		if err != nil {
			return EventOut{}, err
		}
		t, err := ToEventTime(end)
		if err != nil {
			return EventOut{}, err
		}
		body.End = t.patch()
	}
	body.Reminders = reminders(patch.ReminderMinutes)
	body.ExtendedProperties = neoProps(patch.NeoKey)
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

// FindByKey is the event neo created under this key, if any (used by recipes for
// idempotent sync). nil when there is none.
func (c *Calendar) FindByKey(ctx context.Context, neoKey string) (*EventOut, error) {
	p := params{{"privateExtendedProperty", "neoKey=" + neoKey}, {"singleEvents", "true"}, {"maxResults", "2"}, {"showDeleted", "false"}}
	var r struct {
		Items []*Event `json:"items"`
	}
	if err := c.auth.API(ctx, "GET", c.Base+"/events?"+p.String(), nil, &r); err != nil {
		return nil, err
	}
	if len(r.Items) == 0 || r.Items[0] == nil {
		return nil, nil
	}
	out := ToOut(r.Items[0])
	return &out, nil
}

// AdoptWindowDays is how far either side of start FindAdoptable looks.
const AdoptWindowDays = 5

// FindAdoptable finds an entry Hanz made himself that means the same thing as one neo
// is about to add. Without this, neo's copy lands next to his and he gets two reminders
// at two different times for one deadline, which is what happened with CS 240
// Assignment 1.
func (c *Calendar) FindAdoptable(ctx context.Context, summary, start string, windowDays int) (*EventOut, error) {
	at, ok := parseDate(start)
	if !ok {
		return nil, errInvalidTime
	}
	window := time.Duration(windowDays) * 24 * time.Hour
	from, to := isoString(at.Add(-window)), isoString(at.Add(window))
	wanted := NormalizeSummary(summary)
	candidates, err := c.List(ctx, from, to, "", 100)
	if err != nil {
		return nil, err
	}
	for _, e := range candidates {
		if e.NeoKey == nil && NormalizeSummary(e.Summary) == wanted {
			return &e, nil
		}
	}
	return nil, nil
}

// keepsHisTime is whether adopting his entry should leave its times alone: neo only
// knows the day (an email said "the midterm is Tuesday") and he already put it at an
// hour on that day. His hours beat an all-day entry.
func keepsHisTime(his *EventOut, start string) bool {
	if !isDate(start) || his.AllDay {
		return false
	}
	at, ok := parseDate(his.StartAt)
	return ok && at.In(tz.Loc).Format("2006-01-02") == start
}

// Upsert actions.
const (
	Created   = "created"
	Updated   = "updated"
	Unchanged = "unchanged"
	Adopted   = "adopted"
	Duplicate = "duplicate"
)

// UpsertResult is the event and whether it changed.
type UpsertResult struct {
	Event       EventOut `json:"event"`
	Action      string   `json:"action"`
	Previous    *string  `json:"previous,omitempty"`
	DuplicateID *string  `json:"duplicateId,omitempty"`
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
	if existing != nil {
		// Hanz may have added his own copy next to neo's; say so rather than deleting his.
		rival, err := c.FindAdoptable(ctx, in.Summary, in.Start, AdoptWindowDays)
		if err != nil {
			return UpsertResult{}, err
		}
		if rival != nil {
			prev, id := rival.Start, rival.ID
			return UpsertResult{Event: *existing, Action: Duplicate, Previous: &prev, DuplicateID: &id}, nil
		}
	}
	if existing == nil {
		his, err := c.FindAdoptable(ctx, in.Summary, in.Start, AdoptWindowDays)
		if err != nil {
			return UpsertResult{}, err
		}
		if his != nil {
			// Take over his entry instead of adding a second one beside it.
			previous := his.Start
			patch := in.Patch()
			if keepsHisTime(his, in.Start) {
				patch.Start, patch.End = nil, nil
			}
			ev, err := c.Update(ctx, his.ID, patch)
			if err != nil {
				return UpsertResult{}, err
			}
			return UpsertResult{Event: ev, Action: Adopted, Previous: &previous}, nil
		}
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
	ev, err := c.Update(ctx, existing.ID, in.Patch())
	if err != nil {
		return UpsertResult{}, err
	}
	return UpsertResult{Event: ev, Action: Updated}, nil
}
