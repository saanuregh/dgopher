package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"

	"github.com/egoist/mygo/ui"
)

const leakyURL = "postgres://alice:s3cretpw@db.example.com/billing?sslmode=maybe"

// A URL pasted into Host that cannot be read does not stay there: the
// host goes back to what it was, the reason shows without the URL, and
// what Save writes holds no part of its password.
func TestBadURLInHostIsNotSaved(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.focus = fieldHost
	tt.Frame()
	f.cfg.Host = "" // the field emptied, then the paste
	tt.Frame()
	tt.Type(leakyURL)
	tt.Frame()
	if strings.Contains(f.cfg.Host, "s3cretpw") || f.hostURLErr == "" {
		t.Fatalf("host %q, reason %q", f.cfg.Host, f.hostURLErr)
	}
	f.env, f.envChosen = 2, true
	tt.Frame()
	a.saveConnForm(f, false)
	tt.Frame()
	for _, text := range tt.Texts() {
		if strings.Contains(text, "s3cretpw") {
			t.Fatalf("the screen shows the password: %q", text)
		}
	}
	data, _ := os.ReadFile(filepath.Join(a.projects[0].Dir, project.File))
	if strings.Contains(string(data), "s3cretpw") {
		t.Fatalf("%s holds the password: %s", project.File, data)
	}
	for _, cn := range a.conns {
		if strings.Contains(cn.Config.Name+cn.Config.ID+cn.Config.Host, "s3cretpw") {
			t.Fatalf("the connection holds the password: %+v", cn.Config)
		}
	}
	for _, ev := range auditEvents(t, a) {
		if strings.Contains(fmt.Sprint(ev), "s3cretpw") {
			t.Fatalf("the audit log holds the password: %+v", ev)
		}
	}
}

// A host that still holds a URL, as one typed by hand, is refused under
// Host with words that do not repeat it; nor do the header, the card or
// the name made from the host show it.
func TestHostHoldingURLRefusesSave(t *testing.T) {
	for _, host := range []string{"postgres://db.example.com", "alice:s3cretpw@db.example.com"} {
		a := newTestApp(t)
		tt, f := openSheet(t, a, 1200, 840, nil)
		f.cfg.Host, f.envChosen = host, true
		tt.Frame()
		if strings.Contains(f.config().Name, "db.example.com") {
			t.Errorf("%s: the derived name is %q", host, f.config().Name)
		}
		a.saveConnForm(f, false)
		tt.Frame()
		if f.errField != fieldHost || f.err != "Host holds a URL: paste it into the search box, or type the host's name." || len(a.conns) != 0 {
			t.Errorf("%s: refused %q about %d, %d saved", host, f.err, f.errField, len(a.conns))
		}
		for _, text := range tt.Texts() {
			if strings.Contains(text, "db.example.com") && text != host {
				t.Errorf("%s: shown as %q", host, text)
			}
		}
	}
}

