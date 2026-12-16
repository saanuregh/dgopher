package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/query"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Reading a table again with a change pending asks first, in the app's
// own dialog; Discard drops the change and reads the rows.
func TestPendingChangesDialog(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	a.openSample()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	cn := a.focusedWindow().tabs().At(0).(*query.Tab).Conn
	testutil.WaitFor(t, tt, "objects", func() bool { return cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] != nil })
	for _, o := range cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] {
		if o.Name == "orders" {
			a.OpenTable(cn, "", o, dataview.PageData)
		}
	}
	testutil.WaitFor(t, tt, "rows", func() bool { return testutil.HasTextContaining(tt, " rows") && tt.HasText("status") })
	h, _ := tt.Find("status")
	tt.ClickAt(ui.Point{X: h.X + 10, Y: h.Y + h.H + 12})
	tt.Key(0, ui.KeyF2)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("changed")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !tt.HasText("1 pending change") {
		t.Fatalf("no pending change: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyF5)
	tt.Frame()
	if !tt.HasText("Apply 1 pending change first?") {
		t.Fatalf("no question: %q", tt.Texts())
	}
	// The question come in: a dialog fades into its place.
	tt.Advance(time.Second)
	tt.Frame()
	testutil.Snapshot(t, tt, "pending-changes-dialog")
	if err := tt.Click("Discard"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the rows read again", func() bool { return !tt.HasText("1 pending change") && a.pending.Peek() == nil })
}

// Escape answers the pending-changes question as Cancel does: what asked
// is undone, nothing is applied or dropped.
func TestPendingChangesEscapeCancels(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	var answers []string
	a.AskPending(1, func() { answers = append(answers, "apply") }, func() { answers = append(answers, "discard") }, func() { answers = append(answers, "cancel") })
	tt.Frame()
	if !tt.HasText("Apply 1 pending change first?") {
		t.Fatalf("no question: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if len(answers) != 1 || answers[0] != "cancel" || a.pending.Peek() != nil {
		t.Fatalf("after Escape: answers %q, question %v", answers, a.pending.Peek())
	}
}

// Escape on a question to close leaves things as they are: it neither
// closes nor, with transactions open, commits or rolls them back.
func TestCloseQuestionEscapeClosesNothing(t *testing.T) {
	t.Parallel()
	for _, txs := range [][]txHolder{nil, {nil}} {
		a := newTestApp(t)
		tt := testutil.NewTester(t, a.viewMain, 1280, 800)
		closed := false
		a.closing.Set(&closeRequest{open: ui.NewSignal(true), title: "Close the tab?", reason: "Its work goes.", onClose: func() { closed = true }, txs: txs})
		tt.Frame()
		if !tt.HasText("Close the tab?") {
			t.Fatalf("no question: %q", tt.Texts())
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if closed || a.closing.Peek() != nil {
			t.Fatalf("after Escape with %d transactions: closed %v, question %v", len(txs), closed, a.closing.Peek())
		}
	}
}

// A run that drops two results with changes asks for each in turn: a
// Discard that asks the next question keeps it on screen, and the run
// starts after the last answer.
func TestPendingChangesOfTwoResults(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := writeSQL(t, "two.sqlite", "")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected && cn.DefaultSchema != "" })
	cn.DB().SQL.Exec("CREATE TABLE notes (id INTEGER PRIMARY KEY, title TEXT)")
	cn.DB().SQL.Exec("INSERT INTO notes (title) VALUES ('first'), ('second')")
	q := newAppEditor(t, a, tt, cn, "SELECT * FROM notes")
	edit := func(cell string) {
		t.Helper()
		testutil.WaitFor(t, tt, "an editable result", func() bool { return q.ResultEditable() && tt.HasText(cell) })
		r, _ := tt.Find(cell)
		tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		tt.Key(0, ui.KeyF2)
		tt.Key(ui.Cmd, ui.KeyA)
		tt.Type("changed")
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if !tt.HasText("1 pending change") {
			t.Fatalf("no pending change: %q", tt.Texts())
		}
	}
	testutil.SetCaret(tt, q.Editor, len(q.Editor.Text()))
	q.Run(query.RunStatement)
	edit("first")
	q.Run(query.RunNewTab)
	testutil.WaitFor(t, tt, "the second result", func() bool { _, ok := tt.Find("notes 2"); return !q.Running && ok })
	edit("second")
	q.Run(query.RunStatement)
	tt.Frame()
	for i := range 2 {
		if !tt.HasText("Apply 1 pending change first?") {
			t.Fatalf("question %d not shown: %q", i+1, tt.Texts())
		}
		if err := tt.Click("Discard"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	testutil.WaitFor(t, tt, "the run", func() bool { _, ok := tt.Find("notes 2"); return !q.Running && !ok && resultRows(tt, q, 2) })
}
