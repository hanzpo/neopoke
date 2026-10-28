package google

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func sp(s string) *string { return &s }

func TestToEventTimeAllDayAndTimed(t *testing.T) {
	if et, _ := ToEventTime("2026-09-29"); et != (EventTime{Date: "2026-09-29"}) {
		t.Fatal(et)
	}
	et, err := ToEventTime("2026-09-29T23:59:00-04:00")
	if err != nil || et.DateTime != "2026-09-30T03:59:00.000Z" || et.TimeZone != "America/Toronto" {
		t.Fatal(et, err)
	}
	if _, err := ToEventTime("tomorrow"); err == nil || err.Error() != "bad datetime: tomorrow" {
		t.Fatal(err)
	}
	b, _ := json.Marshal(EventTime{Date: "2026-09-29"})
	if string(b) != `{"date":"2026-09-29"}` {
		t.Fatal(string(b))
	}
}

func TestDefaultEnd(t *testing.T) {
	if e, _ := DefaultEnd("2026-09-29"); e != "2026-09-29" {
		t.Fatal(e)
	}
	if e, _ := DefaultEnd("2026-09-29T10:00:00Z"); e != "2026-09-29T11:00:00.000Z" {
		t.Fatal(e)
	}
}

func TestToBodyCarriesRemindersAndKey(t *testing.T) {
	b, err := ToBody(EventInput{Summary: "Quiz 1", Start: "2026-09-29T23:59:00-04:00", ReminderMinutes: []float64{1440, 60}, NeoKey: "d2l:ECON371:q1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Reminders.Overrides) != 2 || b.ExtendedProperties.Private["neoKey"] != "d2l:ECON371:q1" || b.End.DateTime != "2026-09-30T04:59:00.000Z" {
		t.Fatalf("%+v", b)
	}
	out, _ := marshalJS(b)
	want := `{"summary":"Quiz 1","start":{"dateTime":"2026-09-30T03:59:00.000Z","timeZone":"America/Toronto"},"end":{"dateTime":"2026-09-30T04:59:00.000Z","timeZone":"America/Toronto"},` +
		`"reminders":{"useDefault":false,"overrides":[{"method":"popup","minutes":1440},{"method":"popup","minutes":60}]},"extendedProperties":{"private":{"neoBy":"neo","neoKey":"d2l:ECON371:q1"}}}`
	if string(out) != want {
		t.Fatalf("%s", out)
	}
	// All-day, with description/location, no reminders or key.
	b, _ = ToBody(EventInput{Summary: "", Start: "2026-10-01", Description: sp(""), Location: sp("MC")})
	out, _ = marshalJS(b)
	if string(out) != `{"summary":"","start":{"date":"2026-10-01"},"end":{"date":"2026-10-01"},"description":"","location":"MC","extendedProperties":{"private":{"neoBy":"neo"}}}` {
		t.Fatalf("%s", out)
	}
	// An empty reminder list still overrides the default, as `[]` was truthy.
	b, _ = ToBody(EventInput{Summary: "x", Start: "2026-10-01", ReminderMinutes: []float64{}})
	out, _ = marshalJS(b.Reminders)
	if string(out) != `{"useDefault":false,"overrides":[]}` {
		t.Fatalf("%s", out)
	}
}

func TestToOutFormatsStartAndExposesKey(t *testing.T) {
	o := ToOut(&Event{
		ID: "e1", Summary: sp("x"),
		Start: &EventTime{DateTime: "2026-09-30T03:59:00Z"},
		End:   &EventTime{DateTime: "2026-09-30T04:59:00Z"},
		ExtendedProperties: &struct {
			Private map[string]string `json:"private"`
		}{Private: map[string]string{"neoKey": "k"}},
	})
	if o.NeoKey == nil || *o.NeoKey != "k" || !strings.Contains(o.Start, "Sep 29") || o.AllDay {
		t.Fatalf("%+v", o)
	}
	// Exact Node output.
	if o.Start != "Tue, Sep 29, 11:59 p.m." || o.End != "Wed, Sep 30, 12:59 a.m." || o.StartAt != "2026-09-30T03:59:00.000Z" {
		t.Fatalf("%+v", o)
	}
}

func TestToOutAllDayAndDefaults(t *testing.T) {
	var e Event
	_ = json.Unmarshal([]byte(`{"id":"e2","start":{"date":"2026-10-07"},"end":{"date":"2026-10-08"}}`), &e)
	o := ToOut(&e)
	b, _ := json.Marshal(o)
	want := `{"id":"e2","summary":"(no title)","start":"2026-10-07","end":"2026-10-08","startAt":"2026-10-07T04:00:00.000Z","endAt":"2026-10-08T04:00:00.000Z","allDay":true,"location":"","description":"","link":"","neoKey":null,"neo":false,"recurring":false,"invited":false,"updated":""}`
	if string(b) != want {
		t.Fatalf("%s", b)
	}
}

func TestFmtTimeMatchesNode(t *testing.T) {
	cases := map[string]string{
		"2025-09-21T16:00:00Z":      "Sun, Sep 21, 12:00 p.m.",
		"2026-01-05T17:03:00.000Z":  "Mon, Jan 5, 12:03 p.m.",
		"2026-05-01T04:00:00Z":      "Fri, May 1, 12:00 a.m.",
		"2026-12-31T11:45:00-05:00": "Thu, Dec 31, 11:45 a.m.",
	}
	for in, want := range cases {
		if got := FmtTime(&EventTime{DateTime: in}); got != want {
			t.Errorf("%s: got %q want %q", in, got, want)
		}
	}
	if FmtTime(nil) != "" {
		t.Fatal("nil")
	}
}

func TestNormalizeSummarySameDeadline(t *testing.T) {
	canonical := NormalizeSummary("CS 240: Assignment 1 due")
	for _, s := range []string{"cs240 assignment 1", "CS240 - Assignment 1 DUE", "  CS 240   Assignment  1  "} {
		if NormalizeSummary(s) != canonical {
			t.Errorf("%q -> %q, want %q", s, NormalizeSummary(s), canonical)
		}
	}
}

func TestNormalizeSummaryDifferentDeadlines(t *testing.T) {
	a1 := NormalizeSummary("CS 240: Assignment 1 due")
	for _, s := range []string{"CS 240: Assignment 2 due", "CS 241: Assignment 1 due", "CS 240: Midterm Exam"} {
		if NormalizeSummary(s) == a1 {
			t.Errorf("%q should differ from %q", s, a1)
		}
	}
	if got := NormalizeSummary("ECON 371 Quiz 1 — deadline"); got != "econ371 quiz 1" {
		t.Fatal(got)
	}
}

// fakeCalendar is an in-memory primary calendar behind httptest.
type fakeCalendar struct {
	mu      sync.Mutex
	events  map[string]map[string]any
	nextID  int
	calls   []string
	deleted []string
}

func (f *fakeCalendar) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.EscapedPath())
	id := strings.TrimPrefix(r.URL.Path, "/events/")
	switch {
	case r.Method == "GET" && r.URL.Path == "/events":
		q := r.URL.Query()
		var items []map[string]any
		ids := make([]string, 0, len(f.events))
		for k := range f.events {
			ids = append(ids, k)
		}
		sort.Strings(ids)
		for _, k := range ids {
			e := f.events[k]
			if p := q.Get("privateExtendedProperty"); p != "" {
				k, v, _ := strings.Cut(p, "=")
				if fmt.Sprint(privateOf(e)[k]) != v {
					continue
				}
			} else {
				start := startOf(e)
				from, _ := time.Parse(time.RFC3339, q.Get("timeMin"))
				to, _ := time.Parse(time.RFC3339, q.Get("timeMax"))
				if start.Before(from) || !start.Before(to) {
					continue
				}
			}
			items = append(items, e)
		}
		writeJSON(w, map[string]any{"items": items})
	case r.Method == "POST" && r.URL.Path == "/events":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.nextID++
		body["id"] = fmt.Sprintf("ev%d", f.nextID)
		f.events[body["id"].(string)] = body
		writeJSON(w, body)
	case r.Method == "GET":
		e, ok := f.events[id]
		if !ok {
			w.WriteHeader(404)
			writeJSON(w, map[string]any{"error": map[string]any{"message": "Not Found"}})
			return
		}
		writeJSON(w, e)
	case r.Method == "PATCH":
		e, ok := f.events[id]
		if !ok {
			w.WriteHeader(404)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		for k, v := range body {
			if k == "extendedProperties" {
				merged := privateOf(e)
				for pk, pv := range v.(map[string]any)["private"].(map[string]any) {
					merged[pk] = pv
				}
				e[k] = map[string]any{"private": merged}
				continue
			}
			e[k] = v
		}
		writeJSON(w, e)
	case r.Method == "DELETE":
		if _, ok := f.events[id]; !ok {
			w.WriteHeader(410)
			return
		}
		delete(f.events, id)
		f.deleted = append(f.deleted, id)
		w.WriteHeader(204)
	}
}

