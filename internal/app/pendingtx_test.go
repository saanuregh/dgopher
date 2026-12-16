package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// sqlsOf lists the text of each statement.
func sqlsOf(sts []connection.TxStatement) []string {
	out := make([]string, len(sts))
	for i, s := range sts {
		out[i] = s.SQL
	}
	return out
}

// An editor's log keeps what ran in the open transaction only: a COMMIT
// within a run ends it, and the statements after it begin the next.
// Ending the transaction keeps its statements as the previous ones.
func TestTxLogFollowsRuns(t *testing.T) {
	t.Parallel()
	a, tt, q, _ := txApp(t, 0)
	if got := sqlsOf(q.Log().Statements()); !slices.Equal(got, []string{"INSERT INTO t VALUES (1)"}) {
		t.Fatalf("log %q", got)
	}
	if st := q.Log().Statements()[0]; !st.Writes || st.Rows != 1 || st.Err != "" {
		t.Fatalf("entry %+v", st)
	}
	done := false
	q.FinishTx(false, func(error) { done = true })
	testutil.WaitFor(t, tt, "the rollback", func() bool { return done && !q.OpenTx() })
	if len(q.Log().Statements()) != 0 {
		t.Fatalf("log after the rollback %q", sqlsOf(q.Log().Statements()))
	}
	if prev := q.Log().Previous().Statements(); len(prev) != 1 {
		t.Fatalf("previous %q", sqlsOf(prev))
	}

	script := newAppEditor(t, a, tt, q.Conn, "INSERT INTO t VALUES (2);\nCOMMIT;\nINSERT INTO t VALUES (3);")
	runAt(t, tt, script, "INSERT", query.RunScript)
	if !script.OpenTx() {
		t.Fatal("no transaction after the script")
	}
	if got := sqlsOf(script.Log().Statements()); !slices.Equal(got, []string{"INSERT INTO t VALUES (3)"}) {
		t.Fatalf("log %q", got)
	}
}

// On a connection every session shares, a tab that runs inside another's
// transaction logs what it ran there, until the transaction ends.
func TestTxLogSharedInside(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	owner := newAppEditor(t, a, tt, cn, "CREATE TABLE t (a INT);\n\nBEGIN;\n\nINSERT INTO t VALUES (1);\n\nCOMMIT;")
	runAt(t, tt, owner, "CREATE", query.RunStatement)
	runAt(t, tt, owner, "BEGIN", query.RunStatement)
	runAt(t, tt, owner, "INSERT", query.RunStatement)
	if got := sqlsOf(owner.Log().Statements()); !slices.Equal(got, []string{"BEGIN", "INSERT INTO t VALUES (1)"}) {
		t.Fatalf("owner's log %q", got)
	}
	if owner.Log().Count() != 1 {
		t.Fatalf("owner's count %d: BEGIN is not counted", owner.Log().Count())
	}
	other := newAppEditor(t, a, tt, cn, "INSERT INTO t VALUES (5)")
	runAt(t, tt, other, "INSERT", query.RunStatement)
	if got := sqlsOf(other.Log().Statements()); !slices.Equal(got, []string{"INSERT INTO t VALUES (5)"}) {
		t.Fatalf("inside tab's log %q", got)
	}
	runAt(t, tt, owner, "COMMIT", query.RunStatement)
	testutil.WaitFor(t, tt, "the inside tab's log to end", func() bool { return len(other.Log().Statements()) == 0 })
	if len(owner.Log().Statements()) != 0 {
		t.Fatalf("owner's log after COMMIT %q", sqlsOf(owner.Log().Statements()))
	}
}

// pendingTab opens the Pending Transactions tab and draws it.
func pendingTab(t *testing.T, a *App, tt *ui.Tester) *pendingTxTab {
	t.Helper()
	a.openPendingTx()
	tt.Frame()
	p, ok := a.ActiveTab().(*pendingTxTab)
	if !ok {
		t.Fatalf("active tab %T", a.ActiveTab())
	}
	tt.Frame()
	return p
}

