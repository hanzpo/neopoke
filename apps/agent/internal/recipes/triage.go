package recipes

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/hanzpo/neopoke/apps/agent/internal/jev"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
)

// TriageKinds are the kind options Jev chooses between.
var TriageKinds = []string{"personal", "school", "recruiting", "finance_admin", "automated", "marketing"}

// InboxMessage is one row of the daemon's mail search.
type InboxMessage struct {
	ID       string
	ThreadID string
	From     string
	Subject  string
	Snippet  string
	Date     string
}

// TriageScore is a validated Jev verdict on one message.
type TriageScore struct {
	Needs     float64
	Urgency   int
	Kind      string
	Injection float64
	// Stakes is how much missing it would cost Hanz (an assessment, an offer, a grade).
	Stakes float64
	// Calendar is whether it sets a date he should have on his calendar.
	Calendar float64
}

// TriageValidationError is a Jev response or message that failed validation.
type TriageValidationError struct{ Msg string }

func (e *TriageValidationError) Error() string { return e.Msg }

func vErr(format string, a ...any) error { return &TriageValidationError{fmt.Sprintf(format, a...)} }

func record(value any, field string) (map[string]any, error) {
	m, ok := value.(map[string]any)
	if !ok || m == nil {
		return nil, vErr("%s must be an object", field)
	}
	return m, nil
}

func number(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	}
	return 0, false
}

func finite(value any, field string, lo, hi float64) (float64, error) {
	n, ok := number(value)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < lo || n > hi {
		return 0, vErr("%s must be a finite number from %g to %g", field, lo, hi)
	}
	return n, nil
}

func probabilityRecord(value any, field string) (map[string]float64, error) {
	source, err := record(value, field)
	if err != nil {
		return nil, err
	}
	if len(source) == 0 {
		return nil, vErr("%s must not be empty", field)
	}
	result := map[string]float64{}
	for key, p := range source {
		if key == "" {
			return nil, vErr("%s contains an empty key", field)
		}
		n, ok := number(p)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 1 {
			return nil, vErr("%s contains an invalid probability", field)
		}
		result[key] = n
	}
	return result, nil
}

func requireType(answer map[string]any, expected, field string) error {
	if t, _ := answer["type"].(string); t != expected {
		return vErr("%s.type must be %s", field, expected)
	}
	return nil
}

// ValidateTriageAnswers validates the untrusted Jev response completely before any
// value is formatted or persisted. value is decoded JSON (see answersJSON).
func ValidateTriageAnswers(value any) (TriageScore, error) {
	var zero TriageScore
	answers, err := record(value, "answers")
	if err != nil {
		return zero, err
	}

	needs, err := record(answers["needs_action"], "answers.needs_action")
	if err != nil {
		return zero, err
	}
	if err := requireType(needs, "noul", "answers.needs_action"); err != nil {
		return zero, err
	}
	needsValue, err := finite(needs["noul"], "answers.needs_action.noul", 0, 1)
	if err != nil {
		return zero, err
	}

	urgency, err := record(answers["urgency"], "answers.urgency")
	if err != nil {
		return zero, err
	}
	if err := requireType(urgency, "score", "answers.urgency"); err != nil {
		return zero, err
	}
	if _, err := finite(urgency["score"], "answers.urgency.score", 0, 3); err != nil {
		return zero, err
	}
	if _, err := finite(urgency["confidence"], "answers.urgency.confidence", 0, 1); err != nil {
		return zero, err
	}
	legend, err := record(urgency["legend"], "answers.urgency.legend")
	if err != nil {
		return zero, err
	}
	probabilities, err := probabilityRecord(urgency["probabilities"], "answers.urgency.probabilities")
	if err != nil {
		return zero, err
	}
	levels := []string{"0", "1", "2", "3"}
	if len(probabilities) != len(levels) {
		return zero, vErr("answers.urgency.probabilities must contain levels 0 through 3")
	}
	for _, l := range levels {
		if _, ok := probabilities[l]; !ok {
			return zero, vErr("answers.urgency.probabilities must contain levels 0 through 3")
		}
	}
	if len(legend) != len(levels) {
		return zero, vErr("answers.urgency.legend must contain levels 0 through 3")
	}
	for _, l := range levels {
		if s, ok := legend[l].(string); !ok || s == "" {
			return zero, vErr("answers.urgency.legend.%s must be a non-empty string", l)
		}
	}
	best := levels[0]
	for _, l := range levels[1:] {
		if !(probabilities[best] >= probabilities[l]) {
			best = l
		}
	}
	urgencyValue := int(best[0] - '0')

	kind, err := record(answers["kind"], "answers.kind")
	if err != nil {
		return zero, err
	}
	if err := requireType(kind, "choice", "answers.kind"); err != nil {
		return zero, err
	}
	if _, err := finite(kind["confidence"], "answers.kind.confidence", 0, 1); err != nil {
		return zero, err
	}
	kindProbabilities, err := probabilityRecord(kind["probabilities"], "answers.kind.probabilities")
	if err != nil {
		return zero, err
	}
	for _, option := range TriageKinds {
		if _, ok := kindProbabilities[option]; !ok {
			return zero, vErr("answers.kind.probabilities.%s is required", option)
		}
	}
	if len(kindProbabilities) != len(TriageKinds) {
		return zero, vErr("answers.kind.probabilities contains an unknown option")
	}
	choice, ok := kind["choice"].(string)
	known := false
	for _, k := range TriageKinds {
		known = known || k == choice
	}
	if !ok || !known {
		return zero, vErr("answers.kind.choice is invalid")
	}

	injection, err := record(answers["injection"], "answers.injection")
	if err != nil {
		return zero, err
	}
	if err := requireType(injection, "noul", "answers.injection"); err != nil {
		return zero, err
	}
	injectionValue, err := finite(injection["noul"], "answers.injection.noul", 0, 1)
	if err != nil {
		return zero, err
	}

	stakes, err := record(answers["stakes"], "answers.stakes")
	if err != nil {
		return zero, err
	}
	if err := requireType(stakes, "noul", "answers.stakes"); err != nil {
		return zero, err
	}
	stakesValue, err := finite(stakes["noul"], "answers.stakes.noul", 0, 1)
	if err != nil {
		return zero, err
	}

	calendar, err := record(answers["calendar"], "answers.calendar")
	if err != nil {
		return zero, err
	}
	if err := requireType(calendar, "noul", "answers.calendar"); err != nil {
		return zero, err
	}
	calendarValue, err := finite(calendar["noul"], "answers.calendar.noul", 0, 1)
	if err != nil {
		return zero, err
	}

	return TriageScore{Needs: needsValue, Urgency: urgencyValue, Kind: choice, Injection: injectionValue, Stakes: stakesValue, Calendar: calendarValue}, nil
}

