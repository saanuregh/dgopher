package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"testing"
)

// The catalog queries the app runs for the navigator show, the newest
// first.
func TestCatalogQueries(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	connection.LoadObjects(a, cn, "", "main")
	testutil.WaitFor(t, tt, "the tables", func() bool { _, ok := cn.Objects[connection.SchemaKey{Schema: "main"}]; return ok })
	a.openCatalogQueries(cn)
	testutil.WaitFor(t, tt, "the log", func() bool { return testutil.HasTextContaining(tt, "FROM \"main\".sqlite_master") })
	testutil.Snapshot(t, tt, "catalog-queries")
}

// Filtering catalog queries to 0 matches keeps Close visible and working.
func TestCatalogCloseWhenEmpty(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 500)
	connectNow(t, a, tt, cn)
	connection.LoadObjects(a, cn, "", "main")
	testutil.WaitFor(t, tt, "the tables", func() bool { _, ok := cn.Objects[connection.SchemaKey{Schema: "main"}]; return ok })
	a.openCatalogQueries(cn)
	testutil.WaitFor(t, tt, "the log", func() bool { return testutil.HasTextContaining(tt, "FROM \"main\".sqlite_master") })
	v := a.dialogSlots.catalogQueries.Peek()
	v.filter.Set("zzz-no-catalog-query-matches")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Close") {
		t.Fatalf("Close button disappeared when 0 catalog entries matched: %q", tt.Texts())
	}
	if err := tt.Click("Close"); err != nil {
		t.Fatalf("clicking Close when empty failed: %v", err)
	}
	tt.Frame()
	if a.dialogSlots.catalogQueries.Peek() != nil {
		t.Fatal("Close did not dismiss the catalog dialog")
	}
}
