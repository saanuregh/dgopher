package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"dgopher/internal/testutil/servers"
)

// editsTable opens a SQLite file holding t (id, v) with row 1, and a
// session on it.
func editsTable(t *testing.T) (*DB, *Session) {
	t.Helper()
	ctx := context.Background()
	d, err := Open(ctx, sqliteFile(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := d.SQL.ExecContext(ctx, `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t VALUES (1, 'a')`); err != nil {
		t.Fatal(err)
	}
	sess, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return d, sess
}

// labels reads t's values in id order: through the session, it sees its
// open transaction; through the pool, only what was committed.
func labels(t *testing.T, read func(ctx context.Context, query string) ([][]any, error)) string {
	t.Helper()
	rows, err := read(context.Background(), `SELECT v FROM t ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		out = append(out, Display(r[0]))
	}
	return strings.Join(out, " ")
}

func committedLabels(t *testing.T, d *DB) string {
	return labels(t, func(ctx context.Context, query string) ([][]any, error) {
		rows, err := d.SQL.QueryContext(ctx, query)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out [][]any
		for rows.Next() {
			var v any
			if err := rows.Scan(&v); err != nil {
				return nil, err
			}
			out = append(out, []any{v})
		}
		return out, rows.Err()
	})
}

func sessionLabels(t *testing.T, sess *Session) string {
	return labels(t, func(ctx context.Context, query string) ([][]any, error) {
		c, err := sess.Query(ctx, query)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		return c.Fetch(100)
	})
}

// A statement changing other than its Want undoes the batch, those before
// it included, in its own transaction or behind the savepoint in the
// user's; its error is the caller's, and each statement is told as it ran.
func TestApplyBatchRollsBackOnWrongRowCount(t *testing.T) {
	ctx := context.Background()
	batch := []Statement{
		{SQL: `INSERT INTO t VALUES (2, 'b')`, Want: 1},
		{SQL: `UPDATE t SET v = 'c' WHERE id = 9`, Want: 1},
		{SQL: `INSERT INTO t VALUES (3, 'never')`, Want: 1},
	}
	t.Run("own transaction", func(t *testing.T) {
		d, sess := editsTable(t)
		var ran []string
		res, err := ApplyBatch(ctx, sess, batch, ApplyOptions{
			Ran: func(i int, rows int64, _ time.Time, _ time.Duration, err error) {
				ran = append(ran, fmt.Sprintf("%d:%d:%v", i, rows, err != nil))
			},
		})
		if err == nil || err.Error() != "statement 2 of 3 changed 0 rows instead of 1" {
			t.Fatalf("got %v", err)
		}
		if res != (ApplyResult{}) {
			t.Fatalf("result %+v", res)
		}
		if got := strings.Join(ran, " "); got != "0:1:false 1:0:true" {
			t.Fatalf("ran %s", got)
		}
		if got := committedLabels(t, d); got != "a" {
			t.Fatalf("rows %q, want the insert rolled back", got)
		}
		if sess.Tx() != TxNone {
			t.Fatal("the transaction stayed open")
		}
	})
	t.Run("inside the user's transaction", func(t *testing.T) {
		_, sess := editsTable(t)
		if err := sess.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.Exec(ctx, `INSERT INTO t VALUES (5, 'mine')`); err != nil {
			t.Fatal(err)
		}
		wrong := errors.New("the caller's words")
		_, err := ApplyBatch(ctx, sess, batch, ApplyOptions{UserSession: true, WrongRows: func(i int, rows int64) error {
			if i != 1 || rows != 0 {
				t.Errorf("wrong rows of %d: %d", i, rows)
			}
			return wrong
		}})
		if !errors.Is(err, wrong) || err.Error() != wrong.Error() {
			t.Fatalf("got %v", err)
		}
		if got := sessionLabels(t, sess); got != "a mine" {
			t.Fatalf("in the user's transaction: %q", got)
		}
		if sess.Tx() != TxOpen {
			t.Fatalf("the user's transaction: %v", sess.Tx())
		}
	})
	t.Run("stopped", func(t *testing.T) {
		d, sess := editsTable(t)
		var asked []int
		_, err := ApplyBatch(ctx, sess, batch[:1], ApplyOptions{Stop: func(i int) bool {
			asked = append(asked, i)
			return i == 1
		}})
		if !errors.Is(err, ErrApplyStopped) {
			t.Fatalf("got %v", err)
		}
		if fmt.Sprint(asked) != "[0 1]" {
			t.Fatalf("asked before %v", asked)
		}
		if got := committedLabels(t, d); got != "a" || sess.Tx() != TxNone {
			t.Fatalf("rows %q, tx %v", got, sess.Tx())
		}
	})
}

// Inside a transaction the user has open, the batch runs behind the
// savepoint dgopher_edits, which it releases: its changes stay in the
// user's transaction, uncommitted. An engine without savepoints refuses
// the batch and sends nothing; a batch not from the user's session
// refuses an open transaction.
func TestApplyBatchUsesSavepointInOpenTx(t *testing.T) {
	ctx := context.Background()
	t.Run("savepoint", func(t *testing.T) {
		d, sess := editsTable(t)
		if err := sess.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		res, err := ApplyBatch(ctx, sess, []Statement{{SQL: `UPDATE t SET v = 'b' WHERE id = 1`, Want: 1}}, ApplyOptions{UserSession: true})
		if err != nil {
			t.Fatal(err)
		}
		if res.Committed {
			t.Fatal("the user's transaction was committed")
		}
		if sess.Tx() != TxOpen || sessionLabels(t, sess) != "b" {
			t.Fatalf("tx %v, rows %q", sess.Tx(), sessionLabels(t, sess))
		}
		if _, err := sess.Exec(ctx, "RELEASE SAVEPOINT dgopher_edits"); err == nil {
			t.Fatal("the savepoint was not released")
		}
		if err := sess.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		if got := committedLabels(t, d); got != "a" {
			t.Fatalf("after the user's rollback: %q", got)
		}
	})
	t.Run("not the user's session", func(t *testing.T) {
		_, sess := editsTable(t)
		if err := sess.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		_, err := ApplyBatch(ctx, sess, []Statement{{SQL: `UPDATE t SET v = 'b' WHERE id = 1`, Want: 1}}, ApplyOptions{})
		if err == nil || err.Error() != "a transaction is open on this database: commit or roll it back first" {
			t.Fatalf("got %v", err)
		}
		if got := sessionLabels(t, sess); got != "a" {
			t.Fatalf("rows %q", got)
		}
	})
	t.Run("no savepoints", func(t *testing.T) {
		d, err := Open(ctx, Config{Name: "duck", Engine: DuckDB, Database: ":memory:"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		sess, err := d.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		if _, err := sess.Exec(ctx, `CREATE TABLE t (id INTEGER PRIMARY KEY, v VARCHAR)`); err != nil {
			t.Fatal(err)
		}
		if err := sess.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		ran := 0
		_, err = ApplyBatch(ctx, sess, []Statement{{SQL: `INSERT INTO t VALUES (1, 'a')`, Want: 1}}, ApplyOptions{UserSession: true,
			Ran: func(int, int64, time.Time, time.Duration, error) { ran++ }})
		if !errors.Is(err, ErrNoSavepoints) || ran != 0 {
			t.Fatalf("got %v, %d statements ran", err, ran)
		}
		if sess.Tx() != TxOpen {
			t.Fatalf("the user's transaction: %v", sess.Tx())
		}
	})
}

// With no transaction open, the batch begins its own and commits it; on
// a connection in manual commit, it leaves it open for the user.
func TestApplyBatchCommitsOwnTx(t *testing.T) {
	ctx := context.Background()
	batch := []Statement{
		{SQL: `INSERT INTO t VALUES (2, 'b')`, Want: 1},
		{SQL: `UPDATE t SET v = 'z' WHERE id = 1`, Want: 1},
	}
	t.Run("commits", func(t *testing.T) {
		d, sess := editsTable(t)
		res, err := ApplyBatch(ctx, sess, batch, ApplyOptions{UserSession: true})
		if err != nil {
			t.Fatal(err)
		}
		if !res.Committed || res.RollbackFailed || res.SessionReset {
			t.Fatalf("result %+v", res)
		}
		if got := committedLabels(t, d); got != "z b" || sess.Tx() != TxNone {
			t.Fatalf("rows %q, tx %v", got, sess.Tx())
		}
	})
	t.Run("manual commit", func(t *testing.T) {
		d, sess := editsTable(t)
		res, err := ApplyBatch(ctx, sess, batch, ApplyOptions{UserSession: true, ManualCommit: true})
		if err != nil {
			t.Fatal(err)
		}
		if res.Committed || sess.Tx() != TxOpen {
			t.Fatalf("result %+v, tx %v", res, sess.Tx())
		}
		if got := sessionLabels(t, sess); got != "z b" {
			t.Fatalf("in the transaction: %q", got)
		}
		if err := sess.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if got := committedLabels(t, d); got != "z b" {
			t.Fatalf("after the user's commit: %q", got)
		}
	})
	t.Run("cancelled before the commit", func(t *testing.T) {
		d, sess := editsTable(t)
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		_, err := ApplyBatch(ctx, sess, batch, ApplyOptions{Stop: func(i int) bool {
			if i == len(batch) {
				cancel()
			}
			return false
		}})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
		if got := committedLabels(t, d); got != "a" || sess.Tx() != TxNone {
			t.Fatalf("rows %q, tx %v", got, sess.Tx())
		}
	})
}

// With MySQL's autocommit off on the user's session, which holds its
// writes for COMMIT as manual commit does, the batch's transaction stays
// open; a batch not from the user's session still commits its own. The
// flag is the server's, read on a live connection: it needs the server.
func TestIntegrationApplyBatchMySQLAutocommitOff(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	d := open(t, fixture{cfg: Config{Name: "mysql", Engine: MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database},
		setup: []string{`DROP TABLE IF EXISTS zz_apply_batch`, `CREATE TABLE zz_apply_batch (id int PRIMARY KEY) ENGINE=InnoDB`}})
	t.Cleanup(func() { d.SQL.Exec(`DROP TABLE IF EXISTS zz_apply_batch`) })
	count := func() int {
		var n int
		if err := d.SQL.QueryRowContext(ctx, `SELECT count(*) FROM zz_apply_batch`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	sess, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := sess.Exec(ctx, `SET autocommit = 0`); err != nil {
		t.Fatal(err)
	}
	res, err := ApplyBatch(ctx, sess, []Statement{{SQL: `INSERT INTO zz_apply_batch VALUES (1)`, Want: 1}}, ApplyOptions{UserSession: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Committed || sess.Tx() != TxOpen || count() != 0 {
		t.Fatalf("result %+v, tx %v, %d rows committed", res, sess.Tx(), count())
	}
	if err := sess.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyBatch(ctx, sess, []Statement{{SQL: `INSERT INTO zz_apply_batch VALUES (2)`, Want: 1}}, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if sess.Tx() != TxNone || count() != 2 {
		t.Fatalf("a batch not from the user's session: tx %v, %d rows committed", sess.Tx(), count())
	}
}

// failingRelease is a connection whose RELEASE of the edits' savepoint
// fails while the savepoint stays, as on a network error that does not
// lose the connection: SQLite cannot fail a nested RELEASE by itself.
type failingRelease struct {
	runner
	err error
}

func (f failingRelease) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if query == "RELEASE SAVEPOINT "+editsSavepoint {
		return nil, f.err
	}
	return f.runner.ExecContext(ctx, query, args...)
}

// A RELEASE of the savepoint that failed rolls the batch back to it, so
// that none of it stays in the user's transaction; when the savepoint is
// gone, and the rollback to it fails too, the result says so with both
// errors.
func TestApplyBatchReleaseFailureRollsBackToSavepoint(t *testing.T) {
	ctx := context.Background()
	userTx := func(t *testing.T) *Session {
		_, sess := editsTable(t)
		if err := sess.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.Exec(ctx, `INSERT INTO t VALUES (5, 'mine')`); err != nil {
			t.Fatal(err)
		}
		return sess
	}
	t.Run("savepoint kept", func(t *testing.T) {
		sess := userTx(t)
		releaseErr := errors.New("release refused")
		sess.mu.Lock()
		sess.q = failingRelease{sess.q, releaseErr}
		sess.mu.Unlock()
		res, err := ApplyBatch(ctx, sess, []Statement{{SQL: `UPDATE t SET v = 'b' WHERE id = 1`, Want: 1}}, ApplyOptions{UserSession: true})
		if !errors.Is(err, releaseErr) {
			t.Fatalf("got %v", err)
		}
		if res != (ApplyResult{}) {
			t.Fatalf("result %+v", res)
		}
		if got := sessionLabels(t, sess); got != "a mine" {
			t.Fatalf("in the user's transaction: %q", got)
		}
		if sess.Tx() != TxOpen {
			t.Fatalf("the user's transaction: %v", sess.Tx())
		}
	})
	t.Run("savepoint gone", func(t *testing.T) {
		sess := userTx(t)
		res, err := ApplyBatch(ctx, sess, []Statement{
			{SQL: `UPDATE t SET v = 'b' WHERE id = 1`, Want: 1},
			{SQL: `RELEASE SAVEPOINT dgopher_edits`, Want: -1},
		}, ApplyOptions{UserSession: true})
		if err == nil || !res.RollbackFailed || strings.Count(err.Error(), "no such savepoint") != 2 {
			t.Fatalf("result %+v, error %v", res, err)
		}
		if got := sessionLabels(t, sess); got != "b mine" {
			t.Fatalf("in the user's transaction: %q", got)
		}
	})
}

// A connection lost between the batch's last statement and its COMMIT or
// RELEASE, as a keep-alive ping finds it (keepAlive), reports the session
// reset, as one lost during the batch does.
func TestApplyBatchLostOnCommitMarksSessionReset(t *testing.T) {
	ctx := context.Background()
	loseAtEnd := func(sess *Session, n int) func(int) bool {
		return func(i int) bool {
			if i == n {
				sess.mu.Lock()
				defer sess.mu.Unlock()
				sess.drop()
				sess.txLost = fmt.Errorf("%w (keep-alive ping: connection reset)", ErrTxLost)
			}
			return false
		}
	}
	batch := []Statement{{SQL: `UPDATE t SET v = 'b' WHERE id = 1`, Want: 1}}
	t.Run("commit", func(t *testing.T) {
		d, sess := editsTable(t)
		res, err := ApplyBatch(ctx, sess, batch, ApplyOptions{Stop: loseAtEnd(sess, len(batch))})
		if !errors.Is(err, ErrTxLost) {
			t.Fatalf("got %v", err)
		}
		if !res.SessionReset || res.Committed || res.RollbackFailed {
			t.Fatalf("result %+v", res)
		}
		if got := committedLabels(t, d); got != "a" {
			t.Fatalf("rows %q", got)
		}
	})
	t.Run("release", func(t *testing.T) {
		_, sess := editsTable(t)
		if err := sess.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		res, err := ApplyBatch(ctx, sess, batch, ApplyOptions{UserSession: true, Stop: loseAtEnd(sess, len(batch))})
		if !errors.Is(err, ErrTxLost) || strings.Contains(err.Error(), "rollback failed") {
			t.Fatalf("got %v", err)
		}
		if !res.SessionReset || res.RollbackFailed {
			t.Fatalf("result %+v", res)
		}
	})
}

type unknownRowsResult struct{}

func (unknownRowsResult) LastInsertId() (int64, error) { return 0, errors.New("unsupported") }
func (unknownRowsResult) RowsAffected() (int64, error) { return 0, errors.New("rows affected unknown") }

type unknownRowsRunner struct {
	runner
	match string
}

func (u unknownRowsRunner) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	res, err := u.runner.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	if strings.Contains(query, u.match) {
		return unknownRowsResult{}, nil
	}
	return res, nil
}

func TestApplyBatchUnknownRowsAffected(t *testing.T) {
	ctx := context.Background()
	t.Run("want >= 0 rolls back on unknown rows affected", func(t *testing.T) {
		d, sess := editsTable(t)
		sess.mu.Lock()
		sess.q = unknownRowsRunner{runner: sess.q, match: "UPDATE"}
		sess.mu.Unlock()

		batch := []Statement{
			{SQL: `INSERT INTO t VALUES (2, 'b')`, Want: 1},
			{SQL: `UPDATE t SET v = 'c' WHERE id = 1`, Want: 1},
		}
		wrongRowsCalled := false
		res, err := ApplyBatch(ctx, sess, batch, ApplyOptions{
			WrongRows: func(i int, rows int64) error {
				wrongRowsCalled = true
				return fmt.Errorf("wrong rows %d: %d", i, rows)
			},
		})
		if err == nil {
			t.Fatal("ApplyBatch succeeded when RowsAffected returned -1, want error")
		}
		if !strings.Contains(err.Error(), "did not report how many rows it changed") {
			t.Fatalf("unexpected error: %v", err)
		}
		if wrongRowsCalled {
			t.Fatal("WrongRows should not be called when row count is unknown (-1)")
		}
		if res != (ApplyResult{}) {
			t.Fatalf("result %+v, want zero ApplyResult", res)
		}
		if got := committedLabels(t, d); got != "a" {
			t.Fatalf("rows %q, want batch rolled back", got)
		}
		if sess.Tx() != TxNone {
			t.Fatalf("tx %v, want TxNone", sess.Tx())
		}
	})
	t.Run("want == -1 allows unknown rows affected", func(t *testing.T) {
		d, sess := editsTable(t)
		sess.mu.Lock()
		sess.q = unknownRowsRunner{runner: sess.q, match: "UPDATE"}
		sess.mu.Unlock()

		batch := []Statement{
			{SQL: `UPDATE t SET v = 'c' WHERE id = 1`, Want: -1},
		}
		res, err := ApplyBatch(ctx, sess, batch, ApplyOptions{})
		if err != nil {
			t.Fatalf("ApplyBatch with Want=-1 failed: %v", err)
		}
		if !res.Committed {
			t.Fatalf("result %+v, want Committed", res)
		}
		if got := committedLabels(t, d); got != "c" {
			t.Fatalf("rows %q, want %q", got, "c")
		}
	})
}
