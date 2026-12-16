package app

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/netproxy/proxytest"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
)

// billing is a production connection through an SSH tunnel, as the
// mocks draw it.
var billing = db.Config{ID: "billing", Name: "Billing", Engine: db.Postgres, Host: "billing-db.internal.example.com", Port: 5432,
	User: "app", Database: "billing", Env: db.Production, ReadOnly: true, TLS: db.TLSVerifyFull,
	SSH: db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "deploy", KeyPath: "~/.ssh/id_ed25519"}}

// surfaceApp is an app drawn at the size of the mocks, in the dark theme
// when dark is set.
func surfaceApp(t *testing.T, dark bool, w, h int) (*App, *ui.Tester) {
	t.Helper()
	a := newTestApp(t)
	if dark {
		a.settings.Theme = "dark"
	}
	tt := testutil.NewTester(t, a.viewMain, float32(w), float32(h))
	tt.SetDark(dark)
	return a, tt
}

// settle draws until the surface's animations end.
func settleSurface(tt *ui.Tester) {
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
}

// Every row the agreement lists, where a password goes and the care
// taken, is on the surface, a changed one marked; none holds a secret.
func TestConnectSurfaceShowsEveryTrustDetail(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		dark, changed bool
	}{{"connect-trust", false, true}, {"connect-trust-first", false, false}, {"connect-trust-dark", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			a, tt := surfaceApp(t, c.dark, 1200, 840)
			cfg := billing
			cfg.Proxy = db.ProxyConfig{Kind: "socks5", Host: "proxy.example.com", Port: 1080, User: "me"}
			cfg.SSH.Jump = "jump.example.com"
			cfg.PasswordCommand, cfg.PasswordEnv, cfg.CertFile, cfg.KeyFile = "op read op://Vault/billing", "DGOPHER_BILLING", "/certs/app.pem", "/certs/app.key"
			cn := addConn(a, cfg)
			a.st.Secrets().Set(trust.KeychainKey(&cn.Config, "ssh-passphrase"), "passphrase-secret")
			pulled(a)
			if c.changed {
				cn.Config.SSH.Host = "bastion-2.example.com"
			}
			a.Connect(cn, nil)
			settleSurface(tt)
			fl := asked(a, stepAgree)
			if fl == nil {
				t.Fatal("not asked")
			}
			want := append(secretDetails(&cn.Config), trust.ProtectionDetails(&cn.Config, nil)...)
			if len(fl.details) != len(want) {
				t.Fatalf("%d rows, want %d", len(fl.details), len(want))
			}
			testutil.Snapshot(t, tt, c.name)
			for _, d := range fl.details {
				if !tt.HasText(d.Label) || !tt.HasText(d.Value) {
					t.Errorf("row %s: %q not shown", d.Label, d.Value)
				}
			}
			notice := map[bool]string{true: "proj’s project file changed where this connection sends your password.",
				false: "proj’s project file sets where this connection sends your password."}[c.changed]
			if !tt.HasText(notice) || tt.HasText("changed") != c.changed || !tt.HasText("Care taken") {
				t.Errorf("notice %q, changed mark: %q", notice, tt.Texts())
			}
			for _, s := range tt.Texts() {
				if strings.Contains(s, "passphrase-secret") {
					t.Fatalf("a secret is shown: %q", s)
				}
			}
		})
	}
}

