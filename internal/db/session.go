package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Session is one connection of the pool kept for an editor, so that what a
// user sets (search_path, temporary tables, an open transaction) lasts
// from statement to statement, as in a terminal client.
type Session struct {
	db *DB

	closeOnce sync.Once
	closeErr  error

	mu     sync.Mutex
	conn   *sql.Conn // nil for a pool of one connection, which q is then
	q      runner
	cursor *Cursor
	// verbs follows the transaction from the statements, for when the
	// driver cannot tell (readTxState).
	verbs txByVerbs
	// connectionID names the connection to cancelQuerySQL
	// (connectionIDSQL), 0 when unread.
	connectionID int64
	closed       bool
	// ran is set once a statement ran on the connection, which may then
	// hold what it set; resetPending, once such a connection was lost:
	// the next statement is refused (ErrSessionReset).
	ran          bool
	resetPending bool
	// sentAt is when the session last sent something, a keep-alive ping
	// included (DB.KeepAlive); txLost, the loss of the transaction a
	// failed keep-alive ping found open, which the next statement reports.
	sentAt time.Time
	txLost error
	// messages keeps what the server said besides results and errors, as
	// SQL Server's PRINT, until TakeMessages.
	messages messageLog
	// driverHolds is set while a driver that commits each statement by
	// itself (driverCommitsStatements) has been told a transaction is
	// open, so that it holds the statements in it.
	driverHolds bool
}

// ErrSessionClosed is the error of statements sent to a closed session:
// it never reconnects, which would run them outside the transaction the
// session had.
var ErrSessionClosed = errors.New("the session is closed")

// ErrSessionReset is returned once, instead of running the statement, by
// the first statement after the session's connection was lost and made
// again, unless the session had run nothing: a statement relying on what
// the old connection had set would otherwise run elsewhere, as an INSERT
// in the default schema.
var ErrSessionReset = errors.New("the connection was lost and made again: USE, search_path, role, variables and temporary tables were reset; run the statement again to run it on the new connection")

// Session starts a session on a connection of its own.
func (d *DB) Session(ctx context.Context) (*Session, error) {
	d.touch()
	if d.isClosed() {
		return nil, ErrDBClosed
	}
	s := &Session{db: d, sentAt: time.Now()}
	if err := s.connect(ctx); err != nil {
		return nil, err
	}
	if !d.addSession(s) {
		s.Close()
		return nil, ErrDBClosed
	}
	return s, nil
}

// DB returns the pool the session belongs to.
func (s *Session) DB() *DB { return s.db }

// runner is what runs statements: a connection of the session's own, or
// the pool of one connection.
type runner interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func (s *Session) connect(ctx context.Context) error {
	if s.db.single {
		s.q, s.verbs = s.db.SQL, txByVerbs{}
		return nil
	}
	conn, err := s.db.SQL.Conn(ctx)
	if err != nil {
		return err
	}
	if r, ok := s.db.rules(); ok && r.connectionIDSQL() != "" && s.db.cancelConnector != nil {
		// Remembered to cancel queries from another connection
		// (watchCancel), as MySQL's KILL QUERY: the driver only drops its
		// own. 0, which sends nothing, when unread: the id of a lost
		// connection could be another's by now.
		var id int64
		if err := conn.QueryRowContext(ctx, r.connectionIDSQL()).Scan(&id); err != nil {
			id = 0
		}
		s.connectionID = id
	}
	if r, ok := s.db.rules(); ok {
		for _, text := range r.sessionStartSQL() {
			if _, err := conn.ExecContext(ctx, text); err != nil {
				discard(conn)
				return err
			}
		}
	}
	if s.db.bindMessages != nil {
		// Never returned to the pool (discard), so bound for good.
		s.db.bindMessages(conn, &s.messages)
	}
	s.conn, s.q, s.verbs, s.ran, s.driverHolds = conn, conn, txByVerbs{}, false, false
	return nil
}

// Close ends the session, rolling back what it left uncommitted, and
// closes its connection rather than return it to the pool. On a driver
// that commits as it closes the connection (driverCommitsStatements), a
// rollback that failed is ErrTxMayBeCommitted, as in drop. Close is
// idempotent and returns the same error to every caller.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = s.close()
	})
	return s.closeErr
}

