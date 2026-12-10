package db

import (
	"context"
	"dgopher/internal/testutil/optionalserver"
	"dgopher/internal/testutil/servers"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// skipUnlessRunning skips the test when cfg is of a profile's server that
// is not running.
func skipUnlessRunning(t *testing.T, cfg Config) {
	t.Helper()
	optionalserver.SkipUnlessRunningAt(t, net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
}

var mariadbConfig = Config{Name: "mariadb", Engine: MariaDB, Host: servers.Host, Port: servers.MariaDB.Port, User: servers.MariaDB.User, Password: servers.MariaDB.Password, Database: servers.MariaDB.Database}

var tidbConfig = Config{Name: "tidb", Engine: TiDB, Host: servers.Host, Port: servers.TiDB.Port, User: servers.TiDB.User, Password: servers.TiDB.Password, Database: servers.TiDB.Database}

var cockroachdbConfig = Config{Name: "cockroachdb", Engine: CockroachDB, Host: servers.Host, Port: servers.CockroachDB.Port, User: servers.CockroachDB.User, Password: servers.CockroachDB.Password, Database: servers.CockroachDB.Database}

var yugabytedbConfig = Config{Name: "yugabytedb", Engine: YugabyteDB, Host: servers.Host, Port: servers.YugabyteDB.Port, User: servers.YugabyteDB.User, Password: servers.YugabyteDB.Password, Database: servers.YugabyteDB.Database}

var sqlserverConfig = Config{Name: "sqlserver", Engine: SQLServer, Host: servers.Host, Port: servers.SQLServer.Port, User: servers.SQLServer.User, Password: servers.SQLServer.Password, Database: servers.SQLServer.Database}

var timescaledbConfig = Config{Name: "timescaledb", Engine: TimescaleDB, Host: servers.Host, Port: servers.TimescaleDB.Port, User: servers.TimescaleDB.User, Password: servers.TimescaleDB.Password, Database: servers.TimescaleDB.Database}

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
			cfg:    Config{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database},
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
			cfg:    Config{Name: "mysql", Engine: MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database},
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
			cfg:    Config{Name: "ch", Engine: ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password, Database: servers.ClickHouse.Database},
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
