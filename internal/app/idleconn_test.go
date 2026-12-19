package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"

	"github.com/egoist/mygo/ui"
)

// idleAfter has every connection disconnect after limit without use, as
// a server's does; SQLite, which the tests use, never does.
func idleAfter(t *testing.T, limit time.Duration) {
	t.Helper()
	was := idleConnectionLimit
	idleConnectionLimit = func(*db.Config) time.Duration { return limit }
	t.Cleanup(func() { idleConnectionLimit = was })
}

// idleApp is an app with a connection "lite" to a SQLite file whose table
// t holds two rows.
func idleApp(t *testing.T, autoConnect bool) (*App, *ui.Tester, *connection.Conn) {
	t.Helper()
	a := newTestApp(t)
	file := writeSQL(t, "idle.sqlite", "")
	setup, err := db.Open(context.Background(), db.Config{Name: "s", Engine: db.SQLite, Database: file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	setup.SQL.Exec("CREATE TABLE t (a INT)")
	setup.SQL.Exec("INSERT INTO t VALUES (1), (2)")
	setup.Close()
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file, AutoConnect: autoConnect})
	return a, testutil.NewTester(t, a.viewMain, 1000, 700), cn
}

// stillConnected advances the tester's clock by d, failing if cn disconnects.
func stillConnected(t *testing.T, tt *ui.Tester, cn *connection.Conn, d time.Duration, why string) {
	t.Helper()
	const step = 250 * time.Millisecond
	for elapsed := time.Duration(0); elapsed < d; elapsed += step {
		tt.Advance(min(step, d-elapsed))
		tt.Frame()
		if cn.Status != connection.StatusConnected {
			t.Fatalf("disconnected %s", why)
		}
	}
}

// stillConnectedWall runs frames over real wall time d while keeping the
// tester's clock caught up to wall time (needed when checking
// db.DB.LastUsed, which reads wall time), failing if cn disconnects.
func stillConnectedWall(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn, d time.Duration, why string) {
	t.Helper()
	const step = 20 * time.Millisecond
	const refresh = 16 * time.Millisecond
	startWall := time.Now()
	startUI := a.Now()
	check := func() {
		// Advance adds one refresh (16ms) at the end; subtract it so the
		// tester's virtual clock advances 1:1 with wall time.
		if delta := startUI.Add(time.Since(startWall)).Sub(a.Now()); delta >= refresh {
			tt.Advance(delta - refresh)
		}
		if cn.Status != connection.StatusConnected {
			t.Fatalf("disconnected %s", why)
		}
	}
	for deadline := time.Now().Add(d); time.Now().Before(deadline); {
		check()
		time.Sleep(step)
	}
	check()
}

// advanceIdle moves the tester's clock past limit so checkIdleConnections
// disconnects an unheld connection without sleeping.
func advanceIdle(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn, limit time.Duration) {
	t.Helper()
	// Wait for any background catalog read (which holds the connection) to
	// settle, then sync connLastUsed at the pre-advance UI clock so a fast
	// query's wall-clock LastUsed is not replayed onto the advanced virtual time.
	testutil.WaitFor(t, tt, "catalog reads to finish", func() bool { return len(cn.Loading) == 0 })
	a.checkIdleConnections()
	tt.Advance(limit + time.Second)
	tt.Frame()
	if cn.Status != connection.StatusIdle {
		t.Fatalf("did not disconnect idle (status %v); texts: %q", cn.Status, tt.Texts())
	}
}

