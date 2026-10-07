// Package media keeps the pictures Hanz sends from the apps. They live in the
// workspace so a worker neo hands one to can open it by path, and are served
// back to the apps for the chat history.
package media

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/hanzpo/neopoke/apps/agent/internal/artifacts"
)

// MaxImages per message, MaxImageBytes per picture.
const (
	MaxImages     = 4
	MaxImageBytes = 10 * 1024 * 1024
)

var ext = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp"}

var idRe = regexp.MustCompile(`^[0-9a-f-]{36}\.(png|jpg|gif|webp)$`)

// BadImage is the caller's fault (not a picture the chat takes), not the daemon's.
type BadImage struct{ Msg string }

func (e *BadImage) Error() string { return e.Msg }

// Marker is how a message to a task points at a picture: Claude and workers open
// the path themselves, and the apps turn the marker back into the picture.
func Marker(path string) string { return "[Picture: " + path + "]" }

var markerRe = regexp.MustCompile(`\[Picture: [^\]\n]*?([0-9a-f-]{36}\.(?:png|jpg|gif|webp))\]\n?`)

// SplitPictures returns a task message's text without its picture markers, and
// the ids of those pictures.
func SplitPictures(text string) (string, []string) {
	ms := markerRe.FindAllStringSubmatch(text, -1)
	if len(ms) == 0 {
		return text, []string{}
	}
	ids := make([]string, len(ms))
	for i, m := range ms {
		ids[i] = m[1]
	}
	return strings.TrimSpace(markerRe.ReplaceAllString(text, "")), ids
}

// Image is a stored picture.
type Image struct {
	// ID is the file name in the media folder, also its id in history and URLs.
	ID   string
	Mime string
	Data []byte
}

// Store is the chat-media folder under a workspace.
type Store struct{ Dir string }

// New uses <workspace>/chat-media.
func New(workspace string) *Store { return &Store{Dir: filepath.Join(workspace, "chat-media")} }

// Save keeps raster images only, checked by their bytes (an SVG could carry
// script into the board). maxBytes 0 means MaxImageBytes.
func (s *Store) Save(data []byte, maxBytes int) (*Image, error) {
	if maxBytes == 0 {
		maxBytes = MaxImageBytes
	}
	if len(data) == 0 {
		return nil, &BadImage{"empty image"}
	}
	if len(data) > maxBytes {
		return nil, &BadImage{fmt.Sprintf("image over %s MB", mb(maxBytes))}
	}
	mime := artifacts.Sniff(data, "")
	e := ext[mime]
	if e == "" {
		return nil, &BadImage{"only PNG, JPEG, GIF and WebP images"}
	}
	if err := os.MkdirAll(s.Dir, 0o2770); err != nil {
		return nil, err
	}
	id := uuid.NewString() + "." + e
	if err := os.WriteFile(filepath.Join(s.Dir, id), data, 0o640); err != nil {
		return nil, err
	}
	return &Image{ID: id, Mime: mime, Data: data}, nil
}

func mb(n int) string {
	v := float64(n) / 1024 / 1024
	if v == float64(int(v)) {
		return fmt.Sprint(int(v))
	}
	return fmt.Sprint(v)
}

// Read returns a stored picture, or nil for an unknown or malformed id.
func (s *Store) Read(id string) *Image {
	if !idRe.MatchString(id) {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(s.Dir, id))
	if err != nil {
		return nil
	}
	mime := artifacts.Sniff(data, "")
	if mime == "" {
		mime = "application/octet-stream"
	}
	return &Image{ID: id, Mime: mime, Data: data}
}

// Path is absolute, so a worker or a Claude task in another directory can open it.
func (s *Store) Path(id string) string {
	p, _ := filepath.Abs(filepath.Join(s.Dir, id))
	return p
}
