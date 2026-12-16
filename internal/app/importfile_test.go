package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/export"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/servers"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestImportCSV(t *testing.T) {
	testutil.Integration(t)
	testutil.SeedPostgres(t)
	a := newTestApp(t)
	cn := addConn(a, testutil.PGConfig())
	tt := testutil.NewTester(t, a.viewMain, 1200, 760)
	connectNow(t, a, tt, cn)
	path := t.TempDir() + "/people.csv"
	os.WriteFile(path, []byte("\uFEFFName,EMAIL,ignored,country\nAda,ada@csv.test,x,GB\n\"Lovelace, A.\",,y,\nGrace,grace@csv.test,z,US\n"), 0o600)
	obj := db.Object{Schema: "shop", Name: "customers", Kind: db.KindTable}
	a.startImport(cn, "", "", &obj, path)
	x := a.dialogSlots.importing.Peek()
	testutil.WaitFor(t, tt, "preview", func() bool { return x.file != nil && len(x.mapping) == 4 })
	if x.mapping[0].Peek() != "name" || x.mapping[1].Peek() != "email" || x.mapping[2].Peek() != skipColumn || x.mapping[3].Peek() != "country" {
		t.Fatalf("mapping %q", []string{x.mapping[0].Peek(), x.mapping[1].Peek(), x.mapping[2].Peek(), x.mapping[3].Peek()})
	}
	testutil.Snapshot(t, tt, "import-csv")
	a.confirmImport(x)
	testutil.WaitFor(t, tt, "import", func() bool { return !x.running.Peek() && a.dialogSlots.importing.Peek() == nil })
	var n int
	var email *string
	cn.DB().SQL.QueryRow(`SELECT count(*) FROM shop.customers WHERE name IN ('Ada', 'Lovelace, A.', 'Grace')`).Scan(&n)
	cn.DB().SQL.QueryRow(`SELECT email FROM shop.customers WHERE name = 'Lovelace, A.'`).Scan(&email)
	if n != 3 || email != nil {
		t.Fatalf("imported %d rows, email %v", n, email)
	}
	// A failing row rolls the whole file back.
	os.WriteFile(path, []byte("name,email\nOk,ok@csv.test\nDup,ada@csv.test\n"), 0o600)
	a.startImport(cn, "", "", &obj, path)
	x = a.dialogSlots.importing.Peek()
	testutil.WaitFor(t, tt, "preview", func() bool { return x.file != nil && len(x.mapping) == 2 })
	a.confirmImport(x)
	testutil.WaitFor(t, tt, "failed import", func() bool { return !x.running.Peek() && x.err.Peek() != "" })
	cn.DB().SQL.QueryRow(`SELECT count(*) FROM shop.customers WHERE name = 'Ok'`).Scan(&n)
	if n != 0 {
		t.Fatalf("a failed import left %d rows", n)
	}
}