func privateOf(e map[string]any) map[string]any {
	out := map[string]any{}
	if ep, ok := e["extendedProperties"].(map[string]any); ok {
		if p, ok := ep["private"].(map[string]any); ok {
			for k, v := range p {
				out[k] = v
			}
		}
	}
	return out
}

func neoKeyOf(e map[string]any) string {
	if ep, ok := e["extendedProperties"].(map[string]any); ok {
		if p, ok := ep["private"].(map[string]any); ok {
			if k, ok := p["neoKey"].(string); ok {
				return k
			}
		}
	}
	return "\x00none"
}

func startOf(e map[string]any) time.Time {
	s := e["start"].(map[string]any)
	if d, ok := s["date"].(string); ok {
		t, _ := time.Parse("2006-01-02", d)
		return t
	}
	t, _ := time.Parse(time.RFC3339, s["dateTime"].(string))
	return t
}

func newFakeCalendar(t *testing.T) (*Calendar, *fakeCalendar) {
	f := &fakeCalendar{events: map[string]map[string]any{}}
	auth, srv := fakeAuth(t, f)
	c := NewCalendar(auth)
	c.Base = srv.URL
	return c, f
}

func TestUpsertIsIdempotent(t *testing.T) {
	c, f := newFakeCalendar(t)
	ctx := context.Background()
	in := EventInput{Summary: "ECON 371: Quiz 1 due", Start: "2026-09-29T23:59:00-04:00", Description: sp("from D2L"), NeoKey: "d2l:ECON371:q1"}
	r, err := c.Upsert(ctx, in)
	if err != nil || r.Action != Created || r.Event.NeoKey == nil || *r.Event.NeoKey != in.NeoKey {
		t.Fatalf("%+v %v", r, err)
	}
	id := r.Event.ID
	r, err = c.Upsert(ctx, in)
	if err != nil || r.Action != Unchanged || r.Event.ID != id {
		t.Fatalf("%+v %v", r, err)
	}
	// Same start written another way is still unchanged.
	in2 := in
	in2.Start = "2026-09-30T03:59:00Z"
	if r, _ = c.Upsert(ctx, in2); r.Action != Unchanged {
		t.Fatal(r.Action)
	}
	// A moved deadline updates in place.
	in.Start = "2026-09-30T23:59:00-04:00"
	r, err = c.Upsert(ctx, in)
	if err != nil || r.Action != Updated || r.Event.ID != id || r.Event.StartAt != "2026-10-01T03:59:00.000Z" {
		t.Fatalf("%+v %v", r, err)
	}
	if r, _ = c.Upsert(ctx, in); r.Action != Unchanged {
		t.Fatal(r.Action)
	}
	// So does a new description.
	in.Description = sp("moved")
	if r, _ = c.Upsert(ctx, in); r.Action != Updated {
		t.Fatal(r.Action)
	}
	if len(f.events) != 1 {
		t.Fatalf("%d events", len(f.events))
	}
}

