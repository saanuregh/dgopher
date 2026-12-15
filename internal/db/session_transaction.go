package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"
)

// TxState is whether a session holds a transaction open.
type TxState int

const (
	TxNone   TxState = iota
	TxOpen           // statements wait for COMMIT or ROLLBACK
	TxFailed         // PostgreSQL, DuckDB: an error aborted it; only ROLLBACK helps
)

// rollBackOwnSharedTx rolls back, as the session closes, the transaction
// of a pool of one connection when this session began it, and leaves it
// to no session. It checks again and rolls back holding the connection, so
// that no other session's statement comes between: a COMMIT and BEGIN
// there would make the ROLLBACK end another's transaction. A session that
// does not own the transaction cannot come to own it, as Close holds s.mu.
// It waits for the connection however long another statement holds it:
// Close runs off the UI thread, and closing the pool ends the wait.
// Meanwhile, and should the ROLLBACK fail, the transaction stays this
// session's, for no other session's statement to take it and its COMMIT
// to commit what this session left (noteStatement).
func (s *Session) rollBackOwnSharedTx() {
	if state, owner := s.db.SharedTx(); state == TxNone || owner != s {
		return
	}
	conn, err := s.db.SQL.Conn(context.Background())
	if err != nil {
		return // the pool is closed, and the transaction with it
	}
	defer conn.Close()
	if state, owner := s.db.SharedTx(); state == TxNone || owner != s {
		return
	}
	if _, err := conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		// Unless the connection shows it ended anyway.
		s.refreshSharedTx(conn)
		return
	}
	s.db.txMu.Lock()
	defer s.db.txMu.Unlock()
	if s.db.txOwner == s {
		s.db.txOwner, s.db.sharedTx = nil, TxNone
	}
}

// Tx reports the session's transaction. On a pool of one connection, it is
// the transaction every session shares, whichever began it (OwnsTx).
func (s *Session) Tx() TxState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.txState()
}

// OwnsTx reports whether the open transaction is this session's: on a pool
// of one connection, whether this session began the transaction the
// others share; otherwise, whether one is open on its connection.
func (s *Session) OwnsTx() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db.single {
		state, owner := s.db.SharedTx()
		return state != TxNone && owner == s
	}
	return s.txState() != TxNone
}

// AutocommitOff reports autocommit off on the session's connection, as
// the server reports it however it was turned off: MySQL's autocommit,
// SQL Server's IMPLICIT_TRANSACTIONS. The next statement that reads or
// writes a table begins a transaction. It is false on other engines, and
// while rows still to read hold the connection; true when SQL Server's
// cannot be read.
func (s *Session) AutocommitOff() bool {
	if r, ok := s.db.rules(); !ok || !r.autocommitMayBeOff() {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		return false
	}
	off, _ := readAutocommitOff(s.db.Config.Engine, s.conn, s.cursor == nil || !s.cursor.HoldsConnection())
	return off
}

// SharedTx reports the transaction of a pool of one connection, which its
// sessions share, and the session that began it, as the last statement
// on the connection left them; TxNone and nil on other pools. It never
// waits for a running statement.
func (d *DB) SharedTx() (state TxState, owner *Session) {
	if !d.single {
		return TxNone, nil
	}
	d.txMu.Lock()
	defer d.txMu.Unlock()
	return d.sharedTx, d.txOwner
}

// txState reads the transaction from the driver, whatever the user typed;
// a pool of one connection keeps what its last statement left
// (noteStatement), as reading DuckDB's takes statements.
func (s *Session) txState() TxState {
	if s.db.single {
		s.db.txMu.Lock()
		defer s.db.txMu.Unlock()
		return s.db.sharedTx
	}
	if s.conn == nil {
		return TxNone
	}
	if state, ok := readTxState(context.Background(), s.db.Config.Engine, s.conn); ok {
		return state
	}
	return s.verbs.tx
}

// Begin opens a transaction. On a pool of one connection, while a
// transaction another session began is open, it is refused (ErrNotOwner)
// and nothing is sent, as ExecTransactionControl refuses one.
func (s *Session) Begin(ctx context.Context) error {
	_, err := s.exec(ctx, BeginStatement(s.db.Config.Engine), s.mayControlSharedTx, false)
	return err
}

