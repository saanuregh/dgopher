package app

import (
	"strings"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// openOnConnectSheet opens a new connection's sheet of engine, filled with host.
func openOnConnectSheet(t *testing.T, engine db.Engine) (*App, *ui.Tester, *connForm) {
	t.Helper()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	setFormEngine(f, engine)
	f.cfg.Host = "db.example.com"
	if engine.IsFile() {
		f.cfg.Database = "/tmp/a.db"
	}
	f.sync()
	tt.Frame()
	tt.Advance(time.Second)
	return a, tt, f
}

func TestOnConnectRowsByEngine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		engine      db.Engine
		commands    bool
		statements  bool
		description string
	}{
		{db.Postgres, true, true, "a server SQL engine"},
		{db.SQLite, false, true, "a file engine"},
		{db.Redis, true, false, "an engine without SQL"},
	} {
		_, tt, _ := openOnConnectSheet(t, c.engine)
		if !tt.HasText("On connect") {
			t.Errorf("%s: no On connect section", c.description)
		}
		if got := tt.HasText("Run before"); got != c.commands {
			t.Errorf("%s: Run before shown %v", c.description, got)
		}
		if got := tt.HasText("Run after"); got != c.commands {
			t.Errorf("%s: Run after shown %v", c.description, got)
		}
		if got := tt.HasText("Statements"); got != c.statements {
			t.Errorf("%s: Statements shown %v", c.description, got)
		}
	}
}

// Only what the section shows is saved: a switch turned off drops its
// command, and waiting for the command drops the ready address.
func TestOnConnectSavesOnlyWhatShows(t *testing.T) {
	t.Parallel()
	_, tt, f := openOnConnectSheet(t, db.Postgres)
	f.runBefore, f.runAfter, f.runStatements = true, true, true
	f.cfg.OnConnect = db.OnConnect{Before: " wg-quick up corp ", ReadyAt: "127.0.0.1:1", After: "wg-quick down corp", Statements: "SET x = 1"}
	f.readyWithinText = "20"
	f.sync()
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-on-connect-wait")
	got := f.config().OnConnect
	if want := (db.OnConnect{Before: "wg-quick up corp", After: "wg-quick down corp", Statements: "SET x = 1"}); got != want {
		t.Errorf("waiting: %+v, want %+v", got, want)
	}
	f.cfg.OnConnect.KeepRunning = true
	if got := f.config().OnConnect; got.ReadyAt != "127.0.0.1:1" || got.ReadyWithin != 20 {
		t.Errorf("kept running: %+v", got)
	}
	f.runBefore, f.runAfter, f.runStatements = false, false, false
	if got := f.config().OnConnect; got != (db.OnConnect{}) {
		t.Errorf("all off: %+v", got)
	}
}

func TestReadyWithinRefused(t *testing.T) {
	t.Parallel()
	a, _, f := openOnConnectSheet(t, db.Postgres)
	f.runBefore = true
	f.cfg.OnConnect = db.OnConnect{Before: "kubectl port-forward svc/pg 15432:5432", KeepRunning: true}
	f.readyWithinText = "soon"
	cfg := f.config()
	err := f.checkConnForm(a, &cfg)
	if err == nil || fieldOf(err) != fieldReadyWithin {
		t.Fatalf("got %v at %v", err, fieldOf(err))
	}
}

func TestStatementsWriteRefusedReadOnly(t *testing.T) {
	t.Parallel()
	a, _, f := openOnConnectSheet(t, db.Postgres)
	f.cfg.ReadOnly, f.runStatements = true, true
	f.cfg.OnConnect.Statements = "SET search_path = billing;\nUPDATE app_settings SET last_seen = now();"
	cfg := f.config()
	err := f.checkConnForm(a, &cfg)
	if err == nil || fieldOf(err) != fieldStatements || err.Error() != "Statement 2 writes, and this connection is read-only." {
		t.Fatalf("got %v at %v", err, fieldOf(err))
	}
}

