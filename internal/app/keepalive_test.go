package app

import (
	"testing"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
)

// keepAliveEvery has every connection keep its sessions alive every
// interval; SQLite, which the tests use, never does.
func keepAliveEvery(t *testing.T, interval time.Duration) {
	t.Helper()
	was := keepAliveInterval
	keepAliveInterval = func(*db.Config) time.Duration { return interval }
	t.Cleanup(func() { keepAliveInterval = was })
}

// pings counts the keep-alive pings in the audit log's traffic: SQLite's
// driver pings with "select 1".
func pings(t *testing.T, a *App) int {
	t.Helper()
	events, err := a.projects[0].Audit.Read(0, true)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Kind == audit.KindTraffic && e.Statement == "select 1" {
			n++
		}
	}
	return n
}

// An idle editor's session is pinged once per interval, as audited
// traffic; the pings are not use, so the idle disconnect still comes.
func TestKeepConnectionsAlive(t *testing.T) {
	keepAliveEvery(t, 150*time.Millisecond)
	idleAfter(t, 5*time.Second)
	a, tt, cn := idleApp(t, true)
	q := newAppEditor(t, a, tt, cn, "SELECT a FROM t")
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the result", func() bool { return resultRows(tt, q, 2) && a.jobs.working.Load() == 0 })
	used := cn.DB().LastUsed()
	before := pings(t, a)
	testutil.WaitFor(t, tt, "two keep-alive pings", func() bool { return pings(t, a) >= before+2 })
	if !cn.DB().LastUsed().Equal(used) {
		t.Fatal("keep-alive pings counted as use")
	}
	advanceIdle(t, a, tt, cn, 5*time.Second)
}

// While the system is offline, nothing is pinged: no server could answer,
// and the check once the network is back decides what became of them.
func TestKeepAliveWaitsWhileOffline(t *testing.T) {
	keepAliveEvery(t, 100*time.Millisecond)
	a, tt, cn := idleApp(t, true)
	q := newAppEditor(t, a, tt, cn, "SELECT a FROM t")
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the result", func() bool { return resultRows(tt, q, 2) })
	a.offline.Set(true)
	// A ping started before is still counted when it ends.
	testutil.WaitFor(t, tt, "the ping in flight", func() bool { return !cn.KeepAliveRunning })
	before := pings(t, a)
	stillConnected(t, tt, cn, time.Second, "while offline")
	if n := pings(t, a) - before; n != 0 {
		t.Fatalf("%d pings while offline", n)
	}
	a.offline.Set(false)
	testutil.WaitFor(t, tt, "a ping once back online", func() bool { return pings(t, a) > before })
}

// With keep-alive off, nothing is pinged.
func TestKeepAliveOff(t *testing.T) {
	keepAliveEvery(t, 0)
	a, tt, cn := idleApp(t, true)
	q := newAppEditor(t, a, tt, cn, "SELECT a FROM t")
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the result", func() bool { return resultRows(tt, q, 2) })
	before := pings(t, a)
	stillConnected(t, tt, cn, time.Second, "with keep-alive off")
	if n := pings(t, a) - before; n != 0 {
		t.Fatalf("%d pings with keep-alive off", n)
	}
}

// The Options section holds the keep-alive interval of a SQL server's
// connection, counts it as changed when one is set, and saves it back; a
// local file and Redis have none. Changing it needs no reconnect.
func TestConnFormKeepAlive(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cfg := db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "db.example", Port: 5432, Env: db.Development, KeepAlive: 120}
	a.openConnForm(&connection.Conn{Config: cfg, Project: a.projects[0]})
	tt := testutil.NewTester(t, a.viewMain, 1000, 1400)
	tt.Frame()
	if !tt.HasText("1 changed") {
		t.Fatalf("the Options heading does not count it: %q", tt.Texts())
	}
	clickOptions(t, tt)
	tt.Advance(time.Second) // the dialog done coming in
	testutil.Snapshot(t, tt, "connection-form-keep-alive")
	if !tt.HasText("Keep-alive") || !tt.HasText("sec") {
		t.Fatalf("no keep-alive field: %q", tt.Texts())
	}
	f := a.dialogSlots.connForm.Peek()
	if got := f.config().KeepAlive; got != 120 {
		t.Fatalf("saved keep-alive %d, want 120", got)
	}
	f.keepAliveText = ""
	if got := f.config(); got.KeepAlive != 0 || reconnectNeeded(f.loaded, got) {
		t.Fatalf("turned off: keep-alive %d, reconnect %v", got.KeepAlive, reconnectNeeded(f.loaded, got))
	}
	for _, e := range []db.Engine{db.SQLite, db.Redis} {
		f.syncEngineChoice(e)
		tt.Frame()
		if tt.HasText("Keep-alive") {
			t.Errorf("%s shows a keep-alive field", e)
		}
	}
}
