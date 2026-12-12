package app

import (
	"errors"
	"net"
	"path/filepath"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/netproxy"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"
	"dgopher/internal/testutil"
)

// closedPort is a port of 127.0.0.1 nothing listens on.
func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}

// A failed Save and Connect marks the hop its error came from, as the
// connection kept it: an SSH host refused at the tunnel, a proxy down at
// the proxy, a server refused behind a working tunnel at the server, not
// at the tunnel it last reached.
func TestSaveAndConnectFailurePlacesHopFromError(t *testing.T) {
	t.Parallel()
	s := sshtest.Start(t, "secret", nil)
	for _, c := range []struct {
		name, failed, passed string
		set                  func(*db.Config)
	}{
		{"ssh host refused", "SSH tunnel", "", func(cfg *db.Config) {
			cfg.SSH = db.SSHConfig{Enabled: true, Host: "127.0.0.1", Port: closedPort(t), User: "tester", Password: "secret"}
		}},
		{"proxy down", "SOCKS5 proxy", "", func(cfg *db.Config) {
			cfg.Proxy = db.ProxyConfig{Kind: netproxy.SOCKS5, Host: "127.0.0.1", Port: closedPort(t)}
		}},
		{"server refused behind ssh", "Server and sign in", "SSH tunnel", func(cfg *db.Config) {
			cfg.SSH = db.SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "tester", Password: "secret"}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := newTestApp(t)
			a.appKnownHosts = filepath.Join(t.TempDir(), "known_hosts")
			if err := sshtunnel.Trust(a.appKnownHosts, s.Addr, s.HostKey.PublicKey()); err != nil {
				t.Fatal(err)
			}
			cfg := refused
			cfg.Port = closedPort(t)
			c.set(&cfg)
			cn := addConn(a, cfg)
			tt, _ := openSheet(t, a, 1200, 840, cn)
			if err := tt.Click("Save and Connect"); err != nil {
				t.Fatal(err)
			}
			testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
			tt.Frame()
			if !hopShows(tt, c.failed, "failed") || c.passed != "" && !hopShows(tt, c.passed, "passed") {
				t.Fatalf("err %q: %q", cn.Err, tt.Texts())
			}
		})
	}
}

// Save and Connect's new SSH host key, declined, is said to be not
// trusted yet, from the key the connection kept.
func TestSaveAndConnectDeclinedHostKeyNotTrusted(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn, _ := sshBehind(t, a)
	tt, _ := openSheet(t, a, 1200, 840, cn)
	if err := tt.Click("Save and Connect"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the host key", func() bool { return a.dialogSlots.connForm != nil && a.sheetQuestion(a.dialogSlots.connForm) != nil })
	tt.Frame()
	if err := tt.Click("Stop"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	var hk *sshtunnel.HostKeyError
	if !untrustedKey(cn.Cause) || !errors.As(cn.Cause, &hk) || hk.Mismatch {
		t.Fatalf("kept %+v", cn.Cause)
	}
	if !tt.HasText(untrustedHint) || tt.HasText(db.ProblemSSHHostKey.Hint()) || !hopShows(tt, "SSH tunnel", "failed") {
		t.Fatalf("declined: %q", tt.Texts())
	}
}

// A new attempt forgets why the last one failed.
func TestNewAttemptClearsCause(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, refused)
	tt, _ := openSheet(t, a, 1200, 840, nil)
	a.ConnectInline(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	if cn.Cause == nil {
		t.Fatal("no cause kept")
	}
	a.ConnectInline(cn, nil)
	if cn.Status != connection.StatusConnecting || cn.Cause != nil {
		t.Fatalf("status %v, kept %+v", cn.Status, cn.Cause)
	}
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	a.disconnect(cn)
	if cn.Cause != nil {
		t.Fatalf("a disconnect kept %+v", cn.Cause)
	}
}
