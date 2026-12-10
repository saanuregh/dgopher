// Package sourcetree walks the app's source for the tests that check a
// rule across it. It imports nothing of the module, so any package's tests
// can use it.
package sourcetree

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Files calls fn with each Go file under the module's internal/ that is
// not a test's, or only those under the folders of internal/ given: its
// path from internal/, with slashes, and its source.
func Files(t testing.TB, fn func(rel string, src []byte), under ...string) {
	t.Helper()
	internal, err := internalDir()
	if err != nil {
		t.Fatal(err)
	}
	if len(under) == 0 {
		under = []string{"."}
	}
	for _, dir := range under {
		err := filepath.WalkDir(filepath.Join(internal, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(internal, path)
			if err != nil {
				return err
			}
			fn(filepath.ToSlash(rel), src)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Lines calls fn with each line of the files Files gives, numbered from 1.
func Lines(t testing.TB, fn func(rel string, n int, line string), under ...string) {
	t.Helper()
	Files(t, func(rel string, src []byte) {
		for i, line := range strings.Split(string(src), "\n") {
			fn(rel, i+1, line)
		}
	}, under...)
}

// internalDir is the module's internal/ folder: a test runs in its
// package's folder, under the folder that holds go.mod.
func internalDir() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(dir, "internal"), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod above %s", dir)
		}
		dir = parent
	}
}
