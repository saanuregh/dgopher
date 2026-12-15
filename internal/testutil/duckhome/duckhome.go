// Package duckhome gives a test its own home folder for DuckDB, which
// keeps extensions and saved secrets under ~/.duckdb: the test never
// reads or writes the user's.
package duckhome

import (
	"database/sql"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	_ "github.com/duckdb/duckdb-go/v2"
)

// Isolate points HOME (USERPROFILE on Windows) at an empty folder for
// the test, and returns it. With extensions named, it first installs
// them once into a cache shared by test runs (the user's cache folder,
// under dgopher-tests), which needs the network the first time, and
// links (or copies, when symlinks are unavailable) that cache into the
// new home.
func Isolate(t testing.TB, extensions ...string) string {
	t.Helper()
	home := t.TempDir()
	if len(extensions) > 0 {
		cache := cacheHome(t)
		prepareExtensions(t, cache, home, extensions)
	}
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
	return home
}

func cacheHome(t testing.TB) string {
	t.Helper()
	dir, err := os.UserCacheDir()
	if err != nil {
		t.Skipf("no cache folder for DuckDB's extensions: %v", err)
	}
	return filepath.Join(dir, "dgopher-tests", "duckdb-home")
}

type extKey struct{ dir, name string }

var (
	installedMu sync.Mutex
	installed   = map[extKey]bool{}
)

// lockInstall acquires the cross-process exclusive lock at <cache>/install.lock.
// The lock file is intentionally never removed: unlinking a flocked file allows
// another process to create and lock a different inode simultaneously.
func lockInstall(cache string) (func(), error) {
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(cache, "install.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}

// prepareExtensions installs extensions into cache/.duckdb/extensions and
// attaches them to home/.duckdb/extensions while holding the cross-process
// install lock, so concurrent test binaries neither race on extension installs
// nor observe a half-written directory.
func prepareExtensions(t testing.TB, cache, home string, extensions []string) {
	t.Helper()
	installedMu.Lock()
	defer installedMu.Unlock()

	unlock, err := lockInstall(cache)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	extDir := filepath.Join(cache, ".duckdb", "extensions")
	// installIntoLocked closes DuckDB before returning, so all handles are
	// closed before attachExtensions reads extDir and before unlock runs.
	installIntoLocked(t, extDir, extensions)

	if err := os.MkdirAll(filepath.Join(home, ".duckdb"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := attachExtensions(extDir, filepath.Join(home, ".duckdb", "extensions")); err != nil {
		t.Fatal(err)
	}
}

// installIntoLocked installs extensions into extDir unless already recorded.
// Caller must hold installedMu and install.lock.
func installIntoLocked(t testing.TB, extDir string, extensions []string) {
	t.Helper()
	if _, err := os.Stat(extDir); err != nil {
		for k := range installed {
			if k.dir == extDir {
				delete(installed, k)
			}
		}
	}
	var need []string
	for _, e := range extensions {
		if installed[extKey{extDir, e}] {
			continue
		}
		need = append(need, e)
	}
	if len(need) == 0 {
		return
	}
	d, err := sql.Open("duckdb", "?extension_directory="+filepath.ToSlash(extDir))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, e := range need {
		if _, err := d.Exec("INSTALL " + e); err != nil {
			t.Skipf("cannot install DuckDB's %s extension (offline?): %v", e, err)
		}
		installed[extKey{extDir, e}] = true
	}
}

func attachExtensions(src, dst string) error {
	if err := os.Symlink(src, dst); err == nil {
		return nil
	}
	return linkOrCopyDir(src, dst)
}

// linkOrCopyDir mirrors src into dst using hard links where supported and
// falling back to copying file contents (e.g. across devices). It stages into
// a sibling temporary directory and renames atomically so a failure leaves no
// partial dst behind.
func linkOrCopyDir(src, dst string) error {
	return linkOrCopyDirWith(src, dst, os.Link)
}

func linkOrCopyDirWith(src, dst string, link func(oldname, newname string) error) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("duckhome: %s is not a directory", src)
	}

	tmp, err := os.MkdirTemp(filepath.Dir(dst), filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(tmp)
		}
	}()

	realSrc, err := filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	seen := map[string]bool{realSrc: true}
	if err := walkLinkOrCopy(realSrc, tmp, link, seen); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	committed = true
	return nil
}

func walkLinkOrCopy(srcDir, dstDir string, link func(oldname, newname string) error, seen map[string]bool) error {
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			resolved, err := os.Stat(path)
			if err != nil {
				return err
			}
			if resolved.IsDir() {
				realDir, err := filepath.EvalSymlinks(path)
				if err != nil {
					return err
				}
				if seen[realDir] {
					return fmt.Errorf("duckhome: symlink cycle at %s", path)
				}
				if err := os.MkdirAll(target, 0o755); err != nil {
					return err
				}
				seen[realDir] = true
				defer delete(seen, realDir)
				return walkLinkOrCopy(realDir, target, link, seen)
			}
			return copyFile(path, target)
		}
		if err := link(path, target); err == nil {
			return nil
		}
		return copyFile(path, target)
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
