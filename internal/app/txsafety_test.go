package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// txApp is an app with a SQLite file in manual commit, and an editor that
// has inserted a row in an open transaction.
func txApp(t *testing.T, idle int) (*App, *ui.Tester, *query.Tab, string) {
	t.Helper()
	a := newTestApp(t)
	file := writeSQL(t, "tx.sqlite", "")
	setup, err := db.Open(context.Background(), db.Config{Name: "s", Engine: db.SQLite, Database: file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	setup.SQL.Exec("CREATE TABLE t (a INT)")
	setup.Close()
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file, Commit: db.CommitManual, IdleTxTimeout: idle})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "INSERT INTO t VALUES (1)")
	runAt(t, tt, q, "INSERT", query.RunStatement)
	if !q.OpenTx() {
		t.Fatal("no transaction")
	}
	return a, tt, q, file
}

func rowsIn(t *testing.T, file string) string {
	t.Helper()
	d, err := db.Open(context.Background(), db.Config{Name: "r", Engine: db.SQLite, Database: file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var n string
	d.SQL.QueryRow("SELECT count(*) FROM t").Scan(&n)
	return n
}

func TestCloseAsksCommitOrRollback(t *testing.T) {
	t.Parallel()
	for _, commit := range []bool{true, false} {
		a, tt, q, file := txApp(t, 0)
		a.closeTab(a.focusedWindow().tabs().ActiveIndex())
		if r := a.closing.Peek(); r == nil || len(r.txs) != 1 || r.txs[0] != q {
			t.Fatalf("closing %+v", r)
		}
		tt.Frame()
		texts := strings.Join(tt.Texts(), "|")
		if !strings.HasSuffix(texts, "Cancel|Roll Back and Close|Commit and Close") || !tt.HasText("Close query-1.sql?") {
			t.Fatalf("the dialog's buttons: %s", texts)
		}
		// As the dialog's buttons do (the editor's bar has a Commit too).
		r := a.closing.Peek()
		r.open.Set(false)
		if commit {
			a.commitThen(r.txs, r.onClose)
		} else {
			r.onClose()
		}
		testutil.WaitFor(t, tt, "the tab to close", func() bool { return a.focusedWindow().tabs().Len() == 0 })
		want := "0"
		if commit {
			want = "1"
		}
		testutil.WaitFor(t, tt, "the outcome", func() bool { return rowsIn(t, file) == want })
	}
}

// When the session ends, at logout or shutdown, the system quits whatever
// is answered: a quit it starts asks nothing, and the open transaction is
// rolled back, as the prompt's Roll Back would. A quit it starts otherwise
// still asks.
func TestSessionEndRollsBackWithoutAsking(t *testing.T) {
	t.Parallel()
	a, tt, _, file := txApp(t, 0)
	if a.quitAllowed(false) || a.closing.Peek() == nil {
		t.Fatal("a quit the system started did not ask")
	}
	a.closing.Clear()
	if !a.quitAllowed(true) || a.closing.Peek() != nil || !a.quitting {
		t.Fatalf("the session's end asked: %+v", a.closing.Peek())
	}
	a.shutdown()
	testutil.WaitFor(t, tt, "the rollback", func() bool { return rowsIn(t, file) == "0" })
}

func TestQuitAsksAboutOpenTransactions(t *testing.T) {
	t.Parallel()
	a, tt, _, file := txApp(t, 0)
	quit := false
	if a.requestQuit(func() { quit = true }) || a.closing.Peek() == nil {
		t.Fatal("quit without asking")
	}
	tt.Frame()
	// The question come in: a dialog fades into its place.
	tt.Advance(time.Second)
	tt.Frame()
	testutil.Snapshot(t, tt, "quit-open-transaction")
	if texts := strings.Join(tt.Texts(), "|"); !strings.HasSuffix(texts, "Cancel|Roll Back and Quit|Commit and Quit") || !tt.HasText("Quit DGopher?") {
		t.Fatalf("the dialog's buttons: %s", texts)
	}
	r := a.closing.Peek()
	r.open.Set(false)
	a.commitThen(r.txs, r.onClose)
	testutil.WaitFor(t, tt, "the quit", func() bool { return quit })
	if !a.requestQuit(func() {}) {
		t.Fatal("asked again after agreeing")
	}
	if rowsIn(t, file) != "1" {
		t.Fatal("not committed")
	}
}

// A question that ends something names what ends on its button, never a
// bare "Close".
func TestAskDiscardNamesItsAction(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	deleted := false
	a.AskDiscard("Delete session:1?", "The key and its value are removed.", "Delete", func() { deleted = true })
	tt.Frame()
	if texts := strings.Join(tt.Texts(), "|"); !strings.HasSuffix(texts, "Cancel|Delete") {
		t.Fatalf("the dialog's buttons: %s", texts)
	}
	if err := tt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !deleted {
		t.Fatal("Delete did not delete")
	}
}

func TestIdleTransactionRollsBack(t *testing.T) {
	t.Parallel()
	a, tt, q, file := txApp(t, 13) // warned three seconds after its last use
	testutil.WaitFor(t, tt, "the warning", func() bool { return a.idleWarn.Peek() != nil })
	testutil.Snapshot(t, tt, "idle-transaction")
	a.idleWarn.Peek().deadline = a.Now() // as the countdown ends
	a.txKick.Set(a.txKick.Peek() + 1)
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.OpenTx() })
	if rowsIn(t, file) != "0" {
		t.Fatal("the idle transaction was not rolled back")
	}
	// Keeping it open restarts the idle time.
	runAt(t, tt, q, "INSERT", query.RunStatement)
	testutil.WaitFor(t, tt, "the warning", func() bool { return a.idleWarn.Peek() != nil })
	if err := tt.Click("Keep Open"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if a.idleWarn.Peek() != nil || !q.OpenTx() {
		t.Fatal("keep it open")
	}
	q.FinishTx(false, func(error) {})

	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.OpenTx() && !q.Running })
}