func TestUpsertFindsAMergedEventByAlias(t *testing.T) {
	c, f := newFakeCalendar(t)
	ctx := context.Background()
	f.events["kept"] = map[string]any{"id": "kept", "summary": "CS 240: Assignment 1 due", "start": map[string]any{"dateTime": "2026-09-30T03:44:00Z"}, "end": map[string]any{"dateTime": "2026-09-30T03:59:00Z"},
		"extendedProperties": map[string]any{"private": map[string]any{"neoKey": "deadline:CS 240:dropbox:1", "neoBy": "neo"}}}
	if _, err := c.Update(ctx, "kept", EventPatch{Aliases: []string{"mail:m1:0"}}); err != nil {
		t.Fatal(err)
	}
	e, err := c.FindByKey(ctx, "mail:m1:0")
	if err != nil || e == nil || e.ID != "kept" || !e.Neo {
		t.Fatalf("%+v %v", e, err)
	}
	r, err := c.Upsert(ctx, EventInput{Summary: "STAT A1", Start: "2026-09-30T03:59:00Z", NeoKey: "mail:m1:0"})
	if err != nil || r.Action != Updated || r.Event.ID != "kept" || neoKeyOf(f.events["kept"]) != "deadline:CS 240:dropbox:1" || len(f.events) != 1 {
		t.Fatalf("%+v %v %v", r, err, f.events)
	}
}

