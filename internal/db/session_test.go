package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func sqliteFile(t *testing.T) Config {
	path := filepath.Join(t.TempDir(), "s.sqlite")
	os.WriteFile(path, nil, 0o600)
	return Config{Name: "s", Engine: SQLite, Database: path}
}

// A closed session never reconnects: what follows its Close would run
// outside its transaction.
func TestClosedSessionRefusesStatements(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, sqliteFile(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SQL.Exec("CREATE TABLE t (a INT)")
	s, _ := d.Session(ctx)
	s.Begin(ctx)
	s.Exec(ctx, "INSERT INTO t VALUES (1)")
	s.Close()
	if _, err := s.Exec(ctx, "INSERT INTO t VALUES (2)"); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("a statement after Close: %v", err)
	}
	var n int
	d.SQL.QueryRow("SELECT count(*) FROM t").Scan(&n)
	if n != 0 {
		t.Fatalf("%d rows: the closed session's transaction was not rolled back, or a later statement ran", n)
	}
}

// On a pool of one connection, closing a session leaves another's
// transaction alone.
func TestSharedTransactionBelongsToItsSession(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, Config{Name: "m", Engine: SQLite, Database: ":memory:"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SQL.Exec("CREATE TABLE t (a INT)")
	s1, _ := d.Session(ctx)
	s2, _ := d.Session(ctx)
	if err := s1.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	s1.Exec(ctx, "INSERT INTO t VALUES (1)")
	s2.Close()
	if s1.Tx() != TxOpen {
		t.Fatalf("tx %v after another session closed", s1.Tx())
	}
	if err := s1.Rollback(ctx); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	var n int
	d.SQL.QueryRow("SELECT count(*) FROM t").Scan(&n)
	if n != 0 || s1.Tx() != TxNone {
		t.Fatalf("after rollback: %d rows, tx %v", n, s1.Tx())
	}
	// Closing the session that began it rolls it back, and frees it.
	s1.Begin(ctx)
	s1.Close()
	s3, _ := d.Session(ctx)
	if s3.Tx() != TxNone {
		t.Fatalf("tx %v after its session closed", s3.Tx())
	}
}

// On a pool of one connection, only the session that began the shared
// transaction commits or rolls it back, closing included: another's
// Commit and Rollback send nothing, and none is sent when no transaction
// is open, as for a session that missed another's COMMIT.
// A statement typed to begin or end a transaction, run by a session that
// does not own the one open on a pool of one connection, is refused once
// it holds the connection: nothing is sent.
func TestNonOwnerTransactionControlRefused(t *testing.T) {
	ctx := context.Background()
	for _, cfg := range []Config{
		{Name: "duck", Engine: DuckDB, Database: ":memory:"},
		{Name: "m", Engine: SQLite, Database: ":memory:"},
	} {
		t.Run(string(cfg.Engine), func(t *testing.T) {
			d, err := Open(ctx, cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			d.SQL.Exec("CREATE TABLE t (a INT)")
			a, _ := d.Session(ctx)
			defer a.Close()
			b, _ := d.Session(ctx)
			defer b.Close()
			if _, err := b.ExecTransactionControl(ctx, "BEGIN"); err != nil {
				t.Fatalf("BEGIN with none open: %v", err)
			}
			if _, err := b.ExecTransactionControl(ctx, "ROLLBACK"); err != nil {
				t.Fatalf("its own ROLLBACK: %v", err)
			}
			if _, err := a.Exec(ctx, "BEGIN"); err != nil {
				t.Fatal(err)
			}
			if _, err := a.Exec(ctx, "INSERT INTO t VALUES (1)"); err != nil {
				t.Fatal(err)
			}
			for _, q := range []string{"COMMIT", "ROLLBACK", "BEGIN"} {
				if _, err := b.ExecTransactionControl(ctx, q); !errors.Is(err, ErrNotOwner) {
					t.Fatalf("another session's %s: %v", q, err)
				}
			}
			if state, owner := d.SharedTx(); state != TxOpen || owner != a {
				t.Fatalf("the transaction: %v, owned by a %v", state, owner == a)
			}
			if _, err := a.ExecTransactionControl(ctx, "ROLLBACK"); err != nil {
				t.Fatalf("the owner's ROLLBACK: %v", err)
			}
		})
	}
}

// Begin, and an atomic change's BEGIN, inside another session's shared
// transaction are refused while they hold the connection: nothing is
// sent, so DuckDB's transaction is not aborted by a failed BEGIN.
func TestNonOwnerBeginRefused(t *testing.T) {
	ctx := context.Background()
	for _, cfg := range []Config{
		{Name: "duck", Engine: DuckDB, Database: ":memory:"},
		{Name: "m", Engine: SQLite, Database: ":memory:"},
	} {
		t.Run(string(cfg.Engine), func(t *testing.T) {
			d, err := Open(ctx, cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			d.SQL.Exec("CREATE TABLE t (a INT)")
			a, _ := d.Session(ctx)
			defer a.Close()
			b, _ := d.Session(ctx)
			defer b.Close()
			if err := a.Begin(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := a.Exec(ctx, "INSERT INTO t VALUES (1)"); err != nil {
				t.Fatal(err)
			}
			if err := b.Begin(ctx); !errors.Is(err, ErrNotOwner) {
				t.Fatalf("another session's Begin: %v, want ErrNotOwner", err)
			}
			var sent []string
			change := SchemaChange{Atomic: true, Steps: []Step{{SQL: "CREATE TABLE u (a INT)"}}}
			err = b.Apply(ctx, change, func(stmt string, _ int64, _ time.Duration, err error) {
				if err == nil {
					sent = append(sent, stmt)
				}
			})
			if !errors.Is(err, ErrNotOwner) || len(sent) > 0 {
				t.Fatalf("another session's atomic change: %v, ran %q; want ErrNotOwner and nothing", err, sent)
			}
			if state, owner := d.SharedTx(); state != TxOpen || owner != a {
				t.Fatalf("the transaction: %v, owned by a %v", state, owner == a)
			}
			if _, err := a.Exec(ctx, "INSERT INTO t VALUES (2)"); err != nil {
				t.Fatalf("the owner's next statement: %v", err)
			}
			if err := a.Commit(ctx); err != nil {
				t.Fatalf("the owner's Commit: %v", err)
			}
			var n int
			if err := d.SQL.QueryRowContext(ctx, "SELECT count(*) FROM t").Scan(&n); err != nil || n != 2 {
				t.Fatalf("%d rows (%v), want the owner's 2", n, err)
			}
		})
	}
}

func TestNonOwnerCannotEndSharedTx(t *testing.T) {
	ctx := context.Background()
	for _, cfg := range []Config{
		{Name: "duck", Engine: DuckDB, Database: ":memory:"},
		{Name: "m", Engine: SQLite, Database: ":memory:"},
	} {
		t.Run(string(cfg.Engine), func(t *testing.T) {
			d, err := Open(ctx, cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			d.SQL.Exec("CREATE TABLE t (a INT)")
			a, _ := d.Session(ctx)
			defer a.Close()
			b, _ := d.Session(ctx)
			defer b.Close()
			count := func() int {
				t.Helper()
				c, err := a.Query(ctx, "SELECT count(*) FROM t")
				if err != nil {
					t.Fatal(err)
				}
				rows, err := c.Fetch(1)
				if err != nil {
					t.Fatal(err)
				}
				n, _ := strconv.Atoi(Display(rows[0][0]))
				return n
			}
			if err := a.Begin(ctx); err != nil {
				t.Fatal(err)
			}
			a.Exec(ctx, "INSERT INTO t VALUES (1)")
			if err := b.Commit(ctx); !errors.Is(err, ErrNotOwner) {
				t.Fatalf("another session's Commit: %v, want ErrNotOwner", err)
			}
			if err := b.Rollback(ctx); !errors.Is(err, ErrNotOwner) {
				t.Fatalf("another session's Rollback: %v, want ErrNotOwner", err)
			}
			closing, _ := d.Session(ctx)
			closing.Exec(ctx, "SELECT 1")
			closing.Close()
			if state, owner := d.SharedTx(); state != TxOpen || owner != a || count() != 1 {
				t.Fatalf("after another session's Commit, Rollback and Close: %v, owned by a %v, %d rows", state, owner == a, count())
			}
			if err := a.Commit(ctx); err != nil {
				t.Fatalf("the owner's Commit: %v", err)
			}
			for _, s := range []*Session{a, b} {
				if err := s.Commit(ctx); !errors.Is(err, ErrNoTransaction) {
					t.Fatalf("Commit with no transaction open: %v, want ErrNoTransaction", err)
				}
				if err := s.Rollback(ctx); !errors.Is(err, ErrNoTransaction) {
					t.Fatalf("Rollback with no transaction open: %v, want ErrNoTransaction", err)
				}
			}
			// a missed b's typed COMMIT and the transaction b began after
			// it: a's Roll Back must not take b's row.
			a.Begin(ctx)
			b.Exec(ctx, "COMMIT")
			b.Begin(ctx)
			b.Exec(ctx, "INSERT INTO t VALUES (2)")
			if err := a.Rollback(ctx); !errors.Is(err, ErrNotOwner) {
				t.Fatalf("a stale owner's Rollback: %v, want ErrNotOwner", err)
			}
			if err := b.Commit(ctx); err != nil {
				t.Fatalf("b's Commit: %v", err)
			}
			if n := count(); n != 2 {
				t.Fatalf("%d rows, want 2: a's Rollback took b's transaction", n)
			}
		})
	}

	// Elsewhere each session's own connection answers for itself.
	d, err := Open(ctx, sqliteFile(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s, _ := d.Session(ctx)
	defer s.Close()
	if err := s.Rollback(ctx); err == nil || errors.Is(err, ErrNoTransaction) {
		t.Fatalf("Rollback with none open on a file's connection: %v, want the server's error", err)
	}
	if state, owner := d.SharedTx(); state != TxNone || owner != nil {
		t.Fatalf("SharedTx of a pool of many: %v, %v", state, owner)
	}
}

// Closing a session closes its connection rather than pool it, where the
// next session would inherit its settings and its transaction; the one
// connection a pool of one shares stays.
func TestCloseDiscardsConnection(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, sqliteFile(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SQL.Exec("CREATE TABLE t (a INT)")
	s, _ := d.Session(ctx)
	for _, q := range []string{"PRAGMA foreign_keys = 0", "/* why */ BEGIN", "INSERT INTO t VALUES (1)"} {
		if _, err := s.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	s.Close()
	if n := d.SQL.Stats().OpenConnections; n != 0 {
		t.Fatalf("%d connections open after Close: the session's went back to the pool", n)
	}
	s2, _ := d.Session(ctx)
	defer s2.Close()
	c, err := s2.Query(ctx, "PRAGMA foreign_keys")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.Fetch(1)
	if err != nil || len(rows) != 1 || Display(rows[0][0]) != "1" {
		t.Fatalf("foreign_keys in the next session: %v %v", rows, err)
	}
	var n int
	d.SQL.QueryRow("SELECT count(*) FROM t").Scan(&n)
	if n != 0 {
		t.Fatalf("%d rows: the closed session's transaction was committed", n)
	}

	m, err := Open(ctx, Config{Name: "m", Engine: SQLite, Database: ":memory:"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	s3, _ := m.Session(ctx)
	if _, err := s3.Exec(ctx, "CREATE TABLE kept (a INT)"); err != nil {
		t.Fatal(err)
	}
	s3.Close()
	if n := m.SQL.Stats().OpenConnections; n != 1 {
		t.Fatalf("%d connections open after Close on a pool of one", n)
	}
	if _, err := m.SQL.Exec("SELECT * FROM kept"); err != nil {
		t.Fatalf("the shared in-memory database went with the session: %v", err)
	}
}

// A session owns the transaction open on its own connection; on a pool of
// one, only the session that began the shared transaction owns it.
func TestOwnsTx(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, sqliteFile(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s, _ := d.Session(ctx)
	defer s.Close()
	if s.OwnsTx() {
		t.Fatal("owns a transaction before BEGIN")
	}
	s.Begin(ctx)
	if !s.OwnsTx() {
		t.Fatal("does not own the transaction it began")
	}
	s.Rollback(ctx)
	if s.OwnsTx() {
		t.Fatal("owns a transaction after ROLLBACK")
	}

	m, err := Open(ctx, Config{Name: "m", Engine: SQLite, Database: ":memory:"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	a, _ := m.Session(ctx)
	b, _ := m.Session(ctx)
	defer a.Close()
	defer b.Close()
	if err := a.Begin(ctx); err != nil {
		t.Fatal(err)
	}
	if !a.OwnsTx() || b.OwnsTx() || b.Tx() != TxOpen {
		t.Fatalf("shared transaction: a owns %v, b owns %v, b sees %v", a.OwnsTx(), b.OwnsTx(), b.Tx())
	}
	a.Rollback(ctx)
	if a.OwnsTx() || b.OwnsTx() {
		t.Fatal("a transaction owned after ROLLBACK")
	}
}

// An explain's steps run around its statement on the session's one
// connection, which a temporary table shows; After runs even when the
// statement failed or was cancelled, or a Before step failed, and a
// connection whose After failed is dropped rather than kept as Before
// left it.
func TestExplainRunAfterOnFailure(t *testing.T) {
	const steps = "SELECT group_concat(step, ',') FROM explain_steps"
	before := []string{"CREATE TEMP TABLE explain_steps (step TEXT)", "INSERT INTO explain_steps VALUES ('before')"}
	after := []string{"INSERT INTO explain_steps VALUES ('after')"}
	for _, c := range []struct {
		name      string
		run       ExplainRun
		statement func(ctx context.Context, s *Session, cancel func()) error
		err       string // what the run's error holds
		ran       bool   // whether the statement ran
		sent      []string
		left      string // explain_steps after the run; "" when the table went with the connection
	}{
		{"the statement fails", ExplainRun{Before: before, After: after},
			func(ctx context.Context, s *Session, _ func()) error {
				s.Exec(ctx, "INSERT INTO explain_steps VALUES ('statement')")
				return errors.New("the statement failed")
			}, "the statement failed", true, append(append([]string{}, before...), after...), "before,statement,after"},
		{"the run is cancelled", ExplainRun{Before: before, After: after},
			func(ctx context.Context, s *Session, cancel func()) error {
				s.Exec(ctx, "INSERT INTO explain_steps VALUES ('statement')")
				cancel()
				return ctx.Err()
			}, "context canceled", true, append(append([]string{}, before...), after...), "before,statement,after"},
		{"a step before fails", ExplainRun{Before: []string{before[0], "NOT SQL", before[1]}, After: after},
			nil, "syntax error", false, []string{before[0], "NOT SQL", after[0]}, "after"},
		{"a step after fails", ExplainRun{Before: before, After: []string{"NOT SQL", after[0]}},
			func(ctx context.Context, s *Session, _ func()) error { return nil },
			"syntax error", true, append(append([]string{}, before...), "NOT SQL", after[0]), ""},
		{"no steps", ExplainRun{},
			func(ctx context.Context, s *Session, _ func()) error { return nil }, "", true, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			bg := context.Background()
			d, err := Open(bg, sqliteFile(t), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			s, _ := d.Session(bg)
			defer s.Close()
			ctx, cancel := context.WithCancel(bg)
			defer cancel()
			var sent []string
			ran := false
			err = s.RunExplain(ctx, c.run, func(sql string, _ time.Duration, _ error) { sent = append(sent, sql) }, func(ctx context.Context) error {
				ran = true
				if c.statement == nil {
					t.Fatal("the statement ran after a step before it failed")
				}
				return c.statement(ctx, s, cancel)
			})
			if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
				t.Fatalf("error %v, want %q", err, c.err)
			}
			if ran != c.ran || !slices.Equal(sent, c.sent) {
				t.Fatalf("ran %v, steps %q", ran, sent)
			}
			if c.left == "" {
				if c.run.After != nil {
					// Dropped: the next statement is told, once, and the
					// connection is a new one.
					if _, err := s.Exec(bg, "SELECT 1"); !errors.Is(err, ErrSessionReset) {
						t.Fatalf("after a failed step after: %v", err)
					}
					if _, err := s.Query(bg, steps); err == nil {
						t.Fatal("the connection Before set up was kept")
					}
				}
				return
			}
			cur, err := s.Query(bg, steps)
			if err != nil {
				t.Fatal(err)
			}
			rows, _ := cur.Fetch(1)
			if got := rows[0][0]; got != c.left {
				t.Fatalf("steps %v, want %q", got, c.left)
			}
		})
	}
}

// A session keeps the first messages of a run, a loop of PRINTs not
// filling memory, and says how many more came.
func TestSessionMessagesCapped(t *testing.T) {
	s := &Session{}
	for i := range maxMessages + 5 {
		s.messages.add(fmt.Sprint(i))
	}
	got := s.TakeMessages()
	if len(got) != maxMessages+1 || got[maxMessages-1] != fmt.Sprint(maxMessages-1) || got[maxMessages] != "5 more messages not shown." {
		t.Fatalf("%d messages, the last %q", len(got), got[len(got)-1])
	}
	s.messages.add("next")
	if got := s.TakeMessages(); len(got) != 1 || got[0] != "next" {
		t.Fatalf("the next run's: %q", got)
	}
}

type testRoute struct {
	closed atomic.Bool
	done   chan struct{}
}

func (r *testRoute) LocalPort() int        { return 0 }
func (r *testRoute) Done() <-chan struct{} { return r.done }
func (r *testRoute) Err() error            { return nil }
func (r *testRoute) Close() error {
	if r.closed.CompareAndSwap(false, true) && r.done != nil {
		close(r.done)
	}
	return nil
}

type blockingRollbackRunner struct {
	runner
	started chan struct{}
	release chan struct{}
	route   *testRoute
	sawDown atomic.Bool
}

func (b *blockingRollbackRunner) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.EqualFold(strings.TrimSpace(query), "ROLLBACK") {
		close(b.started)
		<-b.release
		b.sawDown.Store(b.route.closed.Load())
	}
	return b.runner.ExecContext(ctx, query, args...)
}

func TestDBCloseWaitsForSessionClose(t *testing.T) {
	setup := func(t *testing.T) (*DB, *Session, *testRoute, *blockingRollbackRunner) {
		t.Helper()
		ctx := context.Background()
		d, err := Open(ctx, sqliteFile(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.SQL.ExecContext(ctx, "CREATE TABLE t (a INT)"); err != nil {
			t.Fatal(err)
		}
		fr := &testRoute{done: make(chan struct{})}
		d.route = fr
		d.ownsRoute = true

		s, err := d.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Begin(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Exec(ctx, "INSERT INTO t VALUES (1)"); err != nil {
			t.Fatal(err)
		}
		br := &blockingRollbackRunner{
			runner:  s.q,
			started: make(chan struct{}),
			release: make(chan struct{}),
			route:   fr,
		}
		s.mu.Lock()
		s.q = br
		s.mu.Unlock()
		return d, s, fr, br
	}

	t.Run("session close already in flight", func(t *testing.T) {
		d, s, fr, br := setup(t)

		sessDone := make(chan error, 1)
		go func() { sessDone <- s.Close() }()
		<-br.started

		dbDone := make(chan error, 1)
		go func() { dbDone <- d.Close() }()

		time.Sleep(50 * time.Millisecond)
		if fr.closed.Load() {
			close(br.release)
			<-sessDone
			<-dbDone
			t.Fatal("DB.Close closed route while Session.Close rollback was still running")
		}

		close(br.release)
		if err := <-sessDone; err != nil {
			t.Fatalf("Session.Close: %v", err)
		}
		if err := <-dbDone; err != nil {
			t.Fatalf("DB.Close: %v", err)
		}
		if br.sawDown.Load() {
			t.Fatal("route was already closed before ROLLBACK completed")
		}
		if !fr.closed.Load() {
			t.Fatal("DB.Close did not close route")
		}
	})

	t.Run("DB.Close closes active session before route", func(t *testing.T) {
		d, s, fr, br := setup(t)

		dbDone := make(chan error, 1)
		go func() { dbDone <- d.Close() }()

		select {
		case <-br.started:
		case <-time.After(2 * time.Second):
			close(br.release)
			t.Fatal("DB.Close did not start Session.Close rollback")
		}
		time.Sleep(50 * time.Millisecond)
		if fr.closed.Load() {
			close(br.release)
			<-dbDone
			t.Fatal("DB.Close closed route while Session.Close rollback was still running")
		}

		close(br.release)
		if err := <-dbDone; err != nil {
			t.Fatalf("DB.Close: %v", err)
		}
		if br.sawDown.Load() {
			t.Fatal("route was already closed before ROLLBACK completed")
		}
		if !fr.closed.Load() {
			t.Fatal("DB.Close did not close route")
		}
		if err := s.Close(); err != nil {
			t.Fatalf("second Session.Close: %v", err)
		}
	})
}

func TestDBDatabaseAfterClose(t *testing.T) {
	ctx := context.Background()
	t.Run("same database", func(t *testing.T) {
		d, err := Open(ctx, sqliteFile(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Database(ctx, ""); !errors.Is(err, ErrDBClosed) {
			t.Fatalf("DB.Database after Close = %v, want ErrDBClosed", err)
		}
		if _, err := d.Session(ctx); !errors.Is(err, ErrDBClosed) {
			t.Fatalf("DB.Session after Close = %v, want ErrDBClosed", err)
		}
	})
	t.Run("other database on closed postgres pool", func(t *testing.T) {
		d, err := Open(ctx, sqliteFile(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		d.Config.Engine = Postgres
		d.Config.Database = "main"
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Database(ctx, "other"); !errors.Is(err, ErrDBClosed) {
			t.Fatalf("DB.Database(other) after Close = %v, want ErrDBClosed", err)
		}
		d.mu.Lock()
		n := len(d.databases)
		d.mu.Unlock()
		if n != 0 {
			t.Fatalf("d.databases has %d entries after Close, want 0", n)
		}
	})
}

func TestReadAsideResetPendingRace(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, sqliteFile(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 100 {
			_ = s.ReadAside(ctx, func(context.Context) error {
				return ErrSessionReset
			})
		}
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			_, _ = s.Exec(ctx, "SELECT 1")
		}
	}()
	wg.Wait()
}

type dbNameStubRunner struct {
	runner
	dbName string
}

func (r *dbNameStubRunner) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(strings.ToUpper(query), "DB_NAME") {
		return r.runner.QueryContext(ctx, "SELECT ?", r.dbName)
	}
	return r.runner.QueryContext(ctx, query, args...)
}

func TestSessionDatabaseLeavesSessionReset(t *testing.T) {
	ctx := context.Background()

	t.Run("live connection reads database", func(t *testing.T) {
		d, err := Open(ctx, sqliteFile(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		d.Config.Engine = SQLServer
		s, err := d.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.mu.Lock()
		s.q = &dbNameStubRunner{runner: s.q, dbName: "otherdb"}
		s.mu.Unlock()

		name, ok, err := s.SessionDatabase(ctx)
		if err != nil || !ok || name != "otherdb" {
			t.Fatalf("SessionDatabase = (%q, %v, %v), want (%q, true, nil)", name, ok, err, "otherdb")
		}
	})

	t.Run("preserves resetPending", func(t *testing.T) {
		d, err := Open(ctx, sqliteFile(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		d.Config.Engine = SQLServer
		s, err := d.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.mu.Lock()
		s.q = &dbNameStubRunner{runner: s.q, dbName: "otherdb"}
		s.resetPending = true
		s.mu.Unlock()

		name, ok, err := s.SessionDatabase(ctx)
		if err != nil || ok || name != "" {
			t.Fatalf("SessionDatabase with resetPending = (%q, %v, %v), want (\"\", false, nil)", name, ok, err)
		}
		if _, err := s.Exec(ctx, "SELECT 1"); !errors.Is(err, ErrSessionReset) {
			t.Fatalf("Exec after SessionDatabase = %v, want ErrSessionReset", err)
		}
	})

	t.Run("preserves txLost", func(t *testing.T) {
		d, err := Open(ctx, sqliteFile(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		d.Config.Engine = SQLServer
		s, err := d.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.mu.Lock()
		s.q = &dbNameStubRunner{runner: s.q, dbName: "otherdb"}
		s.txLost = fmt.Errorf("%w (ping failed)", ErrTxLost)
		s.mu.Unlock()

		name, ok, err := s.SessionDatabase(ctx)
		if err != nil || ok || name != "" {
			t.Fatalf("SessionDatabase with txLost = (%q, %v, %v), want (\"\", false, nil)", name, ok, err)
		}
		if _, err := s.Exec(ctx, "SELECT 1"); !errors.Is(err, ErrTxLost) {
			t.Fatalf("Exec after SessionDatabase = %v, want ErrTxLost", err)
		}
	})

	t.Run("does not reconnect dropped connection", func(t *testing.T) {
		d, err := Open(ctx, sqliteFile(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		d.Config.Engine = SQLServer
		s, err := d.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.mu.Lock()
		s.ran = true
		_ = s.drop()
		s.mu.Unlock()

		name, ok, err := s.SessionDatabase(ctx)
		if err != nil || ok || name != "" {
			t.Fatalf("SessionDatabase on dropped conn = (%q, %v, %v), want (\"\", false, nil)", name, ok, err)
		}
		s.mu.Lock()
		reconnected := s.conn != nil
		resetStillPending := s.resetPending
		s.mu.Unlock()
		if reconnected {
			t.Fatal("SessionDatabase reconnected a dropped connection")
		}
		if !resetStillPending {
			t.Fatal("SessionDatabase cleared resetPending on a dropped connection")
		}
	})
}

type failOnSQLRunner struct {
	runner
	failSubstr string
	failErr    error
}

func (r *failOnSQLRunner) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.Contains(query, r.failSubstr) {
		return nil, r.failErr
	}
	return r.runner.ExecContext(ctx, query, args...)
}

func TestSessionApplySkipsRollbackOnTxLost(t *testing.T) {
	ctx := context.Background()

	t.Run("skips rollback on ErrTxLost and preserves ErrSessionReset", func(t *testing.T) {
		d, err := Open(ctx, sqliteFile(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if _, err := d.SQL.ExecContext(ctx, "CREATE TABLE t (a INT)"); err != nil {
			t.Fatal(err)
		}
		s, err := d.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()

		s.mu.Lock()
		s.q = &failOnSQLRunner{runner: s.q, failSubstr: "INSERT INTO t", failErr: driver.ErrBadConn}
		s.mu.Unlock()

		var ran []string
		err = s.Apply(ctx, SchemaChange{
			Atomic: true,
			Steps:  []Step{{SQL: "INSERT INTO t VALUES (1)"}},
		}, func(stmt string, _ int64, _ time.Duration, _ error) {
			ran = append(ran, stmt)
		})
		if !errors.Is(err, ErrTxLost) {
			t.Fatalf("Apply = %v, want ErrTxLost", err)
		}
		if slices.Contains(ran, "ROLLBACK") {
			t.Fatalf("Apply ran ROLLBACK after ErrTxLost: %v", ran)
		}
		if _, err := s.Exec(ctx, "SELECT 1"); !errors.Is(err, ErrSessionReset) {
			t.Fatalf("Exec after Apply ErrTxLost = %v, want ErrSessionReset", err)
		}
	})

	t.Run("still rolls back on ordinary step error", func(t *testing.T) {
		d, err := Open(ctx, sqliteFile(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if _, err := d.SQL.ExecContext(ctx, "CREATE TABLE t (a INT PRIMARY KEY)"); err != nil {
			t.Fatal(err)
		}
		s, err := d.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()

		var ran []string
		err = s.Apply(ctx, SchemaChange{
			Atomic: true,
			Steps: []Step{
				{SQL: "INSERT INTO t VALUES (1)"},
				{SQL: "INSERT INTO t VALUES (1)"},
			},
		}, func(stmt string, _ int64, _ time.Duration, _ error) {
			ran = append(ran, stmt)
		})
		if err == nil {
			t.Fatal("Apply succeeded on duplicate key, want error")
		}
		if !slices.Contains(ran, "ROLLBACK") {
			t.Fatalf("Apply did not roll back on ordinary error: %v", ran)
		}
	})
}

type failOnceRunner struct {
	runner
	failed bool
	err    error
}

func (r *failOnceRunner) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if !r.failed {
		r.failed = true
		return nil, r.err
	}
	return r.runner.ExecContext(ctx, query, args...)
}

func TestRunExplainCleanupEdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("Before nil with s.q nil rolls back plan transaction", func(t *testing.T) {
		d, err := Open(ctx, sqliteFile(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		mustExec(t, d, "CREATE TABLE plan_table (id INT)")
		s, err := d.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		// Drop the idle connection before any statement ran so s.q == nil and
		// ready() will reconnect without ErrSessionReset.
		s.mu.Lock()
		_ = s.drop()
		s.mu.Unlock()

		var steps []string
		err = s.RunExplain(ctx, ExplainRun{Discard: []string{"DELETE FROM plan_table"}}, func(sql string, _ time.Duration, _ error) {
			steps = append(steps, sql)
		}, func(ctx context.Context) error {
			if _, err := s.Exec(ctx, "BEGIN"); err != nil {
				return err
			}
			_, err := s.Exec(ctx, "INSERT INTO plan_table VALUES (1)")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if s.Tx() != TxNone {
			t.Fatalf("Tx = %v after Discard rollback, want TxNone", s.Tx())
		}
		if !slices.Contains(steps, endStatement(SQLite, false)) {
			t.Fatalf("steps = %q, want %q", steps, endStatement(SQLite, false))
		}
		var n int
		if err := d.SQL.QueryRowContext(ctx, "SELECT count(*) FROM plan_table").Scan(&n); err != nil || n != 0 {
			t.Fatalf("plan_table has %d rows (%v), want 0", n, err)
		}
	})

	t.Run("Before nil with ErrBadConn retry rolls back plan transaction", func(t *testing.T) {
		d, err := Open(ctx, sqliteFile(t), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		mustExec(t, d, "CREATE TABLE plan_table (id INT)")
		s, err := d.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		// First Exec hits driver.ErrBadConn; s.retry() reconnects to a new s.q
		// (s.ran is false so no ErrSessionReset), and BEGIN runs on the new conn.
		s.mu.Lock()
		s.q = &failOnceRunner{runner: s.q, err: driver.ErrBadConn}
		s.mu.Unlock()

		var steps []string
		err = s.RunExplain(ctx, ExplainRun{Discard: []string{"DELETE FROM plan_table"}}, func(sql string, _ time.Duration, _ error) {
			steps = append(steps, sql)
		}, func(ctx context.Context) error {
			if _, err := s.Exec(ctx, "BEGIN"); err != nil {
				return err
			}
			_, err := s.Exec(ctx, "INSERT INTO plan_table VALUES (1)")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if s.Tx() != TxNone {
			t.Fatalf("Tx = %v after retry + Discard rollback, want TxNone", s.Tx())
		}
		if !slices.Contains(steps, endStatement(SQLite, false)) {
			t.Fatalf("steps = %q, want %q", steps, endStatement(SQLite, false))
		}
		var n int
		if err := d.SQL.QueryRowContext(ctx, "SELECT count(*) FROM plan_table").Scan(&n); err != nil || n != 0 {
			t.Fatalf("plan_table has %d rows (%v), want 0", n, err)
		}
	})

	t.Run("Before[0] failing with ErrSessionReset skips After and Discard", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			setup   func(*Session)
			wantErr error
		}{
			{"ErrSessionReset", func(s *Session) { s.resetPending = true }, ErrSessionReset},
			{"ErrTxLost", func(s *Session) { s.txLost = fmt.Errorf("%w (test)", ErrTxLost) }, ErrTxLost},
			{"ErrSessionClosed", func(s *Session) { s.closed = true }, ErrSessionClosed},
		} {
			t.Run(tc.name, func(t *testing.T) {
				d, err := Open(ctx, sqliteFile(t), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				s, err := d.Session(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				s.mu.Lock()
				tc.setup(s)
				s.mu.Unlock()

				var steps []string
				stmtRan := false
				err = s.RunExplain(ctx, ExplainRun{
					Before:  []string{"SELECT 1"},
					After:   []string{"SELECT 2"},
					Discard: []string{"SELECT 3"},
				}, func(sql string, _ time.Duration, _ error) {
					steps = append(steps, sql)
				}, func(context.Context) error {
					stmtRan = true
					return nil
				})
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("RunExplain = %v, want %v", err, tc.wantErr)
				}
				if stmtRan {
					t.Fatal("statement ran after Before[0] failed")
				}
				if !slices.Equal(steps, []string{"SELECT 1"}) {
					t.Fatalf("steps = %q, want only Before[0] ([SELECT 1])", steps)
				}
			})
		}
	})
}