// A tab whose statement runs inside the transaction is not idle.
func TestBusyTransactionIsNotIdle(t *testing.T) {
	a, tt, q, _ := txApp(t, 11)
	q.Running = true // as a long statement in the transaction
	deadline := time.Now().Add(2500 * time.Millisecond)
	for time.Now().Before(deadline) {
		tt.Frame()
		if a.idleWarn.Peek() != nil {
			t.Fatal("warned about a transaction in use")
		}
		time.Sleep(50 * time.Millisecond)
	}
	q.Running = false
	q.FinishTx(false, func(error) {})

	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.OpenTx() && !q.Running })
}

func TestOpenTransactionsIndicator(t *testing.T) {
	t.Parallel()
	a, tt, q, _ := txApp(t, 0)
	tt.Frame()
	if !testutil.HasTextContaining(tt, "1 open transaction") {
		t.Fatalf("no indicator: %q", tt.Texts())
	}
	if !strings.Contains(a.openTxTabs()[0].Title(), "query-") || a.openTxTabs()[0] != q {
		t.Fatal("indicator lists the wrong tab")
	}
	q.FinishTx(false, func(error) {})

	testutil.WaitFor(t, tt, "the indicator to go", func() bool { return !testutil.HasTextContaining(tt, "open transaction") })
}

// A confirmation asked while another is shown waits its turn.
func TestConfirmationsQueue(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	cancelled := false
	first := a.AskConfirm(cn, safety.Verdict{Reasons: []string{"one"}}, "First?", "Run", "", func() {})
	first.OnCancel = func() { cancelled = true }
	second := a.AskConfirm(cn, safety.Verdict{Reasons: []string{"two"}}, "Second?", "Run", "", func() {})
	if a.confirm.Peek() != first {
		t.Fatal("the second replaced the first")
	}
	tt.Frame()
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !cancelled || a.confirm.Peek() != second {
		t.Fatalf("after the first: cancelled %v, shown %v", cancelled, a.confirm.Peek() == second)
	}
}

