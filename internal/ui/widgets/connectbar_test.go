package widgets_test

import (
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// The bar has the button that goes on, the toolbar's: Connect, Retry after
// a failure, Cancel once connecting lasts; and says what its connection is
// at, with why it failed.
func TestConnectBar(t *testing.T) {
	cn := &connection.Conn{Config: db.Config{Name: "prod"}, Status: connection.StatusIdle}
	state := ui.NewSignal(widgets.ConnectState{})
	ver := ui.NewSignal(0)
	bump := func() { ver.Set(ver.Peek() + 1) }
	var now func() time.Time
	connects, cancels := 0, 0
	tt := testutil.NewTester(t, func() {
		c := ui.Current()
		now = c.Now
		widgets.ConnectBar(cn, func() widgets.ConnectState {
			ver.Get()
			return state.Get()
		}, func(a widgets.ConnectAction) {
			switch a {
			case widgets.ConnectAsked:
				connects++
			case widgets.CancelAsked:
				cancels++
			}
		})
	}, 600, 80)
	tt.Frame()
	if !tt.HasText("Not connected.") {
		t.Fatalf("idle: %q", tt.Texts())
	}
	testutil.Settled(t, tt, "Connect") // it fades in
	if err := tt.Click("Connect"); err != nil {
		t.Fatal(err)
	}
	if connects != 1 || cancels != 0 {
		t.Fatalf("Connect: %d connects, %d cancels", connects, cancels)
	}

	cn.Status, cn.Err = connection.StatusFailed, "password authentication failed"
	state.Set(widgets.ConnectState{Default: true})
	bump()
	tt.Frame()
	if !tt.HasText("Not connected: password authentication failed") || !tt.HasText("Retry") || !tt.HasText(widgets.KeyLabel("↵")) {
		t.Fatalf("failed: %q", tt.Texts())
	}

	cn.Status = connection.StatusConnecting
	state.Set(widgets.ConnectState{Connecting: true, Cancellable: true, Since: now(), Default: true})
	bump()
	tt.Frame()
	if !tt.HasText("Connecting to prod…") || tt.HasText("Cancel") {
		t.Fatalf("connecting at once: %q", tt.Texts())
	}
	tt.Advance(time.Second)
	testutil.Settled(t, tt, "Cancel")
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	if cancels != 1 || connects != 1 {
		t.Fatalf("Cancel: %d connects, %d cancels", connects, cancels)
	}
}

// Offline, a network engine's bar says so, Connect still there; a file's
// does not.
func TestConnectBarShowsOffline(t *testing.T) {
	cn := &connection.Conn{Config: db.Config{Name: "prod", Engine: db.Postgres}, Status: connection.StatusIdle}
	ver := ui.NewSignal(0)
	tt := testutil.NewTester(t, func() {
		widgets.ConnectBar(cn, func() widgets.ConnectState {
			ver.Get()
			return widgets.ConnectState{Offline: true}
		}, nil)
	}, 600, 80)
	tt.Frame()
	if !tt.HasText("Offline: Connect works again once the computer is online.") {
		t.Fatalf("offline: %q", tt.Texts())
	}
	testutil.Settled(t, tt, "Connect")

	cn.Config.Engine = db.SQLite
	ver.Set(1)
	tt.Frame()
	if !tt.HasText("Not connected.") {
		t.Fatalf("a file offline: %q", tt.Texts())
	}
}

// The toolbar's button changes in place as the connection does, never its
// width: Connect, still Connect while connecting, Cancel once that lasts,
// Disconnect once connected, Retry after a failure beside a warning named
// with why.
func TestConnectStatus(t *testing.T) {
	cn := &connection.Conn{Config: db.Config{Name: "prod", Engine: db.Postgres}, Status: connection.StatusIdle}
	state := ui.NewSignal(widgets.ConnectState{})
	ver := ui.NewSignal(0)
	bump := func() { ver.Set(ver.Peek() + 1) }
	var now func() time.Time
	var asked []widgets.ConnectAction
	// In a row, as a toolbar's, where it takes its own width.
	tt := testutil.NewTester(t, func() {
		c := ui.Current()
		now = c.Now
		ui.Row().Children(func() {
			widgets.ConnectStatus(cn, func() widgets.ConnectState {
				ver.Get()
				return state.Get()
			}, func(a widgets.ConnectAction) {
				if a != widgets.NoConnectAction {
					asked = append(asked, a)
				}
			})
		})
	}, 600, 40)
	// As wide as a toolbar button showing its widest label.
	widest := testutil.NewTester(t, func() {
		ui.Row().Children(func() { widgets.ToolButton(widgets.IconUnplug, "Disconnect", "") })
	}, 600, 40)
	widest.Frame()
	r, _ := widest.Find("Disconnect")
	width := r.W
	wide := func(label string) {
		t.Helper()
		if r, ok := tt.Find(label); !ok || r.W != width {
			t.Errorf("%s is %v wide (%v), want %v", label, r.W, ok, width)
		}
	}
	click := func(label string, want widgets.ConnectAction) {
		t.Helper()
		wide(label)
		asked = nil
		if err := tt.Click(label); err != nil || len(asked) != 1 || asked[0] != want {
			t.Fatalf("%s: %v, asked %v", label, err, asked)
		}
	}
	tt.Frame()
	click("Connect", widgets.ConnectAsked)

	cn.Status, cn.Err = connection.StatusFailed, "password authentication failed\nmore detail"
	bump()
	tt.Frame()
	if _, ok := tt.Find("Connection failed: password authentication failed"); !ok {
		t.Fatalf("failed: %q", tt.Texts())
	}
	click("Retry", widgets.ConnectAsked)

	cn.Status = connection.StatusConnecting
	state.Set(widgets.ConnectState{Connecting: true, Cancellable: true, Since: now()})
	bump()
	tt.Frame()
	wide("Connect")
	asked = nil
	if err := tt.Click("Connect"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Connect") || tt.HasText("Cancel") || len(asked) != 0 {
		t.Fatalf("connecting at once: asked %v, %q", asked, tt.Texts())
	}
	tt.Advance(time.Second)
	testutil.Settled(t, tt, "Cancel")
	click("Cancel", widgets.CancelAsked)

	cn.Status = connection.StatusConnected
	state.Set(widgets.ConnectState{})
	bump()
	testutil.Settled(t, tt, "Disconnect")
	click("Disconnect", widgets.DisconnectAsked)
}

// A failed connection's bar says the hint of its kind of failure and
// offers Details beside Retry, which the bar reports for its caller to
// show the whole error.
func TestConnectBarDetails(t *testing.T) {
	cn := &connection.Conn{Config: db.Config{Name: "prod", Engine: db.Postgres}, Status: connection.StatusFailed,
		Err: "dial tcp 127.0.0.1:1: connect: connection refused", ErrKind: db.ProblemRefused}
	ver := ui.NewSignal(0)
	var asked []widgets.ConnectAction
	tt := testutil.NewTester(t, func() {
		widgets.ConnectBar(cn, func() widgets.ConnectState {
			ver.Get()
			return widgets.ConnectState{}
		}, func(a widgets.ConnectAction) {
			if a != widgets.NoConnectAction {
				asked = append(asked, a)
			}
		})
	}, 900, 80)
	tt.Frame()
	if !tt.HasText("Not connected: "+db.ProblemRefused.Hint()) || !tt.HasText("Retry") {
		t.Fatalf("failed: %q", tt.Texts())
	}
	testutil.Settled(t, tt, "Details")
	if err := tt.Click("Details"); err != nil || len(asked) != 1 || asked[0] != widgets.ConnectDetails {
		t.Fatalf("Details: %v, asked %v", err, asked)
	}

	cn.Status = connection.StatusIdle
	ver.Set(1)
	tt.Frame()
	if tt.HasText("Details") {
		t.Fatalf("idle offers Details: %q", tt.Texts())
	}
}
