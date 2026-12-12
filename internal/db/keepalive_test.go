package db

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"dgopher/internal/testutil/servers"
)

// Keep-alive pings a session that has sent nothing for the interval, and
// leaves alone one used since, one running a statement, one whose rows
// are still being read, and one closed. A ping is not use: the pool's
// idle clock stays where it was.
func TestKeepAlivePingsIdleSessions(t *testing.T) {
	ctx := context.Background()
	cfg := sqliteFile(t)
	cfg.Name = "keep-alive"
	l := captureSends(t, cfg.Name)
	d, err := Open(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	mustExec(t, d, `CREATE TABLE t (a INT)`)
	mustExec(t, d, `INSERT INTO t VALUES (1), (2), (3)`)

	session := func() *Session {
		t.Helper()
		s, err := d.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		if _, err := s.Exec(ctx, "SELECT 1"); err != nil {
			t.Fatal(err)
		}
		return s
	}
	idle, running, reading, closed := session(), session(), session(), session()
	if _, err := reading.Query(ctx, "SELECT a FROM t"); err != nil {
		t.Fatal(err)
	}
	closed.Close()
	running.mu.Lock()
	defer running.mu.Unlock()

	const interval = 50 * time.Millisecond
	past := time.Now().Add(-2 * interval)
	idle.sentAt = past
	running.sentAt = past
	reading.sentAt = past
	closed.sentAt = past
	recent := session()
	recent.sentAt = time.Now().Add(-time.Millisecond)
	l.take()
	used := d.LastUsed()

	wait, err := d.KeepAlive(ctx, interval)
	if err != nil {
		t.Fatal(err)
	}
	if got := texts(l.take()); !slices.Equal(got, []string{"select 1"}) {
		t.Fatalf("pinged %q, want one ping, of the idle session", got)
	}
	if !d.LastUsed().Equal(used) {
		t.Error("a keep-alive ping counted as use")
	}
	if !idle.sentAt.After(recent.sentAt) {
		t.Error("the ping did not restart the idle session's keep-alive clock")
	}

	// The session used last is due first, within the interval.
	if wait <= 0 || wait >= interval {
		t.Errorf("next due in %s, want within %s", wait, interval)
	}

	// Pinged just now, the idle session waits another interval.
	if _, err := d.KeepAlive(ctx, interval); err != nil {
		t.Fatal(err)
	}
	if got := texts(l.take()); len(got) != 0 {
		t.Fatalf("pinged %q again within the interval", got)
	}
}

// A closed session leaves the pool's list, so that keep-alive no longer
// holds it.
func TestKeepAliveForgetsClosedSessions(t *testing.T) {
	d := newSQLiteDB(t)
	s, err := d.Session(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n := len(d.sessions); n != 1 {
		t.Fatalf("%d sessions listed, want 1", n)
	}
	s.Close()
	if n := len(d.sessions); n != 0 {
		t.Fatalf("%d sessions listed after Close, want 0", n)
	}
}

// Against PostgreSQL, the ping goes on the session's own connection, and
// a statement after it runs as before.
func TestIntegrationKeepAlivePostgres(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	cfg := fixtureOf(t, Postgres).cfg
	cfg.Name = "keep-alive-pg"
	l := captureSends(t, cfg.Name)
	d, err := Open(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Exec(ctx, "SET application_name = 'keep-alive-test'"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	l.take()
	if _, err := d.KeepAlive(ctx, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if got := texts(l.take()); !slices.Equal(got, []string{"-- ping"}) {
		t.Fatalf("pinged %q", got)
	}
	c, err := s.Query(ctx, "SELECT current_setting('application_name')")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.Fetch(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0][0] != "keep-alive-test" {
		t.Fatalf("the session's setting after the ping: %v", rows)
	}
}

// A keep-alive ping that finds the connection gone with a transaction
// open lets the next statement fail with ErrTxLost, never run it on a new
// connection as though nothing was lost; the one after runs.
func TestIntegrationKeepAliveLostTransaction(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	d, err := Open(ctx, fixtureOf(t, Postgres).cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	var pid int
	c, err := s.Query(ctx, "SELECT pg_backend_pid()")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.Fetch(1)
	if err != nil || len(rows) != 1 {
		t.Fatalf("pid: %v %v", rows, err)
	}
	switch v := rows[0][0].(type) {
	case int64:
		pid = int(v)
	case int32:
		pid = int(v)
	default:
		t.Fatalf("pid of type %T", v)
	}
	c.Close()
	if _, err := d.SQL.ExecContext(ctx, "SELECT pg_terminate_backend($1)", pid); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if _, err := d.KeepAlive(ctx, time.Millisecond); err == nil {
		t.Fatal("the ping of a terminated connection did not fail")
	}
	if _, err := s.Exec(ctx, "COMMIT"); !errors.Is(err, ErrTxLost) {
		t.Fatalf("COMMIT after the lost transaction: %v, want ErrTxLost", err)
	}
	var err2 error
	for range 2 { // ErrSessionReset once, as after any lost connection
		if _, err2 = s.Exec(ctx, "SELECT 1"); err2 == nil {
			break
		}
	}
	if err2 != nil {
		t.Fatalf("the session did not recover: %v", err2)
	}
}
