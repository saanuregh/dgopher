package query

import (
	"strings"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// named is where the control of that name shows.
func named(t *testing.T, tt *ui.Tester, name string) ui.Rect {
	t.Helper()
	info, ok := tt.AccessNamed(name)
	if !ok {
		t.Fatalf("nothing is named %q", name)
	}
	return info.Bounds
}

// The editor's toolbar reads as a sentence: where the statement runs,
// then what runs it, then what changes the view. Production is named
// beside Run, not only at the far end of the window.
func TestEditorToolbarStartsWithTheConnection(t *testing.T) {
	t.Parallel()
	_, tt, _, _ := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:", Env: db.Production}, 1000, 700, "SELECT 1")
	tt.Frame()
	order := []string{"Runs on lite, Production", "Disconnect", "Run", "Run Script", "Explain", "More ways to explain", "Format", "Commit", "Roll Back", "Notebook", "AI Chat"}
	at := float32(-1)
	for _, name := range order {
		r := named(t, tt, name)
		if r.X <= at {
			t.Errorf("%s at %v is not after what comes before it, at %v", name, r.X, at)
		}
		at = r.X
	}
	if !tt.HasText("Production") {
		t.Error("the environment is not written beside Run")
	}
	for _, gone := range []string{"Save As", "Analyze"} {
		if _, ok := tt.AccessNamed(gone); ok {
			t.Errorf("%s still takes room in the toolbar", gone)
		}
	}
	testutil.Snapshot(t, tt, "editor-toolbar-production")
}

// Commit and Roll Back keep their place in the toolbar under manual
// commit, unavailable until a transaction is open: nothing slides in over
// the editor when one opens.
func TestCommitAndRollBackKeepTheirSlots(t *testing.T) {
	t.Parallel()
	_, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:", Commit: db.CommitManual}, 1000, 700,
		"create table t (id integer);\ninsert into t values (1);")
	tt.Frame()
	editor := named(t, tt, "SQL editor")
	commit, _ := tt.AccessNamed("Commit")
	if !commit.Disabled || !commit.Focusable {
		t.Fatalf("with no transaction, Commit is disabled %v, focusable %v", commit.Disabled, commit.Focusable)
	}
	q.Run(RunScript)
	testutil.WaitFor(t, tt, "the transaction", func() bool { return !q.Running && q.Tx == db.TxOpen })
	tt.Frame()
	tt.Frame()
	if after := named(t, tt, "SQL editor"); after != editor {
		t.Errorf("the editor moved from %v to %v as the transaction opened", editor, after)
	}
	open, _ := tt.AccessNamed("Commit")
	if open.Disabled || open.Bounds != commit.Bounds {
		t.Errorf("with a transaction open, Commit is disabled %v, at %v from %v", open.Disabled, open.Bounds, commit.Bounds)
	}
	testutil.Snapshot(t, tt, "editor-toolbar-transaction")
	if err := tt.Click("Roll Back"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.Running && q.Tx == db.TxNone })
}

// A connection that commits each statement shows no Commit: it would
// never have anything to commit.
func TestAutoCommitShowsNoCommit(t *testing.T) {
	t.Parallel()
	_, tt, _, _ := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1000, 700, "SELECT 1")
	tt.Frame()
	if _, ok := tt.AccessNamed("Commit"); ok {
		t.Error("Commit shows under auto-commit with no transaction open")
	}
}

// In a narrow pane, as one of a split, the toolbar gives up Format and
// Explain to its overflow menu before where the statement runs, Run, or
// the switches of the view.
func TestNarrowEditorKeepsTheConnectionInSight(t *testing.T) {
	t.Parallel()
	_, tt, _, _ := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:", Env: db.Production}, 520, 700, "SELECT 1")
	tt.Frame()
	tt.Frame()
	for _, name := range []string{"Runs on lite, Production", "Run", "Commit", "Roll Back", "Notebook", "AI Chat"} {
		r := named(t, tt, name)
		if r.W == 0 || r.X < 0 || r.X+r.W > 520 {
			t.Errorf("%s at %v is not in the 520 px pane", name, r)
		}
	}
	testutil.Snapshot(t, tt, "editor-toolbar-narrow")
}

