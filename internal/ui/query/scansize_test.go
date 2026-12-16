package query

import (
	"context"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

const (
	cloudRead      = "SELECT 's3://lake/a.parquet' AS url"
	localRead      = "SELECT 42 AS answer"
	sizingTooltip  = "Sizing cloud files…"
	sizingTestConn = "lite"
)

// slowSizing has the host size cloud files until release is closed, each
// file as small; started is told as each sizing starts.
func slowSizing(t *testing.T, h *fakeQueryHost) (started <-chan struct{}, release func()) {
	t.Helper()
	start, done := make(chan struct{}, 4), make(chan struct{})
	h.cloudScan = &CloudScan{
		Limit:  1 << 40,
		Signer: func(string) (string, string) { return "", "" },
		Estimate: func(_ context.Context, urls []string) []ScanSize {
			start <- struct{}{}
			<-done
			return make([]ScanSize, len(urls))
		},
	}
	closed := false
	release = func() {
		if !closed {
			closed = true
			close(done)
		}
	}
	t.Cleanup(release)
	return start, release
}

// While a run's cloud files are sized, no other run starts on the tab:
// Run is refused, and shows what the tab is doing; once sized, the run
// that asked goes on, alone.
func TestRunRefusedWhileSizing(t *testing.T) {
	t.Parallel()
	h, tt, _, q := openEditor(t, db.Config{ID: sizingTestConn, Name: sizingTestConn, Engine: db.SQLite, Database: ":memory:"}, 1100, 800,
		cloudRead+";\n"+localRead+";\n")
	started, release := slowSizing(t, h)
	testutil.SetCaret(tt, q.Editor, 0)
	q.Run(RunStatement)
	<-started
	tt.Frame()
	if run, ok := tt.AccessNamed("Run"); !ok || !run.Disabled || !strings.Contains(run.Description, sizingTooltip) {
		t.Errorf("Run while sizing: %+v", run)
	}
	testutil.SetCaret(tt, q.Editor, strings.Index(q.Editor.Text(), "SELECT 42"))
	q.Run(RunStatement)
	tt.Frame()
	if q.Running || ranTimes(h, localRead) != 0 || !testutil.HasTextContaining(tt, sizingRefusal) {
		t.Fatalf("a second run started while sizing: running %v, ran %d, %q", q.Running, ranTimes(h, localRead), tt.Texts())
	}
	release()
	testutil.WaitFor(t, tt, "the first run", func() bool { return ranTimes(h, cloudRead) == 1 && !q.Running })
	for range 3 {
		tt.Frame()
	}
	if ranTimes(h, localRead) != 0 || ranTimes(h, cloudRead) != 1 {
		t.Fatalf("ran %d and %d", ranTimes(h, cloudRead), ranTimes(h, localRead))
	}
}

// In a notebook, the cell whose run was sized gets its results, though
// another cell was run meanwhile.
func TestNotebookSizingRunsAskingCell(t *testing.T) {
	t.Parallel()
	h, tt, _, q := openEditor(t, db.Config{ID: sizingTestConn, Name: sizingTestConn, Engine: db.SQLite, Database: ":memory:"}, 1100, 900,
		"-- %%\n"+cloudRead+";\n\n-- %%\n"+localRead+";\n")
	q.ToggleNotebook()
	tt.Frame()
	if len(q.nb.cells) != 2 {
		t.Fatalf("cells %d", len(q.nb.cells))
	}
	started, release := slowSizing(t, h)
	q.nb.runCell(q.nb.cells[0])
	<-started
	q.nb.focusCell(q.nb.cells[1])
	q.Run(RunScript)
	tt.Frame()
	if ranTimes(h, localRead) != 0 {
		t.Fatal("the second cell ran while the first's files were sized")
	}
	release()
	testutil.WaitFor(t, tt, "the first cell's run", func() bool { return ranTimes(h, cloudRead) == 1 && !q.Running && q.nb.cells[0].count == 1 })
	first := q.nb.cells[0].set.results
	second := q.nb.cells[1].set.results
	if len(first) != 1 || len(second) != 0 || q.nb.cells[1].count != 0 {
		t.Fatalf("results: first %d, second %d (run %d)", len(first), len(second), q.nb.cells[1].count)
	}
}

// While a run's cloud files are sized, the tab shows it as it shows a
// run going on: a Stop, and what is being done.
func TestSizingShowsState(t *testing.T) {
	t.Parallel()
	h, tt, _, q := openEditor(t, db.Config{ID: sizingTestConn, Name: sizingTestConn, Engine: db.SQLite, Database: ":memory:"}, 1100, 800, cloudRead+";\n")
	started, _ := slowSizing(t, h)
	q.Run(RunStatement)
	<-started
	testutil.WaitFor(t, tt, "the sizing state", func() bool { return tt.HasText("Stop") && testutil.HasTextContaining(tt, sizingTooltip) })
	testutil.Snapshot(t, tt, "sizing")
}

// Stop, or Cancel Query's key, during the sizing ends it: the run does
// not start, and the tab is idle again.
func TestStopSizingDoesNotRun(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"button", "key"} {
		t.Run(how, func(t *testing.T) {
			h, tt, _, q := openEditor(t, db.Config{ID: sizingTestConn, Name: sizingTestConn, Engine: db.SQLite, Database: ":memory:"}, 1100, 800, cloudRead+";\n")
			started, release := slowSizing(t, h)
			q.Run(RunStatement)
			<-started
			testutil.WaitFor(t, tt, "Stop", func() bool { return tt.HasText("Stop") })
			if how == "button" {
				if err := tt.Click("Stop"); err != nil {
					t.Fatal(err)
				}
			} else {
				q.Editor.WantFocus = false
				tt.Key(0, ui.KeyEscape)
			}
			testutil.WaitFor(t, tt, "the sizing to end", func() bool { return !q.scan.sizing })
			release()
			for range 5 {
				tt.Frame()
			}
			if ranTimes(h, cloudRead) != 0 || q.Running || testutil.HasTextContaining(tt, sizingTooltip) {
				t.Fatalf("after Stop: ran %d, running %v, %q", ranTimes(h, cloudRead), q.Running, tt.Texts())
			}
		})
	}
}
