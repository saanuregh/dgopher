package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/safety"
)

// writeStopLoss is what stopping writeRows loses, as a job's title says:
// its one transaction, or the table it made, goes, except the rows written
// so far into a ClickHouse table that was there.
func writeStopLoss(e db.Engine, creates bool) string {
	if !e.Transactions() && !creates {
		return "stopping it keeps the rows written so far."
	}
	return "stopping it rolls it back, and nothing of it stays."
}

// dropCreatedTable is the statement a failed writeRows runs, where
// creating a table commits, to drop the table it created.
func dropCreatedTable(d db.Dialect, schema, table string) string {
	return "DROP TABLE " + db.QualifiedName(d, schema, table)
}

// dropBlocked is why the policy refuses the DROP TABLE statements a
// failed write runs (dropCreatedTable), "" when it allows them.
func dropBlocked(cfg *db.Config, drops []string) string {
	if len(drops) == 0 {
		return ""
	}
	// Its ask is not added: each DROP removes only a table this run creates, and the preview the user confirms shows it.
	return safety.ReviewSQL(cfg, safety.Analyze(cfg, drops)).Blocked
}

// dropNotice is the line of a write's preview that names the DROP TABLE
// a failure runs.
func dropNotice(drop string) string {
	return "If this fails, a table it created is dropped: " + drop
}

// rowSource hands a write its rows, as the INSERT takes them, at most n
// at a time, until it returns.
type rowSource func(ctx context.Context, n int, emit func(rows [][]any) error) error

// rowWrite is what writeRows writes: rows into a table, which create
// makes first when it is new, and empty empties first when its rows are
// to go. verb says what was done, in the errors, as "imported".
type rowWrite struct {
	target   *db.EditTarget
	cols     []db.Column
	create   string
	empty    string
	verb     string
	read     rowSource
	progress func(int64)
}

// writeRows writes rows into a table of a database, in multi-row INSERTs
// on a session of its own, after creating the table when create is set.
// In one transaction where the database has them: a failing row leaves
// nothing, the table created included. Where creating a table commits, on
// MySQL, or nothing is transactional, on ClickHouse, a failure drops the
// table it created; on ClickHouse rows written into a table there stay.
func writeRows(ctx context.Context, a *App, pool *db.DB, cfg db.Config, database string, w rowWrite) (int64, error) {
	if pool == nil {
		return 0, errors.New("not connected")
	}
	d, err := pool.Database(ctx, database)
	if err != nil {
		return 0, err
	}
	sess, err := d.Session(ctx)
	if err != nil {
		return 0, err
	}
	defer sess.Close()
	engine, target := cfg.Engine, w.target
	transactional := engine.Transactions()
	// A database of one connection shares its transaction with every
	// editor: never write into, or roll back, someone else's.
	if transactional && sess.Tx() != db.TxNone {
		return 0, errors.New("a transaction is open on this database: commit or roll it back first")
	}
	exec := func(sql string, args ...any) error {
		start := time.Now()
		_, err := sess.Exec(ctx, sql, args...)
		if !strings.HasPrefix(sql, "INSERT") {
			a.RecordRun(cfg, audit.KindStatement, database, sql, -1, time.Since(start), err)
		}
		return err
	}
	ddlCommits := w.create != "" && db.SchemaChangesCommit(engine)
	if ddlCommits {
		if err := exec(w.create); err != nil {
			return 0, err
		}
	}
	if transactional {
		if err := sess.Begin(ctx); err != nil {
			return 0, err
		}
	}
	var n int64
	fail := func(err error) (int64, error) {
		if cause := context.Cause(ctx); cause != nil {
			if errors.Is(err, cause) {
				err = fmt.Errorf("cancelled (%w)", cause)
			} else {
				err = fmt.Errorf("cancelled (%w): %w", cause, err)
			}
		}
		rctx, c := context.WithTimeout(context.Background(), 30*time.Second)
		defer c()
		var rollbackErr, dropErr error
		if transactional {
			if rerr := sess.Rollback(rctx); rerr != nil {
				rollbackErr = fmt.Errorf("Rolling back the transaction failed: %w", rerr)
			}
			n = 0
		}
		if ddlCommits {
			// Only the table this write created, and nothing was in it.
			drop := dropCreatedTable(target.Dialect, target.Schema, target.Table)
			start := time.Now()
			_, derr := sess.Exec(rctx, drop)
			a.RecordRun(cfg, audit.KindStatement, database, drop, -1, time.Since(start), derr)
			if derr != nil {
				dropErr = fmt.Errorf("Dropping the new table %s failed: %w", target.Table, derr)
			}
			n = 0
		}
		if undoErr := errors.Join(rollbackErr, dropErr); undoErr != nil {
			return 0, fmt.Errorf("%w\n\n%w", err, undoErr)
		}
		switch {
		case n > 0:
			return n, fmt.Errorf("%w\n\nClickHouse has no transactions: the %d rows before stay in %s", err, n, target.Table)
		case w.create != "":
			return 0, fmt.Errorf("%w\n\nNothing was %s, and the table was not created", err, w.verb)
		}
		return 0, fmt.Errorf("%w\n\nNothing was %s: the transaction was rolled back", err, w.verb)
	}
	if w.create != "" && !ddlCommits {
		if err := exec(w.create); err != nil {
			return fail(err)
		}
	}
	if w.empty != "" {
		if err := exec(w.empty); err != nil {
			return fail(err)
		}
	}
	batch := db.InsertBatch(engine, len(w.cols))
	err = w.read(ctx, batch, func(rows [][]any) error {
		st := target.InsertRows(w.cols, rows)
		if err := exec(st.SQL, st.Args...); err != nil {
			return fmt.Errorf("rows %d to %d: %w", n+1, n+int64(len(rows)), err)
		}
		n += int64(len(rows))
		w.progress(n)
		return nil
	})
	if err != nil {
		return fail(err)
	}
	if transactional {
		if err := sess.Commit(ctx); err != nil {
			return fail(err)
		}
	}
	return n, nil
}
