package app

import (
	"os"
	"path/filepath"
	"testing"
)

// A Save in path ending in a separator names the same folder in its
// tooltip and on Save.
func TestSaveInTrailingSlash(t *testing.T) {
	a, tt, f := firstSheet(t)
	want := filepath.Join(os.Getenv("HOME"), "work", "billing")
	f.cfg.Name, f.cfg.Host, f.saveIn = "local", "localhost", want+string(filepath.Separator)
	tt.Frame()
	if got := f.saveInDir(); got != want {
		t.Fatalf("named %q", got)
	}
	a.saveConnForm(f, false)
	if len(a.projects) != 1 || a.projects[0].Dir != want {
		t.Fatalf("made %+v, err %q", a.projects, f.err)
	}
}
