package db

import (
	"context"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// onConnectSQLite opens a SQLite file whose connection runs statements
// on connect.
func onConnectSQLite(t *testing.T, name, statements string) (Config, *DB, error) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), name+".sqlite")
	if r, _ := SQL(SQLite); r.CreateFile(ctx, path) != nil {
		t.Fatalf("cannot create %s", path)
	}
	cfg := Config{Name: name, Engine: SQLite, Database: path, OnConnect: OnConnect{Statements: statements}}
	d, err := Open(ctx, cfg, nil)
	if err == nil {
		t.Cleanup(func() { d.Close() })
	}
	return cfg, d, err
}

const markStatements = "PRAGMA cache_size = -4321; CREATE TEMP TABLE marker (x INTEGER)"

// checkMarked fails unless what markStatements set is on q's connection.
func checkMarked(t *testing.T, q runner, which string) {
	t.Helper()
	ctx := context.Background()
	var size int
	rows, err := q.QueryContext(ctx, "PRAGMA cache_size")
	if err != nil {
		t.Fatalf("%s: %v", which, err)
	}
	for rows.Next() {
		rows.Scan(&size)
	}
	rows.Close()
	if size != -4321 {
		t.Errorf("%s: cache_size %d, want -4321", which, size)
	}
	if _, err := q.ExecContext(ctx, "INSERT INTO temp.marker VALUES (1)"); err != nil {
		t.Errorf("%s: the temporary table is missing: %v", which, err)
	}
}

// Each new connection of a pool runs the statements, not only the first.
func TestStatementsRunOnEachNewConnection(t *testing.T) {
	ctx := context.Background()
	_, d, err := onConnectSQLite(t, "each", markStatements)
	if err != nil {
		t.Fatal(err)
	}
	a, err := d.SQL.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := d.SQL.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	checkMarked(t, a, "first connection")
	checkMarked(t, b, "second connection")
}

// A failing statement fails the open, placed at the statements' hop,
// with its number; the driver connection it ran on is closed.
func TestStatementErrorFailsOpen(t *testing.T) {
	_, _, err := onConnectSQLite(t, "bad", "PRAGMA cache_size = 100; SELECT * FROM no_such_table; PRAGMA cache_size = 200")
	var se *StatementError
	if !errors.As(err, &se) {
		t.Fatalf("Open: %v, want a *StatementError", err)
	}
	if se.N != 2 || se.Of != 3 || se.Text != "SELECT * FROM no_such_table" || se.Err == nil {
		t.Fatalf("StatementError %+v", se)
	}
	if HopOf(err) != StageStatements {
		t.Fatalf("HopOf = %v, want StageStatements", HopOf(err))
	}

	// An error whose message quotes a secret is redacted, and still placed.
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "secret.sqlite")
	if r, _ := SQL(SQLite); r.CreateFile(ctx, path) != nil {
		t.Fatal("cannot create the file")
	}
	cfg := Config{Name: "secret", Engine: SQLite, Database: path, Password: "hidden_table_name", OnConnect: OnConnect{Statements: "SELECT * FROM hidden_table_name"}}
	_, err = Open(ctx, cfg, nil)
	var re *redactedError
	if !errors.As(err, &re) || HopOf(err) != StageStatements {
		t.Fatalf("Open quoting a secret: %v (%T), hop %v", err, err, HopOf(err))
	}
}

// Each statement is recorded as sent, before what the pool sent without
// them, which is otherwise unchanged.
func TestStatementsAudited(t *testing.T) {
	l := captureSends(t, "plain")
	if _, _, err := onConnectSQLite(t, "plain", ""); err != nil {
		t.Fatal(err)
	}
	plain := texts(l.take())

	l = captureSends(t, "audited")
	if _, _, err := onConnectSQLite(t, "audited", markStatements); err != nil {
		t.Fatal(err)
	}
	got := l.take()
	want := append([]string{"PRAGMA cache_size = -4321", "CREATE TEMP TABLE marker (x INTEGER)"}, plain...)
	if !slices.Equal(texts(got), want) {
		t.Fatalf("recorded %q, want %q", texts(got), want)
	}
	for _, s := range got[:2] {
		if s.Err != nil || s.Database != "" {
			t.Errorf("statement recorded as %+v", s)
		}
	}

	l = captureSends(t, "failed")
	if _, _, err := onConnectSQLite(t, "failed", "SELECT * FROM no_such_table"); err == nil {
		t.Fatal("opened")
	}
	if got := l.take(); len(got) != 1 || got[0].Text != "SELECT * FROM no_such_table" || got[0].Err == nil {
		t.Fatalf("a failed statement recorded as %+v", got)
	}
}

