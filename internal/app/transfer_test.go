package app

import (
	"context"
	"database/sql"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/servers"
	"strings"
	"testing"
	"time"
)

// The copy dialog connects a connection as it is chosen as the target.
func TestCopyTargetConnectsAsChosen(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	lite := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	duck := addConn(a, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, lite)
	a.openCopy(lite, "", "main", nil)
	tt.Frame()
	if duck.Status != connection.StatusIdle {
		t.Fatalf("connected before chosen: %v", duck.Status)
	}
	a.dialogSlots.copying.Peek().target.label.Set(targetLabel(duck))
	testutil.WaitFor(t, tt, "the target connecting", func() bool { return duck.Status == connection.StatusConnected })
}

// Tables copy into another engine, made there with their types mapped,
// or into one there already, their rows added or replaced.
func TestCopyTables(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := writeSQL(t, "x.sqlite", "")
	lite := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	duck := addConn(a, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	for _, cn := range []*connection.Conn{lite, duck} {
		connectNow(t, a, tt, cn)
	}
	mustExec(t, lite.DB(), `CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT, price REAL, sold BOOLEAN, at DATE, raw BLOB)`,
		`INSERT INTO items VALUES (1, 'pen', 1.5, 1, '2026-01-31', x'0102'), (2, 'ink', NULL, 0, NULL, NULL)`)
	x := copyTables(t, a, tt, lite, "main", []string{"items"}, duck, "main", copyCreate)
	testutil.Snapshot(t, tt, "copy-tables")
	if x.err.Peek() != "" {
		t.Fatal(x.err.Peek())
	}
	var name, at string
	var price float64
	var sold bool
	var raw []byte
	if err := duck.DB().SQL.QueryRow(`SELECT name, price, sold, CAST("at" AS VARCHAR), raw FROM items WHERE id = 1`).Scan(&name, &price, &sold, &at, &raw); err != nil ||
		name != "pen" || price != 1.5 || !sold || at != "2026-01-31" || string(raw) != "\x01\x02" {
		t.Fatalf("copied %q %v %v %q %v: %v", name, price, sold, at, raw, err)
	}
	x = copyTables(t, a, tt, lite, "main", []string{"items"}, duck, "main", copyCreate)
	if !strings.Contains(x.err.Peek(), "already") {
		t.Fatalf("a table there: %q", x.err.Peek())
	}
	lite.DB().SQL.Exec(`INSERT INTO items (id, name) VALUES (3, 'cap')`)
	x = copyTables(t, a, tt, lite, "main", []string{"items"}, duck, "main", copyReplace)
	var n int
	if duck.DB().SQL.QueryRow(`SELECT count(*) FROM items`).Scan(&n); x.err.Peek() != "" || n != 3 {
		t.Fatalf("replaced: %d rows, %q", n, x.err.Peek())
	}
}

// A PostgreSQL table copies into MySQL and ClickHouse, its numbers,
// times and booleans as they were.
func TestCopyTablesAcrossServers(t *testing.T) {
	testutil.Integration(t)
	a := newTestApp(t)
	pg := addConn(a, testutil.PGConfig())
	my := addConn(a, db.Config{ID: "my", Name: "my", Engine: db.MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database, Env: db.Development})
	ch := addConn(a, db.Config{ID: "ch", Name: "ch", Engine: db.ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password, Env: db.Development})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	for _, cn := range []*connection.Conn{pg, my, ch} {
		connectNow(t, a, tt, cn)
	}
	drop := func() {
		pg.DB().SQL.Exec(`DROP TABLE IF EXISTS public.it_copy`)
		my.DB().SQL.Exec("DROP TABLE IF EXISTS shop.it_copy")
		ch.DB().SQL.Exec("DROP TABLE IF EXISTS default.it_copy")
	}
	drop()
	defer drop()
	mustExec(t, pg.DB(), `CREATE TABLE public.it_copy (id int PRIMARY KEY, amount numeric(10,2), at timestamptz, ok boolean, note text)`,
		`INSERT INTO public.it_copy VALUES (1, 12345678.91, '2026-01-31 10:20:30.123456+00', true, 'it''s'), (2, NULL, NULL, NULL, NULL)`)
	for _, c := range []struct {
		to     *connection.Conn
		schema string
		query  string
	}{
		{my, "shop", "SELECT CAST(amount AS CHAR), DATE_FORMAT(at, '%Y-%m-%d %H:%i:%s.%f'), ok, note FROM shop.it_copy WHERE id = 1"},
		{ch, "default", "SELECT toString(amount), toString(at), toString(ok), note FROM default.it_copy WHERE id = 1"},
	} {
		x := copyTables(t, a, tt, pg, "public", []string{"it_copy"}, c.to, c.schema, copyCreate)
		if x.err.Peek() != "" {
			t.Fatalf("%s: %s", c.to.Config.Engine, x.err.Peek())
		}
		var amount, at, ok, note string
		if err := c.to.DB().SQL.QueryRow(c.query).Scan(&amount, &at, &ok, &note); err != nil {
			t.Fatalf("%s: %v", c.to.Config.Engine, err)
		}
		if amount != "12345678.91" || !strings.HasPrefix(at, "2026-01-31 10:20:30.123456") || note != "it's" || ok != "1" && ok != "true" {
			t.Fatalf("%s: %q %q %q %q", c.to.Config.Engine, amount, at, ok, note)
		}
	}
}

// Copy and extension/secret reload snapshot Conn.Config and Conn.Store on the
// main thread before spawning goroutines, so mutating them on the main thread
// while background work runs does not race or dereference nil.
func TestCopyAndExtensionsSnapshotConnOffMainThread(t *testing.T) {
	t.Run("copy snapshots config and store", func(t *testing.T) {
		a := newTestApp(t)
		file := writeSQL(t, "race.sqlite", "")
		lite := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
		duck := addConn(a, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"})
		tt := testutil.NewTester(t, a.viewMain, 1200, 800)
		connectNow(t, a, tt, lite)
		connectNow(t, a, tt, duck)
		mustExec(t, lite.DB(),
			`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)`,
			`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 500) INSERT INTO items SELECT x, 'item-' || x FROM c`)
		a.openCopy(lite, "", "main", []string{"items"})
		x := a.dialogSlots.copying.Peek()
		x.target.label.Set(targetLabel(duck))
		x.target.schema.Set("main")
		x.mode.Set(copyCreate)
		duckStore := duck.Store
		a.runCopy(x, duck, []string{"items"})
		// Mutate Config and Store on the main thread while runCopy works off-thread.
		lite.Config.Name = "lite-renamed"
		duck.Config.Name = "duck-renamed"
		duck.Store = nil
		testutil.WaitFor(t, tt, "copy finished", func() bool { return !x.running.Peek() })
		duck.Store = duckStore
		if x.err.Peek() != "" {
			t.Fatalf("copy failed: %s", x.err.Peek())
		}
		var n int
		if err := duck.DB().SQL.QueryRow(`SELECT count(*) FROM items`).Scan(&n); err != nil || n != 500 {
			t.Fatalf("copied %d rows (%v)", n, err)
		}
	})

	t.Run("extensions and secret reload snapshot pool and config", func(t *testing.T) {
		duckhome.Isolate(t)
		started := make(chan struct{})
		release := make(chan struct{})
		old := installExtensions
		installExtensions = func(_ context.Context, _ *sql.DB, _ []string) error {
			close(started)
			<-release
			return nil
		}
		t.Cleanup(func() { installExtensions = old })

		a := newTestAppOn(t, storetest.MemorySecrets())
		tt := testutil.NewTester(t, a.viewMain, 1200, 800)
		cn := filesConn(a)
		cn2 := addConn(a, db.Config{ID: "duck2", Name: "duck2", Engine: db.DuckDB, Database: ":memory:"})
		connectNow(t, a, tt, cn)
		connectNow(t, a, tt, cn2)
		cnStore := cn.Store
		cn2Pool := cn2.DB()

		done := false
		a.askExtensions(cn, []string{"httpfs"}, "Run", func() { done = true })
		a.downloadExtensions(a.dialogSlots.extensions.Peek())
		// Mutate Store and Config on the main thread while downloadExtensions runs off-thread.
		cn.Store = nil
		cn.Config.Name = "files-renamed"
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatalf("installExtensions did not start (alert=%v)", a.frontAlert())
		}
		// Force reloadOn to return an error for cn2 so reloadSecrets formats the error using its snapshotted name.
		cn2Pool.Close()
		cn2.Config.Name = "duck2-renamed"
		close(release)

		testutil.WaitFor(t, tt, "download finished", func() bool { return done })
		cn.Store = cnStore
		if al := a.frontAlert(); al == nil || !strings.Contains(al.report.Detail, "duck2:") {
			t.Fatalf("expected reload problem using snapshotted name duck2, got alert=%+v", al)
		}
		a.alerts = nil

		// Also exercise refreshCloudAccess (storagesheet.go) under concurrent rename.
		a.refreshCloudAccess(cn.Project, "cred", "updated")
		cn2.Config.Name = "duck2-renamed-again"
		testutil.WaitFor(t, tt, "refresh problem shown", func() bool { return a.frontAlert() != nil })
	})
}
