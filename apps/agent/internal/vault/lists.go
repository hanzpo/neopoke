package vault

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Lists are the to-do note's "## " sections. These edits work on the note's text and
// save it like any other edit, so they merge with changes from Hanz's other devices.

// ErrStale is a line-number target from a version of the note that has since changed.
var ErrStale = errors.New("the list changed; reload and try again")

// ErrNoList is a list name that isn't in the note.
var ErrNoList = errors.New("no such list")

type todoDoc struct {
	text  string
	lines []string
}

func (v *Vault) todoDoc() (*todoDoc, *File, error) {
	f, err := v.Read(TodoFile)
	if errors.Is(err, ErrNotFound) {
		f = &File{Path: TodoFile}
	} else if err != nil {
		return nil, nil, err
	}
	return &todoDoc{text: f.Text, lines: strings.Split(f.Text, "\n")}, f, nil
}

func (d *todoDoc) String() string { return strings.Join(d.lines, "\n") }

// lists are the indexes of the "## " headings outside frontmatter and code fences.
func (d *todoDoc) lists() []int {
	var out []int
	fence := false
	start := 0
	if len(d.lines) > 0 && strings.TrimSpace(d.lines[0]) == "---" {
		for i := 1; i < len(d.lines); i++ {
			if strings.TrimSpace(d.lines[i]) == "---" {
				start = i + 1
				break
			}
		}
	}
	for i := start; i < len(d.lines); i++ {
		t := strings.TrimSpace(d.lines[i])
		if strings.HasPrefix(t, "```") {
			fence = !fence
			continue
		}
		if !fence && strings.HasPrefix(d.lines[i], "## ") {
			out = append(out, i)
		}
	}
	return out
}

func listName(line string) string { return strings.TrimSpace(strings.TrimPrefix(line, "## ")) }

// section is the heading line of list name and the line after its last one.
func (d *todoDoc) section(name string) (int, int, bool) {
	heads := d.lists()
	for i, h := range heads {
		if strings.EqualFold(listName(d.lines[h]), strings.TrimSpace(name)) {
			end := len(d.lines)
			if i+1 < len(heads) {
				end = heads[i+1]
			}
			return h, end, true
		}
	}
	return 0, 0, false
}

func isTask(line string) bool {
	t := strings.TrimLeft(line, " \t")
	return strings.HasPrefix(t, "- [ ] ") || strings.HasPrefix(t, "- [x] ") || strings.HasPrefix(t, "- [X] ") ||
		strings.HasPrefix(t, "* [ ] ") || strings.HasPrefix(t, "* [x] ") || t == "- [ ]" || t == "- [x]"
}

// find is the index of the task at target: "^id", or a 1-based line number.
func (d *todoDoc) find(target string) int {
	if strings.HasPrefix(target, "^") {
		for i, l := range d.lines {
			if isTask(l) && strings.HasSuffix(strings.TrimRight(l, " \t"), " "+target) {
				return i
			}
		}
		return -1
	}
	n, err := strconv.Atoi(target)
	if err != nil || n < 1 || n > len(d.lines) || !isTask(d.lines[n-1]) {
		return -1
	}
	return n - 1
}

// block is a task line and the lines indented under it (sub-items, notes).
func (d *todoDoc) block(i int) (int, int) {
	base := leading(d.lines[i])
	j := i + 1
	for j < len(d.lines) {
		l := d.lines[j]
		if strings.TrimSpace(l) == "" || leading(l) <= base || strings.HasPrefix(l, "#") {
			break
		}
		j++
	}
	return i, j
}

// lastItem is the line after the last non-blank line of a section, where new items go.
func (d *todoDoc) lastItem(head, end int) int {
	at := head + 1
	for i := head + 1; i < end; i++ {
		if strings.TrimSpace(d.lines[i]) != "" {
			at = i + 1
		}
	}
	return at
}

func (d *todoDoc) cut(s, e int) []string {
	out := append([]string{}, d.lines[s:e]...)
	d.lines = append(d.lines[:s:s], d.lines[e:]...)
	return out
}

func (d *todoDoc) insert(at int, lines []string) {
	rest := append([]string{}, d.lines[at:]...)
	d.lines = append(append(d.lines[:at:at], lines...), rest...)
}

func dedent(lines []string) []string {
	base := leading(lines[0])
	out := make([]string, len(lines))
	for i, l := range lines {
		n := 0
		for n < len(l) && n < base && (l[n] == ' ' || l[n] == '\t') {
			n++
		}
		out[i] = l[n:]
	}
	return out
}

// lineTarget means target is a line number, which only holds for the version it came from.
func lineTarget(target string) bool { return target != "" && !strings.HasPrefix(target, "^") }

