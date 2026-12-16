package app

import (
	"context"
	"crypto/x509"
	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/netproxy"
	"dgopher/internal/netproxy/proxytest"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"
	"dgopher/internal/testutil"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/jackc/pgx/v5/pgconn"
)

// hopShows reports whether the route shows hop title in state.
func hopShows(tt *ui.Tester, title, state string) bool {
	_, ok := tt.Find(title + ": " + state)
	return ok
}

// Each hop ticks as the connect passes it, with the time it took; the one
// under way spins, those after it wait. A real test of a file ticks too.
func TestRouteTicksStages(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.envChosen = "billing", "localhost", true
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "deploy"}
	f.proxy, f.cfg.Proxy.Host, f.proxyPort = 1, "proxy.example.com", "1080"
	f.sync()
	tt.Frame()
	t0 := time.Now()
	f.testing, f.testStage = true, db.StageSSH
	f.testStarted = map[db.ConnectStage]time.Time{db.StageSecrets: t0, db.StageProxy: t0, db.StageSSH: t0.Add(42 * time.Millisecond)}
	f.bump()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "connection-route-testing")
	if !hopShows(tt, "SOCKS5 proxy", "passed") || !tt.HasText("42 ms") || !hopShows(tt, "SSH tunnel", "running") ||
		!hopShows(tt, "Server and sign in", "not run") || !tt.HasText("Reaching the SSH tunnel…") || !tt.HasText("Stop") {
		t.Fatalf("under way: %q", tt.Texts())
	}
	f.testing, f.testOK, f.testResult = false, true, "Connected to PostgreSQL 17.2 in 212ms"
	f.testStarted[db.StageServer] = t0.Add(126 * time.Millisecond)
	f.testStarted[db.StageDone] = t0.Add(254 * time.Millisecond)
	f.testEnded = t0.Add(260 * time.Millisecond)
	f.bump()
	tt.Frame()
	for title, took := range map[string]string{"SOCKS5 proxy": "42 ms", "SSH tunnel": "84 ms", "Server and sign in": "128 ms"} {
		if !hopShows(tt, title, "passed") || !tt.HasText(took) {
			t.Errorf("%s: not passed in %s: %q", title, took, tt.Texts())
		}
	}
	if !tt.HasText("Connected in 260 ms") || !tt.HasText("Test Again") {
		t.Fatalf("done: %q", tt.Texts())
	}
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "connection-route-ok")

	file := filepath.Join(t.TempDir(), "shop.sqlite")
	if err := db.CreateFile(context.Background(), db.SQLite, file); err != nil {
		t.Fatal(err)
	}
	f.chooseEngine("SQLite")
	f.cfg.Database = file
	f.sync()
	tt.Frame()
	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing })
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-route-file")
	if !hopShows(tt, "File", "passed") || !testutil.HasTextContaining(tt, "Opened in") || f.testStarted[db.StageServer].IsZero() {
		t.Fatalf("a file's test: %v %q", f.testStarted, tt.Texts())
	}
}