// A connection unused past its limit disconnects; its editor stays, with
// its rows, and does not connect it again while it shows: brought to the
// front again, or at the next run, it does.
func TestIdleConnectionDisconnects(t *testing.T) {
	idleAfter(t, 10*time.Second)
	a, tt, cn := idleApp(t, true)
	q := newAppEditor(t, a, tt, cn, "SELECT a FROM t")
	text := q.Editor.Text()
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the result", func() bool { return resultRows(tt, q, 2) })
	advanceIdle(t, a, tt, cn, 10*time.Second)
	if a.ActiveTab() != q || q.Editor.Text() != text || !resultRows(tt, q, 2) {
		t.Fatalf("the editor or its rows went: %q", tt.Texts())
	}
	if !testutil.HasTextContaining(tt, "Disconnected lite after") {
		t.Fatalf("no notice: %q", tt.Texts())
	}
	audited := false
	for _, e := range auditEvents(t, a) {
		audited = audited || e.Kind == audit.KindDisconnect && strings.Contains(e.Detail, "idle")
	}
	if !audited {
		t.Fatalf("not audited: %+v", auditEvents(t, a))
	}
	for range 10 {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
	}
	if cn.Status != connection.StatusIdle {
		t.Fatal("connected again by its editor showing")
	}
	other := addConn(a, db.Config{ID: "other", Name: "other", Engine: db.SQLite, Database: writeSQL(t, "other.sqlite", "")})
	newAppEditor(t, a, tt, other, "SELECT 1")
	for range 5 {
		tt.Frame()
	}
	if cn.Status != connection.StatusIdle {
		t.Fatal("connected again with its editor behind")
	}
	a.focusedWindow().tabs().Select(q)
	testutil.WaitFor(t, tt, "the editor brought back connecting", func() bool { return cn.Status == connection.StatusConnected })
	// The next run is refused once: the new session has none of what the
	// old one had set.
	q.Editor.SetText(strings.Replace(text, "FROM t", "FROM t WHERE a = 1", 1))
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the refusal", func() bool { return testutil.HasTextContaining(tt, "closed and opened again") })
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the run on the new connection", func() bool { return !q.Running && resultRows(tt, q, 1) })
}

// A run confirmed after its connection closed connects it again.
func TestIdleConnectionConfirmedRunConnects(t *testing.T) {
	idleAfter(t, 10*time.Second)
	a, tt, cn := idleApp(t, false)
	// Staging asks before the run; production asks inside it, which
	// holds the connection.
	cn.Config.Env = db.Staging
	a.trust(cn)
	q := newAppEditor(t, a, tt, cn, "CREATE TABLE u (a INT)")
	runAt(t, tt, q, "CREATE", query.RunStatement)
	testutil.WaitFor(t, tt, "the confirmation", func() bool { return a.confirm.Peek() != nil })
	advanceIdle(t, a, tt, cn, 10*time.Second)
	a.confirm.Peek().OnConfirm()
	a.confirm.Clear()
	testutil.WaitFor(t, tt, "the create", func() bool {
		return cn.Status == connection.StatusConnected && !q.Running && testutil.HasTextContaining(tt, "CREATE · ")
	})
	q.FinishTx(false, func(error) {})
}

// An open transaction holds the connection open, however long unused.
func TestIdleConnectionWaitsForTransaction(t *testing.T) {
	idleAfter(t, time.Second)
	a, tt, q, _ := txApp(t, 0)
	stillConnected(t, tt, q.Conn, 2500*time.Millisecond, "with a transaction open")
	q.FinishTx(false, func(error) {})
	testutil.WaitFor(t, tt, "the transaction closed", func() bool { return !q.OpenTx() })
	advanceIdle(t, a, tt, q.Conn, time.Second)
}

// A tab other than an editor keeps its connection, which it cannot do
// without.
func TestIdleConnectionKeptByOtherTab(t *testing.T) {
	idleAfter(t, time.Second)
	a, tt, cn := idleApp(t, false)
	node := navNode{kind: nodeConn, conn: cn.Config.ID}
	a.nav.expand(node)
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "t", Kind: db.KindTable}, 0)
	testutil.WaitFor(t, tt, "the table", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	stillConnected(t, tt, cn, 2500*time.Millisecond, "under an open table")
	a.closeTab(a.focusedWindow().tabs().ActiveIndex())
	advanceIdle(t, a, tt, cn, time.Second)
	sidebarStaysDisconnected(t, a, tt, cn)
}

