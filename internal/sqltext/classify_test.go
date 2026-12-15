package sqltext

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	t.Parallel()
	tests := []struct {
		d         Dialect
		src       string
		class     Class
		verb      string
		dangerous bool
	}{
		{Generic, "", Read, "", false},
		{Generic, "   \n", Read, "", false},
		{Generic, "-- only a comment", Write, "", false},
		{Generic, "select 1", Read, "SELECT", false},
		{Generic, "/* c */ -- d\n ((select 1))", Read, "SELECT", false},
		{MySQL, "show tables", Read, "SHOW", false},
		{MySQL, "describe t", Read, "DESCRIBE", false},
		{MySQL, "desc t", Read, "DESC", false},
		{Postgres, "explain select 1", Read, "EXPLAIN", false},
		{Postgres, "explain delete from t", Read, "EXPLAIN", false},
		{Postgres, "explain analyze select 1", Read, "EXPLAIN", false},
		{Postgres, "explain analyze delete from t where id = 1", Write, "DELETE", false},
		{Postgres, "explain (analyze, buffers) update t set a = 1", Write, "UPDATE", true},
		{Postgres, "explain (analyze false) update t set a = 1", Read, "EXPLAIN", false},
		{Postgres, "values (1), (2)", Read, "VALUES", false},
		{Postgres, "table users", Read, "TABLE", false},
		{Postgres, "with a as (select 1) select * from a", Read, "SELECT", false},
		{Postgres, "with recursive a(n) as (select 1), b as materialized (select 2) select * from a, b", Read, "SELECT", false},
		{Postgres, "with d as (delete from t where x returning *) select * from d", Write, "SELECT", false},
		{Postgres, "with a as (select 1) delete from t", Write, "DELETE", true},
		{Postgres, "with a as (select 1) update t set x = 1 where id in (select * from a)", Write, "UPDATE", false},
		{ClickHouse, "exists table t", Read, "EXISTS", false},
		{ClickHouse, "check table t", Read, "CHECK", false},
		{Postgres, "select * into newtable from t", Write, "SELECT", false},
		{MySQL, "select * from t into outfile '/tmp/x'", Write, "SELECT", false},
		{MySQL, "select a into @v from t", Read, "SELECT", false},
		{Postgres, "select * from t where id in (select id from u)", Read, "SELECT", false},
		{Generic, "insert into t values (1)", Write, "INSERT", false},
		{Generic, "update t set a = 1 where id = 1", Write, "UPDATE", false},
		{Generic, "update t set a = 1", Write, "UPDATE", true},
		{Generic, "update t set a = (select b from u where u.id = 1)", Write, "UPDATE", true},
		{Generic, "delete from t", Write, "DELETE", true},
		{Generic, "delete from t where id in (select id from u where x)", Write, "DELETE", false},
		{Generic, "delete from t using u where t.id = u.id", Write, "DELETE", false},
		{Postgres, "delete from t where exists (select 1) ", Write, "DELETE", false},
		{Generic, "delete from t -- where id = 1", Write, "DELETE", true},
		{Generic, "delete from t where 'x' = 'where'", Write, "DELETE", false},
		{ClickHouse, "delete from t", Write, "DELETE", true},
		{ClickHouse, "delete from t where x = 1", Write, "DELETE", false},
		{Generic, "merge into t using s on t.id = s.id when matched then delete", Write, "MERGE", false},
		{MySQL, "replace into t values (1)", Write, "REPLACE", false},
		{Generic, "upsert into t values (1)", Write, "UPSERT", false},
		{Postgres, "copy t from stdin", Write, "COPY", false},
		{MySQL, "load data infile 'x' into table t", Write, "LOAD", false},
		{Generic, "call p()", Write, "CALL", false},
		{Postgres, "do $$ begin end $$", Write, "DO", false},
		{Generic, "exec p", Write, "EXEC", false},
		{Postgres, "execute stmt(1)", Write, "EXECUTE", false},
		{ClickHouse, "optimize table t final", Write, "OPTIMIZE", false},
		{Postgres, "vacuum t", Write, "VACUUM", false},
		{Postgres, "analyze t", Write, "ANALYZE", false},
		{Postgres, "reindex table t", Write, "REINDEX", false},
		{Postgres, "cluster t", Write, "CLUSTER", false},
		{Postgres, "refresh materialized view v", Write, "REFRESH", false},
		{Postgres, "lock table t", Write, "LOCK", false},
		{Generic, "import foo", Write, "IMPORT", false},
		{MySQL, "kill 12", Write, "KILL", false},
		{ClickHouse, "system drop dns cache", Write, "SYSTEM", false},
		{Generic, "create table t (a int)", DDL, "CREATE", false},
		{Generic, "alter table t add column b int", DDL, "ALTER", false},
		{Generic, "alter table t drop column b", DDL, "ALTER", true},
		{ClickHouse, "alter table t delete where x = 1", DDL, "ALTER", true},
		{ClickHouse, "alter table t update a = 1 where x = 1", DDL, "ALTER", true},
		{Postgres, "alter table t add constraint f foreign key (a) references u on delete cascade", DDL, "ALTER", false},
		{Generic, "drop table t", DDL, "DROP", true},
		{Generic, "drop index i", DDL, "DROP", true},
		{Generic, "truncate t", DDL, "TRUNCATE", true},
		{MySQL, "rename table a to b", DDL, "RENAME", false},
		{Generic, "grant select on t to u", DDL, "GRANT", false},
		{Generic, "revoke select on t from u", DDL, "REVOKE", false},
		{Postgres, "comment on table t is 'x'", DDL, "COMMENT", false},
		{ClickHouse, "attach table t", DDL, "ATTACH", false},
		{ClickHouse, "detach table t", DDL, "DETACH", false},
		{ClickHouse, "exchange tables a and b", DDL, "EXCHANGE", false},
		{ClickHouse, "undrop table t", DDL, "UNDROP", false},
		{Generic, "begin", Transaction, "BEGIN", false},
		{MySQL, "start transaction", Transaction, "START", false},
		{Generic, "commit", Transaction, "COMMIT", false},
		{Postgres, "end", Transaction, "END", false},
		{Generic, "rollback", Transaction, "ROLLBACK", false},
		{Postgres, "abort", Transaction, "ABORT", false},
		{Generic, "savepoint s", Transaction, "SAVEPOINT", false},
		{Generic, "release savepoint s", Transaction, "RELEASE", false},
		{Postgres, "prepare transaction 'x'", Transaction, "PREPARE", false},
		{Postgres, "prepare q as select 1", Session, "PREPARE", false},
		{Postgres, "set search_path = x", Session, "SET", false},
		{Postgres, "reset all", Session, "RESET", false},
		{MySQL, "use db", Session, "USE", false},
		{Postgres, "listen c", Session, "LISTEN", false},
		{Postgres, "unlisten c", Session, "UNLISTEN", false},
		{Postgres, "discard all", Session, "DISCARD", false},
		{Postgres, "deallocate q", Session, "DEALLOCATE", false},
		{Generic, "frobnicate x", Write, "FROBNICATE", false},
		{Generic, "'weird'", Write, "'WEIRD'", false},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			a := Classify(tt.src, tt.d)
			if a.Class != tt.class || a.Verb != tt.verb || a.Dangerous != tt.dangerous {
				t.Fatalf("got %+v, want class %v verb %q dangerous %v", a, tt.class, tt.verb, tt.dangerous)
			}
			if a.Dangerous && a.Reason == "" {
				t.Fatalf("dangerous without reason")
			}
		})
	}
}

