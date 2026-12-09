package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"dgopher/internal/project"
	"dgopher/internal/state"
)

// firstApp marks the tests whose first app was started: that app's
// cleanup runs after every later one's.
var firstApp sync.Map

// checkStateReleased fails the test, on Windows, when a project's state
// file stays open for 2 s after every app the test started quit, and
// lists the goroutines then in database/sql, which say whether this
// process holds it. Windows cannot remove a file still open, so the
// test's folders would not be removed either.
func checkStateReleased(t *testing.T, a *App) func() {
	_, later := firstApp.LoadOrStore(t, true)
	return func() {
		var dirs []string
		for _, p := range a.projects {
			dirs = append(dirs, p.Dir)
		}
		a.shutdown()
		if later || runtime.GOOS != "windows" {
			return
		}
		for _, dir := range dirs {
			path := filepath.Join(dir, project.LocalDir, state.FileName)
			if _, err := os.Stat(path); err != nil {
				continue
			}
			var err error
			for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				if err = os.Rename(path, path+".moved"); err == nil {
					os.Rename(path+".moved", path)
					break
				}
			}
			if err != nil {
				t.Errorf("%s still open 2 s after quitting: %v\n%s", path, err, sqlGoroutines())
			}
		}
	}
}

// sqlGoroutines are the stacks of the goroutines in database/sql or the
// SQLite driver.
func sqlGoroutines() string {
	buf := make([]byte, 1<<22)
	buf = buf[:runtime.Stack(buf, true)]
	var out []string
	for g := range strings.SplitSeq(string(buf), "\n\n") {
		if strings.Contains(g, "database/sql") || strings.Contains(g, "modernc.org/sqlite") {
			out = append(out, g)
		}
	}
	if len(out) == 0 {
		return "no goroutine in database/sql: another process holds it"
	}
	return strings.Join(out, "\n\n")
}