// A failed test marks the hop the failure came from, holding the reason
// in plain words and as the error said it, with Show Field and Copy; the
// hops after it did not run.
func TestRouteShowsFailedHop(t *testing.T) {
	t.Parallel()
	t.Run("SSH", func(t *testing.T) {
		a := newTestApp(t)
		s := sshtest.Start(t, "secret", nil)
		a.appKnownHosts = filepath.Join(t.TempDir(), "known_hosts")
		if err := sshtunnel.Trust(a.appKnownHosts, s.Addr, s.HostKey.PublicKey()); err != nil {
			t.Fatal(err)
		}
		tt, f := openSheet(t, a, 1200, 840, nil)
		f.cfg.Name, f.cfg.Host, f.envChosen, f.env, f.cfg.ReadOnly = "Billing", "billing-db.internal", true, 2, true
		f.tls = tlsLabels[db.TLSVerifyFull]
		f.cfg.SSH = db.SSHConfig{Enabled: true, Host: s.Host, User: "deploy", Password: "wrong"}
		f.initSSHChips()
		f.sshPort = strconv.Itoa(s.Port)
		f.sync()
		tt.Frame()
		if err := tt.Click("Test Connection"); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing })
		tt.Frame()
		if !hopShows(tt, "SSH tunnel", "failed") || !hopShows(tt, "Server and sign in", "not run") ||
			!tt.HasText(db.ProblemSSHAuth.Hint()) || !testutil.HasTextContaining(tt, "ssh: unable to authenticate") ||
			!tt.HasText("Stopped at the SSH tunnel") || !tt.HasText("Show Field") || !tt.HasText("Copy") {
			t.Fatalf("an SSH failure: %q", tt.Texts())
		}
		if err := tt.Click("Show Field"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		testutil.Snapshot(t, tt, "connection-route-failed")
		if !tt.Focused("SSH password") || !tt.HasText("The SSH server refused this password") {
			t.Fatalf("Show Field: %q", tt.Texts())
		}
		f.cfg.SSH.User = "deploy2"
		f.sync()
		tt.Frame()
		if tt.HasText("The SSH server refused this password") || !hopShows(tt, "SSH tunnel", "not tested") || !tt.HasText("Not tested since the last change") {
			t.Fatalf("after a change: %q", tt.Texts())
		}
	})
	t.Run("proxy", func(t *testing.T) {
		a := newTestApp(t)
		proxy := proxytest.SOCKS5(t, "me", "secret")
		tt, f := openSheet(t, a, 1200, 840, nil)
		f.cfg.Name, f.cfg.Host, f.envChosen = "c", "localhost", true
		f.proxy, f.cfg.Proxy.Host, f.proxyPort = 1, proxy.Host, strconv.Itoa(proxy.Port)
		f.cfg.Proxy.User, f.cfg.Proxy.Password = "me", "wrong"
		f.sync()
		tt.Frame()
		if err := tt.Click("Test Connection"); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing })
		tt.Frame()
		if !hopShows(tt, "SOCKS5 proxy", "failed") || !hopShows(tt, "Server and sign in", "not run") || !tt.HasText(db.ProblemProxy.Hint()) {
			t.Fatalf("a proxy failure: %q", tt.Texts())
		}
	})
	t.Run("sign in", func(t *testing.T) {
		a := newTestApp(t)
		tt, f := openSheet(t, a, 1200, 840, nil)
		f.cfg.Name, f.cfg.User, f.envChosen = "c", "app", true
		f.sync()
		tt.Frame()
		failTest(f, &pgconn.PgError{Severity: "FATAL", Code: "28P01", Message: `password authentication failed for user "app"`})
		tt.Frame()
		if !hopShows(tt, "Server and sign in", "failed") || !tt.HasText(db.ProblemAuth.Hint()) || !testutil.HasTextContaining(tt, "password authentication failed") {
			t.Fatalf("a sign-in failure: %q", tt.Texts())
		}
	})
}

// failTest ends the form's test as failed with err, as runTest does.
func failTest(f *connForm, err error) {
	f.testing, f.testOK, f.testResult, f.testErr = false, false, err.Error(), err
	f.testStarted = map[db.ConnectStage]time.Time{db.StageSecrets: time.Now(), db.HopOf(err): time.Now()}
	f.testEnded = time.Now()
	f.seenInputs = fmt.Sprint(f.inputs())
	f.bump()
}