// On a connection every session shares (DuckDB), the transaction is the
// tab's that began it: another tab's statements run inside it, which its
// bar says, naming the owner, and its Commit refuses; the indicator, the
// quit prompt and the idle warning name the owner alone, and closing
// another tab leaves the transaction alone.
func TestSharedTransactionOwner(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:", IdleTxTimeout: 13})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	owner := newAppEditor(t, a, tt, cn, "CREATE TABLE t (a INT);\n\nBEGIN;\n\nINSERT INTO t VALUES (1);\n\nINSERT INTO t VALUES (2);")
	runAt(t, tt, owner, "CREATE", query.RunStatement)
	runAt(t, tt, owner, "BEGIN", query.RunStatement)
	runAt(t, tt, owner, "INSERT INTO t VALUES (1)", query.RunStatement)
	if !owner.OpenTx() {
		t.Fatal("no transaction")
	}
	inside := "Inside " + owner.Title() + "'s transaction"
	other := newAppEditor(t, a, tt, cn, "SELECT count(*) AS n FROM t")
	runAt(t, tt, other, "SELECT", query.RunStatement)
	if other.OpenTx() {
		t.Fatal("the other editor holds the owner's transaction as its own")
	}
	testutil.WaitFor(t, tt, "the other editor's bar", func() bool { return testutil.HasTextContaining(tt, inside) })
	if err := tt.Click("Commit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.frontAlert() == nil || !strings.Contains(a.frontAlert().report.Detail, owner.Title()) || other.Running {
		t.Fatalf("the other editor's Commit: alert %+v, running %v", a.frontAlert(), other.Running)
	}
	a.clearAlerts()

	// A table tab reads inside it too.
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "t", Kind: db.KindTable, Rows: -1}, dataview.PageData)
	table := a.ActiveTab().(*dataview.TableTab)
	tt.Frame()
	testutil.WaitFor(t, tt, "the table tab's bar", func() bool { return !table.Busy() && testutil.HasTextContaining(tt, inside) })
	if table.OpenTx() {
		t.Fatal("the table tab holds the owner's transaction as its own")
	}
	if err := tt.Click("Roll Back"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.frontAlert() == nil || !strings.Contains(a.frontAlert().report.Detail, owner.Title()) || !owner.OpenTx() {
		t.Fatalf("the table tab's Roll Back: alert %+v, owner's tx %v", a.frontAlert(), owner.OpenTx())
	}
	a.clearAlerts()

	if txs := a.openTxTabs(); len(txs) != 1 || txs[0] != owner {
		t.Fatalf("open transactions %d", len(txs))
	}
	if a.requestQuit(func() {}) || a.closing.Peek() == nil || len(a.closing.Peek().txs) != 1 || a.closing.Peek().txs[0] != owner ||
		strings.Contains(a.closing.Peek().reason, other.Title()) {
		t.Fatalf("the quit prompt: %+v", a.closing.Peek())
	}
	a.closing.Clear()
	a.endTab(other, "Close?", func(*window, *panes.Group, int) {})
	if a.closing.Peek() != nil {
		t.Fatalf("closing the other editor asks: %q", a.closing.Peek().reason)
	}

	// The owner used last: warned about first, alone.
	runAt(t, tt, owner, "INSERT INTO t VALUES (2)", query.RunStatement)
	testutil.WaitFor(t, tt, "the warning", func() bool { return a.idleWarn.Peek() != nil })
	if a.idleWarn.Peek().tab != owner || !testutil.HasTextContaining(tt, "The transaction of "+owner.Title()+" on duck") {
		t.Fatalf("the warning names %s: %q", a.idleWarn.Peek().tab.Title(), tt.Texts())
	}
	a.idleWarn.Peek().deadline = a.Now()
	a.txKick.Set(a.txKick.Peek() + 1)
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !owner.OpenTx() })
	a.ActivateTab(func(t widgets.Tab) bool { return t == table })
	testutil.WaitFor(t, tt, "the table tab's bar to go", func() bool { return !testutil.HasTextContaining(tt, "Inside ") })
	var n int
	if err := cn.DB().SQL.QueryRow("SELECT count(*) FROM t").Scan(&n); err != nil || n != 0 {
		t.Fatalf("after the rollback: %d rows, %v", n, err)
	}
}