// Commit commits the open transaction; a failed one is rolled back
// instead (ErrTxFailed). On a pool of one connection, only the session
// that began the transaction ends it (ErrNotOwner, ErrNoTransaction), and
// whether it failed is read on the connection before the COMMIT is sent:
// a statement outside the sessions, as an interrupted catalog read, can
// abort DuckDB's.
func (s *Session) Commit(ctx context.Context) error {
	if r, ok := s.db.rules(); ok && r.driverCommitsStatements() {
		return s.endThroughDriver(ctx, true)
	}
	if s.Tx() != TxFailed {
		_, err := s.exec(ctx, "COMMIT", s.mayCommitSharedTx, false)
		if err == nil {
			err = s.commitImplicit(ctx)
		}
		if !errors.Is(err, errSharedTxFailed) {
			return err
		}
	}
	return s.rollBackFailedTx(ctx)
}

// rollBackFailedTx rolls back an aborted transaction instead of committing
// it: ErrTxFailed when the rollback succeeded, ownership or state refusals
// as they are, and any other rollback error wrapped rather than claiming
// the transaction was rolled back.
func (s *Session) rollBackFailedTx(ctx context.Context) error {
	_, err := s.exec(ctx, "ROLLBACK", s.mayEndSharedTx, false)
	switch {
	case err == nil:
		return ErrTxFailed
	case errors.Is(err, ErrNotOwner), errors.Is(err, ErrNoTransaction):
		return err
	default:
		return fmt.Errorf("the transaction failed before the commit, and rolling it back failed: %w", err)
	}
}

// commitImplicit commits, once, the transaction the session began
// implicitly and the app's Begin nested in (implicitTransactionsSQL);
// another left open is ErrStillOpen.
func (s *Session) commitImplicit(ctx context.Context) error {
	r, ok := s.db.rules()
	if !ok || r.implicitTransactionsSQL() == "" || s.Tx() == TxNone {
		return nil
	}
	on, err := s.queryStrings(ctx, r.implicitTransactionsSQL())
	if err != nil {
		return err
	}
	if len(on) == 1 && on[0] == "1" {
		if _, err := s.exec(ctx, "COMMIT", nil, false); err != nil {
			return err
		}
	}
	if s.Tx() != TxNone {
		return ErrStillOpen
	}
	return nil
}

// mayCommitSharedTx is mayEndSharedTx, and refuses the COMMIT of a failed
// transaction (errSharedTxFailed), which DuckDB would answer with a
// rollback and no error.
func (s *Session) mayCommitSharedTx() error {
	if err := s.mayEndSharedTx(); err != nil {
		return err
	}
	if state, _ := s.db.SharedTx(); state == TxFailed {
		return errSharedTxFailed
	}
	return nil
}

// Rollback rolls the open transaction back; on a pool of one connection,
// only the session that began it does (ErrNotOwner, ErrNoTransaction).
func (s *Session) Rollback(ctx context.Context) error {
	if r, ok := s.db.rules(); ok && r.driverCommitsStatements() {
		return s.endThroughDriver(ctx, false)
	}
	_, err := s.exec(ctx, "ROLLBACK", s.mayEndSharedTx, false)
	return err
}

// endThroughDriver commits, or rolls back, the session's transaction by
// the driver's own call, as a driver that commits each statement by
// itself must be told it ended (driverCommitsStatements): Oracle's
// READ_ONLY session refuses the COMMIT and ROLLBACK statements, not the
// calls. The transaction is read again after.
func (s *Session) endThroughDriver(ctx context.Context, commit bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil {
		return err
	}
	wasTx := s.txState()
	err := s.endInDriver(ctx, commit)
	if err != nil {
		err = s.afterError(err, wasTx)
	}
	s.ran = s.ran || s.conn != nil
	s.noteStatement(endStatement(s.db.Config.Engine, commit), err, nil)
	return err
}