func TestCreateMarksEventsAsNeosAndToOutReadsOwnership(t *testing.T) {
	c, f := newFakeCalendar(t)
	e, err := c.Create(context.Background(), EventInput{Summary: "dinner", Start: "2026-11-01T19:00"})
	if err != nil || !e.Neo || e.StartAt != "2026-11-02T00:00:00.000Z" {
		t.Fatalf("%+v %v", e, err)
	}
	if neoKeyOf(f.events[e.ID]) != "\x00none" {
		t.Fatal("no key without one asked for")
	}
	out := ToOut(&Event{ID: "x", RecurringEventID: "r", Updated: "u", Organizer: &struct {
		Self bool `json:"self"`
	}{false}})
	if out.Neo || !out.Recurring || !out.Invited || out.Updated != "u" {
		t.Fatalf("%+v", out)
	}
}

func TestNaiveTimesAreTorontoWallTimeAcrossDST(t *testing.T) {
	for in, want := range map[string]string{
		"2026-11-01T23:59": "2026-11-02T04:59:00.000Z",
		"2026-10-31T23:59": "2026-11-01T03:59:00.000Z",
		"2026-03-08T12:00": "2026-03-08T16:00:00.000Z",
	} {
		got, err := ToEventTime(in)
		if err != nil || got.DateTime != want {
			t.Errorf("%s: %+v %v", in, got, err)
		}
	}
}

