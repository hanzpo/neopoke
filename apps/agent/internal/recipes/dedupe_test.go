package recipes

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/calmerge"
)

const dedupeCalendar = `[
  {"id":"a5old","summary":"CS 241: Assignment 5 due","startAt":"2026-11-07T20:00:00.000Z","endAt":"2026-11-07T22:00:00.000Z","description":"CS 241 Assignment 5: due November 7 at 5:00pm","neoKey":null,"neo":false,"updated":"u1"},
  {"id":"a5blk","summary":"CS 241: Assignment 5 due","startAt":"2026-11-09T19:00:00.000Z","endAt":"2026-11-09T22:00:00.000Z","neoKey":null,"neo":false,"updated":"u2"},
  {"id":"a5site","summary":"CS 241: Assignment 5 due","startAt":"2026-11-09T22:00:00.000Z","endAt":"2026-11-09T22:15:00.000Z","neoKey":"deadline:CS 241:site:a5","neo":true,"updated":"u3"},
  {"id":"m1","summary":"STAT 231 Assignment #1 due","startAt":"2026-11-02T03:59:00.000Z","endAt":"2026-11-02T04:14:00.000Z","neoKey":"mail:x1:0","neo":true,"updated":"u4"},
  {"id":"m2","summary":"STAT 231 Assignment #1 due","startAt":"2026-11-02T04:59:00.000Z","endAt":"2026-11-02T05:14:00.000Z","neoKey":"mail:x2:0","neo":true,"updated":"u5"},
  {"id":"cc","summary":"Pay Credit Card","startAt":"2026-11-08T05:00:00.000Z","endAt":"2026-11-09T05:00:00.000Z","allDay":true,"recurring":true,"updated":"u6"},
  {"id":"cv1","summary":"TCS CodeVita Season 14 registration deadline","startAt":"2026-11-12T05:00:00.000Z","endAt":"2026-11-13T05:00:00.000Z","allDay":true,"neo":true,"neoKey":"mail:cv:0","updated":"u7"},
  {"id":"cv2","summary":"TCS CodeVita Season 14 Round 1 (online)","startAt":"2026-11-15T05:00:00.000Z","endAt":"2026-11-16T05:00:00.000Z","allDay":true,"neo":true,"neoKey":"mail:cv:1","updated":"u8"}
]`

