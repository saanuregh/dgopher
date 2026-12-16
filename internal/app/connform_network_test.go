package app

import (
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The TLS row is one line in every mode at every width: the state, the
// certificate's icon and the choice side by side.
func TestTLSRowOneLine(t *testing.T) {
	t.Parallel()
	for _, size := range [][2]int{{1200, 840}, {900, 700}, {700, 700}} {
		for _, mode := range []db.TLSMode{db.TLSPrefer, db.TLSRequire, db.TLSVerifyFull} {
			a := newTestApp(t)
			tt, f := openSheet(t, a, size[0], size[1], nil)
			f.tls, f.focus = tlsLabels[mode], fieldTLS
			f.sync()
			f.bumpFocus()
			tt.Frame()
			tt.Advance(time.Second)
			state, _ := tt.Find(tlsState(mode))
			icon, ok := tt.AccessByRole(ui.RoleButton, "Add a client certificate")
			choice, _ := tt.AccessByRole(ui.RoleRadioGroup, "TLS")
			mid := func(r ui.Rect) float32 { return r.Y + r.H/2 }
			if !ok || abs(mid(state)-mid(icon.Bounds)) > 2 || abs(mid(icon.Bounds)-mid(choice.Bounds)) > 2 ||
				state.X+state.W > icon.Bounds.X || icon.Bounds.X+icon.Bounds.W > choice.Bounds.X {
				t.Errorf("%v %s: state %v, icon %v (%v), choice %v", size, mode, state, icon.Bounds, ok, choice.Bounds)
			}
		}
	}
}

// TLS says its state in every mode: Prefer and Require check no one.
func TestTLSStateAlwaysShown(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	for mode, want := range map[db.TLSMode]string{
		db.TLSDisable: "not encrypted", db.TLSPrefer: "if offered, not verified",
		db.TLSRequire: "not verified", db.TLSVerifyFull: "server checked",
	} {
		f.tls = tlsLabels[mode]
		f.sync()
		tt.Frame()
		if !tt.HasText(want) {
			t.Errorf("%s: no %q: %q", mode, want, tt.Texts())
		}
	}
}

// The network rows say only what changes: SSH's user@host once on, the
// proxy's host:port once chosen.
func TestNetworkRowsSayWhatChanges(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.focus = fieldTLS
	f.sync()
	f.bumpFocus()
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "polish-network-default")
	for _, gone := range []string{"Reach the server through an SSH server", "To the server, or to the SSH host"} {
		if tt.HasText(gone) {
			t.Errorf("still says %q", gone)
		}
	}
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "deploy"}
	f.proxy, f.cfg.Proxy.Host, f.proxyPort = 1, "proxy.example.com", "1080"
	f.focus = fieldProxyHost
	f.sync()
	f.bumpFocus()
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "polish-network-set")
	if !tt.HasText("deploy@bastion.example.com") || !tt.HasText("proxy.example.com:1080") {
		t.Fatalf("set: %q", tt.Texts())
	}
}
