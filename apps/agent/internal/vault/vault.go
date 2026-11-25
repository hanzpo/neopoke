// Package vault is Hanz's notes vault as the box's nsync clone sees it: plain Markdown
// files under Root, kept in sync with his other devices by the nsync daemon. Reads go
// straight to the files; writes go through nsync (merge, edit, add), so a save here
// merges with one landing from the laptop instead of replacing it.
package vault

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// TodoFile is the note the Tasks page shows.
const TodoFile = "to do.md"

// Vault is one nsync folder.
type Vault struct {
	Root string
	// Bin is the nsync binary ("nsync" when empty).
	Bin string
	// mu serialises writes from this process; nsync handles everyone else.
	mu sync.Mutex
}

// New is a vault at root; nil when root is "" or not a folder.
func New(root, bin string) *Vault {
	if root == "" {
		return nil
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return nil
	}
	if bin == "" {
		bin = "nsync"
	}
	return &Vault{Root: root, Bin: bin}
}

// ErrBadPath is a path outside the vault or into a hidden folder.
var ErrBadPath = errors.New("path must be a note inside the vault")

// ErrNotFound is a note that does not exist.
var ErrNotFound = errors.New("no such note")

// Clean checks a vault-relative path and returns it with forward slashes.
func Clean(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if p == "" || strings.HasPrefix(p, "/") {
		return "", ErrBadPath
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", ErrBadPath
		}
	}
	return p, nil
}

func (v *Vault) abs(p string) (string, error) {
	c, err := Clean(p)
	if err != nil {
		return "", err
	}
	full := filepath.Join(v.Root, filepath.FromSlash(c))
	rel, err := filepath.Rel(v.Root, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", ErrBadPath
	}
	return full, nil
}

// Version is a short hash of a note's text, for "did it change since I read it".
func Version(text []byte) string {
	h := sha256.Sum256(text)
	return hex.EncodeToString(h[:8])
}

// Note is one entry in the vault's list.
type Note struct {
	Path  string `json:"path"`
	Title string `json:"title"`
	Mtime int64  `json:"mtime"`
	Size  int64  `json:"size"`
}

// List is every Markdown note, hidden folders skipped, sorted by path.
func (v *Vault) List() ([]Note, error) {
	var out []Note
	err := filepath.WalkDir(v.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if path != v.Root && strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(name), ".md") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(v.Root, path)
		out = append(out, Note{Path: filepath.ToSlash(rel), Title: strings.TrimSuffix(name, filepath.Ext(name)), Mtime: info.ModTime().UnixMilli(), Size: info.Size()})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, err
}

// File is a note's text and the version it was read at.
type File struct {
	Path    string `json:"path"`
	Text    string `json:"text"`
	Version string `json:"version"`
	Mtime   int64  `json:"mtime"`
}

// Read is a note; ErrNotFound when it does not exist.
func (v *Vault) Read(path string) (*File, error) {
	full, err := v.abs(path)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(full)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	info, _ := os.Stat(full)
	f := &File{Path: filepath.ToSlash(path), Text: string(b), Version: Version(b)}
	if info != nil {
		f.Mtime = info.ModTime().UnixMilli()
	}
	return f, nil
}

// Saved is a write's result: the note as it now is, and whether the text had to be
// merged with a change made since the editor read it.
type Saved struct {
	File
	Merged bool            `json:"merged"`
	Lost   json.RawMessage `json:"lost,omitempty"`
}

// Save writes text to a note the editor read at baseVersion with text base. If the
// note changed since, the three are merged with nsync's merge, as two devices would be.
// baseVersion "" creates the note and fails if it already exists.
func (v *Vault) Save(ctx context.Context, path, base, baseVersion, text string) (*Saved, error) {
	full, err := v.abs(path)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(filepath.Ext(full), ".md") {
		return nil, ErrBadPath
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	for attempt := 0; attempt < 4; attempt++ {
		cur, err := os.ReadFile(full)
		exists := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		out := &Saved{}
		next := []byte(text)
		switch {
		case baseVersion == "" && exists:
			return nil, fmt.Errorf("%s already exists", path)
		case baseVersion == "" || !exists || Version(cur) == baseVersion:
		default:
			merged, lost, err := v.merge(ctx, base, string(cur), text)
			if err != nil {
				return nil, err
			}
			next, out.Merged, out.Lost = []byte(merged), true, lost
		}
		ok, err := swap(full, cur, exists, next)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		out.File = File{Path: path, Text: string(next), Version: Version(next), Mtime: time.Now().UnixMilli()}
		return out, nil
	}
	return nil, errors.New("the note kept changing while saving; try again")
}

// swap writes next over full unless the file no longer holds cur (or appeared when it
// did not exist). false means someone else saved in between.
func swap(full string, cur []byte, existed bool, next []byte) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(full), ".neopoke-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(next); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	now, err := os.ReadFile(full)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if existed {
			return false, nil
		}
	case err != nil:
		return false, err
	case !existed || !bytes.Equal(now, cur):
		return false, nil
	}
	return true, os.Rename(tmp.Name(), full)
}

