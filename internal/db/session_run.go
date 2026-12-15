package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Exec runs a statement that returns no rows, and reports how many rows it
// changed, -1 when the driver does not say.
func (s *Session) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	return s.exec(ctx, query, nil, true, args...)
}

// ExecChange runs a change of rows the app made, as a grid edit, and
// returns the rows it changed itself (ownRowCountSQL): not those of the
// triggers it fired. The count is the batch's last result: a trigger
// that selects rows sends its results before it.
func (s *Session) ExecChange(ctx context.Context, query string, args ...any) (int64, error) {
	r, ok := s.db.rules()
	if !ok || r.ownRowCountSQL() == "" {
		return s.exec(ctx, query, nil, false, args...)
	}
	c, err := s.Query(ctx, query+";\n"+r.ownRowCountSQL(), args...)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	following, err := c.ReadAll(1)
	if err != nil {
		return 0, err
	}
	last := c
	if len(following) > 0 {
		last = following[len(following)-1]
	}
	counts, err := last.Fetch(2)
	if err != nil {
		return 0, err
	}
	if len(counts) != 1 || last.Truncated() || len(counts[0]) != 1 {
		return 0, errors.New("the change's row count did not come as one value")
	}
	return strconv.ParseInt(Display(counts[0][0]), 10, 64)
}

// exec is Exec. On a pool of one connection, check, when set, refuses the
// statement once it holds the connection, so that no other session's
// statement comes between (mayEndSharedTx, mayControlSharedTx). userRan
// reads what the server printed, as the app's own statements print none.
func (s *Session) exec(ctx context.Context, query string, check func() error, userRan bool, args ...any) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil {
		return 0, err
	}
	ctx, args, err := withServerParams(ctx, s.db.Config.Engine, args)
	if err != nil {
		return 0, err
	}
	ctx = context.WithValue(ctx, messagesKey{}, &s.messages)
	shared, err := s.sharedConn(ctx)
	if err != nil {
		return 0, err
	}
	if shared != nil {
		defer shared.Close()
		s.refreshSharedTx(shared)
		if check != nil {
			if err := check(); err != nil {
				return 0, err
			}
		}
	}
	if err := s.holdDriverTransaction(); err != nil {
		return 0, err
	}
	wasTx := s.txState()
	// Read s.conn and s.q on each call: a retry replaces them.
	run := func() (int64, *cancelWatch, error) {
		ctx, watch := s.watchCancel(ctx, wasTx)
		defer watch.stop()
		if r, ok := s.db.rules(); ok && r.execUnprepared() && len(args) == 0 && s.conn != nil {
			n, err := execExtended(ctx, s.conn, query)
			return n, watch, err
		}
		q := s.q
		if shared != nil {
			q = shared
		}
		res, err := q.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, watch, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return -1, watch, nil
		}
		return n, watch, nil
	}
	n, watch, err := run()
	if err != nil && s.retry(ctx, err, wasTx) {
		if err := s.takeReset(); err != nil {
			return 0, err
		}
		n, watch, err = run()
	}
	if err != nil {
		// Said cancelled only once afterError read the server's error: a
		// deadline's reads as a network error, which drops the connection.
		// A statement that ended without an error after its cancel ran,
		// and is reported as it ran.
		err = watch.cancelled(s.afterError(err, wasTx))
	}
	s.ran = s.ran || s.conn != nil
	s.afterStatement(query, err, shared, userRan)
	if err != nil {
		return 0, err
	}
	return n, nil
}

// Query runs a statement and returns a cursor over its rows. The cursor
// holds the session until it is closed or the next statement runs.
func (s *Session) Query(ctx context.Context, query string, args ...any) (*Cursor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil {
		return nil, err
	}
	ctx, args, err := withServerParams(ctx, s.db.Config.Engine, args)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, messagesKey{}, &s.messages)
	shared, err := s.sharedConn(ctx)
	if err != nil {
		return nil, err
	}
	if shared != nil {
		defer shared.Close()
		s.refreshSharedTx(shared)
	}
	if err := s.holdDriverTransaction(); err != nil {
		return nil, err
	}
	wasTx := s.txState()
	// Read s.q on each call: a retry replaces it. The watch goes on with
	// the rows, until the cursor lets them go.
	run := func() (*sql.Rows, *cancelWatch, error) {
		ctx, watch := s.watchCancel(ctx, wasTx)
		q := s.q
		if shared != nil {
			q = shared
		}
		rows, err := q.QueryContext(ctx, query, args...)
		if err != nil {
			watch.stop()
		}
		return rows, watch, err
	}
	rows, watch, err := run()
	if err != nil && s.retry(ctx, err, wasTx) {
		if err := s.takeReset(); err != nil {
			return nil, err
		}
		rows, watch, err = run()
	}
	if err != nil {
		err = watch.cancelled(s.afterError(err, wasTx)) // as in exec
		s.ran = s.ran || s.conn != nil
		s.afterStatement(query, err, shared, true)
		return nil, err
	}
	r, ok := s.db.rules()
	c, err := newCursor(rows, watch, ok && r.bytesAreBinary())
	if err == nil {
		c.batch = ok && r.readsAllResults()
	}
	if err == nil {
		c.pool = s.db
		if err = watch.ranPastCancel(); err != nil {
			c.Close() // its rows go unread
		}
	}
	if err == nil && shared != nil {
		// The one connection is everyone's: read the rows now rather
		// than hold it while the user looks at the first page.
		err = c.buffer(MaxRows)
	}
	// Rows still to come count once the next statement finds them read
	// without an error (ensureConnection): the statement may yet end with
	// its connection.
	s.ran = s.ran || s.conn != nil && (err != nil || !c.HoldsConnection())
	s.afterStatement(query, err, shared, true)
	if err != nil {
		return nil, err
	}
	if shared == nil {
		s.cursor = c
	}
	return c, nil
}