// endInDriver ends the transaction by the driver's commit or rollback
// call, which the driver then follows by committing each statement again.
func (s *Session) endInDriver(ctx context.Context, commit bool) error {
	err := s.conn.Raw(func(dc any) error {
		b, ok := dc.(driver.ConnBeginTx)
		if !ok {
			return errors.New("the driver cannot end a transaction")
		}
		tx, err := b.BeginTx(ctx, driver.TxOptions{})
		if err != nil {
			return err
		}
		if commit {
			return tx.Commit()
		}
		return tx.Rollback()
	})
	s.driverHolds = false
	return err
}

// holdDriverTransaction tells a driver that commits each statement by
// itself (driverCommitsStatements) whether the server holds a transaction
// open, as read after the last statement: while one is, it must hold the
// statements in it rather than commit them; once none is, it commits each
// again. Its BeginTx sends nothing; its commit, sent once the server holds
// no transaction, ends none.
func (s *Session) holdDriverTransaction() error {
	r, ok := s.db.rules()
	if !ok || !r.driverCommitsStatements() || s.conn == nil {
		return nil
	}
	hold := s.verbs.tx != TxNone
	if hold == s.driverHolds {
		return nil
	}
	err := s.conn.Raw(func(dc any) error {
		b, ok := dc.(driver.ConnBeginTx)
		if !ok {
			return errors.New("the driver cannot begin a transaction")
		}
		tx, err := b.BeginTx(context.Background(), driver.TxOptions{})
		if err != nil || hold {
			return err
		}
		return tx.Commit()
	})
	if err != nil {
		return fmt.Errorf("the driver could not follow the transaction, so the statement was not run: %w", err)
	}
	s.driverHolds = hold
	return nil
}

// mayControlSharedTx refuses a statement that begins or ends a
// transaction on a pool of one connection while another session's is
// open.
func (s *Session) mayControlSharedTx() error {
	s.db.txMu.Lock()
	defer s.db.txMu.Unlock()
	if s.db.sharedTx != TxNone && s.db.txOwner != nil && s.db.txOwner != s {
		return ErrNotOwner
	}
	return nil
}

// mayEndSharedTx refuses to end the transaction of a pool of one
// connection when another session began it or none is open.
func (s *Session) mayEndSharedTx() error {
	if state, _ := s.db.SharedTx(); state == TxNone {
		return ErrNoTransaction
	}
	return s.mayControlSharedTx()
}

// followsTransactionByVerbs reports whether a session of an engine knows
// its transaction by its statements' verbs: so does an engine without
// rules, but not Redis, which keeps none.
func followsTransactionByVerbs(e Engine) bool {
	if r, ok := SQL(e); ok {
		return r.followsTransactionByVerbs()
	}
	return e.IsSQL()
}

// noteStatement follows the transaction after a statement, err being its
// error. On a pool of one connection it reads it on shared, the connection
// the statement ran on, before another session's statement can come
// between; elsewhere txState reads it whenever asked, and the statements'
// verbs are followed only when the driver cannot tell.
func (s *Session) noteStatement(query string, err error, shared *sql.Conn) {
	e := s.db.Config.Engine
	if !followsTransactionByVerbs(e) {
		return // PostgreSQL's is read whenever asked; the others keep none
	}
	if shared != nil {
		// DuckDB's is read with statements (duckTxState).
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.db.txMu.Lock()
		lastTxID := s.db.lastTxID
		s.db.txMu.Unlock()
		state, ok := readTxStateWithLastID(ctx, s.db.Config.Engine, shared, &lastTxID)
		s.db.txMu.Lock()
		defer s.db.txMu.Unlock()
		s.db.lastTxID = lastTxID
		if !ok {
			state = txByVerbs{tx: s.db.sharedTx}.after(e, query, err, nil).tx
		}
		s.db.sharedTx = state
		switch {
		case state == TxNone:
			s.db.txOwner = nil
		case s.db.txOwner == nil:
			s.db.txOwner = s // who began it
		}
		return
	}
	if s.conn == nil {
		return // lost, and its transaction with it
	}
	if r, ok := SQL(e); ok && r.transactionStateSQL() != "" {
		s.verbs = s.serverTxState(r.transactionStateSQL(), query, err)
		return
	}
	// Only DuckDB's reading takes a statement, and its pool is of one.
	if _, ok := readTxState(context.Background(), s.db.Config.Engine, s.conn); !ok {
		s.verbs = s.verbs.after(e, query, err, s.rollsBackOnTimeout)
	}
}