func (s *Session) close() error {
	// Keep s registered in s.db.sessions until rollback and discard finish
	// so DB.Close waits for in-flight teardown before closing the route.
	defer s.db.removeSession(s)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeCursor()
	s.closed = true
	if s.q == nil {
		return nil
	}
	var txErr error
	// Roll back what this session left open; on a pool of one connection,
	// only a transaction this session began, not another editor's.
	if s.db.single {
		s.rollBackOwnSharedTx()
	} else if r, ok := s.db.rules(); ok && r.driverCommitsStatements() && s.conn != nil {
		txErr = s.rollBackBeforeLogoff()
	} else if s.txState() != TxNone {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		s.q.ExecContext(ctx, "ROLLBACK")
		cancel()
	}
	var err error
	if s.conn != nil {
		err = discard(s.conn)
	}
	s.conn, s.q = nil, nil
	return errors.Join(txErr, err)
}

// discard closes a session's connection for good: back in the pool, the
// next session would inherit what this one set, its schema, role,
// variables, locks, temporary tables and transaction. Returning
// driver.ErrBadConn from Raw has database/sql close it.
func discard(conn *sql.Conn) error {
	err := conn.Raw(func(any) error { return driver.ErrBadConn })
	conn.Close() // ErrConnDone: Raw closed it
	if errors.Is(err, driver.ErrBadConn) {
		return nil
	}
	return err
}

// ErrTxFailed is the error of a commit of a transaction an error aborted:
// PostgreSQL and DuckDB answer such a COMMIT with a rollback, and no error.
var ErrTxFailed = errors.New("the transaction failed before the commit and was rolled back: nothing was committed")

// ErrNotOwner is the error of Commit and Rollback on a pool of one
// connection whose transaction another session began: only that session
// ends it, and nothing is sent.
var ErrNotOwner = errors.New("another editor began the transaction open on this connection, which its editors share: only that editor can commit or roll it back")

// ErrNoTransaction is the error of Commit and Rollback on a pool of one
// connection with no transaction open, as after another session's
// COMMIT: nothing is sent.
var ErrNoTransaction = errors.New("no transaction is open: it was already committed or rolled back")

// ErrStillOpen is the error of a Commit that left a transaction open, as
// one the user began around the app's: what ran in it is not committed.
var ErrStillOpen = errors.New("a transaction is still open after the commit, begun around this one: nothing is committed until it is")

// errSharedTxFailed refuses the COMMIT of a failed transaction of a pool
// of one connection, which Commit then rolls back.
var errSharedTxFailed = errors.New("the shared transaction failed")

// ready makes the session ready for a statement (ensureConnection), and
// refuses the statement once when the connection was made again after
// statements had run on the lost one.
func (s *Session) ready(ctx context.Context) error {
	s.db.touch()
	s.sentAt = time.Now()
	if err := s.ensureConnection(ctx); err != nil {
		return err
	}
	if err := s.takeTxLost(); err != nil {
		return err
	}
	return s.takeReset()
}

// ensureConnection closes the last cursor and reconnects a connection that
// went away while no transaction was open.
func (s *Session) ensureConnection(ctx context.Context) error {
	if s.closed {
		return ErrSessionClosed
	}
	if s.cursor != nil && !s.cursor.failed() && s.conn != nil {
		s.ran = true // the last query's rows came without an error
	}
	if s.cursor != nil && s.cursor.failed() && s.conn != nil {
		// A query that failed while its rows were read, as one cancelled,
		// can leave the connection unusable. A ping also refreshes the
		// transaction flags MySQL's driver keeps.
		wasTx := s.txState()
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.conn.PingContext(pctx)
		cancel()
		if err != nil {
			s.closeCursor()
			if dropErr := s.drop(); dropErr != nil {
				return fmt.Errorf("%w (%w)", dropErr, err)
			}
			if wasTx != TxNone {
				// The transaction went with the connection: say so, rather
				// than run this statement, a COMMIT say, on a new one.
				return fmt.Errorf("%w (%w)", ErrTxLost, err)
			}
		}
	}
	s.closeCursor()
	if s.q == nil {
		return s.connect(ctx)
	}
	return nil
}

// takeReset returns ErrSessionReset once after a connection was lost
// under statements that had run on it (drop).
func (s *Session) takeReset() error {
	if !s.resetPending {
		return nil
	}
	s.resetPending = false
	return ErrSessionReset
}

