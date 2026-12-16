package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/redact"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
)

// asked is the question of step the connecting surface shows, nil when
// it shows another or none.
func asked(a *App, step connectStep) *connectFlow {
	if fl := a.frontFlow(); fl != nil && fl.step == step {
		return fl
	}
	return nil
}

// failureShown is the failure the connecting surface shows, nil when it
// shows none.
func failureShown(a *App) *connectFlow { return asked(a, stepFailed) }

// submitPassword answers the password the surface asks with pw, as
// typing it and pressing Enter does.
func submitPassword(a *App, pw string) {
	fl := asked(a, stepPassword)
	fl.password = pw
	a.answerFlow(fl)
}

// countedSecrets is a keychain that counts its reads.
type countedSecrets struct {
	store.Secrets
	reads *atomic.Int32
}

func (s countedSecrets) Get(key string) (string, error) {
	s.reads.Add(1)
	return s.Secrets.Get(key)
}

// refused is a PostgreSQL server that refuses every connect.
var refused = db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", Database: "x", Env: db.Development}

// pulled makes cn as if it arrived in a pull: never agreed to.
func pulled(a *App) { a.settings.TrustedShared = nil }

// sshBehind is a connection to a refused server through a new SSH
// server, whose key DGopher's known_hosts does not hold.
func sshBehind(t *testing.T, a *App) (*connection.Conn, *sshtest.Server) {
	t.Helper()
	s := sshtest.Start(t, "secret", nil)
	a.appKnownHosts = filepath.Join(t.TempDir(), "known_hosts")
	cfg := refused
	cfg.SSH = db.SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "tester", Password: "secret"}
	return addConn(a, cfg), s
}

