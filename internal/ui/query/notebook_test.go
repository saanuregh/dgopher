package query

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// A notebook's text reads as its cells and writes back as it was; a
// script without cells reads as a cell for each statement, after its
// header.
func TestParseCells(t *testing.T) {
	t.Parallel()
	text := "-- connection: lite\n\n-- %%\nSELECT 1;\n\n-- %% [markdown]\n-- # Orders\n--\n-- by day\n\n-- %%\nSELECT 2;\nSELECT 3;\n"
	pre, cells := parseCells(text, sqltext.SQLite, sqltext.SplitOptions{})
	want := []cellSource{{Text: "SELECT 1;"}, {Markdown: true, Text: "# Orders\n\nby day", Tag: "[markdown]"}, {Text: "SELECT 2;\nSELECT 3;"}}
	if pre != "-- connection: lite\n\n" || !slices.Equal(cells, want) {
		t.Fatalf("preamble %q, cells %+v", pre, cells)
	}
	if back := joinCells(pre, cells); back != text {
		t.Fatalf("written back:\n%s", back)
	}

	pre, cells = parseCells("-- connection: lite\n\n-- the first\nSELECT 1;\n\nSELECT 2;\n", sqltext.SQLite, sqltext.SplitOptions{})
	want = []cellSource{{Text: "-- the first\nSELECT 1;"}, {Text: "SELECT 2;"}}
	if pre != "-- connection: lite\n\n" || !slices.Equal(cells, want) {
		t.Fatalf("preamble %q, cells %+v", pre, cells)
	}
	if !HasCells("x\n--%% [md]\n") || HasCells("SELECT '-- %%';") {
		t.Error("cells found wrong")
	}
}

// Cells run on the editor's one session, each keeping its own results;
// Run All runs them in order; the file holds the cells as SQL.
func TestNotebookRuns(t *testing.T) {
	t.Parallel()
	text := "-- %%\nCREATE TEMP TABLE n AS SELECT 41 AS answer;\n\n-- %% [markdown]\n-- # Notes\n\n-- %%\nSELECT answer + 1 AS next FROM n;\n"
	_, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1100, 900, text)
	q.ToggleNotebook()
	tt.Frame()
	if !q.Notebook() || len(q.nb.cells) != 3 || !q.nb.cells[1].markdown {
		t.Fatalf("cells %d", len(q.nb.cells))
	}
	testutil.WaitFor(t, tt, "the Markdown", func() bool { return tt.HasText("Notes") })
	if q.nb.cells[0].ed.Run != nil {
		t.Fatal("a cell shows a run button by each statement besides its own")
	}
	q.nb.runCells(q.nb.cells)
	testutil.WaitFor(t, tt, "both cells' runs", func() bool {
		return !q.Running && len(q.nb.queue) == 0 && q.nb.cells[2].count == 2
	})
	testutil.WaitFor(t, tt, "the second's rows", func() bool { return tt.HasText("42") })
	first := q.nb.cells[0].set.results
	last := q.nb.cells[2].set.results
	if len(first) != 1 || first[0].rowsMode || len(last) != 1 || !last[0].rowsMode {
		t.Fatalf("first %d results, last %d", len(first), len(last))
	}
	if q.nb.cells[0].count != 1 || !tt.HasText("[1]") || !tt.HasText("[2]") {
		t.Fatalf("counts %d %d", q.nb.cells[0].count, q.nb.cells[2].count)
	}
	testutil.Snapshot(t, tt, "notebook")

	// A cell typed into changes the file's text, the cells kept as SQL.
	q.nb.cells[2].ed.SetText("SELECT answer * 2 AS twice FROM n;")
	tt.Frame()
	if got := q.FileText(); !strings.Contains(got, "-- %%\nSELECT answer * 2 AS twice FROM n;\n") || !strings.Contains(got, "-- %% [markdown]\n-- # Notes") {
		t.Fatalf("file text:\n%s", got)
	}
	// Run in place: the first cell's results stay as they were.
	q.nb.focusCell(q.nb.cells[2])
	testutil.WaitFor(t, tt, "the cell's focus", func() bool { return q.nb.cells[2].ed.HasFocus() })
	tt.Key(ui.Shift, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the rerun", func() bool { return !q.Running && tt.HasText("82") })
	if len(q.nb.cells) != 4 || q.nb.focused != q.nb.cells[3] {
		t.Fatalf("no cell added after the last: %d cells", len(q.nb.cells))
	}
	if first := q.nb.cells[0].set.results; len(first) != 1 {
		t.Fatal("the first cell lost its results")
	}

	// Back to the script: the text is the cells'.
	q.ToggleNotebook()
	tt.Frame()
	if q.Notebook() || q.Editor != q.script || !strings.Contains(q.Editor.Text(), "-- %%\nSELECT answer * 2") {
		t.Fatalf("script %q", q.Editor.Text())
	}
}