func TestClassifyReason(t *testing.T) {
	t.Parallel()
	if r := Classify("delete from t", Generic).Reason; r != "DELETE without WHERE affects every row" {
		t.Fatalf("reason = %q", r)
	}
	if r := Classify("drop table t", Generic).Reason; !strings.Contains(r, "table") {
		t.Fatalf("reason = %q", r)
	}
}

func TestClassifyAuditCases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		d         Dialect
		src       string
		class     Class
		dangerous bool
	}{
		{Postgres, "UPDATE t SET a=1 WHERE id=1 -- c\r; DROP TABLE t", Write, true},
		{Postgres, "SELECT 1 AS 🙂$a$; DROP TABLE t; --$a$", Write, true},
		{SQLite, "SELECT [a']; DROP TABLE t; --'", Write, true},
		{Postgres, "SELECT 1; DELETE FROM t", Write, true},
		{MySQL, "TABLE t INTO OUTFILE '/tmp/x'", Write, false},
		{MySQL, "VALUES ROW(1) INTO DUMPFILE '/tmp/x'", Write, false},
		{MySQL, "DESC ANALYZE DELETE t FROM t JOIN u ON t.a=u.a", Write, true},
		{MySQL, "DESCRIBE t", Read, false},
		{MySQL, "RESET MASTER", Write, false},
		{MySQL, "RESET PERSIST", Write, false},
		{MySQL, "SET GLOBAL max_connections = 10", Write, false},
		{MySQL, "SET PERSIST x = 1", Write, false},
		{MySQL, "SET @@global.x = 1", Write, false},
		{MySQL, "SET PASSWORD FOR root = 'x'", Write, false},
		// TiDB's SET CONFIG changes a cluster component, SET BINDING a
		// global plan binding.
		{MySQL, "SET CONFIG tikv `split.qps-threshold` = 1000", Write, false},
		{MySQL, "set config pd `log.level` = 'info'", Write, false},
		{MySQL, "SET BINDING DISABLED FOR SELECT * FROM t", Write, false},
		{MySQL, "START REPLICA", Write, false},
		{MySQL, "START TRANSACTION", Transaction, false},
		{Postgres, "COMMIT PREPARED 'x'", Write, false},
		{Postgres, "ROLLBACK PREPARED 'x'", Write, false},
		{Postgres, "SET ROLE r", Session, false},
		{Postgres, "SELECT pg_terminate_backend(1)", Write, false},
		{Postgres, "SELECT nextval('s')", Write, false},
		{Postgres, "WITH x AS (SELECT setval('s', 1)) SELECT * FROM x", Write, false},
		{MySQL, "SELECT GET_LOCK('a', 1)", Write, false},
		{MySQL, "SELECT SLEEP(1)", Write, false},
		{MySQL, "SELECT SETVAL(s, 1)", Write, false},
		{MySQL, "SELECT nextval(s)", Write, false},
		{MySQL, "SELECT LASTVAL(s)", Write, false},
		{MySQL, "SELECT NEXT VALUE FOR s", Write, false},
		{MySQL, "INSERT INTO t SELECT next value for s", Write, false},
		{MySQL, "SELECT next, value, `for` FROM t", Read, false},
		{SQLite, "SELECT load_extension('x')", Write, false},
		{MySQL, "CREATE PROCEDURE p() BEGIN SELECT 1; DELETE FROM t; END", DDL, true},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			a := Classify(tt.src, tt.d)
			if a.Class != tt.class || a.Dangerous != tt.dangerous {
				t.Fatalf("got %+v, want class %v dangerous %v", a, tt.class, tt.dangerous)
			}
		})
	}
}

func TestClassifyMultiStatement(t *testing.T) {
	t.Parallel()
	a := Classify("SELECT 1; DELETE FROM t WHERE id = 1", Postgres)
	if a.Class != Write || !a.Dangerous || a.Verb != "SELECT" || a.Reason != "the text holds more than one statement" {
		t.Fatalf("got %+v", a)
	}
	if a := Classify("CREATE TABLE t (a int); INSERT INTO t VALUES (1)", Postgres); a.Class != DDL || !a.Dangerous {
		t.Fatalf("DDL first: got %+v", a)
	}
	for _, src := range []string{"SELECT 1;", "SELECT 1; -- done\n", "SELECT 1;;"} {
		if a := Classify(src, Postgres); a.Class != Read || a.Dangerous {
			t.Fatalf("%q: got %+v", src, a)
		}
	}
	routine := "DELIMITER //\nCREATE PROCEDURE p() BEGIN SELECT 1; SELECT 2; END//\nDELIMITER ;"
	if a := Classify(routine, MySQL); a.Class != DDL || a.Dangerous || a.Verb != "CREATE" {
		t.Fatalf("routine: got %+v", a)
	}
}

func TestClassifySideEffectReason(t *testing.T) {
	t.Parallel()
	a := Classify("SELECT pg_catalog.pg_terminate_backend(1)", Postgres)
	if a.Class != Write || a.Dangerous || a.Verb != "SELECT" || a.Reason != "calls pg_terminate_backend, which has side effects" {
		t.Fatalf("got %+v", a)
	}
	if a := Classify("EXPLAIN SELECT nextval('s')", Postgres); a.Class != Read {
		t.Fatalf("plain EXPLAIN runs nothing: got %+v", a)
	}
	if a := Classify("EXPLAIN ANALYZE SELECT nextval('s')", Postgres); a.Class != Write {
		t.Fatalf("EXPLAIN ANALYZE runs the call: got %+v", a)
	}
	if a := Classify("SELECT sleep(1)", ClickHouse); a.Class != Read {
		t.Fatalf("ClickHouse has no side-effect list: got %+v", a)
	}
}