func (v *Vault) merge(ctx context.Context, base, theirs, ours string) (string, json.RawMessage, error) {
	dir, err := os.MkdirTemp("", "neopoke-merge-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(dir)
	files := map[string]string{"base": base, "ours": ours, "theirs": theirs}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			return "", nil, err
		}
	}
	raw, err := v.run(ctx, "merge", filepath.Join(dir, "base"), filepath.Join(dir, "ours"), filepath.Join(dir, "theirs"), "--json")
	if err != nil {
		return "", nil, err
	}
	var res struct {
		Text string          `json:"text"`
		Lost json.RawMessage `json:"lost"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", nil, fmt.Errorf("nsync merge: %w", err)
	}
	if string(res.Lost) == "[]" || string(res.Lost) == "null" {
		res.Lost = nil
	}
	return res.Text, res.Lost, nil
}

// Move renames a note or folder and fixes the links to it (nsync mv).
func (v *Vault) Move(ctx context.Context, from, to string) error {
	if _, err := v.abs(from); err != nil {
		return err
	}
	if _, err := v.abs(to); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	_, err := v.run(ctx, "mv", from, to)
	return err
}

// Delete removes a note; nsync's history keeps it.
func (v *Vault) Delete(path string) error {
	full, err := v.abs(path)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := os.Remove(full); errors.Is(err, fs.ErrNotExist) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	for dir := filepath.Dir(full); dir != v.Root; dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			break
		}
	}
	return nil
}

// Hit is one matching line.
type Hit struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Search is notes whose name holds every word of q, then lines that do once the
// note's own name counts, so "midterm 241" finds "midterm is Oct 30" in cs 241.md.
func (v *Vault) Search(q string, limit int) []Hit {
	if limit < 1 {
		limit = 1
	} else if limit > 50 {
		limit = 50
	}
	words := strings.Fields(strings.ToLower(q))
	if len(words) == 0 {
		return nil
	}
	has := func(s string) bool {
		s = strings.ToLower(s)
		for _, w := range words {
			if !strings.Contains(s, w) {
				return false
			}
		}
		return true
	}
	notes, _ := v.List()
	var names, lines []Hit
	for _, n := range notes {
		if has(n.Path) {
			names = append(names, Hit{Path: n.Path})
		}
		if len(lines) >= limit {
			continue
		}
		b, err := os.ReadFile(filepath.Join(v.Root, filepath.FromSlash(n.Path)))
		if err != nil {
			continue
		}
		for i, l := range strings.Split(string(b), "\n") {
			if strings.TrimSpace(l) != "" && has(n.Path+" "+l) && !has(n.Path) || has(l) {
				lines = append(lines, Hit{Path: n.Path, Line: i + 1, Text: clip(strings.TrimSpace(l), 200)})
				if len(lines) >= limit {
					break
				}
			}
		}
	}
	out := append(names, lines...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Backlinks are lines in other notes that link to path, as [[name]], [[path]] or a
// Markdown link to the file.
func (v *Vault) Backlinks(path string) []Hit {
	c, err := Clean(path)
	if err != nil {
		return nil
	}
	name := strings.TrimSuffix(filepath.Base(c), filepath.Ext(c))
	noExt := strings.TrimSuffix(c, filepath.Ext(c))
	targets := []string{"[[" + name + "]]", "[[" + name + "|", "[[" + name + "#", "[[" + noExt + "]]", "[[" + noExt + "|", "[[" + noExt + "#", "](" + c + ")", "](" + strings.ReplaceAll(c, " ", "%20") + ")"}
	notes, _ := v.List()
	var out []Hit
	for _, n := range notes {
		if n.Path == c {
			continue
		}
		b, err := os.ReadFile(filepath.Join(v.Root, filepath.FromSlash(n.Path)))
		if err != nil {
			continue
		}
		low := strings.ToLower(string(b))
		hit := false
		for _, t := range targets {
			if strings.Contains(low, strings.ToLower(t)) {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		for i, l := range strings.Split(string(b), "\n") {
			ll := strings.ToLower(l)
			for _, t := range targets {
				if strings.Contains(ll, strings.ToLower(t)) {
					out = append(out, Hit{Path: n.Path, Line: i + 1, Text: clip(strings.TrimSpace(l), 200)})
					break
				}
			}
		}
	}
	return out
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// Stamp is the vault's newest change: the latest note mtime and how many notes there
// are, so a delete counts too. It changes whenever any note does.
func (v *Vault) Stamp() (int64, int) {
	notes, _ := v.List()
	var newest int64
	for _, n := range notes {
		if n.Mtime > newest {
			newest = n.Mtime
		}
	}
	return newest, len(notes)
}

func (v *Vault) run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, v.Bin, args...)
	cmd.Dir = v.Root
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("nsync %s: %s", args[0], msg)
	}
	return stdout.Bytes(), nil
}