// secondTx opens another SQLite file in manual commit, with an editor
// that has inserted a row in an open transaction.
func secondTx(t *testing.T, a *App, tt *ui.Tester, env db.Environment) (*query.Tab, string) {
	t.Helper()
	file := writeSQL(t, "two.sqlite", "")
	setup, err := db.Open(context.Background(), db.Config{Name: "s", Engine: db.SQLite, Database: file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	setup.SQL.Exec("CREATE TABLE t (a INT)")
	setup.Close()
	cn := addConn(a, db.Config{ID: "two", Name: "two", Engine: db.SQLite, Database: file, Commit: db.CommitManual})
	q := newAppEditor(t, a, tt, cn, "INSERT INTO t VALUES (2)")
	runAt(t, tt, q, "INSERT", query.RunStatement)
	if !q.OpenTx() {
		t.Fatal("no second transaction")
	}
	cn.Config.Env = env // after the write, which production would ask about
	return q, file
}

func TestPendingTxShowsTransactions(t *testing.T) {
	t.Parallel()
	a, tt, q, _ := txApp(t, 0)
	pendingTab(t, a, tt)
	for _, want := range []string{"lite", q.Title(), "INSERT INTO t VALUES (1)", "1 changed", "1 open"} {
		if !testutil.HasTextContaining(tt, want) {
			t.Fatalf("no %q in %q", want, tt.Texts())
		}
	}
}

func TestPendingTxEmpty(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	pendingTab(t, a, tt)
	if !testutil.HasTextContaining(tt, "No open transactions") {
		t.Fatalf("no empty state: %q", tt.Texts())
	}
}

// The command, the palette and the indicator's menu open one tab, and
// focus it after.
func TestPendingTxOpensOnce(t *testing.T) {
	t.Parallel()
	a, tt, _, _ := txApp(t, 0)
	n := a.focusedWindow().tabs().Len()
	a.openPendingTx()
	tt.Frame()
	a.openPendingTx()
	tt.Frame()
	if a.focusedWindow().tabs().Len() != n+1 {
		t.Fatalf("tabs %d, want %d", a.focusedWindow().tabs().Len(), n+1)
	}
	if a.menuAction(keymap.PendingTransactions) == nil {
		t.Fatal("no menu action for the command")
	}
}

func TestPendingTxCommitKey(t *testing.T) {
	t.Parallel()
	a, tt, _, file := txApp(t, 0)
	pendingTab(t, a, tt)
	tt.Key(0, ui.KeyC)
	testutil.WaitFor(t, tt, "the commit", func() bool { return rowsIn(t, file) == "1" })
	testutil.WaitFor(t, tt, "the outcome", func() bool {
		return testutil.HasTextContaining(tt, "1 committed") && testutil.HasTextContaining(tt, "✓ committed")
	})
}

func TestPendingTxRollbackKey(t *testing.T) {
	t.Parallel()
	a, tt, q, file := txApp(t, 0)
	secondTx(t, a, tt, db.Production)
	pendingTab(t, a, tt)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyR) // several, one on production: no question
	tt.Frame()
	if p := a.ActiveTab().(*pendingTxTab); p.ask.Peek() != nil {
		t.Fatal("a rollback asked")
	}
	testutil.WaitFor(t, tt, "the rollbacks", func() bool { return !q.OpenTx() && len(a.openTxTabs()) == 0 })
	if rowsIn(t, file) != "0" || !testutil.HasTextContaining(tt, "2 rolled back") {
		t.Fatalf("rows %s, texts %q", rowsIn(t, file), tt.Texts())
	}
}

func TestPendingTxProductionAsks(t *testing.T) {
	t.Parallel()
	a, tt, q, file := txApp(t, 0)
	q.Conn.Config.Env = db.Production // after the write, which production would ask about
	p := pendingTab(t, a, tt)
	tt.Key(0, ui.KeyC)
	tt.Frame()
	if p.ask.Peek() == nil || !testutil.HasTextContaining(tt, "Commit 1 transaction on production?") {
		t.Fatalf("no question: %q", tt.Texts())
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if rowsIn(t, file) != "0" || len(a.openTxTabs()) != 1 {
		t.Fatal("Cancel committed")
	}
	tt.Key(0, ui.KeyC)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the commit", func() bool { return rowsIn(t, file) == "1" })
}

func TestPendingTxSeveralAsk(t *testing.T) {
	t.Parallel()
	a, tt, _, file := txApp(t, 0)
	_, file2 := secondTx(t, a, tt, db.Development)
	p := pendingTab(t, a, tt)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyC)
	tt.Frame()
	if p.ask.Peek() == nil || !testutil.HasTextContaining(tt, "Commit 2 transactions?") {
		t.Fatalf("no question: %q", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the commits", func() bool { return rowsIn(t, file) == "1" && rowsIn(t, file2) == "1" })
	testutil.WaitFor(t, tt, "the outcome", func() bool { return testutil.HasTextContaining(tt, "2 committed") })
}

// A transaction an error aborted only rolls back: its commit is refused,
// saying why, and nothing is sent.
func TestPendingTxAbortedRefusesCommit(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "CREATE TABLE t (a INT PRIMARY KEY);\n\nBEGIN;\n\nINSERT INTO t VALUES (1);\n\nINSERT INTO t VALUES (1);")
	runAt(t, tt, q, "CREATE", query.RunStatement)
	runAt(t, tt, q, "BEGIN", query.RunStatement)
	runAt(t, tt, q, "INSERT", query.RunStatement)
	testutil.SetCaret(tt, q.Editor, strings.LastIndex(q.Editor.Text(), "INSERT")) // the same key again
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the failure", func() bool { return !q.Running && q.TxFailed() })
	pendingTab(t, a, tt)
	if !testutil.HasTextContaining(tt, "aborted") {
		t.Fatalf("no aborted state: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyC)
	tt.Frame()
	if !q.OpenTx() || !testutil.HasTextContaining(tt, "failed: roll it back") {
		t.Fatalf("commit not refused: open %v, %q", q.OpenTx(), tt.Texts())
	}
}

// The indicator's menu starts with the item that opens the tab.
func TestIndicatorOpensPendingTx(t *testing.T) {
	t.Parallel()
	a, tt, _, _ := txApp(t, 0)
	tt.Frame()
	if err := tt.Click("1 open transaction"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Pending Transactions…"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	if _, ok := a.ActiveTab().(*pendingTxTab); !ok {
		t.Fatalf("active tab %T", a.ActiveTab())
	}
}

// ⌘C copies what the transaction ran as a script to run again.
func TestPendingTxCopiesStatements(t *testing.T) {
	t.Parallel()
	a, tt, _, _ := txApp(t, 0)
	var copied string
	a.system.clipboard = func(s string) { copied = s }
	pendingTab(t, a, tt)
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if copied != "INSERT INTO t VALUES (1);" || !testutil.HasTextContaining(tt, "Copied 1 statement") {
		t.Fatalf("copied %q, texts %q", copied, tt.Texts())
	}
}

// pendingRowOf is the tab's row of h's transaction, nil when none.
func pendingRowOf(p *pendingTxTab, h txHolder) *pendingRow {
	for _, r := range p.rows {
		if r.h == h {
			return r
		}
	}
	return nil
}

// A tab closed with Roll Back and Close takes its row's transaction with
// it: the row ends, and no action reaches it.
func TestPendingTxClosedTabEnds(t *testing.T) {
	t.Parallel()
	a, tt, q, _ := txApp(t, 0)
	p := pendingTab(t, a, tt)
	a.closeTabOf(q)
	r := a.closing.Peek()
	r.open.Set(false)
	r.onClose()
	testutil.WaitFor(t, tt, "the editor to close", func() bool { return !p.present[q] })
	tt.Frame()
	row := pendingRowOf(p, q)
	if row == nil || row.ended != "ended with its tab" || len(p.targets()) != 0 || !testutil.HasTextContaining(tt, "0 open") {
		t.Fatalf("row %+v, targets %d, texts %q", row, len(p.targets()), tt.Texts())
	}
	if got := sqlsOf(row.ownLog().Statements()); !slices.Equal(got, []string{"INSERT INTO t VALUES (1)"}) {
		t.Fatalf("statements kept %q", got)
	}
}

// Shown again after being hidden, the tab drops the rows that ended,
// there or meanwhile, so none shows a later transaction's statements.
func TestPendingTxHiddenDropsEnded(t *testing.T) {
	t.Parallel()
	a, tt, q, _ := txApp(t, 0)
	p := pendingTab(t, a, tt)
	first := pendingRowOf(p, q)
	a.ActivateTab(func(o widgets.Tab) bool { return o == q })
	done := false
	q.FinishTx(true, func(error) { done = true })
	testutil.WaitFor(t, tt, "the commit", func() bool { return done && !q.OpenTx() })
	runAt(t, tt, q, "INSERT", query.RunStatement)
	tt.Advance(3 * time.Second)
	a.openPendingTx()
	tt.Frame()
	if slices.Contains(p.rows, first) || len(p.rows) != 1 || p.rows[0].opened.Equal(first.opened) {
		t.Fatalf("rows after the gap: %d, the first kept %v", len(p.rows), slices.Contains(p.rows, first))
	}
}

// On a connection every session shares, the owner's row keeps the
// statements of the tabs that ran inside its transaction once it ends.
func TestPendingTxSharedKeepsInsidersWhenEnded(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	owner := newAppEditor(t, a, tt, cn, "CREATE TABLE t (a INT);\n\nBEGIN;\n\nINSERT INTO t VALUES (1);")
	runAt(t, tt, owner, "CREATE", query.RunStatement)
	runAt(t, tt, owner, "BEGIN", query.RunStatement)
	runAt(t, tt, owner, "INSERT", query.RunStatement)
	other := newAppEditor(t, a, tt, cn, "INSERT INTO t VALUES (2), (3)")
	runAt(t, tt, other, "INSERT", query.RunStatement)
	p := pendingTab(t, a, tt)
	row := pendingRowOf(p, owner)
	if stmts, changed := row.counts(); stmts != 2 || changed != 3 {
		t.Fatalf("open: %d statements, %d changed", stmts, changed)
	}
	p.cursor.Set(row)
	tt.Key(0, ui.KeyC)
	testutil.WaitFor(t, tt, "the commit", func() bool { return row.ended == "committed" })
	tt.Frame()
	if stmts, changed := row.counts(); stmts != 2 || changed != 3 {
		t.Fatalf("ended: %d statements, %d changed", stmts, changed)
	}
	if ran, _ := row.statements(); len(ran) != 3 || ran[2].Tab != other.Title() {
		t.Fatalf("ended statements %+v", ran)
	}
}

// A transaction the idle limit rolled back says so.
func TestPendingTxIdleRollbackNamed(t *testing.T) {
	t.Parallel()
	a, tt, q, _ := txApp(t, 13)
	p := pendingTab(t, a, tt)
	testutil.WaitFor(t, tt, "the warning", func() bool { return a.idleWarn.Peek() != nil })
	a.idleWarn.Peek().deadline = a.Now()
	a.txKick.Set(a.txKick.Peek() + 1)
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.OpenTx() })
	tt.Frame()
	if row := pendingRowOf(p, q); row == nil || row.ended != "rolled back (idle)" {
		t.Fatalf("row %+v", row)
	}
}

// The title bar's button says when an open transaction is on production,
// or failed, without opening its menu.
func TestIndicatorShowsRisk(t *testing.T) {
	t.Parallel()
	_, tt, q, _ := txApp(t, 0)
	tt.Frame()
	if testutil.HasTextContaining(tt, "PROD") {
		t.Fatalf("PROD on a development transaction: %q", tt.Texts())
	}
	q.Conn.Config.Env = db.Production
	q.Conn.Changed()
	tt.Frame()
	if !testutil.HasTextContaining(tt, "1 open transaction · PROD") {
		t.Fatalf("no production mark: %q", tt.Texts())
	}

	b := newTestApp(t)
	cn := addConn(b, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"})
	tb := testutil.NewTester(t, b.viewMain, 1000, 700)
	d := newAppEditor(t, b, tb, cn, "CREATE TABLE t (a INT PRIMARY KEY);\n\nBEGIN;\n\nINSERT INTO t VALUES (1);\n\nINSERT INTO t VALUES (1);")
	runAt(t, tb, d, "CREATE", query.RunStatement)
	runAt(t, tb, d, "BEGIN", query.RunStatement)
	runAt(t, tb, d, "INSERT", query.RunStatement)
	testutil.SetCaret(tb, d.Editor, strings.LastIndex(d.Editor.Text(), "INSERT"))
	d.Run(query.RunStatement)
	testutil.WaitFor(t, tb, "the failure", func() bool { return !d.Running && d.TxFailed() })
	tb.Frame()
	if !testutil.HasTextContaining(tb, "1 open transaction · 1 failed") {
		t.Fatalf("no failed mark: %q", tb.Texts())
	}
}

// A script that commits midway ends its row's transaction, and the
// statements after the COMMIT begin a new row.
func TestPendingTxCommitMidScript(t *testing.T) {
	t.Parallel()
	a, tt, q, file := txApp(t, 0)
	p := pendingTab(t, a, tt)
	first := pendingRowOf(p, q)
	a.ActivateTab(func(o widgets.Tab) bool { return o == q })
	q.Editor.SetText("INSERT INTO t VALUES (2);\nCOMMIT;\nINSERT INTO t VALUES (3);")
	runAt(t, tt, q, "INSERT", query.RunScript)
	// TestPendingTxHiddenDropsEnded covers the >2s hidden drop; keep this
	// immediate return independent of slow CI wall time during runAt.
	p.drawn = a.Now()
	a.openPendingTx()
	tt.Frame()
	if rowsIn(t, file) != "2" {
		t.Fatalf("rows %s", rowsIn(t, file))
	}
	if first.ended == "" {
		t.Fatal("the committed transaction's row did not end")
	}
	if got := sqlsOf(first.ownLog().Statements()); !slices.Equal(got, []string{"INSERT INTO t VALUES (1)", "INSERT INTO t VALUES (2)"}) {
		t.Fatalf("ended row's statements %q", got)
	}
	var next *pendingRow
	for _, r := range p.rows {
		if r != first && r.h == q {
			next = r
		}
	}
	if next == nil || next.ended != "" {
		t.Fatalf("no open row for the next transaction: %+v", p.rows)
	}
	if got := sqlsOf(next.ownLog().Statements()); !slices.Equal(got, []string{"INSERT INTO t VALUES (3)"}) {
		t.Fatalf("new row's statements %q", got)
	}
}

// ⌘C leaves out a statement whose text is not the one that ran: a secret
// hidden, or the text cut.
func TestPendingTxCopyLeavesOutHidden(t *testing.T) {
	t.Parallel()
	a, tt, q, _ := txApp(t, 0)
	q.Log().Add(connection.TxStatement{SQL: "UPDATE t SET a = 2 WHERE note = 'password=hunter2'", Rows: 1, Writes: true}, db.TxOpen)
	var copied string
	a.system.clipboard = func(s string) { copied = s }
	pendingTab(t, a, tt)
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if copied != "INSERT INTO t VALUES (1);" || !testutil.HasTextContaining(tt, "1 left out") {
		t.Fatalf("copied %q, texts %q", copied, tt.Texts())
	}
}

// A busy row says how long its statement has run.
func TestPendingTxRunningClock(t *testing.T) {
	t.Parallel()
	a, tt, q, _ := txApp(t, 0)
	pendingTab(t, a, tt)
	q.Running = true // as a long statement in the transaction
	tt.Frame()
	tt.Advance(3 * time.Second)
	tt.Frame()
	if !testutil.HasTextContaining(tt, "▸ running 0:0") {
		t.Fatalf("no running clock: %q", tt.Texts())
	}
	q.Running = false
}