// The keychain is offered only when it lost the password, and then
// the question says so.
func TestConnectSurfaceKeepOnlyWhenLost(t *testing.T) {
	t.Parallel()
	a, tt := surfaceApp(t, false, 1200, 840)
	cfg := billing
	cfg.AskPassword = true
	asks := addConn(a, cfg)
	a.Connect(asks, nil)
	testutil.WaitFor(t, tt, "the password", func() bool { return asked(a, stepPassword) != nil })
	settleSurface(tt)
	testutil.Snapshot(t, tt, "connect-password")
	if !tt.HasText("Password for app") || tt.HasText("Keep it in the system keychain") || tt.HasText("The keychain no longer has this password.") ||
		!tt.Focused("Password for app") || !hopShows(tt, "Server and sign in", "not tested") {
		t.Fatalf("asked every time: %q", tt.Texts())
	}
	a.cancelFlow(asked(a, stepPassword))

	lost := refused
	lost.ID, lost.Name, lost.Env, lost.User, lost.Host = "ledger", "Ledger", db.Staging, "app", "ledger.staging.example.com"
	lost.Proxy = db.ProxyConfig{Kind: "socks5", Host: "127.0.0.1", Port: 1}
	cn := addConn(a, lost)
	a.st.Secrets().Set(legacyPasswordKey(&cn.Config), "old")
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the password", func() bool { return asked(a, stepPassword) != nil })
	settleSurface(tt)
	testutil.Snapshot(t, tt, "connect-password-lost")
	if !tt.HasText("Keep it in the system keychain") || !tt.HasText("The keychain no longer has this password.") {
		t.Fatalf("lost: %q", tt.Texts())
	}
}

// Connections asking at once take turns, the surface counting them;
// once answered, the hops tick, and Stop stops the connect.
func TestConnectSurfaceCounts(t *testing.T) {
	t.Parallel()
	a, tt := surfaceApp(t, false, 1200, 840)
	s := sshtest.Start(t, "secret", nil)
	a.appKnownHosts = filepath.Join(t.TempDir(), "known_hosts")
	if err := sshtunnel.Trust(a.appKnownHosts, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	first := billing
	first.Host, first.Port, first.AskPassword, first.TLS = "127.0.0.1", listenAndHold(t), true, db.TLSDisable
	first.SSH = db.SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "deploy", Password: "secret"}
	cn := addConn(a, first)
	for _, id := range []string{"ledger", "audit"} {
		cfg := refused
		cfg.ID, cfg.Name, cfg.AskPassword = id, id, true
		addConn(a, cfg)
	}
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the first", func() bool { return asked(a, stepPassword) != nil })
	for _, other := range a.conns[1:] {
		a.Connect(other, nil)
	}
	testutil.WaitFor(t, tt, "all three", func() bool { return len(a.surfaceFlows()) == 3 })
	if !tt.HasText("1 of 3") {
		t.Fatalf("no count: %q", tt.Texts())
	}
	submitPassword(a, "pw")
	testutil.WaitFor(t, tt, "the server", func() bool { return asked(a, stepConnecting) != nil && hopShows(tt, "Server and sign in", "running") })
	settleSurface(tt)
	testutil.Snapshot(t, tt, "connect-connecting")
	if !tt.HasText("1 of 3") || !hopShows(tt, "SSH tunnel", "passed") || !tt.HasText("Closes when connected") || !tt.HasText("Stop") {
		t.Fatalf("connecting: %q", tt.Texts())
	}
	if err := tt.Click("Stop"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if cn.Status != connection.StatusFailed || !tt.HasText("1 of 2") {
		t.Fatalf("after Stop: status %v, %q", cn.Status, tt.Texts())
	}
}

// Edit Connection on a failure opens the sheet with its hop failed and
// the caret in the field the cause points at.
func TestConnectSurfaceEditOpensSheetAtField(t *testing.T) {
	t.Parallel()
	a, tt := surfaceApp(t, false, 1200, 840)
	cn := addConn(a, refused)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return failureShown(a) != nil })
	settleSurface(tt)
	testutil.Snapshot(t, tt, "connect-failed-refused")
	if !tt.HasText(db.ProblemRefused.Hint()) || !tt.HasText("Also in the notifications") || !hopShows(tt, "Server and sign in", "failed") {
		t.Fatalf("the failure: %q", tt.Texts())
	}
	if err := tt.Click("Edit Connection"); err != nil {
		t.Fatal(err)
	}
	settleSurface(tt)
	f := a.dialogSlots.connForm.Peek()
	if f == nil || f.editing != cn || a.frontFlow() != nil || !hopShows(tt, "Server and sign in", "failed") || !tt.Focused("Host") ||
		!tt.HasText("Nothing listens at this host and port") {
		t.Fatalf("the sheet: %v, %q", f, tt.Texts())
	}
}