// Opening reports the statements' stage after the server's, once, and
// only when there are statements.
func TestStatementsReportStage(t *testing.T) {
	for _, c := range []struct {
		statements string
		want       []ConnectStage
	}{
		{"", []ConnectStage{StageServer, StageDone}},
		{markStatements, []ConnectStage{StageServer, StageStatements, StageDone}},
	} {
		path := filepath.Join(t.TempDir(), "stages.sqlite")
		if r, _ := SQL(SQLite); r.CreateFile(context.Background(), path) != nil {
			t.Fatal("cannot create the file")
		}
		var got []ConnectStage
		ctx := WithConnectProgress(context.Background(), func(s ConnectStage) { got = append(got, s) })
		cfg := Config{Name: "stages", Engine: SQLite, Database: path, OnConnect: OnConnect{Statements: c.statements}}
		s, err := OpenStore(ctx, cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		if !slices.Equal(got, c.want) {
			t.Errorf("statements %q: stages %v, want %v", c.statements, got, c.want)
		}
	}
}

// A session whose connection was lost is told so once, and its new
// connection has the statements again.
func TestStatementsSurviveReconnect(t *testing.T) {
	ctx := context.Background()
	_, d, err := onConnectSQLite(t, "reconnect", markStatements)
	if err != nil {
		t.Fatal(err)
	}
	s, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Exec(ctx, "INSERT INTO temp.marker VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	s.drop() // as after a lost connection
	if _, err := s.Exec(ctx, "SELECT 1"); !errors.Is(err, ErrSessionReset) {
		t.Fatalf("after the lost connection: %v, want ErrSessionReset", err)
	}
	checkMarked(t, s.q, "the new connection")
	var n int
	rows, err := s.q.QueryContext(ctx, "SELECT count(*) FROM temp.marker")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		rows.Scan(&n)
	}
	rows.Close()
	if n != 1 {
		t.Fatalf("the temporary table holds %d rows, want the 1 checkMarked put in a new one", n)
	}
}

// DuckDB and in-memory SQLite have one connection: the statements run
// once on it, whatever the sessions.
func TestStatementsOnOneConnection(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		engine     Engine
		database   string
		statements string
		check      string
		want       string
	}{
		{SQLite, ":memory:", "PRAGMA cache_size = -4321", "PRAGMA cache_size", "-4321"},
		{DuckDB, ":memory:", "SET threads = 3", "SELECT current_setting('threads')", "3"},
	} {
		t.Run(c.engine.Label(), func(t *testing.T) {
			name := "one " + string(c.engine)
			l := captureSends(t, name)
			d, err := Open(ctx, Config{Name: name, Engine: c.engine, Database: c.database, OnConnect: OnConnect{Statements: c.statements}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			for range 2 {
				s, err := d.Session(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if row, _ := queryOne(t, s, c.check); Display(row[0]) != c.want {
					t.Errorf("%s: %v, want %s", c.check, row, c.want)
				}
				s.Close()
			}
			ran := 0
			for _, s := range l.take() {
				if s.Text == c.statements {
					ran++
				}
			}
			if ran != 1 {
				t.Fatalf("the statement ran %d times, want 1", ran)
			}
		})
	}
}

// clickhouseNativeHello encodes the 5-column, 1-row Native block
// (with preflight revision >= DBMS_MIN_REVISION_WITH_CUSTOM_SERIALIZATION)
// that clickhouse-go's HTTP queryHello expects, returning revision 0 so
// subsequent blocks decode without BlockInfo/hasCustom headers.
func clickhouseNativeHello(readOnly uint8) []byte {
	var b []byte
	putStr := func(s string) {
		b = append(b, byte(len(s)))
		b = append(b, s...)
	}
	b = append(b, 1, 0, 2, 0xff, 0xff, 0xff, 0xff, 0) // BlockInfo (field1=false, field2=-1, end=0)
	b = append(b, 5, 1)                               // 5 columns, 1 row
	putStr("d")
	putStr("String")
	b = append(b, 0) // hasCustom = false
	putStr("ch")
	putStr("v")
	putStr("String")
	b = append(b, 0)
	putStr("24.1.0")
	putStr("rev")
	putStr("UInt32")
	b = append(b, 0)
	b = binary.LittleEndian.AppendUint32(b, 0)
	putStr("tz")
	putStr("String")
	b = append(b, 0)
	putStr("UTC")
	putStr("ro")
	putStr("UInt8")
	b = append(b, 0)
	b = append(b, readOnly)
	return b
}

// clickhouseNativeUInt64 encodes a 1-row, 1-column UInt64 Native block as
// clickhouse-go's HTTP transport decodes it (revision 0).
func clickhouseNativeUInt64(v uint64) []byte {
	var b []byte
	b = append(b, 1, 1) // 1 column, 1 row
	b = append(b, 1, 'r')
	b = append(b, byte(len("UInt64")))
	b = append(b, "UInt64"...)
	b = binary.LittleEndian.AppendUint64(b, v)
	return b
}

// A read-only ClickHouse connection probes the user's readonly level without
// running OnConnect.Statements, then opens the real pool with readonly=2
// when level==0 (or without when level!=0), reusing the probe only when
// level!=0 and no OnConnect.Statements exist.
func TestClickHouseReadOnlyProbeSkipsOnConnectStatements(t *testing.T) {
	type seenReq struct {
		query    string
		readonly string
	}
	for _, tc := range []struct {
		name        string
		level       uint64
		stmts       []string
		wantProbeRO string
		wantStmtRO  string
		wantHellos  int
	}{
		{name: "writable user with statements", level: 0, stmts: []string{"SET max_threads = 2"}, wantProbeRO: "", wantStmtRO: "2", wantHellos: 2},
		{name: "server readonly user with statements", level: 1, stmts: []string{"SET max_threads = 2"}, wantProbeRO: "", wantStmtRO: "", wantHellos: 2},
		{name: "server readonly user without statements", level: 1, stmts: nil, wantProbeRO: "", wantHellos: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var reqs []seenReq
			hellos := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				q := strings.TrimSpace(string(body))
				if q == "" {
					q = r.URL.Query().Get("query")
				}
				if strings.Contains(q, "displayName()") {
					mu.Lock()
					hellos++
					mu.Unlock()
					w.Write(clickhouseNativeHello(uint8(tc.level)))
					return
				}
				mu.Lock()
				reqs = append(reqs, seenReq{query: q, readonly: r.URL.Query().Get("readonly")})
				mu.Unlock()
				if strings.Contains(q, "getSetting('readonly')") {
					w.Write(clickhouseNativeUInt64(tc.level))
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			u, _ := url.Parse(srv.URL)
			port, _ := strconv.Atoi(u.Port())
			cfg := Config{Name: "ch-ro-" + tc.name, Engine: ClickHouse, Host: "127.0.0.1", Port: port, ClickHouseProtocol: ClickHouseHTTP, ReadOnly: true}
			w := wire{who: newSendsAs(cfg), engine: ClickHouse, statements: tc.stmts}
			pool, err := (clickhouseEngine{}).open(context.Background(), cfg, endpoint{host: "127.0.0.1", port: port, serverName: "127.0.0.1"}, nil, w)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.sql.Close()

			// During open(), ONLY the readonly probe may have run; no OnConnect
			// statement may have run on the probe connection.
			mu.Lock()
			afterOpen := slices.Clone(reqs)
			mu.Unlock()
			if len(afterOpen) != 1 || !strings.Contains(afterOpen[0].query, "getSetting('readonly')") || afterOpen[0].readonly != tc.wantProbeRO {
				t.Fatalf("after open: got %+v, want only readonly probe with readonly=%q", afterOpen, tc.wantProbeRO)
			}

			// First statement on the opened pool triggers OnConnect.Statements
			// (if any) with the final pool's readonly setting.
			if _, err := pool.sql.ExecContext(context.Background(), "SELECT 1"); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			all := slices.Clone(reqs)
			gotHellos := hellos
			mu.Unlock()
			if gotHellos != tc.wantHellos {
				t.Fatalf("server hellos = %d, want %d (reqs: %+v)", gotHellos, tc.wantHellos, all)
			}
			if len(tc.stmts) > 0 {
				if len(all) < 3 || !strings.Contains(all[1].query, "SET max_threads = 2") || all[1].readonly != tc.wantStmtRO {
					t.Fatalf("statements on final pool: %+v, want SET max_threads = 2 with readonly=%q", all, tc.wantStmtRO)
				}
			} else if len(all) != 2 || all[1].readonly != "" {
				t.Fatalf("reused probe pool: %+v", all)
			}
		})
	}
}

func TestCancelConnectorSkipsOnConnectStatements(t *testing.T) {
	ctx := context.Background()

	t.Run("postgres", func(t *testing.T) {
		cfg := (&pgFake{}).start(t)
		cfg.Name = "pg-cancel-onconnect"
		cfg.CancelWith = CancelByStatement
		l := captureSends(t, cfg.Name)
		w := wire{who: newSendsAs(cfg), engine: Postgres, statements: []string{"SET application_name = 'user-init'"}}
		p, err := (postgresEngine{}).open(ctx, cfg, endpoint{host: cfg.Host, port: cfg.Port, serverName: cfg.Host}, nil, w)
		if err != nil {
			t.Fatal(err)
		}
		defer p.sql.Close()

		// Pool connection runs OnConnect.Statements and audits both.
		if _, err := p.sql.ExecContext(ctx, "SELECT 1"); err != nil {
			t.Fatal(err)
		}
		if got := texts(l.take()); !slices.Equal(got, []string{"SET application_name = 'user-init'", "SELECT 1"}) {
			t.Fatalf("pool sends = %q, want [SET application_name = 'user-init', SELECT 1]", got)
		}

		// Cancel connector audits pg_cancel_backend without running OnConnect.Statements.
		cc, err := p.connector.Connect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cc.(driver.ExecerContext).ExecContext(ctx, "SELECT pg_cancel_backend(1)", nil); err != nil {
			cc.Close()
			t.Fatal(err)
		}
		cc.Close()
		if got := texts(l.take()); !slices.Equal(got, []string{"SELECT pg_cancel_backend(1)"}) {
			t.Fatalf("cancelConnector sends = %q, want [SELECT pg_cancel_backend(1)]", got)
		}
	})

	for _, tc := range []struct {
		engine        Engine
		wantOnConnect []string
	}{
		{MySQL, []string{"SET transaction_read_only = 1"}},
		{MariaDB, []string{"SET tx_read_only = 1"}},
		{TiDB, nil},
	} {
		t.Run(string(tc.engine), func(t *testing.T) {
			r, _ := SQL(tc.engine)
			cfg := Config{Name: "cancel-" + string(tc.engine), Engine: tc.engine, User: "u", ReadOnly: true}
			w := wire{who: newSendsAs(cfg), engine: tc.engine, statements: []string{"SET @user_init = 1"}}
			p, err := r.open(ctx, cfg, endpoint{host: "127.0.0.1", port: 1}, nil, w)
			if err != nil {
				t.Fatal(err)
			}
			defer p.sql.Close()
			c, ok := p.connector.(*wireConnector)
			if !ok {
				t.Fatalf("connector = %T, want *wireConnector", p.connector)
			}
			if len(c.statements) != 0 {
				t.Errorf("cancel connector statements = %q, want none", c.statements)
			}
			if c.who == nil {
				t.Errorf("cancel connector lost wire.who auditing")
			}
			if !slices.Equal(c.onConnect, tc.wantOnConnect) {
				t.Errorf("cancel connector onConnect = %q, want %q", c.onConnect, tc.wantOnConnect)
			}
		})
	}
}