func TestClassifyReadsNotBlocked(t *testing.T) {
	t.Parallel()
	tests := []struct {
		d     Dialect
		src   string
		class Class
	}{
		{ClickHouse, "WITH 1 AS x SELECT x", Read},
		{ClickHouse, "WITH (SELECT max(a) FROM t) AS m SELECT m", Read},
		{ClickHouse, "WITH 1 AS x, y AS (SELECT 2) SELECT x, y", Read},
		{Postgres, "WITH RECURSIVE t(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM t WHERE n < 3) SEARCH DEPTH FIRST BY n SET ord SELECT * FROM t", Read},
		{Postgres, "WITH RECURSIVE t(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM t WHERE n < 3) CYCLE n SET is_cycle USING path SELECT * FROM t", Read},
		{Postgres, "WITH RECURSIVE t(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM t WHERE n < 3) CYCLE n SET is_cycle TO true DEFAULT false USING path, u AS (SELECT 2) SELECT * FROM t, u", Read},
		{Postgres, "WITH RECURSIVE t(n) AS (SELECT 1) SEARCH BREADTH FIRST BY n SET ord DELETE FROM t", Write},
		{Postgres, "DECLARE c CURSOR FOR SELECT 1", Read},
		{Postgres, "DECLARE c NO SCROLL CURSOR WITH HOLD FOR SELECT * FROM t", Read},
		{Postgres, "FETCH 10 FROM c", Read},
		{Postgres, "MOVE NEXT IN c", Read},
		{Postgres, "CLOSE c", Read},
		{SQLite, "PRAGMA table_info(t)", Read},
		{SQLite, "PRAGMA main.index_list(t)", Read},
		{SQLite, "PRAGMA journal_mode = WAL", Write},
		{SQLite, "PRAGMA optimize", Write},
		{Postgres, "SUMMARIZE t", Read},
		{Postgres, "FROM t", Read},
		{Postgres, "FROM t SELECT a WHERE b > 1", Read},
		{Postgres, "PIVOT t ON a USING sum(b)", Read},
		{Postgres, "UNPIVOT t ON a, b INTO NAME k VALUE v", Read},
		{MySQL, "CHECK TABLE t", Read},
		{MySQL, "CHECKSUM TABLE t", Read},
		{MySQL, "HELP 'x'", Read},
		{MySQL, "EXPLAIN ANALYZE FORMAT=TREE SELECT 1", Read},
		{MySQL, "EXPLAIN FORMAT=JSON DELETE FROM t", Read},
		{MySQL, "EXPLAIN ANALYZE FORMAT=TREE DELETE FROM t WHERE id = 1", Write},
		// TiDB names its formats as strings.
		{MySQL, "EXPLAIN FORMAT='tidb_json' SELECT 1", Read},
		{MySQL, "EXPLAIN FORMAT = \"tidb_json\" DELETE FROM t", Read},
		{MySQL, "EXPLAIN ANALYZE FORMAT='tidb_json' SELECT 1", Read},
		{MySQL, "EXPLAIN ANALYZE FORMAT='tidb_json' DELETE FROM t WHERE id = 1", Write},
		{MySQL, "EXPLAIN ANALYZE FORMAT = 'brief' UPDATE t SET a = 1", Write},
		{MySQL, "ANALYZE FORMAT=JSON SELECT 1", Read},
		{MySQL, "ANALYZE FORMAT=JSON UPDATE t SET a=1", Write},
		{MySQL, "ANALYZE SELECT 1", Read},
		{MySQL, "ANALYZE SELECT GET_LOCK('k', 0)", Write},
		{MySQL, "ANALYZE TABLE t", Write},
		{MySQL, "ANALYZE NO_WRITE_TO_BINLOG TABLE t", Write},
		{MySQL, "ANALYZE (SELECT 1)", Read},
		{MySQL, "ANALYZE WITH x AS (SELECT 1) SELECT * FROM x", Read},
		{MySQL, "ANALYZE REPLACE INTO t VALUES (1)", Write},
		{MySQL, "ANALYZE DELETE FROM t WHERE id = 1", Write},
		{MySQL, "ANALYZE SET SESSION x = 1", Write},
		{MySQL, "ANALYZE BEGIN", Write},
		{MySQL, "ANALYZE SHOW TABLES", Write},
		{MySQL, "ANALYZE EXPLAIN SELECT 1", Write},
		{Postgres, "ANALYZE", Write},
		{Postgres, "ANALYZE VERBOSE t", Write},
		{SQLite, "ANALYZE t", Write},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			if a := Classify(tt.src, tt.d); a.Class != tt.class {
				t.Fatalf("got %+v, want class %v", a, tt.class)
			}
		})
	}
}

// A routine whose body closes before the end of its statement holds more
// than the routine, whatever the splitter made of it.
func TestClassifyRoutineBodyBackstop(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		d         Dialect
		src       string
		dangerous bool
	}{
		{SQLite, "CREATE TRIGGER t AFTER INSERT ON v BEGIN SELECT 1; END DELETE FROM victim", true},
		{Postgres, "CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; END SELECT 2", true},
		// "begin" here is a language name, so the body opened there closes
		// at "FROM end" and the DROP sits inside it.
		{Postgres, "CREATE FUNCTION f() RETURNS int LANGUAGE begin BEGIN ATOMIC SELECT 1; END; DROP TABLE victim; SELECT * FROM end", true},
		{SQLite, "CREATE TRIGGER t AFTER INSERT ON v BEGIN SELECT 1; END", false},
		{MySQL, "CREATE PROCEDURE p() BEGIN END", false},
		{MySQL, "CREATE PROCEDURE p() lbl: BEGIN SELECT 1; END lbl", false},
		{Postgres, "CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; END;", false},
	} {
		if a := Classify(c.src, c.d); a.Dangerous != c.dangerous {
			t.Errorf("%q: got %+v, want dangerous %v", c.src, a, c.dangerous)
		}
	}
}

func TestClassifyUnicodeEscapedCalls(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src   string
		class Class
	}{
		{`SELECT U&"pg_terminate_backend"(1)`, Write},
		{`SELECT U&"pg\005fterminate_backend"(1)`, Write},
		{`SELECT u&"pg\+00005fterminate_backend"(1)`, Write},
		// A custom escape character is not decoded: any U& call may be anything.
		{`SELECT U&"pg!005fterminate_backend" UESCAPE '!' (1)`, Write},
		{`SELECT U&"caf\00e9"(1)`, Read},
		{`SELECT "pg_terminate_""backend"(1)`, Read},
	} {
		if a := Classify(c.src, Postgres); a.Class != c.class {
			t.Errorf("%s: got %+v, want class %v", c.src, a, c.class)
		}
	}
}

func TestClassifySetDefaultRole(t *testing.T) {
	t.Parallel()
	for src, class := range map[string]Class{
		"SET DEFAULT ROLE ALL TO 'u'@'%'": Write,
		"set default role none to u":      Write,
		"SET /* c */ DEFAULT ROLE r TO u": Write,
		"SET ROLE r":                      Session,
		"SET ROLE DEFAULT":                Session,
	} {
		if a := Classify(src, MySQL); a.Class != class {
			t.Errorf("%s: got %+v, want class %v", src, a, class)
		}
	}
}

// A name the splitter took for a body's BEGIN, closed by a lone END, hides
// what lies between: a destructive statement in a routine's text keeps
// its danger, whether or not the body was real.
func TestClassifyRoutineBodyKeepsInnerDanger(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		d   Dialect
		sql string
	}{
		{Postgres, "CREATE FUNCTION f() AS TABLE SELECT * FROM t begin JOIN u ON true; DROP TABLE v; END"},
		{MySQL, "CREATE PROCEDURE p() BEGIN DELETE FROM t; END"},
		{SQLite, "CREATE TRIGGER g AFTER INSERT ON a BEGIN DROP TABLE b; END"},
	} {
		if a := Classify(c.sql, c.d); !a.Dangerous {
			t.Errorf("%q: not dangerous: %+v", c.sql, a)
		}
	}
	if a := Classify("CREATE PROCEDURE p() BEGIN UPDATE t SET a = 1 WHERE id = 2; END", MySQL); a.Dangerous {
		t.Errorf("a routine with a safe body is dangerous: %+v", a)
	}
}

