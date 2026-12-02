package db

import (
	"path/filepath"
	"testing"
)

// A path written from ~ with the system's own separator, as the
// connection sheet writes Save in, is read back under the home folder:
// on Windows that is ~\, which was taken for a folder named ~.
func TestExpandPathSystemSeparator(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for in, want := range map[string]string{
		"~":                                    home,
		"~/projects/main":                      filepath.Join(home, "projects", "main"),
		filepath.Join("~", "projects", "main"): filepath.Join(home, "projects", "main"),
		"~other/x":                             "~other/x",
		"/abs/x":                               "/abs/x",
	} {
		if got := ExpandPath(in); got != want {
			t.Errorf("ExpandPath(%q) = %q, want %q", in, got, want)
		}
	}
}
