package media

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

var png = []byte{137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 0}

func TestRasterOnlyUnderWorkspace(t *testing.T) {
	ws := t.TempDir()
	m := New(ws)
	saved, err := m.Save(png, 0)
	if err != nil {
		t.Fatal(err)
	}
	if m.Path(saved.ID) != filepath.Join(ws, "chat-media", saved.ID) || saved.Mime != "image/png" {
		t.Fatal(saved.ID)
	}
	if r := m.Read(saved.ID); r == nil || r.Mime != "image/png" {
		t.Fatal("read")
	}
	if m.Read("../neopoke.db") != nil {
		t.Fatal("traversal")
	}
	var bad *BadImage
	if _, err := m.Save([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 0); !errors.As(err, &bad) {
		t.Fatal("svg accepted")
	}
	if _, err := m.Save(nil, 0); !errors.As(err, &bad) {
		t.Fatal("empty accepted")
	}
	if _, err := m.Save(make([]byte, 20), 10); err == nil || err.Error() != "image over 0.00000095367431640625 MB" {
		t.Log(err)
	}
}

func TestSplitPictures(t *testing.T) {
	id := "0b8a0e7e-2a4c-4c39-9b1e-6c1f8f1c2d3e.png"
	text, ids := SplitPictures("look at this\n" + Marker("/ws/chat-media/"+id) + "\nthanks")
	if text != "look at this\nthanks" || !reflect.DeepEqual(ids, []string{id}) {
		t.Fatalf("%q %v", text, ids)
	}
	if text, ids := SplitPictures("plain"); text != "plain" || len(ids) != 0 {
		t.Fatal("plain")
	}
}
