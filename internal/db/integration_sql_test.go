package db

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/testutil/servers"
)

func TestIntegrationSchema(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	for _, f := range fixtures(t) {
		t.Run(f.cfg.Name, func(t *testing.T) {
			d := open(t, f)
			schemas, err := d.Dialect.Schemas(ctx, d.SQL)
			if err != nil || !slices.Contains(schemas, f.schema) {
				t.Fatalf("schemas %v %v", schemas, err)
			}
			objs, err := d.Dialect.Objects(ctx, d.SQL, f.schema)
			if err != nil {
				t.Fatal(err)
			}
			kinds := map[string]ObjectKind{}
			for _, o := range objs {
				kinds[o.Name] = o.Kind
			}
			if kinds["customers"] != KindTable || kinds["orders"] != KindTable || kinds["big_orders"] != KindView {
				t.Fatalf("objects %+v", objs)
			}
			cols, err := d.Dialect.Columns(ctx, d.SQL, f.schema, "customers")
			if err != nil || len(cols) != 4 {
				t.Fatalf("columns %+v %v", cols, err)
			}
			// Read at once, the schema's names and columns are those read
			// one at a time.
			names, err := d.Dialect.ObjectNames(ctx, d.SQL, f.schema)
			if err != nil || len(names) != len(objs) {
				t.Fatalf("names %+v %v", names, err)
			}
			all, err := d.Dialect.SchemaColumns(ctx, d.SQL, f.schema)
			if err != nil {
				t.Fatal(err)
			}
			for i, o := range objs {
				if names[i].Name != o.Name || names[i].Kind != o.Kind {
					t.Fatalf("names %+v, objects %+v", names, objs)
				}
				one, err := d.Dialect.Columns(ctx, d.SQL, f.schema, o.Name)
				if err != nil || !reflect.DeepEqual(all[o.Name], one) {
					t.Fatalf("%s: at once %+v, alone %+v %v", o.Name, all[o.Name], one, err)
				}
			}
			if f.cfg.Engine != ClickHouse {
				if !cols[0].PrimaryKey || cols[1].PrimaryKey || cols[1].Nullable || !cols[2].Nullable {
					t.Errorf("column flags %+v", cols)
				}
			}
			ixs, err := d.Dialect.Indexes(ctx, d.SQL, f.schema, "orders")
			if err != nil || len(ixs) == 0 {
				t.Errorf("indexes %+v %v", ixs, err)
			}
			if f.cfg.Engine != ClickHouse {
				fks, err := d.Dialect.ForeignKeys(ctx, d.SQL, f.schema, "orders")
				if err != nil || len(fks) != 1 || fks[0].RefTable != "customers" || len(fks[0].Columns) != 1 || fks[0].Columns[0] != "customer_id" {
					t.Errorf("foreign keys %+v %v", fks, err)
				}
			}
			for _, name := range []string{"customers", "big_orders"} {
				ddl, err := d.Dialect.DDL(ctx, d.SQL, f.schema, Object{Name: name, Kind: kinds[name]})
				if err != nil || !strings.Contains(strings.ToUpper(ddl), "CREATE") {
					t.Errorf("ddl of %s: %q %v", name, ddl, err)
				}
			}
			if v := d.ServerVersion(ctx); v == "" {
				t.Error("no server version")
			}
		})
	}
}