// Each format becomes a new table, its columns typed as the file's.
func TestImportNewTables(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, "")
	dir := t.TempDir()
	csv := filepath.Join(dir, "2024 Sales (EU).csv")
	os.WriteFile(csv, []byte("id,amount,paid\n1,9.50,true\n2,3.25,false\n"), 0o600)
	x := importNew(t, a, tt, cn, "main", csv, func(*importState) { testutil.Snapshot(t, tt, "import-new-table") })
	if x.err.Peek() != "" || x.table.Peek() != "imported_2024_sales__eu" {
		t.Fatalf("import %q into %q", x.err.Peek(), x.table.Peek())
	}
	var n, paid int
	var amount float64
	cn.DB().SQL.QueryRow(`SELECT count(*), sum(amount), sum(paid) FROM "imported_2024_sales__eu"`).Scan(&n, &amount, &paid)
	if n != 2 || amount != 12.75 || paid != 1 {
		t.Fatalf("rows %d, amount %v, paid %d", n, amount, paid)
	}

	jsonl := filepath.Join(dir, "events.jsonl")
	os.WriteFile(jsonl, []byte("{\"kind\": \"login\", \"meta\": {\"ip\": \"1.2.3.4\"}}\n{\"kind\": \"logout\", \"meta\": null}\n"), 0o600)
	x = importNew(t, a, tt, cn, "main", jsonl, func(x *importState) {
		x.table.Set("events")
		x.newCols[0].name.Set("event")
	})
	var kind, meta string
	cn.DB().SQL.QueryRow(`SELECT event, meta FROM events WHERE event = 'login'`).Scan(&kind, &meta)
	if x.err.Peek() != "" || kind != "login" || meta != `{"ip":"1.2.3.4"}` {
		t.Fatalf("events %q: %q %q", x.err.Peek(), kind, meta)
	}
	// A failing row creates nothing.
	bad := filepath.Join(dir, "bad.csv")
	os.WriteFile(bad, []byte("id\n1\n1\n"), 0o600)
	x = importNew(t, a, tt, cn, "main", bad, func(x *importState) { x.newCols[0].typ.Set("INTEGER PRIMARY KEY") })
	if !strings.Contains(x.err.Peek(), "the table was not created") {
		t.Fatalf("a failing import: %q", x.err.Peek())
	}
	if err := cn.DB().SQL.QueryRow(`SELECT count(*) FROM bad`).Scan(&n); err == nil {
		t.Fatal("a failed import left its table")
	}
}

// On every server engine a new table is created from a workbook, and on
// MySQL, whose CREATE TABLE commits, a failure drops it.
func TestImportNewTableServers(t *testing.T) {
	testutil.Integration(t)
	path := filepath.Join(t.TempDir(), "orders.xlsx")
	w, err := export.NewFileWriter(path, export.XLSX, []export.Column{{Name: "id", DatabaseType: "int"}, {Name: "total", DatabaseType: "numeric(10,2)"},
		{Name: "placed", DatabaseType: "timestamp"}, {Name: "paid", DatabaseType: "bool"}, {Name: "note", DatabaseType: "text"}}, export.Options{Header: true})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)
	w.Write([]any{1, "12.50", at, true, "first"})
	w.Write([]any{2, "7.25", at.Add(time.Hour), false, nil})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []db.Config{
		testutil.PGConfig(),
		{ID: "my", Name: "my", Engine: db.MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database},
		{ID: "ch", Name: "ch", Engine: db.ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password},
	} {
		t.Run(string(cfg.Engine), func(t *testing.T) {
			a := newTestApp(t)
			cn := addConn(a, cfg)
			tt := testutil.NewTester(t, a.viewMain, 1200, 800)
			connectNow(t, a, tt, cn)
			schema := map[db.Engine]string{db.Postgres: "public", db.MySQL: "shop", db.ClickHouse: "default"}[cfg.Engine]
			table := db.QualifiedName(cn.DB().Dialect, schema, "it_orders")
			cn.DB().SQL.Exec("DROP TABLE IF EXISTS " + table)
			defer cn.DB().SQL.Exec("DROP TABLE IF EXISTS " + table)
			x := importNew(t, a, tt, cn, schema, path, func(x *importState) { x.table.Set("it_orders") })
			if x.err.Peek() != "" {
				t.Fatal(x.err.Peek())
			}
			var n int
			var note string
			if err := cn.DB().SQL.QueryRow("SELECT count(*), max(note) FROM "+table).Scan(&n, &note); err != nil || n != 2 || note != "first" {
				t.Fatalf("rows %d, note %q: %v", n, note, err)
			}
			if cfg.Engine != db.MySQL {
				return
			}
			cn.DB().SQL.Exec("DROP TABLE " + table)
			x = importNew(t, a, tt, cn, schema, path, func(x *importState) {
				x.table.Set("it_orders")
				x.newCols[4].typ.Set("VARCHAR(2)") // "first" does not fit
			})
			if !strings.Contains(x.err.Peek(), "the table was not created") {
				t.Fatalf("a failing import: %q", x.err.Peek())
			}
			if err := cn.DB().SQL.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err == nil {
				t.Fatal("the failed import left its table")
			}
		})
	}
}