// An open connection disconnected in the sidebar stays open there, and
// disconnected: closed and opened again, it connects.
func TestSidebarDisconnectStays(t *testing.T) {
	t.Parallel()
	a, tt, cn := idleApp(t, false)
	a.nav.expand(navNode{kind: nodeConn, conn: cn.Config.ID})
	testutil.WaitFor(t, tt, "the connection as it opens", func() bool { return cn.Status == connection.StatusConnected })
	a.disconnect(cn)
	sidebarStaysDisconnected(t, a, tt, cn)
}

// sidebarStaysDisconnected checks that cn, disconnected while open in the
// sidebar, stays so as it draws, and connects once closed and opened.
func sidebarStaysDisconnected(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn) {
	t.Helper()
	node := navNode{kind: nodeConn, conn: cn.Config.ID}
	for range 10 {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
	}
	if cn.Status != connection.StatusIdle || !a.nav.tree.open.PeekHas(node) || !slices.Contains(tt.Texts(), "Not connected") {
		t.Fatalf("connected again by the sidebar, or closed there: %v, open %v, %q", cn.Status, a.nav.tree.open.PeekHas(node), tt.Texts())
	}
	a.nav.tree.open.Delete(node)
	tt.Frame()
	a.nav.expand(node)
	testutil.WaitFor(t, tt, "the connection opened again", func() bool { return cn.Status == connection.StatusConnected })
}

// An open copy dialog keeps the connections it copies between.
func TestIdleConnectionKeptByDialog(t *testing.T) {
	idleAfter(t, time.Second)
	a, tt, cn := idleApp(t, false)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the connection", func() bool { return cn.Status == connection.StatusConnected })
	a.openCopy(cn, "", "main", []string{"t"})
	stillConnected(t, tt, cn, 2500*time.Millisecond, "under an open copy dialog")
	a.dialogSlots.copying.Clear()
	advanceIdle(t, a, tt, cn, time.Second)
}

// The idle time counts from the last statement.
func TestIdleConnectionCountsRecentUse(t *testing.T) {
	idleAfter(t, 3*time.Second)
	a, tt, cn := idleApp(t, false)
	q := newAppEditor(t, a, tt, cn, "SELECT a FROM t")
	runAt(t, tt, q, "SELECT", query.RunStatement)
	stillConnectedWall(t, a, tt, cn, 2*time.Second, "within the limit")
	runAt(t, tt, q, "SELECT", query.RunStatement)
	stillConnectedWall(t, a, tt, cn, 2*time.Second, "soon after a statement")
	advanceIdle(t, a, tt, cn, 3*time.Second)
}

// The form keeps a connection's idle limit in minutes, Never as -1, for
// servers only; changing it does not reconnect.
func TestConnFormIdleConnection(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := &connection.Conn{Config: db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "h", Env: db.Production, IdleConnectionTimeout: 5400}, Project: a.projects[0]}
	a.openConnForm(cn)
	f := a.dialogSlots.connForm.Peek()
	tt := testutil.NewTester(t, a.viewMain, 1000, 1400)
	tt.Frame()
	if !tt.HasText("1 changed") {
		t.Fatalf("the Options heading does not count the limit: %q", tt.Texts())
	}
	clickOptions(t, tt)
	if tip, _ := tt.AccessNamed("Disconnect when idle for"); f.idleConnText != "90" || !strings.Contains(tip.Description, "1 hour on Production") {
		t.Fatalf("loaded %q, tooltip %q: %q", f.idleConnText, tip.Description, tt.Texts())
	}
	for _, c := range []struct {
		text string
		want int
	}{{"30", 1800}, {"never", -1}, {"", 0}} {
		f.idleConnText = c.text
		cfg := f.config()
		if cfg.IdleConnectionTimeout != c.want {
			t.Errorf("%q: saved %d", c.text, cfg.IdleConnectionTimeout)
		}
		if reconnectNeeded(f.loaded, cfg) {
			t.Errorf("%d asks to reconnect", cfg.IdleConnectionTimeout)
		}
	}
	f.syncEngineChoice(db.SQLite)
	tt.Frame()
	if testutil.HasTextContaining(tt, "Disconnect when idle for") {
		t.Fatalf("a file offers to disconnect: %q", tt.Texts())
	}
}
