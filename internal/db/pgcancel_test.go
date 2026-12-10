package db

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"dgopher/internal/testutil/servers"

	"github.com/jackc/pgx/v5/pgconn"
)

// cancelDroppingProxy forwards PostgreSQL connections to target, but
// closes one whose first message is a CancelRequest, as Warpgate does,
// whose listener decodes only SSLRequest, GSSEncRequest and Startup. It
// returns the address to connect to and counts the cancels dropped.
func cancelDroppingProxy(t *testing.T, target string) (string, *int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	dropped := new(int)
	var wg sync.WaitGroup
	t.Cleanup(func() { l.Close(); wg.Wait() })
	wg.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer c.Close()
				head := make([]byte, 8)
				if _, err := io.ReadFull(c, head); err != nil {
					return
				}
				if binary.BigEndian.Uint32(head[4:]) == 80877102 {
					mu.Lock()
					*dropped++
					mu.Unlock()
					return
				}
				s, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer s.Close()
				if _, err := s.Write(head); err != nil {
					return
				}
				done := make(chan struct{}, 2)
				go func() { io.Copy(s, c); done <- struct{}{} }()
				go func() { io.Copy(c, s); done <- struct{}{} }()
				<-done
			})
		}
	})
	return l.Addr().String(), dropped
}

// pgThroughDroppingProxy is cfg reached through cancelDroppingProxy.
func pgThroughDroppingProxy(t *testing.T, cfg Config) (Config, *int) {
	t.Helper()
	addr, dropped := cancelDroppingProxy(t, net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	host, port, _ := net.SplitHostPort(addr)
	cfg.Host = host
	cfg.Port, _ = strconv.Atoi(port)
	cfg.CancelWith = CancelByStatement
	return cfg, dropped
}

// sqlState is the SQLSTATE of a PostgreSQL error in err, "" for none.
func sqlState(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code
	}
	return ""
}

// Cancelling by statement stops a PostgreSQL statement where the protocol's
// CancelRequest is lost, as through Warpgate, and keeps the session's
// connection: its settings and its (failed) transaction stay. The cancel
// is recorded as sent.
func TestIntegrationPostgresCancelByStatement(t *testing.T) {
	servers.Integration(t)
	for _, cfg := range []Config{fixtureOf(t, Postgres).cfg, timescaledbConfig, yugabytedbConfig} {
		t.Run(string(cfg.Engine), func(t *testing.T) {
			skipUnlessRunning(t, cfg)
			ctx := context.Background()
			cfg, dropped := pgThroughDroppingProxy(t, cfg)
			cfg.Name = "cancel-" + string(cfg.Engine)
			l := captureSends(t, cfg.Name)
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
			pid := s.connectionID
			if pid == 0 {
				t.Fatal("the session's backend PID was not read")
			}
			for _, q := range []string{"SET application_name = 'zz-cancel'", "BEGIN"} {
				if _, err := s.Exec(ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			start := time.Now()
			_, err = s.Exec(cancelAt(t, 300*time.Millisecond), "SELECT pg_sleep(30)")
			if !isCancelled(err) || sqlState(err) != "57014" {
				t.Fatalf("pg_sleep cancelled: %v, want it cancelled with 57014", err)
			}
			if el := time.Since(start); el > 4*time.Second {
				t.Fatalf("the cancel took %v", el)
			}
			if *dropped != 0 {
				t.Fatalf("%d CancelRequests sent, want none", *dropped)
			}
			if s.Tx() != TxFailed {
				t.Fatalf("transaction %v after the cancel, want it failed and still open", s.Tx())
			}
			if err := s.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			c, err := s.Query(ctx, "SELECT pg_backend_pid(), current_setting('application_name')")
			if err != nil {
				t.Fatal(err)
			}
			rows, err := c.Fetch(1)
			c.Close()
			if err != nil || len(rows) != 1 || fmt.Sprint(rows[0][0]) != strconv.FormatInt(pid, 10) || fmt.Sprint(rows[0][1]) != "zz-cancel" {
				t.Fatalf("after the cancel: %v %v, want backend %d with its setting kept", rows, err, pid)
			}
			find(t, l.take(), "SELECT pg_cancel_backend("+strconv.FormatInt(pid, 10)+")")
		})
	}
}

// A pg_cancel_backend that does not stop the statement, as one naming
// another backend, drops the connection after killGrace, the transaction
// reported lost.
func TestIntegrationPostgresCancelByStatementFallback(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	cfg, _ := pgThroughDroppingProxy(t, fixtureOf(t, Postgres).cfg)
	d, err := Open(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	grace := killGrace
	t.Cleanup(func() { killGrace = grace })
	killGrace = 500 * time.Millisecond
	s, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Exec(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	lost := s.connectionID
	defer d.SQL.Exec("SELECT pg_terminate_backend(" + strconv.FormatInt(lost, 10) + ")")
	s.connectionID = 1 << 30 // no such backend: pg_cancel_backend returns false
	start := time.Now()
	_, err = s.Exec(cancelAt(t, 200*time.Millisecond), "SELECT pg_sleep(30)")
	if !errors.Is(err, ErrTxLost) {
		t.Fatalf("got %v, want the transaction reported lost", err)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("the fallback took %v", el)
	}
}

// Without cancelling by statement, a PostgreSQL session reads no backend
// PID, and the pool has no cancel connection.
func TestIntegrationPostgresCancelByRequestReadsNoPID(t *testing.T) {
	servers.Integration(t)
	d := open(t, fixtureOf(t, Postgres))
	s, err := d.Session(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.connectionID != 0 || d.cancelConnector != nil {
		t.Fatalf("connection ID %d, connector %v: want neither", s.connectionID, d.cancelConnector)
	}
}

func TestCancelWithValidate(t *testing.T) {
	base := Config{Name: "x", Engine: Postgres, Host: "db.example.com", User: "app"}
	for _, c := range []struct {
		engine Engine
		method CancelMethod
		want   string
	}{
		{Postgres, CancelByStatement, ""},
		{TimescaleDB, CancelByStatement, ""},
		{Postgres, "kill", `unknown cancel method "kill"`},
		{CockroachDB, CancelByStatement, "CockroachDB has no choice of how to cancel a statement"},
		{MySQL, CancelByStatement, "MySQL has no choice of how to cancel a statement"},
		{MySQL, CancelByRequest, ""},
	} {
		cfg := base
		cfg.Engine, cfg.CancelWith = c.engine, c.method
		err := cfg.Validate()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s %q: %v", c.engine, c.method, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s %q: %v, want %q", c.engine, c.method, err, c.want)
		}
	}
}