// answersJSON turns typed Jev answers back into the untyped shape ValidateTriageAnswers
// checks (the TS validated the raw response). A value JSON cannot carry (NaN) fails.
func answersJSON(a jev.Answers) (any, error) {
	m := map[string]any{}
	for k, v := range a {
		b, err := v.MarshalJSON()
		if err != nil {
			return nil, vErr("answers.%s is not serializable", k)
		}
		var x any
		if err := json.Unmarshal(b, &x); err != nil {
			return nil, vErr("answers.%s is not serializable", k)
		}
		m[k] = x
	}
	return m, nil
}

func stringField(source map[string]any, field string) (string, error) {
	s, ok := source[field].(string)
	if !ok {
		return "", vErr("message.%s must be a string", field)
	}
	return s, nil
}

// ValidateInboxMessage checks one decoded row of the mail search.
func ValidateInboxMessage(value any) (InboxMessage, error) {
	var m InboxMessage
	source, err := record(value, "message")
	if err != nil {
		return m, err
	}
	for _, f := range []struct {
		name string
		dst  *string
	}{{"id", &m.ID}, {"threadId", &m.ThreadID}, {"from", &m.From}, {"subject", &m.Subject}, {"snippet", &m.Snippet}, {"date", &m.Date}} {
		if *f.dst, err = stringField(source, f.name); err != nil {
			return InboxMessage{}, err
		}
	}
	if m.ID == "" {
		return InboxMessage{}, vErr("message.id must not be empty")
	}
	return m, nil
}

var errorNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*Error$`)

// NamedError lets an error give the JS-style name a diagnostic may show.
type NamedError interface{ ErrorName() string }

// TriageDiagnostic is a content-free, bounded diagnostic suitable for scheduler history.
func TriageDiagnostic(err error) string {
	var ve *TriageValidationError
	if errors.As(err, &ve) {
		return tasks.SliceUTF16(ve.Msg, 180)
	}
	if err == nil {
		return "Error"
	}
	name, status := "Error", ""
	var je *jev.Error
	var ne NamedError
	switch {
	case errors.As(err, &je):
		name = "JevError"
		if je.Status != 0 {
			status = fmt.Sprintf(" status=%d", je.Status)
		}
	case errors.As(err, &ne) && errorNameRe.MatchString(ne.ErrorName()):
		name = ne.ErrorName()
	}
	return tasks.SliceUTF16(name+status, 180)
}

// TriageMessageDeps are the effects processTriageMessages needs.
type TriageMessageDeps struct {
	IsSeen          func(id string) bool
	Score           func(m InboxMessage) (TriageScore, error)
	Persist         func(m InboxMessage, s TriageScore) error
	UrgentInterrupt bool
	LogSuccess      func(m InboxMessage, s TriageScore)
	LogFailure      func(messageRef, diagnostic string)
}

const accountThing = `(?:password|email(?: address)?|recovery (?:email|phone|method)|security (?:info|settings?|questions?)|two[- ](?:factor|step) (?:authentication|verification)|2fa|mfa)`
const newThing = `(?:new|unrecognized|unrecognised|unknown) (?:computer|device|browser|location|address|ip address)`
const loginWord = `(?:login|log-in|logged in|sign-in|signed in|access|authentication|verification)`

var accountChange = []*regexp.Regexp{
	regexp.MustCompile(`\b` + accountThing + `\b.{0,40}\b(?:(?:was|were|has been|have been) )?(?:changed|updated|removed|disabled|turned off)\b`),
	regexp.MustCompile(`\b(?:changed|updated|removed|disabled|turned off)\b.{0,40}\b(?:your )?` + accountThing + `\b`),
	regexp.MustCompile(`\b(?:password|credentials?) (?:was|were|has been|have been) reset\b`),
}

var explicitCompromise = []*regexp.Regexp{
	regexp.MustCompile(`\b(?:unauthori[sz]ed|fraudulent) (?:access|activity|login|log-in|sign-in|transaction)\b`),
	regexp.MustCompile(`\b(?:account|password|credentials?) (?:is |was |may be |has been )?(?:compromised|hacked|stolen)\b`),
	regexp.MustCompile(`\b(?:suspicious|malicious) activity (?:was |has been )?(?:detected|found|confirmed)\b`),
	regexp.MustCompile(`\b(?:login|log-in|sign-in|access) (?:was |has been )?(?:blocked|denied) (?:because|due to|for)\b.{0,30}\b(?:suspicious|malicious|unauthori[sz]ed)\b`),
}

var routineNewLogin = []*regexp.Regexp{
	regexp.MustCompile(`\baccess from (?:a )?` + newThing + `\b`),
	regexp.MustCompile(`\b` + newThing + `\b.{0,50}\b` + loginWord + `\b`),
	regexp.MustCompile(`\b` + loginWord + `\b.{0,50}\b(?:from|on|using) (?:a )?` + newThing + `\b`),
	regexp.MustCompile(`\b(?:authenticate|verify|confirm|approve)\b.{0,40}\b(?:login|log-in|sign-in)\b.{0,40}\b` + newThing + `\b`),
	regexp.MustCompile(`\bdevice (?:we|you) (?:have not|haven't|do not|don't) (?:seen|used|recognized|recognised)\b`),
}

func anyMatch(res []*regexp.Regexp, s string) bool {
	for _, r := range res {
		if r.MatchString(s) {
			return true
		}
	}
	return false
}

// IsRoutineNewLoginNotice suppresses only routine new-login notices, never explicit
// compromise or account-change reports.
func IsRoutineNewLoginNotice(m InboxMessage) bool {
	text := collapse(strings.ToLower(m.Subject + "\n" + m.Snippet))
	if anyMatch(accountChange, text) || anyMatch(explicitCompromise, text) {
		return false
	}
	return anyMatch(routineNewLogin, text)
}

// ShouldInterrupt is whether Hanz hears about a message now rather than in the morning
// brief: it is due within hours, or it is costly to miss (an assessment invite with a
// week to go) and asks something of him. Never a suspected injection, never a routine
// new-login notice.
func ShouldInterrupt(m InboxMessage, s TriageScore) bool {
	if s.Injection >= 0.5 || IsRoutineNewLoginNotice(m) {
		return false
	}
	urgent := s.Urgency >= 3 && s.Needs >= 0.5
	costly := s.Stakes >= 0.7 && s.Needs >= 0.6
	return urgent || costly
}

// ProcessTriageMessages handles each message independently so a bad response remains
// retryable and cannot abort the batch. Returns the ids to interrupt Hanz about.
func ProcessTriageMessages(values []any, deps TriageMessageDeps) []string {
	urgent := []string{}
	for index, raw := range values {
		reference := fmt.Sprintf("index=%d", index)
		err := func() error {
			if id, ok := obj(raw)["id"].(string); ok {
				reference = "id=" + tasks.SliceUTF16(id, 80)
			}
			message, err := ValidateInboxMessage(raw)
			if err != nil {
				return err
			}
			if deps.IsSeen(message.ID) {
				return nil
			}
			score, err := deps.Score(message)
			if err != nil {
				return err
			}
			if err := deps.Persist(message, score); err != nil {
				return err
			}
			deps.LogSuccess(message, score)
			if deps.UrgentInterrupt && ShouldInterrupt(message, score) {
				urgent = append(urgent, message.ID)
			}
			return nil
		}()
		if err != nil {
			deps.LogFailure(reference, TriageDiagnostic(err))
		}
	}
	return urgent
}