func TestFindByKeyListAndRemove(t *testing.T) {
	c, f := newFakeCalendar(t)
	ctx := context.Background()
	if e, err := c.FindByKey(ctx, "nope"); e != nil || err != nil {
		t.Fatal(e, err)
	}
	ev, err := c.Create(ctx, EventInput{Summary: "a", Start: "2026-10-07T12:00:00Z", NeoKey: "k 1"})
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := c.FindByKey(ctx, "k 1"); e == nil || e.ID != ev.ID {
		t.Fatal(e)
	}
	list, err := c.List(ctx, "2026-10-07", "2026-10-08", "", ListMax)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	if _, err := c.List(ctx, "junk", "2026-10-08", "", ListMax); err == nil || err.Error() != "Invalid time value" {
		t.Fatal(err)
	}
	if err := c.Remove(ctx, ev.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.Remove(ctx, ev.ID); err != nil {
		t.Fatal("410 should be fine:", err)
	}
	got, err := c.Get(ctx, "missing")
	if err == nil || err.Error() != "google api 404: Not Found" {
		t.Fatal(got, err)
	}
	if len(f.deleted) != 1 {
		t.Fatal(f.deleted)
	}
}

func TestQueryStringsMatchURLSearchParams(t *testing.T) {
	var queries []string
	auth, srv := fakeAuth(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		writeJSON(w, map[string]any{})
	}))
	c := NewCalendar(auth)
	c.Base = srv.URL
	ctx := context.Background()
	_, _ = c.FindByKey(ctx, "d2l:CS 240~*")
	queries = queries[:1]
	_, _ = c.List(ctx, "2026-10-07T00:00:00-04:00", "2026-10-08", "quiz & exam", 900)
	want := []string{
		"privateExtendedProperty=neoKey%3Dd2l%3ACS+240%7E*&singleEvents=true&maxResults=2&showDeleted=false",
		"timeMin=2026-10-07T04%3A00%3A00.000Z&timeMax=2026-10-08T00%3A00%3A00.000Z&singleEvents=true&orderBy=startTime&maxResults=250&q=quiz+%26+exam",
	}
	for i := range want {
		if queries[i] != want[i] {
			t.Errorf("got  %s\nwant %s", queries[i], want[i])
		}
	}
	if !regexp.MustCompile(`^[^ ]+$`).MatchString(encodeURIComponent("a b/c?d")) || encodeURIComponent("a b/c?d!'()*~") != "a%20b%2Fc%3Fd!'()*~" {
		t.Fatal(encodeURIComponent("a b/c?d!'()*~"))
	}
}

func TestUpdateOnlySendsGivenFields(t *testing.T) {
	var bodies []string
	auth, srv := fakeAuth(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := new(strings.Builder)
		_, _ = fmt.Fprint(b, readAll(r))
		bodies = append(bodies, b.String())
		writeJSON(w, map[string]any{"id": "x"})
	}))
	c := NewCalendar(auth)
	c.Base = srv.URL
	ctx := context.Background()
	_, _ = c.Update(ctx, "x", EventPatch{Summary: sp("new")})
	_, _ = c.Update(ctx, "x", EventPatch{Start: sp("2026-10-07")})
	_, _ = c.Update(ctx, "x", EventPatch{Start: sp("2026-10-07T10:00:00Z"), End: sp("2026-10-07T12:00:00Z"), ReminderMinutes: []float64{10}})
	want := []string{
		`{"summary":"new"}`,
		`{"start":{"date":"2026-10-07"},"end":{"date":"2026-10-07"}}`,
		`{"start":{"dateTime":"2026-10-07T10:00:00.000Z","timeZone":"America/Toronto"},"end":{"dateTime":"2026-10-07T12:00:00.000Z","timeZone":"America/Toronto"},"reminders":{"useDefault":false,"overrides":[{"method":"popup","minutes":10}]}}`,
	}
	for i := range want {
		if bodies[i] != want[i] {
			t.Errorf("got  %s\nwant %s", bodies[i], want[i])
		}
	}
	if _, err := c.Update(ctx, "x", EventPatch{Start: sp("soon")}); err == nil || err.Error() != "bad datetime: soon" {
		t.Fatal(err)
	}
}

func readAll(r *http.Request) string {
	var sb strings.Builder
	buf := make([]byte, 512)
	for {
		n, err := r.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			return sb.String()
		}
	}
}

func TestEventInputDecodesAPIBody(t *testing.T) {
	var in EventInput
	if err := json.Unmarshal([]byte(`{"summary":"s","start":"2026-10-07","reminderMinutes":[30],"neoKey":"k","extra":1}`), &in); err != nil {
		t.Fatal(err)
	}
	if in.Summary != "s" || in.NeoKey != "k" || len(in.ReminderMinutes) != 1 || in.End != nil || in.Description != nil {
		t.Fatalf("%+v", in)
	}
	p := in.Patch()
	if *p.Summary != "s" || *p.Start != "2026-10-07" || p.NeoKey != "k" {
		t.Fatalf("%+v", p)
	}
}