// serverTxState reads whether the server holds a transaction open for the
// session (transactionStateSQL), whatever the statement did; when it
// cannot be read, the statement's verbs say, keeping one open in doubt.
func (s *Session) serverTxState(query, statement string, err error) txByVerbs {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var id sql.NullString
	if rerr := s.conn.QueryRowContext(ctx, query).Scan(&id); rerr != nil {
		return s.verbs.after(s.db.Config.Engine, statement, err, s.rollsBackOnTimeout)
	}
	if id.Valid {
		return txByVerbs{tx: TxOpen}
	}
	return txByVerbs{tx: TxNone}
}

// refreshSharedTx reads again, on shared, the one connection of a pool of
// one held, a transaction recorded open on it: a statement that ran on it
// outside the sessions, as a catalog read, may have ended it or, on
// DuckDB, aborted it. With none recorded open it sends nothing. An ended
// transaction is left to no session, as noteStatement leaves it.
func (s *Session) refreshSharedTx(shared *sql.Conn) {
	s.db.txMu.Lock()
	recorded, lastTxID := s.db.sharedTx, s.db.lastTxID
	s.db.txMu.Unlock()
	if recorded == TxNone {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	state, ok := readTxStateWithLastID(ctx, s.db.Config.Engine, shared, &lastTxID)
	if !ok {
		return
	}
	s.db.txMu.Lock()
	defer s.db.txMu.Unlock()
	s.db.lastTxID, s.db.sharedTx = lastTxID, state
	if state == TxNone {
		s.db.txOwner = nil
	}
}

// rollsBackOnTimeout reports MySQL's innodb_rollback_on_timeout, under
// which a lock wait timeout rolls back the whole transaction; false when
// unknown, which keeps the transaction shown.
func (s *Session) rollsBackOnTimeout() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var on bool
	return s.conn.QueryRowContext(ctx, "SELECT @@innodb_rollback_on_timeout").Scan(&on) == nil && on
}

// sharedConn takes the one connection of a pool of one for a statement,
// nil elsewhere, so that the statement and the reading of the transaction
// it left run with no other session's statement between them.
func (s *Session) sharedConn(ctx context.Context) (*sql.Conn, error) {
	if !s.db.single {
		return nil, nil
	}
	return s.db.SQL.Conn(ctx)
}

// ExecTransactionControl runs a statement typed to begin or end a
// transaction, as BEGIN or COMMIT. On a pool of one connection, while a
// transaction another session began is open, it is refused (ErrNotOwner)
// and nothing is sent: only that session ends it, and a BEGIN would fail
// and, on DuckDB, abort it.
//
// A COMMIT of a shared transaction that failed is not sent either: DuckDB
// would answer it with a rollback and no error. It is rolled back, as
// Commit does, and ErrTxFailed says that nothing was committed.
func (s *Session) ExecTransactionControl(ctx context.Context, query string) (int64, error) {
	words := leadingWords(s.db.Config.Engine, query)
	ends, chains := endsTransaction(words)
	commits := ends && (wordAt(words, 0) == "COMMIT" || wordAt(words, 0) == "END")
	if r, ok := s.db.rules(); ok && r.driverCommitsStatements() && ends && !chains &&
		(len(words) == 1 || len(words) == 2 && words[1] == "WORK" || len(words) == 2 && words[1] == ";") {
		// A plain COMMIT or ROLLBACK is the driver's call, which ends the
		// transaction on a read-only session too, and tells the driver.
		return 0, s.endThroughDriver(ctx, commits)
	}
	n, err := s.exec(ctx, query, func() error {
		if err := s.mayControlSharedTx(); err != nil || !commits {
			return err
		}
		if state, _ := s.db.SharedTx(); state == TxFailed {
			return errSharedTxFailed
		}
		return nil
	}, true)
	if !errors.Is(err, errSharedTxFailed) {
		return n, err
	}
	return 0, s.rollBackFailedTx(ctx)
}