func TestDedupeAsksAboutOthersEntriesAndMergesNeosOwn(t *testing.T) {
	var proposed []calmerge.Plan
	te := newTestEnv(t, func(r seen) (int, string, map[string]string) {
		switch {
		case r.Path == "/calendar/events" && r.Method == "GET":
			return 200, dedupeCalendar, nil
		case r.Path == "/calendar/merges" && r.Method == "POST":
			var p calmerge.Plan
			json.Unmarshal([]byte(r.Body), &p)
			proposed = append(proposed, p)
			status := calmerge.Pending
			if p.Auto() {
				status = calmerge.Applied
			}
			b, _ := json.Marshal(calmerge.Merge{ID: int64(len(proposed)), Status: status, Plan: p})
			return 201, string(b), nil
		case r.Path == "/email/messages/x2":
			return 200, `{"from":"Christian","subject":"Assignment #1","date":"Sep 22","body":"Assignment #1 is due on Sunday, November 1 at 11:59 PM on Crowdmark."}`, nil
		case strings.HasPrefix(r.Path, "/email/messages/"):
			return 200, `{"from":"x","subject":"x","body":"nothing about times"}`, nil
		}
		return 404, "", nil
	})
	te.Now = func() time.Time { return time.Date(2026, 10, 27, 16, 0, 0, 0, time.UTC) }
	te.set(t, "notify.room", "!neo")
	if _, err := te.DB.Exec(DeadlinesDDL); err != nil {
		t.Fatal(err)
	}
	if _, err := te.DB.Exec(`insert into deadlines (course, ou, kind, key, title, due) values ('CS 241', 0, 'site', 'a5', 'Assignment 5', '2026-11-09T22:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	var judged, verified []string
	text := newFake(t, func(r seen) (int, string, map[string]string) {
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		json.Unmarshal([]byte(r.Body), &req)
		user := req.Messages[1].Content
		answer := `{"clusters":[]}`
		switch {
		case strings.HasPrefix(req.Messages[0].Content, "You check a proposed merge"):
			verified = append(verified, user)
			answer = `{"same":true}`
		case strings.Contains(user, "id a5old"):
			judged = append(judged, user)
			answer = `{"clusters":[{"ids":["a5old","a5blk","a5site"],"confidence":0.95,"reason":"same assignment, the Nov 7 entry is out of date","kind":"deadline","summary":"CS 241: Assignment 5 due",
				"claims":{"a5old":"2026-11-07T22:00:00.000Z","a5blk":"2026-11-09T22:00:00.000Z","a5site":"2026-11-09T22:00:00.000Z"},
				"time":"2026-11-09T22:00:00.000Z","time_from":"S1","quote":"due Monday, November 9, 2026, 5:00 PM","keep":"a5site"}]}`
		case strings.Contains(user, "id m1"):
			judged = append(judged, user)
			answer = `{"clusters":[{"ids":["m1","m2"],"confidence":0.9,"reason":"two emails, one assignment","kind":"deadline","summary":"STAT 231 Assignment #1 due",
				"claims":{"m1":"2026-11-02T03:59:00.000Z","m2":"2026-11-02T04:59:00.000Z"},"time":"2026-11-02T04:59:00.000Z","time_from":"S2","quote":"due on Sunday, November 1 at 11:59 PM","keep":"m1"}]}`
		case strings.Contains(user, "id cv1"):
			judged = append(judged, user)
			answer = `{"clusters":[{"ids":["cv1","cv2"],"confidence":0.4,"reason":"both CodeVita","kind":"deadline","claims":{"cv1":"2026-11-12T05:00:00.000Z","cv2":"2026-11-15T05:00:00.000Z"},"time":"2026-11-12T05:00:00.000Z","time_from":"cv1","keep":"cv1"}]}`
		}
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answer}}}})
		return 200, string(b), nil
	})
	te.TextURL = text.URL + "/v1"

	if err := runProactive(te.Env, []string{"dedupe"}); err != nil {
		t.Fatal(err, te.errs.String())
	}
	if len(judged) != 3 || len(verified) != 2 {
		t.Fatalf("judged %d, verified %d\n%s\n%s", len(judged), len(verified), te.out.String(), te.errs.String())
	}
	if strings.Contains(strings.Join(judged, ""), "Pay Credit Card") {
		t.Fatal("a recurring entry reached the model")
	}
	if !strings.Contains(judged[0]+judged[1]+judged[2], "S1 (the course website): the course website lists CS 241: Assignment 5, due Monday, November 9, 2026, 5:00 PM") {
		t.Fatal(judged)
	}
	if len(proposed) != 2 {
		t.Fatal(proposed)
	}
	n := te.notices()
	if len(n) != 1 || n[0]["roomId"] != "!neo" {
		t.Fatal(n)
	}
	want := strings.Join([]string{
		"These calendar entries look like duplicates. Want me to merge them? Tell me which.",
		"1. CS 241: Assignment 5 due, Mon, Nov 9, 5:00 PM (merge 1)",
		`   removes "CS 241: Assignment 5 due", Sat, Nov 7, 3:00 PM`,
		`   removes "CS 241: Assignment 5 due", Mon, Nov 9, 2:00 PM`,
		`   keeps "CS 241: Assignment 5 due", Mon, Nov 9, 5:00 PM`,
		"   why: same assignment, the Nov 7 entry is out of date",
		"",
		"Merged neo's own duplicate calendar entries:",
		"• STAT 231 Assignment #1 due, Sun, Nov 1, 11:59 PM (2 entries, merge 2)",
	}, "\n")
	if n[0]["text"] != want {
		t.Fatalf("%s\nwant\n%s", n[0]["text"], want)
	}

	// Nothing changed: the model is not asked again.
	if err := runProactive(te.Env, []string{"dedupe"}); err != nil {
		t.Fatal(err)
	}
	if len(judged) != 3 || len(te.notices()) != 1 {
		t.Fatal(len(judged), te.notices())
	}
}

func TestDedupeIsOffWhenTheSettingIs(t *testing.T) {
	te := newTestEnv(t, func(r seen) (int, string, map[string]string) { return 500, "", nil })
	te.set(t, "calendar.dedupe", false)
	if err := runProactive(te.Env, []string{"dedupe"}); err != nil || len(te.daemon.requests()) != 0 {
		t.Fatal(err)
	}
}