// The toolbar's Run button stays mounted in place across Run -> Stop ->
// Stopping… and during early cloud-file sizing (focusable via Unavailable so
// keyboard users can reach its tooltip), in both script and notebook views.
func TestRunStopMorphPreservesKey(t *testing.T) {
	t.Parallel()
	for _, notebook := range []bool{false, true} {
		name := "script"
		wantRun := "Run"
		if notebook {
			name = "notebook"
			wantRun = "Run Cell"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, tt, _, q := openEditor(t, db.Config{ID: sizingTestConn, Name: sizingTestConn, Engine: db.SQLite, Database: ":memory:"}, 1100, 700, cloudRead+";\n")
			if notebook {
				q.ToggleNotebook()
				tt.Frame()
			}
			tt.Frame()
			idle, ok := tt.AccessNamed(wantRun)
			if !ok || idle.Disabled || !idle.Focusable {
				t.Fatalf("idle %q: ok=%v info=%+v", wantRun, ok, idle)
			}

			// Early cloud-file sizing keeps the button focusable (Unavailable) with
			// its tooltip instead of raw Disabled(true).
			started, release := slowSizing(t, h)
			if notebook {
				q.nb.runCell(q.nb.cells[0])
			} else {
				q.Run(RunStatement)
			}
			<-started
			tt.Frame()
			sizing, ok := tt.AccessNamed(wantRun)
			if !ok || !sizing.Disabled || !sizing.Focusable || !sizing.Busy || !strings.Contains(sizing.Description, sizingTooltip) {
				t.Fatalf("early sizing %q: ok=%v info=%+v", wantRun, ok, sizing)
			}
			if sizing.Bounds.X != idle.Bounds.X || sizing.Bounds.Y != idle.Bounds.Y {
				t.Errorf("button moved on sizing: idle=%v sizing=%v", idle.Bounds, sizing.Bounds)
			}
			q.scan.cancel()
			release()
			tt.Frame()

			// Running past Lasted morphs the same keyed button to Stop, and stopping
			// morphs it to focusable Unavailable Stopping….
			q.Running = true
			q.StartedAt = h.Now().Add(-time.Second)
			q.cancel = func() {}
			q.bumpRun()
			tt.Frame()
			tt.Frame()
			stop, ok := tt.AccessNamed("Stop")
			if !ok || stop.Disabled || !stop.Focusable {
				t.Fatalf("Stop: ok=%v info=%+v", ok, stop)
			}
			if stop.Bounds.X != idle.Bounds.X || stop.Bounds.Y != idle.Bounds.Y {
				t.Errorf("button moved on Stop morph: idle=%v stop=%v", idle.Bounds, stop.Bounds)
			}

			// Focus the button before clicking Stop to confirm the same mounted
			// button stays alive (does not lose focus on teardown/remount).
			if err := tt.Focus("Stop"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			q.stop()
			tt.Frame()
			tt.Frame()
			stopping, ok := tt.AccessNamed("Stopping…")
			if !ok || !stopping.Disabled || !stopping.Focusable || !stopping.Focused {
				t.Fatalf("Stopping… lost focus or focusability (remounted): ok=%v info=%+v", ok, stopping)
			}
			if stopping.Bounds.X != idle.Bounds.X || stopping.Bounds.Y != idle.Bounds.Y {
				t.Errorf("button moved on Stopping… morph: idle=%v stopping=%v", idle.Bounds, stopping.Bounds)
			}

			// Ending the run morphs the same mounted button back to Run/Run Cell,
			// preserving focus.
			q.Running = false
			q.stopping = false
			q.cancel = nil
			q.bumpRun()
			tt.Frame()
			tt.Frame()
			back, ok := tt.AccessNamed(wantRun)
			if !ok || back.Disabled || !back.Focused {
				t.Fatalf("back to %q lost focus (remounted): ok=%v info=%+v", wantRun, ok, back)
			}
		})
	}
}