// runAt runs the editor's statement at the first place that shows at,
// and waits for the run to end.
func runAt(t *testing.T, tt *ui.Tester, q *query.Tab, at string, mode query.RunMode) {
	t.Helper()
	// A run asked for while the connection opens waits for it without
	// Running, which would look like a run already ended.
	testutil.WaitFor(t, tt, "the connection", func() bool { return q.Conn.Status != connection.StatusConnecting })
	testutil.SetCaret(tt, q.Editor, strings.Index(q.Editor.Text(), at))
	q.Run(mode)
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running })
}

// On a connection every session shares, the owner notices every frame what
// another session did to its transaction: a COMMIT clears its bar, the
// status bar's count, the close and quit prompts and the idle warning; a
// statement of a tab inside it that fails it shows the owner it failed.
func TestOwnerSeesOtherTabCommit(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:", IdleTxTimeout: 13})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	owner := newAppEditor(t, a, tt, cn, "CREATE TABLE t (a INT PRIMARY KEY);\n\nBEGIN;\n\nINSERT INTO t VALUES (1);")
	runAt(t, tt, owner, "CREATE", query.RunScript)
	if !owner.OpenTx() || owner.CloseReason() == "" {
		t.Fatalf("no transaction: %v, %q", owner.OpenTx(), owner.CloseReason())
	}
	testutil.WaitFor(t, tt, "the warning", func() bool { return a.idleWarn.Peek() != nil })
	if commit, ok := tt.AccessNamed("Commit"); !testutil.HasTextContaining(tt, "1 open transaction") || !ok || commit.Disabled {
		t.Fatalf("no indicator, or no Commit to press: %q", tt.Texts())
	}

	// Another session, as a tab that typed it before it was refused.
	ctx := context.Background()
	other, err := cn.DB().Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })
	if _, err := other.Exec(ctx, "COMMIT"); err != nil {
		t.Fatal(err)
	}
	// Within frames, long before the warning's countdown would end it.
	for range 3 {
		tt.Frame()
	}
	if owner.OpenTx() {
		t.Fatalf("the owner did not notice the commit: %q", tt.Texts())
	}
	if a.idleWarn.Peek() != nil || owner.CloseReason() != "" || len(a.openTxTabs()) != 0 {
		t.Fatalf("after the commit: warning %v, close reason %q, open %d", a.idleWarn.Peek() != nil, owner.CloseReason(), len(a.openTxTabs()))
	}
	if _, ok := tt.AccessNamed("Commit"); testutil.HasTextContaining(tt, "open transaction") || ok {
		t.Fatalf("the indicator or Commit stays: %q", tt.Texts())
	}
	if !a.requestQuit(func() {}) || a.closing.Peek() != nil {
		t.Fatalf("quitting asks: %+v", a.closing.Peek())
	}

	// A tab inside the owner's transaction fails it.
	runAt(t, tt, owner, "BEGIN", query.RunStatement)
	inside := newAppEditor(t, a, tt, cn, "INSERT INTO t VALUES (1)")
	runAt(t, tt, inside, "INSERT", query.RunStatement)
	a.ActivateTab(func(t widgets.Tab) bool { return t == owner })
	testutil.WaitFor(t, tt, "the owner to show it failed", func() bool {
		return owner.Tx == db.TxFailed && testutil.HasTextContaining(tt, "The transaction failed")
	})
	owner.FinishTx(false, func(error) {})
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !owner.OpenTx() && !owner.Busy() })
}

