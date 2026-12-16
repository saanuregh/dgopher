// Package testutil holds what the packages' tests share: waiting for
// background work, snapshots, and the integration test servers.
package testutil

import (
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil/servers"
	"dgopher/internal/ui/editor"

	"github.com/egoist/mygo/ui"
	"github.com/jackc/pgx/v5/pgconn"
)

// PostgresFeatureNotSupported reports whether err is PostgreSQL's feature_not_supported
// (SQLSTATE 0A000), as PostgreSQL 19 answers SET standard_conforming_strings
// = off.
func PostgresFeatureNotSupported(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "0A000"
}

// NewTester creates a headless ui.Tester safely from parallel tests, taking a
// turn on MyGo's reactive graph and closing and asserting reactivity
// diagnostics at cleanup.
func NewTester(t testing.TB, view func(), width, height float32) *ui.Tester {
	t.Helper()
	return NewTesterWith(t, view, width, height, ui.TesterOptions{})
}

// NewTesterWith creates a headless ui.Tester with options safely from parallel
// tests, taking a turn on MyGo's reactive graph and closing and asserting
// reactivity diagnostics at cleanup.
func NewTesterWith(t testing.TB, view func(), width, height float32, opts ui.TesterOptions) *ui.Tester {
	t.Helper()
	ui.TakeTurn(t)
	tt := ui.NewTesterWith(view, width, height, opts)
	t.Cleanup(func() {
		defer tt.Close()
		if t.Failed() {
			return
		}
		if got := tt.Untracked(); len(got) > 0 {
			t.Errorf("untracked signal reads: %v", got)
		}
		if got := tt.OwnedWrites(); len(got) > 0 {
			t.Errorf("signal writes in owned scope: %v", got)
		}
		if got := tt.StaticEffects(); len(got) > 0 {
			t.Errorf("static effects/watches: %v", got)
		}
		if got := tt.StoreWrites(); len(got) > 0 {
			t.Errorf("store writes outside Update: %v", got)
		}
		if got := tt.DisposedMemos(); len(got) > 0 {
			t.Errorf("reads/dependencies on disposed memos: %v", got)
		}
	})
	return tt
}

// WaitFor draws frames until cond holds, then lets any active motion settle.
// The tester's clock, which stands still on its own, moves on with the wall
// clock, which work in the background follows: animations and Context.After
// come due as they would in a window.
func WaitFor(t *testing.T, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	last := time.Now()
	deadline := last.Add(waitTimeout)
	var idle int
	var credit time.Duration
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; texts: %q", what, tt.Texts())
		}
		// Keep the tester's virtual clock paced 1:1 with real wall time:
		// Tester.Frame adds one refresh (16ms) and Tester.Advance(d) adds
		// d + refresh. Without pacing, a continuously requested frame (such
		// as a blinking cursor) would advance the virtual clock many times
		// faster than wall time and trip idle timers prematurely.
		switch {
		case credit >= refresh:
			step := min(credit, maxAdvance+refresh)
			tt.Advance(step - refresh)
			credit = 0
			idle = 0
		case tt.FrameRequested() && credit >= 0:
			tt.Frame()
			credit -= refresh
			idle = 0
		default:
			wait := waitBackoff[min(idle, len(waitBackoff)-1)]
			if tt.FrameRequested() && credit < 0 && -credit < wait {
				wait = -credit
			}
			time.Sleep(wait)
			idle++
		}
		now := time.Now()
		credit = min(credit+max(now.Sub(last), 0), maxAdvance+refresh)
		last = now
	}
	// What came with it done coming, as a button fading in, which takes
	// no click while it shows at nothing.
	if tt.Animating() || tt.FrameRequested() {
		tt.Advance(settle)
	}
}

// waitBackoff is the idle sleep progression when no frame is requested;
// refresh matches ui.Tester's per-Frame clock step; maxAdvance caps one
// tick's wall-clock advance; settle is the time the app's motion takes to end.
var waitBackoff = [...]time.Duration{
	1 * time.Millisecond,
	2 * time.Millisecond,
	5 * time.Millisecond,
	10 * time.Millisecond,
}

