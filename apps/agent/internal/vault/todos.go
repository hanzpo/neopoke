package vault

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Todo is one checkbox line of the to-do note, as `nsync tasks --json` reports it.
type Todo struct {
	Path    string            `json:"path"`
	Line    int               `json:"line"`
	ID      string            `json:"id,omitempty"`
	Text    string            `json:"text"`
	Done    bool              `json:"done"`
	Fields  map[string]string `json:"fields"`
	Heading []string          `json:"heading"`
	Indent  int               `json:"indent"`
}

// Target is how nsync addresses a todo: its block id when it has one, else its line.
func (t Todo) Target() string {
	if t.ID != "" {
		return "^" + t.ID
	}
	return fmt.Sprint(t.Line)
}

// Todos are the to-do note's items, open and done, in file order, with the note's version.
func (v *Vault) Todos(ctx context.Context) ([]Todo, string, error) {
	f, err := v.Read(TodoFile)
	if err == ErrNotFound {
		return []Todo{}, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	var out []Todo
	for _, done := range []bool{false, true} {
		args := []string{"tasks", "--json", "--file", TodoFile}
		if done {
			args = append(args, "--done")
		}
		raw, err := v.run(ctx, args...)
		if err != nil {
			return nil, "", err
		}
		var some []Todo
		if err := json.Unmarshal(raw, &some); err != nil {
			return nil, "", fmt.Errorf("nsync tasks: %w", err)
		}
		out = append(out, some...)
	}
	keep := out[:0]
	for _, t := range out {
		if t.Path == TodoFile {
			if t.Fields == nil {
				t.Fields = map[string]string{}
			}
			if t.Heading == nil {
				t.Heading = []string{}
			}
			keep = append(keep, t)
		}
	}
	sort.SliceStable(keep, func(i, j int) bool { return keep[i].Line < keep[j].Line })
	return keep, f.Version, nil
}

// Headings are the to-do note's section headings in order, the places a todo can go.
func (v *Vault) Headings() []string {
	f, err := v.Read(TodoFile)
	if err != nil {
		return []string{}
	}
	out := []string{}
	inFence := false
	for _, l := range strings.Split(f.Text, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") {
			inFence = !inFence
		}
		if inFence || !strings.HasPrefix(t, "#") {
			continue
		}
		h := strings.TrimSpace(strings.TrimLeft(t, "#"))
		if h != "" && strings.HasPrefix(t, "##") {
			out = append(out, h)
		}
	}
	return out
}

// Find is the todo at target (a "^id" or a line number), or nil.
func Find(list []Todo, target string) *Todo {
	for i := range list {
		if list[i].Target() == target || fmt.Sprint(list[i].Line) == target {
			return &list[i]
		}
	}
	return nil
}

// Edit is one change to one todo; set the parts to change.
type Edit struct {
	Tick      bool              `json:"tick,omitempty"`
	Untick    bool              `json:"untick,omitempty"`
	Text      *string           `json:"text,omitempty"`
	Fields    map[string]string `json:"fields,omitempty"`
	MoveUnder string            `json:"move_under,omitempty"`
	Delete    bool              `json:"delete,omitempty"`
	EnsureID  bool              `json:"ensure_id,omitempty"`
}

// Empty is an edit that changes nothing.
func (e Edit) Empty() bool {
	return !e.Tick && !e.Untick && e.Text == nil && len(e.Fields) == 0 && e.MoveUnder == "" && !e.Delete && !e.EnsureID
}

// EditTodo applies e to the todo at target (a "^id" or a line number) with nsync edit,
// which re-reads the note and retries if it changes underneath. nil after a delete.
func (v *Vault) EditTodo(ctx context.Context, target string, e Edit) (*Todo, error) {
	if e.Empty() {
		return nil, fmt.Errorf("nothing to change")
	}
	args := []string{"edit", TodoFile, target, "--json"}
	switch {
	case e.Tick:
		args = append(args, "--tick")
	case e.Untick:
		args = append(args, "--untick")
	}
	if e.Text != nil {
		args = append(args, "--text", strings.TrimSpace(*e.Text))
	}
	for _, k := range sortedKeys(e.Fields) {
		args = append(args, "--field", k+"="+e.Fields[k])
	}
	if e.MoveUnder != "" {
		args = append(args, "--move-under", e.MoveUnder)
	}
	if e.EnsureID {
		args = append(args, "--ensure-id")
	}
	if e.Delete {
		args = append(args, "--delete")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	raw, err := v.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	if e.Delete {
		return nil, nil
	}
	return parseTodo(raw)
}

// AddTodo appends a todo under heading (the note's first list when ""), with fields and
// a block id when id is true.
func (v *Vault) AddTodo(ctx context.Context, text, under string, fields map[string]string, id bool) (*Todo, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\n", " "))
	if text == "" {
		return nil, fmt.Errorf("text required")
	}
	args := []string{"add", text, "--file", TodoFile, "--json"}
	if under != "" {
		args = append(args, "--under", under)
	}
	for _, k := range sortedKeys(fields) {
		args = append(args, "--field", k+"="+fields[k])
	}
	if id {
		args = append(args, "--id")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	raw, err := v.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	return parseTodo(raw)
}

func parseTodo(raw []byte) (*Todo, error) {
	var t Todo
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, fmt.Errorf("nsync: %w", err)
	}
	if t.Fields == nil {
		t.Fields = map[string]string{}
	}
	if t.Heading == nil {
		t.Heading = []string{}
	}
	return &t, nil
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Context is the lines around a todo, for an agent started from it: its heading path
// and the sub-items and notes indented under it.
func (v *Vault) Context(t Todo) string {
	f, err := v.Read(TodoFile)
	if err != nil {
		return ""
	}
	lines := strings.Split(f.Text, "\n")
	var b strings.Builder
	if len(t.Heading) > 0 {
		fmt.Fprintf(&b, "From Hanz's to-do list, under %s.\n", strings.Join(t.Heading, " › "))
	}
	if t.Line < 1 || t.Line > len(lines) {
		return b.String()
	}
	indent := leading(lines[t.Line-1])
	var under []string
	for _, l := range lines[t.Line:] {
		if strings.TrimSpace(l) == "" {
			break
		}
		if leading(l) <= indent {
			break
		}
		under = append(under, l)
	}
	if len(under) > 0 {
		b.WriteString("Notes under it:\n")
		b.WriteString(strings.Join(under, "\n"))
		b.WriteString("\n")
	}
	return b.String()
}

func leading(s string) int {
	n := 0
	for _, r := range s {
		switch r {
		case ' ':
			n++
		case '\t':
			n += 4
		default:
			return n
		}
	}
	return n
}
