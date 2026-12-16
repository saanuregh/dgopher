package app

import (
	"context"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/state"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/servers"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/query"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestProjectFolderArg(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "shop.sqlite")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	for _, tc := range []struct {
		args []string
		want string
		ok   bool
	}{
		{nil, "", false},
		{[]string{"-flag"}, "", false},
		{[]string{dir}, dir, true},
		// A missing folder still reaches addProject, which reports it.
		{[]string{missing}, missing, true},
		{[]string{file}, "", false},
		{[]string{"file://" + filepath.ToSlash(file)}, "", false},
	} {
		got, ok := projectFolderArg(tc.args)
		if got != tc.want || ok != tc.ok {
			t.Errorf("projectFolderArg(%q) = %q, %v; want %q, %v", tc.args, got, ok, tc.want, tc.ok)
		}
	}
}

func TestQueryFlow(t *testing.T) {
	testutil.Integration(t)
	testutil.SeedPostgres(t)
	a := newTestApp(t)
	cn := addConn(a, testutil.PGConfig())
	prod := testutil.PGConfig()
	prod.ID, prod.Name, prod.Env = "pgprod", "Billing (prod)", db.Production
	addConn(a, prod)
	tt := testutil.NewTester(t, a.viewMain, 1360, 860)

	a.activate(navNode{kind: nodeConn, conn: cn.Config.ID})
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected && cn.Schemas[""] != nil })
	a.nav.expand(navNode{kind: nodeSchema, conn: cn.Config.ID, schema: "shop"})
	a.nav.expand(navNode{kind: nodeFolder, conn: cn.Config.ID, schema: "shop"})
	testutil.WaitFor(t, tt, "tables", func() bool { return cn.Objects[connection.SchemaKey{Database: "", Schema: "shop"}] != nil })

	a.NewQueryTab(cn, "", "SELECT c.id, c.name, c.email, c.country, count(o.id) AS orders, sum(o.total) AS spent\nFROM shop.customers c\nLEFT JOIN shop.orders o ON o.customer_id = c.id\nGROUP BY c.id\nORDER BY spent DESC NULLS LAST;\n")
	testutil.WaitFor(t, tt, "query tab", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	q := a.focusedWindow().tabs().At(0).(*query.Tab)
	testutil.SetCaret(tt, q.Editor, 10)
	q.Run(query.RunStatement)
	page := a.Settings().PageSize
	testutil.WaitFor(t, tt, "the first page", func() bool {
		return !q.Running && tt.HasText(fmt.Sprintf("%d rows loaded", page))
	})
	testutil.Snapshot(t, tt, "query-results")

	// Scrolling to the end reads the next page.
	header, _ := tt.Find("spent")
	testutil.WaitFor(t, tt, "the next page", func() bool {
		tt.Scroll(ui.Point{X: header.X, Y: header.Y + 200}, 0, 100000)
		n, ok := resultCount(tt, q)
		return ok && n > page
	})

	// A write on development runs without asking; DELETE without WHERE asks.
	q.Editor.SetText("DELETE FROM shop.orders;")
	testutil.SetCaret(tt, q.Editor, 3)
	q.Run(query.RunStatement)
	tt.Frame()
	if a.confirm.Peek() == nil || a.confirm.Peek().TypeName {
		t.Fatalf("DELETE without WHERE on development: confirm %+v", a.confirm.Peek())
	}
	testutil.Snapshot(t, tt, "confirm-dev")
	a.confirm.Clear()

	// On production, it needs the connection's name typed. It asks once
	// the plan's scans are checked and the rows counted on the server.
	a.NewQueryTab(a.conns[1], "", "DELETE FROM shop.orders;")
	testutil.WaitFor(t, tt, "prod tab", func() bool { return a.focusedWindow().tabs().Len() == 2 })
	pq := a.focusedWindow().tabs().At(1).(*query.Tab)
	testutil.SetCaret(tt, pq.Editor, 3)
	pq.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the production question", func() bool { return a.confirm.Peek() != nil })
	if !a.confirm.Peek().TypeName {
		t.Fatalf("DELETE without WHERE on production: confirm %+v", a.confirm.Peek())
	}
	testutil.Snapshot(t, tt, "confirm-prod")
	a.confirm.Peek().Open.Set(false)
	tt.Frame()

	// Manual commit on production: an UPDATE opens a transaction.
	pq.Editor.SetText("UPDATE shop.orders SET status = 'paid' WHERE id = 1;")
	testutil.SetCaret(tt, pq.Editor, 3)
	pq.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the UPDATE's production question", func() bool { return a.confirm.Peek() != nil })
	cf := a.confirm.Peek()
	cf.Answered = true
	cf.Open.Set(false)
	cf.OnConfirm()
	a.confirm.Clear()
	testutil.WaitFor(t, tt, "update", func() bool { return !pq.Running })
	if pq.Tx != db.TxOpen {
		t.Fatalf("manual commit left tx %v; texts %q", pq.Tx, tt.Texts())
	}
	testutil.Snapshot(t, tt, "manual-commit")
	pq.FinishTx(false, func(error) {})
	testutil.WaitFor(t, tt, "rollback", func() bool { return !pq.Running && pq.Tx == db.TxNone })
}

