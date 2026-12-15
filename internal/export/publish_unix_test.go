//go:build !windows

package export

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCopyNoOverwriteFallback(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "stage.bin")
	if err := os.WriteFile(src, []byte("exported-payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("copies new file with 0600 mode", func(t *testing.T) {
		dst := filepath.Join(dir, "fresh.bin")
		if err := copyNoOverwrite(src, dst); err != nil {
			t.Fatalf("copyNoOverwrite: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "exported-payload" {
			t.Fatalf("got %q, want %q", got, "exported-payload")
		}
		info, err := os.Stat(dst)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("mode %o, want 0600", info.Mode().Perm())
		}
	})

	t.Run("refuses existing file without modifying it", func(t *testing.T) {
		dst := filepath.Join(dir, "existing.bin")
		if err := os.WriteFile(dst, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := copyNoOverwrite(src, dst)
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("err=%v, want errors.Is(_, os.ErrExist)", err)
		}
		if got, err := os.ReadFile(dst); err != nil || string(got) != "keep" {
			t.Fatalf("existing file changed: got %q, err=%v", got, err)
		}
	})

	t.Run("refuses dangling symlink without creating target", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "should-not-exist")
		dst := filepath.Join(dir, "dangling.bin")
		if err := os.Symlink(outside, dst); err != nil {
			t.Skip(err)
		}
		err := copyNoOverwrite(src, dst)
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("err=%v, want errors.Is(_, os.ErrExist)", err)
		}
		if _, err := os.Lstat(outside); !os.IsNotExist(err) {
			t.Errorf("symlink target created: %v", err)
		}
	})
}
