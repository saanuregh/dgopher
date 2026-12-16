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