// The file changing on disk reads the cells again.
func TestNotebookReadsAgain(t *testing.T) {
	t.Parallel()
	_, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1000, 700, "SELECT 1;\n\nSELECT 2;\n")
	q.ToggleNotebook()
	tt.Frame()
	if len(q.nb.cells) != 2 || q.FileText() != "-- view: notebook\n\nSELECT 1;\n\nSELECT 2;\n" {
		t.Fatalf("cells %d; the header does not name the view: %q", len(q.nb.cells), q.FileText())
	}
	q.setFileText("-- %%\nSELECT 3;\n")
	tt.Frame()
	if len(q.nb.cells) != 1 || q.nb.cells[0].ed.Text() != "SELECT 3;" {
		t.Fatalf("cells %d", len(q.nb.cells))
	}
}

// Run All goes past a cell with nothing to run; a run the user starts
// ends what Run All had left.
func TestNotebookRunAllSkipsComments(t *testing.T) {
	t.Parallel()
	text := "-- %%\nSELECT 1 AS one;\n\n-- %%\n-- a note alone\n\n-- %%\nSELECT 333 AS three;\n"
	_, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1100, 900, text)
	q.ToggleNotebook()
	tt.Frame()
	q.nb.runCells(q.nb.cells)
	testutil.WaitFor(t, tt, "the last cell's run", func() bool { return !q.Running && q.nb.cells[2].count > 0 })
	if len(q.nb.queue) != 0 || q.nb.running != nil {
		t.Fatalf("queue %d left", len(q.nb.queue))
	}
}

// What follows a cell's marker, as a title or jupytext's metadata, stays
// as the file had it, Markdown tag rebuilt from the cell's kind.
func TestCellTagsKept(t *testing.T) {
	t.Parallel()
	text := "-- %% Load users\nSELECT 1;\n\n-- %% [markdown] tags=[\"x\"]\n-- hi\n"
	pre, cells := parseCells(text, sqltext.SQLite, sqltext.SplitOptions{})
	if cells[0].Tag != "Load users" || !cells[1].Markdown || cells[1].Tag != `[markdown] tags=["x"]` {
		t.Fatalf("cells %+v", cells)
	}
	if back := joinCells(pre, cells); back != text {
		t.Fatalf("written back:\n%s", back)
	}
	// A cell changing kind: the tag follows, in jupytext's order.
	cells[0].Markdown, cells[1].Markdown = true, false
	if got := retag(cells[0].Tag, true) + " | " + retag(cells[1].Tag, false); got != `Load users [markdown] | tags=["x"]` {
		t.Fatalf("retagged %q", got)
	}
}

