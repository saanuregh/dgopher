package app

import (
	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
	"dgopher/internal/ui/query"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestConnectionFormSavesWithoutPassword(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "local", "127.0.0.1", "s3cret"
	f.saveConnForm(a, false)
	tt.Frame()
	if len(a.conns) != 1 || a.conns[0].Config.Password != "" {
		t.Fatalf("conns %+v", a.conns)
	}
	// The password went to the keychain, not to the file.
	raw, _ := os.ReadFile(filepath.Join(a.projects[0].Dir, project.File))
	if !strings.Contains(string(raw), `"name": "local"`) || strings.Contains(string(raw), "s3cret") {
		t.Fatalf("%s:\n%s", project.File, raw)
	}
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&a.conns[0].Config, "password")); pw != "s3cret" {
		t.Fatalf("keychain has %q", pw)
	}
}

// The key that presses a dialog's main button saves the connection and
// connects it, from any field of the form.
func TestConnectionFormSavesOnTheDialogKey(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.engine = db.SQLite.Label()
	f.cfg.Name, f.cfg.Database = "local", ":memory:"
	f.envChosen = true
	f.sync()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if len(a.conns) != 1 {
		t.Fatalf("%d connections; the form's error %q", len(a.conns), f.err)
	}
	testutil.WaitFor(t, tt, "the connection", func() bool { return a.conns[0].Status == connection.StatusConnected })
	if cf := a.dialogSlots.connForm.Peek(); cf != nil && cf.open.Peek() {
		t.Fatalf("the form stayed open after connecting; error %q", f.err)
	}
}

// With the question about discarding the form's changes over it, the
// dialog key is the question's: it saves nothing behind it.
func TestDialogKeyStaysWithThePromptOverTheConnectionForm(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.engine = db.SQLite.Label()
	f.sync()
	tt.Frame()
	f.cfg.Name, f.cfg.Database = "local", ":memory:"
	f.envChosen = true
	f.sync()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !tt.HasText("Discard your changes?") {
		t.Fatalf("Esc on a changed form asked nothing: %q", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if len(a.conns) != 0 {
		t.Errorf("the dialog key saved %d connections from behind the question", len(a.conns))
	}
}

// Saving a connection's name or environment keeps it connected; changing
// its host asks before closing tabs that would lose work.
func TestEditingAConnectionKeepsWork(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := writeSQL(t, "k.sqlite", "")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file, Env: db.Development})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	connectNow(t, a, tt, cn)
	q := query.New(a, cn, "", "q", "SELECT 1;")
	q.Path, q.Saved = file+".sql", ""
	q.DiskConflict = "changed on disk" // edits that cannot be saved
	a.AddTab(q)
	a.openConnForm(cn)
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Name = "renamed"
	f.env = 2
	f.saveConnForm(a, false)
	w := a.focusedWindow()
	if cn.Status != connection.StatusConnected || w.tabs().Len() != 1 || cn.Config.Env != db.Production {
		t.Fatalf("a rename disconnected: status %v, tabs %d", cn.Status, w.tabs().Len())
	}
	// Changing the file reconnects: the editor stays, its text with it,
	// so there is nothing to ask; with a transaction open, it asks first.
	other := writeSQL(t, "other.sqlite", "")
	a.openConnForm(cn)
	f = a.dialogSlots.connForm.Peek()
	f.cfg.Database = other
	f.saveConnForm(a, false)
	if a.closing.Peek() != nil || w.tabs().Len() != 1 || w.tabs().At(0) != q || cn.Config.Database != other {
		t.Fatalf("changing the file: closing %v, tabs %d, database %q", a.closing.Peek(), w.tabs().Len(), cn.Config.Database)
	}
	connectNow(t, a, tt, cn)
	q.Tx = db.TxOpen
	a.openConnForm(cn)
	f = a.dialogSlots.connForm.Peek()
	f.cfg.Database = file
	f.saveConnForm(a, false)
	if a.closing.Peek() == nil || cn.Config.Database != other {
		t.Fatalf("with a transaction open: closing %v, database %q", a.closing.Peek(), cn.Config.Database)
	}
	a.closing.Peek().onClose()
	if w.tabs().Len() != 1 || cn.Config.Database != file || q.Tx != db.TxNone {
		t.Fatalf("after agreeing: tabs %d, database %q, transaction %v", w.tabs().Len(), cn.Config.Database, q.Tx)
	}
}

