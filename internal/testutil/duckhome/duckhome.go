// Package duckhome gives a test its own home folder for DuckDB, which
// keeps extensions and saved secrets under ~/.duckdb: the test never
// reads or writes the user's.
package duckhome

import (
	"database/sql"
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
// links that cache into the new home.
func Isolate(t testing.TB, extensions ...string) string {
	t.Helper()
	home := t.TempDir()
	if len(extensions) > 0 {
		cache := cacheHome(t)
		installInto(t, cache, extensions)
		if err := os.MkdirAll(filepath.Join(home, ".duckdb"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(cache, ".duckdb", "extensions"), filepath.Join(home, ".duckdb", "extensions")); err != nil {
			t.Fatal(err)
		}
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
	cache := filepath.Join(dir, "dgopher-tests", "duckdb-home")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	return cache
}

type extKey struct{ dir, name string }

var (
	installedMu sync.Mutex
	installed   = map[extKey]bool{}
)

// installInto installs extensions into home/.duckdb/extensions, unless
// there already.
func installInto(t testing.TB, home string, extensions []string) {
	t.Helper()
	installedMu.Lock()
	defer installedMu.Unlock()
	extDir := filepath.Join(home, ".duckdb", "extensions")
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
