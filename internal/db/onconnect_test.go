package db

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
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
