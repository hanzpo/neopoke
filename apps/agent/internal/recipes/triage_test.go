package recipes

import (
	"errors"
	"math"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
)

func validAnswers() map[string]any {
	return map[string]any{
		"needs_action": map[string]any{"type": "noul", "noul": 0.8},
		"urgency": map[string]any{
			"type":          "score",
			"score":         2.8,
			"legend":        map[string]any{"0": "none", "1": "soon", "2": "today", "3": "now"},
			"probabilities": map[string]any{"0": 0.01, "1": 0.02, "2": 0.07, "3": 0.9},
			"confidence":    0.9,
		},
		"kind": map[string]any{
			"type":          "choice",
			"choice":        "finance_admin",
			"probabilities": map[string]any{"personal": 0.0, "school": 0.0, "recruiting": 0.0, "finance_admin": 0.9, "automated": 0.1, "marketing": 0.0},
			"confidence":    0.9,
		},
		"injection": map[string]any{"type": "noul", "noul": 0.05},
		"stakes":    map[string]any{"type": "noul", "noul": 0.6},
		"calendar":  map[string]any{"type": "noul", "noul": 0.1},
	}
}

func message(id string, subjectSnippet ...string) map[string]any {
	subject, snippet := "subject", "snippet"
	if len(subjectSnippet) > 0 {
		subject = subjectSnippet[0]
	}
	if len(subjectSnippet) > 1 {
		snippet = subjectSnippet[1]
	}
	return map[string]any{"id": id, "threadId": "thread-" + id, "from": "sender@example.test", "subject": subject, "snippet": snippet, "date": "2026-09-24"}
}

func sub(m map[string]any, k string) map[string]any { return m[k].(map[string]any) }

func TestValidatesCompleteTriageAnswers(t *testing.T) {
	got, err := ValidateTriageAnswers(validAnswers())
	if err != nil {
		t.Fatal(err)
	}
	if got != (TriageScore{Needs: 0.8, Urgency: 3, Kind: "finance_admin", Injection: 0.05, Stakes: 0.6, Calendar: 0.1}) {
		t.Fatalf("%#v", got)
	}
}

