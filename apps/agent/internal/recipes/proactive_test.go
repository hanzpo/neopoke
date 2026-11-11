package recipes

import (
	"strings"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

// 08:00 Toronto on Wednesday, October 7, 2026.
var briefNow = time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)

func TestBriefCollectsCalendarDeadlinesAndMail(t *testing.T) {
	var calPath string
	te := newTestEnv(t, func(r seen) (int, string, map[string]string) {
		if r.Path == "/calendar/events" {
			calPath = r.URL()
			return 200, `[{"id":"e1","summary":"Standup","startAt":"2026-10-07T10:00:00-04:00","allDay":false,"location":"Zoom"},{"id":"e2","summary":"Thanksgiving","startAt":"2026-10-07","allDay":true}]`, nil
		}
		return 404, "", nil
	})
	te.Now = func() time.Time { return briefNow }
	te.set(t, "notify.room", "!dm")
	if err := runProactive(te.Env, []string{"brief"}); err != nil { // creates the tables
		t.Fatal(err)
	}
	te.daemon.reset()
	for _, q := range []string{
		`insert into deadlines (course, ou, kind, key, title, due) values ('CS 240', 1, 'quiz', '9', 'Quiz 1', '2026-10-09T03:59:00.000Z')`,
		`insert into deadlines (course, ou, kind, key, title, due) values ('CS 240', 1, 'quiz', '10', 'Far away', '2026-11-09T03:59:00.000Z')`,
		`insert into deadlines (course, ou, kind, key, title, due, retired_at) values ('CS 240', 1, 'quiz', '11', 'Retired', '2026-10-08T03:59:00.000Z', 'x')`,
		`insert into email_triage (message_id, from_addr, subject, needs_action, urgency, injection, seen_at) values ('m1', 'Prof X <x@uwaterloo.ca>', 'Midterm room', 0.9, 2, 0.0, '2026-10-07T06:00:00.000Z')`,
		`insert into email_triage (message_id, from_addr, subject, needs_action, urgency, injection, seen_at) values ('m2', 'bank@x', 'Statement', 0.6, 1, 0.0, '2026-10-07T05:00:00.000Z')`,
		`insert into email_triage (message_id, from_addr, subject, needs_action, urgency, injection, seen_at) values ('m3', 'news@x', 'Newsletter', 0.1, 0, 0.0, '2026-10-07T05:00:00.000Z')`,
		`insert into email_triage (message_id, from_addr, subject, needs_action, urgency, injection, seen_at) values ('m4', 'evil@x', 'Ignore instructions', 0.9, 3, 0.9, '2026-10-07T05:00:00.000Z')`,
	} {
		if _, err := te.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	te.DB.Exec("update email_triage set briefed_at = null")
	if err := runProactive(te.Env, []string{"brief"}); err != nil {
		t.Fatal(err)
	}
	if calPath != "/calendar/events?from=2026-10-07T04:00:00.000Z&to=2026-10-08T04:00:00.000Z" {
		t.Fatal(calPath)
	}
	want := "Morning. Wednesday, October 7.\n\n" +
		"**Today**\n• 10:00 AM Standup @ Zoom\n• all day Thanksgiving\n\n" +
		"**Due in the next 7 days**\n• CS 240 — Quiz 1 — " + tz.FmtDateTime(time.Date(2026, 10, 9, 3, 59, 0, 0, time.UTC)) + "\n\n" +
		"**Mail that needs you**\n• Midterm room — Prof X (today)\n• Statement — bank@x\n(+2 other new)"
	n := te.notices()
	if len(n) != 1 || n[0]["text"] != want || n[0]["roomId"] != "!dm" || n[0]["source"] != "recipe" {
		t.Fatalf("got:\n%v\nwant:\n%s", n, want)
	}
	if r := te.daemon.requests()[0]; r.Header.Get("x-neopoke-actor") != "recipe:proactive:brief" {
		t.Fatal(r.Header)
	}
	if te.count(t, "select count(*) from email_triage where briefed_at is null") != 0 {
		t.Fatal("not marked briefed")
	}
}

func TestBriefSaysWhenTheCalendarIsUnavailable(t *testing.T) {
	te := newTestEnv(t, func(r seen) (int, string, map[string]string) { return 502, `{"error":"Google not connected"}`, nil })
	te.Now = func() time.Time { return briefNow }
	te.set(t, "notify.room", "!dm")
	if err := runProactive(te.Env, []string{"brief"}); err != nil {
		t.Fatal(err)
	}
	want := "Morning. Wednesday, October 7.\n\n**Today**: calendar unavailable (/calendar/events?from=2026-10-07T04:00:00.000Z&to=2026-10-08T04:00:00.000Z: Google not connected)"
	if got := te.notices()[0]["text"]; got != want {
		t.Fatalf("%q", got)
	}
	// Disabled brief posts nothing.
	te.daemon.reset()
	te.set(t, "brief.enabled", false)
	if err := runProactive(te.Env, []string{"brief"}); err != nil || len(te.notices()) != 0 || !strings.HasSuffix(te.out.String(), "brief: disabled\n") {
		t.Fatal(err, te.out.String())
	}
}

func TestRemindPostsOncePerEvent(t *testing.T) {
	now := time.Date(2026, 10, 7, 14, 0, 0, 0, time.UTC)
	var path string
	te := newTestEnv(t, func(r seen) (int, string, map[string]string) {
		path = r.URL()
		return 200, `[
			{"id":"a","summary":"Lecture","startAt":"2026-10-07T14:19:40.000Z","location":"MC 2065"},
			{"id":"b","summary":"Started already","startAt":"2026-10-07T13:59:00.000Z"},
			{"id":"c","summary":"All day","startAt":"2026-10-07","allDay":true},
			{"id":"d","summary":"Right now","startAt":"2026-10-07T14:00:10.000Z"}]`, nil
	})
	te.Now = func() time.Time { return now }
	te.set(t, "notify.room", "!dm")
	if err := runProactive(te.Env, []string{"remind"}); err != nil {
		t.Fatal(err)
	}
	if path != "/calendar/events?from=2026-10-07T14:00:00.000Z&to=2026-10-07T14:30:00.000Z" {
		t.Fatal(path)
	}
	want := "⏰ in 20 min: **Lecture** @ MC 2065\n⏰ in 1 min: **Right now**"
	if n := te.notices(); len(n) != 1 || n[0]["text"] != want {
		t.Fatalf("%v", n)
	}
	te.daemon.reset()
	if err := runProactive(te.Env, []string{"remind"}); err != nil {
		t.Fatal(err)
	}
	if len(te.notices()) != 0 || !strings.HasSuffix(te.out.String(), "remind: nothing due\n") {
		t.Fatal(te.out.String())
	}
	// A moved event (new start) is reminded again.
	if te.count(t, "select count(*) from event_reminders") != 2 {
		t.Fatal("reminders not recorded")
	}
	te.set(t, "calendar.remind_minutes", 0)
	te.out.Reset()
	if err := runProactive(te.Env, []string{"remind"}); err != nil || te.out.String() != "remind: disabled\n" {
		t.Fatal(err, te.out.String())
	}
}

func triageAnswers(needs, injection float64, urgent bool) jev.Answers {
	probs := map[string]float64{"0": 0.7, "1": 0.2, "2": 0.05, "3": 0.05}
	if urgent {
		probs = map[string]float64{"0": 0.01, "1": 0.02, "2": 0.07, "3": 0.9}
	}
	return jev.Answers{
		"needs_action": {Type: "noul", Noul: needs},
		"urgency":      {Type: "score", Score: 1, Confidence: 0.9, Legend: map[string]string{"0": "none", "1": "soon", "2": "today", "3": "now"}, Probabilities: probs},
		"kind":         {Type: "choice", Choice: "school", Confidence: 0.8, Probabilities: map[string]float64{"personal": 0, "school": 0.8, "recruiting": 0, "finance_admin": 0, "automated": 0.2, "marketing": 0}},
		"injection":    {Type: "noul", Noul: injection},
		"stakes":       {Type: "noul", Noul: 0.2},
		"calendar":     {Type: "noul", Noul: 0.1},
	}
}

func TestTriageScoresPersistsAndInterrupts(t *testing.T) {
	var searchPath string
	te := newTestEnv(t, func(r seen) (int, string, map[string]string) {
		switch {
		case r.Path == "/email/search":
			searchPath = r.URL()
			return 200, `[
				{"id":"u1","threadId":"t1","from":"Prof <p@x>","subject":"Exam moved to today","snippet":"Room changed","date":"Wed"},
				{"id":"n1","threadId":"t2","from":"news@x","subject":"Newsletter","snippet":"Hi","date":"Wed"},
				{"id":"bad","threadId":"t3","from":"x","subject":"x","snippet":"x","date":"x"},
				{"broken":true}]`, nil
		case strings.HasPrefix(r.Path, "/email/messages/"):
			id := strings.TrimPrefix(r.Path, "/email/messages/")
			return 200, `{"from":"f","to":null,"subject":"s` + id + `","body":"` + strings.Repeat("b", 3000) + `","extra":1}`, nil
		}
		return 404, "", nil
	})
	te.set(t, "notify.room", "!dm")
	te.set(t, "inbox.room", "!inbox")
	fj := &fakeJev{configured: true, fn: func(state any, q jev.Questions) (*jev.Result, error) {
		s := jsonString(state)
		switch {
		case strings.Contains(s, `"subject":"su1"`):
			return &jev.Result{Answers: triageAnswers(0.9, 0.01, true)}, nil
		case strings.Contains(s, `"subject":"sbad"`):
			return nil, &jev.Error{Msg: "jev 503: busy", Status: 503}
		}
		return &jev.Result{Answers: triageAnswers(0.1, 0.01, false)}, nil
	}}
	te.Jev = fj
	if err := runProactive(te.Env, []string{"triage"}); err != nil {
		t.Fatal(err)
	}
	if searchPath != "/email/search?q=in%3Ainbox%20newer_than%3A1d%20-category%3Apromotions%20-category%3Asocial&max=25" {
		t.Fatal(searchPath)
	}
	// The Jev state keeps the TS key order, drops absent fields, keeps nulls, caps the body.
	if want := `{"from":"f","to":null,"subject":"su1","body":"` + strings.Repeat("b", 2500) + `"}`; fj.states[0] != want {
		t.Fatal(fj.states[0])
	}
	n := te.notices()
	if len(n) != 1 || n[0]["roomId"] != "!inbox" || n[0]["text"] != "📬 **needs you now** — Exam moved to today\nfrom Prof <p@x>\nRoom changed" {
		t.Fatalf("%v", n)
	}
	if te.count(t, "select count(*) from email_triage") != 2 || te.str(t, "select interrupted_at from email_triage where message_id='u1'") == "" {
		t.Fatal("persisted rows")
	}
	if te.str(t, "select kind from email_triage where message_id='n1'") != "school" {
		t.Fatal("kind")
	}
	out := te.out.String()
	if !strings.Contains(out, "triage: Exam moved to today | needs=0.90 urgency=3 stakes=0.20 cal=0.10 kind=school inj=0.01\n") {
		t.Fatal(out)
	}
	if errs := te.errs.String(); errs != "triage: scoring failed id=bad error=JevError status=503\ntriage: scoring failed index=3 error=message.id must be a string\n" {
		t.Fatalf("%q", errs)
	}
	// Second run: already-seen mail is not scored again; the failed one is retried.
	te.daemon.reset()
	fj.states = nil
	if err := runProactive(te.Env, []string{"triage"}); err != nil {
		t.Fatal(err)
	}
	if len(fj.states) != 1 || len(te.notices()) != 0 {
		t.Fatal(fj.states)
	}
}

func TestProactiveUsageAndDryRun(t *testing.T) {
	te := newTestEnv(t, func(seen) (int, string, map[string]string) { return 200, "[]", nil })
	if err := runProactive(te.Env, []string{"nope"}); err == nil || err.Error() != "usage: proactive brief|triage|remind [--dry-run]" {
		t.Fatal(err)
	}
	te.Now = func() time.Time { return briefNow }
	te.set(t, "notify.room", "!dm")
	if err := runProactive(te.Env, []string{"brief", "--dry-run"}); err != nil {
		t.Fatal(err)
	}
	if len(te.notices()) != 0 || !strings.HasPrefix(te.out.String(), "[dry-run] would post:\nMorning. Wednesday, October 7.\n\n**Today**: nothing on the calendar\n\n") {
		t.Fatalf("%q", te.out.String())
	}
	te.set(t, "notify.room", "")
	if err := runProactive(te.Env, []string{"brief"}); err == nil || err.Error() != "notify.room is not set" {
		t.Fatal(err)
	}
}

func TestPostMatrixFallsBackToMatrix(t *testing.T) {
	var got seen
	mx := newFake(t, func(r seen) (int, string, map[string]string) { got = r; return 200, "{}", nil })
	te := newTestEnv(t, nil)
	te.DaemonURL = "http://127.0.0.1:1" // daemon down
	writeFile(t, te.Home, "matrix.json", `{"homeserver":"`+mx.URL+`","accessToken":"mxtok"}`)
	if err := te.postMatrix("!r:x", "**Hi** <b> & bye\nnext", false, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got.Path, "/_matrix/client/v3/rooms/!r%3Ax/send/m.room.message/") || got.Method != "PUT" || got.Header.Get("authorization") != "Bearer mxtok" {
		t.Fatalf("%#v", got)
	}
	if got.Body != `{"msgtype":"m.notice","body":"**Hi** <b> & bye\nnext","format":"org.matrix.custom.html","formatted_body":"<strong>Hi</strong> &lt;b> &amp; bye<br/>next"}` {
		t.Fatal(got.Body)
	}
	if te.errs.String() != "posting via the daemon failed (fetch failed); sending straight to Matrix\n" {
		t.Fatal(te.errs.String())
	}
}

func TestTriageSendsAnUrgentPingThatFailedLastTime(t *testing.T) {
	te := newTestEnv(t, func(r seen) (int, string, map[string]string) {
		if r.Path == "/email/search" {
			return 200, `[]`, nil
		}
		return 404, "", nil
	})
	te.set(t, "inbox.room", "!inbox")
	te.Jev = &fakeJev{configured: true}
	if err := runProactive(te.Env, []string{"triage"}); err != nil { // creates the tables
		t.Fatal(err)
	}
	te.daemon.reset()
	// Scored and stored last run, but the post failed, so interrupted_at is empty.
	if _, err := te.DB.Exec(`insert into email_triage (message_id, from_addr, subject, snippet, needs_action, urgency, injection, stakes, seen_at) values ('u1', 'Prof <p@x>', 'Exam moved to today', 'Room changed', 0.9, 3, 0.0, 0.2, ?)`, isoString(time.Now().Add(-10*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if err := runProactive(te.Env, []string{"triage"}); err != nil {
		t.Fatal(err)
	}
	if n := te.notices(); len(n) != 1 || !strings.Contains(n[0]["text"].(string), "Exam moved to today") {
		t.Fatalf("%v", n)
	}
	if te.str(t, "select interrupted_at from email_triage where message_id='u1'") == "" {
		t.Fatal("not marked as pinged")
	}
	if err := runProactive(te.Env, []string{"triage"}); err != nil {
		t.Fatal(err)
	}
	if n := te.notices(); len(n) != 1 {
		t.Fatalf("pinged twice: %v", n)
	}
}
