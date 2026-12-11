package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// writeOn runs WriteRows on a session of an in-memory SQLite database
// that the write takes for engine e, and returns what it recorded.
func writeOn(t *testing.T, d *DB, e Engine, plan WritePlan, src RowSource) (int64, []string, error) {
	t.Helper()
	ctx := context.Background()
	sess, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	plan.Engine = e
	var recorded []string
	n, err := WriteRows(ctx, sess, plan, src, func(sql string, _ time.Duration, err error) {
		recorded = append(recorded, sql)
	})
	return n, recorded, err
}

func memoryLite(t *testing.T) *DB {
	t.Helper()
	d, err := Open(context.Background(), Config{Name: "w", Engine: SQLite, Database: ":memory:"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func tableExists(t *testing.T, d *DB, name string) bool {
	t.Helper()
	var n int
	if err := d.SQL.QueryRow("SELECT count(*) FROM sqlite_master WHERE name = ?", name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

var oneColumn = []Column{{Name: "a", Type: "INTEGER"}}

// failsAfterOneRow emits one row, then fails as a bad file does.
func failsAfterOneRow(ctx context.Context, n int, emit func([][]any) error) error {
	if err := emit([][]any{{Typed("1")}}); err != nil {
		return err
	}
	return errors.New("the file ends badly")
}

// A write into a new table, where creating a table commits, drops the
// table when it fails, and records the CREATE and the DROP; never an
// INSERT.
func TestWriteRowsDropsCreatedTableWhereCreateCommits(t *testing.T) {
	d := memoryLite(t)
	target := &EditTarget{Dialect: d.Dialect, Schema: "main", Table: "t", Columns: oneColumn}
	plan := WritePlan{Target: target, Columns: oneColumn, Create: `CREATE TABLE "main"."t" ("a" INTEGER)`, Verb: "imported", Progress: func(int64) {}}
	n, recorded, err := writeOn(t, d, MySQL, plan, failsAfterOneRow)
	if n != 0 || err == nil || err.Error() != "the file ends badly\n\nNothing was imported, and the table was not created" {
		t.Fatalf("a failed write: n=%d err=%q", n, err)
	}
	if want := []string{plan.Create, `DROP TABLE "main"."t"`}; !slices.Equal(recorded, want) {
		t.Fatalf("recorded %q, want %q", recorded, want)
	}
	if tableExists(t, d, "t") {
		t.Fatal("the table the failed write created stays")
	}
}

// A write stopped right after a CREATE that committed, so that its
// BEGIN fails, drops the table as any other failure does.
func TestWriteRowsDropsCreatedTableWhenBeginFails(t *testing.T) {
	d := memoryLite(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	target := &EditTarget{Dialect: d.Dialect, Schema: "main", Table: "t", Columns: oneColumn}
	plan := WritePlan{Engine: MySQL, Target: target, Columns: oneColumn, Create: `CREATE TABLE "main"."t" ("a" INTEGER)`, Verb: "imported", Progress: func(int64) {}}
	var recorded []string
	n, err := WriteRows(ctx, sess, plan, failsAfterOneRow, func(sql string, _ time.Duration, err error) {
		recorded = append(recorded, sql)
		if sql == plan.Create {
			cancel()
		}
	})
	if n != 0 || err == nil || err.Error() != "cancelled (context canceled)\n\nNothing was imported, and the table was not created" {
		t.Fatalf("a write stopped before its BEGIN: n=%d err=%q", n, err)
	}
	if want := []string{plan.Create, `DROP TABLE "main"."t"`}; !slices.Equal(recorded, want) {
		t.Fatalf("recorded %q, want %q", recorded, want)
	}
	if tableExists(t, d, "t") {
		t.Fatal("the table the stopped write created stays")
	}
}

// Where the CREATE rolls back with the rows, a failed write drops
// nothing: its transaction undoes the table.
func TestWriteRowsRollsBackCreateInItsTransaction(t *testing.T) {
	d := memoryLite(t)
	target := &EditTarget{Dialect: d.Dialect, Schema: "main", Table: "t", Columns: oneColumn}
	plan := WritePlan{Target: target, Columns: oneColumn, Create: `CREATE TABLE "main"."t" ("a" INTEGER)`, Verb: "imported", Progress: func(int64) {}}
	_, recorded, err := writeOn(t, d, SQLite, plan, failsAfterOneRow)
	if err == nil || !strings.HasSuffix(err.Error(), "Nothing was imported, and the table was not created") {
		t.Fatalf("a failed write: %v", err)
	}
	if !slices.Equal(recorded, []string{plan.Create}) {
		t.Fatalf("recorded %q", recorded)
	}
	if tableExists(t, d, "t") {
		t.Fatal("the rolled back CREATE left its table")
	}
}

// A write that succeeds writes its rows in batches, says how many as it
// goes, and records only what is not an INSERT.
func TestWriteRowsWritesAndRecords(t *testing.T) {
	d := memoryLite(t)
	if _, err := d.SQL.Exec(`CREATE TABLE t (a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec(`INSERT INTO t VALUES (9)`); err != nil {
		t.Fatal(err)
	}
	target := &EditTarget{Dialect: d.Dialect, Schema: "main", Table: "t", Columns: oneColumn}
	var progress []int64
	plan := WritePlan{Target: target, Columns: oneColumn, Empty: `DELETE FROM "main"."t"`, Verb: "copied", Progress: func(n int64) { progress = append(progress, n) }}
	n, recorded, err := writeOn(t, d, SQLite, plan, func(ctx context.Context, batch int, emit func([][]any) error) error {
		for range 2 {
			if err := emit([][]any{{Typed("1")}, {Typed("2")}}); err != nil {
				return err
			}
		}
		return nil
	})
	if n != 4 || err != nil || !slices.Equal(progress, []int64{2, 4}) {
		t.Fatalf("n=%d err=%v progress=%v", n, err, progress)
	}
	if !slices.Equal(recorded, []string{plan.Empty}) {
		t.Fatalf("recorded %q", recorded)
	}
	var rows int
	d.SQL.QueryRow(`SELECT count(*) FROM t`).Scan(&rows)
	if rows != 4 {
		t.Fatalf("%d rows after, want 4", rows)
	}
}

// When rolling back a failed write fails too, the error keeps the
// rollback's error and does not claim a rollback.
func TestWriteRowsKeepsRollbackError(t *testing.T) {
	// A file, of its own connections: the shared one of an in-memory
	// database tells a rollback without a transaction differently.
	path := filepath.Join(t.TempDir(), "w.sqlite")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := Open(context.Background(), Config{Name: "w", Engine: SQLite, Database: path}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	// A conflict on this column ends the transaction itself, so the
	// write's own ROLLBACK finds none to end.
	if _, err := d.SQL.Exec(`CREATE TABLE t (a INTEGER UNIQUE ON CONFLICT ROLLBACK)`); err != nil {
		t.Fatal(err)
	}
	target := &EditTarget{Dialect: d.Dialect, Schema: "main", Table: "t", Columns: oneColumn}
	plan := WritePlan{Target: target, Columns: oneColumn, Verb: "imported", Progress: func(int64) {}}
	_, _, err = writeOn(t, d, SQLite, plan, func(ctx context.Context, n int, emit func([][]any) error) error {
		return emit([][]any{{Typed("1")}, {Typed("1")}})
	})
	if err == nil || strings.Contains(err.Error(), "rolled back") || !strings.Contains(err.Error(), "Rolling back the transaction failed") ||
		!strings.Contains(err.Error(), "no transaction is active") {
		t.Fatalf("the error of a failed rollback: %v", err)
	}
}

// Stopping a write keeps why it stopped in the error, and leaves no row.
func TestWriteRowsKeepsCancelCause(t *testing.T) {
	d := memoryLite(t)
	if _, err := d.SQL.Exec(`CREATE TABLE t (a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	target := &EditTarget{Dialect: d.Dialect, Schema: "main", Table: "t", Columns: oneColumn}
	stop := errors.New("stopped by the test")
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	sess, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	plan := WritePlan{Engine: SQLite, Target: target, Columns: oneColumn, Verb: "imported", Progress: func(int64) {}}
	_, err = WriteRows(ctx, sess, plan, func(ctx context.Context, n int, emit func([][]any) error) error {
		if err := emit([][]any{{Typed("1")}}); err != nil {
			return err
		}
		cancel(stop)
		return ctx.Err()
	}, func(string, time.Duration, error) {})
	if !errors.Is(err, stop) || !strings.HasPrefix(err.Error(), "cancelled") || !strings.Contains(err.Error(), "the transaction was rolled back") {
		t.Fatalf("a cancelled write: %v", err)
	}
	var n int
	d.SQL.QueryRow(`SELECT count(*) FROM t`).Scan(&n)
	if n != 0 {
		t.Fatalf("a cancelled write left %d rows", n)
	}
}

// A database whose transaction is open elsewhere, as one connection
// shared with an editor, is not written into.
func TestWriteRowsRefusesAnOpenTransaction(t *testing.T) {
	d := memoryLite(t)
	if _, err := d.SQL.Exec(`CREATE TABLE t (a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	editor, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer editor.Close()
	if err := editor.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	defer editor.Rollback(ctx)
	target := &EditTarget{Dialect: d.Dialect, Schema: "main", Table: "t", Columns: oneColumn}
	plan := WritePlan{Target: target, Columns: oneColumn, Verb: "imported", Progress: func(int64) {}}
	_, recorded, err := writeOn(t, d, SQLite, plan, failsAfterOneRow)
	if err == nil || err.Error() != "a transaction is open on this database: commit or roll it back first" || len(recorded) != 0 {
		t.Fatalf("a write into an open transaction: %v, recorded %q", err, recorded)
	}
}

type commitHookRunner struct {
	runner
	onCommit func(ctx context.Context)
}

func (r commitHookRunner) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.EqualFold(strings.TrimSpace(query), "COMMIT") && r.onCommit != nil {
		r.onCommit(ctx)
	}
	return r.runner.ExecContext(ctx, query, args...)
}

func fileLite(t *testing.T) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "w.sqlite")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := Open(context.Background(), Config{Name: "w", Engine: SQLite, Database: path}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestWriteRowsPreCommitCancelRollsBack(t *testing.T) {
	d := fileLite(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	// Ensure the underlying connection is established so we can hook COMMIT.
	if _, err := sess.Exec(ctx, `SELECT 1`); err != nil {
		t.Fatal(err)
	}
	commitCalled := false
	sess.mu.Lock()
	sess.q = commitHookRunner{
		runner: sess.q,
		onCommit: func(context.Context) {
			commitCalled = true
		},
	}
	sess.mu.Unlock()

	target := &EditTarget{Dialect: d.Dialect, Schema: "main", Table: "t", Columns: oneColumn}
	plan := WritePlan{Engine: MySQL, Target: target, Columns: oneColumn, Create: `CREATE TABLE "main"."t" ("a" INTEGER)`, Verb: "imported", Progress: func(int64) {}}
	var recorded []string
	n, err := WriteRows(ctx, sess, plan, func(ctx context.Context, batch int, emit func([][]any) error) error {
		if err := emit([][]any{{Typed("1")}}); err != nil {
			return err
		}
		cancel()
		return nil
	}, func(sql string, _ time.Duration, _ error) {
		recorded = append(recorded, sql)
	})
	if commitCalled {
		t.Fatal("COMMIT was sent after ctx was already cancelled")
	}
	if n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("n=%d err=%v, want 0 and context.Canceled", n, err)
	}
	if want := []string{plan.Create, `DROP TABLE "main"."t"`}; !slices.Equal(recorded, want) {
		t.Fatalf("recorded %q, want %q", recorded, want)
	}
	if tableExists(t, d, "t") {
		t.Fatal("the created table was not dropped after pre-commit cancellation")
	}
}

func TestWriteRowsCommitIgnoresCancel(t *testing.T) {
	d := fileLite(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sess, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := sess.Exec(ctx, `SELECT 1`); err != nil {
		t.Fatal(err)
	}
	commitCalled := false
	var commitCtxErr error
	var hasDeadline bool
	sess.mu.Lock()
	sess.q = commitHookRunner{
		runner: sess.q,
		onCommit: func(cctx context.Context) {
			commitCalled = true
			cancel()
			commitCtxErr = cctx.Err()
			_, hasDeadline = cctx.Deadline()
		},
	}
	sess.mu.Unlock()

	target := &EditTarget{Dialect: d.Dialect, Schema: "main", Table: "t", Columns: oneColumn}
	plan := WritePlan{Engine: MySQL, Target: target, Columns: oneColumn, Create: `CREATE TABLE "main"."t" ("a" INTEGER)`, Verb: "imported", Progress: func(int64) {}}
	var recorded []string
	n, err := WriteRows(ctx, sess, plan, func(ctx context.Context, batch int, emit func([][]any) error) error {
		return emit([][]any{{Typed("1")}})
	}, func(sql string, _ time.Duration, _ error) {
		recorded = append(recorded, sql)
	})
	if !commitCalled {
		t.Fatal("COMMIT hook was not called")
	}
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v, want 1 and nil", n, err)
	}
	if commitCtxErr != nil {
		t.Fatalf("commit context was cancelled: %v", commitCtxErr)
	}
	if !hasDeadline {
		t.Fatal("commit context has no deadline")
	}
	if !slices.Equal(recorded, []string{plan.Create}) {
		t.Fatalf("recorded %q, want only CREATE", recorded)
	}
	if !tableExists(t, d, "t") {
		t.Fatal("committed table was dropped")
	}
}

func TestWriteRowsErrTxLostDropsCreatedTable(t *testing.T) {
	d := fileLite(t)
	ctx := context.Background()
	sess, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	target := &EditTarget{Dialect: d.Dialect, Schema: "main", Table: "t", Columns: oneColumn}
	plan := WritePlan{Engine: MySQL, Target: target, Columns: oneColumn, Create: `CREATE TABLE "main"."t" ("a" INTEGER)`, Verb: "imported", Progress: func(int64) {}}
	var recorded []string
	n, err := WriteRows(ctx, sess, plan, func(ctx context.Context, batch int, emit func([][]any) error) error {
		if err := emit([][]any{{Typed("1")}}); err != nil {
			return err
		}
		sess.mu.Lock()
		sess.drop()
		sess.txLost = fmt.Errorf("%w (connection reset)", ErrTxLost)
		sess.mu.Unlock()
		return emit([][]any{{Typed("2")}})
	}, func(sql string, _ time.Duration, _ error) {
		recorded = append(recorded, sql)
	})
	if n != 0 || !errors.Is(err, ErrTxLost) {
		t.Fatalf("n=%d err=%v, want 0 and ErrTxLost", n, err)
	}
	if strings.Contains(err.Error(), "Rolling back the transaction failed") {
		t.Fatalf("unexpected rollback failure after ErrTxLost: %v", err)
	}
	if strings.Contains(err.Error(), "Dropping the new table") {
		t.Fatalf("dropping created table failed after ErrTxLost: %v", err)
	}
	if want := []string{plan.Create, `DROP TABLE "main"."t"`}; !slices.Equal(recorded, want) {
		t.Fatalf("recorded %q, want %q", recorded, want)
	}
	if tableExists(t, d, "t") {
		t.Fatal("created table stayed after ErrTxLost")
	}
}

func TestWriteRowsNoTransactionsUsesEngineLabel(t *testing.T) {
	d := memoryLite(t)
	if _, err := d.SQL.Exec(`CREATE TABLE t (a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	target := &EditTarget{Dialect: d.Dialect, Schema: "main", Table: "t", Columns: oneColumn}
	plan := WritePlan{Target: target, Columns: oneColumn, Verb: "imported", Progress: func(int64) {}}
	n, _, err := writeOn(t, d, Redis, plan, failsAfterOneRow)
	if n != 1 || err == nil {
		t.Fatalf("n=%d err=%v, want 1 and error", n, err)
	}
	if !strings.Contains(err.Error(), "Redis has no transactions: the 1 rows before stay in t") {
		t.Fatalf("got %q, want Redis engine label", err.Error())
	}
}
