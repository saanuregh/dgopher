package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// killGrace is how long a cancelled MySQL statement has, from the end of
// its context, to end after the KILL QUERY sent for it, before the driver
// drops its connection; a var that tests shorten.
var killGrace = 5 * time.Second

// cancelWatch follows the context of a MySQL statement, which the driver
// runs on a context of its own: MySQL's driver closes the connection when
// its context ends, and the session's transaction, variables, USE and
// temporary tables go with it. When the caller's context ends, the watch
// sends KILL QUERY, which stops the statement and keeps the connection,
// and ends the driver's context, as the caller's would have, only when the
// KILL could not be sent or the statement has not ended killGrace after
// the cancel. On other engines, and when no KILL can be sent, the driver
// runs on the caller's context, and the watch does nothing.
type cancelWatch struct {
	caller context.Context
	// cancelDriver ends the driver's context; nil when the driver runs on
	// the caller's.
	cancelDriver context.CancelFunc
	stopped      context.Context // ended by stop
	stopWatching context.CancelFunc
	exited       chan struct{} // closed as the watching goroutine returns
	once         sync.Once
	// fired is set when the caller's context ended before stop.
	fired atomic.Bool
}

// watchCancel returns the context the driver runs a statement on, and the
// watch that stops it when ctx ends (cancelWatch); the watch's stop must
// be called once the statement, and its rows, ended.
func (s *Session) watchCancel(ctx context.Context) (context.Context, *cancelWatch) {
	w := &cancelWatch{caller: ctx}
	// An ended context is left to the driver, which then sends nothing.
	if r, ok := SQL(s.db.Config.Engine); !ok || r.cancelQuerySQL(s.connectionID) == "" || s.db.cancelConnector == nil || s.conn == nil || s.connectionID == 0 ||
		ctx.Done() == nil || ctx.Err() != nil {
		return ctx, w
	}
	driverCtx, cancelDriver := context.WithCancel(context.WithoutCancel(ctx))
	w.cancelDriver = cancelDriver
	w.stopped, w.stopWatching = context.WithCancel(context.Background())
	w.exited = make(chan struct{})
	id, grace := s.connectionID, killGrace
	go func() {
		defer close(w.exited)
		select {
		case <-ctx.Done():
		case <-w.stopped.Done():
			return
		}
		w.fired.Store(true)
		deadline := time.Now().Add(grace)
		if err := s.db.killQuery(w.stopped, deadline, id); err != nil {
			cancelDriver()
			return
		}
		t := time.NewTimer(time.Until(deadline))
		defer t.Stop()
		select {
		case <-t.C:
			cancelDriver()
		case <-w.stopped.Done():
		}
	}()
	return driverCtx, w
}

// detached reports a driver running on a context of its own.
func (w *cancelWatch) detached() bool { return w.cancelDriver != nil }

// stop ends the watch once the statement and its rows ended. It waits for
// a KILL on its way, so that none reaches the session's next statement.
func (w *cancelWatch) stop() {
	if !w.detached() {
		return
	}
	w.once.Do(func() {
		w.stopWatching()
		<-w.exited
		w.cancelDriver()
	})
}

// cancelled is err, the error of a statement whose watch stopped, saying
// that the statement was cancelled when the caller's context ended before
// it did; nil stays nil.
func (w *cancelWatch) cancelled(err error) error {
	if err == nil || !w.fired.Load() || errors.Is(err, w.caller.Err()) {
		return err
	}
	return &cancelledError{cause: w.caller.Err(), err: err}
}

// ranPastCancel is the error of a statement, or of its rows, that ended
// without one after the caller's context did, as a SELECT SLEEP the KILL
// interrupted: reported cancelled, its rows unread. Before the watch
// stops, that is once the caller's context ended; after, once the watch
// saw it end. Nil otherwise.
func (w *cancelWatch) ranPastCancel() error {
	if !w.detached() {
		return nil
	}
	if w.stopped.Err() != nil && !w.fired.Load() || w.caller.Err() == nil {
		return nil
	}
	return &cancelledError{cause: w.caller.Err()}
}

// cancelledError is the error of a MySQL statement stopped once its
// context ended: the context's error, and the server's, as 1317 "Query
// execution was interrupted", or none, when the statement ended without
// one and its rows were not read.
type cancelledError struct {
	cause error // context.Canceled or context.DeadlineExceeded
	err   error
}

func (e *cancelledError) Error() string {
	word := "cancelled"
	if errors.Is(e.cause, context.DeadlineExceeded) {
		word = "timed out"
	}
	if e.err == nil {
		return word + " before its rows were read"
	}
	return word + ": " + e.err.Error()
}

func (e *cancelledError) Unwrap() []error {
	if e.err == nil {
		return []error{e.cause}
	}
	return []error{e.cause, e.err}
}

// killQuery sends KILL QUERY for the MySQL connection id, from a connection
// of its own outside the pool, whose connections the sessions may all
// hold. stopped, the end of the statement, abandons it while it connects;
// once connected, the KILL waits for its answer, until deadline: left on
// its way, it could stop the session's next statement.
func (d *DB) killQuery(stopped context.Context, deadline time.Time, id int64) error {
	r, ok := SQL(d.Config.Engine)
	if !ok || r.cancelQuerySQL(id) == "" {
		return fmt.Errorf("%s cancels no query from another connection", d.Config.Engine.Label())
	}
	ctx, cancel := context.WithDeadline(stopped, deadline)
	defer cancel()
	conn, err := d.cancelConnector.Connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	exec, ok := conn.(driver.ExecerContext)
	if !ok {
		return errors.New("the MySQL driver cannot run a statement")
	}
	kctx, kcancel := context.WithDeadline(context.Background(), deadline)
	defer kcancel()
	// id is CONNECTION_ID() of the session's own connection: behind a proxy
	// that shares server connections, it may not name the server's.
	_, err = exec.ExecContext(kctx, r.cancelQuerySQL(id), nil)
	return err
}
