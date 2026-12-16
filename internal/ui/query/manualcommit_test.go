package query

import (
	"context"
	"sync"
	"testing"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"
)

// manualLite is a development SQLite connection under manual commit.
var manualLite = db.Config{Commit: db.CommitManual}

// Under manual commit the app's BEGIN opens a transaction before the
// first statement of a script that writes, a read before the writes too,
// and says so once; the reads after the last write run in it. Nothing is
// committed until Commit, and Roll Back undoes it all.
func TestManualCommitBeginsBeforeTheFirstStatement(t *testing.T) {
	t.Parallel()
	a, tt, _, q, file := liteEditor(t, manualLite,
		"SELECT 1 AS one;\nINSERT INTO t VALUES (1, 0);\nINSERT INTO t VALUES (2, 0);\nSELECT count(*) AS n FROM t;")
	runWith(t, tt, q, "SELECT 1", RunScript)
	wantTranscript(t, a, q, 0, 0, `audit statement manual-commit: BEGIN
audit statement user: SELECT 1 AS one
audit statement user: INSERT INTO t VALUES (1, 0)
audit statement user: INSERT INTO t VALUES (2, 0)
audit statement user: SELECT count(*) AS n FROM t
note: Manual commit: opened a transaction. | Commit or roll back when done.
note: SELECT · 1 rows · <took>
note: INSERT · 1 row affected · <took>
note: INSERT · 1 row affected · <took>
note: SELECT · 1 rows · <took>
`)
	if q.Tx != db.TxOpen || liteCommitted(t, file) != "" {
		t.Fatalf("tx %v, committed %q", q.Tx, liteCommitted(t, file))
	}
	q.endTx(false, true)
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.Running && q.Tx == db.TxNone })
	if got := liteCommitted(t, file); got != "" {
		t.Fatalf("after Roll Back: %q", got)
	}
}

// A run that only reads opens no transaction under manual commit.
func TestManualCommitReadsOpenNone(t *testing.T) {
	t.Parallel()
	a, tt, _, q, _ := liteEditor(t, manualLite, "SELECT 1 AS one;\nSELECT 2 AS two;")
	runWith(t, tt, q, "SELECT 1", RunScript)
	wantTranscript(t, a, q, 0, 0, `audit statement user: SELECT 1 AS one
audit statement user: SELECT 2 AS two
note: SELECT · 1 rows · <took>
note: SELECT · 1 rows · <took>
`)
	if q.Tx != db.TxNone {
		t.Fatalf("tx %v", q.Tx)
	}
}

// A typed COMMIT ends the app's transaction: the next write opens another,
// said again, and Roll Back undoes only what came after the COMMIT.
func TestManualCommitBeginsAgainAfterTypedCommit(t *testing.T) {
	t.Parallel()
	a, tt, _, q, file := liteEditor(t, manualLite, "INSERT INTO t VALUES (1, 0);\nCOMMIT;\nINSERT INTO t VALUES (2, 0);")
	runWith(t, tt, q, "INSERT", RunScript)
	wantTranscript(t, a, q, 0, 0, `audit statement manual-commit: BEGIN
audit statement user: INSERT INTO t VALUES (1, 0)
audit statement user: COMMIT
audit statement manual-commit: BEGIN
audit statement user: INSERT INTO t VALUES (2, 0)
note: Manual commit: opened a transaction. | Commit or roll back when done.
note: INSERT · 1 row affected · <took>
note: COMMIT · 1 row affected · <took>
note: Manual commit: opened a transaction. | Commit or roll back when done.
note: INSERT · 1 row affected · <took>
`)
	if q.Tx != db.TxOpen || liteCommitted(t, file) != "1" {
		t.Fatalf("tx %v, committed %q", q.Tx, liteCommitted(t, file))
	}
	q.endTx(false, true)
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.Running && q.Tx == db.TxNone })
	if got := liteCommitted(t, file); got != "1" {
		t.Fatalf("after Roll Back: %q", got)
	}
}

// A statement that leaves no transaction open after it ran in the app's,
// as MySQL's DDL commits it, is said to have committed it; the next write
// opens one again without saying so twice. The commit here is sent on the
// session as the second INSERT is audited, standing in for an engine's
// implicit commit.
func TestManualCommitBeginsAgainAfterImplicitCommit(t *testing.T) {
	t.Parallel()
	a, tt, _, q, file := liteEditor(t, manualLite, "SELECT 1 AS one;\n\nINSERT INTO t VALUES (1, 0);\nINSERT INTO t VALUES (2, 0);\nINSERT INTO t VALUES (3, 0);")
	runWith(t, tt, q, "SELECT 1", RunStatement)
	sess, events, messages := q.Session(), len(a.Events), len(q.messages)
	ran := 0
	a.afterRun = func(kind string) {
		if kind != audit.KindStatement {
			return
		}
		if ran++; ran == 3 { // the second INSERT
			if _, err := sess.Exec(context.Background(), "COMMIT"); err != nil {
				t.Error(err)
			}
		}
	}
	runWith(t, tt, q, "INSERT", RunScript)
	wantTranscript(t, a, q, events, messages, `audit statement manual-commit: BEGIN
audit statement user: SELECT 1 AS one
audit statement user: INSERT INTO t VALUES (1, 0)
audit statement user: INSERT INTO t VALUES (2, 0)
audit statement manual-commit: BEGIN
audit statement user: INSERT INTO t VALUES (3, 0)
note: Manual commit: opened a transaction. | Commit or roll back when done.
note: SELECT · 1 rows · <took>
note: INSERT · 1 row affected · <took>
note: INSERT · 1 row affected · <took>
note: INSERT committed the transaction. | Roll Back will not undo what ran before it. A new one opens before the next write.
note: INSERT · 1 row affected · <took>
`)
	if q.Tx != db.TxOpen || liteCommitted(t, file) != "1,2" {
		t.Fatalf("tx %v, committed %q", q.Tx, liteCommitted(t, file))
	}
	q.endTx(false, true)
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.Running && q.Tx == db.TxNone })
	if got := liteCommitted(t, file); got != "1,2" {
		t.Fatalf("after Roll Back: %q", got)
	}
}