func TestEnginesSmoke(t *testing.T) {
	testutil.Integration(t)
	dir := t.TempDir()
	sqliteFile := dir + "/notes.sqlite"
	os.WriteFile(sqliteFile, nil, 0o600)
	type engineCase struct {
		cfg    db.Config
		schema string
		setup  []string
	}
	cases := []engineCase{
		{db.Config{ID: "my", Name: "Shop MySQL", Engine: db.MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database, Env: db.Staging}, "shop", []string{
			"DROP TABLE IF EXISTS notes",
			"CREATE TABLE notes (id INT AUTO_INCREMENT PRIMARY KEY, title VARCHAR(200) NOT NULL, body TEXT, created DATETIME DEFAULT CURRENT_TIMESTAMP)",
			"INSERT INTO notes (title, body) VALUES ('first', 'hello'), ('second', NULL), ('third', 'ünïcødé ✓')",
		}},
		{db.Config{ID: "ch", Name: "Events ClickHouse", Engine: db.ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password, Database: servers.ClickHouse.Database, Env: db.Production}, "default", []string{
			"DROP TABLE IF EXISTS default.notes",
			"CREATE TABLE default.notes (id UInt64, title String, body Nullable(String), created DateTime DEFAULT now()) ENGINE = MergeTree ORDER BY id",
			"INSERT INTO default.notes (id, title, body) VALUES (1, 'first', 'hello'), (2, 'second', NULL), (3, 'third', 'ünïcødé ✓')",
		}},
		{db.Config{ID: "sq", Name: "Notes SQLite", Engine: db.SQLite, Database: sqliteFile, Env: db.Development}, "main", []string{
			"CREATE TABLE notes (id INTEGER PRIMARY KEY, title TEXT NOT NULL, body TEXT, created TEXT DEFAULT CURRENT_TIMESTAMP)",
			"INSERT INTO notes (title, body) VALUES ('first', 'hello'), ('second', NULL), ('third', 'ünïcødé ✓')",
		}},
	}
	duckFile := dir + "/notes.duckdb"
	mem, err := db.Open(context.Background(), db.Config{Name: "m", Engine: db.DuckDB, Database: ":memory:"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mem.SQL.Exec("ATTACH '" + duckFile + "' AS created; DETACH created")
	mem.Close()
	cases = append(cases, engineCase{db.Config{ID: "dk", Name: "Analytics DuckDB", Engine: db.DuckDB, Database: duckFile, Env: db.Development}, "main", []string{
		"CREATE TABLE notes (id INTEGER PRIMARY KEY, title VARCHAR NOT NULL, body VARCHAR, created TIMESTAMP DEFAULT current_timestamp)",
		"INSERT INTO notes (id, title, body) VALUES (1, 'first', 'hello'), (2, 'second', NULL), (3, 'third', 'ünïcødé ✓')",
	}})
	for _, ec := range cases {
		t.Run(ec.cfg.Name, func(t *testing.T) {
			ctx := context.Background()
			d, err := db.Open(ctx, ec.cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, q := range ec.setup {
				if _, err := d.SQL.ExecContext(ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			d.Close()
			a := newTestApp(t)
			cn := addConn(a, ec.cfg)
			tt := testutil.NewTester(t, a.viewMain, 1360, 760)
			a.activate(navNode{kind: nodeConn, conn: cn.Config.ID})
			testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected && cn.Schemas[""] != nil })
			a.nav.expand(navNode{kind: nodeSchema, conn: cn.Config.ID, schema: ec.schema})
			a.nav.expand(navNode{kind: nodeFolder, conn: cn.Config.ID, schema: ec.schema})
			testutil.WaitFor(t, tt, "objects", func() bool { return cn.Objects[connection.SchemaKey{Database: "", Schema: ec.schema}] != nil })
			var notes db.Object
			for _, o := range cn.Objects[connection.SchemaKey{Database: "", Schema: ec.schema}] {
				if o.Name == "notes" {
					notes = o
				}
			}
			if notes.Name == "" {
				t.Fatalf("no notes table in %+v", cn.Objects)
			}
			a.OpenTable(cn, "", notes, dataview.PageData)
			testutil.WaitFor(t, tt, "rows", func() bool {
				return tt.HasText("3 rows") && tt.HasText("first") && tt.HasText("second") && tt.HasText("third") || testutil.HasTextContaining(tt, "Could not read the rows")
			})
			if testutil.HasTextContaining(tt, "Could not read the rows") {
				t.Fatalf("the table did not load: %q", tt.Texts())
			}
			testutil.Snapshot(t, tt, "engine-"+string(ec.cfg.Engine))
			a.NewQueryTab(cn, "", "SELECT title, body FROM notes WHERE body IS NOT NULL ORDER BY title;")
			testutil.WaitFor(t, tt, "query tab", func() bool { return a.focusedWindow().tabs().Len() == 2 })
			q := a.focusedWindow().tabs().At(1).(*query.Tab)
			testutil.SetCaret(tt, q.Editor, 3)
			q.Run(query.RunStatement)
			testutil.WaitFor(t, tt, "the query's 2 rows", func() bool { return resultRows(tt, q, 2) })
			if !tt.HasText("ünïcødé ✓") {
				t.Fatalf("the text did not round-trip: %q", tt.Texts())
			}

		})
	}
}

// A mouse wheel scrolling the results to their end, gliding there, reads
// the next page, as a trackpad's scrolling does.
func TestWheelReadsNextPage(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := writeSQL(t, "numbers.sqlite", "")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.viewMain, 1280, 820)
	connectNow(t, a, tt, cn)
	a.NewQueryTab(cn, "", "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000) SELECT i AS number FROM n;")
	testutil.WaitFor(t, tt, "tab", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	q := a.focusedWindow().tabs().At(0).(*query.Tab)
	q.Run(query.RunStatement)
	page := a.Settings().PageSize
	testutil.WaitFor(t, tt, "the first page", func() bool {
		return !q.Running && tt.HasText(fmt.Sprintf("%d rows loaded", page))
	})
	header, _ := tt.Find("number")
	testutil.WaitFor(t, tt, "the next page", func() bool {
		tt.Wheel(ui.Point{X: header.X, Y: header.Y + 200}, 0, 2000, false, 0)
		n, ok := resultCount(tt, q)
		return ok && n > page
	})
}

func TestShutdownClosesUIAndWatches(t *testing.T) {
	watch := fakeWatches(t, false)
	st, err := store.Open(t.TempDir(), storetest.MemorySecrets())
	if err != nil {
		t.Fatal(err)
	}
	uiDB, err := state.OpenUI(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = uiDB.Close() })
	ui.TakeTurn(t)
	a := newApp(st, uiDB)
	p, err := a.addProject(newProjectDir(t, "billing"))
	if err != nil {
		t.Fatal(err)
	}
	w := watch(p.Queries)
	if w == nil {
		t.Fatal("query folder watch was not started")
	}
	if err := uiDB.SaveJSON("probe", map[string]int{"x": 1}); err != nil {
		t.Fatalf("ui state should be open before shutdown: %v", err)
	}

	a.shutdown()

	select {
	case <-w.closed:
	default:
		t.Fatal("shutdown did not close active query file watch")
	}
	if len(a.projectFiles.queryWatches) != 0 {
		t.Fatalf("shutdown left %d query watches in map", len(a.projectFiles.queryWatches))
	}
	var got map[string]int
	if err := uiDB.LoadJSON("probe", &got); !errors.Is(err, state.ErrClosed) {
		t.Fatalf("ui state after shutdown: LoadJSON err = %v, want state.ErrClosed", err)
	}
}