// MoveTodo moves a todo and the lines under it into list, before the todo at before, or
// to the end of the list when before is "". version is the note's version the targets
// were read at; line-number targets are refused when it changed.
func (v *Vault) MoveTodo(ctx context.Context, target, list, before, version string) error {
	return v.editTodos(ctx, version, lineTarget(target) || lineTarget(before), func(d *todoDoc) error {
		i := d.find(target)
		if i < 0 {
			return ErrNotFound
		}
		s, e := d.block(i)
		at := -1
		if before != "" {
			j := d.find(before)
			if j < 0 {
				return ErrNotFound
			}
			if j >= s && j < e {
				return nil
			}
			at = j
			if j > s {
				at -= e - s
			}
		}
		moved := dedent(d.cut(s, e))
		if at >= 0 {
			d.insert(at, moved)
			return nil
		}
		h, end, ok := d.section(list)
		if !ok {
			return ErrNoList
		}
		d.insert(d.lastItem(h, end), moved)
		return nil
	})
}

// AddList adds an empty list, before the list named before or at the end.
func (v *Vault) AddList(ctx context.Context, name, before string) error {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\n", " "))
	if name == "" {
		return fmt.Errorf("name the list")
	}
	return v.editTodos(ctx, "", false, func(d *todoDoc) error {
		if _, _, ok := d.section(name); ok {
			return fmt.Errorf("there's already a list called %q", name)
		}
		lines := []string{"## " + name, ""}
		if before != "" {
			h, _, ok := d.section(before)
			if !ok {
				return ErrNoList
			}
			d.insert(h, lines)
			return nil
		}
		for len(d.lines) > 0 && strings.TrimSpace(d.lines[len(d.lines)-1]) == "" {
			d.lines = d.lines[:len(d.lines)-1]
		}
		if len(d.lines) > 0 {
			d.lines = append(d.lines, "")
		}
		d.lines = append(d.lines, lines...)
		return nil
	})
}

// RenameList renames a list's heading.
func (v *Vault) RenameList(ctx context.Context, name, to string) error {
	to = strings.TrimSpace(strings.ReplaceAll(to, "\n", " "))
	if to == "" {
		return fmt.Errorf("name the list")
	}
	return v.editTodos(ctx, "", false, func(d *todoDoc) error {
		h, _, ok := d.section(name)
		if !ok {
			return ErrNoList
		}
		if _, _, taken := d.section(to); taken && !strings.EqualFold(to, name) {
			return fmt.Errorf("there's already a list called %q", to)
		}
		d.lines[h] = "## " + to
		return nil
	})
}

// DeleteList removes a list and everything in it; nsync's history keeps it.
func (v *Vault) DeleteList(ctx context.Context, name string) error {
	return v.editTodos(ctx, "", false, func(d *todoDoc) error {
		h, end, ok := d.section(name)
		if !ok {
			return ErrNoList
		}
		d.cut(h, end)
		return nil
	})
}

// MoveList moves a list, with its items, before the list named before or to the end.
func (v *Vault) MoveList(ctx context.Context, name, before string) error {
	return v.editTodos(ctx, "", false, func(d *todoDoc) error {
		if strings.EqualFold(name, before) {
			return nil
		}
		h, end, ok := d.section(name)
		if !ok {
			return ErrNoList
		}
		if before != "" {
			if _, _, ok := d.section(before); !ok {
				return ErrNoList
			}
		}
		moved := d.cut(h, end)
		if len(moved) > 0 && strings.TrimSpace(moved[len(moved)-1]) != "" {
			moved = append(moved, "")
		}
		if before == "" {
			for len(d.lines) > 0 && strings.TrimSpace(d.lines[len(d.lines)-1]) == "" {
				d.lines = d.lines[:len(d.lines)-1]
			}
			d.lines = append(append(d.lines, ""), moved...)
			return nil
		}
		b, _, _ := d.section(before)
		d.insert(b, moved)
		return nil
	})
}

// editTodos reads to do.md, applies change and saves the result, merged with anything
// that landed meanwhile. strict refuses when the note isn't at version any more.
func (v *Vault) editTodos(ctx context.Context, version string, strict bool, change func(*todoDoc) error) error {
	d, f, err := v.todoDoc()
	if err != nil {
		return err
	}
	if strict && version != f.Version {
		return ErrStale
	}
	if err := change(d); err != nil {
		return err
	}
	next := d.String()
	if next == d.text {
		return nil
	}
	if f.Version == "" {
		_, err = v.Save(ctx, TodoFile, "", "", next)
		return err
	}
	_, err = v.Save(ctx, TodoFile, d.text, f.Version, next)
	return err
}