// A refused save leaves nothing half done: no keychain entry, no trust.
func TestRefusedSaveChangesNothing(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	os.WriteFile(filepath.Join(p.Dir, project.File), []byte("{\"connections\": []}\n"), 0o644)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "x", "db", "s3cret"
	f.envChosen = true
	trusted := len(a.settings.TrustedShared)
	f.saveConnForm(a, false)
	if len(a.conns) != 0 || f.err == "" || len(a.settings.TrustedShared) != trusted {
		t.Fatalf("conns %d, err %q", len(a.conns), f.err)
	}
	cfg := f.config()
	cfg.ID = a.uniqueConnID(p, cfg.Name)
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&cfg, "password")); pw != "" {
		t.Fatal("the keychain kept a password for a connection that was not saved")
	}
}

func TestRemote(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		cfg  db.Config
		want bool
	}{
		{db.Config{Engine: db.Postgres, Host: "localhost:5432"}, false},
		{db.Config{Engine: db.Postgres, Host: "[::1]:5432"}, false},
		{db.Config{Engine: db.Postgres, Host: "/var/run/postgresql"}, false},
		{db.Config{Engine: db.Postgres, Host: "db.example.com"}, true},
		{db.Config{Engine: db.Postgres, Host: "localhost", SSH: db.SSHConfig{Enabled: true, Host: "bastion"}}, true},
		{db.Config{Engine: db.Redis, Host: "localhost", Redis: db.RedisConfig{Nodes: "127.0.0.1:7001, 10.0.0.2:7002"}}, true},
		{db.Config{Engine: db.SQLite, Database: "/tmp/x.db"}, false},
	} {
		if got := remote(&c.cfg); got != c.want {
			t.Errorf("%+v: remote %v", c.cfg, got)
		}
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
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.openConnForm(nil)
	tt.Frame()
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "local", "localhost", "pw"
	f.sync()
	tt.Frame()
	f.saveConnForm(a, false)
	for range 4 {
		tt.Frame()
	}
	if f.err == "" || !testutil.HasTextContaining(tt, "the keychain is locked") || len(a.projects) != 1 || f.project != a.projects[0] || tt.HasText("Save in") {
		t.Fatalf("refused %q; %d projects; %q", f.err, len(a.projects), tt.Texts())
	}
}

// Save and Connect pressed twice saves once and connects once.
func TestSaveAndConnectTwiceSavesOnce(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.port, f.envChosen = "Billing", "127.0.0.1", strconv.Itoa(listenAndHold(t)), true
	f.tls = tlsLabels[db.TLSDisable]
	f.sync()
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

// formWith opens a new connection form for PostgreSQL on localhost.
func formWith(t *testing.T, a *App) *connForm {
	t.Helper()
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	setFormEngine(f, db.Postgres)
	f.cfg.Name, f.cfg.Host, f.cfg.User = "pg", "localhost", "u"
	f.sync()
	return f
}

// A port that is not a number is refused on its field, which takes the
// focus, not saved as the default.
func TestConnFormRefusesBadPorts(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	for _, c := range []struct {
		name  string
		set   func(f *connForm)
		field formField
	}{
		{"port", func(f *connForm) { f.port = "5433x" }, fieldPort},
		{"SSH port", func(f *connForm) {
			f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "u"}
			f.sshPort = "22x"
		}, fieldSSHPort},
		{"proxy port", func(f *connForm) {
			f.proxy, f.cfg.Proxy.Host = 1, "proxy"
			f.proxyPort = "99999"
		}, fieldProxyPort},
	} {
		n := len(a.conns)
		f := formWith(t, a)
		c.set(f)
		f.optionsOpen = true
		f.saveConnForm(a, false)
		tt.Frame()
		if len(a.conns) != n || !strings.Contains(f.err, c.name) {
			t.Fatalf("%s: saved, or error %q", c.name, f.err)
		}
		if f.errField != c.field {
			t.Fatalf("%s: about field %d, want %d", c.name, f.errField, c.field)
		}
		if !strings.Contains(strings.Join(tt.Texts(), "\n"), "must be a number") {
			t.Fatalf("%s: the field shows no error: %q", c.name, tt.Texts())
		}
		f.open.Set(false)
		tt.Frame()
	}
}

// A save error about the SSH tunnel shows under its field, which takes
// the focus, and not over the buttons.
func TestConnFormSaveErrorShowsOnItsField(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	f := formWith(t, a)
	f.cfg.SSH = db.SSHConfig{Enabled: true, User: "u"}
	f.sync()
	tt.Frame()
	f.saveConnForm(a, false)
	if f.err == "" || f.errField != fieldSSHHost {
		t.Fatalf("error %q about field %d", f.err, f.errField)
	}
	tt.Frame()
	if !tt.HasText("The SSH host is required") || !f.errShown || !tt.Focused("SSH host") {
		t.Fatalf("not shown under the SSH host, focused %v: %q", tt.Focused("SSH host"), tt.Texts())
	}
}