// The file read again keeps each cell's results with the SQL they came
// from: a cell put before the others takes none of theirs.
func TestReadAgainKeepsResultsWithTheirSQL(t *testing.T) {
	t.Parallel()
	_, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1100, 800, "-- %%\nSELECT 42 AS answer;\n")
	q.ToggleNotebook()
	tt.Frame()
	ran := q.nb.cells[0]
	q.nb.runCells(q.nb.cells)
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running && ran.count > 0 })
	q.setFileText("-- view: notebook\n\n-- %%\nSELECT 7 AS seven;\n\n-- %%\nSELECT 42 AS answer;\n")
	tt.Frame()
	if len(q.nb.cells) != 2 || q.nb.cells[1] != ran || q.nb.cells[0].count != 0 {
		t.Fatalf("cells %d; the run's cell moved to %d", len(q.nb.cells), q.nb.index(ran))
	}
}

// Run All tells of its end once, not once a cell.
func TestNotebookRunAllNotifiesOnce(t *testing.T) {
	t.Parallel()
	text := "-- %%\nSELECT 1;\n\n-- %%\nSELECT 2;\n\n-- %%\nSELECT 3;\n"
	a, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "Lite", Engine: db.SQLite, Database: ":memory:"}, 1100, 900, text)
	q.ToggleNotebook()
	tt.Frame()
	q.nb.runCells(q.nb.cells)
	testutil.WaitFor(t, tt, "the last cell's run", func() bool { return !q.Running && q.nb.cells[2].count > 0 })
	tt.Frame()
	if len(a.Notified) != 1 || a.Notified[0].Title != "Notebook finished" || !strings.Contains(a.Notified[0].Body, "3 cells") || a.Notified[0].Tab != q {
		t.Fatalf("notified %+v", a.Notified)
	}
	if !q.nb.allStartedAt.IsZero() {
		t.Fatal("Run All still marked as running")
	}
}

// Disconnecting a notebook drops every cell's changes not applied and
// closes every cell's cursor, not only those of the cell last run: the
// transaction they were on rolled back with the session.
func TestNotebookDisconnectClosesEveryCellsResults(t *testing.T) {
	t.Parallel()
	var setup []string
	setup = append(setup, "CREATE TABLE m (id INTEGER PRIMARY KEY, label TEXT)")
	for i := 1; i <= 300; i++ {
		setup = append(setup, fmt.Sprintf("INSERT INTO m VALUES (%d, 'm %d')", i, i))
	}
	a, tt, q, _ := numbersEditor(t, 300, "-- %%\nSELECT * FROM n;\n\n-- %%\nSELECT * FROM m;\n", setup...)
	a.Settings().PageSize = 50
	q.ToggleNotebook()
	tt.Frame()
	first, second := q.nb.cells[0], q.nb.cells[1]
	q.nb.runCells([]*cell{first})
	testutil.WaitFor(t, tt, "the first cell's run", func() bool { return !q.Running && first.count > 0 })
	waitEditable(t, tt, q)
	editCell(t, tt, "row 2", "edited")
	q.nb.runCells([]*cell{second})
	testutil.WaitFor(t, tt, "the second cell's run", func() bool { return !q.Running && second.count > 0 })
	waitEditable(t, tt, q)
	editCell(t, tt, "m 2", "edited")
	firstResults := first.set.results
	secondResults := second.set.results
	if len(firstResults) != 1 || len(secondResults) != 1 {
		t.Fatalf("results %d and %d", len(firstResults), len(secondResults))
	}
	results := append(firstResults, secondResults...)
	for i, r := range results {
		if r.view.PendingCount() != 1 {
			t.Fatalf("cell %d: %d pending changes before the disconnect", i+1, r.view.PendingCount())
		}
	}
	if secondResults[0].view.Done() {
		t.Fatal("the second cell's rows were all read at once")
	}

	q.Disconnected()
	testutil.WaitFor(t, tt, "every cursor closed", func() bool {
		return !slices.ContainsFunc(results, func(r *result) bool { return r.view.HoldsCursor() })
	})
	for i, r := range results {
		if n := r.view.PendingCount(); n != 0 || !r.view.Done() {
			t.Errorf("cell %d after the disconnect: %d pending changes, done %v", i+1, n, r.view.Done())
		}
	}
}

