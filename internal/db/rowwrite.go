package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DropCreatedTable is the statement a failed WriteRows runs, where
// creating a table commits, to drop the table it created.
func DropCreatedTable(d Dialect, schema, table string) string {
	return "DROP TABLE " + QualifiedName(d, schema, table)
}

// RowSource hands a write its rows, as the INSERT takes them, at most n
// at a time, until it returns.
type RowSource func(ctx context.Context, n int, emit func(rows [][]any) error) error

// WritePlan is what WriteRows writes: rows into a table, which Create
// makes first when it is new, and Empty empties first when its rows are
// to go. Engine is the connection's, whose rules the write follows: it is
// passed apart from sess so tests can run another engine's rules on an
// in-memory SQLite session. Verb says what was done, in the errors, as
// "imported".
type WritePlan struct {
	Engine   Engine
	Target   *EditTarget
	Columns  []Column
	Create   string
	Empty    string
	Verb     string
	Progress func(int64)
}

// WriteRows writes rows into a table, in multi-row INSERTs on sess, after
// creating the table when plan.Create is set. In one transaction where the
// database has them: a failing row leaves nothing, the table created
// included. Where creating a table commits, on MySQL, or nothing is
// transactional, on ClickHouse, a failure drops the table it created
// (DropCreatedTable); on ClickHouse rows written into a table there stay.
// record is called with each statement it runs but the INSERTs, the DROP
// included.
func WriteRows(ctx context.Context, sess *Session, plan WritePlan, src RowSource, record func(sql string, took time.Duration, err error)) (int64, error) {
	engine, target := plan.Engine, plan.Target
	transactional := engine.Transactions()
	// A database of one connection shares its transaction with every
	// editor: never write into, or roll back, someone else's.
	if transactional && sess.Tx() != TxNone {
		return 0, errors.New("a transaction is open on this database: commit or roll it back first")
	}
	exec := func(sql string, args ...any) error {
		start := time.Now()
		_, err := sess.Exec(ctx, sql, args...)
		if !strings.HasPrefix(sql, "INSERT") {
			record(sql, time.Since(start), err)
		}
		return err
	}
	ddlCommits := plan.Create != "" && SchemaChangesCommit(engine)
	if ddlCommits {
		if err := exec(plan.Create); err != nil {
			return 0, err
		}
	}
	var n int64
	began := false
	fail := func(err error) (int64, error) {
		if cause := context.Cause(ctx); cause != nil {
			if errors.Is(err, cause) {
				err = fmt.Errorf("cancelled (%w)", cause)
			} else {
				err = fmt.Errorf("cancelled (%w): %w", cause, err)
			}
		}
		if errors.Is(err, ErrTxMayBeCommitted) {
			return 0, err
		}
		rctx, c := context.WithTimeout(context.Background(), 30*time.Second)
		defer c()
		lost := errors.Is(err, ErrTxLost)
		var rollbackErr, dropErr error
		if began {
			if !lost {
				if rerr := sess.Rollback(rctx); rerr != nil {
					rollbackErr = fmt.Errorf("Rolling back the transaction failed: %w", rerr)
				}
			}
			n = 0
		}
		if ddlCommits {
			// Only the table this write created, and nothing was in it.
			drop := DropCreatedTable(target.Dialect, target.Schema, target.Table)
			start := time.Now()
			_, derr := sess.Exec(rctx, drop)
			if errors.Is(derr, ErrSessionReset) {
				start = time.Now()
				_, derr = sess.Exec(rctx, drop)
			}
			record(drop, time.Since(start), derr)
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
			return n, fmt.Errorf("%w\n\n%s has no transactions: the %d rows before stay in %s", err, engine.Label(), n, target.Table)
		case plan.Create != "":
			return 0, fmt.Errorf("%w\n\nNothing was %s, and the table was not created", err, plan.Verb)
		}
		return 0, fmt.Errorf("%w\n\nNothing was %s: the transaction was rolled back", err, plan.Verb)
	}
	if transactional {
		if err := sess.Begin(ctx); err != nil {
			if ddlCommits {
				return fail(err)
			}
			return 0, err
		}
		began = true
	}
	if plan.Create != "" && !ddlCommits {
		if err := exec(plan.Create); err != nil {
			return fail(err)
		}
	}
	if plan.Empty != "" {
		if err := exec(plan.Empty); err != nil {
			return fail(err)
		}
	}
	batch := InsertBatch(engine, len(plan.Columns))
	err := src(ctx, batch, func(rows [][]any) error {
		st := target.InsertRows(plan.Columns, rows)
		if err := exec(st.SQL, st.Args...); err != nil {
			return fmt.Errorf("rows %d to %d: %w", n+1, n+int64(len(rows)), err)
		}
		n += int64(len(rows))
		plan.Progress(n)
		return nil
	})
	if err != nil {
		return fail(err)
	}
	if transactional {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		// A COMMIT once sent is not cut short by ctx: cut, its outcome
		// would be unknown, and fail would drop a table that may have
		// committed.
		commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), AfterStepsWait)
		defer cancel()
		if err := sess.Commit(commitCtx); err != nil {
			if errors.Is(err, ErrTxLost) || errors.Is(err, ErrTxMayBeCommitted) || errors.Is(err, context.DeadlineExceeded) {
				return 0, fmt.Errorf("committing failed (the changes may or may not have been saved): %w", err)
			}
			return fail(err)
		}
	}
	return n, nil
}