// The failures the mocks draw: the main button follows the cause.
func TestConnectSurfaceFailureLooks(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, err string
		kind      db.ProblemKind
		main      string
	}{
		{"connect-failed-auth", `FATAL: password authentication failed for user "app" (SQLSTATE 28P01)`, db.ProblemAuth, "Edit Connection"},
		{"connect-failed-timeout", "dial tcp 10.0.4.12:5432: i/o timeout", db.ProblemTimeout, "Retry"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, tt := surfaceApp(t, false, 1200, 840)
			cn := addConn(a, billing)
			err := errors.New(c.err)
			cn.Fail(err)
			cn.ErrKind = c.kind
			a.connectFailed(cn, true, time.Now())
			fl := failureShown(a)
			t0 := time.Now()
			fl.started, fl.ended = map[db.ConnectStage]time.Time{db.StageSSH: t0, db.StageServer: t0.Add(84 * time.Millisecond)}, t0.Add(300*time.Millisecond)
			settleSurface(tt)
			testutil.Snapshot(t, tt, c.name)
			texts := tt.Texts()
			if !tt.HasText(c.kind.Hint()) || !tt.HasText(c.err) || texts[len(texts)-1] != c.main || !hopShows(tt, "SSH tunnel", "passed") {
				t.Fatalf("texts %q", texts)
			}
		})
	}
}

// The new and the changed host keys, as the surface shows them.
func TestConnectSurfaceHostKeyLooks(t *testing.T) {
	t.Parallel()
	a, tt := surfaceApp(t, false, 1200, 840)
	cn, s := sshBehind(t, a)
	cn.Config.Env, cn.Config.Name = db.Staging, "Ledger"
	a.trust(cn)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the host key", func() bool { return asked(a, stepHostKey) != nil })
	settleSurface(tt)
	testutil.Snapshot(t, tt, "connect-host-key")
	if !tt.HasText("First time connecting to this SSH server.") || !hopShows(tt, "SSH tunnel", "running") || !tt.HasText("Copy Key") {
		t.Fatalf("new key: %q", tt.Texts())
	}
	a.cancelFlow(asked(a, stepHostKey))
	other, _ := sshtest.NewSigner(t)
	if err := sshtunnel.Trust(a.appKnownHosts, s.Addr, other.PublicKey()); err != nil {
		t.Fatal(err)
	}
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the refusal", func() bool { return asked(a, stepHostKeyChanged) != nil })
	settleSurface(tt)
	testutil.Snapshot(t, tt, "connect-host-key-changed")
	if !hopShows(tt, "SSH tunnel", "failed") || !tt.HasText("The SSH host key changed.") || tt.HasText("Trust and Connect") {
		t.Fatalf("changed key: %q", tt.Texts())
	}
}

// Test Connection asks a password asked every time in the route panel,
// for that test only, not over the sheet.
func TestTestAsksPasswordInPanel(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.cfg.User, f.port, f.envChosen = "Billing", "127.0.0.1", "app", "1", true
	f.source = passwordSources[trust.SourceAsk]
	f.sync()
	tt.Frame()
	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	settleSurface(tt)
	testutil.Snapshot(t, tt, "test-asks-password")
	if f.question == nil || len(a.flows) != 0 || a.confirm.Peek() != nil || !tt.HasText("Password for app") || !tt.HasText("For this test only; not kept.") ||
		!tt.HasText("Waiting for the password") || !tt.HasText("Stop") || !tt.Focused("Password for app") {
		t.Fatalf("the panel: %q", tt.Texts())
	}
	tt.Type("typed")
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing && f.testResult != "" })
	if f.question != nil || f.cfg.Password != "" || f.testOK {
		t.Fatalf("after: question %v, kept %q, ok %v", f.question, f.cfg.Password, f.testOK)
	}
}