// Show Field, and F6, focus the field a failure's cause points at, open
// where it is, and say why under it.
func TestShowFieldFocuses(t *testing.T) {
	t.Parallel()
	ssh := func(f *connForm) {
		f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "deploy", KeyPath: "~/.ssh/id_ed25519"}
	}
	proxy := func(f *connForm) { f.proxy, f.cfg.Proxy.Host, f.proxyPort = 1, "proxy", "1080" }
	for _, c := range []struct {
		name  string
		set   func(f *connForm)
		err   error
		focus string
	}{
		{"auth", nil, &pgconn.PgError{Code: "28P01", Message: "password authentication failed"}, "Password"},
		{"password required", nil, errors.New("NOAUTH Authentication required"), "Password"},
		{"keychain", nil, &db.SecretReadError{Name: "password", Err: errors.New("locked")}, "Password"},
		{"unknown database", nil, &pgconn.PgError{Code: "3D000", Message: "database does not exist"}, "Database"},
		{"host not found", nil, &net.DNSError{Name: "db", IsNotFound: true}, "Host"},
		{"refused", nil, fmt.Errorf("dial: %w", syscall.ECONNREFUSED), "Host"},
		{"timeout", nil, context.DeadlineExceeded, "Host"},
		{"SSH host refused", ssh, &sshtunnel.HopError{Op: "dial", Addr: "bastion:22", Err: syscall.ECONNREFUSED}, "SSH host"},
		{"TLS", nil, x509.UnknownAuthorityError{}, "TLS"},
		{"SSH key", ssh, errors.New("ssh: handshake failed: ssh: unable to authenticate"), "Choose a Private Key"},
		{"SSH password", func(f *connForm) { ssh(f); f.cfg.SSH.KeyPath = "" }, errors.New("ssh: unable to authenticate"), "SSH password"},
		{"proxy", proxy, &netproxy.Error{Proxy: "proxy:1080", Err: errors.New("refused")}, "Proxy host"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newTestApp(t)
			tt, f := openSheet(t, a, 1200, 840, nil)
			f.cfg.Name, f.envChosen = "c", true
			if c.set != nil {
				c.set(f)
				f.initSSHChips()
			}
			f.sync()
			tt.Frame()
			failTest(f, c.err)
			tt.Frame()
			if c.name == "auth" {
				tt.Key(0, ui.KeyF6)
			} else if err := tt.Click("Show Field"); err != nil {
				t.Fatalf("%v: %q", err, tt.Texts())
			}
			tt.Frame()
			if !tt.Focused(c.focus) || f.err == "" || f.errField == fieldNone || !f.errShown {
				t.Fatalf("focused %q %v, reason %q on %d shown %v: %q", c.focus, tt.Focused(c.focus), f.err, f.errField, f.errShown, tt.Texts())
			}
		})
	}
}

// A server of another engine than the form's says so at the last hop,
// with the change one click away.
func TestEngineMismatchOnRoute(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.envChosen = "Ledger", "localhost", true
	f.sync()
	tt.Frame()
	f.testOK, f.testResult, f.testServer = true, "Connected to CockroachDB 24.1 in 96ms, but the connection is set to PostgreSQL.", identifiedServer{engine: db.CockroachDB, version: "24.1.3"}
	f.testEnded = time.Now()
	f.seenInputs = fmt.Sprint(f.inputs())
	f.bump()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "connection-route-mismatch")
	if !tt.HasText("It is CockroachDB 24.1, not PostgreSQL.") {
		t.Fatalf("no mismatch: %q", tt.Texts())
	}
	if err := tt.Click("Use CockroachDB"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.engine != "CockroachDB" || tt.HasText("It is CockroachDB 24.1, not PostgreSQL.") {
		t.Fatalf("after Use: %q", f.engine)
	}
}

