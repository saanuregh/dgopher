package db

import (
	"context"
	"dgopher/internal/lists"
	"dgopher/internal/sqltext"
	"dgopher/internal/testutil/servers"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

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
	servers.Integration(t)
	ctx := context.Background()
	for _, c := range []struct {
		cfg    Config
		schema string
		setup  []string
		// drop drops an item for its definition to make it again, by its
		// label.
		drop map[string]string
	}{
		{Config{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database}, "it_items",
			postgresItems, postgresItemDrops},
		{yugabytedbConfig, "it_items", postgresItems, postgresItemDrops},
		{timescaledbConfig, "it_items", postgresItems, postgresItemDrops},
		{Config{Name: "my", Engine: MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database}, "shop",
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
		{Config{Name: "ch", Engine: ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password}, "default",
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
		{Config{Name: "lite", Engine: SQLite, Database: filepath.Join(t.TempDir(), "r.sqlite")}, "main"},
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

// A table made from a design reads back as designed, and changes as the
// design does: columns renamed, retyped, defaulted, commented and added,
// indexes, keys and checks dropped and added, where the engine can.
func TestIntegrationTableDesign(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	for _, c := range []struct {
		cfg                 Config
		schema              string
		integer, big, text  string
		keys, indexes, more bool // foreign keys and checks; indexes; changing the key and checks later
	}{
		{Config{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database}, "public", "integer", "bigint", "text", true, true, true},
		{Config{Name: "my", Engine: MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database}, "shop", "int", "bigint", "varchar(50)", true, true, true},
		// MariaDB writes integers with their display width.
		{mariadbConfig, "shop", "int(11)", "bigint(20)", "varchar(50)", true, true, true},
		{tidbConfig, "shop", "int", "bigint", "varchar(50)", true, true, true},
		{cockroachdbConfig, "public", "int4", "bigint", "text", true, true, true},
		{yugabytedbConfig, "public", "integer", "bigint", "text", true, true, true},
		{timescaledbConfig, "public", "integer", "bigint", "text", true, true, true},
		{sqlserverConfig, "dbo", "int", "bigint", "nvarchar(50)", true, true, true},
		{Config{Name: "duck", Engine: DuckDB, Database: ":memory:"}, "main", "INTEGER", "BIGINT", "VARCHAR", false, true, false},
		{Config{Name: "ch", Engine: ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password}, "default", "Int32", "Int64", "String", false, false, false},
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