// Work in a tab inside the owner's transaction, on a connection every
// session shares, uses the transaction: no idle warning while it goes on,
// one once it stops, and the rollback takes its rows too.
func TestSharedIdleCountsInsideWork(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:", IdleTxTimeout: 11}) // warned a second after the last use
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	owner := newAppEditor(t, a, tt, cn, "CREATE TABLE t (a INT);\n\nBEGIN;\n\nINSERT INTO t VALUES (1);")
	runAt(t, tt, owner, "CREATE", query.RunScript)
	if !owner.OpenTx() {
		t.Fatal("no transaction")
	}
	inside := newAppEditor(t, a, tt, cn, "INSERT INTO t VALUES (2)")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		runAt(t, tt, inside, "INSERT", query.RunStatement)
		for range 8 {
			tt.Frame()
			if a.idleWarn.Peek() != nil {
				t.Fatal("warned about a transaction another tab works in")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	testutil.WaitFor(t, tt, "the warning", func() bool { return a.idleWarn.Peek() != nil })
	if a.idleWarn.Peek().tab != owner {
		t.Fatalf("the warning names %s", a.idleWarn.Peek().tab.Title())
	}
	a.idleWarn.Peek().deadline = a.Now()
	a.txKick.Set(a.txKick.Peek() + 1)
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !owner.OpenTx() && !owner.Busy() })
	var n int
	if err := cn.DB().SQL.QueryRow("SELECT count(*) FROM t").Scan(&n); err != nil || n != 0 {
		t.Fatalf("after the rollback: %d rows, %v", n, err)
	}
}

func TestCloseTxPromptEnterCancels(t *testing.T) {
	t.Parallel()
	a, tt, q, file := txApp(t, 0)
	a.closeTab(a.focusedWindow().tabs().ActiveIndex())
	if a.closing.Peek() == nil {
		t.Fatal("expected close prompt for open transaction")
	}
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.closing.Peek() != nil {
		t.Fatalf("Enter did not dismiss close prompt: %+v", a.closing.Peek())
	}
	if a.focusedWindow().tabs().Len() != 1 || !q.OpenTx() {
		t.Fatalf("Enter closed or ended open tx: tabs=%d openTx=%v", a.focusedWindow().tabs().Len(), q.OpenTx())
	}
	if got := rowsIn(t, file); got != "0" {
		t.Fatalf("Enter committed open tx: rows=%s, want 0", got)
	}

	// A pending prompt with nil cancel must cancel safely on Enter and Esc.
	for _, key := range []ui.Key{ui.KeyEnter, ui.KeyEscape} {
		applied, discarded := false, false
		a.pending.Set(&pendingAsk{
			open:    ui.NewSignal(true),
			n:       2,
			apply:   func() { applied = true },
			discard: func() { discarded = true },
		})
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		tt.Key(0, key)
		tt.Frame()
		if a.pending.Peek() != nil || applied || discarded {
			t.Fatalf("key %v on pending prompt: pending=%v applied=%v discarded=%v", key, a.pending.Peek() != nil, applied, discarded)
		}
	}
}

type fakeTxTab struct {
	cn        *connection.Conn
	title     string
	openTx    bool
	txFailed  bool
	times     connection.TxTimes
	commitErr error
	commits   int
	rollbacks int
}

