package query

import (
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
)

// The schema an editor finds names in is chosen in its toolbar, and
// follows a USE typed in it; DuckDB switches as MySQL and ClickHouse do.
func TestSchemaSwitcher(t *testing.T) {
	// Wide enough for the toolbar to keep the switcher out of its More menu
	// whatever the fonts' widths.
	a, tt, cn, q := openEditor(t, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"}, 1300, 700, "CREATE SCHEMA sales;")
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "the schema made", func() bool { return !q.Running && len(q.results) > 0 })
	delete(cn.Schemas, "") // read again, with the new schema
	cn.Changed()
	testutil.WaitFor(t, tt, "the schemas", func() bool { _, ok := cn.Schemas[""]; return ok })
	if q.currentSchema() != "main" || !tt.HasText("main") {
		t.Fatalf("current %q, texts %q", q.currentSchema(), tt.Texts())
	}
	// Chosen from the drop-down, which shows it once switched.
	if err := tt.Click("main"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("sales"); err != nil {
		t.Fatalf("%v; texts %q", err, tt.Texts())
	}
	testutil.WaitFor(t, tt, "the switch", func() bool { return !q.Running && q.schema == "sales" })
	if !tt.HasText("sales") {
		t.Fatalf("texts %q", tt.Texts())
	}
	last := a.Events[len(a.Events)-1]
	if last.Statement != `USE "sales"` || last.Error != "" {
		t.Fatalf("audited %+v", last)
	}
	q.Editor.SetText("USE main;")
	q.Editor.Select(2, 2)
	tt.Frame()
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "USE typed", func() bool { return !q.Running && q.schema == "main" })
}

// A switch chosen after the connection closed, as from a palette left
// open while it went unused, says so.
func TestSchemaSwitchClosedConnection(t *testing.T) {
	t.Parallel()
	a, tt, cn, q := openEditor(t, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"}, 1000, 700, "SELECT 1;")
	testutil.WaitFor(t, tt, "the connection", func() bool { return cn.DB() != nil })
	cn.DB().Close()
	cn.Store, cn.Status = nil, connection.StatusIdle
	q.switchSchema("sales")
	if len(a.Errors) == 0 || !strings.Contains(a.Errors[len(a.Errors)-1], "not connected") {
		t.Fatalf("errors %q", a.Errors)
	}
}

// A PostgreSQL editor moves to another database of its server on a
// session of its own there, never with a transaction open.
func TestDatabaseSwitcher(t *testing.T) {
	testutil.Integration(t)
	a, tt, _, q := openEditor(t, testutil.PGConfig(), 1000, 700, "BEGIN;")
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "the transaction", func() bool { return !q.Running && q.Tx != db.TxNone })
	q.switchDatabase("template1")
	if q.Database == "template1" || len(a.Errors) == 0 {
		t.Fatalf("switched with a transaction open: %q", a.Errors)
	}
	q.Editor.SetText("ROLLBACK;")
	tt.Frame()
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.Running && q.Tx == db.TxNone })
	q.switchDatabase("template1")
	q.Editor.SetText("SELECT current_database();")
	tt.Frame()
	q.Run(RunStatement)
	testutil.WaitFor(t, tt, "the database", func() bool { return !q.Running && len(q.results) > 0 && q.results[0].view != nil })
	if got := db.Display(q.results[0].view.Rows()[0][0]); q.Database != "template1" || got != "template1" {
		t.Fatalf("database %q, current_database() %q", q.Database, got)
	}
}

func TestQueryDisconnectedCancelsSizingAndQueue(t *testing.T) {
	t.Parallel()
	h, tt, _, q := openEditor(t, db.Config{ID: sizingTestConn, Name: sizingTestConn, Engine: db.SQLite, Database: ":memory:"}, 1100, 900,
		"-- %%\n"+cloudRead+";\n\n-- %%\n"+localRead+";\n")
	q.ToggleNotebook()
	tt.Frame()
	if len(q.nb.cells) != 2 {
		t.Fatalf("cells %d", len(q.nb.cells))
	}
	started, release := slowSizing(t, h)
	q.nb.runCells(q.nb.cells)
	<-started
	tt.Frame()
	if !q.scan.sizing || len(q.nb.queue) != 1 {
		t.Fatalf("before disconnect: sizing=%v queue=%d", q.scan.sizing, len(q.nb.queue))
	}
	q.Disconnected()
	if q.scan.sizing {
		t.Fatal("Disconnected left scan.sizing active")
	}
	if len(q.nb.queue) != 0 {
		t.Fatalf("Disconnected left %d queued notebook cells", len(q.nb.queue))
	}
	release()
	for range 5 {
		tt.Frame()
	}
	if ranTimes(h, cloudRead) != 0 || ranTimes(h, localRead) != 0 {
		t.Fatalf("after disconnect: cloudRead=%d localRead=%d", ranTimes(h, cloudRead), ranTimes(h, localRead))
	}

	// Disconnecting without sizing active still clears a pending notebook queue.
	q.nb.queue = []*cell{q.nb.cells[1]}
	q.Disconnected()
	if len(q.nb.queue) != 0 {
		t.Fatalf("Disconnected left %d queued cells when not sizing", len(q.nb.queue))
	}
}