// Under 1000 px, the line over the buttons names the failed hop and holds
// its reason, Show Field and Copy, or the success; in a wide window it
// shows only a refusal no field holds.
func TestNarrowWindowResultLine(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 900, 700, nil)
	f.cfg.Name, f.envChosen = "Billing", true
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "deploy", KeyPath: "~/.ssh/id_ed25519"}
	f.initSSHChips()
	f.sync()
	tt.Frame()
	failTest(f, errors.New("ssh: unable to authenticate, attempted methods [none publickey], no supported methods remain"))
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-narrow-failed")
	line, ok := tt.Find("SSH tunnel: " + db.ProblemSSHAuth.Hint())
	cancel, _ := tt.Find("Cancel")
	if !ok || line.Y > cancel.Y || !tt.HasText("Show Field") || !tt.HasText("Copy") || !testutil.HasTextContaining(tt, "no supported methods remain") {
		t.Fatalf("narrow failure: %q", tt.Texts())
	}
	f.cfg.SSH = db.SSHConfig{}
	f.cfg.Host = "billing-db"
	f.sync()
	tt.Frame()
	f.testOK, f.testResult, f.testEnded = true, "Connected to PostgreSQL 17.2 in 212ms", time.Now()
	f.seenInputs = fmt.Sprint(f.inputs())
	f.bump()
	tt.Resize(700, 700)
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-narrowest-ok")
	if !tt.HasText("Connected to PostgreSQL 17.2 in 212ms") {
		t.Fatalf("narrow success: %q", tt.Texts())
	}
	tt.Resize(1200, 840)
	failTest(f, errors.New("dial tcp: lookup billing-db: no such host"))
	tt.Frame()
	if _, ok := tt.Find("Server and sign in: dial tcp: lookup billing-db: no such host"); ok {
		t.Fatal("a wide window shows a test's failure over the buttons")
	}
	f.cfg.Name = ""
	f.cfg.Host = ""
	f.saveConnForm(a, false)
	tt.Frame()
	if f.errField != fieldHost || !f.errShown {
		t.Fatalf("refusal about %d shown %v", f.errField, f.errShown)
	}
}

// The TLS mark of a hop says what TLS will do until the hop passes, then
// what it did: verified, on, or none at all.
func TestTlsMarkAfterPass(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.envChosen, f.tls = "c", true, tlsLabels[db.TLSVerifyFull]
	f.sync()
	tt.Frame()
	if !tt.HasText("TLS will verify") {
		t.Fatalf("before: %q", tt.Texts())
	}
	for _, c := range []struct {
		mode  db.TLSMode
		state string
		want  string
	}{{db.TLSVerifyFull, "TLS", "TLS verified"}, {db.TLSRequire, "TLS", "TLS on"}, {db.TLSPrefer, "no TLS", "no TLS"}} {
		f.tls = tlsLabels[c.mode]
		f.sync()
		tt.Frame()
		f.testOK, f.testResult, f.testTLS, f.testEnded = true, "Connected to PostgreSQL 17.2 in 4ms", c.state, time.Now()
		f.testStarted = map[db.ConnectStage]time.Time{db.StageServer: time.Now()}
		f.seenInputs = fmt.Sprint(f.inputs())
		f.bump()
		tt.Frame()
		if !tt.HasText(c.want) || tt.HasText(tlsNote(routeHop{tls: c.mode})) {
			t.Errorf("%s with %s: %q", c.mode, c.state, tt.Texts())
		}
	}
}

// listenAndHold accepts connections and never answers them, as a server
// that hangs.
// sheetButton reports whether the connection sheet shows a button named
// name: the status bar's own, behind it, does not count.
func sheetButton(tt *ui.Tester, name string) bool {
	sheet, ok := tt.AccessNamed("Connection")
	if !ok {
		return false
	}
	in := func(r ui.Rect) bool {
		b := sheet.Bounds
		return r.X >= b.X && r.Y >= b.Y && r.X+r.W <= b.X+b.W && r.Y+r.H <= b.Y+b.H
	}
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleButton && n.Name == name && in(n.Bounds) {
			return true
		}
	}
	return false
}

func listenAndHold(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var held []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			held = append(held, c)
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		<-done
		for _, c := range held {
			c.Close()
		}
	})
	return ln.Addr().(*net.TCPAddr).Port
}

