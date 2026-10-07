package artifacts

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var png = []byte{137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 0}

func TestSniff(t *testing.T) {
	if Sniff(png, "text/plain") != "image/png" || Sniff([]byte("not an image"), "image/jpeg") != "" {
		t.Fatal("sniff")
	}
}

func TestStoreValidateClean(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, ".artifacts", "task-42")
	v := true
	saved, err := Save(root, Input{Data: png, Name: "../shot.png", DeclaredMime: "image/png", Caption: "A screenshot",
		SourceURL: "https://example.test/source", Verification: "Official caption identifies it", Verified: &v, ArtifactOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Name != "shot.png" || !InsideRoot(root, saved.Path) {
		t.Fatal(saved)
	}
	loaded := Load(root)
	if len(loaded) != 1 || loaded[0].Name != "shot.png" || !bytes.Equal(loaded[0].Data, png) || !loaded[0].ArtifactOnly || loaded[0].Verification != "Official caption identifies it" {
		t.Fatalf("%+v", loaded)
	}
	os.WriteFile(saved.Path, []byte{137, 80, 78, 71, 13, 10, 26, 10, 1, 1, 1, 1}, 0o640)
	if len(Load(root)) != 0 {
		t.Fatal("tampering accepted")
	}
	outside := filepath.Join(parent, "outside.png")
	os.WriteFile(outside, png, 0o640)
	os.Rename(saved.Path, saved.Path+".old")
	os.Symlink(outside, saved.Path)
	if len(Load(root)) != 0 {
		t.Fatal("symlink accepted")
	}
	if err := Cleanup(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(saved.Path); err == nil {
		t.Fatal("not cleaned")
	}
}

func TestRejects(t *testing.T) {
	root := t.TempDir()
	if _, err := Save(root, Input{Data: []byte("secret"), Name: "x.jpg", DeclaredMime: "image/jpeg", Caption: "x"}); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatal(err)
	}
	if _, err := Save(root, Input{Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), Name: "x.svg", DeclaredMime: "image/svg+xml", Caption: "x"}); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatal(err)
	}
	if err := Cleanup(root); err == nil || !strings.Contains(err.Error(), "refusing") {
		t.Fatal(err)
	}
}

// A manifest written by the TS worker extension must load here.
func TestLoadsTSManifest(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".artifacts", "task-1")
	os.MkdirAll(root, 0o755)
	p := filepath.Join(root, "abc-shot.png")
	os.WriteFile(p, png, 0o640)
	m := `{"path":"` + p + `","name":"shot.png","mime":"image/png","caption":"c","sha256":"` + mustSum(png) + `","size":12}`
	os.WriteFile(p+".json", []byte(m), 0o640)
	if got := Load(root); len(got) != 1 || got[0].Caption != "c" {
		t.Fatalf("%+v", got)
	}
}

func mustSum(b []byte) string {
	r, _ := Save(filepath.Join(os.TempDir(), "neo-sum-"+strings.ReplaceAll(filepath.Base(os.Args[0]), ".", "")), Input{Data: b, Name: "x.png", Caption: ""})
	defer os.RemoveAll(filepath.Dir(r.Path))
	return r.SHA256
}
