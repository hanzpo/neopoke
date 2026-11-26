// Package notices holds what neo posted into a room on its own until the manager's
// next turn.
package notices

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hanzpo/neopoke/apps/agent/internal/owner"
	"github.com/hanzpo/neopoke/apps/agent/internal/tasks"
	"github.com/hanzpo/neopoke/apps/agent/internal/tz"
)

// Notice is something neo posted into a room on its own initiative: a reminder, a
// deadline change, an urgent email, an operator alert.
type Notice struct {
	At   time.Time
	Text string
}

// Queue holds what the scheduler posted into a room until the manager's next turn.
//
// Recipes post directly to Matrix, so without this the manager cannot see its own
// reminders. Hanz answers one of them ("it is not due in 25 min") and the manager,
// having never seen it, has to ask him which message he means.
type Queue struct {
	mu     sync.Mutex
	byRoom map[string][]Notice
	keep   int
}

// New keeps the last `keep` notices per room (the TS default is 8).
func New(keep int) *Queue {
	return &Queue{byRoom: map[string][]Notice{}, keep: keep}
}

// NewDefault keeps 8 per room.
func NewDefault() *Queue { return New(8) }

// Push records a notice posted now.
func (q *Queue) Push(roomID, text string) { q.PushAt(roomID, text, time.Now()) }

// PushAt records a notice posted at `at`.
func (q *Queue) PushAt(roomID, text string, at time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	queue := append(q.byRoom[roomID], Notice{At: at, Text: text})
	if len(queue) > q.keep {
		queue = append([]Notice(nil), queue[len(queue)-q.keep:]...)
	}
	q.byRoom[roomID] = queue
}

// Pending is a copy of the room's queued notices.
func (q *Queue) Pending(roomID string) []Notice {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]Notice{}, q.byRoom[roomID]...)
}

// LastAt is when neo last posted into this room on its own, or the zero time.
func (q *Queue) LastAt(roomID string) time.Time {
	q.mu.Lock()
	defer q.mu.Unlock()
	queue := q.byRoom[roomID]
	if len(queue) == 0 {
		return time.Time{}
	}
	return queue[len(queue)-1].At
}

// jsSpace is JavaScript's \s, which is wider than Go's.
var jsSpace = regexp.MustCompile(`[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+`)

// Take renders the notices for the manager's prompt and forgets them: they are
// context for the turn that follows them, not a standing part of the conversation.
func (q *Queue) Take(roomID string) string {
	q.mu.Lock()
	queue := q.byRoom[roomID]
	if len(queue) == 0 {
		q.mu.Unlock()
		return ""
	}
	q.byRoom[roomID] = nil
	q.mu.Unlock()
	lines := []string{
		"[neo posted these into this room since your last message. They came from scheduled jobs, not from you,",
		"but " + owner.Name() + " sees them as coming from you. If they refer to one, this is what they mean.]",
	}
	for _, n := range queue {
		lines = append(lines, "- "+tz.FmtClock(n.At)+": "+tasks.SliceUTF16(jsSpace.ReplaceAllString(n.Text, " "), 300))
	}
	lines = append(lines, "[/posted]")
	return strings.Join(lines, "\n")
}
