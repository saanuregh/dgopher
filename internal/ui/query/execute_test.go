package query

import (
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/testutil"
)

// A session lost with its connection refuses the next run, saying so,
// and runs nothing.
func TestExecuteAfterLostSessionRunsNothing(t *testing.T) {
	t.Parallel()
	a, tt, _, q, _ := liteEditor(t, db.Config{}, "INSERT INTO t VALUES (1, 0);")
	q.sessionLost = true
	runWith(t, tt, q, "INSERT", RunStatement)
	wantTranscript(t, a, q, 0, 0, `error: The connection was closed and opened again: run again to use it. | The new session has none of what the old one had set: USE, search_path, role, variables and temporary tables.
`)
	if q.sessionLost || len(q.results) != 0 {
		t.Fatalf("session lost %v, %d results", q.sessionLost, len(q.results))
	}
}

// A connection closed while a question waited connects again, then runs.
func TestExecuteConnectsFirst(t *testing.T) {
	t.Parallel()
	a, tt, cn, q, file := liteEditor(t, db.Config{}, "")
	old := cn.DB()
	t.Cleanup(func() { old.Close() })
	cn.Status = connection.StatusIdle
	q.execute(safety.Analyze(&cn.Config, []string{"INSERT INTO t VALUES (1, 0)"}), true, nil, nil)
	testutil.WaitFor(t, tt, "the run", func() bool { return cn.Status == connection.StatusConnected && !q.Running && len(q.results) == 1 })
	wantTranscript(t, a, q, 0, 0, `audit statement user: INSERT INTO t VALUES (1, 0)
note: INSERT · 1 row affected · <took>
`)
	if got := liteCommitted(t, file); got != "1" {
		t.Fatalf("committed %q", got)
	}
}

// A change declined at the change guard's question rolls back and stops
// the run, even when errors are skipped.
func TestRunStopsAtDeclinedGuardDespiteContinueOnError(t *testing.T) {
	t.Parallel()
	a, tt, _, q, file := liteEditor(t, db.Config{Env: db.Staging}, "UPDATE t SET a = 1 WHERE id > 0;\nSELECT 1 AS one;",
		"INSERT INTO t VALUES (1, 0), (2, 0), (3, 0)")
	a.Settings().ChangeLimit, a.Settings().ContinueOnError = 2, true
	testutil.SetCaret(tt, q.Editor, 0)
	q.Run(RunScript)
	testutil.WaitFor(t, tt, "the question", func() bool { return a.Confirm != nil })
	r := a.Confirm
	r.Answered, a.Confirm = true, nil
	r.Open.Set(false)
	r.OnCancel()
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running })
	wantTranscript(t, a, q, 0, 0, `audit statement to count the rows the change makes before it commits: BEGIN
audit statement user: UPDATE t SET a = 1 WHERE id > 0
audit statement user: ROLLBACK
error: not committed: it changed 3 rows, more than the 2 a change makes without asking; rolled back
`)
	if got := sqliteValue(t, file, "SELECT sum(a) FROM t"); got != "0" || q.Tx != db.TxNone {
		t.Fatalf("sum %s, tx %v", got, q.Tx)
	}
}

// An explain step before the statement that fails is the result's error;
// one after it shows with the plan's rows.
func TestExecuteExplainStepFailures(t *testing.T) {
	t.Parallel()
	a, tt, cn, q, _ := liteEditor(t, db.Config{}, "")
	run := func(explain *db.ExplainRun) *result {
		t.Helper()
		q.execute(safety.Analyze(&cn.Config, []string{"SELECT 1 AS one"}), false, explain, nil)
		testutil.WaitFor(t, tt, "the explain", func() bool { return !q.Running && q.current() != nil })
		return q.current()
	}
	before := run(&db.ExplainRun{Before: []string{"DELETE FROM nowhere"}, Read: "SELECT 'plan' AS step"})
	if before.err == "" || before.view != nil {
		t.Fatalf("a failed Before: error %q, view %v", before.err, before.view != nil)
	}
	after := run(&db.ExplainRun{Read: "SELECT 'plan' AS step", After: []string{"DELETE FROM nowhere"}})
	if after.err == "" || after.view == nil || len(after.view.Rows()) != 1 {
		t.Fatalf("a failed After: error %q, view %v", after.err, after.view != nil)
	}
	wantTranscript(t, a, q, 0, 0, `audit statement explain: DELETE FROM nowhere ! SQL logic error: no such table: nowhere (1)
audit statement user: SELECT 1 AS one ! SQL logic error: no such table: nowhere (1)
audit statement explain: SELECT 'plan' AS step
audit statement explain: DELETE FROM nowhere ! SQL logic error: no such table: nowhere (1)
audit statement user: SELECT 1 AS one ! SQL logic error: no such table: nowhere (1)
error: SQL logic error: no such table: nowhere (1)
error: SQL logic error: no such table: nowhere (1)
`)
}

// A session that cannot open for a production run that asks inside
// itself asks nothing, says why, and keeps the editor as it was.
func TestRunAskingFailsToOpenSession(t *testing.T) {
	t.Parallel()
	a, tt, cn, q, _ := liteEditor(t, db.Config{ID: "prod", Name: "prod", Env: db.Production}, "INSERT INTO t VALUES (1, 0)")
	cn.DB().SQL.Close()
	runWith(t, tt, q, "INSERT", RunStatement)
	wantTranscript(t, a, q, 0, 0, `error: sql: database is closed
`)
	if a.Confirm != nil || len(a.Notified) != 1 || a.Notified[0].Title != "Query failed" || q.cancel != nil {
		t.Fatalf("asked %v, notified %+v, cancel kept %v", a.Confirm != nil, a.Notified, q.cancel != nil)
	}
}

// A statement read for rows that returns no columns, as a PRAGMA that
// sets, shows as done; a parameter's value follows the outcome.
func TestRunOutcomeNotes(t *testing.T) {
	t.Parallel()
	a, tt, _, q, _ := liteEditor(t, db.Config{}, "PRAGMA foreign_keys = ON;\n\nSELECT :n + 1 AS v;")
	runWith(t, tt, q, "PRAGMA", RunStatement)
	if r := q.results[0]; r.rowsMode || r.affected != -1 {
		t.Fatalf("rows mode %v, affected %d", r.rowsMode, r.affected)
	}
	testutil.SetCaret(tt, q.Editor, len(q.Editor.Text())-2)
	q.Run(RunStatement)
	a.dialogs.params.peek().fields[0].value.Set("41")
	a.dialogs.params.peek().submit()
	testutil.WaitFor(t, tt, "the run", func() bool { return !q.Running && len(q.results) == 1 && q.results[0].view != nil })
	wantTranscript(t, a, q, 0, 0, `audit statement user: PRAGMA foreign_keys = ON
audit statement user: SELECT ? + 1 AS v
note: PRAGMA · done · <took>
note: SELECT · 1 rows · <took> · :n = 41
`)
}
