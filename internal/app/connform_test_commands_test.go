package app

import (
	"path/filepath"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// openTestSheet opens the sheet of a new connection to cfg, at the size
// of the mocks.
func openTestSheet(t *testing.T, a *App, cfg db.Config, w, h int) (*ui.Tester, *connForm) {
	t.Helper()
	tt := testutil.NewTester(t, a.viewMain, float32(w), float32(h))
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	setFormEngine(f, cfg.Engine)
	f.cfg.Name, f.cfg.Host, f.port, f.cfg.User, f.cfg.Password, f.cfg.Database, f.envChosen = cfg.Name, cfg.Host, portText(cfg.Port), cfg.User, cfg.Password, cfg.Database, true
	f.cfg.OnConnect = cfg.OnConnect
	f.initOnConnect()
	f.sync()
	tt.Frame()
	tt.Advance(time.Second)
	return tt, f
}

// Test runs Run before, connects, closes, then runs Run after, and
// ticks each as a hop.
func TestTestRunsBeforeAndAfter(t *testing.T) {
	testutil.Integration(t)
	a := newTestApp(t)
	dir := t.TempDir()
	cfg := testutil.PGConfig()
	cfg.OnConnect = db.OnConnect{Before: helperLine(t, "touch", filepath.Join(dir, "before"), "0"), After: helperLine(t, "touch", filepath.Join(dir, "after"), "0"),
		Statements: "SET search_path = public;\nSET TIME ZONE 'UTC';"}
	tt, f := openTestSheet(t, a, cfg, 1200, 840)
	f.testConnection(a)
	testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing })
	testutil.Snapshot(t, tt, "connection-route-command-passed")
	for _, hop := range []string{"Command", "Server and sign in", "Statements", "Run after"} {
		if !hopShows(tt, hop, "passed") {
			t.Errorf("%s did not pass: %q", hop, tt.Texts())
		}
	}
	if !exists(filepath.Join(dir, "before")) || !exists(filepath.Join(dir, "after")) || !tt.HasText("ended, status 0") {
		t.Errorf("commands: %q", tt.Texts())
	}
}

// Test on the open connection uses its running command, and does not
// run Run after under it.
func TestTestReusesOpenConnectionsCommand(t *testing.T) {
	testutil.Integration(t)
	a := newTestApp(t)
	dir := t.TempDir()
	cfg := testutil.PGConfig()
	cfg.OnConnect = db.OnConnect{Before: helperLine(t, "keep", filepath.Join(dir, "before"), "0", "0"), KeepRunning: true,
		After: helperLine(t, "touch", filepath.Join(dir, "after"), "0")}
	cn := addConn(a, cfg)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connected", func() bool { return cn.Status == connection.StatusConnected })
	proc := cn.Command
	a.openConnForm(cn)
	f := a.dialogSlots.connForm.Peek()
	tt.Frame()
	f.testConnection(a)
	testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing })
	testutil.Snapshot(t, tt, "connection-route-command-reused")
	if !f.passed() || !tt.HasText("already running for the open connection") || !tt.HasText("not run: the connection is still open") {
		t.Errorf("reuse: %q", tt.Texts())
	}
	if exists(filepath.Join(dir, "after")) || cn.Command != proc {
		t.Error("the test ended the open connection's command")
	}
	select {
	case <-proc.Done():
		t.Error("the open connection's command was stopped")
	default:
	}
}

func TestRunAfterFailureResult(t *testing.T) {
	testutil.Integration(t)
	a := newTestApp(t)
	cfg := testutil.PGConfig()
	cfg.OnConnect = db.OnConnect{After: helperLine(t, "touch", filepath.Join(t.TempDir(), "after"), "2")}
	tt, f := openTestSheet(t, a, cfg, 1200, 840)
	f.testConnection(a)
	testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing })
	testutil.Snapshot(t, tt, "connection-route-run-after-failed")
	if !hopShows(tt, "Run after", "failed") || !testutil.HasTextContaining(tt, ", but Run after failed") || !testutil.HasTextContaining(tt, "ended with status 2") {
		t.Errorf("result: %q", tt.Texts())
	}
}

// A command that fails stops the test at its hop; in a window without
// the route, the band over the buttons is titled by it.
func TestCommandFailureAtItsHop(t *testing.T) {
	for _, c := range []struct {
		name  string
		w     int
		check func(tt *ui.Tester) bool
	}{
		{"route", 1200, func(tt *ui.Tester) bool {
			return hopShows(tt, "Command", "failed") && hopShows(tt, "Server and sign in", "not run") && tt.HasText("Stopped at the command")
		}},
		{"narrow", 900, func(tt *ui.Tester) bool {
			return testutil.HasTextContaining(tt, "Command: the command ended with status 1")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newTestApp(t)
			cfg := refused
			cfg.OnConnect = db.OnConnect{Before: helperLine(t, "touch", filepath.Join(t.TempDir(), "before"), "1")}
			tt, f := openTestSheet(t, a, cfg, c.w, 840)
			f.testConnection(a)
			testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing })
			testutil.Snapshot(t, tt, "connection-route-command-failed-"+c.name)
			if !c.check(tt) {
				t.Errorf("%q", tt.Texts())
			}
		})
	}
}

func TestStatementFailureSelectsIt(t *testing.T) {
	testutil.Integration(t)
	a := newTestApp(t)
	cfg := testutil.PGConfig()
	cfg.OnConnect = db.OnConnect{Statements: "SET search_path = public;\nSET ROLE no_such_role;"}
	tt, f := openTestSheet(t, a, cfg, 1200, 840)
	f.testConnection(a)
	testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing })
	testutil.Snapshot(t, tt, "connection-route-statement-failed")
	if !hopShows(tt, "Statements", "failed") || !tt.HasText("Statement 2 of 2 failed, so the connect stopped.") || !tt.HasText("Stopped at the statements") {
		t.Fatalf("%q", tt.Texts())
	}
	f.showFailedField()
	tt.Frame()
	if f.errField != fieldStatements {
		t.Errorf("Show Field went to %v", f.errField)
	}
}