const (
	refresh    = 16 * time.Millisecond
	maxAdvance = 250 * time.Millisecond
	settle     = 300 * time.Millisecond
)

// Integration is servers.Integration, for the packages that import
// testutil already.
func Integration(t *testing.T) {
	t.Helper()
	servers.Integration(t)
}

func PGConfig() db.Config {
	pg := servers.Postgres
	return db.Config{ID: "pg", Name: "Shop (local)", Engine: db.Postgres, Host: servers.Host, Port: pg.Port, User: pg.User, Password: pg.Password, Database: pg.Database, Env: db.Development}
}

func SeedPostgres(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, PGConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, q := range []string{
		`DROP SCHEMA IF EXISTS shop CASCADE`,
		`CREATE SCHEMA shop`,
		`CREATE TABLE shop.customers (id serial PRIMARY KEY, name text NOT NULL, email text UNIQUE, country text, created_at timestamptz NOT NULL DEFAULT now(), profile jsonb)`,
		`CREATE TABLE shop.orders (id bigserial PRIMARY KEY, customer_id int NOT NULL REFERENCES shop.customers(id), total numeric(10,2) NOT NULL, status text NOT NULL DEFAULT 'new', placed_at timestamptz NOT NULL DEFAULT now())`,
		`CREATE INDEX orders_customer ON shop.orders (customer_id)`,
		`CREATE VIEW shop.revenue AS SELECT c.country, sum(o.total) AS revenue FROM shop.orders o JOIN shop.customers c ON c.id = o.customer_id GROUP BY 1`,
		`INSERT INTO shop.customers (name, email, country, created_at, profile)
		 SELECT 'Customer ' || i, 'customer' || i || '@example.com', (ARRAY['DE','IN','US','JP','BR'])[1 + i % 5],
		        timestamp '2026-01-01' + i * interval '37 minutes', jsonb_build_object('tier', CASE WHEN i % 7 = 0 THEN 'gold' ELSE 'basic' END, 'tags', jsonb_build_array('a', 'b'))
		 FROM generate_series(1, 2500) i`,
		`UPDATE shop.customers SET email = NULL WHERE id % 11 = 0`,
		`INSERT INTO shop.orders (customer_id, total, status, placed_at)
		 SELECT 1 + i % 2500, round((random() * 500)::numeric, 2), (ARRAY['new','paid','shipped'])[1 + i % 3], timestamp '2026-02-01' + i * interval '5 minutes'
		 FROM generate_series(1, 10000) i`,
		`ANALYZE shop.customers`, `ANALYZE shop.orders`,
	} {
		if _, err := d.SQL.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// Settled waits until what shows text stops moving, as a button easing
// in, and returns where it rests.
func Settled(t *testing.T, tt *ui.Tester, text string) ui.Rect {
	t.Helper()
	var last ui.Rect
	WaitFor(t, tt, text+" to settle", func() bool {
		r, _ := tt.Find(text)
		settled := r.W > 0 && r == last
		last = r
		return settled
	})
	return last
}

func HasTextContaining(tt *ui.Tester, part string) bool {
	for _, s := range tt.Texts() {
		if strings.Contains(s, part) {
			return true
		}
	}
	return false
}

// Snapshot writes the tester's last frame to $DGOPHER_SNAPSHOTS/name.png,
// to look at the interface without opening a window.
func Snapshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("DGOPHER_SNAPSHOTS")
	if dir == "" {
		return
	}
	os.MkdirAll(dir, 0o755)
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

// SetCaret puts the editor's caret at a byte offset, as a click would.
func SetCaret(tt *ui.Tester, e *editor.Editor, at int) {
	e.Select(at, at)
	tt.Frame()
	tt.Frame()
}

// SocketDir is a temporary folder for Unix sockets, removed after the
// test. t.TempDir's path, named by the test, can pass the 104 bytes macOS
// allows a socket's path, where binding fails with "invalid argument".
func SocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}