// afterStatement records the transaction state after a statement. After
// a statement the user ran, it also reads what the server printed, in one
// query where the engine supports that. The app's own statements print
// nothing, so only the transaction is read after them. When that one query
// fails in a way that leaves the connection unusable, or runs out of time,
// the statement's verbs give the state, as reading again would fail too.
func (s *Session) afterStatement(query string, err error, shared *sql.Conn, userRan bool) {
	if userRan {
		switch s.readTxStateAndMessages(shared) {
		case combinedRead:
			return
		case combinedReadUnusable:
			s.verbs = s.verbs.after(s.db.Config.Engine, query, err, s.rollsBackOnTimeout)
			return
		}
	}
	s.noteStatement(query, err, shared)
	if userRan {
		s.readMessages()
	}
}

// RunExplain gets a plan on the session: run's Before steps, in order,
// then statement, which runs run's Statement and its Read, then run's
// After steps, which run even when a step or the statement failed, ctx
// ended or statement panicked, on a context of their own, so that the
// session is not left as Before set it: under SQL Server's SHOWPLAN_XML,
// statements are compiled, never run. statement is not called once a
// Before step failed. A connection lost before After took Before's
// settings with it, and gets none; one on which an After step failed is
// dropped, which the next statement is told of (ErrSessionReset). step
// is told of each step sent, for the audit log. What the statement wrote
// for its plan goes before After runs (discardExplain).
func (s *Session) RunExplain(ctx context.Context, run ExplainRun, step func(sql string, took time.Duration, err error),
	statement func(context.Context) error) (err error) {
	if len(run.Before)+len(run.After)+len(run.Discard) == 0 {
		return statement(ctx)
	}
	send := func(ctx context.Context, sql string) error {
		start := time.Now()
		_, err := s.Exec(ctx, sql)
		step(sql, time.Since(start), err)
		return err
	}
	s.mu.Lock()
	wasTx := s.txState()
	s.mu.Unlock()
	beforeSent := false
	statementCalled := false
	for _, sql := range run.Before {
		if err = send(ctx, sql); err == nil {
			beforeSent = true
			continue
		}
		if !errors.Is(err, ErrSessionReset) && !errors.Is(err, ErrTxLost) && !errors.Is(err, ErrSessionClosed) {
			beforeSent = true
		}
		break
	}
	held := s.heldRunner()
	defer func() {
		var discardErr, afterErr error
		if len(run.Discard) > 0 && statementCalled {
			discardErr = s.discardExplain(ctx, run.Discard, wasTx, held, step, send)
		}
		if len(run.After) > 0 && (beforeSent || len(run.Before) == 0 && statementCalled) {
			afterHeld := held
			if len(run.Before) == 0 && afterHeld == nil {
				afterHeld = s.heldRunner()
			}
			if afterHeld != nil {
				afterErr = s.runAfter(ctx, run.After, afterHeld, send)
			}
		}
		err = errors.Join(err, discardErr, afterErr)
	}()
	if err != nil {
		return err
	}
	statementCalled = true
	return statement(ctx)
}

