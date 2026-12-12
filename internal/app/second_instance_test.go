package app

import (
	"os"
	"path/filepath"
	"testing"
)

// A second launch passes its arguments on; a file it was opened with is
// not a project folder, while a folder, relative to its working folder, is.
func TestSecondInstanceIgnoresFileArgument(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	if err := os.WriteFile(filepath.Join(wd, "shop.sqlite"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(wd, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
		ok   bool
	}{
		{nil, "", false},
		{[]string{"-flag"}, "", false},
		{[]string{"shop.sqlite"}, "", false},
		{[]string{filepath.Join(wd, "shop.sqlite")}, "", false},
		{[]string{"postgres://localhost/shop"}, "", false},
		{[]string{"project"}, filepath.Join(wd, "project"), true},
		{[]string{filepath.Join(wd, "project")}, filepath.Join(wd, "project"), true},
	} {
		got, ok := secondInstanceFolder(tc.args, wd)
		if got != tc.want || ok != tc.ok {
			t.Errorf("secondInstanceFolder(%q) = %q, %v; want %q, %v", tc.args, got, ok, tc.want, tc.ok)
		}
	}
}
