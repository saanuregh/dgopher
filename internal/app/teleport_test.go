package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/tsh"

	"github.com/egoist/mygo/ui"
)

// fakeTsh writes a tsh that answers status as expired until login ran,
// prints the browser's sign-in link at login, and, as a tunnel, ends at
// once: enough for the sign-in's steps. With terminal, login refuses as
// tsh does for a password account run without a terminal.
func fakeTsh(t *testing.T, terminal bool) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tsh is a shell script")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "tsh")
	script := `#!/bin/sh
signed="` + filepath.Join(dir, "signed-in") + `"
case "$1" in
status)
	if [ -f "$signed" ]; then
		echo '{"active":{"profile_url":"https://teleport.example.com:443","username":"alice","cluster":"prod","valid_until":"2099-01-01T00:00:00Z"},"profiles":[]}'
		exit 0
	fi
	echo '{"active":{"profile_url":"https://teleport.example.com:443","username":"alice","cluster":"prod","valid_until":"2026-12-09T14:02:00Z"},"profiles":[]}'
	echo 'ERROR: Active profile expired.' >&2
	exit 1;;
login)
	if [ "` + strconv.FormatBool(terminal) + `" = true ]; then
		echo 'ERROR: cannot perform password login without a terminal' >&2
		exit 1
	fi
	echo 'If browser window does not open automatically, open it by clicking on the link:' >&2
	echo ' http://127.0.0.1:53817/9d5a1b' >&2
	sleep 2
	touch "$signed"
	exit 0;;
esac
echo 'ERROR: not a database Teleport knows' >&2
exit 1
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A connect through a Teleport tunnel whose login expired asks to sign in
// before the tunnel starts; Sign In runs tsh login, shows the browser's
// link while it waits, and connects again once signed in.
func TestTeleportSignIn(t *testing.T) {
	t.Parallel()
	a, tt := surfaceApp(t, false, 1200, 840)
	tshPath := fakeTsh(t, false)
	port := strconv.Itoa(freePortFrom(16432))
	cfg := db.Config{ID: "orders", Name: "Orders", Engine: db.Postgres, Host: "127.0.0.1", Port: 16432, User: "app", Env: db.Production,
		OnConnect: db.OnConnect{Before: tshPath + " proxy db --tunnel --port " + port + " --db-user app orders-prod", KeepRunning: true, ReadyAt: "127.0.0.1:" + port}}
	cn := addConn(a, cfg)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the sign-in", func() bool { return tt.HasText("Your Teleport login expired") && tt.HasText("Sign In") })
	settleSurface(tt)
	testutil.Snapshot(t, tt, "connect-teleport-expired")
	if !tt.HasText("alice at teleport.example.com:443 (cluster prod), expired "+cnExpiredClock()+".") ||
		!tt.HasText(tshPath+" login --proxy=teleport.example.com:443") {
		t.Fatalf("sign-in: %q", tt.Texts())
	}
	if err := tt.Click("Sign In"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the browser's link", func() bool { return tt.HasText("http://127.0.0.1:53817/9d5a1b") })
	testutil.Snapshot(t, tt, "connect-teleport-browser")
	// Signed in, it connects again: the fake tunnel then ends, a failure
	// of its own, no longer a sign-in.
	testutil.WaitFor(t, tt, "the connect again", func() bool {
		fl := a.flowOf(cn)
		return cn.Status == connection.StatusFailed && fl != nil && fl.step == stepFailed && fl.teleport == nil
	})
}

// A password or one-time-code account cannot sign in without a terminal:
// Sign In then shows the command to run in one.
func TestTeleportSignInNeedsTerminal(t *testing.T) {
	t.Parallel()
	a, tt := surfaceApp(t, false, 1200, 840)
	tshPath := fakeTsh(t, true)
	port := strconv.Itoa(freePortFrom(16432))
	cfg := db.Config{ID: "orders", Name: "Orders", Engine: db.Postgres, Host: "127.0.0.1", Port: 16432, User: "app", Env: db.Production,
		OnConnect: db.OnConnect{Before: tshPath + " proxy db --tunnel --port " + port + " --db-user app orders-prod", KeepRunning: true, ReadyAt: "127.0.0.1:" + port}}
	cn := addConn(a, cfg)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the sign-in", func() bool { return tt.HasText("Sign In") })
	if err := tt.Click("Sign In"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the terminal text", func() bool {
		return tt.HasText("Sign in from a terminal") && tt.HasText("Retry")
	})
	if !tt.HasText(tshPath + " login --proxy=teleport.example.com:443") {
		t.Fatalf("command: %q", tt.Texts())
	}
}

// cnExpiredClock is the fake login's expiry, 14:02 UTC, as the local
// clock reads it.
func cnExpiredClock() string {
	return time.Date(2026, 12, 9, 14, 2, 0, 0, time.UTC).Local().Format("Jan 2 15:04")
}

// The tsh proxy db popover writes the tunnel, kept running and ready on
// its port, and points the connection at it without a password or TLS on
// the local hop; Undo puts the form back. Under the command, the sheet
// says who tsh is signed in as.
func TestTeleportPopoverWritesCommand(t *testing.T) {
	a, tt, f := openOnConnectSheet(t, db.Postgres)
	f.runBefore = true
	f.cfg.Password = "old"
	f.sync()
	tt.Frame()
	if r, ok := tt.Find("Shown as"); ok {
		tt.Scroll(ui.Point{X: r.X, Y: r.Y}, 0, 2000)
		tt.Frame()
	}
	if err := tt.Click("tsh proxy db…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tp := &f.teleport
	tp.proxy, tp.database, tp.dbUser, tp.dbName, tp.local = "teleport.example.com", "orders-prod", "app", "orders", "16432"
	f.sync()
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-teleport")
	want := "tsh proxy db --tunnel --proxy=teleport.example.com --port 16432 --db-user app --db-name orders orders-prod"
	if !tt.HasText(want) {
		t.Fatalf("preview: %q", tt.Texts())
	}
	f.writeTeleport()
	cfg := f.config()
	o := cfg.OnConnect
	if o.Before != want || !o.KeepRunning || o.ReadyAt != "127.0.0.1:16432" || cfg.Host != "127.0.0.1" || cfg.Port != 16432 ||
		cfg.User != "app" || cfg.Database != "orders" || cfg.Password != "" || cfg.TLS != db.TLSDisable {
		t.Fatalf("written: %+v", cfg)
	}
	f.undoTeleport()
	if cfg := f.config(); cfg.Host != "db.example.com" || cfg.OnConnect.Before != "" || cfg.Password != "old" {
		t.Fatalf("undo left %+v", cfg)
	}

	// A path to a tsh is not run from the sheet, where a project file not
	// yet agreed to may have set it: only the tsh on the PATH.
	fake := fakeTsh(t, false)
	f.cfg.OnConnect.Before, f.runBefore = fake+" proxy db --tunnel --port 16432 orders-prod", true
	f.sync()
	tt.Frame()
	if f.teleportLoginNote(a) != "" || f.teleport.reading != "" {
		t.Fatal("ran a tsh by its path")
	}
	t.Setenv("PATH", filepath.Dir(fake)+string(os.PathListSeparator)+os.Getenv("PATH"))
	f.cfg.OnConnect.Before = "tsh proxy db --tunnel --port 16432 orders-prod"
	f.sync()
	testutil.WaitFor(t, tt, "the login line", func() bool { return tt.HasText("Teleport: the login expired. Connecting offers to sign in.") })
}

func TestTeleportLoginText(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		l    tsh.Login
		want string
	}{
		{tsh.Login{State: tsh.LoggedIn, User: "alice", Cluster: "prod", ValidUntil: now.Add(2*time.Hour + 5*time.Minute)}, "Teleport: signed in as alice (prod), expires in 2 h"},
		{tsh.Login{State: tsh.LoggedIn, User: "alice", ValidUntil: now.Add(20 * time.Minute)}, "Teleport: signed in as alice, expires in 20 min"},
		{tsh.Login{State: tsh.LoggedIn, User: "alice", ValidUntil: now.Add(-time.Minute)}, "Teleport: the login expired. Connecting offers to sign in."},
		{tsh.Login{State: tsh.Missing}, "Teleport: not signed in. Connecting offers to sign in."},
		{tsh.Login{State: tsh.NotInstalled}, "Teleport: tsh is not installed, or not on the PATH."},
	} {
		if got := teleportLoginText(c.l, now); got != c.want {
			t.Errorf("%+v: %q, want %q", c.l, got, c.want)
		}
	}
}

// The tunnel's lines that ask for a touch, or refuse a one-time code for
// per-session MFA, show with the connect's prompts; others do not.
func TestTeleportTunnelLines(t *testing.T) {
	t.Parallel()
	cfg := &db.Config{OnConnect: db.OnConnect{Before: "tsh proxy db --tunnel --port 16432 orders", KeepRunning: true}}
	var names []string
	onLine := teleportMFA(t.Context(), cfg, func(_ context.Context, p db.ConnectPrompt) ([]string, error) {
		names = append(names, p.Name)
		return nil, nil
	})
	for _, line := range []string{"Started DB proxy on 127.0.0.1:16432", "Tap any security key",
		"ERROR: only WebAuthn, SSO MFA, and Browser MFA methods are supported with per-session MFA"} {
		onLine(line)
	}
	if want := []string{"Touch your security key", "Teleport needs a security key or SSO"}; !slices.Equal(names, want) {
		t.Fatalf("prompts %q, want %q", names, want)
	}
}

// A Test through a Teleport tunnel that refuses a one-time code for
// per-session MFA keeps Teleport's reason on the route's failure.
func TestTeleportRefusalStaysOnTest(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tsh is a shell script")
	}
	path := filepath.Join(t.TempDir(), "tsh")
	script := `#!/bin/sh
[ "$1" = status ] && exit 1
echo 'ERROR: only WebAuthn, SSO MFA, and Browser MFA methods are supported with per-session MFA' >&2
sleep 0.5
exit 1
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	port := strconv.Itoa(freePortFrom(16432))
	f.cfg.Name, f.cfg.Host, f.cfg.User, f.port, f.envChosen = "Orders", "127.0.0.1", "app", port, true
	f.cfg.OnConnect = db.OnConnect{Before: path + " proxy db --tunnel --port " + port + " --db-user app orders-prod", KeepRunning: true, ReadyAt: "127.0.0.1:" + port}
	f.initOnConnect()
	tt.Frame()
	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the reason on the failure", func() bool {
		return !f.testing && testutil.HasTextContaining(tt, "Teleport needs a security key or SSO: Per-session MFA takes")
	})
}
