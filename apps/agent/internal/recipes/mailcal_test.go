package recipes

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
)

// 2026-10-12 10:00 in Toronto.
var mailNow = time.Date(2026, 10, 12, 14, 0, 0, 0, time.UTC)

func TestValidateMailEventsDropsWhatItCannotTrust(t *testing.T) {
	got, err := ValidateMailEvents(`{"events":[
		{"summary":"Ramp interview (Hireflix)","start":"2026-10-15T15:00:00-04:00","end":"2026-10-15T15:45:00-04:00","location":"https://hireflix.com/x"},
		{"summary":"Decagon online assessment due","start":"2026-10-19","end":"2026-10-19","deadline":true},
		{"summary":"already happened","start":"2026-10-11T15:00:00-04:00"},
		{"summary":"","start":"2026-10-15T15:00:00-04:00"},
		{"summary":"no time","start":"soon"},
		{"summary":"a year out","start":"2027-11-01"},
		{"summary":"bad end","start":"2026-10-16T09:00:00-04:00","end":"2026-10-15T09:00:00-04:00"},
		{"summary":"one too many","start":"2026-10-20"}]}`, mailNow)
	if err != nil {
		t.Fatal(err)
	}
	want := []MailEvent{
		{Summary: "Ramp interview (Hireflix)", Start: "2026-10-15T15:00:00-04:00", End: "2026-10-15T15:45:00-04:00", Location: "https://hireflix.com/x"},
		{Summary: "Decagon online assessment due", Start: "2026-10-19", Deadline: true},
		{Summary: "bad end", Start: "2026-10-16T09:00:00-04:00"},
	}
	if len(got) != len(want) {
		t.Fatalf("%#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%d: %#v", i, got[i])
		}
	}
	if _, err := ValidateMailEvents("sure! here you go", mailNow); err == nil {
		t.Fatal("prose accepted")
	}
	// The offset is the model's guess from today's date; the wall time is what the email said.
	got, _ = ValidateMailEvents(`{"events":[{"summary":"A1 due","start":"2026-11-01T23:59:00-04:00","end":"2026-11-02T00:30","deadline":true}]}`, mailNow)
	if len(got) != 1 || got[0].Start != "2026-11-01T23:59:00-05:00" || got[0].End != "2026-11-02T00:30:00-05:00" {
		t.Fatalf("%#v", got)
	}
	// Today's all-day entry still counts.
	if got, _ := ValidateMailEvents(`{"events":[{"summary":"x","start":"2026-10-12"}]}`, mailNow); len(got) != 1 {
		t.Fatal("today dropped")
	}
}