// A test that meets a new SSH host key offers it on the tunnel's hop:
// trusted as a connect trusts it, the test runs again.
func TestTestOffersHostKey(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn, s := sshBehind(t, a)
	cn.Config.Env, cn.Config.Name = db.Staging, "Ledger"
	a.trust(cn)
	tt, f := openSheet(t, a, 1200, 840, cn)
	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the host key", func() bool { return f.question != nil })
	settleSurface(tt)
	testutil.Snapshot(t, tt, "test-offers-host-key")
	q := f.question
	if q.step != stepHostKey || !tt.HasText("First time here.") || !tt.HasText("Compare its key:") || !tt.HasText(q.fingerprint) || !hopShows(tt, "SSH tunnel", "running") ||
		!tt.HasText("Waiting for your answer") {
		t.Fatalf("the panel: %q", tt.Texts())
	}
	if err := tt.Click("Trust"); err != nil {
		t.Fatal(err)
	}
	if e := lastEvent(t, a, cn, audit.KindTrust); e == nil || e.Detail != "trusted SSH host "+s.Addr+" with key "+q.fingerprint {
		t.Fatalf("trust event %+v", e)
	}
	testutil.WaitFor(t, tt, "the test again", func() bool { return !f.testing && f.testResult != "" })
	tt.Frame()
	if f.question != nil || !hopShows(tt, "SSH tunnel", "passed") || !hopShows(tt, "Server and sign in", "failed") {
		t.Fatalf("after trusting: %q", tt.Texts())
	}
}

// Testing an edited shared connection asks the agreement in the panel,
// what changed marked; Agree and Test records it as before, and tests.
func TestTestAsksAgreementInPanel(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cfg := billing
	cfg.SSH.Host, cfg.SSH.Port = "127.0.0.1", 1
	cn := addConn(a, cfg)
	cn.Config.SSH.Host = "bastion-2.example.com"
	tt, f := openSheet(t, a, 1200, 840, cn)
	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	tt.MoveTo(ui.Point{X: 4, Y: 830}) // no tooltip in the picture
	settleSurface(tt)
	testutil.Snapshot(t, tt, "test-asks-agreement")
	q := f.question
	if q == nil || q.step != stepAgree || !tt.HasText("proj’s project file set this route.") || !tt.HasText("Testing sends your password along it.") ||
		!tt.HasText("changed") || !testutil.HasTextContaining(tt, "bastion-2.example.com") || !tt.HasText("Agree to this route to test it") {
		t.Fatalf("the panel: %q", tt.Texts())
	}
	for _, d := range append(secretDetails(&cn.Config), trust.ProtectionDetails(&cn.Config, nil)...) {
		if !tt.HasText(d.Label) || !tt.HasText(d.Value) {
			t.Errorf("row %s: %q not in the panel", d.Label, d.Value)
		}
	}
	tt.Scroll(ui.Point{X: 1000, Y: 400}, 0, 2000) // the panel: every row is above the button
	tt.Frame()
	if err := tt.Click("Agree and Test"); err != nil {
		t.Fatal(err)
	}
	e := lastEvent(t, a, cn, audit.KindConfirm)
	if e == nil || e.Detail != q.title+" — "+strings.Join(q.reasons, "; ") || !strings.HasPrefix(e.Detail, "Test Billing? — ") || !a.trusted(cn) {
		t.Fatalf("event %+v, trusted %v", e, a.trusted(cn))
	}
	if !f.testing && f.testResult == "" {
		t.Fatal("the test did not run")
	}
	f.stopTest()
}