func (f *fakeTxTab) Title() string                { return f.title }
func (f *fakeTxTab) Connection() *connection.Conn { return f.cn }
func (f *fakeTxTab) View()                        {}
func (f *fakeTxTab) Close()                       {}
func (f *fakeTxTab) CloseReason() string          { return "" }
func (f *fakeTxTab) OpenTx() bool                 { return f.openTx }
func (f *fakeTxTab) TxFailed() bool               { return f.txFailed }
func (f *fakeTxTab) Busy() bool                   { return false }
func (f *fakeTxTab) Times() *connection.TxTimes   { return &f.times }
func (f *fakeTxTab) Log() *connection.TxLog       { return nil }
func (f *fakeTxTab) RefreshTx() bool              { return false }
func (f *fakeTxTab) FinishTx(commit bool, then func(error)) {
	if commit {
		f.commits++
		if f.commitErr != nil {
			then(f.commitErr)
			return
		}
		f.openTx = false
		then(nil)
		return
	}
	f.rollbacks++
	f.openTx = false
	then(nil)
}

// Failed transactions disable Commit in both the close prompt and the idle
// warning, and a failed Commit from the idle warning refreshes Times().Used
// instead of letting the countdown silently roll back the transaction.
func TestIdleWarnAndCloseFailedTx(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:", IdleTxTimeout: 60})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)

	now := time.Now()
	failed := &fakeTxTab{
		cn:       cn,
		title:    "failed.sql",
		openTx:   true,
		txFailed: true,
		times:    connection.TxTimes{Opened: now.Add(-time.Minute), Used: now.Add(-time.Minute)},
	}
	a.AddTab(failed)

	// Close prompt disables "Commit and Close" for a failed transaction.
	a.closing.Set(&closeRequest{
		open:    ui.NewSignal(true),
		title:   "Close failed.sql?",
		reason:  "It has an open transaction.",
		action:  "Close",
		onClose: func() {},
		txs:     []txHolder{failed},
	})
	tt.Frame()
	if acc, ok := tt.AccessNamed("Commit and Close"); !ok || !acc.Disabled {
		t.Fatalf("close prompt Commit and Close on failed tx: found=%v disabled=%v", ok, acc.Disabled)
	}
	a.closing.Clear()

	// Idle warning disables "Commit" for a failed transaction.
	a.idleWarn.Set(&idleWarning{
		open:     ui.NewSignal(true),
		tick:     ui.NewSignal[uint64](0),
		tab:      failed,
		deadline: now.Add(idleWarnAhead),
		used:     failed.times.Used,
	})
	tt.Frame()
	if acc, ok := tt.AccessNamed("Commit"); !ok || !acc.Disabled {
		t.Fatalf("idle warning Commit on failed tx: found=%v disabled=%v", ok, acc.Disabled)
	}
	a.idleWarn.Clear()
	failed.openTx = false

	// Idle warning Commit that errors must NOT silently roll back when time advances past the old deadline.
	healthy := &fakeTxTab{
		cn:        cn,
		title:     "healthy.sql",
		openTx:    true,
		times:     connection.TxTimes{Opened: now.Add(-time.Minute), Used: now.Add(-time.Minute)},
		commitErr: errors.New("serialization failure"),
	}
	a.AddTab(healthy)
	origUsed := healthy.times.Used
	a.idleWarn.Set(&idleWarning{
		open:     ui.NewSignal(true),
		tick:     ui.NewSignal[uint64](0),
		tab:      healthy,
		deadline: now.Add(idleWarnAhead),
		used:     origUsed,
	})
	tt.Frame()
	if err := tt.Click("Commit"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if healthy.commits != 1 {
		t.Fatalf("commits=%d, want 1", healthy.commits)
	}
	if a.idleWarn.Peek() != nil {
		t.Fatalf("idleWarn stayed armed after Commit click")
	}
	if healthy.times.Used.Equal(origUsed) {
		t.Fatalf("Times().Used was not refreshed after failed Commit")
	}
	tt.Advance(idleWarnAhead + 5*time.Second)
	tt.Frame()
	if healthy.rollbacks != 0 || !healthy.openTx {
		t.Fatalf("failed Commit led to silent rollback: rollbacks=%d openTx=%v", healthy.rollbacks, healthy.openTx)
	}
}