// retry reconnects after an error that database/sql guarantees came
// before the statement reached the server, unless a transaction was open:
// running the statement again is then safe, unless statements had run on
// the lost connection, which the caller then refuses (takeReset).
func (s *Session) retry(ctx context.Context, err error, wasTx TxState) bool {
	if s.conn == nil || !errors.Is(err, driver.ErrBadConn) || wasTx != TxNone {
		return false
	}
	s.drop()
	return s.connect(ctx) == nil
}

// drop closes a connection that was lost, or that the session gives up
// on. What statements had set on it went with it, which the next statement
// is told once (ErrSessionReset). A driver that commits each statement by
// itself (driverCommitsStatements) commits an open transaction as it
// closes the connection, as go-ora's logoff does, so the transaction is
// rolled back first; when that rollback failed, or ran out of time, on a
// connection not gone, the error is ErrTxMayBeCommitted.
func (s *Session) drop() error {
	var err error
	if r, ok := s.db.rules(); ok && r.driverCommitsStatements() && s.conn != nil {
		err = s.rollBackBeforeLogoff()
	}
	discard(s.conn)
	s.conn, s.q, s.verbs, s.driverHolds = nil, nil, txByVerbs{}, false
	s.resetPending = s.resetPending || s.ran
	s.ran = false
	return err
}

// rollBackBeforeLogoff rolls back an open transaction through the driver
// before the connection of a driver that commits as it closes it
// (driverCommitsStatements) is closed. A rollback that failed, or ran out
// of time, on a connection not gone, is ErrTxMayBeCommitted.
func (s *Session) rollBackBeforeLogoff() error {
	if s.txState() == TxNone {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var ne net.Error
	if err := s.endInDriver(ctx, false); err != nil && (!connectionLost(err) || errors.As(err, &ne) && ne.Timeout()) {
		return fmt.Errorf("%w (%w)", ErrTxMayBeCommitted, err)
	}
	return nil
}

func (s *Session) closeCursor() {
	if s.cursor != nil {
		s.cursor.abandon()
		s.cursor = nil
	}
}

// ErrClosedEarly is the error of a cursor closed by a later statement of
// its session before its last row was read.
var ErrClosedEarly = errors.New("the result was closed by a later statement before all its rows were read")

// ErrTxLost is wrapped in the errors of statements that lost their
// connection with a transaction open: the server rolled it back.
var ErrTxLost = errors.New("the connection was lost with a transaction open: the server rolled back its changes")

// ErrTxMayBeCommitted is wrapped in the errors of statements whose
// connection the session dropped with a transaction open after the
// rollback it sent first failed (drop), and in Close's error for the
// same case: closing the connection may have committed the transaction.
// It is ErrTxLost too (errors.Is), as the transaction is gone from the
// session either way.
var ErrTxMayBeCommitted error = txLostError("the connection was dropped with a transaction open, and its rollback failed: closing the connection may have committed the transaction's changes")

type txLostError string

func (e txLostError) Error() string        { return string(e) }
func (e txLostError) Is(target error) bool { return target == ErrTxLost }

// afterError drops a connection the driver reports broken, so that the
// next statement gets a new one. An open transaction is lost with it,
// which the error says.
func (s *Session) afterError(err error, wasTx TxState) error {
	if s.conn == nil {
		return err
	}
	lost := connectionLost(err)
	r, ok := s.db.rules()
	if !lost && ok && r.execUnprepared() {
		// pgx's connection, which PostgreSQL's family runs on, may have
		// closed with an ordinary error.
		lost = pgConnClosed(s.conn)
	}
	if !lost && ok && r.pingAfterError() {
		// The driver keeps the transaction's flags from OK packets, not
		// errors: a ping refreshes them, as after a deadlock, which rolled
		// the transaction back, or a failed CREATE TABLE, which committed
		// it.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		lost = s.conn.PingContext(ctx) != nil
		cancel()
	}
	if !lost {
		return err
	}
	if dropErr := s.drop(); dropErr != nil {
		return fmt.Errorf("%w (%w)", dropErr, err)
	}
	if wasTx != TxNone {
		return fmt.Errorf("%w (%w)", ErrTxLost, err)
	}
	return err
}
