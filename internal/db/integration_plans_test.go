package db

import (
	"context"
	"dgopher/internal/lists"
	"dgopher/internal/testutil/servers"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Each engine's EXPLAIN, in the form Explain asks for, reads as a
// plan, and a scan of every row to keep few is advised against.
func TestIntegrationPlans(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	for _, c := range []struct {
		cfg    Config
		schema string
		setup  []string
		query  string
		advice string // what the advice holds, "" for none expected
		index  string // the one index the advice offers, as created; "" for any
	}{
		{Config{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database}, "public",
			[]string{"CREATE TABLE it_plan AS SELECT i AS id, i % 1000 AS g FROM generate_series(1, 20000) i", "ANALYZE it_plan"},
			"SELECT * FROM it_plan WHERE g = 5", "an index on (g)", ""},
		// A partitioned table: the index goes on it, not each partition.
		{Config{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database}, "public",
			[]string{"CREATE TABLE it_plan (id int, g int) PARTITION BY RANGE (id)",
				"CREATE TABLE it_plan_a PARTITION OF it_plan FOR VALUES FROM (0) TO (10001)",
				"CREATE TABLE it_plan_b PARTITION OF it_plan FOR VALUES FROM (10001) TO (20001)",
				"INSERT INTO it_plan SELECT i, i % 1000 FROM generate_series(1, 20000) i", "ANALYZE it_plan"},
			"SELECT * FROM it_plan WHERE g = 5", "an index on (g)", "CREATE INDEX it_plan_g_idx ON public.it_plan (g);"},
		{Config{Name: "my", Engine: MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database}, "shop",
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
		{Config{Name: "ch", Engine: ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password}, "default",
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