// Each cell keeps its own results, the one in front and its messages as
// another cell's become the tab's, and has them back as its own do.
func TestNotebookBindingKeepsEachCellsResults(t *testing.T) {
	t.Parallel()
	text := "-- %%\nSELECT 1 AS one;\nSELECT 2 AS two;\n\n-- %%\nCREATE TEMP TABLE kept (x INTEGER);\n"
	_, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1100, 900, text)
	q.ToggleNotebook()
	tt.Frame()
	first, second := q.nb.cells[0], q.nb.cells[1]
	q.nb.runCells([]*cell{first})
	testutil.WaitFor(t, tt, "the first cell's run", func() bool { return !q.Running && first.count > 0 })
	q.resultIdx = 0
	firstResults, firstMessages := first.set.results, first.set.messages
	if len(firstResults) != 2 || len(firstMessages) == 0 {
		t.Fatalf("first cell: %d results, %d messages", len(firstResults), len(firstMessages))
	}
	q.nb.runCells([]*cell{second})
	testutil.WaitFor(t, tt, "the second cell's run", func() bool { return !q.Running && second.count > 0 })
	tt.Frame()
	secondResults, secondMessages := second.set.results, second.set.messages
	if q.nb.bound != second || len(secondMessages) == 0 || slices.Equal(secondMessages, firstMessages) {
		t.Fatalf("second cell: bound %v, %d messages", q.nb.bound == second, len(secondMessages))
	}
	if results, idx, messages := first.set.results, first.set.resultIdx, first.set.messages; !slices.Equal(results, firstResults) || idx != 0 || !slices.Equal(messages, firstMessages) {
		t.Fatalf("the first cell's results changed with the second's run: %d results at %d, %d messages", len(results), idx, len(messages))
	}
	q.nb.bindCell(first)
	if !slices.Equal(q.results, firstResults) || q.resultIdx != 0 || !slices.Equal(q.messages, firstMessages) {
		t.Fatalf("bound again, the tab has %d results at %d, %d messages", len(q.results), q.resultIdx, len(q.messages))
	}
	if results, messages := second.set.results, second.set.messages; !slices.Equal(results, secondResults) || !slices.Equal(messages, secondMessages) {
		t.Fatalf("the second cell lost its results: %d results, %d messages", len(results), len(messages))
	}
	if all := q.allResults(); len(all) != len(firstResults)+len(secondResults) {
		t.Fatalf("all results %d", len(all))
	}
}