func TestRejectsMalformedTriageAnswers(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(a map[string]any)
	}{
		{"missing answer", func(a map[string]any) { delete(a, "needs_action") }},
		{"undefined value", func(a map[string]any) { sub(a, "needs_action")["noul"] = nil }},
		{"null answer", func(a map[string]any) { a["injection"] = nil }},
		{"wrong type", func(a map[string]any) { sub(a, "kind")["choice"] = 12.0 }},
		{"non-finite", func(a map[string]any) { sub(a, "urgency")["confidence"] = math.NaN() }},
		{"incomplete probabilities", func(a map[string]any) { delete(sub(sub(a, "kind"), "probabilities"), "marketing") }},
		{"incomplete legend", func(a map[string]any) { delete(sub(sub(a, "urgency"), "legend"), "3") }},
	}
	for _, c := range cases {
		a := validAnswers()
		c.mutate(a)
		_, err := ValidateTriageAnswers(a)
		var ve *TriageValidationError
		if !errors.As(err, &ve) {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

func scoreOf(v any) (TriageScore, error) { return ValidateTriageAnswers(v) }

func TestMalformedJevResponseNotPersisted(t *testing.T) {
	var persisted, failures []string
	bad := validAnswers()
	bad["needs_action"] = map[string]any{"type": "noul", "noul": nil}
	scores := map[string]any{"bad": bad, "later": validAnswers()}
	urgent := ProcessTriageMessages([]any{message("bad"), message("later")}, TriageMessageDeps{
		IsSeen:          func(string) bool { return false },
		Score:           func(m InboxMessage) (TriageScore, error) { return scoreOf(scores[m.ID]) },
		Persist:         func(m InboxMessage, _ TriageScore) error { persisted = append(persisted, m.ID); return nil },
		UrgentInterrupt: true,
		LogSuccess:      func(InboxMessage, TriageScore) {},
		LogFailure:      func(ref, diag string) { failures = append(failures, ref+" "+diag) },
	})
	if !reflect.DeepEqual(persisted, []string{"later"}) {
		t.Fatalf("failed scoring must remain unseen and retryable: %v", persisted)
	}
	if !reflect.DeepEqual(urgent, []string{"later"}) {
		t.Fatalf("valid urgent messages still trigger the alert path: %v", urgent)
	}
	if len(failures) != 1 || !regexp.MustCompile(`^id=bad answers\.needs_action\.noul`).MatchString(failures[0]) {
		t.Fatal(failures)
	}
}

func allValid(InboxMessage) (TriageScore, error) { return scoreOf(validAnswers()) }

func runAll(msgs []any) []string {
	return ProcessTriageMessages(msgs, TriageMessageDeps{
		IsSeen:          func(string) bool { return false },
		Score:           allValid,
		Persist:         func(InboxMessage, TriageScore) error { return nil },
		UrgentInterrupt: true,
		LogSuccess:      func(InboxMessage, TriageScore) {},
		LogFailure:      func(string, string) {},
	})
}

func inbox(m map[string]any) InboxMessage {
	v, _ := ValidateInboxMessage(m)
	return v
}

func TestRoutineNewLoginNoticesDoNotInterrupt(t *testing.T) {
	routine := []any{
		message("steam", "Steam account: Access from new computer", "If this wasn't you, change your password."),
		message("nvidia", "New login to your NVIDIA account", "Your account just logged in using a Mac device we haven't seen before."),
		message("verify", "Verify this login", "Authenticate this login from a new IP address."),
	}
	for _, m := range routine {
		if !IsRoutineNewLoginNotice(inbox(m.(map[string]any))) {
			t.Errorf("%s not routine", m.(map[string]any)["id"])
		}
	}
	if got := runAll(routine); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestCompromiseAndAccountChangesStillAlert(t *testing.T) {
	alertable := []any{
		message("unauthorized", "New device login", "Unauthorized activity was detected on your account."),
		message("password", "New device login", "Your password has been changed."),
		message("recovery", "Security notice", "Changed your recovery email."),
		message("otp", "Your verification code", "Use 123456 to finish signing in."),
	}
	var ids []string
	for _, m := range alertable {
		if IsRoutineNewLoginNotice(inbox(m.(map[string]any))) {
			t.Errorf("%s routine", m.(map[string]any)["id"])
		}
		ids = append(ids, m.(map[string]any)["id"].(string))
	}
	if got := runAll(alertable); !reflect.DeepEqual(got, ids) {
		t.Fatal(got)
	}
}

func TestProcessingIsolatesFailures(t *testing.T) {
	var persisted, attempted []string
	ProcessTriageMessages([]any{message("fetch-fails"), map[string]any{"id": "broken"}, message("persist-fails"), message("final")}, TriageMessageDeps{
		IsSeen: func(string) bool { return false },
		Score: func(m InboxMessage) (TriageScore, error) {
			attempted = append(attempted, m.ID)
			if m.ID == "fetch-fails" {
				return TriageScore{}, errors.New("email body must not appear in logs")
			}
			return scoreOf(validAnswers())
		},
		Persist: func(m InboxMessage, _ TriageScore) error {
			if m.ID == "persist-fails" {
				return errors.New("database details must not appear")
			}
			persisted = append(persisted, m.ID)
			return nil
		},
		LogSuccess: func(InboxMessage, TriageScore) {},
		LogFailure: func(string, string) {},
	})
	if !reflect.DeepEqual(attempted, []string{"fetch-fails", "persist-fails", "final"}) {
		t.Fatal(attempted)
	}
	if !reflect.DeepEqual(persisted, []string{"final"}) {
		t.Fatal(persisted)
	}
}

func TestDiagnosticsBounded(t *testing.T) {
	d := TriageDiagnostic(errors.New("secret message body " + strings.Repeat("x", 500)))
	if d != "Error" {
		t.Fatal(d)
	}
	if got := TriageDiagnostic(&jev.Error{Msg: "response body", Status: 503}); got != "JevError status=503" {
		t.Fatal(got)
	}
	if got := TriageDiagnostic(&jev.Error{Msg: "network"}); got != "JevError" {
		t.Fatal(got)
	}
	long := &TriageValidationError{strings.Repeat("y", 300)}
	if got := TriageDiagnostic(long); len(got) != 180 {
		t.Fatal(len(got))
	}
}

func TestAnswersJSONRoundTripsTypedAnswers(t *testing.T) {
	typed := jev.Answers{
		"needs_action": {Type: "noul", Noul: 0.8},
		"urgency":      {Type: "score", Score: 2.8, Confidence: 0.9, Legend: map[string]string{"0": "none", "1": "soon", "2": "today", "3": "now"}, Probabilities: map[string]float64{"0": 0.01, "1": 0.02, "2": 0.07, "3": 0.9}},
		"kind":         {Type: "choice", Choice: "school", Confidence: 0.7, Probabilities: map[string]float64{"personal": 0, "school": 0.7, "recruiting": 0, "finance_admin": 0, "automated": 0.3, "marketing": 0}},
		"injection":    {Type: "noul", Noul: 0},
		"stakes":       {Type: "noul", Noul: 0.5},
		"calendar":     {Type: "noul", Noul: 0.7},
	}
	a, err := answersJSON(typed)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ValidateTriageAnswers(a)
	if err != nil || got != (TriageScore{Needs: 0.8, Urgency: 3, Kind: "school", Stakes: 0.5, Calendar: 0.7}) {
		t.Fatalf("%#v %v", got, err)
	}
	typed["needs_action"] = jev.Answer{Type: "noul", Noul: math.NaN()}
	if _, err := answersJSON(typed); err == nil {
		t.Fatal("NaN accepted")
	}
}

func TestShouldInterruptOnCostlyMailNotJustUrgent(t *testing.T) {
	m := func(subject string) InboxMessage { return InboxMessage{ID: "m", Subject: subject, Snippet: "s"} }
	cases := []struct {
		name string
		msg  InboxMessage
		s    TriageScore
		want bool
	}{
		// What Oct 12 missed: an OA invite gives days, so urgency was only "soon".
		{"online assessment", m("Decagon Engineering Intern - Online Assessment"), TriageScore{Needs: 0.9, Urgency: 1, Kind: "recruiting", Stakes: 0.9}, true},
		{"verification code", m("Your Rockstar Games verification code"), TriageScore{Needs: 0.84, Urgency: 3, Kind: "automated", Stakes: 0.2}, true},
		{"rejection", m("Thank you for applying to Meta"), TriageScore{Needs: 0.06, Urgency: 0, Kind: "recruiting", Stakes: 0.1}, false},
		{"job alert", m("Decision Engineering roles @ Fluidstack"), TriageScore{Needs: 0.68, Urgency: 1, Kind: "recruiting", Stakes: 0.3}, false},
		{"costly but nothing to do", m("Your offer letter is attached"), TriageScore{Needs: 0.4, Urgency: 1, Stakes: 0.9}, false},
		{"injection", m("Online assessment"), TriageScore{Needs: 0.9, Urgency: 1, Stakes: 0.9, Injection: 0.8}, false},
		{"routine new login", m("Your Steam account: Access from new computer"), TriageScore{Needs: 0.8, Urgency: 3, Stakes: 0.8}, false},
	}
	for _, c := range cases {
		if got := ShouldInterrupt(c.msg, c.s); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
