package db

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"dgopher/internal/lists"
	"dgopher/internal/netproxy"
	"dgopher/internal/netproxy/proxytest"
	"dgopher/internal/sqltext"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"
	"dgopher/internal/testutil/optionalserver"
	"dgopher/internal/testutil/redisserver"
	"dgopher/internal/testutil/serverlock"
)

// The integration tests run against the servers of compose.yaml (see
// docs/development.md): go run ./tools/dev test --it -- ./internal/db/
func integration(t *testing.T) {
	t.Helper()
	if os.Getenv("DGOPHER_IT") == "" {
		t.Skip("set DGOPHER_IT=1 to run against the test servers")
	}
	// The packages' tests run in parallel processes: one at a time uses
	// the servers, as testutil.Integration has the others wait.
	serverlock.Lock(t)
}

// skipUnlessRunning skips the test when cfg is of a profile's server that
// is not running.
func skipUnlessRunning(t *testing.T, cfg Config) {
	t.Helper()
	optionalserver.SkipUnlessRunningAt(t, net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
}

var mariadbConfig = Config{Name: "mariadb", Engine: MariaDB, Host: "127.0.0.1", Port: 13307, User: "root", Password: "dgopher", Database: "shop"}
var tidbConfig = Config{Name: "tidb", Engine: TiDB, Host: "127.0.0.1", Port: 14000, User: "root", Password: "dgopher", Database: "shop"}
var cockroachdbConfig = Config{Name: "cockroachdb", Engine: CockroachDB, Host: "127.0.0.1", Port: 26257, User: "dgopher", Password: "dgopher", Database: "shop"}
var yugabytedbConfig = Config{Name: "yugabytedb", Engine: YugabyteDB, Host: "127.0.0.1", Port: 15433, User: "yugabyte", Password: "dgopher", Database: "shop"}
var sqlserverConfig = Config{Name: "sqlserver", Engine: SQLServer, Host: "127.0.0.1", Port: 11433, User: "sa", Password: "Dgopher-1", Database: "shop"}
var timescaledbConfig = Config{Name: "timescaledb", Engine: TimescaleDB, Host: "127.0.0.1", Port: 15434, User: "postgres", Password: "dgopher", Database: "shop"}

type fixture struct {
	cfg    Config
	schema string
	setup  []string
	sleep  string // a statement that runs for seconds
}

func fixtures(t *testing.T) []fixture {
	dir := t.TempDir()
	sqliteFile := filepath.Join(dir, "shop.sqlite")
	os.WriteFile(sqliteFile, nil, 0o600)
	duckFile := filepath.Join(dir, "shop.duckdb")
	common := []string{
		`CREATE TABLE customers (id INTEGER PRIMARY KEY, name VARCHAR(100) NOT NULL, email VARCHAR(200), note TEXT)`,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER, total DECIMAL(10,2), FOREIGN KEY (customer_id) REFERENCES customers (id))`,
		`CREATE INDEX orders_customer ON orders (customer_id)`,
		`CREATE VIEW big_orders AS SELECT * FROM orders WHERE total > 100`,
		`INSERT INTO customers VALUES (1, 'Ada', 'ada@example.com', NULL), (2, 'Grace', 'grace@example.com', 'line one
line two'), (3, 'Linus', NULL, NULL)`,
		`INSERT INTO orders VALUES (1, 1, 99.50), (2, 1, 250.00), (3, 2, 12.00)`,
	}
	fs := []fixture{
		{
			cfg:    Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"},
			schema: "it",
			setup:  append([]string{`DROP SCHEMA IF EXISTS it CASCADE`, `CREATE SCHEMA it`, `SET search_path = it`}, common...),
			sleep:  `SELECT pg_sleep(10)`,
		},
		{
			cfg:    cockroachdbConfig,
			schema: "it",
			setup:  append([]string{`DROP SCHEMA IF EXISTS it CASCADE`, `CREATE SCHEMA it`, `SET search_path = it`}, common...),
			sleep:  `SELECT pg_sleep(10)`,
		},
		{
			cfg:    yugabytedbConfig,
			schema: "it",
			setup:  append([]string{`DROP SCHEMA IF EXISTS it CASCADE`, `CREATE SCHEMA it`, `SET search_path = it`}, common...),
			sleep:  `SELECT pg_sleep(10)`,
		},
		{
			cfg:    timescaledbConfig,
			schema: "it",
			setup:  append([]string{`DROP SCHEMA IF EXISTS it CASCADE`, `CREATE SCHEMA it`, `SET search_path = it`}, common...),
			sleep:  `SELECT pg_sleep(10)`,
		},
		{
			cfg:    Config{Name: "mysql", Engine: MySQL, Host: "127.0.0.1", Port: 13306, User: "root", Password: "dgopher", Database: "shop"},
			schema: "shop",
			setup:  append([]string{`DROP VIEW IF EXISTS big_orders`, `DROP TABLE IF EXISTS orders`, `DROP TABLE IF EXISTS customers`}, common...),
			sleep:  `SELECT SLEEP(10)`,
		},
		{
			cfg:    mariadbConfig,
			schema: "shop",
			setup:  append([]string{`DROP VIEW IF EXISTS big_orders`, `DROP TABLE IF EXISTS orders`, `DROP TABLE IF EXISTS customers`}, common...),
			sleep:  `SELECT SLEEP(10)`,
		},
		{
			cfg:    tidbConfig,
			schema: "shop",
			setup:  append([]string{`DROP VIEW IF EXISTS big_orders`, `DROP TABLE IF EXISTS orders`, `DROP TABLE IF EXISTS customers`}, common...),
			sleep:  `SELECT SLEEP(10)`,
		},
		{
			cfg:    Config{Name: "ch", Engine: ClickHouse, Host: "127.0.0.1", Port: 19000, User: "default", Password: "dgopher", Database: "default"},
			schema: "it",
			setup: []string{
				`DROP DATABASE IF EXISTS it`, `CREATE DATABASE it`,
				`CREATE TABLE it.customers (id UInt32, name String, email Nullable(String), note Nullable(String)) ENGINE = MergeTree ORDER BY id`,
				`CREATE TABLE it.orders (id UInt32, customer_id UInt32, total Decimal(10,2), INDEX by_customer customer_id TYPE minmax GRANULARITY 1) ENGINE = MergeTree ORDER BY id`,
				`CREATE VIEW it.big_orders AS SELECT * FROM it.orders WHERE total > 100`,
				`INSERT INTO it.customers VALUES (1, 'Ada', 'ada@example.com', NULL), (2, 'Grace', 'grace@example.com', 'line one\nline two'), (3, 'Linus', NULL, NULL)`,
				`INSERT INTO it.orders VALUES (1, 1, 99.50), (2, 1, 250.00), (3, 2, 12.00)`,
			},
			sleep: `SELECT sleepEachRow(1) FROM numbers(10) SETTINGS max_block_size = 1, function_sleep_max_microseconds_per_block = 0`,
		},
		{
			cfg:    Config{Name: "sqlite", Engine: SQLite, Database: sqliteFile},
			schema: "main",
			setup:  common,
			sleep:  `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c) SELECT max(x) FROM c`,
		},
	}
	fs = append(fs, fixture{
		cfg:    sqlserverConfig,
		schema: "it",
		setup: []string{
			`DROP VIEW IF EXISTS it.big_orders`, `DROP TABLE IF EXISTS it.orders`, `DROP TABLE IF EXISTS it.customers`,
			`IF SCHEMA_ID('it') IS NULL EXEC('CREATE SCHEMA it')`,
			`CREATE TABLE it.customers (id INTEGER PRIMARY KEY, name VARCHAR(100) NOT NULL, email VARCHAR(200), note NVARCHAR(MAX))`,
			`CREATE TABLE it.orders (id INTEGER PRIMARY KEY, customer_id INTEGER, total DECIMAL(10,2), FOREIGN KEY (customer_id) REFERENCES it.customers (id))`,
			`CREATE INDEX orders_customer ON it.orders (customer_id)`,
			`CREATE VIEW it.big_orders AS SELECT * FROM it.orders WHERE total > 100`,
			`INSERT INTO it.customers VALUES (1, 'Ada', 'ada@example.com', NULL), (2, 'Grace', 'grace@example.com', N'line one
line two'), (3, 'Linus', NULL, NULL)`,
			`INSERT INTO it.orders VALUES (1, 1, 99.50), (2, 1, 250.00), (3, 2, 12.00)`,
		},
		sleep: `WAITFOR DELAY '00:00:10'`,
	}, fixture{
		// The test tables' names are quoted, in lower case, as the tests
		// name them; Oracle folds unquoted names to upper case.
		cfg:    oracleConfig,
		schema: "DGOPHER",
		setup: []string{
			`DROP VIEW IF EXISTS "big_orders"`, `DROP TABLE IF EXISTS "orders"`, `DROP TABLE IF EXISTS "customers"`,
			`CREATE TABLE "customers" ("id" INTEGER PRIMARY KEY, "name" VARCHAR2(100) NOT NULL, "email" VARCHAR2(200), "note" CLOB)`,
			`CREATE TABLE "orders" ("id" INTEGER PRIMARY KEY, "customer_id" INTEGER, "total" NUMBER(10,2), FOREIGN KEY ("customer_id") REFERENCES "customers" ("id"))`,
			`CREATE INDEX "orders_customer" ON "orders" ("customer_id")`,
			`CREATE VIEW "big_orders" AS SELECT * FROM "orders" WHERE "total" > 100`,
			`INSERT INTO "customers" VALUES (1, 'Ada', 'ada@example.com', NULL)`,
			`INSERT INTO "customers" VALUES (2, 'Grace', 'grace@example.com', 'line one
line two')`,
			`INSERT INTO "customers" VALUES (3, 'Linus', NULL, NULL)`,
			`INSERT INTO "orders" VALUES (1, 1, 99.50)`, `INSERT INTO "orders" VALUES (2, 1, 250.00)`, `INSERT INTO "orders" VALUES (3, 2, 12.00)`,
		},
		// DBMS_SESSION.SLEEP does not answer a break; a query that works does.
		sleep: `SELECT COUNT(*) FROM all_objects a, all_objects b, all_objects c`,
	}, fixture{
		cfg:    Config{Name: "duck", Engine: DuckDB, Database: duckFile},
		schema: "main",
		setup:  common,
		sleep:  `SELECT count(*) FROM range(100000000000) a`,
	})
	return fs
}

func open(t *testing.T, f fixture) *DB {
	t.Helper()
	skipUnlessRunning(t, f.cfg)
	ctx := context.Background()
	if f.cfg.Engine == DuckDB {
		createDuck(t, f.cfg.Database)
	}
	d, err := Open(ctx, f.cfg, nil)
	if err != nil {
		t.Fatalf("open %s: %v", f.cfg.Name, err)
	}
	t.Cleanup(func() { d.Close() })
	s, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range f.setup {
		if _, err := s.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %s: %v", f.cfg.Name, q, err)
		}
	}
	return d
}

func createDuck(t *testing.T, path string) {
	if _, err := os.Stat(path); err == nil {
		return
	}
	cfg := Config{Name: "x", Engine: DuckDB, Database: ":memory:"}
	d, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("duckdb: %v", err)
	}
	defer d.Close()
	if _, err := d.SQL.Exec("ATTACH '" + path + "' AS created; DETACH created"); err != nil {
		t.Fatalf("create duckdb file: %v", err)
	}
}