// Leaving notebook view or changing a cell's kind settles pending grid edits
// before releasing results; ToggleNotebook also refuses while a run is active.
func TestNotebookToggleAndChangeSettlePending(t *testing.T) {
	t.Parallel()
	a, tt, q, _ := numbersEditor(t, 3,
		"-- %%\nSELECT * FROM n;\n\n-- %%\nSELECT * FROM m;\n",
		"CREATE TABLE m (id INTEGER PRIMARY KEY, label TEXT)",
		"INSERT INTO m VALUES (1, 'm 1'), (2, 'm 2')",
	)
	q.ToggleNotebook()
	tt.Frame()
	first, second := q.nb.cells[0], q.nb.cells[1]
	q.nb.runCells([]*cell{first})
	testutil.WaitFor(t, tt, "first cell", func() bool { return !q.Running && first.count > 0 })
	waitEditable(t, tt, q)
	editCell(t, tt, "row 2", "edited")

	// Running the second cell binds it, leaving the first cell's pending edit in otherResults.
	q.nb.runCells([]*cell{second})
	testutil.WaitFor(t, tt, "second cell", func() bool { return !q.Running && second.count > 0 })
	waitEditable(t, tt, q)
	if q.nb.bound != second || first.set.results[0].view.PendingCount() != 1 {
		t.Fatalf("bound=%v, first pending=%d", q.nb.bound == second, first.set.results[0].view.PendingCount())
	}

	// ToggleNotebook asks before discarding non-bound cell's pending edit.
	q.ToggleNotebook()
	if a.Pending == nil || !q.Notebook() {
		t.Fatalf("ToggleNotebook did not settle pending edits: pending=%v, notebook=%v", a.Pending, q.Notebook())
	}
	a.Pending.Cancel()
	a.Pending = nil
	if !q.Notebook() || first.set.results[0].view.PendingCount() != 1 {
		t.Fatalf("Cancel closed notebook or dropped edit: notebook=%v, pending=%d", q.Notebook(), first.set.results[0].view.PendingCount())
	}

	// changeCell settles pending edits on the cell before changing its kind.
	q.nb.changeCell(first, true)
	if a.Pending == nil || q.nb.cells[0].markdown {
		t.Fatalf("changeCell did not settle pending edits: pending=%v, markdown=%v", a.Pending, q.nb.cells[0].markdown)
	}
	a.Pending.Cancel()
	a.Pending = nil
	if q.nb.cells[0].markdown || first.set.results[0].view.PendingCount() != 1 {
		t.Fatalf("Cancel changed cell or dropped edit: markdown=%v, pending=%d", q.nb.cells[0].markdown, first.set.results[0].view.PendingCount())
	}

	// Discarding pending edit lets changeCell proceed.
	q.nb.changeCell(first, true)
	if a.Pending == nil {
		t.Fatal("changeCell did not ask on retry")
	}
	a.Pending.Discard()
	a.Pending = nil
	if !q.nb.cells[0].markdown {
		t.Fatal("changeCell did not change cell to Markdown after Discard")
	}
	tt.Frame()

	// Edit the second cell, bind a third cell, then check Running guard and Discard on ToggleNotebook.
	editCell(t, tt, "m 2", "edited-m")
	if second.set.results[0].view.PendingCount() != 1 {
		t.Fatalf("expected 1 pending edit on second cell, got %d", second.set.results[0].view.PendingCount())
	}
	third := q.nb.addCell(len(q.nb.cells), false, "SELECT 1 AS ok;")
	q.nb.runCells([]*cell{third})
	testutil.WaitFor(t, tt, "third cell", func() bool { return !q.Running && third.count > 0 })

	// ToggleNotebook while running refuses without leaving notebook mode.
	q.Running = true
	q.ToggleNotebook()
	q.Running = false
	if !q.Notebook() || !slices.ContainsFunc(q.messages, func(m message) bool {
		return m.text == "The view changes once the run ends."
	}) {
		t.Fatalf("ToggleNotebook while Running: notebook=%v messages=%+v", q.Notebook(), q.messages)
	}

	q.ToggleNotebook()
	if a.Pending == nil || !q.Notebook() {
		t.Fatalf("ToggleNotebook did not ask for second cell edit: pending=%v, notebook=%v", a.Pending, q.Notebook())
	}
	a.Pending.Discard()
	a.Pending = nil
	if q.Notebook() || q.Editor != q.script {
		t.Fatalf("ToggleNotebook did not return to script after Discard: notebook=%v", q.Notebook())
	}
}