// The agreement comes first, before any secret is read; the password
// next, before anything opens; then the connect, whose failure the same
// surface shows.
func TestConnectFlowTrustThenPassword(t *testing.T) {
	var reads atomic.Int32
	st, _ := store.Open(t.TempDir(), countedSecrets{storetest.MemorySecrets(), &reads})
	a := startApp(t, st)
	if _, err := a.addProject(newProjectDir(t, "p")); err != nil {
		t.Fatal(err)
	}
	cfg := refused
	cfg.AskPassword = true
	cn := addConn(a, cfg)
	pulled(a)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	before := reads.Load()
	a.Connect(cn, nil)
	tt.Frame()
	time.Sleep(100 * time.Millisecond)
	if asked(a, stepAgree) == nil || reads.Load() != before || cn.Status != connection.StatusIdle {
		t.Fatalf("agreement %v, keychain reads %d, status %v", asked(a, stepAgree), reads.Load()-before, cn.Status)
	}
	if err := tt.Click("Connect"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the password", func() bool { return asked(a, stepPassword) != nil })
	if countEvents(t, a, cn, audit.KindConnect) != 0 || a.connecting[cn] != nil {
		t.Fatalf("opened before the password: %d connects, attempt %v", countEvents(t, a, cn, audit.KindConnect), a.connecting[cn])
	}
	tt.Type("typed")
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the failure", func() bool { return failureShown(a) != nil })
	if cn.Status != connection.StatusFailed || countEvents(t, a, cn, audit.KindConnect) != 1 || !a.trusted(cn) {
		t.Fatalf("status %v, connects %d, trusted %v", cn.Status, countEvents(t, a, cn, audit.KindConnect), a.trusted(cn))
	}
}

// A new SSH host key is asked only once the SSH server presented it;
// trusting keeps it in DGopher's known_hosts, records it, and connects.
func TestConnectFlowHostKey(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn, s := sshBehind(t, a)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the host key", func() bool { return asked(a, stepHostKey) != nil })
	fl := asked(a, stepHostKey)
	if fl.host != s.Addr || fl.fingerprint == "" || cn.Status != connection.StatusFailed || countEvents(t, a, cn, audit.KindConnect) != 1 {
		t.Fatalf("asked %+v; status %v, connects %d", fl, cn.Status, countEvents(t, a, cn, audit.KindConnect))
	}
	tt.Frame()
	if !tt.HasText(fl.fingerprint) || !tt.HasText("Trust and Connect") || !tt.HasText("Saved to DGopher’s known_hosts") {
		t.Fatalf("texts %q", tt.Texts())
	}
	if err := tt.Click("Trust and Connect"); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(a.appKnownHosts)
	if err != nil || len(kept) == 0 {
		t.Fatalf("known_hosts: %q, %v", kept, err)
	}
	if e := lastEvent(t, a, cn, audit.KindTrust); e == nil || e.Detail != "trusted SSH host "+s.Addr+" with key "+fl.fingerprint {
		t.Fatalf("trust event %+v", e)
	}
	testutil.WaitFor(t, tt, "the connect through the tunnel", func() bool { return failureShown(a) != nil })
	if countEvents(t, a, cn, audit.KindConnect) != 2 || strings.Contains(cn.Err, "host key") {
		t.Fatalf("connects %d, err %q", countEvents(t, a, cn, audit.KindConnect), cn.Err)
	}
}

// A host key that changed is refused, as before: no way to trust it, the
// key kept as it was, and the refusal in the notifications.
func TestConnectFlowChangedHostKeyRefused(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn, s := sshBehind(t, a)
	other, _ := sshtest.NewSigner(t)
	if err := sshtunnel.Trust(a.appKnownHosts, s.Addr, other.PublicKey()); err != nil {
		t.Fatal(err)
	}
	was, _ := os.ReadFile(a.appKnownHosts)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.ConnectInline(cn, nil)
	testutil.WaitFor(t, tt, "the refusal", func() bool { return asked(a, stepHostKeyChanged) != nil })
	tt.Frame()
	if tt.HasText("Trust and Connect") || tt.HasText("Trust") || !tt.HasText("Close") || !testutil.HasTextContaining(tt, "differs from the one in known_hosts") {
		t.Fatalf("texts %q", tt.Texts())
	}
	if n := a.notes.list[len(a.notes.list)-1]; n.title != "The SSH host key changed" {
		t.Fatalf("last note %+v", n)
	}
	if err := tt.Click("Close"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	now, _ := os.ReadFile(a.appKnownHosts)
	if a.frontFlow() != nil || cn.Status != connection.StatusFailed || string(now) != string(was) || lastEvent(t, a, cn, audit.KindTrust) != nil {
		t.Fatalf("surface %v, status %v, known_hosts changed %v", a.frontFlow(), cn.Status, string(now) != string(was))
	}
}

// Cancel leaves the connection failed, not idle, at each question, so
// what connects as it comes into view does not ask again in a loop; what
// waited for it never runs.
func TestConnectFlowCancelFails(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		make func(*testing.T, *App) *connection.Conn
		step connectStep
		err  string
	}{
		{"agreement", func(t *testing.T, a *App) *connection.Conn { cn := addConn(a, refused); pulled(a); return cn }, stepAgree,
			"not connected: you did not agree to its destination"},
		{"password", func(t *testing.T, a *App) *connection.Conn {
			cfg := refused
			cfg.AskPassword = true
			return addConn(a, cfg)
		}, stepPassword, "no password was given"},
		{"host key", func(t *testing.T, a *App) *connection.Conn { cn, _ := sshBehind(t, a); return cn }, stepHostKey, "is not in known_hosts"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newTestApp(t)
			cn := c.make(t, a)
			tt := testutil.NewTester(t, a.viewMain, 1200, 840)
			ran := 0
			a.Connect(cn, func() { ran++ })
			testutil.WaitFor(t, tt, "the question", func() bool { return asked(a, c.step) != nil })
			tt.Frame()
			if err := tt.Click("Cancel"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if a.frontFlow() != nil || cn.Status != connection.StatusFailed || !strings.Contains(cn.Err, c.err) || len(cn.Waiters) != 0 || ran != 0 {
				t.Fatalf("surface %v, status %v, err %q, waiters %d, ran %d", a.frontFlow(), cn.Status, cn.Err, len(cn.Waiters), ran)
			}
			if a.trusted(cn) != (c.step != stepAgree) || lastEvent(t, a, cn, audit.KindTrust) != nil {
				t.Fatalf("trusted %v, trust event %v", a.trusted(cn), lastEvent(t, a, cn, audit.KindTrust))
			}
		})
	}
}

// A quiet reconnect asks nothing: what would ask leaves the connection
// failed, with a notification that offers to reconnect.
func TestConnectFlowQuietAsksNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		make func(*testing.T, *App) *connection.Conn
		why  string
	}{
		{"agreement", func(t *testing.T, a *App) *connection.Conn { cn := addConn(a, refused); pulled(a); return cn }, "its destination needs your agreement"},
		{"password", func(t *testing.T, a *App) *connection.Conn {
			cfg := refused
			cfg.AskPassword = true
			return addConn(a, cfg)
		}, "a password is needed"},
		{"host key", func(t *testing.T, a *App) *connection.Conn { cn, _ := sshBehind(t, a); return cn }, "its SSH server's host key needs checking"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newTestApp(t)
			cn := c.make(t, a)
			tt := testutil.NewTester(t, a.viewMain, 1200, 840)
			a.connect(cn, nil, connectQuiet)
			testutil.WaitFor(t, tt, "the failure", func() bool { return len(a.flows) > 0 || cn.Status == connection.StatusFailed })
			tt.Frame()
			if len(a.flows) > 0 || a.frontAlert() != nil || cn.Err != c.why {
				t.Fatalf("surface %d, alert %v, err %q", len(a.flows), a.frontAlert(), cn.Err)
			}
			if n := a.notes.list[len(a.notes.list)-1]; n.title != "Reconnect pg: "+c.why {
				t.Fatalf("last note %q", n.title)
			}
		})
	}
}

