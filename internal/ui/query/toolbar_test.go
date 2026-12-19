package query

import (
	"math"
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

// runControl uses MorphToolButton across all 5 states (Idle, early sizing,
// post-300ms sizing Stop, running Stop with plan-reading tooltip, and busy
// Stopping…), and Tab.View reacts to live Settings changes via TrackSettings.
func TestRunControlMorphToolButton(t *testing.T) {
	t.Parallel()
	h, tt, _, q := openEditor(t, db.Config{ID: sizingTestConn, Name: sizingTestConn, Engine: db.SQLite, Database: ":memory:"}, 1100, 700, cloudRead+";\n")
	tt.Frame()

	// Idle state: enabled Run button with shortcut hint.
	idle, ok := tt.AccessNamed("Run")
	if !ok || idle.Disabled || !idle.Focusable || idle.Busy {
		t.Fatalf("idle Run: ok=%v info=%+v", ok, idle)
	}

	// Early sizing: unavailable, focusable, Busy=true.
	started, release := slowSizing(t, h)
	q.Run(RunStatement)
	<-started
	tt.Frame()
	early, ok := tt.AccessNamed("Run")
	if !ok || !early.Disabled || !early.Focusable || !early.Busy || !strings.Contains(early.Description, sizingTooltip) {
		t.Fatalf("early sizing: ok=%v info=%+v", ok, early)
	}

	// Post-300ms sizing: morphs to Stop with sizing label beside it; clicking cancels sizing.
	q.scan.sizingSince = h.Now().Add(-time.Second)
	q.bumpRun()
	tt.Frame()
	tt.Frame()
	sizingStop, ok := tt.AccessNamed("Stop")
	if !ok || sizingStop.Disabled || !sizingStop.Focusable || !tt.HasText(sizingLabel) {
		t.Fatalf("post-300ms sizing Stop: ok=%v info=%+v texts=%q", ok, sizingStop, tt.Texts())
	}
	if err := tt.Click("Stop"); err != nil {
		t.Fatal(err)
	}
	release()
	tt.Frame()
	tt.Frame()
	if q.scan.sizing {
		t.Fatal("clicking Stop during post-300ms sizing did not cancel sizing")
	}

	// Running past 300ms with readingPlan sets the plan-reading tooltip, and
	// Stopping… is busy, unavailable, and keeps focus on the same button.
	q.Running = true
	q.readingPlan = true
	q.StartedAt = h.Now().Add(-time.Second)
	q.cancel = func() {}
	q.bumpRun()
	tt.Frame()
	tt.Frame()
	stop, ok := tt.AccessNamed("Stop")
	if !ok || stop.Disabled || !strings.Contains(stop.Description, "Reading the plan…") {
		t.Fatalf("readingPlan Stop: ok=%v info=%+v", ok, stop)
	}
	if err := tt.Focus("Stop"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	q.stop()
	tt.Frame()
	tt.Frame()
	stopping, ok := tt.AccessNamed("Stopping…")
	if !ok || !stopping.Disabled || !stopping.Focusable || !stopping.Focused || !stopping.Busy {
		t.Fatalf("Stopping…: ok=%v info=%+v", ok, stopping)
	}
	q.Running = false
	q.readingPlan = false
	q.stopping = false
	q.cancel = nil
	q.bumpRun()
	tt.Frame()

	// Live Settings changes propagate via TrackSettings even to unmounted script editor.
	prevSize := q.script.State.Font.Size
	q.ToggleNotebook()
	tt.Frame()
	h.Settings().EditorFont = 17
	h.NotifySettingsChanged()
	tt.Frame()
	if q.script.State.Font.Size <= prevSize {
		t.Fatalf("script font size = %v after TrackSettings update, want > %v", q.script.State.Font.Size, prevSize)
	}
}

// Explain uses SplitToolButton so its action segment and menu chevron stay
// tightly coupled with a resting divider, clicking Explain runs Explain Plan,
// and clicking the chevron opens all three explain menu items.
func TestExplainSplitToolButtonInToolbar(t *testing.T) {
	t.Parallel()
	_, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1100, 700, "SELECT 1;")
	tt.SetDark(true)
	tt.Frame()

	explainText, ok1 := tt.Find("Explain")
	formatText, ok2 := tt.Find("Format")
	if !ok1 || !ok2 {
		t.Fatalf("missing toolbar labels: explain=%v format=%v texts=%q", ok1, ok2, tt.Texts())
	}
	explainInfo, ok := tt.AccessNamed("Explain")
	if !ok || !strings.Contains(explainInfo.Description, "Explain plan") {
		t.Fatalf("Explain access = (%+v, %v), want Description containing 'Explain plan'", explainInfo, ok)
	}
	arrowInfo, ok := tt.AccessNamed("More ways to explain")
	if !ok {
		t.Fatalf("missing split arrow 'More ways to explain'")
	}

	// Inner gap from Explain label to chevron must be tighter than outer gap to Format.
	innerGap := arrowInfo.Bounds.X - (explainText.X + explainText.W)
	outerGap := formatText.X - (arrowInfo.Bounds.X + arrowInfo.Bounds.W)
	if innerGap >= outerGap {
		t.Fatalf("Explain split inner gap (%.1f) should be tighter than outer gap to Format (%.1f)", innerGap, outerGap)
	}

	// Resting 1px divider is painted between the action button and chevron.
	img := tt.Image()
	divX := int(math.Round(float64(arrowInfo.Bounds.X - 1)))
	midY := int(math.Round(float64(arrowInfo.Bounds.Y + arrowInfo.Bounds.H/2)))
	if divPx, bgPx := img.RGBAAt(divX, midY), img.RGBAAt(divX-3, midY); divPx == bgPx {
		t.Fatalf("resting split divider not painted at (%d,%d): div=%+v same as bg=%+v", divX, midY, divPx, bgPx)
	}

	// Clicking Explain runs Explain Plan.
	if err := tt.Click("Explain"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "explain result", func() bool { return !q.Running && len(q.results) > 0 })

	// Clicking the chevron opens the menu with all three explain actions.
	if err := tt.Click("More ways to explain"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	menu := strings.Join(tt.Menu(), "|")
	for _, item := range []string{"Explain Plan", "Explain Analyze", "Preview Changes"} {
		if !strings.Contains(menu, item) {
			t.Fatalf("split menu missing %q; menu=%q", item, tt.Menu())
		}
	}
}