// In a window too narrow for the route panel, the test's question takes
// the line over the buttons.
func TestNarrowWindowAsksInLine(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 900, 700, nil)
	f.cfg.Name, f.cfg.Host, f.cfg.User, f.port, f.envChosen = "Billing", "127.0.0.1", "app", "1", true
	f.source = passwordSources[trust.SourceAsk]
	f.sync()
	tt.Frame()
	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	settleSurface(tt)
	testutil.Snapshot(t, tt, "test-narrow-asks")
	if !tt.HasText("Password for app") || !tt.HasText("· for this test only; not kept") || !tt.HasText("Test") || !tt.HasText("Stop") {
		t.Fatalf("the line: %q", tt.Texts())
	}
	tt.Type("typed")
	if err := tt.Click("Test"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing && f.testResult != "" })
}

// Save and Connect in place asks a password the keychain lost on the
// route, and its hops go on ticking once it is given.
func TestSaveAndConnectTicksThroughPassword(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	proxy := proxytest.SOCKS5(t, "me", "secret")
	cfg := refused
	cfg.Name, cfg.Port, cfg.Env = "Billing", listenAndHold(t), db.Staging
	cfg.Proxy = db.ProxyConfig{Kind: proxy.Kind, Host: proxy.Host, Port: proxy.Port, User: "me", Password: "secret"}
	cn := addConn(a, cfg)
	a.st.Secrets().Set(legacyPasswordKey(&cn.Config), "old")
	tt, f := openSheet(t, a, 1200, 840, cn)
	if err := tt.Click("Save and Connect"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the password", func() bool {
		f := a.dialogSlots.connForm.Peek()
		return f != nil && f.sheetQuestion(a) != nil
	})
	settleSurface(tt)
	f = a.dialogSlots.connForm.Peek()
	if a.frontFlow() != nil || !tt.HasText("The keychain no longer has this password.") || !tt.HasText("Keep it in the system keychain") {
		t.Fatalf("asked: surface %v, %q", a.frontFlow(), tt.Texts())
	}
	tt.Type("typed")
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the server", func() bool { return f.testStage == db.StageServer })
	tt.Frame()
	if a.frontFlow() != nil || !hopShows(tt, "SOCKS5 proxy", "passed") || !hopShows(tt, "Server and sign in", "running") {
		t.Fatalf("ticking: %q", tt.Texts())
	}
	a.CancelConnect(cn)
}

// Save and Connect asks a new SSH host key on the route, not over the
// sheet; trusted, the connect goes on there.
func TestSaveAndConnectAsksHostKeyInPanel(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn, s := sshBehind(t, a)
	tt, _ := openSheet(t, a, 1200, 840, cn)
	if err := tt.Click("Save and Connect"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the host key", func() bool {
		f := a.dialogSlots.connForm.Peek()
		return f != nil && f.sheetQuestion(a) != nil
	})
	settleSurface(tt)
	if a.frontFlow() != nil || !tt.HasText("First time here.") || !hopShows(tt, "SSH tunnel", "running") {
		t.Fatalf("asked: surface %v, %q", a.frontFlow(), tt.Texts())
	}
	if err := tt.Click("Trust"); err != nil {
		t.Fatal(err)
	}
	if e := lastEvent(t, a, cn, audit.KindTrust); e == nil || !strings.Contains(e.Detail, s.Addr) {
		t.Fatalf("trust event %+v", e)
	}
	testutil.WaitFor(t, tt, "the failure past the tunnel", func() bool {
		return cn.Status == connection.StatusFailed && hopShows(tt, "SSH tunnel", "passed") && hopShows(tt, "Server and sign in", "failed")
	})
	if a.frontFlow() != nil || a.frontAlert() != nil {
		t.Fatalf("over the sheet: %v %v", a.frontFlow(), a.frontAlert())
	}
}