// Statements that lose rows or values without a DROP or a WHERE left out
// are dangerous too; a SELECT that locks its rows is as a write.
func TestClassifyLosesData(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		d         Dialect
		sql       string
		class     Class
		dangerous bool
	}{
		{Postgres, "WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d", Write, true},
		{Postgres, "WITH m AS (DELETE FROM t RETURNING *) INSERT INTO archive SELECT * FROM m", Write, true},
		{Postgres, "WITH u AS (UPDATE t SET a = 1 WHERE 1 = 1 RETURNING id) SELECT count(*) FROM u", Write, true},
		{Postgres, "WITH d AS (DELETE FROM t WHERE id = 3 RETURNING *) SELECT * FROM d", Write, false},
		{Postgres, "WITH x AS (SELECT 1) SELECT * FROM x", Read, false},
		{Postgres, "CREATE OR REPLACE TABLE t AS SELECT 1", DDL, true},
		{Postgres, "CREATE OR REPLACE VIEW v AS SELECT 1", DDL, false},
		{ClickHouse, "CREATE OR REPLACE TABLE t (a Int8) ENGINE = Memory", DDL, true},
		{ClickHouse, "REPLACE TABLE t (a Int8) ENGINE = Memory", DDL, true},
		{MySQL, "REPLACE INTO t VALUES (1)", Write, false},
		{ClickHouse, "ALTER TABLE t CLEAR COLUMN c IN PARTITION 2024", DDL, true},
		{ClickHouse, "ALTER TABLE t MODIFY TTL d + INTERVAL 1 DAY", DDL, true},
		{ClickHouse, "ALTER TABLE t REPLACE PARTITION 2024 FROM u", DDL, true},
		{ClickHouse, "ALTER TABLE t MOVE PARTITION 2024 TO TABLE u", DDL, true},
		{ClickHouse, "ALTER TABLE t DETACH PARTITION 2024", DDL, true},
		{ClickHouse, "ALTER TABLE t ADD COLUMN c Int8", DDL, false},
		{ClickHouse, "ALTER TABLE t FREEZE PARTITION 2024", DDL, false},
		{MySQL, "ALTER TABLE t TRUNCATE PARTITION p0", DDL, true},
		{Postgres, "ALTER DEFAULT PRIVILEGES IN SCHEMA s GRANT SELECT, TRUNCATE ON TABLES TO app", DDL, false},
		{Postgres, "ALTER TABLE t ADD COLUMN truncate int", DDL, false},
		{ClickHouse, "ALTER TABLE t MOVE PARTITION 2024 TO DISK 'cold'", DDL, false},
		{ClickHouse, "ALTER TABLE t MOVE PART 'all_1_1_0' TO VOLUME 'slow'", DDL, false},
		{ClickHouse, "ALTER TABLE t MATERIALIZE TTL", DDL, true},
		{Postgres, "CREATE OR REPLACE TEMP TABLE t AS SELECT 1", DDL, true},
		{Postgres, "SELECT * FROM t WHERE id = 1 FOR UPDATE", Write, false},
		{Postgres, "SELECT * FROM t FOR NO KEY UPDATE SKIP LOCKED", Write, false},
		{Postgres, "SELECT * FROM t FOR KEY SHARE", Write, false},
		{MySQL, "SELECT * FROM t FOR SHARE", Write, false},
		{MySQL, "SELECT * FROM t LOCK IN SHARE MODE", Write, false},
		{MySQL, "SELECT * FROM t FOR SYSTEM_TIME AS OF NOW()", Read, false},
		{Postgres, "SELECT * FROM t WHERE id IN (SELECT id FROM u)", Read, false},
		{Postgres, "SELECT * FROM t WHERE id IN (SELECT id FROM u FOR UPDATE)", Write, false},
		{Postgres, "WITH l AS (SELECT id FROM u FOR UPDATE) SELECT * FROM l", Write, false},
		{Postgres, "SELECT substring(name FROM 1 FOR 2) FROM t", Read, false},
		{Postgres, "MOVE NEXT IN c", Read, false},
		{ClickHouse, "MOVE USER u TO disk", Write, false},
	} {
		a := Classify(c.sql, c.d)
		if a.Class != c.class || a.Dangerous != c.dangerous {
			t.Errorf("%s: class %v, dangerous %v (%s)", c.sql, a.Class, a.Dangerous, a.Reason)
		}
	}
	for _, fn := range []string{"pg_try_advisory_xact_lock(1)", "pg_drop_replication_slot('s')", "pg_logical_slot_get_changes('s', NULL, NULL)", "pg_stat_reset()", "lo_truncate(3, 0)"} {
		if a := Classify("SELECT "+fn, Postgres); a.Class != Write {
			t.Errorf("%s: class %v", fn, a.Class)
		}
	}
}

// Code quoted as a string, a DO block's or a routine's body, keeps the
// danger of the statements it holds, and of the strings it EXECUTEs.
func TestClassifyDollarBodies(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		d         Dialect
		sql       string
		class     Class
		verb      string
		dangerous bool
	}{
		{Postgres, "DO $$ BEGIN DROP TABLE t; END $$", Write, "DO", true},
		{Postgres, "DO $x$ BEGIN TRUNCATE t; END $x$", Write, "DO", true},
		{Postgres, "DO 'BEGIN DELETE FROM t; END'", Write, "DO", true},
		{Postgres, "DO E'BEGIN DELETE FROM t; END'", Write, "DO", true},
		{Postgres, "DO LANGUAGE plpgsql $$ BEGIN UPDATE t SET a = 1; END $$", Write, "DO", true},
		{Postgres, "DO $$ BEGIN DROP TABLE t; END $$ LANGUAGE plpgsql", Write, "DO", true},
		{Postgres, "DO $$ DECLARE r record; BEGIN FOR r IN SELECT 1 LOOP DELETE FROM t; END LOOP; END $$", Write, "DO", true},
		{Postgres, "CREATE FUNCTION f() RETURNS void AS $$ BEGIN DELETE FROM t; END $$ LANGUAGE plpgsql", DDL, "CREATE", true},
		{Postgres, "CREATE OR REPLACE PROCEDURE p() LANGUAGE sql AS 'TRUNCATE t'", DDL, "CREATE", true},
		{Postgres, "CREATE FUNCTION f() RETURNS void LANGUAGE sql AS $f$ DELETE FROM t WHERE true $f$", DDL, "CREATE", true},
		{Postgres, "DO $$ BEGIN EXECUTE 'DROP TABLE t'; END $$", Write, "DO", true},
		{Postgres, "DO $$ BEGIN IF x THEN EXECUTE 'DROP TABLE ' || quote_ident(t); END IF; END $$", Write, "DO", true},
		{Postgres, "CREATE FUNCTION f() RETURNS trigger AS $$ BEGIN EXECUTE 'TRUNCATE t' USING x; RETURN NULL; END $$ LANGUAGE plpgsql", DDL, "CREATE", true},
		{Postgres, "DO $a$ BEGIN EXECUTE $b$ DROP TABLE t $b$; END $a$", Write, "DO", true},
		{Postgres, "DO $a$ BEGIN DO $b$ BEGIN DELETE FROM t; END $b$; END $a$", Write, "DO", true},
		{Postgres, "DO $a$ BEGIN CREATE FUNCTION g() RETURNS void AS $g$ BEGIN DROP TABLE t; END $g$ LANGUAGE plpgsql; END $a$", Write, "DO", true},
		{Postgres, "DO $$ BEGIN END $$", Write, "DO", false},
		{Postgres, "DO $$ BEGIN DELETE FROM t WHERE id = 1; END $$", Write, "DO", false},
		{Postgres, "DO $$ BEGIN RAISE NOTICE 'DROP TABLE t'; END $$", Write, "DO", false},
		{Postgres, "DO $$ BEGIN EXECUTE 'DELETE FROM ' || quote_ident(t) || ' WHERE id = $1' USING 1; END $$", Write, "DO", false},
		{Postgres, "CREATE FUNCTION f() RETURNS int AS $$ BEGIN RETURN 1; END $$ LANGUAGE plpgsql", DDL, "CREATE", false},
		{Postgres, "CREATE FUNCTION f() RETURNS void AS $$ BEGIN INSERT INTO t VALUES (1) ON CONFLICT (id) DO UPDATE SET a = 1; END $$ LANGUAGE plpgsql", DDL, "CREATE", false},
		{Postgres, "CREATE FUNCTION f(a text DEFAULT 'drop table t') RETURNS text AS 'SELECT a' LANGUAGE sql", DDL, "CREATE", false},
		// Code in another language is not SQL: Perl's delete empties no table.
		{Postgres, "CREATE FUNCTION f() RETURNS void AS $$ my %h; delete $h{x}; $$ LANGUAGE plperl", DDL, "CREATE", false},
		{Postgres, "DO LANGUAGE plv8 $$ delete obj.x $$", Write, "DO", false},
		// MySQL's DO evaluates expressions: a string is only a value.
		{MySQL, "DO 'DROP TABLE t'", Write, "DO", false},
	} {
		a := Classify(c.sql, c.d)
		if a.Class != c.class || a.Verb != c.verb || a.Dangerous != c.dangerous {
			t.Errorf("%s: got %+v, want class %v verb %s dangerous %v", c.sql, a, c.class, c.verb, c.dangerous)
		}
		if a.Dangerous && a.Reason == "" {
			t.Errorf("%s: dangerous without a reason", c.sql)
		}
	}

	// doBlocks is one DO block, as nest's template: each level quoted with its own tag.
	const doBlocks = "DO TAG BEGIN INNER; END TAG"
	if a := Classify(nest(3, doBlocks, "DROP TABLE t"), Postgres); !a.Dangerous {
		t.Errorf("a DROP three blocks down: %+v", a)
	}
	for _, levels := range []int{3, maxCodeDepth} {
		if a := Classify(nest(levels, doBlocks, "SELECT 1"), Postgres); a.Dangerous {
			t.Errorf("a SELECT %d blocks down: %+v", levels, a)
		}
	}
	// Past the depth cap the code is not read, and counts as dangerous.
	for _, levels := range []int{maxCodeDepth + 1, 5000} {
		if a := Classify(nest(levels, doBlocks, "SELECT 1"), Postgres); !a.Dangerous || !strings.Contains(a.Reason, "too deep") {
			t.Errorf("%d nested blocks: %+v", levels, a)
		}
	}
}