// Connections that ask while another asks wait their turn, the surface
// counting them; one asked twice is asked once.
func TestConnectFlowQueuesSecondConnection(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cfg := refused
	cfg.AskPassword = true
	first := addConn(a, cfg)
	cfg.ID, cfg.Name = "pg2", "pg2"
	second := addConn(a, cfg)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.Connect(first, nil)
	a.Connect(second, nil)
	testutil.WaitFor(t, tt, "both asked", func() bool { return len(a.surfaceFlows()) == 2 })
	front := a.frontFlow().conn
	next := map[bool]*connection.Conn{true: second, false: first}[front == first]
	a.askPassword(next, next.Config, false, true, nil)
	tt.Frame()
	if len(a.flows) != 2 || !tt.HasText("1 of 2") || !tt.HasText("Connecting to "+front.Config.Name) {
		t.Fatalf("flows %d, texts %q", len(a.flows), tt.Texts())
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if front.Status != connection.StatusFailed || a.frontFlow() == nil || a.frontFlow().conn != next || tt.HasText("1 of 2") ||
		!tt.HasText("Connecting to "+next.Config.Name) {
		t.Fatalf("after the first: %q", tt.Texts())
	}
}

// One asked about while it is asked, as by an editor that connects as it
// shows, is asked once; every waiter runs once, on connect.
func TestConnectFlowAsksOnce(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	pulled(a)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	var first, second int
	a.Connect(cn, func() { first++ })
	a.Connect(cn, func() { second++ })
	if len(a.flows) != 1 {
		t.Fatalf("asked %d times", len(a.flows))
	}
	a.answerFlow(asked(a, stepAgree))
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	tt.Frame()
	if first != 1 || second != 1 || a.frontFlow() != nil {
		t.Fatalf("waiters ran %d and %d; surface %v", first, second, a.frontFlow())
	}
}

// A connect that needs nothing never shows the surface, and neither does
// a failure a view shows itself.
func TestConnectFlowSilentWhenNothingAsked(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool {
		if a.frontFlow() != nil {
			t.Fatalf("the surface showed: %+v", a.frontFlow())
		}
		return cn.Status == connection.StatusConnected
	})
	bad := addConn(a, refused)
	a.ConnectInline(bad, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return bad.Status == connection.StatusFailed })
	tt.Frame()
	if len(a.flows) > 0 || a.frontAlert() != nil {
		t.Fatalf("an inline failure showed: %d, %v", len(a.flows), a.frontAlert())
	}
}

