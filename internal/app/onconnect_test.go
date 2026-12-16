package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/sshconfig"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// helperLine is a command line that runs the test binary as main_test's
// helper with args.
func helperLine(t *testing.T, args ...string) string {
	t.Helper()
	t.Setenv("DGOPHER_APP_HELPER", "1")
	line := "'" + os.Args[0] + "' -test.run=^$ helper"
	for _, a := range args {
		line += " '" + a + "'"
	}
	return line
}

// eventually waits until path exists, drawing frames.
func eventually(t *testing.T, tt *ui.Tester, what string, cond func() bool) {
	t.Helper()
	testutil.WaitFor(t, tt, what, cond)
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// onConnectApp is an app with a connection to cfg, drawn by a tester.
func onConnectApp(t *testing.T, cfg db.Config) (*App, *ui.Tester, *connection.Conn, string) {
	t.Helper()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	return a, tt, addConn(a, cfg), t.TempDir()
}

func TestConnectRunsBeforeThenOpens(t *testing.T) {
	testutil.Integration(t)
	cfg := testutil.PGConfig()
	a, tt, cn, dir := onConnectApp(t, cfg)
	before, after := filepath.Join(dir, "before"), filepath.Join(dir, "after")
	cn.Config.OnConnect = db.OnConnect{Before: helperLine(t, "keep", before, "0", "0"), KeepRunning: true, After: helperLine(t, "touch", after, "0")}
	a.trust(cn)
	a.Connect(cn, nil)
	eventually(t, tt, "connected", func() bool { return cn.Status == connection.StatusConnected })
	if !exists(before) || cn.Command == nil {
		t.Fatalf("Run before did not run: %v %v", exists(before), cn.Command)
	}
	proc := cn.Command
	a.disconnect(cn)
	eventually(t, tt, "Run after", func() bool { return exists(after) })
	select {
	case <-proc.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the kept command was not stopped")
	}
	if cn.Command != nil {
		t.Error("the connection still holds its command")
	}
}

func TestIdleDisconnectRunsAfter(t *testing.T) {
	testutil.Integration(t)
	a, tt, cn, dir := onConnectApp(t, testutil.PGConfig())
	after := filepath.Join(dir, "after")
	cn.Config.OnConnect = db.OnConnect{After: helperLine(t, "touch", after, "0")}
	a.trust(cn)
	a.Connect(cn, nil)
	eventually(t, tt, "connected", func() bool { return cn.Status == connection.StatusConnected })
	a.disconnectIdle(cn, time.Hour)
	eventually(t, tt, "Run after", func() bool { return exists(after) })
}

func TestAfterFailureToasts(t *testing.T) {
	testutil.Integration(t)
	a, tt, cn, dir := onConnectApp(t, testutil.PGConfig())
	cn.Config.OnConnect = db.OnConnect{After: helperLine(t, "touch", filepath.Join(dir, "after"), "2")}
	a.trust(cn)
	a.Connect(cn, nil)
	eventually(t, tt, "connected", func() bool { return cn.Status == connection.StatusConnected })
	a.disconnect(cn)
	eventually(t, tt, "the toast", func() bool { return testutil.HasTextContaining(tt, "Run after failed for "+cn.Config.Name) })
}

// A kept command that ends drops the connection, as a closed SSH tunnel
// does, and Run after still runs.
func TestCommandEndDropsConnection(t *testing.T) {
	testutil.Integration(t)
	a, tt, cn, dir := onConnectApp(t, testutil.PGConfig())
	after := filepath.Join(dir, "after")
	cn.Config.OnConnect = db.OnConnect{Before: helperLine(t, "keep", filepath.Join(dir, "before"), "2", "3"), KeepRunning: true,
		After: helperLine(t, "touch", after, "0")}
	a.trust(cn)
	a.Connect(cn, nil)
	eventually(t, tt, "connected", func() bool { return cn.Status == connection.StatusConnected })
	eventually(t, tt, "the drop", func() bool { return cn.Status != connection.StatusConnected })
	if cn.Err == "" || !strings.Contains(cn.Err, "Run before command ended with status 3") {
		t.Errorf("error %q", cn.Err)
	}
	eventually(t, tt, "Run after", func() bool { return exists(after) })
	if !testutil.HasTextContaining(tt, "Lost "+cn.Config.Name) {
		t.Errorf("no report: %q", tt.Texts())
	}
}

// A connect that fails after Run before started stops it and runs Run
// after; one whose Run before failed fails at the command, and runs
// nothing after.
func TestConnectFailureStopsCommandAndRunsAfter(t *testing.T) {
	a, tt, cn, dir := onConnectApp(t, refused)
	after := filepath.Join(dir, "after")
	cn.Config.OnConnect = db.OnConnect{Before: helperLine(t, "keep", filepath.Join(dir, "before"), "0", "0"), KeepRunning: true,
		After: helperLine(t, "touch", after, "0")}
	a.trust(cn)
	a.Connect(cn, nil)
	eventually(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	if _, hop := failureOf(cn.Cause); hop != db.StageServer {
		t.Errorf("failed at %v", hop)
	}
	eventually(t, tt, "Run after", func() bool { return exists(after) })
	if cn.Command != nil {
		t.Error("the failed connection holds its command")
	}
}

func TestBeforeFailureFailsAtCommand(t *testing.T) {
	a, tt, cn, dir := onConnectApp(t, refused)
	after := filepath.Join(dir, "after")
	cn.Config.OnConnect = db.OnConnect{Before: helperLine(t, "touch", filepath.Join(dir, "before"), "1"), After: helperLine(t, "touch", after, "0")}
	a.trust(cn)
	a.Connect(cn, nil)
	eventually(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	if _, hop := failureOf(cn.Cause); hop != db.StageCommand {
		t.Errorf("failed at %v: %v", hop, cn.Cause)
	}
	if !strings.Contains(cn.Err, "ended with status 1") {
		t.Errorf("error %q", cn.Err)
	}
	time.Sleep(300 * time.Millisecond)
	tt.Frame()
	if exists(after) {
		t.Error("Run after ran though Run before failed")
	}
}

// A reconnect after a wake asks nothing: a connection that runs a
// command first waits for the user instead.
func TestQuietReconnectWaitsForUser(t *testing.T) {
	a, tt, cn, dir := onConnectApp(t, refused)
	before := filepath.Join(dir, "before")
	cn.Config.OnConnect = db.OnConnect{Before: helperLine(t, "touch", before, "0")}
	a.trust(cn)
	a.connect(cn, nil, connectQuiet)
	eventually(t, tt, "the wait", func() bool { return cn.Status == connection.StatusFailed })
	if !strings.Contains(cn.Err, "its Run before command may ask you") || exists(before) {
		t.Errorf("error %q, ran %v", cn.Err, exists(before))
	}
}

func TestQuitStopsAndRunsAfter(t *testing.T) {
	testutil.Integration(t)
	a, tt, cn, dir := onConnectApp(t, testutil.PGConfig())
	after := filepath.Join(dir, "after")
	cn.Config.OnConnect = db.OnConnect{Before: helperLine(t, "keep", filepath.Join(dir, "before"), "0", "0"), KeepRunning: true,
		After: helperLine(t, "touch", after, "0")}
	a.trust(cn)
	a.Connect(cn, nil)
	eventually(t, tt, "connected", func() bool { return cn.Status == connection.StatusConnected })
	proc := cn.Command
	a.shutdown()
	if !exists(after) {
		t.Error("Run after did not run before quitting")
	}
	select {
	case <-proc.Done():
	default:
		t.Error("the kept command outlived the app")
	}
}

// sshAliases points the app at a ~/.ssh/config of the test's.
func sshAliases(t *testing.T, text string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	was := sshConfigFile
	sshConfigFile = func() *sshconfig.File { return sshconfig.Load(path) }
	t.Cleanup(func() { sshConfigFile = was })
}

func TestAliasResolved(t *testing.T) {
	sshAliases(t, "Host bastion\n  HostName 10.0.4.7\n  User deploy\n  Port 2222\n\nHost legacy\n  ProxyCommand nc %h %p\n")
	cfg := db.Config{Engine: db.Postgres, Host: "db", SSH: db.SSHConfig{Enabled: true, Host: "bastion"}}
	if err := resolveSSHAlias(&cfg); err != nil {
		t.Fatal(err)
	}
	if s := cfg.SSH; s.Alias != "bastion" || s.Host != "10.0.4.7" || s.User != "deploy" || s.Port != 2222 {
		t.Errorf("resolved %+v", s)
	}
	typed := db.Config{Engine: db.Postgres, Host: "db", SSH: db.SSHConfig{Enabled: true, Host: "bastion", User: "admin", Port: 22}}
	resolveSSHAlias(&typed)
	if typed.SSH.User != "admin" || typed.SSH.Port != 22 {
		t.Errorf("a typed field did not win: %+v", typed.SSH)
	}
	plain := db.Config{Engine: db.Postgres, Host: "db", SSH: db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "u"}}
	if err := resolveSSHAlias(&plain); err != nil || plain.SSH.Alias != "" || plain.SSH.Host != "bastion.example.com" {
		t.Errorf("a host name changed: %+v %v", plain.SSH, err)
	}
	legacy := db.Config{Engine: db.Postgres, Host: "db", SSH: db.SSHConfig{Enabled: true, Host: "legacy", User: "u"}}
	err := resolveSSHAlias(&legacy)
	if err == nil || err.Error() != "legacy uses ProxyCommand, which DGopher does not run" || db.HopOf(err) != db.StageSSH {
		t.Errorf("legacy: %v at %v", err, db.HopOf(err))
	}
}

func TestProxyCommandAliasRefused(t *testing.T) {
	sshAliases(t, "Host legacy\n  ProxyCommand nc %h %p\n")
	cfg := refused
	cfg.SSH = db.SSHConfig{Enabled: true, Host: "legacy", User: "u"}
	a, tt, cn, _ := onConnectApp(t, cfg)
	a.Connect(cn, nil)
	eventually(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	var se *db.SSHConfigError
	if !errors.As(cn.Cause, &se) && !strings.Contains(cn.Err, "ProxyCommand") {
		t.Errorf("cause %v", cn.Cause)
	}
	if _, hop := failureOf(cn.Cause); hop != db.StageSSH {
		t.Errorf("failed at %v", hop)
	}
}

// What a failing command prints is shown, but never audited.
func TestCommandOutputNotAudited(t *testing.T) {
	a, tt, cn, _ := onConnectApp(t, refused)
	cn.Config.OnConnect = db.OnConnect{Before: helperLine(t, "fail", "token=hunter2secret", "3")}
	a.trust(cn)
	a.Connect(cn, nil)
	eventually(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	if !strings.Contains(cn.Err, "hunter2secret") {
		t.Errorf("the error does not show the output: %q", cn.Err)
	}
	events, _ := cn.Project.Audit.Read(0, true)
	for _, e := range events {
		if strings.Contains(e.Error+e.Detail, "hunter2secret") {
			t.Errorf("audited: %+v", e)
		}
	}
}

// A connect waits for the last session's Run after, so that it does not
// run under this session's Run before.
func TestConnectWaitsForLastSessionsAfter(t *testing.T) {
	testutil.Integration(t)
	a, tt, cn, dir := onConnectApp(t, testutil.PGConfig())
	after := filepath.Join(dir, "after")
	cn.Config.OnConnect = db.OnConnect{After: helperLine(t, "keep", after, "1", "0")}
	a.trust(cn)
	a.Connect(cn, nil)
	eventually(t, tt, "connected", func() bool { return cn.Status == connection.StatusConnected })
	a.disconnect(cn)
	ending := a.endings[trustKey(cn)]
	if ending == nil {
		t.Fatal("nothing to wait for")
	}
	a.Connect(cn, nil)
	eventually(t, tt, "connected again", func() bool { return cn.Status == connection.StatusConnected })
	select {
	case <-ending:
	default:
		t.Error("connected before the last session's Run after ended")
	}
}

// Statements from a project file go through the safety policy before
// they reach the server: one turning a read-only connection's read-only
// off stops the connect.
func TestStatementsRefusedAtConnect(t *testing.T) {
	t.Parallel()
	cfg := refused
	cfg.ReadOnly = true
	cfg.OnConnect = db.OnConnect{Statements: "SET search_path = app;\nSET default_transaction_read_only = off;"}
	a, tt, cn, _ := onConnectApp(t, cfg)
	a.Connect(cn, nil)
	eventually(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	if _, hop := failureOf(cn.Cause); hop != db.StageStatements || !strings.Contains(cn.Err, "statement 2 of 2") {
		t.Errorf("failed at %v: %q", hop, cn.Err)
	}
}

func TestQuitStopsCommandOfConnectUnderWay(t *testing.T) {
	a, tt, cn, dir := onConnectApp(t, refused)
	cn.Config.OnConnect = db.OnConnect{Before: helperLine(t, "keep", filepath.Join(dir, "before"), "0", "0"), KeepRunning: true, ReadyAt: "127.0.0.1:1", ReadyWithin: 60}
	a.trust(cn)
	a.Connect(cn, nil)
	eventually(t, tt, "the command", func() bool { return exists(filepath.Join(dir, "before")) })
	a.shutdown()
	liveCommands.Lock()
	n := len(liveCommands.set)
	liveCommands.Unlock()
	time.Sleep(200 * time.Millisecond)
	liveCommands.Lock()
	left := len(liveCommands.set)
	liveCommands.Unlock()
	if left != 0 {
		t.Errorf("%d of %d commands still running after quitting", left, n)
	}
}

// A host name saved before ~/.ssh/config was read keeps reaching its
// host, unless its block sets a HostName.
func TestLiteralHostNotAnAlias(t *testing.T) {
	sshAliases(t, "Host bastion.corp.com\n  ProxyCommand cloudflared access ssh --hostname %h\n")
	cfg := db.Config{Engine: db.Postgres, Host: "db", SSH: db.SSHConfig{Enabled: true, Host: "bastion.corp.com", User: "u"}}
	if err := resolveSSHAlias(&cfg); err != nil || cfg.SSH.Alias != "" {
		t.Errorf("a literal host became an alias: %+v %v", cfg.SSH, err)
	}
}

// A connect cancelled after its Run before got ready still has the next
// connect wait for its commands to end. Run after
// takes 5 s, so a slow runner still checks before it ends.
func TestCancelledConnectStillWaitedFor(t *testing.T) {
	a, tt, cn, dir := onConnectApp(t, refused)
	cn.Config.OnConnect = db.OnConnect{Before: helperLine(t, "keep", filepath.Join(dir, "before"), "0", "0"), KeepRunning: true,
		After: helperLine(t, "keep", filepath.Join(dir, "after"), "5", "0")}
	a.trust(cn)
	a.Connect(cn, nil)
	eventually(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	ending := a.endings[trustKey(cn)]
	select {
	case <-ending:
		t.Fatal("ended before its Run after did")
	default:
	}
	eventually(t, tt, "Run after", func() bool {
		select {
		case <-ending:
			return true
		default:
			return false
		}
	})
	if !exists(filepath.Join(dir, "after")) {
		t.Error("Run after did not run")
	}
}
