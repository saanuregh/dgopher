package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/servers"
	"strings"
	"testing"
)

// Generated rows fill tables: unique keys and e-mails, values in their
// ranges, foreign keys taking the values of the table they refer to.
func TestFillTables(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := writeSQL(t, "x.sqlite", "")
	lite := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, lite)
	mustExec(t, lite.DB(),
		`PRAGMA foreign_keys = ON`,
		`CREATE TABLE customers (id INTEGER PRIMARY KEY, email TEXT NOT NULL UNIQUE, name VARCHAR(12), age INTEGER, born DATE, active BOOLEAN, note TEXT)`,
		`CREATE TABLE orders (code TEXT PRIMARY KEY, customer_id INTEGER NOT NULL REFERENCES customers (id), total NUMERIC(6,2))`,
	)
	x := fillTable(t, a, tt, lite, "main", "orders", "5", nil)
	if !strings.Contains(x.err.Peek(), "no rows to refer to") {
		t.Fatalf("orders without customers: %q", x.err.Peek())
	}
	a.dialogSlots.filling.Clear()
	x = fillTable(t, a, tt, lite, "main", "customers", "300", func(x *fillDialog) {
		testutil.Snapshot(t, tt, "fill-table")
		for i := range x.cols {
			if x.cols[i].col.Name == "note" {
				x.cols[i].nulls.Set("100")
			}
		}
	})
	if x.err.Peek() != "" {
		t.Fatal(x.err.Peek())
	}
	d := lite.DB()
	if n := queryInt(t, d, `SELECT count(DISTINCT email) FROM customers`); n != 300 {
		t.Fatalf("%d distinct e-mails of 300", n)
	}
	if n := queryInt(t, d, `SELECT count(*) FROM customers WHERE age NOT BETWEEN 18 AND 90 OR length(name) > 12 OR note IS NOT NULL OR active NOT IN (0, 1) OR born NOT LIKE '____-__-__'`); n != 0 {
		t.Fatalf("%d customers out of their ranges", n)
	}
	x = fillTable(t, a, tt, lite, "main", "orders", "1000", nil)
	if x.err.Peek() != "" {
		t.Fatal(x.err.Peek())
	}
	if n := queryInt(t, d, `SELECT count(*) FROM orders o JOIN customers c ON c.id = o.customer_id WHERE o.total BETWEEN 0 AND 9999.99`); n != 1000 {
		t.Fatalf("%d of 1000 orders refer to a customer, their totals in range", n)
	}
	// A second fill's unique values differ from the first's.
	if x = fillTable(t, a, tt, lite, "main", "customers", "300", nil); x.err.Peek() != "" {
		t.Fatal(x.err.Peek())
	}
	if n := queryInt(t, d, `SELECT count(DISTINCT email) FROM customers`); n != 600 {
		t.Fatalf("%d distinct e-mails of 600", n)
	}
	// A type no generator writes, which the column must have, stops the
	// fill before it starts.
	if _, err := d.SQL.Exec(`CREATE TABLE spans (id INTEGER PRIMARY KEY, span INET NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if x = fillTable(t, a, tt, lite, "main", "spans", "5", nil); !strings.Contains(x.err.Peek(), "span: it has no default") {
		t.Fatalf("a column left out that must have a value: %q", x.err.Peek())
	}
}

// Generated rows fill PostgreSQL's and MySQL's types: enums, UUIDs, JSON,
// times with their zone, booleans, decimals; keys continue from the
// highest.
func TestFillTablesOnServers(t *testing.T) {
	testutil.Integration(t)
	a := newTestApp(t)
	pg := addConn(a, testutil.PGConfig())
	my := addConn(a, db.Config{ID: "my", Name: "my", Engine: db.MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database, Env: db.Development})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	for _, cn := range []*connection.Conn{pg, my} {
		connectNow(t, a, tt, cn)
	}
	setup := map[*connection.Conn][]string{
		pg: {`DROP TABLE IF EXISTS public.it_fill`, `DROP TYPE IF EXISTS it_mood`, `CREATE TYPE it_mood AS ENUM ('calm', 'busy')`,
			`CREATE TABLE public.it_fill (id int PRIMARY KEY, ref uuid NOT NULL, mood it_mood, doc jsonb, at timestamptz, ok boolean, price numeric(8,3), day date, tm time, bin bytea)`,
			`INSERT INTO public.it_fill (id, ref) VALUES (41, gen_random_uuid())`},
		my: {`DROP TABLE IF EXISTS shop.it_fill`,
			"CREATE TABLE shop.it_fill (id int PRIMARY KEY, mood enum('calm','busy'), doc json, at datetime, ok tinyint(1), price decimal(8,3), day date, tm time, title varchar(10), bin varbinary(16))",
			`INSERT INTO shop.it_fill (id) VALUES (41)`},
	}
	for _, cn := range []*connection.Conn{pg, my} {
		for _, q := range setup[cn] {
			if _, err := cn.DB().SQL.Exec(q); err != nil {
				t.Fatal(q, err)
			}
		}
		schema := map[*connection.Conn]string{pg: "public", my: "shop"}[cn]
		if x := fillTable(t, a, tt, cn, schema, "it_fill", "200", nil); x.err.Peek() != "" {
			t.Fatalf("%s: %s", cn.Config.Engine, x.err.Peek())
		}
		if n := queryInt(t, cn.DB(), `SELECT count(*) FROM `+schema+`.it_fill WHERE id > 41 AND id <= 241 AND mood IS NOT NULL AND doc IS NOT NULL AND ok IS NOT NULL AND bin IS NOT NULL`); n != 200 {
			t.Fatalf("%s: %d of 200 rows generated in full after the key 41", cn.Config.Engine, n)
		}
	}
	pg.DB().SQL.Exec(`DROP TABLE IF EXISTS public.it_fill`)
	pg.DB().SQL.Exec(`DROP TYPE IF EXISTS it_mood`)
	my.DB().SQL.Exec(`DROP TABLE IF EXISTS shop.it_fill`)
}