// Refreshing a write result in a notebook binds that result's cell, refuses
// mismatched header connections, and routes through cloud scan sizing and
// production plan/scan guards.
func TestRerunBindsCellAndRunsGuards(t *testing.T) {
	t.Run("notebook cell binding", func(t *testing.T) {
		t.Parallel()
		a, tt, q, _ := numbersEditor(t, 2,
			"-- %%\nINSERT INTO n (label) VALUES ('from-c0') RETURNING id, label;\n\n-- %%\nSELECT * FROM n;\n")
		q.ToggleNotebook()
		tt.Frame()
		first, second := q.nb.cells[0], q.nb.cells[1]
		q.nb.runCells([]*cell{first})
		testutil.WaitFor(t, tt, "first cell", func() bool { return !q.Running && first.count == 1 })
		res0 := first.set.results[0]
		q.nb.runCells([]*cell{second})
		testutil.WaitFor(t, tt, "second cell", func() bool { return !q.Running && second.count == 2 })
		res1 := second.set.results[0]
		if q.nb.bound != second {
			t.Fatalf("expected second cell bound")
		}

		// Refresh cell 0's result (first Refresh button in notebook view).
		if err := tt.Click("Refresh"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if a.Confirm == nil || !strings.Contains(a.Confirm.Preview, "INSERT") {
			t.Fatalf("expected confirm for cell 0 INSERT, got %+v", a.Confirm)
		}
		confirm := a.Confirm
		a.Confirm = nil
		confirm.OnConfirm()
		testutil.WaitFor(t, tt, "cell 0 refresh", func() bool { return !q.Running && first.count == 3 })
		if q.nb.bound != first {
			t.Fatalf("expected cell 0 to be bound after its refresh")
		}
		if len(first.set.results) != 1 || first.set.results[0] == res0 {
			t.Fatalf("cell 0 result was not replaced: %+v", first.set.results)
		}
		if len(second.set.results) != 1 || second.set.results[0] != res1 {
			t.Fatalf("cell 1 result was clobbered by cell 0 refresh")
		}
	})

	t.Run("refuses another connection", func(t *testing.T) {
		t.Parallel()
		a, tt, q, _ := numbersEditor(t, 2, "INSERT INTO n (label) VALUES ('x') RETURNING id, label")
		runWith(t, tt, q, "INSERT", RunStatement)
		q.Editor.SetText("-- connection: other\nINSERT INTO n (label) VALUES ('x') RETURNING id, label")
		tt.Frame()
		if err := tt.Click("Refresh"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if a.Confirm != nil || q.Running || len(a.Errors) == 0 {
			t.Fatalf("rerun did not refuse mismatched connection: confirm=%+v running=%v errors=%q", a.Confirm, q.Running, a.Errors)
		}
	})

	t.Run("production plan scan guard", func(t *testing.T) {
		a, tt, _, q := openEditor(t, bigTable(t), 1000, 700, "UPDATE big SET id = id WHERE id % 7 = 3 RETURNING id")
		a.Settings().ScanLimit = 1000
		runAtStart(tt, q)
		testutil.WaitFor(t, tt, "initial confirm", func() bool { return a.Confirm != nil })
		c := a.Confirm
		c.Answered = true
		c.Open.Set(false)
		a.Confirm = nil
		c.OnConfirm()
		testutil.WaitFor(t, tt, "initial run", func() bool { return !q.Running && len(q.results) == 1 && q.results[0].view != nil })

		a.Events = nil
		if err := tt.Click("Refresh"); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "refresh confirm", func() bool { return a.Confirm != nil })
		r := a.Confirm
		if !sentWithPurpose(a, purposeScanCheck) {
			t.Fatalf("rerun bypassed production plan scan check: events %+v", a.Events)
		}
		if !slices.Contains(r.Reasons, scanReason) {
			t.Fatalf("rerun confirm missing scan reason: %q", r.Reasons)
		}
		r.Answered = true
		r.Open.Set(false)
		a.Confirm = nil
		r.OnCancel()
		testutil.WaitFor(t, tt, "cancel", func() bool { return !q.Running })
	})

	t.Run("cloud scan sizing", func(t *testing.T) {
		t.Parallel()
		a, tt, q, _ := numbersEditor(t, 2, "INSERT INTO n (label) VALUES ('s3://lake/a.parquet') RETURNING id, label")
		runWith(t, tt, q, "INSERT", RunStatement)
		var estimates atomic.Int64
		a.cloudScan = &CloudScan{
			Limit:  100,
			Signer: func(string) (string, string) { return "", "" },
			Estimate: func(_ context.Context, urls []string) []ScanSize {
				estimates.Add(1)
				out := make([]ScanSize, len(urls))
				for i := range out {
					out[i] = ScanSize{Files: 1, Bytes: 500}
				}
				return out
			},
		}
		if err := tt.Click("Refresh"); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "cloud scan confirm", func() bool { return a.Confirm != nil })
		if estimates.Load() != 1 || !strings.Contains(a.Confirm.Title, "cloud files") {
			t.Fatalf("rerun bypassed cloud scan sizing: estimates=%d confirm=%+v", estimates.Load(), a.Confirm)
		}
	})
}