// PREPARE keeps the danger of the statement it prepares.
func TestClassifyPrepare(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		d         Dialect
		sql       string
		dangerous bool
	}{
		{Postgres, "PREPARE p AS DELETE FROM t", true},
		{Postgres, "PREPARE p (int) AS UPDATE t SET a = $1", true},
		{Postgres, "PREPARE p (int, text) AS DELETE FROM t WHERE id = $1", false},
		{Postgres, "PREPARE p AS SELECT 1", false},
		{MySQL, "PREPARE s FROM 'DROP TABLE t'", true},
		{MySQL, `PREPARE s FROM "DELETE FROM t"`, true},
		{MySQL, "PREPARE s FROM 'DELETE FROM t WHERE id = ?'", false},
		{MySQL, `PREPARE s FROM 'DELETE FROM t WHERE name = \'it\'\'s\''`, false},
		{MySQL, "PREPARE s FROM @sql", false},
	} {
		a := Classify(c.sql, c.d)
		if a.Class != Session || a.Verb != "PREPARE" || a.Dangerous != c.dangerous {
			t.Errorf("%s: got %+v, want a session PREPARE, dangerous %v", c.sql, a, c.dangerous)
		}
		if a.Dangerous && a.Reason == "" {
			t.Errorf("%s: dangerous without a reason", c.sql)
		}
	}
}

// A rule keeps the danger of its action.
func TestClassifyCreateRule(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		sql       string
		dangerous bool
	}{
		{"CREATE RULE r AS ON INSERT TO t DO INSTEAD DELETE FROM u", true},
		{"CREATE OR REPLACE RULE r AS ON UPDATE TO t DO ALSO TRUNCATE u", true},
		{"CREATE RULE r AS ON DELETE TO t DO (UPDATE u SET a = 1)", true},
		{"CREATE RULE r AS ON DELETE TO t DO (DELETE FROM u WHERE 1 = 1)", true},
		{"CREATE RULE r AS ON DELETE TO t WHERE OLD.a > 1 DO INSTEAD DELETE FROM u WHERE u.id = OLD.id", false},
		{"CREATE RULE r AS ON INSERT TO t DO INSTEAD NOTHING", false},
	} {
		a := Classify(c.sql, Postgres)
		if a.Class != DDL || a.Verb != "CREATE" || a.Dangerous != c.dangerous {
			t.Errorf("%s: got %+v, want a CREATE, dangerous %v", c.sql, a, c.dangerous)
		}
	}
}

// A MERGE's WHEN … THEN DELETE or UPDATE is one of its actions, not a
// statement of its own, in a routine's body as anywhere.
func TestBeginAtomicMergeNotDangerous(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		sql       string
		dangerous bool
	}{
		{"CREATE FUNCTION f() RETURNS void LANGUAGE sql BEGIN ATOMIC MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN DELETE; END", false},
		{"CREATE FUNCTION f() RETURNS void LANGUAGE sql BEGIN ATOMIC MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN UPDATE SET a = s.a WHEN NOT MATCHED THEN INSERT VALUES (s.id); END", false},
		{"CREATE FUNCTION f() RETURNS void AS $$ BEGIN MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN DELETE; END $$ LANGUAGE plpgsql", false},
		{"CREATE FUNCTION f() RETURNS void LANGUAGE sql BEGIN ATOMIC MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN DELETE; DELETE FROM t; END", true},
	} {
		if a := Classify(c.sql, Postgres); a.Dangerous != c.dangerous {
			t.Errorf("%s: got %+v, want dangerous %v", c.sql, a, c.dangerous)
		}
	}
}

// DuckDB settings that name a file write to it: they are writes.
func TestClassifyDuckDBFileSettings(t *testing.T) {
	t.Parallel()
	for src, class := range map[string]Class{
		"SET log_query_path = '/tmp/q.log'":        Write,
		"SET profiling_output TO '/tmp/p.json'":    Write,
		"SET SESSION profile_output = '/tmp/p'":    Write,
		"SET GLOBAL temp_directory = '/tmp/spill'": Write,
		`SET "log_query_path" = '/tmp/q.log'`:      Write,
		"SET threads = 4":                          Session,
		"SET search_path = x":                      Session,
	} {
		if a := Classify(src, Postgres); a.Class != class {
			t.Errorf("%s: got %+v, want class %v", src, a, class)
		}
	}
}