func TestIntegrationSchema(t *testing.T) {
	integration(t)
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
	integration(t)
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
			if !strings.Contains(Display(rows[1][2]), "\n") || strings.Contains(Cell(rows[1][2], 100), "\n") {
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
	integration(t)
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
	integration(t)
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
	integration(t)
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

func TestIntegrationRedis(t *testing.T) {
	integration(t)
	rs := redisserver.Get(t)
	ctx := context.Background()
	k, err := OpenRedis(ctx, Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Database: "1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	for _, cmd := range [][]string{
		{"FLUSHDB"},
		{"SET", "user:1:name", "Ada", "EX", "3600"},
		{"HSET", "user:1", "name", "Ada", "lang", "en"},
		{"RPUSH", "queue:jobs", "a", "b", "c"},
		{"SADD", "tags", "x", "y"},
		{"ZADD", "scores", "1", "ada", "2", "grace"},
		{"XADD", "events", "*", "kind", "login"},
	} {
		if _, err := k.Do(ctx, cmd); err != nil {
			t.Fatal(cmd, err)
		}
	}

	keys := scanKeys(t, k, "*")
	if len(keys) != 6 {
		t.Fatalf("keys %v", keys)
	}
	info, err := k.Info(ctx, "user:1:name")
	if err != nil || info.Type != "string" || info.TTL <= 0 || info.Length != 3 {
		t.Fatalf("info %+v %v", info, err)
	}
	for key, typ := range map[string]string{"user:1": "hash", "queue:jobs": "list", "tags": "set", "scores": "zset", "events": "stream"} {
		items, _, _, err := k.ReadItems(ctx, key, typ, ItemsPos{}, 100)
		if err != nil || len(items) == 0 {
			t.Errorf("value of %s: %v %v", key, items, err)
		}
	}
	args, _ := SplitCommand(`SET "a b" 'c d'`)
	if len(args) != 3 || args[1] != "a b" || args[2] != "c d" {
		t.Fatalf("split %q", args)
	}
	v, err := k.Do(ctx, []string{"LRANGE", "queue:jobs", "0", "-1"})
	if err != nil || FormatReply(v) != "1) \"a\"\n2) \"b\"\n3) \"c\"" {
		t.Fatalf("reply %q %v", FormatReply(v), err)
	}
	if !k.IsReadOnly("get") || k.IsReadOnly("set") || k.IsReadOnly("flushall") || k.IsReadOnly("client", "kill") || !k.IsReadOnly("client", "list") {
		t.Error("read-only command flags")
	}
	if RiskOf([]string{"flushall"}) == "" || RiskOf([]string{"GET", "x"}) != "" {
		t.Error("risky commands")
	}
	if k.readOnly == nil || !k.readOnly["GET"] || k.readOnly["SET"] {
		t.Error("read-only flags not read from COMMAND")
	}
	if v, err := k.Do(ctx, []string{"GET", "missing"}); err != nil || FormatReply(v) != "(nil)" {
		t.Fatalf("missing key %q %v", FormatReply(v), err)
	}
	items, _, _, err := k.ReadItems(ctx, "events", "stream", ItemsPos{}, 10)
	if err != nil || len(items) != 1 || items[0].Value != "kind=login" {
		t.Fatalf("stream %+v %v", items, err)
	}
	items, _, _, err = k.ReadItems(ctx, "scores", "zset", ItemsPos{}, 10)
	if err != nil || len(items) != 2 || items[1].Value != "grace" || items[1].Score != 2 {
		t.Fatalf("zset %+v %v", items, err)
	}

	// Every type reads page by page to its end.
	for i := range 25 {
		n := strconv.Itoa(i)
		for _, cmd := range [][]string{{"RPUSH", "big:list", n}, {"HSET", "big:hash", "f" + n, n}, {"SADD", "big:set", n},
			{"ZADD", "big:zset", n, "m" + n}, {"XADD", "big:stream", "*", "n", n}} {
			if _, err := k.Do(ctx, cmd); err != nil {
				t.Fatal(cmd, err)
			}
		}
	}
	for key, typ := range map[string]string{"big:list": "list", "big:hash": "hash", "big:set": "set", "big:zset": "zset", "big:stream": "stream"} {
		seen := map[string]bool{}
		var pos ItemsPos
		for pages := 0; ; pages++ {
			if pages > 30 {
				t.Fatalf("%s: no end", typ)
			}
			items, next, done, err := k.ReadItems(ctx, key, typ, pos, 10)
			if err != nil {
				t.Fatal(typ, err)
			}
			for _, it := range items {
				seen[it.Name+"="+it.Value] = true
			}
			if pos = next; done {
				break
			}
		}
		if len(seen) != 25 {
			t.Errorf("%s: %d items read page by page, want 25", typ, len(seen))
		}
	}
	if s, err := k.ReadString(ctx, "user:1:name", 2); err != nil || s != "Ad" {
		t.Fatalf("a string's start: %q %v", s, err)
	}
	if !k.FieldExpiry() {
		t.Fatal("Redis 7.4 keeps hash fields' expiry")
	}
	if _, err := k.Do(ctx, []string{"HEXPIRE", "big:hash", "100", "FIELDS", "1", "f1"}); err != nil {
		t.Fatal(err)
	}
	ttls, err := k.FieldTTLs(ctx, "big:hash", []string{"f1", "f2", "gone"})
	if err != nil || ttls[0] <= 90*time.Second || ttls[1] != -1 || ttls[2] != -1 {
		t.Fatalf("field TTLs %v %v", ttls, err)
	}
}

// A blocking command typed in the console takes its own connection, so
// the key browser's reads on the shared one are not held behind it.
func TestIntegrationRedisBlockingConsole(t *testing.T) {
	integration(t)
	rs := redisserver.Get(t)
	ctx := context.Background()
	k, err := OpenRedis(ctx, Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Database: "3"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	k.Do(ctx, []string{"SET", "k", "v"})
	defer k.Do(ctx, []string{"DEL", "k"})
	done := make(chan error, 1)
	go func() {
		_, err := k.Do(ctx, []string{"BLPOP", "nothing-here", "2"})
		done <- err
	}()
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	if _, _, _, err := k.Scan(ctx, ScanPos{}, "*", "", 100); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Info(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("reads waited %v behind BLPOP", d)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationMySQLCountsMatchedRows(t *testing.T) {
	integration(t)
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

func TestIntegrationTLSPreferFallsBack(t *testing.T) {
	integration(t)
	rs := redisserver.Get(t)
	ctx := context.Background()
	ch, err := Open(ctx, Config{Name: "ch", Engine: ClickHouse, Host: "127.0.0.1", Port: 19000, User: "default", Password: "dgopher", TLS: TLSPrefer}, nil)
	if err != nil {
		t.Fatalf("ClickHouse prefer: %v", err)
	}
	ch.Close()
	k, err := OpenRedis(ctx, Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, TLS: TLSPrefer}, nil)
	if err != nil {
		t.Fatalf("Redis prefer: %v", err)
	}
	k.Close()
}

// A transaction lost while reading rows is reported, never replaced by a
// new connection on which a COMMIT would "succeed". On MySQL, whose cancel
// keeps the connection when its KILL QUERY works, the KILL is made to fail.
func TestIntegrationLostTransactionIsReported(t *testing.T) {
	integration(t)
	for _, f := range fixtures(t) {
		if f.cfg.Engine.Base() != MySQL && f.cfg.Engine.Base() != Postgres {
			continue
		}
		t.Run(f.cfg.Name, func(t *testing.T) {
			d := open(t, f)
			bg := context.Background()
			s, _ := d.Session(bg)
			defer s.Close()
			table := QualifiedName(d.Dialect, f.schema, "customers")
			if f.cfg.Engine.Base() == MySQL {
				s.Exec(bg, "SET SESSION cte_max_recursion_depth = 3000000")
				s.mysqlID = 1 << 40 // no such connection
			}
			if err := s.Begin(bg); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Exec(bg, "UPDATE "+table+" SET name = 'lost?' WHERE id = 1"); err != nil {
				t.Fatal(err)
			}
			big := "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000000) SELECT i FROM n"
			ctx, cancel := context.WithCancel(bg)
			c, err := s.Query(ctx, big)
			if err != nil {
				t.Fatal(err)
			}
			c.Fetch(10)
			cancel() // Esc while the rows come
			if f.cfg.Engine.Base() == MySQL {
				// The KILL failed, and the driver's context ended, which
				// drops the connection; the rows read on would otherwise
				// end first.
				<-c.watch.exited
			}
			c.Fetch(1000)
			err = s.Commit(bg)
			if err == nil {
				t.Fatal("COMMIT succeeded after the transaction was lost or aborted")
			}
			if !errors.Is(err, ErrTxLost) && !errors.Is(err, ErrTxFailed) {
				t.Fatalf("commit error %v", err)
			}
			var name string
			d.SQL.QueryRow("SELECT name FROM " + table + " WHERE id = 1").Scan(&name)
			if name == "lost?" {
				t.Fatal("the update was committed")
			}
		})
	}
}

// Text holding two statements is refused by the server, so a boundary the
// splitter missed cannot run a hidden statement.
func TestIntegrationPostgresRefusesMultiStatementExec(t *testing.T) {
	integration(t)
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
	integration(t)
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
	integration(t)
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

// A connection the server terminates with a transaction open reports the
// lost transaction, and the session no longer counts it as open.
func TestIntegrationTerminatedTransactionIsLost(t *testing.T) {
	integration(t)
	for _, c := range []struct {
		e            Engine
		session, end string
	}{
		{Postgres, "SELECT pg_backend_pid()", "SELECT pg_terminate_backend($1)"},
		{CockroachDB, "SHOW session_id", "CANCEL SESSION $1"},
		{YugabyteDB, "SELECT pg_backend_pid()", "SELECT pg_terminate_backend($1)"},
		{TimescaleDB, "SELECT pg_backend_pid()", "SELECT pg_terminate_backend($1)"},
	} {
		t.Run(string(c.e), func(t *testing.T) { terminatedTransactionIsLost(t, c.e, c.session, c.end) })
	}
}

func terminatedTransactionIsLost(t *testing.T, e Engine, session, end string) {
	f := fixtureOf(t, e)
	d := open(t, f)
	bg := context.Background()
	s, err := d.Session(bg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Begin(bg); err != nil {
		t.Fatal(err)
	}
	c, err := s.Query(bg, session)
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := c.Fetch(1)
	c.Close()
	if _, err := d.SQL.Exec(end, fmt.Sprint(rows[0][0])); err != nil {
		t.Fatal(err)
	}
	err = s.Commit(bg)
	if !errors.Is(err, ErrTxLost) {
		t.Fatalf("commit error %v, want ErrTxLost", err)
	}
	if s.Tx() != TxNone {
		t.Fatalf("Tx() = %v after the transaction was lost", s.Tx())
	}
}

// redisCluster is the test cluster of three masters (docs/development.md).
func redisCluster(rs redisserver.Servers) Config {
	return Config{Name: "cluster", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.ClusterPorts[0], Password: "dgopher",
		Redis: RedisConfig{Mode: RedisCluster, Nodes: redisserver.Address(rs.ClusterPorts[1])}}
}

// A Valkey cluster's database other than 0 holds its keys on every node,
// apart from database 0's; one the servers do not have says what they
// need.
func TestIntegrationValkeyClusterDatabase(t *testing.T) {
	integration(t)
	rs := redisserver.Get(t)
	if !rs.Valkey() {
		t.Skip("a Redis cluster has only database 0")
	}
	rs.RequireCluster(t)
	ctx := context.Background()
	cfg := redisCluster(rs)
	cfg.Database = "3"
	k, err := OpenRedis(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	// Keys in each of the three masters' slots.
	keys := []string{"dgopher-db3:a", "dgopher-db3:b", "dgopher-db3:c", "dgopher-db3:d"}
	for _, key := range keys {
		if _, err := k.Do(ctx, []string{"SET", key, "x"}); err != nil {
			t.Fatal(err)
		}
		defer k.Do(ctx, []string{"DEL", key})
	}
	if got := scanKeys(t, k, "dgopher-db3:*"); len(got) != len(keys) {
		t.Fatalf("database 3 has %v", got)
	}
	zero, err := OpenRedis(ctx, redisCluster(rs), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer zero.Close()
	if got := scanKeys(t, zero, "dgopher-db3:*"); len(got) != 0 {
		t.Fatalf("database 0 has database 3's keys: %v", got)
	}
	cfg.Database = "99"
	if _, err := OpenRedis(ctx, cfg, nil); err == nil || !strings.Contains(err.Error(), "cluster-databases") {
		t.Fatalf("database 99 of a cluster of 16: %v", err)
	}
}

// redisSentinel is the test Sentinel, watching the master (docs/development.md).
func redisSentinel(rs redisserver.Servers) Config {
	return Config{Name: "sentinel", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.SentinelPort, Password: "dgopher",
		Redis: RedisConfig{Mode: RedisSentinel, Master: "mymaster", SentinelPassword: "sentinelpw"}}
}

// scanKeys reads every key a pattern matches.
func scanKeys(t *testing.T, k *KV, match string) []string {
	t.Helper()
	var keys []string
	var pos ScanPos
	for {
		batch, next, done, err := k.Scan(context.Background(), pos, match, "", 100)
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, batch...)
		if pos = next; done {
			return keys
		}
	}
}

// A cluster's keys are spread over its masters: the browser scans them
// all, and the console reaches a key wherever it is.
func TestIntegrationRedisCluster(t *testing.T) {
	integration(t)
	rs := redisserver.Get(t)
	rs.RequireCluster(t)
	ctx := context.Background()
	testCluster(t, ctx, redisCluster(rs), nil)

	standalone := Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Redis: RedisConfig{Mode: RedisCluster}}
	if _, err := OpenRedis(ctx, standalone, nil); err == nil || !strings.Contains(err.Error(), "not a node of a cluster") {
		t.Fatalf("a single server opened as a cluster: %v", err)
	}
	// A Valkey cluster's databases: TestIntegrationValkeyClusterDatabase.
	if !rs.Valkey() {
		other := redisCluster(rs)
		other.Database = "1"
		if _, err := OpenRedis(ctx, other, nil); err == nil || !strings.Contains(err.Error(), "only database 0") {
			t.Fatalf("a cluster's database 1: %v", err)
		}
	}
}

// Through an SSH server, every node of a cluster is reached, the nodes it
// redirects to included.
func TestIntegrationRedisClusterThroughSSH(t *testing.T) {
	integration(t)
	rs := redisserver.Get(t)
	rs.RequireCluster(t)
	s := sshtest.Start(t, "secret", nil)
	known := filepath.Join(t.TempDir(), "known_hosts")
	if err := sshtunnel.Trust(known, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	cfg := redisCluster(rs)
	cfg.Redis.Nodes = "" // one address: the others come from the cluster
	cfg.SSH = SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "tester", Password: "secret"}
	testCluster(t, context.Background(), cfg, []string{known})
}

func testCluster(t *testing.T, ctx context.Context, cfg Config, known []string) {
	t.Helper()
	k, err := OpenRedis(ctx, cfg, known)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	const n = 300
	for i := range n {
		if _, err := k.Do(ctx, []string{"SET", fmt.Sprintf("dgopher-it:%d", i), strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		for i := range n {
			k.Do(ctx, []string{"DEL", fmt.Sprintf("dgopher-it:%d", i)})
		}
	}()
	if keys := scanKeys(t, k, "dgopher-it:*"); len(keys) != n {
		t.Fatalf("scanned %d keys of %d", len(keys), n)
	}
	if size, err := k.DBSize(ctx); err != nil || size < n {
		t.Fatalf("size %d: %v", size, err)
	}
	for _, i := range []int{0, 1, 2, 299} {
		v, err := k.Do(ctx, []string{"GET", fmt.Sprintf("dgopher-it:%d", i)})
		if err != nil || v != strconv.Itoa(i) {
			t.Fatalf("GET %d: %v %v", i, v, err)
		}
	}
	if info, err := k.Info(ctx, "dgopher-it:7"); err != nil || info.Type != "string" {
		t.Fatalf("info %+v: %v", info, err)
	}
}

// Through Sentinel the connection reaches the master it names, logging in
// to the sentinels with their own password, which no error shows.
func TestIntegrationRedisSentinel(t *testing.T) {
	integration(t)
	rs := redisserver.Get(t)
	rs.RequireSentinel(t)
	ctx := context.Background()
	cfg := redisSentinel(rs)
	k, err := OpenRedis(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if _, err := k.Do(ctx, []string{"SET", "dgopher-it", "via sentinel"}); err != nil {
		t.Fatal(err)
	}
	defer k.Do(ctx, []string{"DEL", "dgopher-it"})
	info, err := k.Do(ctx, []string{"INFO", "server"})
	if err != nil || !strings.Contains(fmt.Sprint(info), "tcp_port:"+strconv.Itoa(rs.MasterPort)) {
		t.Fatalf("not on the master: %v", err)
	}

	wrong := cfg
	wrong.Redis.SentinelPassword = "wrong-sentinel-secret"
	if _, err := OpenRedis(ctx, wrong, nil); err == nil || strings.Contains(err.Error(), "wrong-sentinel-secret") {
		t.Fatalf("a wrong sentinel password: %v", err)
	}
	unnamed := cfg
	unnamed.Redis.Master = ""
	if _, err := OpenRedis(ctx, unnamed, nil); err == nil || !strings.Contains(err.Error(), "name of the master") {
		t.Fatalf("no master name: %v", err)
	}
}

// An account made, granted, listed, taken back and dropped on each
// server; one made with a password logs in with it, which on PostgreSQL
// proves the verifier hashed here.
func TestIntegrationUsers(t *testing.T) {
	integration(t)
	ctx := context.Background()
	for _, c := range []struct {
		cfg    Config
		schema string
		table  string
	}{
		{Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"}, "public", "it_users"},
		{Config{Name: "my", Engine: MySQL, Host: "127.0.0.1", Port: 13306, User: "root", Password: "dgopher", Database: "shop"}, "shop", "it_users"},
		{mariadbConfig, "shop", "it_users"},
		{tidbConfig, "shop", "it_users"},
		{cockroachdbConfig, "public", "it_users"},
		{yugabytedbConfig, "public", "it_users"},
		{timescaledbConfig, "public", "it_users"},
		{sqlserverConfig, "dbo", "it_users"},
		{Config{Name: "ch", Engine: ClickHouse, Host: "127.0.0.1", Port: 19000, User: "default", Password: "dgopher"}, "default", "it_users"},
		// As SYSTEM, who makes users.
		{oracleSystemConfig, "DGOPHER", "it_users"},
	} {
		t.Run(string(c.cfg.Engine), func(t *testing.T) {
			skipUnlessRunning(t, c.cfg)
			d, err := Open(ctx, c.cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			table := QualifiedName(d.Dialect, c.schema, c.table)
			create := "CREATE TABLE " + table + " (id int)"
			if c.cfg.Engine == ClickHouse {
				create += " ENGINE = Memory"
			}
			ada := Account{Name: "dgopher_it_ada"}
			if c.cfg.Engine.Base() == MySQL {
				ada.Host = "%"
			}
			if c.cfg.Engine == Oracle {
				ada.Name = "DGOPHER_IT_ADA" // as Oracle keeps the name made
			}
			cleanup := func() {
				for _, q := range DropAccountSQL(d.Dialect, ada) {
					d.SQL.ExecContext(ctx, q)
				}
				d.SQL.ExecContext(ctx, "DROP TABLE IF EXISTS "+table)
			}
			cleanup()
			defer cleanup()
			stmt, err := CreateAccountSQL(d.Dialect, NewAccount{Account: ada, Password: "Correct-Horse-1"})
			if err != nil {
				t.Fatal(err)
			}
			grants, err := GrantSQL(d.Dialect, []string{"SELECT"}, c.schema, c.table, ada)
			if err != nil {
				t.Fatal(err)
			}
			mustExec(t, d, append([]string{create, stmt}, grants...)...)
			if c.cfg.Engine == Oracle {
				// A user logs in once granted CREATE SESSION, which CONNECT holds.
				mustExec(t, d, GrantRoleSQL(d.Dialect, Account{Name: "CONNECT", Role: true}, ada))
			}
			accounts, err := ListAccounts(ctx, d.Dialect, d.SQL)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, a := range accounts {
				found = found || a.Name == ada.Name
			}
			if !found {
				t.Fatalf("%s not listed in %+v", ada.Name, accounts)
			}
			privs, err := AccountPrivileges(ctx, d.Dialect, d.SQL, ada)
			if err != nil {
				t.Fatal(err)
			}
			var revoke string
			for _, p := range privs {
				if strings.Contains(p.Text, "SELECT") && strings.Contains(p.Text, c.table) {
					revoke = p.Revoke
				}
			}
			if revoke == "" {
				t.Fatalf("no SELECT on %s in %+v", c.table, privs)
			}
			// The new account logs in with its password, and reads.
			as := c.cfg
			as.User, as.Password = ada.Name, "Correct-Horse-1"
			login, err := Open(ctx, as, nil)
			if err != nil {
				t.Fatalf("logging in as the new account: %v", err)
			}
			var n int
			err = login.SQL.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n)
			login.Close()
			if err != nil {
				t.Fatalf("reading as the new account: %v", err)
			}
			if _, err := d.SQL.ExecContext(ctx, revoke); err != nil {
				t.Fatal(revoke, err)
			}
			// Dropped although it still holds USAGE on the schema, on
			// PostgreSQL.
			mustExec(t, d, DropAccountSQL(d.Dialect, ada)...)
		})
	}
}

// postgresItems makes one item of each kind PostgreSQL lists, and
// postgresItemDrops drops each by its label.
var postgresItems = []string{"DROP SCHEMA IF EXISTS it_items CASCADE", "CREATE SCHEMA it_items",
	"CREATE FUNCTION it_items.twice(a int) RETURNS int LANGUAGE sql AS 'SELECT a * 2'",
	"CREATE FUNCTION it_items.twice(a text) RETURNS text LANGUAGE sql AS 'SELECT a || a'",
	"CREATE PROCEDURE it_items.noop() LANGUAGE sql AS 'SELECT 1'",
	"CREATE TABLE it_items.events (id int, at date) PARTITION BY RANGE (at)",
	"CREATE TABLE it_items.events_2026 PARTITION OF it_items.events FOR VALUES FROM ('2026-01-01') TO ('2027-01-01')",
	"CREATE FUNCTION it_items.stamp() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
	"CREATE TABLE it_items.t (id int)",
	"CREATE TRIGGER stamped BEFORE INSERT ON it_items.t FOR EACH ROW EXECUTE FUNCTION it_items.stamp()",
	"CREATE SEQUENCE it_items.counter START 10 INCREMENT 5",
	"CREATE TYPE it_items.mood AS ENUM ('sad', 'it''s ok')",
	"CREATE DOMAIN it_items.positive AS int NOT NULL CHECK (VALUE > 0)",
	"CREATE TYPE it_items.pair AS (a int, b text)",
	"CREATE TYPE it_items.floats AS RANGE (subtype = float8)",
}

var postgresItemDrops = map[string]string{
	"twice(a integer)": "DROP FUNCTION it_items.twice(int)", "twice(a text)": "DROP FUNCTION it_items.twice(text)",
	"noop()": "DROP PROCEDURE it_items.noop()", "events_2026": "DROP TABLE it_items.events_2026",
	"stamped on t": "DROP TRIGGER stamped ON it_items.t", "counter": "DROP SEQUENCE it_items.counter",
	"mood": "DROP TYPE it_items.mood", "positive": "DROP DOMAIN it_items.positive",
	"pair": "DROP TYPE it_items.pair", "floats": "DROP TYPE it_items.floats",
}

// Each item a schema lists has a definition that makes it again: dropped,
// then made from its definition, it is listed as before.
func TestIntegrationItems(t *testing.T) {
	integration(t)
	ctx := context.Background()
	for _, c := range []struct {
		cfg    Config
		schema string
		setup  []string
		// drop drops an item for its definition to make it again, by its
		// label.
		drop map[string]string
	}{
		{Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"}, "it_items",
			postgresItems, postgresItemDrops},
		{yugabytedbConfig, "it_items", postgresItems, postgresItemDrops},
		{timescaledbConfig, "it_items", postgresItems, postgresItemDrops},
		{Config{Name: "my", Engine: MySQL, Host: "127.0.0.1", Port: 13306, User: "root", Password: "dgopher", Database: "shop"}, "shop",
			[]string{"DROP TABLE IF EXISTS it_items_t", "CREATE TABLE it_items_t (id int)",
				"DROP FUNCTION IF EXISTS it_twice", "CREATE FUNCTION it_twice(a int) RETURNS int DETERMINISTIC RETURN a * 2",
				"DROP PROCEDURE IF EXISTS it_noop", "CREATE PROCEDURE it_noop() BEGIN SELECT 1; END",
				"CREATE TRIGGER it_stamp BEFORE INSERT ON it_items_t FOR EACH ROW SET NEW.id = NEW.id + 1",
				"DROP EVENT IF EXISTS it_tick", "CREATE EVENT it_tick ON SCHEDULE EVERY 1 DAY DISABLE DO SELECT 1",
			},
			map[string]string{"it_twice()": "DROP FUNCTION it_twice", "it_noop()": "DROP PROCEDURE it_noop",
				"it_stamp on it_items_t": "DROP TRIGGER it_stamp", "it_tick": "DROP EVENT it_tick"}},
		{mariadbConfig, "shop",
			[]string{"DROP TABLE IF EXISTS it_items_t", "CREATE TABLE it_items_t (id int)",
				"DROP FUNCTION IF EXISTS it_twice", "CREATE FUNCTION it_twice(a int) RETURNS int DETERMINISTIC RETURN a * 2",
				"DROP PROCEDURE IF EXISTS it_noop", "CREATE PROCEDURE it_noop() BEGIN SELECT 1; END",
				"CREATE TRIGGER it_stamp BEFORE INSERT ON it_items_t FOR EACH ROW SET NEW.id = NEW.id + 1",
				"DROP EVENT IF EXISTS it_tick", "CREATE EVENT it_tick ON SCHEDULE EVERY 1 DAY DISABLE DO SELECT 1",
				"DROP SEQUENCE IF EXISTS it_counter", "CREATE SEQUENCE it_counter START WITH 10 INCREMENT BY 5",
			},
			map[string]string{"it_twice()": "DROP FUNCTION it_twice", "it_noop()": "DROP PROCEDURE it_noop",
				"it_stamp on it_items_t": "DROP TRIGGER it_stamp", "it_tick": "DROP EVENT it_tick", "it_counter": "DROP SEQUENCE it_counter"}},
		// TiDB has no routines, triggers or events.
		{tidbConfig, "shop",
			[]string{"DROP SEQUENCE IF EXISTS it_counter", "CREATE SEQUENCE it_counter START WITH 10 INCREMENT BY 5"},
			map[string]string{"it_counter": "DROP SEQUENCE it_counter"}},
		// CockroachDB has no domains, range types or partitions as tables.
		{cockroachdbConfig, "it_items",
			[]string{"DROP SCHEMA IF EXISTS it_items CASCADE", "CREATE SCHEMA it_items",
				"CREATE FUNCTION it_items.twice(a int) RETURNS int LANGUAGE sql AS 'SELECT a * 2'",
				"CREATE FUNCTION it_items.twice(a text) RETURNS text LANGUAGE sql AS 'SELECT a || a'",
				"CREATE PROCEDURE it_items.noop() LANGUAGE sql AS 'SELECT 1'",
				"CREATE FUNCTION it_items.stamp() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
				"CREATE TABLE it_items.t (id int)",
				"CREATE TRIGGER stamped BEFORE INSERT ON it_items.t FOR EACH ROW EXECUTE FUNCTION it_items.stamp()",
				"CREATE SEQUENCE it_items.counter START 10 INCREMENT 5",
				"CREATE TYPE it_items.mood AS ENUM ('sad', 'it''s ok')",
				"CREATE TYPE it_items.pair AS (a int, b text)",
			},
			map[string]string{
				"twice(a int8)": "DROP FUNCTION it_items.twice(int)", "twice(a text)": "DROP FUNCTION it_items.twice(text)",
				"noop()": "DROP PROCEDURE it_items.noop()", "stamped on t": "DROP TRIGGER stamped ON it_items.t",
				"counter": "DROP SEQUENCE it_items.counter", "mood": "DROP TYPE it_items.mood", "pair": "DROP TYPE it_items.pair",
			}},
		{sqlserverConfig, "dbo",
			[]string{"DROP SYNONYM IF EXISTS it_alias", "DROP TABLE IF EXISTS it_items_t", "CREATE TABLE it_items_t (id int)",
				"DROP FUNCTION IF EXISTS it_twice", "CREATE FUNCTION it_twice(@a int) RETURNS int AS BEGIN RETURN @a * 2 END",
				"DROP PROCEDURE IF EXISTS it_noop", "CREATE PROCEDURE it_noop AS SELECT 1",
				"CREATE TRIGGER it_stamp ON it_items_t AFTER INSERT AS SET NOCOUNT ON",
				"DROP SEQUENCE IF EXISTS it_counter", "CREATE SEQUENCE it_counter START WITH 10 INCREMENT BY 5",
				"CREATE SYNONYM it_alias FOR dbo.it_items_t",
				"DROP TYPE IF EXISTS it_code", "CREATE TYPE it_code FROM nvarchar(10) NOT NULL",
				"DROP TYPE IF EXISTS it_rows", "CREATE TYPE it_rows AS TABLE (id int NOT NULL, label nvarchar(20) NULL)",
			},
			map[string]string{"it_twice(@a int)": "DROP FUNCTION it_twice", "it_noop()": "DROP PROCEDURE it_noop",
				"it_stamp on it_items_t": "DROP TRIGGER it_stamp", "it_counter": "DROP SEQUENCE it_counter",
				"it_alias": "DROP SYNONYM it_alias", "it_code": "DROP TYPE it_code", "it_rows": "DROP TYPE it_rows"}},
		// Oracle folds the unquoted names to upper case.
		{oracleConfig, "DGOPHER",
			[]string{"DROP TABLE IF EXISTS it_items_t", "CREATE TABLE it_items_t (id NUMBER)",
				"CREATE OR REPLACE FUNCTION it_twice(a NUMBER) RETURN NUMBER IS BEGIN RETURN a * 2; END;",
				"CREATE OR REPLACE PROCEDURE it_noop AS BEGIN NULL; END;",
				"CREATE OR REPLACE PACKAGE it_pkg AS FUNCTION f RETURN NUMBER; END;",
				"CREATE OR REPLACE PACKAGE BODY it_pkg AS FUNCTION f RETURN NUMBER IS BEGIN RETURN 1; END; END;",
				"CREATE OR REPLACE TRIGGER it_stamp BEFORE INSERT ON it_items_t FOR EACH ROW BEGIN :new.id := :new.id + 1; END;",
				"DROP SEQUENCE IF EXISTS it_counter", "CREATE SEQUENCE it_counter START WITH 10 INCREMENT BY 5",
				"CREATE OR REPLACE SYNONYM it_alias FOR it_items_t",
				"CREATE OR REPLACE TYPE it_pair AS OBJECT (a NUMBER, b VARCHAR2(10))",
			},
			map[string]string{"IT_TWICE(A NUMBER)": "DROP FUNCTION it_twice", "IT_NOOP()": "DROP PROCEDURE it_noop",
				"IT_PKG": "DROP PACKAGE it_pkg", "IT_STAMP on IT_ITEMS_T": "DROP TRIGGER it_stamp", "IT_COUNTER": "DROP SEQUENCE it_counter",
				"IT_ALIAS": "DROP SYNONYM it_alias", "IT_PAIR": "DROP TYPE it_pair"}},
		{Config{Name: "lite", Engine: SQLite, Database: filepath.Join(t.TempDir(), "items.sqlite")}, "main",
			[]string{"CREATE TABLE t (id int)", "CREATE TRIGGER stamp AFTER INSERT ON t BEGIN UPDATE t SET id = id + 1 WHERE rowid = NEW.rowid; END"},
			map[string]string{"stamp on t": "DROP TRIGGER stamp"}},
		{Config{Name: "duck", Engine: DuckDB, Database: ":memory:"}, "main",
			[]string{"CREATE MACRO add1(a) AS a + 1", "CREATE MACRO three() AS TABLE SELECT 3 AS x", "CREATE SEQUENCE counter START 5",
				"CREATE TYPE mood AS ENUM ('sad', 'it''s ok')"},
			map[string]string{"add1(a)": "DROP MACRO add1", "three()": "DROP MACRO TABLE three", "counter": "DROP SEQUENCE counter", "mood": "DROP TYPE mood"}},
		{Config{Name: "ch", Engine: ClickHouse, Host: "127.0.0.1", Port: 19000, User: "default", Password: "dgopher"}, "default",
			[]string{"DROP TABLE IF EXISTS it_items_p", "CREATE TABLE it_items_p (id UInt64, v UInt64) ENGINE = MergeTree ORDER BY id",
				"ALTER TABLE it_items_p ADD PROJECTION by_v (SELECT * ORDER BY v)"},
			map[string]string{"by_v on it_items_p": "ALTER TABLE it_items_p DROP PROJECTION by_v"}},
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
			s, err := d.Session(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			for _, q := range c.setup {
				if _, err := s.Exec(ctx, q); err != nil {
					t.Fatal(q, err)
				}
			}
			list := func() map[string]Item {
				items, err := d.Dialect.Items(ctx, d.SQL, c.schema)
				if err != nil {
					t.Fatal(err)
				}
				out := map[string]Item{}
				for _, it := range items {
					out[it.Label()] = it
				}
				return out
			}
			items := list()
			for label, drop := range c.drop {
				it, ok := items[label]
				if !ok {
					t.Fatalf("no %s among %v", label, items)
				}
				def, err := d.Dialect.ItemDDL(ctx, d.SQL, it)
				if err != nil {
					t.Fatalf("%s: %v", label, err)
				}
				run := []string{drop, def}
				if c.cfg.Engine == Oracle {
					// A package's spec and body, and a trigger and its ALTER
					// TRIGGER … ENABLE, are statements of their own, which
					// Oracle runs one at a time.
					run = []string{drop}
					for _, st := range sqltext.SplitWith(def, sqltext.Oracle, sqltext.SplitOptions{}) {
						run = append(run, st.Text)
					}
				}
				for _, q := range run {
					if _, err := s.Exec(ctx, q); err != nil {
						t.Fatalf("%s: %s: %v", label, q, err)
					}
				}
				if _, ok := list()[label]; !ok {
					t.Fatalf("%s is not made again by\n%s", label, def)
				}
			}
		})
	}
}

// A table and one of its columns rename on every engine.
func TestIntegrationRename(t *testing.T) {
	integration(t)
	ctx := context.Background()
	for _, c := range []struct {
		cfg    Config
		schema string
	}{
		{Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"}, "public"},
		{Config{Name: "my", Engine: MySQL, Host: "127.0.0.1", Port: 13306, User: "root", Password: "dgopher", Database: "shop"}, "shop"},
		{mariadbConfig, "shop"},
		{tidbConfig, "shop"},
		{cockroachdbConfig, "public"},
		{yugabytedbConfig, "public"},
		{timescaledbConfig, "public"},
		{sqlserverConfig, "dbo"},
		{Config{Name: "lite", Engine: SQLite, Database: filepath.Join(t.TempDir(), "r.sqlite")}, "main"},
		{Config{Name: "duck", Engine: DuckDB, Database: ":memory:"}, "main"},
		{Config{Name: "ch", Engine: ClickHouse, Host: "127.0.0.1", Port: 19000, User: "default", Password: "dgopher"}, "default"},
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
			old, renamed := QualifiedName(d.Dialect, c.schema, "it_rename"), QualifiedName(d.Dialect, c.schema, "it_renamed")
			create := "CREATE TABLE " + old + " (" + QuoteIfNeeded(d.Dialect, "a") + " int)"
			if c.cfg.Engine == ClickHouse {
				create += " ENGINE = Memory"
			}
			mustExec(t, d, "DROP TABLE IF EXISTS "+old, "DROP TABLE IF EXISTS "+renamed, create)
			defer d.SQL.ExecContext(ctx, "DROP TABLE IF EXISTS "+renamed)
			table, err := RenameObjectSQL(d.Dialect, Object{Schema: c.schema, Name: "it_rename", Kind: KindTable}, "it_renamed")
			if err != nil {
				t.Fatal(err)
			}
			mustExec(t, d, table, RenameColumnSQL(d.Dialect, c.schema, "it_renamed", "a", "b"))
			cols, err := d.Dialect.Columns(ctx, d.SQL, c.schema, "it_renamed")
			if err != nil || len(cols) != 1 || cols[0].Name != "b" {
				t.Fatalf("columns %+v: %v", cols, err)
			}
		})
	}
}

// A search finds tables, views and columns by name in any schema, and
// views by their query when definitions are searched.
func TestIntegrationSearch(t *testing.T) {
	integration(t)
	ctx := context.Background()
	for _, c := range []struct {
		cfg    Config
		schema string
	}{
		{Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"}, "public"},
		{Config{Name: "my", Engine: MySQL, Host: "127.0.0.1", Port: 13306, User: "root", Password: "dgopher", Database: "shop"}, "shop"},
		{mariadbConfig, "shop"},
		{tidbConfig, "shop"},
		{cockroachdbConfig, "public"},
		{yugabytedbConfig, "public"},
		{timescaledbConfig, "public"},
		{sqlserverConfig, "dbo"},
		{Config{Name: "lite", Engine: SQLite, Database: filepath.Join(t.TempDir(), "s.sqlite")}, "main"},
		{Config{Name: "duck", Engine: DuckDB, Database: ":memory:"}, "main"},
		{Config{Name: "ch", Engine: ClickHouse, Host: "127.0.0.1", Port: 19000, User: "default", Password: "dgopher"}, "default"},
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

// A table made from a design reads back as designed, and changes as the
// design does: columns renamed, retyped, defaulted, commented and added,
// indexes, keys and checks dropped and added, where the engine can.
func TestIntegrationTableDesign(t *testing.T) {
	integration(t)
	ctx := context.Background()
	for _, c := range []struct {
		cfg                 Config
		schema              string
		integer, big, text  string
		keys, indexes, more bool // foreign keys and checks; indexes; changing the key and checks later
	}{
		{Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"}, "public", "integer", "bigint", "text", true, true, true},
		{Config{Name: "my", Engine: MySQL, Host: "127.0.0.1", Port: 13306, User: "root", Password: "dgopher", Database: "shop"}, "shop", "int", "bigint", "varchar(50)", true, true, true},
		// MariaDB writes integers with their display width.
		{mariadbConfig, "shop", "int(11)", "bigint(20)", "varchar(50)", true, true, true},
		{tidbConfig, "shop", "int", "bigint", "varchar(50)", true, true, true},
		{cockroachdbConfig, "public", "int4", "bigint", "text", true, true, true},
		{yugabytedbConfig, "public", "integer", "bigint", "text", true, true, true},
		{timescaledbConfig, "public", "integer", "bigint", "text", true, true, true},
		{sqlserverConfig, "dbo", "int", "bigint", "nvarchar(50)", true, true, true},
		{Config{Name: "duck", Engine: DuckDB, Database: ":memory:"}, "main", "INTEGER", "BIGINT", "VARCHAR", false, true, false},
		{Config{Name: "ch", Engine: ClickHouse, Host: "127.0.0.1", Port: 19000, User: "default", Password: "dgopher"}, "default", "Int32", "Int64", "String", false, false, false},
		{oracleConfig, "DGOPHER", "NUMBER(10)", "NUMBER(19)", "VARCHAR2(50)", true, true, true},
	} {
		t.Run(string(c.cfg.Engine), func(t *testing.T) {
			skipUnlessRunning(t, c.cfg)
			d, err := Open(ctx, c.cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			parent := QualifiedName(d.Dialect, c.schema, "it_design_customers")
			drop := []string{"DROP TABLE IF EXISTS " + QualifiedName(d.Dialect, c.schema, "it_design"), "DROP TABLE IF EXISTS " + parent}
			for _, q := range drop {
				d.SQL.ExecContext(ctx, q)
			}
			defer func() {
				for _, q := range drop {
					d.SQL.ExecContext(ctx, q)
				}
			}()
			design := TableDesign{Schema: c.schema, Name: "it_design", Comment: "orders", Columns: []ColumnDesign{
				{Name: "id", Type: c.integer, PrimaryKey: true},
				{Name: "customer", Type: c.integer, Nullable: true},
				{Name: "qty", Type: c.integer, Default: "1"},
				{Name: "note", Type: c.text, Nullable: true, Comment: "free text"},
			}}
			if c.indexes {
				design.Indexes = []IndexDesign{{Name: "it_design_customer", Columns: []string{"customer"}}}
			}
			if c.keys {
				if _, err := d.SQL.ExecContext(ctx, "CREATE TABLE "+parent+" ("+QuoteIfNeeded(d.Dialect, "id")+" "+c.integer+" PRIMARY KEY)"); err != nil {
					t.Fatal(err)
				}
				design.ForeignKeys = []ForeignKeyDesign{{Name: "it_design_customer_fkey", Columns: []string{"customer"},
					RefSchema: c.schema, RefTable: "it_design_customers", RefColumns: []string{"id"}, OnDelete: "SET NULL"}}
				// Quoted where the engine folds names to another case, as
				// the design's columns are made.
				design.Checks = []CheckDesign{{Name: "it_design_qty", Expression: QuoteIfNeeded(d.Dialect, "qty") + " > 0"}}
			}
			ch, err := NewTableChange(d.Dialect, design)
			if err != nil {
				t.Fatal(err)
			}
			if ran, err := apply(t, d, ch); err != nil {
				t.Fatalf("%v:\n%s", err, strings.Join(ran, "\n"))
			}
			read := func() TableDesign {
				t.Helper()
				objs, err := d.Dialect.Objects(ctx, d.SQL, c.schema)
				if err != nil {
					t.Fatal(err)
				}
				i := slices.IndexFunc(objs, func(o Object) bool { return o.Name == "it_design" })
				if i < 0 {
					t.Fatal("no table")
				}
				got, err := ReadTableDesign(ctx, d, objs[i])
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			was := read()
			if len(was.Columns) != 4 || !was.Columns[0].PrimaryKey || was.Columns[0].Nullable || !was.Columns[1].Nullable ||
				!strings.Contains(was.Columns[2].Default, "1") || was.Columns[3].Comment != "free text" || was.Comment != "orders" {
				t.Fatalf("read %+v", was)
			}
			// TiDB keeps the index it made for the foreign key, which MySQL
			// drops once another index holds its columns.
			wantIndexes := []string{"it_design_customer"}
			if c.cfg.Engine == TiDB {
				wantIndexes = append(wantIndexes, "it_design_customer_fkey")
			}
			if c.indexes && !slices.Equal(lists.Map(was.Indexes, func(ix IndexDesign) string { return ix.Name }), wantIndexes) {
				t.Fatalf("indexes %+v", was.Indexes)
			}
			if c.keys && (len(was.ForeignKeys) != 1 || was.ForeignKeys[0].OnDelete != "SET NULL" || was.ForeignKeys[0].OnUpdate != "" ||
				len(was.Checks) != 1 || !strings.Contains(was.Checks[0].Expression, "qty")) {
				t.Fatalf("keys %+v, checks %+v", was.ForeignKeys, was.Checks)
			}
			if again, err := AlterTableChange(d.Dialect, was, clone(was)); err != nil || len(again.Steps) != 0 {
				t.Fatalf("an unchanged design changes: %v\n%s", err, again.Text())
			}

			now := clone(was)
			now.Columns[3].Name, now.Columns[3].Default = "remark", Literal(c.cfg.Engine, "none")
			now.Columns[2].Type, now.Columns[2].Comment = c.big, "how many"
			now.Columns[1].Nullable = c.cfg.Engine.Base() == MySQL // the others make it NOT NULL
			if c.cfg.Engine == ClickHouse {
				now.Columns[1].Default = "0" // which ClickHouse needs to take NULL away
			}
			now.Columns = append(now.Columns, ColumnDesign{Name: "placed", Type: c.text, Nullable: true})
			now.Comment = "the orders"
			if c.indexes {
				now.Indexes = []IndexDesign{{Name: "it_design_placed", Columns: []string{"placed"}, Unique: true}}
			}
			// TiDB cannot change a clustered primary key, as one integer
			// column's is (error 8200).
			newKey := c.more && c.cfg.Engine != TiDB
			if c.more {
				now.ForeignKeys = nil
				now.Checks = []CheckDesign{{Name: "it_design_qty_small", Expression: QuoteIfNeeded(d.Dialect, "qty") + " < 1000"}}
				now.Columns[2].PrimaryKey = newKey
			}
			ch, err = AlterTableChange(d.Dialect, was, now)
			if err != nil {
				t.Fatal(err)
			}
			if ran, err := apply(t, d, ch); err != nil {
				t.Fatalf("%v:\n%s", err, strings.Join(ran, "\n"))
			}
			after := read()
			names := lists.Map(after.Columns, func(col ColumnDesign) string { return col.Name })
			if !slices.Equal(names, []string{"id", "customer", "qty", "remark", "placed"}) || !strings.EqualFold(after.Columns[2].Type, c.big) ||
				after.Columns[2].Comment != "how many" || !strings.Contains(after.Columns[3].Default, "none") || after.Comment != "the orders" ||
				after.Columns[1].Nullable != (c.cfg.Engine.Base() == MySQL) {
				t.Fatalf("after %+v\n%s", after, ch.Text())
			}
			if c.indexes && (len(after.Indexes) != 1 || after.Indexes[0].Name != "it_design_placed" || !after.Indexes[0].Unique) {
				t.Fatalf("indexes %+v", after.Indexes)
			}
			if c.more && (len(after.ForeignKeys) != 0 || len(after.Checks) != 1 || after.Columns[2].PrimaryKey != newKey) {
				t.Fatalf("keys %+v, checks %+v, columns %+v", after.ForeignKeys, after.Checks, after.Columns)
			}
			if again, err := AlterTableChange(d.Dialect, after, clone(after)); err != nil || len(again.Steps) != 0 {
				t.Fatalf("an unchanged design changes: %v\n%s", err, again.Text())
			}
		})
	}
}

// PostgreSQL's enums are read from its catalog, by the type's name as
// format_type writes it.
func TestIntegrationPostgresEnum(t *testing.T) {
	integration(t)
	for _, cfg := range []Config{
		{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"},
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

// A connection goes through a SOCKS5 or HTTP proxy: to its server, or to
// its SSH host. MySQL, whose server speaks first, goes through HTTP.
func TestIntegrationThroughProxy(t *testing.T) {
	integration(t)
	rs := redisserver.Get(t)
	ctx := context.Background()
	socks := proxytest.SOCKS5(t, "proxy-user", "proxy-pass")
	web := proxytest.HTTP(t, "web-user", "web-pass")
	proxy := func(p netproxy.Config) ProxyConfig {
		return ProxyConfig{Kind: p.Kind, Host: p.Host, Port: p.Port, User: p.User, Password: p.Password}
	}
	pg := Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres", Proxy: proxy(socks)}
	my := Config{Name: "my", Engine: MySQL, Host: "127.0.0.1", Port: 13306, User: "root", Password: "dgopher", Database: "shop", Proxy: proxy(web)}
	for _, cfg := range []Config{pg, my} {
		d, err := Open(ctx, cfg, nil)
		if err != nil {
			t.Fatalf("%s: %v", cfg.Name, err)
		}
		if d.route == nil {
			t.Fatalf("%s connected without the proxy", cfg.Name)
		}
		if _, err := d.Database(ctx, "template1"); cfg.Engine == Postgres && err != nil {
			t.Fatalf("another database: %v", err)
		}
		d.Close()
	}
	wrong := pg
	wrong.Proxy.Password = "wrong-pass"
	if _, err := Open(ctx, wrong, nil); err == nil || strings.Contains(err.Error(), "wrong-pass") {
		t.Fatalf("a refused proxy login: %v", err)
	}

	s := sshtest.Start(t, "secret", nil)
	known := filepath.Join(t.TempDir(), "known_hosts")
	if err := sshtunnel.Trust(known, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	viaSSH := pg
	viaSSH.SSH = SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "tester", Password: "secret"}
	d, err := Open(ctx, viaSSH, []string{known})
	if err != nil {
		t.Fatal(err)
	}
	d.Close()

	k, err := OpenRedis(ctx, Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Proxy: proxy(socks)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if _, err := k.Do(ctx, []string{"PING"}); err != nil {
		t.Fatal(err)
	}
}

// fakeCLI puts a program named name first on PATH, which prints token
// and counts its runs in the file it returns.
func fakeCLI(t *testing.T, name, token string) string {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	script := "#!/bin/sh\necho run >> '" + runs + "'\necho '" + token + "'\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return runs
}

func countRuns(path string) int {
	data, _ := os.ReadFile(path)
	return strings.Count(string(data), "run")
}

// A cloud identity logs in with the token its CLI prints, made again for
// the connections opened once it is old.
func TestIntegrationCloudIdentity(t *testing.T) {
	integration(t)
	ctx := context.Background()
	runs := fakeCLI(t, "aws", "dgopher")
	// The token needs verify-full, which the test server's certificate
	// cannot pass: made by MySQL for itself, it names no host. Its
	// connections are opened as Open would, over unverified TLS.
	my := Config{Name: "my", Engine: MySQL, Host: "127.0.0.1", Port: 13306, User: "root", Database: "shop", TLS: TLSRequire, Identity: IdentityAWS}
	if err := my.Validate(); err == nil || !strings.Contains(err.Error(), "verify-full") {
		t.Fatalf("a token allowed over unverified TLS: %v", err)
	}
	d, err := openWith(ctx, my, endpoint{host: my.Host, port: my.Port, serverName: my.Host}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if n := countRuns(runs); n != 1 {
		t.Fatalf("the CLI ran %d times", n)
	}
	// A token past its reuse is made again for the next connection.
	tokens.Lock()
	for k, tok := range tokens.byCommand {
		tok.made = tok.made.Add(-tokenReuse)
		tokens.byCommand[k] = tok
	}
	tokens.Unlock()
	d.SQL.SetMaxIdleConns(0)
	if err := d.SQL.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	if n := countRuns(runs); n != 2 {
		t.Fatalf("the CLI ran %d times, not again for a new connection", n)
	}

	// PostgreSQL's test server has no TLS, which Validate asks for: its
	// connections are opened as Open would.
	pg := Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Database: "postgres", Identity: IdentityAWS, IdentityRegion: "eu-west-1"}
	fakeCLI(t, "aws", "dgopher")
	sqldb, err := openPostgres(pg, endpoint{host: pg.Host, port: pg.Port, serverName: pg.Host}, nil, wire{who: newSendsAs(pg), engine: pg.Engine})
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	if err := sqldb.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []TLSMode{TLSPrefer, TLSRequire} {
		if err := (&Config{Name: "x", Engine: Postgres, Host: "h", User: "u", Identity: IdentityAWS, TLS: mode}).Validate(); err == nil {
			t.Fatalf("a token allowed under %s", mode)
		}
	}
}

// Each engine's EXPLAIN, in the form Explain asks for, reads as a
// plan, and a scan of every row to keep few is advised against.
func TestIntegrationPlans(t *testing.T) {
	integration(t)
	ctx := context.Background()
	for _, c := range []struct {
		cfg    Config
		schema string
		setup  []string
		query  string
		advice string // what the advice holds, "" for none expected
		index  string // the one index the advice offers, as created; "" for any
	}{
		{Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"}, "public",
			[]string{"CREATE TABLE it_plan AS SELECT i AS id, i % 1000 AS g FROM generate_series(1, 20000) i", "ANALYZE it_plan"},
			"SELECT * FROM it_plan WHERE g = 5", "an index on (g)", ""},
		// A partitioned table: the index goes on it, not each partition.
		{Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"}, "public",
			[]string{"CREATE TABLE it_plan (id int, g int) PARTITION BY RANGE (id)",
				"CREATE TABLE it_plan_a PARTITION OF it_plan FOR VALUES FROM (0) TO (10001)",
				"CREATE TABLE it_plan_b PARTITION OF it_plan FOR VALUES FROM (10001) TO (20001)",
				"INSERT INTO it_plan SELECT i, i % 1000 FROM generate_series(1, 20000) i", "ANALYZE it_plan"},
			"SELECT * FROM it_plan WHERE g = 5", "an index on (g)", "CREATE INDEX it_plan_g_idx ON public.it_plan (g);"},
		{Config{Name: "my", Engine: MySQL, Host: "127.0.0.1", Port: 13306, User: "root", Password: "dgopher", Database: "shop"}, "shop",
			[]string{"CREATE TABLE it_plan (id int, g int)",
				"INSERT INTO it_plan WITH RECURSIVE r(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM r WHERE i < 1000) " +
					"SELECT r.i * 3 + k.i, r.i % 100 FROM r CROSS JOIN (SELECT 0 AS i UNION ALL SELECT 1 UNION ALL SELECT 2) k", "ANALYZE TABLE it_plan"},
			"SELECT * FROM it_plan WHERE g = 5", "table scan reads every row of it_plan", ""},
		{mariadbConfig, "shop",
			[]string{"CREATE TABLE it_plan (id int, g int)",
				"INSERT INTO it_plan WITH RECURSIVE r(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM r WHERE i < 1000) " +
					"SELECT r.i * 3 + k.i, r.i % 100 FROM r CROSS JOIN (SELECT 0 AS i UNION ALL SELECT 1 UNION ALL SELECT 2) k", "ANALYZE TABLE it_plan"},
			"SELECT * FROM it_plan WHERE g = 5", "table scan reads every row of it_plan", ""},
		{tidbConfig, "shop",
			[]string{"CREATE TABLE it_plan (id int, g int)",
				"INSERT INTO it_plan WITH RECURSIVE r(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM r WHERE i < 1000) " +
					"SELECT r.i * 3 + k.i, r.i % 100 FROM r CROSS JOIN (SELECT 0 AS i UNION ALL SELECT 1 UNION ALL SELECT 2) k", "ANALYZE TABLE it_plan"},
			"SELECT * FROM it_plan WHERE g = 5", "table scan reads every row of it_plan", ""},
		{cockroachdbConfig, "public",
			[]string{"CREATE TABLE it_plan AS SELECT i AS id, i % 1000 AS g FROM generate_series(1, 20000) i", "ANALYZE it_plan"},
			"SELECT * FROM it_plan WHERE g = 5", "full scan reads every row of it_plan", ""},
		{yugabytedbConfig, "public",
			[]string{"CREATE TABLE it_plan AS SELECT i AS id, i % 1000 AS g FROM generate_series(1, 20000) i", "ANALYZE it_plan"},
			"SELECT * FROM it_plan WHERE g = 5", "an index on (g)", ""},
		// A hypertable of four chunks, each read in full.
		{timescaledbConfig, "public",
			[]string{"CREATE TABLE it_plan (t timestamptz NOT NULL, id int, g int)",
				"SELECT create_hypertable('it_plan', by_range('t', interval '1 day'))",
				"INSERT INTO it_plan SELECT timestamptz '2026-01-01' + i * interval '15 seconds', i, i % 1000 FROM generate_series(1, 20000) i",
				"ANALYZE it_plan"},
			"SELECT * FROM it_plan WHERE g = 5", "an index on (g)", "CREATE INDEX it_plan_g_idx ON public.it_plan (g);"},
		{Config{Name: "lite", Engine: SQLite, Database: filepath.Join(t.TempDir(), "p.sqlite")}, "main",
			[]string{"CREATE TABLE it_plan (id INTEGER, g INTEGER)"},
			"SELECT * FROM it_plan WHERE g = 5 ORDER BY id", "SCAN reads every row of it_plan", ""},
		{Config{Name: "duck", Engine: DuckDB, Database: ":memory:"}, "main",
			[]string{"CREATE TABLE it_plan AS SELECT range AS id, range % 1000 AS g FROM range(20000)"},
			"SELECT g, count(*) FROM it_plan WHERE id > 5 GROUP BY g", "", ""},
		{Config{Name: "ch", Engine: ClickHouse, Host: "127.0.0.1", Port: 19000, User: "default", Password: "dgopher"}, "default",
			[]string{"CREATE TABLE it_plan (id UInt64, g UInt64) ENGINE = MergeTree ORDER BY id SETTINGS index_granularity = 1024",
				"INSERT INTO it_plan SELECT number, number % 1000 FROM numbers(20000)"},
			"SELECT * FROM it_plan WHERE g = 5", "all 20 granules of", ""},
		{sqlserverConfig, "dbo",
			[]string{"CREATE TABLE dbo.it_plan (id INT PRIMARY KEY, g INT)",
				"WITH n AS (SELECT TOP (20000) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) " +
					"INSERT INTO dbo.it_plan SELECT i, i % 1000 FROM n"},
			"SELECT * FROM dbo.it_plan WHERE g = 5", "clustered index scan reads 20000 rows of dbo.it_plan to keep 20 of them: an index on (g)", ""},
		// As SYSTEM, whose V$ views Explain Analyze reads.
		{oracleSystemConfig, "DGOPHER",
			[]string{`CREATE TABLE "DGOPHER"."it_plan" AS SELECT LEVEL AS "id", MOD(LEVEL, 1000) AS "g" FROM dual CONNECT BY LEVEL <= 20000`},
			`SELECT * FROM "DGOPHER"."it_plan" WHERE "g" = 5`, "full scan reads all 20000 rows of DGOPHER.it_plan to keep 20 of them: an index on (g)", ""},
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
			table := QualifiedName(d.Dialect, c.schema, "it_plan")
			d.SQL.ExecContext(ctx, "DROP TABLE IF EXISTS "+table)
			defer d.SQL.ExecContext(ctx, "DROP TABLE IF EXISTS "+table)
			mustExec(t, d, c.setup...)
			var indexes []string
			for _, analyze := range []bool{false, true} {
				run, ok := Explain(c.cfg.Engine, c.query, analyze)
				if !ok {
					continue
				}
				prefix := fmt.Sprint(run.Before, run.Statement[:run.Offset])
				s, err := d.Session(ctx)
				if err != nil {
					t.Fatal(err)
				}
				var names [][]string
				var results [][][]any
				err = s.RunExplain(ctx, run, func(string, time.Duration, error) {}, func(ctx context.Context) error {
					cur, err := explainStatement(ctx, s, run)
					if err != nil {
						return err
					}
					more, err := cur.ReadAll(MaxRows)
					for _, c := range append([]*Cursor{cur}, more...) {
						rows, _ := c.Fetch(MaxRows)
						names = append(names, lists.Map(c.Columns, func(col ColumnInfo) string { return col.Name }))
						results = append(results, rows)
					}
					return err
				})
				if err == nil {
					p, _ := PlanResults(c.cfg.Engine, names, results)
					if p != nil {
						advice := Advise(c.cfg.Engine, p)
						if err := IndexesOnParents(ctx, s, advice, func(string, time.Duration, error) {}); err != nil {
							t.Errorf("%s: tables of the indexes: %v", prefix, err)
						}
						for _, a := range advice {
							if a.SQL != "" && !slices.Contains(indexes, a.SQL) {
								indexes = append(indexes, a.SQL)
							}
						}
					}
				}
				s.Close()
				if err != nil {
					t.Fatal(prefix, err)
				}
				p, _ := PlanResults(c.cfg.Engine, names, results)
				if p == nil || p.Root == nil || p.Analyzed != analyze {
					t.Fatalf("%s: plan %+v from %v", prefix, p, results)
				}
				steps := 0
				p.Root.Walk(func(n *PlanNode, _ int) {
					steps++
					if n.Op == "" {
						t.Errorf("%s: a step without its operation: %+v", prefix, n)
					}
				})
				advice := Advise(c.cfg.Engine, p)
				texts := lists.Map(advice, func(a Advice) string { return a.Text })
				wantAdvice := c.advice != "" && (analyze || c.cfg.Engine != Postgres && c.cfg.Engine != YugabyteDB && c.cfg.Engine != TimescaleDB)
				if got := strings.Join(texts, "\n"); wantAdvice && !strings.Contains(strings.ToLower(got), strings.ToLower(c.advice)) {
					t.Errorf("%s: %d steps, advice %q, want %q", prefix, steps, got, c.advice)
				}
			}
			// The index the advice offers, on the table a part is of, is one
			// the server takes.
			if suggests := !slices.Contains([]Engine{MySQL, MariaDB, TiDB, SQLite, DuckDB, ClickHouse}, c.cfg.Engine); suggests && len(indexes) == 0 {
				t.Error("no index suggested")
			}
			if c.index != "" && !slices.Equal(indexes, []string{c.index}) {
				t.Errorf("indexes %q, want %q", indexes, c.index)
			}
			for _, sql := range indexes {
				if _, err := d.SQL.ExecContext(ctx, sql); err != nil {
					t.Errorf("%s: %v", sql, err)
				}
			}
		})
	}
}

// explainStatement runs an explain's statement as the editor does, and
// returns the cursor of the rows holding its plan: its own, or Read's
// after it, the statement's rows read to their end when it RunsWhole.
func explainStatement(ctx context.Context, s *Session, run ExplainRun) (*Cursor, error) {
	if run.Read == "" {
		return s.Query(ctx, run.Statement)
	}
	if run.RunsWhole {
		cur, err := s.Query(ctx, run.Statement)
		if err != nil {
			return nil, err
		}
		if _, err := cur.ReadAll(0); err != nil {
			return nil, err
		}
	} else if _, err := s.Exec(ctx, run.Statement); err != nil {
		return nil, err
	}
	return s.Query(ctx, run.Read)
}

// fixtureOf returns the fixture of an engine.
func fixtureOf(t *testing.T, e Engine) fixture {
	t.Helper()
	for _, f := range fixtures(t) {
		if f.cfg.Engine == e {
			skipUnlessRunning(t, f.cfg)
			return f
		}
	}
	t.Fatalf("no %s fixture", e)
	return fixture{}
}

// The session shows the transaction the server has, whatever the
// statement's first word: comments, AND CHAIN, savepoints, XA, autocommit,
// procedures, implicit commits and aborted transactions.
func TestIntegrationUntrackedTransactionsAreSeen(t *testing.T) {
	integration(t)
	ctx := context.Background()
	type step struct {
		sql   string
		want  TxState
		fails bool
	}
	steps := map[Engine][]step{
		MySQL: {
			{sql: "/* why */ START TRANSACTION", want: TxOpen},
			{sql: "COMMIT AND CHAIN", want: TxOpen},
			{sql: "SAVEPOINT s", want: TxOpen},
			{sql: "ROLLBACK TO SAVEPOINT s", want: TxOpen},
			{sql: "SELEC 1", want: TxOpen, fails: true},
			{sql: "ROLLBACK", want: TxNone},
			{sql: "-- why\nBEGIN", want: TxOpen},
			{sql: "CREATE TABLE untracked_commit (a INT)", want: TxNone},
			{sql: "START REPLICA", want: TxNone, fails: true},
			// Autocommit off: a transaction from the first statement that
			// reads or writes a table, to COMMIT or autocommit on.
			{sql: "SET autocommit = 0", want: TxNone},
			{sql: "SELECT 1", want: TxNone},
			{sql: "UPDATE customers SET name = name WHERE id = 1", want: TxOpen},
			{sql: "COMMIT", want: TxNone},
			{sql: "UPDATE customers SET name = name WHERE id = 1", want: TxOpen},
			{sql: "SET autocommit = 1", want: TxNone},
			{sql: "XA START 'untracked'", want: TxOpen},
			{sql: "XA END 'untracked'", want: TxOpen},
			{sql: "XA ROLLBACK 'untracked'", want: TxNone},
			{sql: "CALL untracked_begin()", want: TxOpen},
			{sql: "ROLLBACK", want: TxNone},
			// A CREATE TABLE that fails still commits what came before it.
			{sql: "BEGIN", want: TxOpen},
			{sql: "INSERT INTO customers (id, name) VALUES (99, 'committed')", want: TxOpen},
			{sql: "CREATE TABLE customers (a INT)", want: TxNone, fails: true},
			{sql: "DELETE FROM customers WHERE id = 99", want: TxNone},
		},
		SQLite: {
			{sql: "/* why */ BEGIN IMMEDIATE", want: TxOpen},
			{sql: "SAVEPOINT s", want: TxOpen},
			{sql: "ROLLBACK TO SAVEPOINT s", want: TxOpen},
			{sql: "END", want: TxNone},
			{sql: "SAVEPOINT outermost", want: TxOpen},
			{sql: "RELEASE outermost", want: TxNone},
			{sql: "-- why\nBEGIN", want: TxOpen},
			{sql: "INSERT INTO customers (id, name) VALUES (99, 'x')", want: TxOpen},
			{sql: "ROLLBACK", want: TxNone},
		},
		DuckDB: {
			{sql: "/* why */ BEGIN", want: TxOpen},
			{sql: "SELEC 1", want: TxFailed, fails: true}, // a parse error aborts it too
			{sql: "INSERT INTO customers (id, name) VALUES (1, 'duplicate')", want: TxFailed, fails: true},
			{sql: "ROLLBACK", want: TxNone},
			{sql: "-- why\nSTART TRANSACTION", want: TxOpen},
			{sql: "COMMIT", want: TxNone},
		},
	}
	steps[MariaDB] = steps[MySQL]
	// CockroachDB commits the open transaction before a schema change
	// (autocommit_before_ddl, on by default).
	steps[CockroachDB] = []step{
		{sql: "SET search_path TO it", want: TxNone},
		{sql: "/* why */ BEGIN", want: TxOpen},
		{sql: "SAVEPOINT s", want: TxOpen},
		{sql: "ROLLBACK TO SAVEPOINT s", want: TxOpen},
		{sql: "SELEC 1", want: TxFailed, fails: true},
		{sql: "ROLLBACK", want: TxNone},
		{sql: "-- why\nBEGIN", want: TxOpen},
		{sql: "INSERT INTO customers (id, name) VALUES (99, 'committed')", want: TxOpen},
		{sql: "CREATE TABLE untracked_commit (a INT)", want: TxNone},
	}
	// YugabyteDB runs a schema change in a transaction of its own, which
	// commits at once (yb_ddl_transaction_block_enabled, off by default),
	// and leaves the open transaction open.
	steps[YugabyteDB] = []step{
		{sql: "SET search_path TO it", want: TxNone},
		{sql: "/* why */ BEGIN", want: TxOpen},
		{sql: "SAVEPOINT s", want: TxOpen},
		{sql: "ROLLBACK TO SAVEPOINT s", want: TxOpen},
		{sql: "SELEC 1", want: TxFailed, fails: true},
		{sql: "ROLLBACK", want: TxNone},
		{sql: "-- why\nBEGIN", want: TxOpen},
		{sql: "INSERT INTO customers (id, name) VALUES (99, 'rolled back')", want: TxOpen},
		{sql: "DROP TABLE IF EXISTS untracked_commit", want: TxOpen},
		{sql: "CREATE TABLE untracked_commit (a INT)", want: TxOpen},
		{sql: "ROLLBACK", want: TxNone},
	}
	// TiDB has no START REPLICA, XA or procedures, and its AND CHAIN
	// begins no transaction.
	for _, st := range steps[MySQL] {
		switch {
		case strings.HasPrefix(st.sql, "START REPLICA"), strings.HasPrefix(st.sql, "XA "), strings.HasPrefix(st.sql, "CALL "):
		case st.sql == "COMMIT AND CHAIN":
			steps[TiDB] = append(steps[TiDB], step{sql: st.sql, want: TxNone}, step{sql: "START TRANSACTION", want: TxOpen})
		default:
			steps[TiDB] = append(steps[TiDB], st)
		}
	}
	// Oracle begins a transaction at the first change, SET TRANSACTION or
	// SAVEPOINT, and commits at every schema change, one that fails too.
	steps[Oracle] = []step{
		{sql: "/* why */ SET TRANSACTION READ WRITE", want: TxOpen},
		{sql: "ROLLBACK", want: TxNone},
		{sql: "-- why\nSAVEPOINT s", want: TxOpen},
		{sql: `UPDATE "customers" SET "name" = "name" WHERE "id" = 1`, want: TxOpen},
		{sql: "ROLLBACK TO SAVEPOINT s", want: TxOpen},
		{sql: "SELEC 1", want: TxOpen, fails: true},
		{sql: "ROLLBACK", want: TxNone},
		{sql: "SET TRANSACTION READ WRITE", want: TxOpen},
		{sql: `INSERT INTO "customers" ("id", "name") VALUES (99, 'committed')`, want: TxOpen},
		{sql: `CREATE TABLE "customers" (a INT)`, want: TxNone, fails: true},
		{sql: `DELETE FROM "customers" WHERE "id" = 99`, want: TxNone},
	}
	for _, e := range []Engine{MySQL, MariaDB, TiDB, CockroachDB, YugabyteDB, SQLite, DuckDB, Oracle} {
		t.Run(string(e), func(t *testing.T) {
			d := open(t, fixtureOf(t, e))
			if e.Base() == MySQL {
				setup := []string{"DROP TABLE IF EXISTS untracked_commit"}
				if e != TiDB {
					setup = append(setup, "DROP PROCEDURE IF EXISTS untracked_begin", "CREATE PROCEDURE untracked_begin() START TRANSACTION")
				}
				for _, q := range setup {
					if _, err := d.SQL.Exec(q); err != nil {
						t.Fatalf("%s: %v", q, err)
					}
				}
				t.Cleanup(func() {
					d.SQL.Exec("DROP TABLE IF EXISTS untracked_commit")
					if e != TiDB {
						d.SQL.Exec("DROP PROCEDURE IF EXISTS untracked_begin")
					}
				})
			}
			s, err := d.Session(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			for _, st := range steps[e] {
				if _, err := s.Exec(ctx, st.sql); (err != nil) != st.fails {
					t.Fatalf("%s: %v", st.sql, err)
				}
				if got := s.Tx(); got != st.want {
					t.Fatalf("after %q: %v, want %v", st.sql, got, st.want)
				}
			}
			if e == CockroachDB {
				var n int
				d.SQL.QueryRow("SELECT count(*) FROM it.customers WHERE id = 99").Scan(&n)
				if n != 1 {
					t.Fatal("the schema change did not commit the row before it")
				}
			}
			if e == YugabyteDB {
				var n int
				var table *string
				d.SQL.QueryRow("SELECT count(*), to_regclass('it.untracked_commit')::text FROM it.customers WHERE id = 99").Scan(&n, &table)
				if n != 0 || table == nil {
					t.Fatalf("after ROLLBACK: %d rows of the transaction, table %v; want none, and the table kept", n, table)
				}
			}
			if e == DuckDB {
				s.Begin(ctx)
				s.Exec(ctx, "INSERT INTO customers (id, name) VALUES (98, 'aborted')")
				s.Exec(ctx, "INSERT INTO customers (id, name) VALUES (1, 'duplicate')")
				if err := s.Commit(ctx); !errors.Is(err, ErrTxFailed) {
					t.Fatalf("commit of an aborted transaction: %v", err)
				}
				var n int
				d.SQL.QueryRow("SELECT count(*) FROM customers WHERE id = 98").Scan(&n)
				if n != 0 {
					t.Fatal("the aborted transaction's row was committed")
				}
			}
		})
	}
}

// A closed session's connection is closed, not pooled: the next session
// inherits none of its schema, role, settings, variables, locks,
// temporary tables or transaction.
func TestIntegrationCloseLeaksNothing(t *testing.T) {
	integration(t)
	ctx := context.Background()
	type check struct {
		query, want string
	}
	cases := []struct {
		e      Engine
		leak   []string
		checks []check
	}{
		{
			e: Postgres,
			leak: []string{"SET search_path TO it", "SET statement_timeout = 4321", "CREATE TEMP TABLE close_leak (a int)",
				"SELECT pg_advisory_lock(424242)", "SET ROLE pg_monitor", "BEGIN", "SELECT 1"},
			checks: []check{
				{"SELECT current_setting('search_path')", `"$user", public`},
				{"SELECT current_user", "postgres"},
				{"SELECT current_setting('statement_timeout')", "0"},
				{"SELECT to_regclass('pg_temp.close_leak') IS NULL", "true"},
			},
		},
		{
			e: TimescaleDB,
			leak: []string{"SET search_path TO it", "SET statement_timeout = 4321", "CREATE TEMP TABLE close_leak (a int)",
				"SELECT pg_advisory_lock(424242)", "SET ROLE pg_monitor", "BEGIN", "SELECT 1"},
			checks: []check{
				{"SELECT current_setting('search_path')", `"$user", public`},
				{"SELECT current_user", "postgres"},
				{"SELECT current_setting('statement_timeout')", "0"},
				{"SELECT to_regclass('pg_temp.close_leak') IS NULL", "true"},
			},
		},
		{
			e:    CockroachDB,
			leak: []string{"SET search_path TO it", "SET statement_timeout = 4321", "SET ROLE admin", "BEGIN", "SELECT 1"},
			checks: []check{
				{"SELECT current_setting('search_path')", `"$user", public`},
				{"SELECT current_user", "dgopher"},
				{"SELECT current_setting('statement_timeout')", "0"},
			},
		},
		{
			// YugabyteDB 2024.2 has no advisory locks.
			e:    YugabyteDB,
			leak: []string{"SET search_path TO it", "SET statement_timeout = 4321", "CREATE TEMP TABLE close_leak (a int)", "SET ROLE pg_monitor", "BEGIN", "SELECT 1"},
			checks: []check{
				{"SELECT current_setting('search_path')", `"$user", public`},
				{"SELECT current_user", "yugabyte"},
				{"SELECT current_setting('statement_timeout')", "0"},
				{"SELECT to_regclass('pg_temp.close_leak') IS NULL", "true"},
			},
		},
		{
			e:    MySQL,
			leak: []string{"USE information_schema", "SET @close_leak = 1", "SET SESSION sql_mode = 'ANSI_QUOTES'", "SET autocommit = 0"},
			checks: []check{
				{"SELECT DATABASE()", "shop"},
				{"SELECT @close_leak IS NULL", "1"},
				{"SELECT @@autocommit", "1"},
				{"SELECT @@session.sql_mode LIKE '%ANSI_QUOTES%'", "0"},
			},
		},
		{
			e:    MariaDB,
			leak: []string{"USE information_schema", "SET @close_leak = 1", "SET SESSION sql_mode = 'ANSI_QUOTES'", "SET autocommit = 0"},
			checks: []check{
				{"SELECT DATABASE()", "shop"},
				{"SELECT @close_leak IS NULL", "1"},
				{"SELECT @@autocommit", "1"},
				{"SELECT @@session.sql_mode LIKE '%ANSI_QUOTES%'", "0"},
			},
		},
		{
			e:    TiDB,
			leak: []string{"USE information_schema", "SET @close_leak = 1", "SET SESSION sql_mode = 'ANSI_QUOTES'", "SET autocommit = 0"},
			checks: []check{
				{"SELECT DATABASE()", "shop"},
				{"SELECT @close_leak IS NULL", "1"},
				{"SELECT @@autocommit", "1"},
				{"SELECT @@session.sql_mode LIKE '%ANSI_QUOTES%'", "0"},
			},
		},
		{
			e: Oracle,
			leak: []string{"ALTER SESSION SET CURRENT_SCHEMA = SYSTEM", "ALTER SESSION SET NLS_DATE_FORMAT = 'DD'",
				"SET TRANSACTION READ WRITE", `INSERT INTO DGOPHER."customers" ("id", "name") VALUES (99, 'leak')`},
			checks: []check{
				{"SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') FROM dual", "DGOPHER"},
				{"SELECT TO_CHAR(DATE '2024-02-03') FROM dual", "2024-02-03 00:00:00"},
				{`SELECT COUNT(*) FROM "customers" WHERE "id" = 99`, "0"},
				{"SELECT DBMS_TRANSACTION.LOCAL_TRANSACTION_ID FROM dual", "NULL"},
			},
		},
		{
			e:    SQLite,
			leak: []string{"PRAGMA foreign_keys = 0", "/* why */ BEGIN", "INSERT INTO customers (id, name) VALUES (99, 'leak')"},
			checks: []check{
				{"PRAGMA foreign_keys", "1"},
				{"SELECT count(*) FROM customers WHERE id = 99", "0"},
			},
		},
	}
	for _, c := range cases {
		t.Run(string(c.e), func(t *testing.T) {
			d := open(t, fixtureOf(t, c.e))
			s1, err := d.Session(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, q := range c.leak {
				if _, err := s1.Exec(ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			s1.Close()
			s2, err := d.Session(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer s2.Close()
			for _, ch := range c.checks {
				cur, err := s2.Query(ctx, ch.query)
				if err != nil {
					t.Fatalf("%s: %v", ch.query, err)
				}
				rows, err := cur.Fetch(1)
				cur.Close()
				if err != nil || len(rows) != 1 || Display(rows[0][0]) != ch.want {
					t.Errorf("%s in the next session: %v %v, want %s", ch.query, rows, err, ch.want)
				}
			}
			if c.e == Postgres {
				// The server lets the lock go as the closed backend exits.
				deadline := time.Now().Add(5 * time.Second)
				for {
					var held int
					d.SQL.QueryRow("SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND objid = 424242").Scan(&held)
					if held == 0 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("the closed session's advisory lock is still held")
					}
					time.Sleep(50 * time.Millisecond)
				}
			}
		})
	}
}

// MySQL rolls a deadlock's victim back whole: its session shows no
// transaction, while the other's stays open. A lock wait timeout rolls
// back only its statement unless innodb_rollback_on_timeout is on.
func TestIntegrationDeadlockVictimIsNotOpen(t *testing.T) {
	integration(t)
	for _, e := range []Engine{MySQL, MariaDB, TiDB} {
		t.Run(string(e), func(t *testing.T) { deadlockVictimIsNotOpen(t, e) })
	}
}

func deadlockVictimIsNotOpen(t *testing.T, e Engine) {
	ctx := context.Background()
	d := open(t, fixtureOf(t, e))
	a, _ := d.Session(ctx)
	defer a.Close()
	b, _ := d.Session(ctx)
	defer b.Close()
	for _, st := range []struct {
		s   *Session
		sql string
	}{
		{a, "START TRANSACTION"}, {a, "UPDATE customers SET name = 'a' WHERE id = 1"},
		{b, "START TRANSACTION"}, {b, "UPDATE customers SET name = 'b' WHERE id = 2"},
	} {
		if _, err := st.s.Exec(ctx, st.sql); err != nil {
			t.Fatalf("%s: %v", st.sql, err)
		}
	}
	errs := make(chan error, 2)
	go func() { _, err := a.Exec(ctx, "UPDATE customers SET name = 'a' WHERE id = 2"); errs <- err }()
	time.Sleep(200 * time.Millisecond)
	go func() { _, err := b.Exec(ctx, "UPDATE customers SET name = 'b' WHERE id = 1"); errs <- err }()
	var victims int
	for range 2 {
		if err := <-errs; mysqlErrorNumber(err) == 1213 {
			victims++
		} else if err != nil {
			t.Fatalf("not a deadlock: %v", err)
		}
	}
	if victims != 1 {
		t.Fatalf("%d deadlock victims", victims)
	}
	if states := []TxState{a.Tx(), b.Tx()}; !slices.Contains(states, TxNone) || !slices.Contains(states, TxOpen) {
		t.Fatalf("after the deadlock: a %v, b %v; want one rolled back, one open", states[0], states[1])
	}
	a.Rollback(ctx)
	b.Rollback(ctx)

	var rollsBack bool
	d.SQL.QueryRow("SELECT @@innodb_rollback_on_timeout").Scan(&rollsBack)
	for _, st := range []struct {
		s   *Session
		sql string
	}{
		{a, "START TRANSACTION"}, {a, "UPDATE customers SET name = 'a' WHERE id = 1"},
		{b, "SET SESSION innodb_lock_wait_timeout = 1"}, {b, "START TRANSACTION"}, {b, "UPDATE customers SET name = 'b' WHERE id = 3"},
	} {
		if _, err := st.s.Exec(ctx, st.sql); err != nil {
			t.Fatalf("%s: %v", st.sql, err)
		}
	}
	if _, err := b.Exec(ctx, "UPDATE customers SET name = 'b' WHERE id = 1"); mysqlErrorNumber(err) != 1205 {
		t.Fatalf("not a lock wait timeout: %v", err)
	}
	want := TxOpen
	if rollsBack {
		want = TxNone
	}
	if b.Tx() != want {
		t.Fatalf("after a lock wait timeout (innodb_rollback_on_timeout %v): %v, want %v", rollsBack, b.Tx(), want)
	}
	a.Rollback(ctx)
	b.Rollback(ctx)
}

// After a lost connection, the next statement that would run on a new one
// is refused once, as the new connection lacks what the session had set;
// a session that had run nothing reconnects without a word. A cancelled
// statement keeps the connection: PostgreSQL's driver cancels it on the
// server, and MySQL's is stopped by KILL QUERY.
func TestIntegrationReconnectRefusesOnce(t *testing.T) {
	integration(t)
	ctx := context.Background()
	type engineCase struct {
		e            Engine
		set, before  string // a statement setting the schema, and that schema
		after, table string // the schema of a new connection, and a table in it
		lose         func(t *testing.T, d *DB, s *Session)
		sleep        string
	}
	pgLose := func(t *testing.T, d *DB, s *Session) {
		c, err := s.Query(ctx, "SELECT pg_backend_pid()")
		if err != nil {
			t.Fatal(err)
		}
		rows, _ := c.Fetch(1)
		c.Close()
		if _, err := d.SQL.Exec("SELECT pg_terminate_backend($1)", fmt.Sprint(rows[0][0])); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	// CockroachDB has no pg_terminate_backend: its sessions end by id.
	cockroachLose := func(t *testing.T, d *DB, s *Session) {
		c, err := s.Query(ctx, "SHOW session_id")
		if err != nil {
			t.Fatal(err)
		}
		rows, _ := c.Fetch(1)
		c.Close()
		if _, err := d.SQL.Exec("CANCEL SESSION $1", fmt.Sprint(rows[0][0])); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	// Oracle's session ends by ALTER SYSTEM KILL SESSION, as SYSTEM, which
	// the test user may not.
	oracleLose := func(t *testing.T, d *DB, s *Session) {
		c, err := s.Query(ctx, "SELECT SYS_CONTEXT('USERENV', 'SID') FROM dual")
		if err != nil {
			t.Fatal(err)
		}
		rows, _ := c.Fetch(1)
		c.Close()
		system := oracleConfig
		system.User = "system"
		admin, err := Open(ctx, system, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		var serial string
		if err := admin.SQL.QueryRow("SELECT serial# FROM v$session WHERE sid = :1", Display(rows[0][0])).Scan(&serial); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.SQL.Exec("ALTER SYSTEM KILL SESSION '" + Display(rows[0][0]) + "," + serial + "' IMMEDIATE"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	mysqlLose := func(t *testing.T, d *DB, s *Session) {
		if _, err := d.SQL.Exec(fmt.Sprintf("KILL %d", s.mysqlID)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	cases := []engineCase{
		{e: Postgres, set: "SET search_path TO it", before: "it", after: "public", table: "it.customers",
			lose: pgLose, sleep: "SELECT pg_sleep(10)"},
		{e: CockroachDB, set: "SET search_path TO it", before: "it", after: "public", table: "it.customers",
			lose: cockroachLose, sleep: "SELECT pg_sleep(10)"},
		{e: YugabyteDB, set: "SET search_path TO it", before: "it", after: "public", table: "it.customers",
			lose: pgLose, sleep: "SELECT pg_sleep(10)"},
		{e: TimescaleDB, set: "SET search_path TO it", before: "it", after: "public", table: "it.customers",
			lose: pgLose, sleep: "SELECT pg_sleep(10)"},
		{e: MySQL, set: "USE information_schema", before: "information_schema", after: "shop", table: "shop.customers",
			lose: mysqlLose, sleep: "SELECT SLEEP(10)"},
		{e: MariaDB, set: "USE information_schema", before: "information_schema", after: "shop", table: "shop.customers",
			lose: mysqlLose, sleep: "SELECT SLEEP(10)"},
		{e: TiDB, set: "USE information_schema", before: "information_schema", after: "shop", table: "shop.customers",
			lose: mysqlLose, sleep: "SELECT SLEEP(10)"},
		{e: Oracle, set: "ALTER SESSION SET CURRENT_SCHEMA = SYSTEM", before: "SYSTEM", after: "DGOPHER", table: `DGOPHER."customers"`,
			lose: oracleLose, sleep: fixtureOf(t, Oracle).sleep},
	}
	// untilRun runs a statement until it runs, and returns the errors before.
	untilRun := func(t *testing.T, s *Session, q string) []error {
		t.Helper()
		var errs []error
		for range 4 {
			_, err := s.Exec(ctx, q)
			if err == nil {
				return errs
			}
			errs = append(errs, err)
		}
		t.Fatalf("%s never ran: %v", q, errs)
		return nil
	}
	refusals := func(errs []error) int {
		n := 0
		for _, err := range errs {
			if errors.Is(err, ErrSessionReset) {
				n++
			}
		}
		return n
	}
	for _, c := range cases {
		t.Run(string(c.e), func(t *testing.T) {
			d := open(t, fixtureOf(t, c.e))
			s, err := d.Session(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := s.Exec(ctx, c.set); err != nil {
				t.Fatal(err)
			}
			if schema, _ := s.CurrentSchema(ctx); schema != c.before {
				t.Fatalf("schema %q after %s", schema, c.set)
			}
			c.lose(t, d, s)
			id := QuoteIfNeeded(d.Dialect, "id")
			insert := "INSERT INTO " + c.table + " (" + id + ", " + QuoteIfNeeded(d.Dialect, "name") + ") VALUES (77, 'after the loss')"
			errs := untilRun(t, s, insert)
			if refusals(errs) != 1 || !errors.Is(errs[len(errs)-1], ErrSessionReset) {
				t.Fatalf("errors before the statement ran on the new connection: %v; want one ErrSessionReset, last", errs)
			}
			var n int
			d.SQL.QueryRow("SELECT count(*) FROM " + c.table + " WHERE " + id + " = 77").Scan(&n)
			if n != 1 {
				t.Fatalf("%d rows: the refused statement ran too, or the last did not", n)
			}
			if schema, _ := s.CurrentSchema(ctx); schema != c.after {
				t.Fatalf("schema %q on the new connection, want %q", schema, c.after)
			}
			if _, err := s.Exec(ctx, "SELECT 1"); err != nil {
				t.Fatalf("a second refusal: %v", err)
			}

			// A session that had run nothing reconnects without refusing.
			if c.e.Base() == MySQL {
				fresh, err := d.Session(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer fresh.Close()
				c.lose(t, d, fresh)
				if errs := untilRun(t, fresh, "SELECT 1"); refusals(errs) != 0 {
					t.Fatalf("a session that had run nothing was refused: %v", errs)
				}
			}

			// A cancelled statement keeps the session.
			if _, err := s.Exec(ctx, c.set); err != nil {
				t.Fatal(err)
			}
			cctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			if c, err := s.Query(cctx, c.sleep); err == nil {
				c.Fetch(1)
			}
			cancel()
			errs = untilRun(t, s, "SELECT 1")
			if schema, _ := s.CurrentSchema(ctx); len(errs) != 0 || schema != c.before {
				t.Fatalf("after a cancel: errors %v, schema %q; want none, %q", errs, schema, c.before)
			}
		})
	}
}

// A ClickHouse user in readonly mode (readonly=1) may not change any
// setting: it connects and queries, with a deadline, over either protocol,
// though the driver turns a deadline into max_execution_time, and on a
// read-only connection, which sets readonly for a user that may write.
func TestIntegrationClickHouseReadonlyUser(t *testing.T) {
	integration(t)
	ctx := context.Background()
	admin, err := Open(ctx, Config{Name: "ch", Engine: ClickHouse, Host: "127.0.0.1", Port: 19000, User: "default", Password: "dgopher"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	mustExec(t, admin, "DROP USER IF EXISTS it_readonly",
		"CREATE USER it_readonly IDENTIFIED BY 'reader' SETTINGS readonly = 1", "GRANT SELECT ON default.* TO it_readonly")
	defer admin.SQL.ExecContext(ctx, "DROP USER IF EXISTS it_readonly")
	cfg := Config{Name: "readonly", Engine: ClickHouse, Host: "127.0.0.1", User: "it_readonly", Password: "reader"}
	for _, c := range []struct {
		name string
		port int // the one cfg names, which chooses the protocol
		ep   endpoint
	}{
		{"native", 9000, endpoint{host: "127.0.0.1", port: 19000, serverName: "127.0.0.1"}},
		{"http", 8123, endpoint{host: "127.0.0.1", port: 18123, serverName: "127.0.0.1"}},
	} {
		for _, readOnly := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/read-only=%v", c.name, readOnly), func(t *testing.T) {
				cfg := cfg
				cfg.Port = c.port
				cfg.ReadOnly = readOnly
				d, err := openWith(ctx, cfg, c.ep, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				qctx, cancel := context.WithTimeout(ctx, time.Minute)
				defer cancel()
				var n int
				if err := d.SQL.QueryRowContext(qctx, "SELECT 1").Scan(&n); err != nil {
					t.Errorf("query: %v", err)
				}
			})
		}
	}
}

// A ClickHouse user granted its database alone, as ClickHouse Cloud's
// users often are, may not read system.projections or
// system.data_skipping_indices: the catalog and a table's indexes are
// read without them, over either protocol.
func TestIntegrationClickHouseLimitedUser(t *testing.T) {
	integration(t)
	ctx := context.Background()
	admin, err := Open(ctx, Config{Name: "ch", Engine: ClickHouse, Host: "127.0.0.1", Port: 19000, User: "default", Password: "dgopher"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	mustExec(t, admin, "DROP USER IF EXISTS it_limited", "DROP TABLE IF EXISTS default.it_limited",
		"CREATE TABLE default.it_limited (a Int32, b String, INDEX ib b TYPE bloom_filter GRANULARITY 1, "+
			"PROJECTION pb (SELECT b ORDER BY b)) ENGINE = MergeTree ORDER BY a",
		"CREATE USER it_limited IDENTIFIED BY 'limited'", "GRANT SELECT ON default.* TO it_limited")
	defer admin.SQL.ExecContext(ctx, "DROP USER IF EXISTS it_limited")
	defer admin.SQL.ExecContext(ctx, "DROP TABLE IF EXISTS default.it_limited")
	cfg := Config{Name: "limited", Engine: ClickHouse, Host: "127.0.0.1", User: "it_limited", Password: "limited"}
	for _, c := range []struct {
		name string
		port int // the one cfg names, which chooses the protocol
		ep   endpoint
	}{
		{"native", 9000, endpoint{host: "127.0.0.1", port: 19000, serverName: "127.0.0.1"}},
		{"http", 8123, endpoint{host: "127.0.0.1", port: 18123, serverName: "127.0.0.1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := cfg
			cfg.Port = c.port
			d, err := openWith(ctx, cfg, c.ep, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if _, err := d.Dialect.Items(ctx, d.SQL, "default"); err != nil {
				t.Errorf("items: %v", err)
			}
			ixs, err := d.Dialect.Indexes(ctx, d.SQL, "default", "it_limited")
			if err != nil {
				t.Fatalf("indexes: %v", err)
			}
			if len(ixs) == 0 || !ixs[0].Primary {
				t.Errorf("indexes %+v: want the primary key, read from system.tables", ixs)
			}
		})
	}
}

// A plan without VERBOSE names a partition without its schema: its table
// is found on the search path, and its index goes on the partitioned
// table all the same.
func TestIntegrationIndexParentsWithoutSchema(t *testing.T) {
	integration(t)
	ctx := context.Background()
	cfg := Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"}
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
	integration(t)
	ctx := context.Background()
	pg := Config{Name: "pg statements", Engine: Postgres, Host: "127.0.0.1", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"}
	mysql := Config{Name: "mysql statements", Engine: MySQL, Host: "127.0.0.1", Port: 13306, User: "root", Password: "dgopher", Database: "shop", ReadOnly: true}
	ch := Config{Name: "ch statements", Engine: ClickHouse, Host: "127.0.0.1", Port: 19000, User: "default", Password: "dgopher", Database: "default"}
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
