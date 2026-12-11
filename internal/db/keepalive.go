package db

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// keepAlivePingTimeout is how long a keep-alive ping may wait for the
// server.
const keepAlivePingTimeout = 10 * time.Second

// KeepAlive pings, on this pool and its other databases', each session
// that sent nothing for idleFor, so that a firewall or proxy does not
// drop its idle connection. A session running a statement, or whose rows
// are still being read, is left alone. A ping is not use (LastUsed).
// wait is how long until the next session is due, idleFor when none is;
// err joins the failed pings' errors, each other session pinged anyway.
func (d *DB) KeepAlive(ctx context.Context, idleFor time.Duration) (wait time.Duration, err error) {
	wait = idleFor
	var errs []error
	for _, p := range d.pools() {
		for _, s := range p.openSessions() {
			due, err := s.keepAlive(ctx, idleFor)
			if err != nil {
				errs = append(errs, err)
			}
			wait = min(wait, due)
		}
	}
	return wait, errors.Join(errs...)
}

// pools is this pool and those of its other databases.
func (d *DB) pools() []*DB {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := []*DB{d}
	for _, o := range d.databases {
		list = append(list, o)
	}
	return list
}

// openSessions lists the pool's sessions not closed yet.
func (d *DB) openSessions() []*Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := make([]*Session, 0, len(d.sessions))
	for s := range d.sessions {
		list = append(list, s)
	}
	return list
}

// addSession lists s among the pool's sessions, for KeepAlive and Close.
// It returns false when the pool is already closed.
func (d *DB) addSession(s *Session) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return false
	}
	if d.sessions == nil {
		d.sessions = map[*Session]struct{}{}
	}
	d.sessions[s] = struct{}{}
	return true
}

// removeSession takes s off the pool's sessions as it closes.
func (d *DB) removeSession(s *Session) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.sessions, s)
}

// keepAlive pings the session's connection when nothing was sent on it
// for idleFor and nothing holds it now; due is how long until it is due
// again: what is left of idleFor since its last send, or idleFor when it
// was held or just pinged. A failed ping drops the connection, for the
// next statement to make a new one, as after any lost connection. The
// transaction is read before the ping, as a driver may close the
// connection as its ping fails, and then reads as having none: one that
// was open makes the next statement fail with ErrTxLost (txLost).
func (s *Session) keepAlive(ctx context.Context, idleFor time.Duration) (due time.Duration, err error) {
	if !s.mu.TryLock() {
		return idleFor, nil // running a statement, which keeps it alive
	}
	defer s.mu.Unlock()
	if s.closed || s.conn == nil || (s.cursor != nil && s.cursor.HoldsConnection()) {
		return idleFor, nil
	}
	if idle := time.Since(s.sentAt); idle < idleFor {
		return idleFor - idle, nil
	}
	wasTx := s.txState()
	ctx, cancel := context.WithTimeout(ctx, keepAlivePingTimeout)
	defer cancel()
	err = s.conn.PingContext(ctx)
	s.sentAt = time.Now()
	if err == nil {
		return idleFor, nil
	}
	if dropErr := s.drop(); dropErr != nil {
		err = fmt.Errorf("%w (%w)", dropErr, err)
	}
	if wasTx != TxNone {
		s.txLost = fmt.Errorf("%w (keep-alive ping: %w)", ErrTxLost, err)
	}
	return idleFor, err
}

// takeTxLost returns, once, the loss of the transaction a failed
// keep-alive ping found open (keepAlive).
func (s *Session) takeTxLost() error {
	err := s.txLost
	s.txLost = nil
	return err
}