// Code quoted in code is read once a level, however many words before it
// could start a statement: hostile text of a few hundred bytes classifies
// at once, and text read more than that counts as dangerous, unread.
func TestClassifyNestedCodeTime(t *testing.T) {
	t.Parallel()
	thenElse := "DO TAG BEGIN IF a " + strings.Repeat("THEN DO ELSE DO ", 6) + "THEN INNER; END IF; END TAG"
	routine := "CREATE FUNCTION f() RETURNS void AS TAG BEGIN " + strings.Repeat("IF a THEN CREATE FUNCTION f() ", 6) + "IF a THEN INNER; END IF; END TAG LANGUAGE plpgsql"
	for _, c := range []struct {
		name, sql string
		dangerous bool
		reason    string
	}{
		{"8 DOs a level", nest(8, strings.Repeat("DO ", 8)+"TAG INNER TAG", "SELECT 1"), false, ""},
		{"12 DOs a level", nest(8, strings.Repeat("DO ", 12)+"TAG INNER TAG", "SELECT 1"), false, ""},
		{"THEN and ELSE before DO", nest(7, thenElse, "SELECT 1"), false, ""},
		{"THEN and ELSE before DO, a DROP inside", nest(7, thenElse, "DROP TABLE t"), true, "DROP"},
		{"CREATEs before AS", nest(7, routine, "SELECT 1"), false, ""},
		{"CREATEs before AS, a DROP inside", nest(7, routine, "DROP TABLE t"), true, "DROP"},
		// A rule's action is read as the rule's and as what follows DO:
		// twice a level, past the budget.
		{"a rule's DO block", nest(maxCodeDepth, "CREATE RULE r AS ON INSERT TO t DO DO TAG INNER TAG", "SELECT 1"), true, "too much code"},
	} {
		// The fastest of a few runs, so that one pause of the machine (a
		// slow CI runner's) is not taken for a blowup, which every run has.
		var a Analysis
		took := time.Duration(1 << 62)
		for range 3 {
			start := time.Now()
			a = Classify(c.sql, Postgres)
			took = min(took, time.Since(start))
		}
		if took > 50*time.Millisecond {
			t.Errorf("%s (%d bytes): took %v", c.name, len(c.sql), took)
		}
		if a.Dangerous != c.dangerous || !strings.Contains(a.Reason, c.reason) {
			t.Errorf("%s: got %+v, want dangerous %v for %q", c.name, a, c.dangerous, c.reason)
		}
	}

	// Legitimate code, however much of it, stays within the budget.
	body := strings.Repeat("EXECUTE 'SELECT 1'; ", 5000)
	if a := Classify("DO $$ BEGIN "+body+"END $$", Postgres); a.Dangerous {
		t.Errorf("5000 EXECUTEs: %+v", a)
	}
	// Each level's EXECUTEs are read a level deeper than its body.
	if a := Classify(nest(maxCodeDepth-1, "DO TAG BEGIN "+body+"INNER; END TAG", "SELECT 1"), Postgres); a.Dangerous {
		t.Errorf("5000 EXECUTEs a level, %d levels: %+v", maxCodeDepth-1, a)
	}
}

// nest puts levels of template into one another: each level's TAG is a
// dollar quote's tag of its own, and its INNER the level below it, down
// to inner.
func nest(levels int, template, inner string) string {
	s := inner
	for i := range levels {
		tag := "$t" + strconv.Itoa(i) + "$"
		s = strings.ReplaceAll(strings.ReplaceAll(template, "TAG", tag), "INNER", s)
	}
	return s
}

// A session or server can switch how strings are quoted: PostgreSQL's
// standard_conforming_strings off makes '\' an escape, MySQL's
// NO_BACKSLASH_ESCAPES makes it a character and its ANSI_QUOTES makes
// "…" a name. Text is read under every rule its engine can switch to.
func TestClassifyEscapeModes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		d         Dialect
		src       string
		read      bool
		dangerous bool
	}{
		{Postgres, `SELECT 'a\' , ' , pg_advisory_lock(1) --'`, false, false},
		{MySQL, `DELETE FROM t WHERE id = 'a\' OR 1=1 -- '`, false, true},
		{MySQL, `SELECT "a\" , GET_LOCK('x', 0) FROM (SELECT 1 AS "a\") t -- "`, false, false},
		{MySQL, `SELECT "a" , GET_LOCK('x', 0) FROM (SELECT 1 AS "a") t`, false, false},
		{MySQL, `SELECT 'it\'s'`, true, false},
		{MySQL, `SELECT 'O\'Brien' AS n, 'x' AS m`, true, false},
		{MySQL, `SELECT * FROM t WHERE a='O\'Brien' AND b='x'`, true, false},
		{MySQL, `SELECT "it\"s", "x"`, true, false},
		{Postgres, `SELECT E'a\'b'`, true, false},
		{Postgres, `SELECT 'C:\path'`, true, false},
		{Postgres, `SELECT $$a\$$, U&'b\0061'`, true, false},
	} {
		a := Classify(c.src, c.d)
		if (a.Class == Read) != c.read || a.Dangerous != c.dangerous {
			t.Errorf("%s: got %+v, want read %v dangerous %v", c.src, a, c.read, c.dangerous)
		}
		if a.Dangerous && a.Reason == "" {
			t.Errorf("%s: dangerous without a reason", c.src)
		}
	}
}

// MySQL's executable comments are code or text as each quoting rule reads
// where the strings around them end.
func TestClassifyExecutableEscapeModes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src  string
		read bool
	}{
		{`SELECT 'a\' /*! , SLEEP(1) */ '`, false},
		{`SELECT 'a\' /*! INTO OUTFILE '/tmp/x' */ -- '`, false},
		{`SELECT "a\" /*! , SLEEP(1) */ "`, false},
		{`SELECT '/*! DELETE FROM t */'`, true},
		{`SELECT 'it\'s' /*! , 1 */`, true},
	} {
		if a := ClassifyExecutable(c.src, MySQL); (a.Class == Read) != c.read {
			t.Errorf("%s: got %+v, want read %v", c.src, a, c.read)
		}
	}
	src := `SELECT 'a\' /*! , SLEEP(1) */ '`
	if got := TokenizeExecutable(src, MySQL); len(got) != 2 || !reflect.DeepEqual(got[0], Tokenize(UnwrapExecutable(src), MySQL)) {
		t.Errorf("TokenizeExecutable: %d readings, the first not the default's", len(got))
	}
	if a := ClassifyExecutable(src, Postgres); a != Classify(src, Postgres) {
		t.Errorf("Postgres has no executable comments: %+v", a)
	}
}

// A reading that is dangerous does not take away another's class: the
// policy reads the class alone too, to refuse writes on read-only
// connections. Not valid MySQL, but it must not read as less than its
// default reading does.
func TestClassifyStrictestKeepsClass(t *testing.T) {
	t.Parallel()
	src := `WITH x AS (PREPARE s FROM 'DELETE FROM t \''' WHERE id=1') SELECT 1 FOR UPDATE /* ' ) SELECT 1 */`
	def := classifyQuoted(UnwrapExecutable(src), MySQL, defaultQuoting(MySQL))
	got := ClassifyExecutable(src, MySQL)
	if classRank(got.Class) < classRank(def.Class) || def.Dangerous && !got.Dangerous {
		t.Fatalf("strictest %+v, less than the default reading %+v", got, def)
	}
}

