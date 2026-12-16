package app

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// quackSheet is the new-connection sheet set to a DuckDB server.
func quackSheet(t *testing.T) (*App, *ui.Tester, *connForm) {
	t.Helper()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 900, nil)
	f.chooseEngine(db.Quack.Label())
	f.focus = fieldTLS // scrolls the Network section into view
	f.sync()
	f.bumpFocus()
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	return a, tt, f
}

// A DuckDB server signs in with a token alone; its TLS is off, verified
// or pinned, follows the host until chosen, as DuckDB's default does, and
// says at once that Verify cannot work through an SSH tunnel; it has no
// keep-alive of the app's.
func TestQuackForm(t *testing.T) {
	t.Parallel()
	_, tt, f := quackSheet(t)
	if !tt.HasText("Token") || tt.HasText("User") || tt.HasText("Prefer") || !tt.HasText("Pin") {
		t.Fatalf("the sign-in or TLS choices: %q", tt.Texts())
	}
	f.cfg.Host = "localhost"
	f.sync()
	tt.Frame()
	if !tt.HasText("not encrypted") {
		t.Errorf("localhost is not plain by default: %q", tt.Texts())
	}
	f.cfg.Host = "analytics.internal"
	f.sync()
	tt.Frame()
	if !tt.HasText("server checked") || f.config().TLS != db.TLSVerifyFull {
		t.Errorf("a remote host is not verified by default: %q", tt.Texts())
	}
	f.cfg.SSH.Enabled, f.cfg.SSH.Host, f.cfg.SSH.User = true, "bastion", "ops"
	f.sync()
	tt.Frame()
	if !testutil.HasTextContaining(tt, "host name can't be checked. Choose Pin.") {
		t.Errorf("Verify through SSH says nothing: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "quack-form-verify-ssh")

	if err := tt.Click("Pin"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Certificate fingerprint (SHA-256)") || !tt.HasText("certificate pinned") || testutil.HasTextContaining(tt, "Choose Pin") {
		t.Fatalf("Pin: %q", tt.Texts())
	}
	want := strings.Repeat("ab", 32)
	f.cfg.TLSFingerprint = strings.Repeat("AB:", 31) + "AB"
	f.sync()
	tt.Frame()
	if cfg := f.config(); cfg.TLSFingerprint != want || cfg.TLS != db.TLSVerifyFull || cfg.Validate() != nil {
		t.Fatalf("pinned config: %q %q %v", cfg.TLSFingerprint, cfg.TLS, cfg.Validate())
	}
	if !tt.HasText(groupHex(want)) {
		t.Errorf("the pin is not shown grouped: %q", tt.Texts())
	}
	if err := tt.Click("Off"); err != nil {
		t.Fatal(err)
	}
	if cfg := f.config(); cfg.TLSFingerprint != "" || cfg.TLS != db.TLSDisable {
		t.Fatalf("off keeps the pin: %+v", cfg)
	}

	f.keepAliveText = "30"
	if f.config().KeepAlive != 0 {
		t.Error("a keep-alive was kept for a DuckDB server")
	}
	clickOptions(t, tt)
	if tt.HasText("Keep-alive") {
		t.Errorf("Keep-alive is offered: %q", tt.Texts())
	}
}

// Read from server shows the certificate the server presents, to compare,
// and Use This Fingerprint pins it; it waits for a host.
func TestQuackReadFromServer(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	sum := sha256.Sum256(srv.Certificate().Raw)
	want := hex.EncodeToString(sum[:])

	a, tt, f := quackSheet(t)
	f.cfg.Host = ""
	f.sync()
	if err := tt.Click("Pin"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Enter the server's host first.") {
		t.Fatalf("no host, no read: %q", tt.Texts())
	}
	f.cfg.Host, f.port = "127.0.0.1", strconv.Itoa(port)
	f.sync()
	tt.Frame()
	if err := tt.Click("Read from server"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the certificate", func() bool { return tt.HasText(groupHex(want)) })
	if !tt.HasText("127.0.0.1:"+strconv.Itoa(port)+" presented this certificate") || !tt.HasText("Read directly. Compare it with the one from the server's administrator:") {
		t.Fatalf("the question: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "quack-form-read-from-server")
	if err := tt.Click("Use This Fingerprint"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.config().TLSFingerprint != want || tt.HasText("Use This Fingerprint") {
		t.Fatalf("not pinned: %q", f.config().TLSFingerprint)
	}

	// A read of another server is dropped as the host changes.
	if err := tt.Click("Read from server"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the certificate again", func() bool { return tt.HasText("Use This Fingerprint") })
	f.port = "1"
	f.sync()
	tt.Frame()
	tt.Frame()
	if tt.HasText("Use This Fingerprint") {
		t.Fatal("the certificate read stays for another server")
	}

	// Pin without a fingerprint is refused, not saved as Verify.
	f.cfg.TLSFingerprint = ""
	cfg := f.config()
	if err := f.checkConnForm(a, &cfg); fieldOf(err) != fieldFingerprint {
		t.Fatalf("an empty pin: %v (field %v)", err, fieldOf(err))
	}
}

// A DuckDB server saved without a TLS mode, as a hand-written project
// file has it, connects as DuckDB decides by its host: editing it keeps
// that, rather than saving TLS off.
func TestQuackEditKeepsUnsetTLS(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "dq", Name: "analytics", Engine: db.Quack, Host: "analytics.internal", Env: db.Development})
	tt, f := openSheet(t, a, 1200, 900, cn)
	tt.Frame()
	if got := f.config().TLS; got != db.TLSVerifyFull {
		t.Fatalf("editing saves TLS %q, want verified as it connects", got)
	}
}