// Trusting a host key the test met is recorded in the project's audit
// log, as a connect's is; with no project yet, the panel says it is not.
func TestTestHostKeyTrustIsAudited(t *testing.T) {
	s := sshtest.Start(t, "secret", nil)
	sheet := func(a *App) (*ui.Tester, *connForm) {
		a.appKnownHosts = filepath.Join(t.TempDir(), "known_hosts")
		tt, f := openSheet(t, a, 1200, 840, nil)
		f.cfg.Name, f.cfg.Host, f.port, f.envChosen = "Ledger", "127.0.0.1", "1", true
		f.cfg.SSH = db.SSHConfig{Enabled: true, Host: s.Host, User: "tester", Password: "secret"}
		f.initSSHChips()
		f.sshPort = strconv.Itoa(s.Port)
		f.sync()
		tt.Frame()
		if err := tt.Click("Test Connection"); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "the host key", func() bool { return f.question != nil })
		tt.Frame()
		return tt, f
	}
	a := newTestApp(t)
	tt, f := sheet(a)
	fp := f.question.fingerprint
	if tt.HasText("No project yet: this is not recorded in an audit log.") {
		t.Fatal("a project's test says it is not recorded")
	}
	if err := tt.Click("Trust"); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range auditEvents(t, a) {
		if e.Kind == audit.KindTrust && e.Detail == "trusted SSH host "+s.Addr+" with key "+fp {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d trust events: %+v", n, auditEvents(t, a))
	}
	f.stopTest()

	bare := newBareApp(t)
	tt, _ = sheet(bare)
	if !tt.HasText("No project yet: this is not recorded in an audit log.") {
		t.Fatalf("no project: %q", tt.Texts())
	}
}

// In a window too narrow for the route panel, Save and Connect's
// password the keychain lost still offers the keychain, and unticked,
// keeps nothing.
func TestNarrowWindowShowsKeepChoice(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cfg := refused
	cfg.Name, cfg.Env = "Billing", db.Staging
	cfg.Proxy = db.ProxyConfig{Kind: "socks5", Host: "127.0.0.1", Port: 1}
	cn := addConn(a, cfg)
	legacy := legacyPasswordKey(&cn.Config)
	a.st.Secrets().Set(legacy, "old")
	tt, _ := openSheet(t, a, 900, 700, cn)
	if err := tt.Click("Save and Connect"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the password", func() bool {
		f := a.dialogSlots.connForm.Peek()
		return f != nil && f.sheetQuestion(a) != nil
	})
	settleSurface(tt)
	q := a.dialogSlots.connForm.Peek().sheetQuestion(a)
	if !tt.HasText("The keychain no longer has this password.") || !tt.HasText("Keep it in the system keychain") || !q.keep {
		t.Fatalf("the line: %q", tt.Texts())
	}
	if err := tt.Click("Keep it in the system keychain"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if q.keep {
		t.Fatal("still ticked")
	}
	q.password = "typed" // the click on the box took the focus
	if err := tt.Click("Connect"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the connect", func() bool { return cn.Status != connection.StatusConnecting })
	if pw, err := a.st.Secrets().Get(trust.KeychainKey(&cn.Config, "password")); err == nil {
		t.Fatalf("kept %q", pw)
	}
	if pw, _ := a.st.Secrets().Get(legacy); pw != "old" {
		t.Fatalf("the old key holds %q", pw)
	}
}

// A new host key the test was not let trust is said to be not trusted
// yet, not changed.
func TestDeclinedHostKeySaysNotTrusted(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn, _ := sshBehind(t, a)
	tt, f := openSheet(t, a, 1200, 840, cn)
	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the host key", func() bool { return f.question != nil })
	tt.Frame()
	if err := tt.Click("Stop"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("The SSH server's key is not trusted yet.") || tt.HasText(db.ProblemSSHHostKey.Hint()) || !hopShows(tt, "SSH tunnel", "failed") {
		t.Fatalf("declined: %q", tt.Texts())
	}
	if err := tt.Click("Show Field"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Host key not trusted") || testutil.HasTextContaining(tt, "host key changed") {
		t.Fatalf("its field: %q", tt.Texts())
	}
}