// discardExplain removes what an explain's statement wrote for its plan,
// when steps are set: a transaction the session held none of before the
// run, and holds now, is rolled back (Rollback), which removes all the run
// wrote; inside one held before, the steps run, as After's do. A failed
// rollback drops the connection, as a failed After step does: it would
// hold a transaction of the app's own.
func (s *Session) discardExplain(ctx context.Context, steps []string, wasTx TxState, held runner,
	step func(string, time.Duration, error), send func(context.Context, string) error) error {
	if len(steps) == 0 {
		return nil
	}
	if wasTx != TxNone {
		return s.runAfter(ctx, steps, held, send)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), AfterStepsWait)
	defer cancel()
	s.mu.Lock()
	cur := s.q
	open := cur != nil && s.txState() != TxNone
	s.mu.Unlock()
	if !open {
		return nil
	}
	start := time.Now()
	err := s.Rollback(ctx)
	step(endStatement(s.db.Config.Engine, false), time.Since(start), err)
	if err != nil {
		s.mu.Lock()
		if s.q == cur && s.conn != nil {
			err = errors.Join(err, s.drop())
		}
		s.mu.Unlock()
	}
	return err
}

// heldRunner is what the session runs statements on now, nil once its
// connection was lost.
func (s *Session) heldRunner() runner {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.q
}

// runAfter sends an explain's After steps on held, the connection Before
// set, while the session still holds it, and drops it when one fails.
func (s *Session) runAfter(ctx context.Context, after []string, held runner, send func(context.Context, string) error) error {
	if held == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), AfterStepsWait)
	defer cancel()
	var errs []error
	for _, sql := range after {
		// Sent on a connection made again, it would take the session's
		// ErrSessionReset, and on a new connection do nothing.
		if s.heldRunner() != held {
			break
		}
		if err := send(ctx, sql); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		s.mu.Lock()
		if s.q == held && s.conn != nil {
			errs = append(errs, s.drop())
		}
		s.mu.Unlock()
	}
	return errors.Join(errs...)
}

// readAsideSavepoint names the savepoint ReadAside reads behind.
const readAsideSavepoint = "dgopher_read"

// ReadAside runs read on the session behind a savepoint when a
// transaction is open on it and the engine has savepoints
// (Engine.Savepoints), so that read failing leaves the transaction as it
// was: an error rolls back to the savepoint and releases it, success
// releases it. Elsewhere read runs as it is: with no transaction, with
// none to nest in, on an engine without savepoints, and on a pool of one
// connection, whose sessions share their transaction, which nothing sent
// here may begin or end. A connection lost in read took the transaction
// with it, and nothing is sent after it. A read refused as the first
// statement on a connection made again (ErrSessionReset) sent nothing,
// and leaves that refusal for the statement it was read for.
func (s *Session) ReadAside(ctx context.Context, read func(context.Context) error) (err error) {
	defer func() {
		if errors.Is(err, ErrSessionReset) {
			s.mu.Lock()
			s.resetPending = true
			s.mu.Unlock()
		}
	}()
	if s.db.single || !s.db.Config.Engine.Savepoints() || s.Tx() != TxOpen {
		return read(ctx)
	}
	if _, err := s.exec(ctx, "SAVEPOINT "+readAsideSavepoint, nil, false); err != nil {
		return fmt.Errorf("the read could not be set behind a savepoint in the open transaction: %w", err)
	}
	err = read(ctx)
	// The savepoint's end goes out on a context of its own: a read cut
	// short by ctx must still give the transaction back as it was.
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), AfterStepsWait)
	defer cancel()
	if err == nil {
		_, err = s.exec(end, "RELEASE SAVEPOINT "+readAsideSavepoint, nil, false)
		return err
	}
	if errors.Is(err, ErrTxLost) {
		return err
	}
	_, undoErr := s.exec(end, "ROLLBACK TO SAVEPOINT "+readAsideSavepoint, nil, false)
	if undoErr == nil {
		_, undoErr = s.exec(end, "RELEASE SAVEPOINT "+readAsideSavepoint, nil, false)
	}
	if undoErr != nil {
		return fmt.Errorf("%w\nand rolling back to the savepoint before it failed too: %w", err, undoErr)
	}
	return err
}

// CurrentSchema is the schema the session's unqualified names resolve in,
// as its own statements (SET search_path, USE) left it. On a connection
// made again, it is the new one's, read without refusing (ErrSessionReset).
func (s *Session) CurrentSchema(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureConnection(ctx); err != nil {
		return "", err
	}
	return s.db.Dialect.CurrentSchema(ctx, s.q)
}

// SessionDatabase is the database the session works in, read on the
// server where a statement can move it to another (sessionDatabaseSQL);
// ok is false where none can, or when the session has no live connection
// (including a pending reset or lost transaction).
func (s *Session) SessionDatabase(ctx context.Context) (name string, ok bool, err error) {
	r, isSQL := s.db.rules()
	if !isSQL || r.sessionDatabaseSQL() == "" {
		return "", false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.resetPending || s.txLost != nil || s.conn == nil || s.q == nil {
		return "", false, nil
	}
	names, err := queryStrings(ctx, s.q, r.sessionDatabaseSQL())
	if err != nil || len(names) != 1 {
		return "", true, err
	}
	return names[0], true, nil
}