func TestTriageAddsScheduledMailToTheCalendar(t *testing.T) {
	var posted []string
	te := newTestEnv(t, func(r seen) (int, string, map[string]string) {
		switch {
		case r.Path == "/email/search":
			return 200, `[
				{"id":"iv","threadId":"t1","from":"Ramp <r@ramp>","subject":"Your interview","snippet":"Thursday 3pm","date":"Mon"},
				{"id":"inv","threadId":"t2","from":"Bob","subject":"Invitation: sync","snippet":"","date":"Mon"},
				{"id":"evil","threadId":"t3","from":"x","subject":"x","snippet":"","date":"Mon"}]`, nil
		case strings.HasPrefix(r.Path, "/email/messages/"):
			id := strings.TrimPrefix(r.Path, "/email/messages/")
			return 200, `{"from":"f","subject":"s` + id + `","date":"Mon, 12 Oct 2026","body":"b"}`, nil
		case r.Path == "/calendar/events" && r.Method == "GET":
			// Something already sits at the invitation's time.
			if strings.Contains(r.RawQuery, "2026-10-14T1") {
				return 200, `[{"id":"g1","summary":"sync","startAt":"2026-10-14T14:00:00.000Z","allDay":false}]`, nil
			}
			return 200, `[]`, nil
		case r.Path == "/calendar/events" && r.Method == "POST":
			posted = append(posted, r.Body)
			return 201, `{"action":"created","event":{}}`, nil
		}
		return 404, "", nil
	})
	te.Now = func() time.Time { return mailNow }
	te.set(t, "inbox.room", "!inbox")
	var prompts []string
	text := newFake(t, func(r seen) (int, string, map[string]string) {
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		json.Unmarshal([]byte(r.Body), &req)
		prompts = append(prompts, req.Messages[0].Content)
		answer := `{"events":[]}`
		switch {
		case strings.Contains(req.Messages[1].Content, "Subject: siv"):
			answer = `{"events":[{"summary":"Ramp interview","start":"2026-10-15T15:00:00-04:00","location":"Zoom"}]}`
		case strings.Contains(req.Messages[1].Content, "Subject: sinv"):
			answer = `{"events":[{"summary":"Sync with Bob","start":"2026-10-14T10:00:00-04:00"}]}`
		}
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answer}}}})
		return 200, string(b), nil
	})
	te.TextURL = text.URL + "/v1"
	te.Jev = &fakeJev{configured: true, fn: func(state any, q jev.Questions) (*jev.Result, error) {
		a := triageAnswers(0.3, 0.01, false)
		a["calendar"] = jev.Answer{Type: "noul", Noul: 0.9}
		if strings.Contains(jsonString(state), `"subject":"sevil"`) {
			a["injection"] = jev.Answer{Type: "noul", Noul: 0.9}
		}
		return &jev.Result{Answers: a}, nil
	}}
	if err := runProactive(te.Env, []string{"triage"}); err != nil {
		t.Fatal(err, te.errs.String())
	}
	// The suspected injection never reaches the text model.
	if len(prompts) != 2 || !strings.Contains(prompts[0], "It is now Monday, October 12, 2026, 10:00 AM EDT (-04:00).") {
		t.Fatalf("%d %v", len(prompts), prompts)
	}
	// The invitation already on the calendar is not added twice.
	if len(posted) != 1 {
		t.Fatalf("%v", posted)
	}
	want := `{"summary":"Ramp interview","start":"2026-10-15T15:00:00-04:00","description":"From Ramp <r@ramp>: Your interview\nhttps://mail.google.com/mail/u/0/#all/t1\n\n(added by neo from your email)","location":"Zoom","reminderMinutes":[1440,60],"neoKey":"mail:iv:0"}`
	if posted[0] != want {
		t.Fatal(posted[0])
	}
	n := te.notices()
	if len(n) != 1 || n[0]["roomId"] != "!inbox" || n[0]["text"] != "🗓️ **added to your calendar** — Ramp interview, Thu, Oct 15, 3:00 PM" {
		t.Fatalf("%v", n)
	}
	if te.count(t, "select count(*) from email_triage where calendared_at is not null") != 2 {
		t.Fatal("not marked")
	}
	// Nothing is read twice.
	prompts = nil
	if err := runProactive(te.Env, []string{"triage"}); err != nil || len(prompts) != 0 {
		t.Fatal(err, prompts)
	}
}

func TestTriageCalendarFailureIsRetriedAndReported(t *testing.T) {
	te := newTestEnv(t, func(r seen) (int, string, map[string]string) {
		switch {
		case r.Path == "/email/search":
			return 200, `[{"id":"iv","threadId":"t1","from":"f","subject":"s","snippet":"","date":"Mon"}]`, nil
		case strings.HasPrefix(r.Path, "/email/messages/"):
			return 200, `{"from":"f","subject":"s","body":"b"}`, nil
		}
		return 404, "", nil
	})
	te.Now = func() time.Time { return mailNow }
	down := newFake(t, func(seen) (int, string, map[string]string) { return 500, `{"error":"pi exited 1"}`, nil })
	te.TextURL = down.URL
	te.Jev = &fakeJev{configured: true, fn: func(any, jev.Questions) (*jev.Result, error) {
		a := triageAnswers(0.3, 0.01, false)
		a["calendar"] = jev.Answer{Type: "noul", Noul: 0.9}
		return &jev.Result{Answers: a}, nil
	}}
	err := runProactive(te.Env, []string{"triage"})
	if err == nil || !strings.HasPrefix(err.Error(), "calendar from mail failed for 1 email(s): text model 500") {
		t.Fatal(err)
	}
	if te.count(t, "select count(*) from email_triage where calendared_at is null") != 1 {
		t.Fatal("marked done after a failure")
	}
	te.set(t, "email.calendar_events", false)
	if err := runProactive(te.Env, []string{"triage"}); err != nil {
		t.Fatal("off still ran", err)
	}
}