// Save and Connect saves the connection and stays, now editing it, while
// the connect runs on its route; closing the sheet does not stop it.
func TestSaveAndConnectStaysOpen(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.port, f.envChosen = "Billing", "127.0.0.1", strconv.Itoa(listenAndHold(t)), true
	f.tls = tlsLabels[db.TLSDisable]
	f.sync()
	tt.Frame()
	if err := tt.Click("Save and Connect"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f = a.dialogSlots.connForm.Peek()
	if len(a.conns) != 1 || f == nil || !f.open.Peek() || f.editing != a.conns[0] || f.id != "billing" {
		t.Fatalf("not saved in place: %d conns, form %+v", len(a.conns), f)
	}
	testutil.WaitFor(t, tt, "the server stage", func() bool { return f.testStage == db.StageServer })
	testutil.Snapshot(t, tt, "connection-route-saved-connecting")
	button, _ := tt.AccessNamed("Connecting…")
	if !tt.HasText("Saved. Connecting…") || !button.Disabled || !sheetButton(tt, "Close") || sheetButton(tt, "Cancel") {
		t.Fatalf("connecting: disabled %v: %q", button.Disabled, tt.Texts())
	}
	if err := tt.Click("Close"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dialogSlots.connForm.Peek() != nil || a.conns[0].Status != connection.StatusConnecting {
		t.Fatalf("closing: form %v, status %v", a.dialogSlots.connForm.Peek() != nil, a.conns[0].Status)
	}
	a.CancelConnect(a.conns[0])
}

// Once connected, the sheet closes, and the navigator shows the
// connection open.
func TestSaveAndConnectClosesWhenConnected(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := filepath.Join(t.TempDir(), "shop.sqlite")
	if err := db.CreateFile(context.Background(), db.SQLite, file); err != nil {
		t.Fatal(err)
	}
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.chooseEngine("SQLite")
	f.cfg.Name, f.cfg.Database = "shop", file
	f.sync()
	tt.Frame()
	if err := tt.Click("Save and Connect"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the connect", func() bool { return a.dialogSlots.connForm.Peek() == nil })
	if cn := a.conns[0]; cn.Status != connection.StatusConnected || !a.nav.isOpen(navNode{kind: nodeConn, conn: cn.Config.ID}) {
		t.Fatalf("status %v", cn.Status)
	}
}

// A failed connect leaves the sheet open on the saved connection, the
// failed hop holding the reason; no alert rises, but the failure is in
// the notifications and the audit log.
func TestSaveAndConnectFailureStays(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.port, f.envChosen = "Billing", "127.0.0.1", strconv.Itoa(port), true
	f.tls = tlsLabels[db.TLSDisable]
	f.sync()
	tt.Frame()
	if err := tt.Click("Save and Connect"); err != nil {
		t.Fatal(err)
	}
	cn := a.conns[0]
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-route-saved-failed")
	f = a.dialogSlots.connForm.Peek()
	if f == nil || !f.open.Peek() || !tt.HasText("Saved, but not connected") || !hopShows(tt, "Server and sign in", "failed") ||
		!tt.HasText(db.ProblemRefused.Hint()) || !tt.HasText("Save and Connect") || !tt.HasText("Close") {
		t.Fatalf("after the failure: %q", tt.Texts())
	}
	if a.frontAlert() != nil || a.frontFlow() != nil {
		t.Fatal("an alert rose over the sheet")
	}
	noted := false
	for _, n := range a.notes.list {
		noted = noted || strings.Contains(n.title, "Billing")
	}
	if !noted || countEvents(t, a, cn, audit.KindConnect) != 1 {
		t.Fatalf("notes %+v, connect events %d", a.notes.list, countEvents(t, a, cn, audit.KindConnect))
	}
}

func TestShortDuration(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{
		500 * time.Microsecond:  "<1 ms",
		84 * time.Millisecond:   "84 ms",
		999 * time.Millisecond:  "999 ms",
		time.Second:             "1.0 s",
		1240 * time.Millisecond: "1.2 s",
		15 * time.Second:        "15.0 s",
	} {
		if got := hopDuration(d); got != want {
			t.Errorf("hopDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

// A change to the form while a test runs ends the test: what it says
// later is not drawn on the changed form. A Save and Connect's result is
// not drawn on a form changed since either; its connect goes on.
func TestLateTestResultDroppedAfterChange(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.port, f.envChosen = "c", "127.0.0.1", strconv.Itoa(listenAndHold(t)), true
	f.tls = tlsLabels[db.TLSDisable]
	f.sync()
	tt.Frame()
	f.testConnection(a)
	tt.Frame()
	if !f.testing {
		t.Fatal("no test")
	}
	f.chooseEngine("MySQL")
	tt.Frame()
	if f.testing {
		t.Fatal("the test runs on after a change")
	}
	for range 10 {
		tt.Advance(50 * time.Millisecond)
	}
	if f.runError() != nil || f.testResult != "" || testutil.HasTextContaining(tt, "Stopped at") {
		t.Fatalf("a late result: %v %q", f.runError(), f.testResult)
	}

	f.chooseEngine("PostgreSQL")
	f.port = strconv.Itoa(listenAndHold(t))
	f.sync()
	tt.Frame()
	f.saveConnForm(a, true)
	tt.Frame()
	g := a.dialogSlots.connForm.Peek()
	cn := a.conns[0]
	g.cfg.Name = "changed"
	g.sync()
	tt.Frame()
	a.CancelConnect(cn)
	tt.Frame()
	tt.Frame()
	if g.runError() != nil || tt.HasText("Saved, but not connected") || cn.Status != connection.StatusFailed {
		t.Fatalf("the connect's failure drawn on the changed form: %v", g.runError())
	}
}

// A failed test shows its whole error, which can be selected.
func TestConnFormTestErrorInFull(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	f := formWith(t, a)
	f.testResult, f.testOK = "dial tcp: refused\n\nthe second line says why", false
	f.bump()
	tt.Frame()
	if !tt.HasText("the second line says why") && !strings.Contains(strings.Join(tt.Texts(), "\n"), "the second line says why") {
		t.Fatalf("the full error is not shown: %q", tt.Texts())
	}
}

// Test Connection turns to Stop while it runs, in its place; where the
// route panel is not shown, a failure shows over the buttons, inside the
// dialog, which do not move as it comes.
func TestConnectionTestShowsProgressAndFailure(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	f := formWith(t, a)
	tt.Frame()
	tt.Advance(time.Second) // the dialog has come in
	tt.Frame()
	before, _ := tt.AccessNamed("Test Connection")
	f.testing = true
	f.bump()
	tt.Frame()
	tt.Advance(time.Second) // the label done changing
	during, ok := tt.AccessNamed("Stop")
	if !ok || !tt.HasText("Reading the saved passwords…") {
		t.Fatalf("a running test shows %q", tt.Texts())
	}
	if during.Bounds != before.Bounds {
		t.Errorf("the button moved from %v to %v as the test began", before.Bounds, during.Bounds)
	}
	if during.Disabled || !during.Focusable {
		t.Errorf("while testing Stop is disabled %v, focusable %v", during.Disabled, during.Focusable)
	}
	f.testing = false
	f.bump()
	tt.Resize(900, 700)
	tt.Frame()
	cancel, _ := tt.Find("Cancel")
	f.testResult, f.testOK = "dial tcp: refused", false
	f.bump()
	tt.Frame()
	why, ok := tt.Find("dial tcp: refused")
	after, _ := tt.Find("Cancel")
	if !ok || why.Y > after.Y {
		t.Errorf("the failure at %v (found %v) is not over the buttons at %v", why, ok, after)
	}
	if after.Y != cancel.Y {
		t.Errorf("the buttons moved from %v to %v as the failure came", cancel.Y, after.Y)
	}
	testutil.Snapshot(t, tt, "connection-test-failed")
}