func TestIntegrationQueryAndTransactions(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	for _, f := range fixtures(t) {
		t.Run(f.cfg.Name, func(t *testing.T) {
			d := open(t, f)
			s, err := d.Session(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			table := QualifiedName(d.Dialect, f.schema, "customers")
			id := QuoteIfNeeded(d.Dialect, "id")
			c, err := s.Query(ctx, "SELECT "+id+", "+QuoteIfNeeded(d.Dialect, "name")+", "+QuoteIfNeeded(d.Dialect, "note")+" FROM "+table+" ORDER BY "+id)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := c.Fetch(2)
			if err != nil || len(rows) != 2 || c.Done() {
				t.Fatalf("first page %v %v done=%v", rows, err, c.Done())
			}
			if Display(rows[0][1]) != "Ada" || rows[0][2] != nil {
				t.Errorf("row values %#v", rows[0])
			}
			if !strings.Contains(Display(rows[1][2]), "\n") {
				t.Errorf("multi-line value %q", Display(rows[1][2]))
			}
			rest, err := c.Fetch(10)
			if err != nil || len(rest) != 1 || !c.Done() {
				t.Fatalf("rest %v %v", rest, err)
			}
			if f.cfg.Engine == ClickHouse {
				return
			}
			if err := s.Begin(ctx); err != nil {
				t.Fatal(err)
			}
			if s.Tx() != TxOpen {
				t.Fatalf("tx state %v after BEGIN", s.Tx())
			}
			n, err := s.Exec(ctx, "DELETE FROM "+table+" WHERE "+id+" = 3")
			if err != nil || n != 1 {
				t.Fatalf("delete %d %v", n, err)
			}
			if err := s.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			if s.Tx() != TxNone {
				t.Fatalf("tx state %v after ROLLBACK", s.Tx())
			}
			var count int64
			if err := d.SQL.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil || count != 3 {
				t.Fatalf("rows after rollback %d %v", count, err)
			}
		})
	}
}

func TestIntegrationCancel(t *testing.T) {
	servers.Integration(t)
	for _, f := range fixtures(t) {
		t.Run(f.cfg.Name, func(t *testing.T) {
			d := open(t, f)
			s, err := d.Session(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			start := time.Now()
			c, err := s.Query(ctx, f.sleep)
			if err == nil {
				_, err = c.Fetch(100)
			}
			if err == nil {
				t.Fatal("a cancelled query succeeded")
			}
			if el := time.Since(start); el > 5*time.Second {
				t.Fatalf("cancel took %v", el)
			}
			// The session goes on working.
			c, err = s.Query(context.Background(), "SELECT 1")
			if err != nil {
				t.Fatalf("after cancel: %v", err)
			}
			if rows, err := c.Fetch(1); err != nil || len(rows) != 1 {
				t.Fatalf("after cancel: %v %v", rows, err)
			}
		})
	}
}

func TestIntegrationReadOnly(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	for _, f := range fixtures(t) {
		t.Run(f.cfg.Name, func(t *testing.T) {
			// Closed first: DuckDB shares one instance per file in a process
			// and refuses a second with another access mode.
			open(t, f).Close() // seed
			cfg := f.cfg
			cfg.ReadOnly = true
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
			table := QualifiedName(d.Dialect, f.schema, "customers")
			// TiDB and SQL Server have no read-only session: the app's check
			// alone refuses writes there (internal/safety), and the
			// connection opens.
			_, err = s.Exec(ctx, "INSERT INTO "+table+" ("+QuoteIfNeeded(d.Dialect, "id")+", "+QuoteIfNeeded(d.Dialect, "name")+") VALUES (9, 'x')")
			if enforced := f.cfg.Engine.ServerEnforcesReadOnly(); enforced != (err != nil) {
				t.Fatalf("server enforces read-only %v, but the write gave %v", enforced, err)
			}
			c, err := s.Query(ctx, "SELECT COUNT(*) FROM "+table)
			if err != nil {
				t.Fatalf("read on read-only: %v", err)
			}
			c.Close()
		})
	}
}

func TestIntegrationEdits(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	for _, f := range fixtures(t) {
		if ok, _ := DialectOf(f.cfg.Engine).Editable(); !ok {
			continue
		}
		t.Run(f.cfg.Name, func(t *testing.T) {
			d := open(t, f)
			cols, err := d.Dialect.Columns(ctx, d.SQL, f.schema, "customers")
			if err != nil {
				t.Fatal(err)
			}
			key, err := KeyColumns(cols)
			if err != nil {
				t.Fatal(err)
			}
			// The key as the grid read it.
			s, _ := d.Session(ctx)
			defer s.Close()
			id := QuoteIfNeeded(d.Dialect, "id")
			c, err := s.Query(ctx, "SELECT "+id+" FROM "+QualifiedName(d.Dialect, f.schema, "customers")+" WHERE "+id+" = 1")
			if err != nil {
				t.Fatal(err)
			}
			rows, _ := c.Fetch(1)
			target := &EditTarget{Dialect: d.Dialect, Schema: f.schema, Table: "customers", Columns: cols, Key: key}
			stmts, err := target.Statements([]Change{
				{Kind: ChangeUpdate, Key: []any{rows[0][0]}, Values: map[string]any{"name": Typed("Ada L. 'Countess'"), "note": nil}},
				{Kind: ChangeInsert, Values: map[string]any{"id": Typed("10"), "name": Typed("New")}},
				{Kind: ChangeDelete, Key: []any{int64(3)}},
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, st := range stmts {
				if !strings.HasSuffix(st.Preview(), ";") {
					t.Errorf("preview %q", st.Preview())
				}
				n, err := s.Exec(ctx, st.SQL, st.Args...)
				if err != nil || n != st.Want {
					t.Fatalf("%s %v: %d %v", st.SQL, st.Args, n, err)
				}
			}
			var name string
			if err := d.SQL.QueryRowContext(ctx, "SELECT "+QuoteIfNeeded(d.Dialect, "name")+" FROM "+QualifiedName(d.Dialect, f.schema, "customers")+" WHERE "+id+" = 1").Scan(&name); err != nil || name != "Ada L. 'Countess'" {
				t.Fatalf("after update %q %v", name, err)
			}
		})
	}
}

func TestIntegrationMySQLCountsMatchedRows(t *testing.T) {
	servers.Integration(t)
	for _, e := range []Engine{MySQL, MariaDB, TiDB} {
		t.Run(string(e), func(t *testing.T) {
			d := open(t, fixtureOf(t, e))
			s, _ := d.Session(context.Background())
			defer s.Close()
			n, err := s.Exec(context.Background(), "UPDATE customers SET name = name WHERE id = 1")
			if err != nil || n != 1 {
				t.Fatalf("an unchanged row reported %d affected (%v): edits would fail", n, err)
			}
		})
	}
}

// Text holding two statements is refused by the server, so a boundary the
// splitter missed cannot run a hidden statement.
func TestIntegrationPostgresRefusesMultiStatementExec(t *testing.T) {
	servers.Integration(t)
	for _, e := range []Engine{Postgres, CockroachDB, YugabyteDB, TimescaleDB} {
		t.Run(string(e), func(t *testing.T) { refusesMultiStatementExec(t, e) })
	}
}

func refusesMultiStatementExec(t *testing.T, e Engine) {
	ctx := context.Background()
	d := open(t, fixtureOf(t, e))
	s, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []string{`CREATE TABLE it.multi_exec (a integer)`, `INSERT INTO it.multi_exec VALUES (0)`} {
		if _, err := s.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	_, err = s.Exec(ctx, "UPDATE it.multi_exec SET a = 1; DROP TABLE it.multi_exec")
	if err == nil {
		t.Fatal("the server ran text holding two statements")
	}
	// CockroachDB refuses it as a prepared statement of two.
	want := map[Engine]string{Postgres: "42601", CockroachDB: "42P14", YugabyteDB: "42601", TimescaleDB: "42601"}[e]
	if info := DescribeError(err); info.Code != want {
		t.Errorf("refusal described as %+v, want SQLSTATE %s", info, want)
	}
	var a int
	if err := d.SQL.QueryRowContext(ctx, "SELECT a FROM it.multi_exec").Scan(&a); err != nil {
		t.Fatalf("the table is gone: %v", err)
	}
	if a != 0 {
		t.Fatalf("the UPDATE ran: a = %d", a)
	}
	if s.Tx() != TxNone {
		t.Fatalf("tx state %v after the refused statement", s.Tx())
	}
}

// Statements a user types without arguments still run through the
// extended protocol.
func TestIntegrationPostgresExtendedExec(t *testing.T) {
	servers.Integration(t)
	for _, e := range []Engine{Postgres, CockroachDB, YugabyteDB, TimescaleDB} {
		t.Run(string(e), func(t *testing.T) { extendedExec(t, e) })
	}
}

func extendedExec(t *testing.T, e Engine) {
	ctx := context.Background()
	d := open(t, fixtureOf(t, e))
	s, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	exec := func(q string) int64 {
		t.Helper()
		n, err := s.Exec(ctx, q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	exec("BEGIN")
	if s.Tx() != TxOpen {
		t.Fatalf("tx state %v after BEGIN", s.Tx())
	}
	// CockroachDB's temporary tables are experimental, off by default.
	if e == CockroachDB {
		exec("CREATE TABLE it.extended_exec (id integer PRIMARY KEY, a integer)")
		exec("SET search_path TO it")
		exec("BEGIN")
	} else {
		exec("CREATE TEMP TABLE extended_exec (id integer PRIMARY KEY, a integer)")
	}
	if n := exec("INSERT INTO extended_exec VALUES (1, 0), (2, 0), (3, 0)"); n != 3 {
		t.Errorf("INSERT affected %d rows, want 3", n)
	}
	if n := exec("UPDATE extended_exec SET a = 1 WHERE id < 3"); n != 2 {
		t.Errorf("UPDATE affected %d rows, want 2", n)
	}
	exec("COMMIT")
	if s.Tx() != TxNone {
		t.Fatalf("tx state %v after COMMIT", s.Tx())
	}
	exec("BEGIN")
	exec("DELETE FROM extended_exec")
	exec("ROLLBACK")
	if s.Tx() != TxNone {
		t.Fatalf("tx state %v after ROLLBACK", s.Tx())
	}
	c, err := s.Query(ctx, "SELECT count(*) FROM extended_exec WHERE a = 1")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.Fetch(1)
	if err != nil || len(rows) != 1 || Display(rows[0][0]) != "2" {
		t.Fatalf("rows after COMMIT and ROLLBACK %v %v", rows, err)
	}
	_, err = s.Exec(ctx, "SELEC 1")
	// CockroachDB's place of the error is a caret under its line.
	if info := DescribeError(err); info.Code != "42601" || info.Position != 1 && (info.Line != 1 || info.Column != 1) {
		t.Errorf("syntax error described as %+v", info)
	}
	exec("DO $$BEGIN END$$")
	if e != CockroachDB { // which has no VACUUM
		exec("VACUUM it.customers")
	}
	exec("SET search_path TO public")
	schema, err := s.CurrentSchema(ctx)
	if err != nil || schema != "public" {
		t.Fatalf("schema after SET search_path %q %v", schema, err)
	}
	if s.Tx() != TxNone {
		t.Fatalf("tx state %v at the end", s.Tx())
	}
}

func TestIntegrationClickHouseServerParams(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	cfg := fixtureOf(t, ClickHouse).cfg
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
	c, err := s.Query(ctx, "SELECT {id:UInt32} + 1 AS x", ServerParam{Name: "id", Value: "41"})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.Fetch(10)
	c.Close()
	if err != nil || len(rows) != 1 || fmt.Sprint(rows[0][0]) != "42" {
		t.Fatalf("rows %v %v", rows, err)
	}
	if _, err := s.Exec(ctx, "CREATE TEMPORARY TABLE server_params (s String) ENGINE = Memory"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec(ctx, "INSERT INTO server_params SELECT {s:String}", ServerParam{Name: "s", Value: "it's"}); err != nil {
		t.Fatal(err)
	}
	c, err = s.Query(ctx, "SELECT s FROM server_params")
	if err != nil {
		t.Fatal(err)
	}
	rows, err = c.Fetch(10)
	c.Close()
	if err != nil || len(rows) != 1 || fmt.Sprint(rows[0][0]) != "it's" {
		t.Fatalf("rows %v %v", rows, err)
	}
}

// A search finds tables, views and columns by name in any schema, and
// views by their query when definitions are searched.
func TestIntegrationSearch(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	for _, c := range []struct {
		cfg    Config
		schema string
	}{
		{Config{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database}, "public"},
		{Config{Name: "my", Engine: MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database}, "shop"},
		{mariadbConfig, "shop"},
		{tidbConfig, "shop"},
		{cockroachdbConfig, "public"},
		{yugabytedbConfig, "public"},
		{timescaledbConfig, "public"},
		{sqlserverConfig, "dbo"},
		{Config{Name: "lite", Engine: SQLite, Database: filepath.Join(t.TempDir(), "s.sqlite")}, "main"},
		{Config{Name: "duck", Engine: DuckDB, Database: ":memory:"}, "main"},
		{Config{Name: "ch", Engine: ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password}, "default"},
		{oracleConfig, "DGOPHER"},
	} {
		t.Run(string(c.cfg.Engine), func(t *testing.T) {
			skipUnlessRunning(t, c.cfg)
			if c.cfg.Engine == SQLite {
				os.WriteFile(c.cfg.Database, nil, 0o600)
			}
			d, err := Open(ctx, c.cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			table, view := QualifiedName(d.Dialect, c.schema, "It_Find_Orders"), QualifiedName(d.Dialect, c.schema, "it_find_paid")
			total, note := QuoteIfNeeded(d.Dialect, "it_find_total"), QuoteIfNeeded(d.Dialect, "note")
			create := "CREATE TABLE " + table + " (" + total + " int, " + note + " varchar(20))"
			if c.cfg.Engine == ClickHouse {
				create = "CREATE TABLE " + table + " (it_find_total Int32, note String) ENGINE = Memory"
			}
			drop := []string{"DROP VIEW IF EXISTS " + view, "DROP TABLE IF EXISTS " + table}
			mustExec(t, d, append(drop, create, "CREATE VIEW "+view+" AS SELECT "+total+" FROM "+table+" WHERE "+note+" = 'Zebra marker'")...)
			defer func() {
				for _, q := range drop {
					d.SQL.ExecContext(ctx, q)
				}
			}()
			hits, more, err := Search(ctx, d, "IT_FIND", false)
			if err != nil || more {
				t.Fatal(more, err)
			}
			var found []string
			for _, h := range hits {
				if h.Schema == c.schema {
					found = append(found, strings.TrimSpace(h.Kind+" "+h.Table+"."+h.Name+" "+string(h.TableKind)+h.Excerpt))
				}
			}
			slices.Sort(found)
			want := []string{"column It_Find_Orders.it_find_total table", "column it_find_paid.it_find_total view", "table .It_Find_Orders", "view .it_find_paid"}
			if !slices.Equal(found, want) {
				t.Fatalf("by name:\n%q\nwant\n%q", found, want)
			}
			if hits, _, err := Search(ctx, d, "zebra marker", false); err != nil || len(hits) != 0 {
				t.Fatalf("names only: %+v %v", hits, err)
			}
			hits, _, err = Search(ctx, d, "zebra marker", true)
			if err != nil || len(hits) != 1 || hits[0].Name != "it_find_paid" || !strings.Contains(hits[0].Excerpt, "Zebra marker") {
				t.Fatalf("by definition: %+v %v", hits, err)
			}
			if hits[0].Object().Kind != KindView {
				t.Fatalf("object %+v", hits[0].Object())
			}
		})
	}
}

// PostgreSQL's enums are read from its catalog, by the type's name as
// format_type writes it.
func TestIntegrationPostgresEnum(t *testing.T) {
	servers.Integration(t)
	for _, cfg := range []Config{
		{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database},
		cockroachdbConfig,
		yugabytedbConfig,
		timescaledbConfig,
	} {
		t.Run(string(cfg.Engine), func(t *testing.T) { postgresEnum(t, cfg) })
	}
}

func postgresEnum(t *testing.T, cfg Config) {
	skipUnlessRunning(t, cfg)
	ctx := context.Background()
	d, err := Open(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, q := range []string{`DROP TYPE IF EXISTS "It Mood"`, `CREATE TYPE "It Mood" AS ENUM ('ok', 'sad')`} {
		if _, err := d.SQL.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	defer d.SQL.ExecContext(ctx, `DROP TYPE IF EXISTS "It Mood"`)
	if got, err := EnumValues(ctx, d, `"It Mood"`); err != nil || !slices.Equal(got, []string{"ok", "sad"}) {
		t.Fatalf("%q %v", got, err)
	}
	if got, err := EnumValues(ctx, d, "integer"); err != nil || len(got) != 0 {
		t.Fatalf("integer: %q %v", got, err)
	}
}

// A plan without VERBOSE names a partition without its schema: its table
// is found on the search path, and its index goes on the partitioned
// table all the same.
func TestIntegrationIndexParentsWithoutSchema(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	cfg := Config{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database}
	skipUnlessRunning(t, cfg)
	d, err := Open(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SQL.ExecContext(ctx, "DROP TABLE IF EXISTS it_parts")
	defer d.SQL.ExecContext(ctx, "DROP TABLE IF EXISTS it_parts")
	mustExec(t, d, "CREATE TABLE it_parts (id int, g int) PARTITION BY RANGE (id)",
		"CREATE TABLE it_parts_a PARTITION OF it_parts FOR VALUES FROM (0) TO (10)")
	s, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	n := newNode()
	n.Op = "Seq Scan"
	a := Advice{Node: n}
	a.suggestIndex(DialectOf(Postgres), "", "it_parts_a", []string{"g"}, nil)
	advice := []Advice{a}
	if err := IndexesOnParents(ctx, s, advice, func(string, time.Duration, error) {}); err != nil {
		t.Fatal(err)
	}
	if want := "CREATE INDEX it_parts_g_idx ON public.it_parts (g);"; advice[0].SQL != want {
		t.Fatalf("%q, want %q", advice[0].SQL, want)
	}
}

// Statements on connect run on every connection of a server's pool, and
// of the pool of another of its databases, after what the driver sends
// as it connects.
func TestITStatements(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	pg := Config{Name: "pg statements", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database}
	mysql := Config{Name: "mysql statements", Engine: MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database, ReadOnly: true}
	ch := Config{Name: "ch statements", Engine: ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password, Database: servers.ClickHouse.Database}
	for _, c := range []struct {
		cfg        Config
		statements string
		sent       []string // recorded as a connection opens
		check      string
		want       string
		database   string // another database whose pool runs them too
	}{
		{pg, "SET search_path = it_statements, public; SET application_name = 'dgopher-it'",
			[]string{"SET search_path = it_statements, public", "SET application_name = 'dgopher-it'"},
			"SELECT current_setting('search_path') || ' ' || current_setting('application_name')", "it_statements, public dgopher-it", "template1"},
		{mysql, "SET SESSION sql_mode = 'ANSI_QUOTES'; SET @dgopher_it = 42",
			[]string{"SET transaction_read_only = 1", "SET SESSION sql_mode = 'ANSI_QUOTES'", "SET @dgopher_it = 42"},
			"SELECT CONCAT(@@SESSION.sql_mode, ' ', @dgopher_it)", "ANSI_QUOTES 42", ""},
		{ch, "SET max_threads = 3", []string{"SET max_threads = 3"},
			"SELECT toString(getSetting('max_threads'))", "3", ""},
	} {
		t.Run(c.cfg.Name, func(t *testing.T) {
			skipUnlessRunning(t, c.cfg)
			cfg := c.cfg
			cfg.OnConnect.Statements = c.statements
			l := captureSends(t, cfg.Name)
			d, err := Open(ctx, cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if got := texts(l.take()); len(got) < len(c.sent) || !slices.Equal(got[:len(c.sent)], c.sent) {
				t.Fatalf("recorded as it opened %q, want first %q", got, c.sent)
			}
			// Two sessions at once hold two connections of the pool.
			check := func(d *DB, which string) {
				var sessions []*Session
				for range 2 {
					s, err := d.Session(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer s.Close()
					sessions = append(sessions, s)
				}
				for i, s := range sessions {
					if row, _ := queryOne(t, s, c.check); Display(row[0]) != c.want {
						t.Errorf("%s, session %d: %v, want %q", which, i+1, row, c.want)
					}
				}
			}
			check(d, "the pool")
			if c.database != "" {
				other, err := d.Database(ctx, c.database)
				if err != nil {
					t.Fatal(err)
				}
				check(other, c.database)
			}

			bad := c.cfg
			bad.OnConnect.Statements = c.statements + "; SELECT no_such_column_xyz"
			_, err = Open(ctx, bad, nil)
			var se *StatementError
			n := strings.Count(c.statements, ";") + 2
			if !errors.As(err, &se) || se.N != n || se.Of != n || HopOf(err) != StageStatements {
				t.Fatalf("a failing statement: %v (%+v), hop %v", err, se, HopOf(err))
			}
		})
	}
}
