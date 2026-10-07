// Package artifacts reads the files a worker delivered for a task. Workers write
// them with the TS saveArtifact (src/artifacts/service.ts, loaded into the worker
// extension); the daemon validates and sends them. Save exists here for tests and
// for the same manifest format.
package artifacts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode"

	"github.com/google/uuid"
)

// MaxBytes caps one artifact.
const MaxBytes = 20 * 1024 * 1024

// Allowed are the types a task may deliver.
var Allowed = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"image/svg+xml": true, "application/pdf": true, "text/plain": true,
}

// Record is the manifest written next to each artifact (<file>.json).
type Record struct {
	Path         string `json:"path"`
	Name         string `json:"name"`
	Mime         string `json:"mime"`
	Caption      string `json:"caption"`
	SourceURL    string `json:"sourceUrl,omitempty"`
	Attribution  string `json:"attribution,omitempty"`
	Verified     *bool  `json:"verified,omitempty"`
	Verification string `json:"verification,omitempty"`
	// ArtifactOnly suppresses task commentary and visible metadata.
	ArtifactOnly bool   `json:"artifactOnly,omitempty"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
}

// Loaded is a validated artifact with its bytes.
type Loaded struct {
	Record
	Data []byte
}

// InsideRoot reports whether candidate is root or below it.
func InsideRoot(root, candidate string) bool {
	r, _ := filepath.Abs(root)
	c, _ := filepath.Abs(candidate)
	return c == r || strings.HasPrefix(c, r+string(filepath.Separator))
}

var pngMagic = []byte{137, 80, 78, 71, 13, 10, 26, 10}

// Sniff identifies a type by its bytes; declared only counts for text/plain.
// "" when unknown.
func Sniff(data []byte, declared string) string {
	if len(data) >= 8 && bytes.Equal(data[:8], pngMagic) {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	head := strings.ToLower(strings.TrimLeftFunc(string(data[:min(64, len(data))]), func(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF }))
	if strings.HasPrefix(head, "gif87a") || strings.HasPrefix(head, "gif89a") {
		return "image/gif"
	}
	if strings.HasPrefix(head, "riff") && len(data) >= 12 && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	if strings.HasPrefix(head, "<svg") || (strings.HasPrefix(head, "<?xml") && strings.Contains(strings.ToLower(string(data[:min(1024, len(data))])), "<svg")) {
		return "image/svg+xml"
	}
	if strings.HasPrefix(head, "%pdf-") {
		return "application/pdf"
	}
	if strings.Split(declared, ";")[0] == "text/plain" {
		return "text/plain"
	}
	return ""
}

var unsafeSVG = regexp.MustCompile(`(?i)<script\b|<foreignobject\b|\son[a-z]+\s*=|(?:href|src)\s*=\s*["']\s*(?:https?:|data:|javascript:)`)

func safeSVG(data []byte) bool { return !unsafeSVG.Match(data) }

// Input is what Save stores.
type Input struct {
	Data                                 []byte
	Name, DeclaredMime, Caption          string
	SourceURL, Attribution, Verification string
	Verified                             *bool
	ArtifactOnly                         bool
}

var unsafeName = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// Save validates and writes an artifact and its manifest under root.
func Save(root string, in Input) (*Record, error) {
	if len(in.Data) == 0 {
		return nil, errors.New("artifact is empty")
	}
	if len(in.Data) > MaxBytes {
		return nil, fmt.Errorf("artifact exceeds %d byte limit", MaxBytes)
	}
	mime := Sniff(in.Data, in.DeclaredMime)
	if mime == "" || !Allowed[mime] {
		d := in.DeclaredMime
		if d == "" {
			d = "unknown"
		}
		return nil, fmt.Errorf("unsupported or mismatched artifact type (%s)", d)
	}
	if mime == "image/svg+xml" && !safeSVG(in.Data) {
		return nil, errors.New("unsafe active or externally-referencing SVG rejected")
	}
	if err := os.MkdirAll(root, 0o2770); err != nil {
		return nil, err
	}
	safe := clip(unsafeName.ReplaceAllString(filepath.Base(in.Name), "_"), 100)
	if safe == "" || in.Name == "" {
		safe = "artifact"
	}
	abs, _ := filepath.Abs(root)
	path := filepath.Join(abs, uuid.NewString()+"-"+safe)
	if !InsideRoot(root, path) {
		return nil, errors.New("artifact path escaped allowlisted root")
	}
	if err := writeExcl(path, in.Data); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(in.Data)
	rec := &Record{
		Path: path, Name: safe, Mime: mime, Caption: clip(in.Caption, 1000),
		SourceURL: in.SourceURL, Attribution: in.Attribution, Verified: in.Verified,
		Verification: clip(in.Verification, 1000), ArtifactOnly: in.ArtifactOnly,
		SHA256: hex.EncodeToString(sum[:]), Size: int64(len(in.Data)),
	}
	b, _ := json.Marshal(rec)
	if err := writeExcl(path+".json", b); err != nil {
		return nil, err
	}
	return rec, nil
}

func writeExcl(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Load returns every valid artifact under root. Malformed manifests, symlinks,
// tampered or mistyped files are skipped. Files are read through O_NOFOLLOW
// descriptors and the exact bytes checked are the bytes returned.
func Load(root string) []Loaded {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []Loaded
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if a, ok := loadOne(root, e.Name()); ok {
			out = append(out, a)
		}
	}
	return out
}

func readNoFollow(path string) ([]byte, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, st, errors.New("not a file")
	}
	b, err := readAll(f, st.Size())
	return b, st, err
}

func readAll(f *os.File, size int64) ([]byte, error) {
	var buf bytes.Buffer
	if size > 0 && size < MaxBytes+1 {
		buf.Grow(int(size))
	}
	_, err := buf.ReadFrom(f)
	return buf.Bytes(), err
}

func loadOne(root, name string) (Loaded, bool) {
	mb, _, err := readNoFollow(filepath.Join(root, name))
	if err != nil {
		return Loaded{}, false
	}
	var raw map[string]any
	if json.Unmarshal(mb, &raw) != nil || raw == nil {
		return Loaded{}, false
	}
	for _, k := range []string{"path", "name", "mime", "caption", "sha256"} {
		if _, ok := raw[k].(string); !ok {
			return Loaded{}, false
		}
	}
	if _, ok := raw["size"].(float64); !ok {
		return Loaded{}, false
	}
	var rec Record
	if json.Unmarshal(mb, &rec) != nil {
		return Loaded{}, false
	}
	manifest, _ := filepath.Abs(filepath.Join(root, name))
	self, _ := filepath.Abs(rec.Path + ".json")
	if !InsideRoot(root, rec.Path) || self != manifest {
		return Loaded{}, false
	}
	if rec.Size <= 0 || rec.Size > MaxBytes || !Allowed[rec.Mime] {
		return Loaded{}, false
	}
	data, st, err := readNoFollow(rec.Path)
	if err != nil || st.Size() != rec.Size {
		return Loaded{}, false
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != rec.SHA256 || Sniff(data, rec.Mime) != rec.Mime {
		return Loaded{}, false
	}
	if rec.Mime == "image/svg+xml" && !safeSVG(data) {
		return Loaded{}, false
	}
	return Loaded{Record: rec, Data: data}, true
}

var taskDir = regexp.MustCompile(`^task-\d+$`)

// Cleanup removes a task's artifact directory (<...>/.artifacts/task-N only).
func Cleanup(root string) error {
	r, _ := filepath.Abs(root)
	if filepath.Base(filepath.Dir(r)) != ".artifacts" || !taskDir.MatchString(filepath.Base(r)) {
		return errors.New("refusing to clean non-task artifact directory")
	}
	return os.RemoveAll(r)
}
