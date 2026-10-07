package envfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoad(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".env")
	os.WriteFile(p, []byte("# c\nNP_A=1\nexport NP_B=\"two\"\nNP_C='3'\nNP_SET=new\n=bad\nnoeq\n"), 0o600)
	t.Setenv("NP_SET", "old")
	os.Unsetenv("NP_A")
	os.Unsetenv("NP_B")
	os.Unsetenv("NP_C")
	t.Cleanup(func() { os.Unsetenv("NP_A"); os.Unsetenv("NP_B"); os.Unsetenv("NP_C") })
	got := Load(p)
	if len(got) != 3 || os.Getenv("NP_A") != "1" || os.Getenv("NP_B") != "two" || os.Getenv("NP_C") != "3" || os.Getenv("NP_SET") != "old" {
		t.Fatalf("%v %q %q %q", got, os.Getenv("NP_A"), os.Getenv("NP_B"), os.Getenv("NP_C"))
	}
}
