package app

import (
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	"golang.org/x/crypto/ssh"
)

// What a server shows while connecting shows under its hop: Warpgate's
// approval link, which the main button opens, then an SSH server's
// question, whose answer the connect waits on.
func TestConnectSurfaceShowsServerPrompts(t *testing.T) {
	t.Parallel()
	a, tt := surfaceApp(t, false, 1200, 840)
	cfg := billing
	cfg.SSH, cfg.Host, cfg.Port, cfg.User = db.SSHConfig{}, "warpgate.example.com", 55432, "alice#billing-prod"
	cn := addConn(a, cfg)
	cn.Status = connection.StatusConnecting
	fl := a.flowFor(cn, stepConnecting)
	fl.stage, fl.started = db.StageServer, map[db.ConnectStage]time.Time{db.StageServer: time.Now()}
	ask := a.connectPrompter(cn)
	ctx := t.Context()
	go ask(ctx, db.ConnectPrompt{Stage: db.StageServer, Instruction: "WARNING: Warpgate authentication: please open the following URL in your browser:\n" +
		"DETAIL: https://warpgate.example.com/@warpgate#/login/6b1f\nHINT: Make sure you're seeing this security key: B 7 Q 2 K 9 X 4"})
	testutil.WaitFor(t, tt, "the approval", func() bool { return tt.HasText("Warpgate asks you to approve this connection") })
	settleSurface(tt)
	testutil.Snapshot(t, tt, "connect-approval")
	if !tt.HasText("https://warpgate.example.com/@warpgate#/login/6b1f") || !tt.HasText("B 7 Q 2 K 9 X 4") || !tt.HasText("Open Page") || !tt.HasText("Stop") {
		t.Fatalf("approval: %q", tt.Texts())
	}

	answered := make(chan []string, 1)
	go func() {
		got, err := ask(ctx, db.ConnectPrompt{Stage: db.StageSSH, Name: "Warpgate authentication",
			Instruction: "Please verify the SSH authentication request in your browser.\nhttps://warpgate.example.com/@warpgate#/login/9c2e",
			Questions:   []db.PromptQuestion{{Text: "Press Enter when done: ", Echo: true}}})
		if err != nil {
			got = []string{"error: " + err.Error()}
		}
		answered <- got
	}()
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Press Enter when done") })
	settleSurface(tt)
	testutil.Snapshot(t, tt, "connect-ssh-question")
	if err := tt.Click("Continue"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	select {
	case got := <-answered:
		if len(got) != 1 || got[0] != "" {
			t.Fatalf("answers %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer")
	}
	if fl := a.flowOf(cn); fl == nil || fl.step != stepConnecting || fl.prompt != nil {
		t.Fatalf("after Continue: %+v", fl)
	}
}

// A message once nothing shows the connect, as a new connection of an
// open pool asking for Warpgate's approval, is a notification with its
// link.
func TestServerPromptAfterConnectIsANotification(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	cn := addConn(a, billing)
	cn.Status = connection.StatusConnected
	ask := a.connectPrompter(cn)
	// A warning each new connection gets says nothing as a notification.
	ask(t.Context(), db.ConnectPrompt{Instruction: `WARNING: database "billing" has a collation version mismatch`})
	ask(t.Context(), db.ConnectPrompt{Instruction: "WARNING: Warpgate authentication: please open the following URL in your browser:\nDETAIL: https://warpgate.example.com/x"})
	testutil.WaitFor(t, tt, "the notification", func() bool {
		return tt.HasText("Billing: Warpgate asks you to approve this connection") && tt.HasText("Open Page")
	})
	if testutil.HasTextContaining(tt, "The server says") {
		t.Fatalf("a notification for the warning: %q", tt.Texts())
	}
}

// A connect shown again for a prompt shows it under the prompt's hop, a
// plain warning shows none; a message saying why the connect fails, as
// Teleport refusing a one-time code, stays on the failure, and a request
// to touch a security key does not, and goes with Edit Connection to the
// sheet.
func TestServerMessageStaysOnFailure(t *testing.T) {
	t.Parallel()
	a, tt := surfaceApp(t, false, 1200, 840)
	cn := addConn(a, billing)
	cn.Status = connection.StatusConnecting
	ask := a.connectPrompter(cn)
	ask(t.Context(), db.ConnectPrompt{Stage: db.StageServer, Instruction: `WARNING: database "billing" has a collation version mismatch`})
	ask(t.Context(), db.ConnectPrompt{Stage: db.StageServer, Name: "Touch your security key", Instruction: "Teleport asks for a touch."})
	testutil.WaitFor(t, tt, "the touch", func() bool { return tt.HasText("Touch your security key") })
	if fl := a.flowOf(cn); fl == nil || fl.stage != db.StageServer || fl.prompt.Name != "Touch your security key" {
		t.Fatalf("flow %+v", fl)
	}
	cn.Fail(errors.New("server closed the connection unexpectedly"))
	a.showFailure(cn, widgets.ErrorReport{Title: "Could not connect to Billing", Hint: "The server closed the connection."})
	tt.Frame()
	if fl := a.flowOf(cn); fl == nil || fl.reason != "" || fl.report.Hint != "The server closed the connection." {
		t.Fatalf("after the touch: %+v", fl)
	}

	cn.Status = connection.StatusConnecting
	a.dropFlow(a.flowOf(cn))
	ask(t.Context(), db.ConnectPrompt{Stage: db.StageServer, Name: "Teleport needs a security key or SSO", FailureReason: true,
		Instruction: "Per-session MFA takes a security key."})
	testutil.WaitFor(t, tt, "the reason", func() bool { return tt.HasText("Teleport needs a security key or SSO") })
	a.showFailure(cn, widgets.ErrorReport{Title: "Could not connect to Billing", Hint: "The server closed the connection."})
	tt.Frame()
	if !tt.HasText("Teleport needs a security key or SSO: Per-session MFA takes a security key.") {
		t.Fatalf("failure: %q", tt.Texts())
	}
	// Edit Connection opens the sheet with the reason on the failed hop.
	if err := tt.Click("Edit Connection"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the sheet's failure", func() bool {
		f := a.dialogSlots.connForm.Peek()
		return f != nil && f.testReason != "" && testutil.HasTextContaining(tt, "Teleport needs a security key or SSO: Per-session MFA")
	})
}

// A test through an SSH server that asks a keyboard-interactive question,
// as Warpgate's approval, asks it on the tunnel's hop of the route panel;
// Continue answers it and the test goes on, Stop drops it.
func TestTestAsksSSHQuestionInPanel(t *testing.T) {
	t.Parallel()
	answered := make(chan []string, 4)
	s := sshtest.StartKeyboardInteractive(t, func(challenge ssh.KeyboardInteractiveChallenge) error {
		got, err := challenge("Warpgate authentication", "Please verify the SSH authentication request in your browser.\nhttps://warpgate.example.com/x",
			[]string{"Press Enter when done: "}, []bool{true})
		answered <- got
		return err
	})
	a := newTestApp(t)
	a.appKnownHosts = filepath.Join(t.TempDir(), "known_hosts")
	if err := sshtunnel.Trust(a.appKnownHosts, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.cfg.User, f.port, f.envChosen = "Sessions", "127.0.0.1", "app", strconv.Itoa(listenAndHold(t)), true
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "alice:sessions"}
	f.sshPort = strconv.Itoa(s.Port)
	f.sync()
	tt.Frame()
	for _, stop := range []bool{false, true} {
		if err := tt.Click(map[bool]string{false: "Test Connection", true: "Test Again"}[stop]); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Press Enter when done") && tt.HasText("Continue") })
		if stop {
			f.stopTest()
			tt.Frame()
			if f.testPrompt != nil || tt.HasText("Press Enter when done") {
				t.Fatalf("after Stop: %q", tt.Texts())
			}
			break
		}
		if err := tt.Click("Continue"); err != nil {
			t.Fatal(err)
		}
		if got := <-answered; len(got) != 1 || got[0] != "" {
			t.Fatalf("answers %q", got)
		}
		tt.Frame()
		if f.testPrompt == nil || f.testPrompt.prompt != nil || !f.testing || tt.HasText("Press Enter when done") {
			t.Fatalf("after Continue: testing %v, %q", f.testing, tt.Texts())
		}
		f.stopTest()
		tt.Frame()
	}
}

// A second interactive ConnectPrompt supersedes the first and closes its reply
// channel; dropping or failing a flow also closes an active interactive reply.
func TestConnectPromptOverlappingClosesPrevious(t *testing.T) {
	t.Parallel()
	a, tt := surfaceApp(t, false, 1200, 840)
	cn := addConn(a, billing)
	cn.Status = connection.StatusConnecting
	fl := a.flowFor(cn, stepConnecting)
	fl.stage, fl.started = db.StageSSH, map[db.ConnectStage]time.Time{db.StageSSH: time.Now()}
	ask := a.connectPrompter(cn)
	ctx := t.Context()

	err1 := make(chan error, 1)
	go func() {
		_, err := ask(ctx, db.ConnectPrompt{
			Stage:     db.StageSSH,
			Name:      "First",
			Questions: []db.PromptQuestion{{Text: "Code 1: ", Echo: true}},
		})
		err1 <- err
	}()
	testutil.WaitFor(t, tt, "first prompt", func() bool { return tt.HasText("Code 1") })

	ans2 := make(chan []string, 1)
	err2 := make(chan error, 1)
	go func() {
		got, err := ask(ctx, db.ConnectPrompt{
			Stage:     db.StageSSH,
			Name:      "Second",
			Questions: []db.PromptQuestion{{Text: "Code 2: ", Echo: true}},
		})
		if err != nil {
			err2 <- err
			return
		}
		ans2 <- got
	}()
	testutil.WaitFor(t, tt, "second prompt", func() bool { return tt.HasText("Code 2") })

	select {
	case err := <-err1:
		if !errors.Is(err, errPromptCancelled) {
			t.Fatalf("first prompt error = %v, want errPromptCancelled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("superseded interactive prompt hung instead of closing reply channel")
	}

	// showFailure closes the active interactive prompt's reply channel.
	cn.Fail(errors.New("disconnected"))
	a.showFailure(cn, widgets.ErrorReport{Title: "Failed"})
	select {
	case err := <-err2:
		if !errors.Is(err, errPromptCancelled) {
			t.Fatalf("second prompt error after showFailure = %v, want errPromptCancelled", err)
		}
	case got := <-ans2:
		t.Fatalf("unexpected answer %q", got)
	case <-time.After(2 * time.Second):
		t.Fatal("showFailure did not close active prompt reply channel")
	}
}

func TestOpenLinkAllowsOnlyHTTPAndHTTPS(t *testing.T) {
	t.Parallel()
	a := newBareApp(t)
	var opened []string
	a.system.openURL = func(u string) { opened = append(opened, u) }

	allowed := []string{
		"http://example.com/login",
		"https://warpgate.example.com/@warpgate#/login/6b1f",
		"HTTP://LOCALHOST:8080/auth",
		"HTTPS://[::1]:8443/approve",
	}
	for _, u := range allowed {
		opened = nil
		a.openLink(u)
		if len(opened) != 1 || opened[0] != u {
			t.Errorf("openLink(%q) opened %q, want [%q]", u, opened, u)
		}
	}

	refused := []string{
		"",
		"mailto:ops@example.com",
		"MAILTO:ops@example.com",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"http://",
		"https://",
		"http:///path",
		"https://:443/path",
		"http:opaque",
		"https://example.com\\evil",
		"https://example.com/\nfoo",
		"example.com/no-scheme",
	}
	for _, u := range refused {
		opened = nil
		a.openLink(u)
		if len(opened) != 0 {
			t.Errorf("openLink(%q) opened %q, want refused", u, opened)
		}
	}
}