// A versioned executable comment, which a server older than its version
// skips, and MariaDB's, which MySQL skips, are read both ways: what one
// hides from the other counts.
func TestClassifyExecutableVersions(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]Class{
		"/*M!999999 SELECT */ DELETE FROM t WHERE id = 1":           Write,
		"/*!99999 SELECT */ DELETE FROM t WHERE id = 1":             Write,
		"/*M! SELECT */ DELETE FROM t WHERE id = 1":                 Write,
		"/*!90000 SELECT */ /*!50000 DELETE */ FROM t WHERE id = 1": Write,
		"SELECT 1 /*!99999 , ' */ FROM t FOR UPDATE -- '":           Write,
		"/*!99999 x /* y */ DELETE FROM t WHERE id = 1 */ SELECT 1": Write,
		"/*!40101 SELECT 1 */":                                      Read,
		"SELECT 1 /*!50000 , 2 */ /*M!100000 , 3 */":                Read,
		"/*M!100000 SELECT 1 */":                                    Read,
		"SELECT 1 /*!99999 /* , SLEEP(1) */ */":                     Read,
		// TiDB runs /*T! … */, and /*T![feature] … */ where it has the
		// feature; MySQL and MariaDB skip both.
		"/*T! DELETE FROM t WHERE id = 1 */":                      Write,
		"/*T![clustered_index] DELETE FROM t WHERE id = 1 */":     Write,
		"SELECT 1 /*T![a, b] ; DELETE FROM t */":                  Write,
		"/*T! SELECT */ DELETE FROM t WHERE id = 1":               Write,
		"SELECT * FROM t /*T! FOR UPDATE */":                      Write,
		"SELECT 1 /*!99999 , ' */ /*T! FROM t FOR UPDATE -- ' */": Write,
		"SELECT 1 /*T![clustered_index] , 2 */":                   Read,
		// Each feature list runs or not as the server has its features.
		"SELECT * FROM t /*T![zz] ' */ /*T![clustered_index] FOR UPDATE */ /*T![zz] ' */":            Write,
		"SELECT * FROM t /*T![zz] ' */ /*T![clustered_index] INTO OUTFILE '/tmp/x' */ /*T![zz] ' */": Write,
		"SELECT * FROM t /*T![zz] ' */ /*T![placement] , 2 */ /*T![ttl] FOR UPDATE */ /*T![zz] ' */": Write,
		// A list TiDB cannot read is no list: the comment runs from its [.
		"SELECT 1 /*T![a,' ] */ ' , SLEEP(1) -- '": Write,
	} {
		if a := ClassifyExecutable(src, MySQL); a.Class != want {
			t.Errorf("%s: got %+v, want class %v", src, a, want)
		}
	}
	var many strings.Builder
	many.WriteString("SELECT 1")
	for v := range maxExecutableVersions + 1 {
		fmt.Fprintf(&many, " /*!%d , %d */", 50000+v, v)
	}
	if a := ClassifyExecutable(many.String(), MySQL); !a.Dangerous {
		t.Errorf("%d versions read: %+v", maxExecutableVersions+1, a)
	}
	many.Reset()
	many.WriteString("SELECT 1")
	for f := range maxExecutableFeatureLists + 1 {
		fmt.Fprintf(&many, " /*T![f%d] , %d */", f, f)
	}
	if a := ClassifyExecutable(many.String(), MySQL); !a.Dangerous {
		t.Errorf("%d feature lists read: %+v", maxExecutableFeatureLists+1, a)
	}
}

// MySQL ends an ordinary comment inside an executable one at its own */,
// and runs what follows: it is code, not comment.
func TestUnwrapExecutableNestedComment(t *testing.T) {
	t.Parallel()
	src := "SELECT 1 /*! , 2 /* x */ , 3 */ , 4"
	commas := 0
	for _, tok := range Tokenize(UnwrapExecutable(src), MySQL) {
		if tok.Kind == Punct && tok.Text == "," {
			commas++
		}
	}
	if commas != 3 {
		t.Fatalf("%q unwrapped to %q: %d commas, the server reads 3", src, UnwrapExecutable(src), commas)
	}
}

// An EXPLAIN option is a name, quoted or not: a quoted ANALYZE runs the
// statement and a quoted DEBUG keeps a bundle, as the servers read them. A
// U& name, or one with a UESCAPE, is not decoded, so it counts as both.
func TestClassifyExplainQuotedOptions(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]Class{
		`EXPLAIN ("analyze") DELETE FROM t WHERE id = 1`:                   Write,
		`EXPLAIN ("analyze", "verbose") DELETE FROM t WHERE id = 1`:        Write,
		`EXPLAIN (U&"analyze") DELETE FROM t WHERE id = 1`:                 Write,
		`EXPLAIN (U&"an!0061lyze" UESCAPE '!') DELETE FROM t WHERE id = 1`: Write,
		`EXPLAIN (U&"verbose") SELECT 1`:                                   Write,
		`EXPLAIN ("analyze" false) DELETE FROM t WHERE id = 1`:             Read,
		`EXPLAIN ("verbose") DELETE FROM t WHERE id = 1`:                   Read,
		`EXPLAIN ("analyze") SELECT 1`:                                     Read,
		`EXPLAIN ANALYZE ("debug") SELECT 1`:                               Write,
		`EXPLAIN ("analyze", "debug") SELECT 1`:                            Write,
		`EXPLAIN ANALYZE ("verbose") SELECT 1`:                             Read,
		`EXPLAIN ANALYZE ("verbose") DELETE FROM t WHERE id = 1`:           Write,
	} {
		if a := Classify(src, Postgres); a.Class != want {
			t.Errorf("%q: %+v, want class %v", src, a, want)
		}
	}
}

// CockroachDB runs the statement a "[ … ]" data source holds: the
// strictest of it and its statement counts. An array's subscript is no
// statement.
func TestClassifyBracketStatements(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src       string
		class     Class
		dangerous bool
	}{
		{"SELECT * FROM [DELETE FROM t WHERE id = 1 RETURNING a]", Write, false},
		{"SELECT * FROM [DELETE FROM t RETURNING a]", Write, true},
		{"SELECT * FROM t JOIN [UPDATE u SET a = 1 WHERE id = 2 RETURNING id] AS x ON true", Write, false},
		{"select * from [ insert into t values (1) returning a ]", Write, false},
		{"SELECT * FROM [EXPLAIN ANALYZE (DEBUG) SELECT 1]", Write, false},
		{"SELECT * FROM t, [UPSERT INTO u VALUES (1) RETURNING a]", Write, false},
		{"WITH x AS (SELECT * FROM [DELETE FROM t WHERE id = 1 RETURNING a]) SELECT * FROM x", Write, false},
		{"SELECT * FROM (SELECT * FROM [SELECT crdb_internal.reset_sql_stats()])", Write, false},
		{"SELECT * FROM [SHOW JOBS]", Read, false},
		{"SELECT * FROM [SELECT 1 AS a] WITH ORDINALITY", Read, false},
		{"SELECT query_id FROM [SHOW CLUSTER QUERIES]", Read, false},
		{"EXPLAIN SELECT * FROM [DELETE FROM t WHERE id = 1 RETURNING a]", Read, false},
		{"EXPLAIN ANALYZE SELECT * FROM [DELETE FROM t WHERE id = 1 RETURNING a]", Write, false},
		// Subscripts and arrays, as PostgreSQL writes them.
		{"SELECT a[1], a[1:2], b[i], ARRAY[1, 2], ARRAY[1, 2][1] FROM t", Read, false},
		{"SELECT arr[start:stop], arr[set], m[table] FROM t", Read, false},
		{`SELECT "a"[start], (f(x))[set], a[1][reset] FROM t`, Read, false},
		{"SELECT * FROM t@[1]", Read, false},
		// DuckDB's lists, which it reads in the same dialect.
		{"SELECT [start, stop], [start], [comment || 'x'], [set:2], [x FOR x IN l] FROM t", Read, false},
		{"SELECT * FROM [SELECT -1 AS a], [SELECT * FROM t]", Read, false},
	} {
		if a := Classify(c.src, Postgres); a.Class != c.class || a.Dangerous != c.dangerous {
			t.Errorf("%q: %+v, want class %v dangerous %v", c.src, a, c.class, c.dangerous)
		}
	}
	// Each nested source is read once more: too deep counts as unread.
	deep := strings.Repeat("WITH x AS (SELECT * FROM [", 3000) + "SELECT 1" + strings.Repeat("]) SELECT 1", 3000)
	if a := Classify(deep, Postgres); a.Class != Write || !a.Dangerous {
		t.Errorf("%d nested sources: %+v", 3000, a)
	}
}

