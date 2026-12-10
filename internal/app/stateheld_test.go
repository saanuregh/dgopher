package app

import (
	"path/filepath"
	"sync"
	"testing"

	"dgopher/internal/project"
	"dgopher/internal/state"
	"dgopher/internal/testutil"
)

// firstApp marks the tests whose first app was started: that app's
// cleanup runs after every later one's.
var firstApp sync.Map

// checkStateReleased fails the test, on Windows, when a project's state
// file stays open for 2 s after every app the test started quit
// (testutil.StillOpen).
func checkStateReleased(t *testing.T, a *App) func() {
	_, later := firstApp.LoadOrStore(t, true)
	return func() {
		var dirs []string
		for _, p := range a.projects {
			dirs = append(dirs, p.Dir)
		}
		a.shutdown()
		if later {
			return
		}
		for _, dir := range dirs {
			if held := testutil.StillOpen(filepath.Join(dir, project.LocalDir, state.FileName)); held != "" {
				t.Error(held)
			}
		}
	}
}