// Focusing another cell in a notebook updates the Parameters bar immediately
// and synchronizes Vim cursor/IME state across focused and unfocused cells.
func TestNotebookParamsTrackFocusedCell(t *testing.T) {
	t.Parallel()
	text := "-- %%\nSELECT :first;\n\n-- %%\nSELECT :second;\n"
	a, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1100, 900, text)
	q.ToggleNotebook()
	tt.Frame()
	if len(q.nb.cells) != 2 {
		t.Fatalf("cells %d", len(q.nb.cells))
	}
	if !tt.HasText(":first") || tt.HasText(":second") {
		t.Fatalf("cell 0 params bar wrong: %q", tt.Texts())
	}

	// Focusing cell 2 updates Parameters bar via q.bumpNB() immediately.
	q.nb.focusCell(q.nb.cells[1])
	tt.Frame()
	if !tt.HasText(":second") || tt.HasText(":first") {
		t.Fatalf("cell 1 params bar stuck on cell 1: %q", tt.Texts())
	}

	// Turning Vim on and switching focus refreshes cursor shape and IME; turning
	// Vim off clears both focused and unfocused cells.
	a.Settings().Vim = true
	a.SaveSettings()
	tt.Frame()
	if q.nb.cells[1].ed.Vim == nil || q.nb.cells[1].ed.State.CursorShape != code.CursorBlock || !q.nb.cells[1].ed.State.NoInputMethod {
		t.Fatalf("cell 1 vim not active: vim=%v cursor=%v noIME=%v", q.nb.cells[1].ed.Vim != nil, q.nb.cells[1].ed.State.CursorShape, q.nb.cells[1].ed.State.NoInputMethod)
	}
	q.nb.focusCell(q.nb.cells[0])
	tt.Frame()
	if q.nb.cells[0].ed.Vim == nil || q.nb.cells[0].ed.State.CursorShape != code.CursorBlock || !q.nb.cells[0].ed.State.NoInputMethod {
		t.Fatalf("cell 0 vim not refreshed on focusCell: vim=%v cursor=%v noIME=%v", q.nb.cells[0].ed.Vim != nil, q.nb.cells[0].ed.State.CursorShape, q.nb.cells[0].ed.State.NoInputMethod)
	}
	a.Settings().Vim = false
	a.SaveSettings()
	tt.Frame()
	for i, cl := range q.nb.cells {
		if cl.ed.Vim != nil || cl.ed.State.CursorShape != code.CursorBar || cl.ed.State.NoInputMethod {
			t.Errorf("cell %d kept stale Vim state after disabling Vim: vim=%v cursor=%v noIME=%v", i, cl.ed.Vim != nil, cl.ed.State.CursorShape, cl.ed.State.NoInputMethod)
		}
	}
}