// writeCSV writes a small CSV file and returns its path.
func writeCSV(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "people.csv")
	if err := os.WriteFile(path, []byte("id,name\n1,Ada\n2,Grace\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// An import dialog whose connection was dropped draws without the pool,
// and refuses to import.
func TestImportAfterDisconnect(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, "")
	a.startImport(cn, "", "main", nil, writeCSV(t))
	x := a.dialogSlots.importing.Peek()
	testutil.WaitFor(t, tt, "the file", func() bool { return !x.loading.Peek() && x.file != nil })
	a.dropConnection(cn, "test")
	tt.Frame()
	tt.Frame()
	a.confirmImport(x)
	if x.err.Peek() == "" || x.running.Peek() {
		t.Fatalf("imported without a connection: err %q", x.err.Peek())
	}
}

// An open import dialog holds its connection, as the copy dialog does,
// so the idle disconnect leaves it.
func TestImportHoldsConnection(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, "")
	tt.Frame()
	if a.connectionHeld(cn) {
		t.Skip("held without the dialog")
	}
	a.startImport(cn, "", "main", nil, writeCSV(t))
	if !a.connectionHeld(cn) {
		t.Fatal("an open import dialog does not hold its connection")
	}
	a.dialogSlots.importing.Peek().open.Set(false)
	tt.Frame()
	if a.connectionHeld(cn) {
		t.Fatal("a closed import dialog holds its connection")
	}
}

// A re-read that fails leaves no file to import.
func TestImportFailedRereadClearsFile(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, "")
	a.startImport(cn, "", "main", nil, writeCSV(t))
	x := a.dialogSlots.importing.Peek()
	testutil.WaitFor(t, tt, "the file", func() bool { return !x.loading.Peek() && x.file != nil })
	x.path = filepath.Join(t.TempDir(), "gone.csv")
	a.readImportFile(x)
	testutil.WaitFor(t, tt, "the re-read", func() bool { return !x.loading.Peek() })
	if x.file != nil || x.err.Peek() == "" {
		t.Fatalf("after a failed re-read: file %v, err %q", x.file != nil, x.err.Peek())
	}
}

// The result of an older read never lands over a newer one's.
func TestImportStaleReadIgnored(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, "")
	good := writeCSV(t)
	a.startImport(cn, "", "main", nil, good)
	x := a.dialogSlots.importing.Peek()
	testutil.WaitFor(t, tt, "the file", func() bool { return !x.loading.Peek() && x.file != nil })
	x.path = filepath.Join(t.TempDir(), "gone.csv")
	a.readImportFile(x)
	waitPosted(t, a)
	x.path = good
	a.readImportFile(x)
	testutil.WaitFor(t, tt, "the re-read", func() bool { return !x.loading.Peek() })
	tt.Frame()
	if x.file == nil || x.err.Peek() != "" {
		t.Fatalf("the older read landed: file %v, err %q", x.file != nil, x.err.Peek())
	}
}

// When the table's columns fail to load, the dialog says why.
func TestImportColumnLoadError(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, "")
	obj := db.Object{Schema: "nosuch", Name: "t", Kind: db.KindTable}
	a.startImport(cn, "", "", &obj, writeCSV(t))
	x := a.dialogSlots.importing.Peek()
	key := connection.ObjectKey{Database: "", Schema: "nosuch", Name: "t"}
	testutil.WaitFor(t, tt, "the load error", func() bool { return !x.loading.Peek() && cn.LoadErr[key] != "" })
	tt.Frame()
	if !tt.HasText(cn.LoadErr[key]) {
		t.Fatalf("the load error %q is not shown: %q", cn.LoadErr[key], tt.Texts())
	}
	a.confirmImport(x)
	if strings.Contains(x.err.Peek(), "map at least one") || !strings.Contains(x.err.Peek(), cn.LoadErr[key]) {
		t.Fatalf("import error %q", x.err.Peek())
	}
}