// An answer that comes after a disconnect or a cancel does nothing: no
// agreement kept, nothing opened, no event recorded.
func TestConnectFlowAnswerAfterDisconnectOrCancelIgnored(t *testing.T) {
	a := newTestApp(t)
	cfg := refused
	cfg.AskPassword = true
	cn := addConn(a, cfg)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	for _, end := range []struct {
		name string
		run  func()
		want connection.Status
	}{{"disconnect", func() { a.disconnect(cn) }, connection.StatusIdle}, {"cancel", func() { a.CancelConnect(cn) }, connection.StatusFailed}} {
		connects := countEvents(t, a, cn, audit.KindConnect)
		a.Connect(cn, nil)
		testutil.WaitFor(t, tt, "the password", func() bool { return asked(a, stepPassword) != nil })
		fl := asked(a, stepPassword)
		end.run()
		fl.password = "typed"
		a.answerFlow(fl)
		time.Sleep(100 * time.Millisecond)
		tt.Frame()
		// A cancel records its own connect event, saying it was cancelled.
		opened := countEvents(t, a, cn, audit.KindConnect) - connects
		if cn.Status != end.want || a.connecting[cn] != nil || opened > map[bool]int{true: 1, false: 0}[end.name == "cancel"] || len(a.flows) != 0 {
			t.Fatalf("after a %s, a password: status %v, connects %d, surface %d", end.name, cn.Status, opened, len(a.flows))
		}
	}

	other := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	pulled(a)
	a.Connect(other, nil)
	fl := asked(a, stepAgree)
	a.disconnect(other)
	a.answerFlow(fl)
	tt.Frame()
	if a.trusted(other) || other.Status != connection.StatusIdle || countEvents(t, a, other, audit.KindConfirm) != 0 {
		t.Fatalf("after a disconnect, an agreement: trusted %v, status %v", a.trusted(other), other.Status)
	}
}

// A failure the surface shows goes once a later attempt of its
// connection connects.
func TestFailureClearsWhenLaterAttemptConnects(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := filepath.Join(t.TempDir(), "no", "x.sqlite")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return failureShown(a) != nil })
	os.MkdirAll(filepath.Dir(file), 0o755)
	os.WriteFile(file, nil, 0o600)
	a.ConnectInline(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	tt.Frame()
	if a.frontFlow() != nil || tt.HasText("Could not connect to lite") {
		t.Fatalf("still says it failed: %q", tt.Texts())
	}
}

// A connect asked for inline that fails after the surface showed an
// earlier failure stays inline: noted, not raised.
func TestInlineFailureAfterShownFailureStaysInline(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, refused)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return failureShown(a) != nil })
	notes := len(a.notes.list)
	a.ConnectInline(cn, nil)
	if fl := a.flowOf(cn); fl != nil && a.connecting[cn] != nil && a.connecting[cn].progress != nil {
		t.Fatal("the new attempt took the shown failure's progress")
	}
	testutil.WaitFor(t, tt, "the failure again", func() bool { return cn.Status == connection.StatusFailed })
	tt.Frame()
	if len(a.flows) != 0 || len(a.notes.list) != notes+1 {
		t.Fatalf("surface %d, notes %d", len(a.flows), len(a.notes.list)-notes)
	}
}

// The audit log records a trusted, then asked, connect as before: the
// agreement, as a confirmation with its title and reasons, then the
// connect, without the password.
func TestConnectFlowAuditUnchanged(t *testing.T) {
	a := newTestApp(t)
	cfg := refused
	cfg.AskPassword = true
	cn := addConn(a, cfg)
	pulled(a)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.Connect(cn, nil)
	a.answerFlow(asked(a, stepAgree))
	testutil.WaitFor(t, tt, "the password", func() bool { return asked(a, stepPassword) != nil })
	submitPassword(a, "typed-secret")
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	var got []audit.Event
	for _, e := range auditEvents(t, a) {
		if e.ConnectionID == cn.Config.ID && e.Kind != audit.KindConfig {
			got = append(got, e)
		}
	}
	slices.Reverse(got)
	sent := cn.Config
	sent.Password = "typed-secret"
	want := []struct{ kind, detail string }{
		{audit.KindConfirm, "Connect to pg? — " + trust.SharedDestination(&cn.Config, cn.Project.Name)},
		{audit.KindConnect, connectionSummary(&sent)},
	}
	if len(got) != len(want) {
		t.Fatalf("events %+v", got)
	}
	for i, w := range want {
		if got[i].Kind != w.kind || got[i].Detail != w.detail {
			t.Errorf("event %d: %s %q, want %s %q", i, got[i].Kind, got[i].Detail, w.kind, w.detail)
		}
	}
	if got[1].Error == "" || strings.Contains(got[0].Detail+got[1].Detail+got[1].Error, "typed-secret") {
		t.Fatalf("the connect's error %q", got[1].Error)
	}
}