// Non-empty Markdown cells stay in view mode on load, auto-focus when clicked
// into edit mode, exit on Escape and Cmd+Enter, and resize live with SQL cells
// and cell results when Settings font sizes change.
func TestNotebookMarkdownAutoFocusAndLiveHeight(t *testing.T) {
	t.Parallel()
	text := "-- %%\nSELECT 1 AS a;\n\n-- %% [markdown]\n-- # Title\n-- line 2\n-- line 3\n"
	a, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1100, 900, text)
	q.ToggleNotebook()
	tt.Frame()
	if len(q.nb.cells) != 2 || !q.nb.cells[1].markdown {
		t.Fatalf("cells %d", len(q.nb.cells))
	}
	sqlCell, mdCell := q.nb.cells[0], q.nb.cells[1]
	// Initial file load must not auto-edit or steal focus to the Markdown cell.
	if mdCell.editing || mdCell.wantFocus {
		t.Fatalf("markdown cell entered edit mode on load: editing=%v wantFocus=%v", mdCell.editing, mdCell.wantFocus)
	}
	testutil.WaitFor(t, tt, "markdown rendered", func() bool { return tt.HasText("Title") })

	// Click once to focus, click again to enter edit mode: non-empty Markdown
	// cell must auto-focus its TextArea.
	if err := tt.Click("Markdown cell: click to edit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if mdCell.editing {
		t.Fatal("first click on unfocused markdown cell should only focus it")
	}
	if err := tt.Click("Markdown cell: click to edit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if !mdCell.editing {
		t.Fatal("second click did not enter Markdown edit mode")
	}
	mdInfo, ok := tt.AccessByRole(ui.RoleTextField, "Markdown")
	if !ok || !mdInfo.Focused {
		t.Fatalf("non-empty Markdown TextArea did not auto-focus: ok=%v info=%+v", ok, mdInfo)
	}

	// Escape exits Markdown edit mode cleanly.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if mdCell.editing {
		t.Fatal("Escape did not exit Markdown edit mode")
	}

	// Re-enter edit mode and verify Cmd+Enter exits cleanly.
	if err := tt.Click("Markdown cell: click to edit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	mdInfo, ok = tt.AccessByRole(ui.RoleTextField, "Markdown")
	if !mdCell.editing || !ok || !mdInfo.Focused {
		t.Fatalf("re-entering Markdown edit mode did not focus TextArea: editing=%v ok=%v focused=%v", mdCell.editing, ok, mdInfo.Focused)
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if mdCell.editing {
		t.Fatal("Cmd+Enter did not exit Markdown edit mode")
	}

	// Re-enter edit mode, run SQL cell to mount a result grid, then bump
	// EditorFont and GridFont via SaveSettings and verify live height updates.
	q.nb.runCells([]*cell{sqlCell})
	testutil.WaitFor(t, tt, "sql cell run", func() bool { return !q.Running && sqlCell.count == 1 && tt.HasText("1") })
	q.nb.focusCell(mdCell)
	tt.Frame()
	if err := tt.Click("Markdown cell: click to edit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()

	sqlBefore, okS := tt.Find("SQL editor")
	mdBeforeInfo, okM := tt.AccessByRole(ui.RoleTextField, "Markdown")
	resBefore, okR := tt.Find("Results")
	if !okS || !okM || !okR {
		t.Fatalf("missing bounds: sql=%v md=%v res=%v", okS, okM, okR)
	}

	a.Settings().EditorFont = 22
	a.Settings().GridFont = 20
	a.SaveSettings()
	tt.Frame()
	tt.Frame()

	sqlAfter, _ := tt.Find("SQL editor")
	mdAfterInfo, _ := tt.AccessByRole(ui.RoleTextField, "Markdown")
	resAfter, _ := tt.Find("Results")
	if sqlAfter.H <= sqlBefore.H {
		t.Errorf("SQL cell height did not grow on EditorFont change: before=%v after=%v", sqlBefore.H, sqlAfter.H)
	}
	if mdAfterInfo.Bounds.H <= mdBeforeInfo.Bounds.H {
		t.Errorf("Markdown cell height did not grow on EditorFont change: before=%v after=%v", mdBeforeInfo.Bounds.H, mdAfterInfo.Bounds.H)
	}
	if resAfter.H <= resBefore.H {
		t.Errorf("Notebook result height did not grow on GridFont change: before=%v after=%v", resBefore.H, resAfter.H)
	}
}