// Typing a URL into Host by hand leaves it as typed: only a paste or
// Enter reads it.
func TestTypingURLInHostDoesNotGarble(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Host, f.focus = "", fieldHost
	tt.Frame()
	const typed = "postgres://db.example.com"
	for _, r := range typed {
		tt.Type(string(r))
		tt.Frame()
	}
	if f.cfg.Host != typed || f.engine != "PostgreSQL" || f.hostURLErr != "" {
		t.Fatalf("host %q, engine %q, reason %q", f.cfg.Host, f.engine, f.hostURLErr)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if f.cfg.Host != "db.example.com" {
		t.Fatalf("Enter did not read it: host %q", f.cfg.Host)
	}
}

// A failed first save after its project was made keeps saying why, with
// the project in the form's usual state.
func TestFirstSaveKeychainRefusalStaysShown(t *testing.T) {
	homeIn(t)
	st, err := store.Open(t.TempDir(), failingSecrets{storetest.MemorySecrets(), errors.New("the keychain is locked")})
	if err != nil {
		t.Fatal(err)
	}
	a := startApp(t, st)
	tt := ui.NewTester(a.view, 1200, 840)
	a.openConnForm(nil)
	tt.Frame()
	f := a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "local", "localhost", "pw"
	tt.Frame()
	a.saveConnForm(f, false)
	for range 4 {
		tt.Frame()
	}
	if f.err == "" || !testutil.HasTextContaining(tt, "the keychain is locked") || len(a.projects) != 1 || f.project != a.projects[0] || tt.HasText("Save in") {
		t.Fatalf("refused %q; %d projects; %q", f.err, len(a.projects), tt.Texts())
	}
}

// A change to the form while a test runs ends the test: what it says
// later is not drawn on the changed form. A Save and Connect's result is
// not drawn on a form changed since either; its connect goes on.
func TestLateTestResultDroppedAfterChange(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.port, f.envChosen = "c", "127.0.0.1", strconv.Itoa(listenAndHold(t)), true
	f.tls = tlsLabels[db.TLSDisable]
	tt.Frame()
	a.testConnection(f)
	tt.Frame()
	if !f.testing {
		t.Fatal("no test")
	}
	a.chooseEngine(f, "MySQL")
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

	a.chooseEngine(f, "PostgreSQL")
	f.port = strconv.Itoa(listenAndHold(t))
	tt.Frame()
	a.saveConnForm(f, true)
	tt.Frame()
	g := a.dialogSlots.connForm
	cn := a.conns[0]
	g.cfg.Name = "changed"
	tt.Frame()
	a.CancelConnect(cn)
	tt.Frame()
	tt.Frame()
	if g.runError() != nil || tt.HasText("Saved, but not connected") || cn.Status != connection.StatusFailed {
		t.Fatalf("the connect's failure drawn on the changed form: %v", g.runError())
	}
}

// With DNS SRV chosen the replica set still shows, to be seen and
// cleared.
func TestMongoSRVShowsReplicaSet(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	a.chooseEngine(f, "MongoDB")
	f.cfg.Host, f.cfg.Mongo.SRV, f.cfg.Mongo.ReplicaSet = "cluster0.ab1cd.mongodb.net", true, "atlas-x"
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "connection-sheet-mongodb-srv")
	host, _ := tt.Find("Host")
	rs, ok := tt.Find("Replica set")
	if !ok || abs(rs.Y-host.Y) > 2 {
		t.Fatalf("replica set at %v, host at %v", rs, host)
	}
	f.cfg.Mongo.ReplicaSet = ""
	if f.config().Mongo.ReplicaSet != "" {
		t.Fatal("cleared, still saved")
	}
}

// A Save in path ending in a separator names the same folder in its
// tooltip and on Save.
func TestSaveInTrailingSlash(t *testing.T) {
	a, tt, f := firstSheet(t)
	want := filepath.Join(os.Getenv("HOME"), "work", "billing")
	f.cfg.Name, f.cfg.Host, f.saveIn = "local", "localhost", want+string(filepath.Separator)
	tt.Frame()
	if got := f.saveInDir(); got != want {
		t.Fatalf("named %q", got)
	}
	a.saveConnForm(f, false)
	if len(a.projects) != 1 || a.projects[0].Dir != want {
		t.Fatalf("made %+v, err %q", a.projects, f.err)
	}
}

// The keychain account a secret's tooltip names is the one it is saved
// under.
func TestSecretTooltipNamesSavedAccount(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.envChosen = "", "db.example.com", true
	f.proxy, f.cfg.Proxy.Host, f.proxyPort, f.cfg.Proxy.Password = 1, "proxy", "1080", "pp"
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "u", Password: "sp"}
	f.initSSHChips()
	tt.Frame()
	proxyNote := a.optionalSecretNote(f, f.cfg.Proxy.Password, "proxy-password", "")
	sshNote := a.sshSecretNote(f)
	a.saveConnForm(f, false)
	if len(a.conns) != 1 {
		t.Fatalf("not saved: %q", f.err)
	}
	saved := &a.conns[0].Config
	for note, account := range map[string]string{proxyNote: trust.KeychainKey(saved, "proxy-password"), sshNote: trust.KeychainKey(saved, "ssh-password")} {
		if !strings.Contains(note, strconv.Quote(account)) {
			t.Errorf("the tooltip %q does not name %q", note, account)
		}
	}
}

// Save and Connect pressed twice saves once and connects once.
func TestSaveAndConnectTwiceSavesOnce(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.port, f.envChosen = "Billing", "127.0.0.1", strconv.Itoa(listenAndHold(t)), true
	f.tls = tlsLabels[db.TLSDisable]
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if err := tt.Click("Connecting…"); err == nil {
		tt.Frame()
	}
	if len(a.conns) != 1 || len(a.connecting) != 1 {
		t.Fatalf("%d connections, %d connects", len(a.conns), len(a.connecting))
	}
	n := 0
	for _, ev := range auditEvents(t, a) {
		if ev.Kind == audit.KindConfig {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d saves audited", n)
	}
	a.CancelConnect(a.conns[0])
}