// On production, saving statements that write asks once, listing them
// all; agreed, the save goes on, and saving them again asks nothing.
func TestProductionConfirmListsWrites(t *testing.T) {
	t.Parallel()
	a, tt, f := openOnConnectSheet(t, db.Postgres)
	f.cfg.Name, f.env, f.envChosen, f.runStatements = "billing", 2, true, true
	f.cfg.OnConnect.Statements = "SET search_path = billing;\nUPDATE app_settings SET last_seen = now() WHERE id = 1;\nINSERT INTO logins (at) VALUES (now());"
	f.saveConnForm(a, false)
	r := a.confirm.Peek()
	if r == nil {
		t.Fatal("not asked")
	}
	if len(r.Reasons) != 1 || r.Reasons[0] != "Statements 2 and 3 write, and will run on every new session of this production connection." {
		t.Errorf("reasons %q", r.Reasons)
	}
	if !strings.Contains(r.Preview, "UPDATE app_settings") || !strings.Contains(r.Preview, "INSERT INTO logins") || strings.Contains(r.Preview, "search_path") {
		t.Errorf("preview %q", r.Preview)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-on-connect-production")
	r.OnConfirm()
	if len(a.conns) != 1 || a.conns[0].Config.OnConnect.Statements == "" {
		t.Fatalf("not saved: %d connections", len(a.conns))
	}
}

func TestKubectlPopoverWritesCommandAndServer(t *testing.T) {
	t.Parallel()
	_, tt, f := openOnConnectSheet(t, db.Postgres)
	f.runBefore = true
	f.sync()
	tt.Frame()
	if r, ok := tt.Find("Shown as"); ok {
		tt.Scroll(ui.Point{X: r.X, Y: r.Y}, 0, 2000)
		tt.Frame()
	}
	if err := tt.Click("kubectl port-forward…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !f.kubectl.open || !tt.HasText("Write Command") {
		t.Fatalf("no popover: %q", tt.Texts())
	}
	f.kubectl.namespace, f.kubectl.target, f.kubectl.local = "billing", "svc/postgres", "15432"
	f.sync()
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-kubectl")
	if !tt.HasText("kubectl port-forward -n billing svc/postgres 15432:5432") {
		t.Errorf("no preview: %q", tt.Texts())
	}
	f.writeKubectl()
	o := f.cfg.OnConnect
	if o.Before != "kubectl port-forward -n billing svc/postgres 15432:5432" || !o.KeepRunning || o.ReadyAt != "127.0.0.1:15432" {
		t.Errorf("OnConnect %+v", o)
	}
	if f.cfg.Host != "127.0.0.1" || f.port != "15432" || f.kubectl.open {
		t.Errorf("host %q port %q open %v", f.cfg.Host, f.port, f.kubectl.open)
	}
	f.undoKubectl()
	if f.cfg.Host != "db.example.com" || f.cfg.OnConnect.Before != "" {
		t.Errorf("undo left host %q, command %q", f.cfg.Host, f.cfg.OnConnect.Before)
	}
}

func TestKubectlNotes(t *testing.T) {
	t.Parallel()
	_, _, f := openOnConnectSheet(t, db.Postgres)
	f.kubectl.namespace, f.kubectl.target = "billing", "svc/postgres"
	if w := f.kubectlWarning(); w != "" {
		t.Errorf("warning without Verify: %q", w)
	}
	f.tls = tlsLabels[db.TLSVerifyFull]
	if w := f.kubectlWarning(); !strings.Contains(w, "Verify") {
		t.Errorf("no TLS warning: %q", w)
	}
	if also := f.kubectlAlso(); strings.HasPrefix(also, "Replaces") {
		t.Errorf("replaces nothing: %q", also)
	}
	f.runBefore, f.cfg.OnConnect.Before = true, "true"
	if also := f.kubectlAlso(); !strings.HasPrefix(also, "Replaces the command in Command.") {
		t.Errorf("also %q", also)
	}
	if f.kubectlLine() != "kubectl port-forward -n billing svc/postgres 15432:5432" {
		t.Errorf("line %q", f.kubectlLine())
	}
	f.kubectl.context = "prod"
	if f.kubectlLine() != "kubectl port-forward --context prod -n billing svc/postgres 15432:5432" {
		t.Errorf("line with context %q", f.kubectlLine())
	}
}

func TestStatementTurningReadOnlyOffRefused(t *testing.T) {
	t.Parallel()
	a, _, f := openOnConnectSheet(t, db.Postgres)
	f.cfg.ReadOnly, f.runStatements = true, true
	f.cfg.OnConnect.Statements = "SET default_transaction_read_only = off;"
	cfg := f.config()
	err := f.checkConnForm(a, &cfg)
	if err == nil || fieldOf(err) != fieldStatements || !strings.Contains(err.Error(), "read-only setting off") {
		t.Fatalf("got %v at %v", err, fieldOf(err))
	}
}

// A statement the policy confirms anywhere, as a DELETE without WHERE,
// asks too; and switching to production asks for statements unchanged.
func TestStatementsConfirmBeyondProduction(t *testing.T) {
	t.Parallel()
	a, _, f := openOnConnectSheet(t, db.Postgres)
	f.cfg.Name, f.envChosen, f.runStatements = "dev", true, true
	f.cfg.OnConnect.Statements = "DELETE FROM sessions;"
	f.saveConnForm(a, false)
	if cf := a.confirm.Peek(); cf == nil || !strings.Contains(cf.Reasons[0], "Statement 1 will run on every new session") {
		t.Fatalf("not asked: %+v", cf)
	}
}