func TestTiDBVersionedComments(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src       string
		class     Class
		verb      string
		dangerous bool
	}{
		{"/*T!40000 DROP TABLE users */", DDL, "DROP", true},
		{"/*T!40000 DELETE FROM users */", Write, "DELETE", true},
		{"/*T!40000 CREATE TABLE t (id int) */", DDL, "CREATE", false},
		{"/*T!99999 SELECT */ DELETE FROM users WHERE id = 1", Write, "DELETE", false},
		{"/*T!99999 SELECT */ DELETE FROM users", Write, "DELETE", true},
		{"SELECT 1 /*T!40000 , ' */ FROM t FOR UPDATE -- '", Write, "SELECT", false},
		{"/*T!99999 /* */ DELETE FROM users", Write, "DELETE", true},
		{"/*T!40000 SELECT 1 */", Read, "SELECT", false},
	} {
		a := ClassifyExecutable(c.src, MySQL)
		if a.Class != c.class || a.Verb != c.verb || a.Dangerous != c.dangerous {
			t.Errorf("%q: got %+v, want class %v verb %q dangerous %v", c.src, a, c.class, c.verb, c.dangerous)
		}
	}
	// Too many TiDB versioned comments hits the version cap.
	var many strings.Builder
	many.WriteString("SELECT 1")
	for v := range maxExecutableVersions + 1 {
		fmt.Fprintf(&many, " /*T!%d , %d */", 40000+v, v)
	}
	if a := ClassifyExecutable(many.String(), MySQL); !a.Dangerous {
		t.Errorf("%d TiDB versions read: %+v", maxExecutableVersions+1, a)
	}
}

func TestWithCycleMultiTokenAndDDLCTE(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src       string
		class     Class
		dangerous bool
	}{
		{"WITH RECURSIVE t(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM t WHERE n < 5) CYCLE n SET is_cycle TO -1 DEFAULT 0 USING path DELETE FROM users", Write, true},
		{"WITH RECURSIVE t(n) AS (SELECT 1) CYCLE n SET is_cycle TO +1 DEFAULT -1 USING path DELETE FROM users", Write, true},
		{"WITH RECURSIVE t(n) AS (SELECT 1) CYCLE n SET is_cycle TO TEXT 'Y' DEFAULT TEXT 'N' USING path DELETE FROM users", Write, true},
		{"WITH RECURSIVE t(n) AS (SELECT 1) CYCLE n SET is_cycle TO 'Y'::text DEFAULT 'N'::text USING path, u AS (DELETE FROM users) SELECT * FROM t", Write, true},
		{"WITH RECURSIVE t(n) AS (SELECT 1) CYCLE n SET is_cycle TO 'Y'::text DEFAULT 'N'::text USING path SELECT * FROM t", Read, false},
		{"WITH RECURSIVE t(n) AS (SELECT 1) CYCLE n SET is_cycle TO -1 DEFAULT 0 USING path SELECT * FROM t", Read, false},
		{"WITH x AS (CREATE TABLE t (id int)) SELECT 1", DDL, false},
		{"WITH x AS (ALTER TABLE t ADD COLUMN c int) SELECT 1", DDL, false},
		{"WITH x AS (DROP TABLE t) SELECT 1", DDL, true},
	} {
		a := Classify(c.src, Postgres)
		if a.Class != c.class || a.Dangerous != c.dangerous {
			t.Errorf("%q: got %+v, want class %v dangerous %v", c.src, a, c.class, c.dangerous)
		}
	}
}

func TestMySQLParenthesizedUnionIntoOutfile(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		d     Dialect
		src   string
		class Class
	}{
		{MySQL, "SELECT 1 UNION (SELECT * FROM users INTO OUTFILE '/tmp/pwn')", Write},
		{MySQL, "(SELECT 1) UNION (SELECT * FROM users INTO OUTFILE '/tmp/pwn')", Write},
		{MySQL, "SELECT 1 UNION (SELECT * FROM users INTO DUMPFILE '/tmp/pwn')", Write},
		{MySQL, "SELECT 1 INTO @v UNION (SELECT * FROM users INTO OUTFILE '/tmp/pwn')", Write},
		{MySQL, "SELECT 1 INTO @@global.max_connections", Write},
		{Postgres, "SELECT 1 INTO $1", Write},
		{MySQL, "SELECT 1 INTO @v", Read},
		{MySQL, "SELECT a, b INTO @v1, @v2 FROM t", Read},
	} {
		a := Classify(c.src, c.d)
		if a.Class != c.class {
			t.Errorf("%v %q: got %+v, want class %v", c.d, c.src, a, c.class)
		}
	}
}

func TestClassifyAdversarialNestingAndBudget(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		d         Dialect
		src       string
		wantWrite bool
		reason    string
	}{
		{"chained EXPLAIN ANALYZE", Postgres, strings.Repeat("EXPLAIN ANALYZE ", 200) + "SELECT 1", true, "too deep"},
		{"chained DECLARE CURSOR", Postgres, strings.Repeat("DECLARE c CURSOR FOR ", 200) + "SELECT 1", true, "too deep"},
		{"chained PREPARE", Postgres, strings.Repeat("PREPARE p AS ", 200) + "SELECT 1", false, "too deep"},
		{"chained WITH", Postgres, strings.Repeat("WITH x AS (SELECT 1) ", 70) + "SELECT 1", true, "too deep"},
		{"very long chained WITH", Postgres, strings.Repeat("WITH x AS (SELECT 1) ", 200) + "SELECT 1", true, "too much code"},
		{"nested WITH", Postgres, strings.Repeat("WITH x AS (", 70) + "SELECT 1" + strings.Repeat(") SELECT 1", 70), true, "too deep"},
		{"BEGIN LOOP O(N^2) in DO", Postgres, "DO $$ BEGIN " + strings.Repeat("LOOP ", 1000) + "SELECT 1; END $$", true, "too much code"},
		{"BEGIN ATOMIC LOOP O(N^2)", Postgres, "CREATE FUNCTION f() RETURNS void LANGUAGE sql BEGIN ATOMIC " + strings.Repeat("LOOP ", 1000) + "SELECT 1; SELECT 2; END", false, "too much code"},
		{"chained MariaDB ANALYZE", MySQL, strings.Repeat("ANALYZE (", 100) + "SELECT 1" + strings.Repeat(")", 100), true, "too deep"},
		{"nested T-SQL WITH XMLNAMESPACES", TSQL, strings.Repeat("WITH XMLNAMESPACES('a' AS a), x AS (", 70) + "SELECT 1" + strings.Repeat(") SELECT 1", 70), true, "too deep"},
		{"Oracle deep parens EXECUTE IMMEDIATE", Oracle, "EXECUTE IMMEDIATE " + strings.Repeat("(", 10000) + "'DROP TABLE t'" + strings.Repeat(")", 10000), true, "DROP"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			a := Classify(c.src, c.d)
			if took := time.Since(start); took > 500*time.Millisecond {
				t.Errorf("%s took %v", c.name, took)
			}
			if !a.Dangerous {
				t.Errorf("%s: expected Dangerous=true, got %+v", c.name, a)
			}
			if c.wantWrite && a.Class != Write {
				t.Errorf("%s: expected Class=Write, got %+v", c.name, a)
			}
			if !strings.Contains(a.Reason, c.reason) {
				t.Errorf("%s: reason %q does not contain %q", c.name, a.Reason, c.reason)
			}
		})
	}
}