// A failure's main button follows its cause: Edit Connection when a
// setting is at fault, Retry when the next try may pass.
func TestConnectFlowFailurePrimaryButton(t *testing.T) {
	t.Parallel()
	retry := []db.ProblemKind{db.ProblemTimeout, db.ProblemRefused, db.ProblemTunnelClosed, db.ProblemUnknown}
	if (db.ProblemVersion + 1).Hint() != "" {
		t.Fatal("a kind after ProblemVersion: add it to this table")
	}
	for k := db.ProblemUnknown; k <= db.ProblemVersion; k++ {
		a := newTestApp(t)
		cn := addConn(a, refused)
		err := errors.New("it failed")
		cn.Fail(err)
		cn.ErrKind = k
		a.connectFailed(cn, true, time.Now())
		tt := testutil.NewTester(t, a.viewMain, 1200, 840)
		tt.Frame()
		main, other := "Edit Connection", "Retry"
		if slices.Contains(retry, k) {
			main, other = other, main
		}
		texts := tt.Texts()
		texts = texts[slices.Index(texts, "Also in the notifications")+1:]
		if retryFirst(k) != slices.Contains(retry, k) || slices.Index(texts, other) < 0 || slices.Index(texts, main) < slices.Index(texts, other) {
			t.Errorf("kind %d: main %q: %q", k, main, texts)
		}
	}
}

// A failure's text is redacted on the surface, in its Copy and in the
// notifications, as the alert redacted it.
func TestConnectFlowFailureRedacted(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, refused)
	err := errors.New("ERROR: near ALTER USER app WITH PASSWORD 'hunter2'")
	cn.Fail(err)
	a.connectFailed(cn, true, time.Now())
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	tt.Frame()
	fl := failureShown(a)
	if fl == nil || fl.report.Detail != redact.Secrets(cn.Err) || a.notes.list[len(a.notes.list)-1].detail != fl.report.Detail {
		t.Fatalf("report %+v", fl)
	}
	for _, s := range tt.Texts() {
		if strings.Contains(s, "hunter2") {
			t.Fatalf("shown: %q", s)
		}
	}
}

// Waiters registered before and during askTrust and askHostKey are preserved
// until the connection succeeds, fails permanently, or is cancelled.
func TestConnectFlowWaitersPreservedAcrossTrustAndHostKey(t *testing.T) {
	t.Parallel()
	t.Run("trust preserves multiple waiters", func(t *testing.T) {
		a := newTestApp(t)
		cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "w.sqlite", "")})
		pulled(a)
		tt := testutil.NewTester(t, a.viewMain, 1200, 840)
		var w1, w2 int
		a.Connect(cn, func() { w1++ })
		a.Connect(cn, func() { w2++ })
		if asked(a, stepAgree) == nil {
			t.Fatal("expected stepAgree")
		}
		a.answerFlow(asked(a, stepAgree))
		testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
		tt.Frame()
		if w1 != 1 || w2 != 1 {
			t.Fatalf("waiters ran w1=%d w2=%d, want 1 and 1", w1, w2)
		}
	})

	t.Run("host key preserves waiter until trust or cancel", func(t *testing.T) {
		a := newTestApp(t)
		cn, _ := sshBehind(t, a)
		tt := testutil.NewTester(t, a.viewMain, 1200, 840)
		ran := 0
		a.Connect(cn, func() { ran++ })
		testutil.WaitFor(t, tt, "host key prompt", func() bool { return asked(a, stepHostKey) != nil })
		if len(cn.Waiters) != 1 {
			t.Fatalf("host key prompt dropped waiters: len=%d, want 1", len(cn.Waiters))
		}
		// Point known_hosts at a directory so sshtunnel.Trust fails and clears waiters.
		a.appKnownHosts = t.TempDir()
		fl := asked(a, stepHostKey)
		a.answerFlow(fl)
		tt.Frame()
		if len(cn.Waiters) != 0 || ran != 0 {
			t.Fatalf("failed sshtunnel.Trust left waiters=%d ran=%d", len(cn.Waiters), ran)
		}
	})
}