// A BEGIN that fails stops the run before the statement it was for,
// audited with its error; nothing after it runs.
func TestManualCommitBeginFailureStopsRun(t *testing.T) {
	t.Parallel()
	a, tt, _, q, file := liteEditor(t, manualLite, "INSERT INTO t VALUES (1, 0);\nCOMMIT;\nINSERT INTO t VALUES (2, 0);")
	cancels := make(chan context.CancelFunc, 1)
	var once sync.Once
	ran := 0
	a.afterRun = func(kind string) {
		if ran++; ran == 2 { // the COMMIT
			once.Do(func() { (<-cancels)() })
		}
	}
	testutil.SetCaret(tt, q.Editor, 0)
	q.Run(RunScript)
	cancels <- q.cancel
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running })
	wantTranscript(t, a, q, 0, 0, `audit statement manual-commit: BEGIN
audit statement user: INSERT INTO t VALUES (1, 0)
audit statement user: COMMIT
audit statement manual-commit: BEGIN ! context canceled
note: Manual commit: opened a transaction. | Commit or roll back when done.
note: INSERT · 1 row affected · <took>
note: COMMIT · 1 row affected · <took>
error: Stopped before statement 3 of 3: could not open a transaction for it: context canceled
`)
	if q.Tx != db.TxNone || liteCommitted(t, file) != "1" {
		t.Fatalf("tx %v, committed %q", q.Tx, liteCommitted(t, file))
	}
}

// Explain under manual commit opens no transaction: its statement is
// explained, not run as a write.
func TestManualCommitExplainOpensNone(t *testing.T) {
	t.Parallel()
	a, tt, cn, q, file := liteEditor(t, manualLite, "")
	explain := &db.ExplainRun{Read: "SELECT 'plan' AS step"}
	q.execute(safety.Analyze(&cn.Config, []string{"INSERT INTO t VALUES (1, 0)"}), true, explain, nil)
	testutil.WaitFor(t, tt, "the explain", func() bool { return !q.Running })
	wantTranscript(t, a, q, 0, 0, `audit statement explain: SELECT 'plan' AS step
audit statement user: INSERT INTO t VALUES (1, 0)
note: INSERT · 1 rows · <took>
`)
	if q.Tx != db.TxNone || liteCommitted(t, file) != "1" {
		t.Fatalf("tx %v, committed %q", q.Tx, liteCommitted(t, file))
	}
}

// On production a script asks before each write: Skip goes on to the
// next, audited and said; Cancel stops the run before its statement,
// saying where, and keeps the transaction the app opened.
func TestManualCommitProductionSkipThenCancel(t *testing.T) {
	t.Parallel()
	a, tt, _, q, file := liteEditor(t, db.Config{ID: "prod", Name: "prod", Env: db.Production},
		"INSERT INTO t VALUES (1, 0);\nINSERT INTO t VALUES (2, 0);\nINSERT INTO t VALUES (3, 0);")
	testutil.SetCaret(tt, q.Editor, 0)
	q.Run(RunScript)
	answer := func(choose func(r *widgets.ConfirmRequest)) {
		t.Helper()
		testutil.WaitFor(t, tt, "the question", func() bool { return a.Confirm != nil })
		r := a.Confirm
		r.Answered, a.Confirm = true, nil
		r.Open.Set(false)
		choose(r)
	}
	answer(func(r *widgets.ConfirmRequest) { r.OnConfirm() })
	answer(func(r *widgets.ConfirmRequest) { r.OnSkip() })
	answer(func(r *widgets.ConfirmRequest) { r.OnCancel() })
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running })
	wantTranscript(t, a, q, 0, 0, `audit statement manual-commit: BEGIN
audit statement user: INSERT INTO t VALUES (1, 0)
audit confirm: INSERT INTO t VALUES (2, 0) | Run statement 2 of 3 on prod? — skipped
note: Manual commit: opened a transaction. | Commit or roll back when done.
note: INSERT · 1 row affected · <took>
note: Skipped: INSERT INTO t VALUES (2, 0)
error: Stopped before statement 3 of 3.
`)
	if q.Tx != db.TxOpen || liteCommitted(t, file) != "" || len(q.results) != 1 {
		t.Fatalf("tx %v, committed %q, %d results", q.Tx, liteCommitted(t, file), len(q.results))
	}
	q.endTx(false, true)
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.Running && q.Tx == db.TxNone })
}
