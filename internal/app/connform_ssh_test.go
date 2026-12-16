package app

import (
	"dgopher/internal/db"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// sshKeychainApp keeps a connection signing in to its SSH server with a
// key file, its passphrase and a password, all in the keychain.
func sshKeychainApp(t *testing.T) (*App, *lockedSecrets, db.Config) {
	t.Helper()
	sec := &lockedSecrets{Secrets: storetest.MemorySecrets()}
	st, err := store.Open(t.TempDir(), sec)
	if err != nil {
		t.Fatal(err)
	}
	a := startApp(t, st)
	dir := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(dir, 0o755)
	if _, err := a.addProject(dir); err != nil {
		t.Fatal(err)
	}
	cfg := db.Config{ID: "c", Name: "c", Engine: db.Postgres, Host: "db", Port: 5432, Env: db.Development, TLS: db.TLSPrefer,
		SSH: db.SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy", KeyPath: "~/.ssh/id", KeyPassphrase: "pp", Password: "sp"}}
	cn := addConn(a, cfg)
	a.saveSecrets(&cn.Config, true, nil)
	cn.Config = withoutSecrets(cn.Config)
	a.saveProject(cn.Project)
	return a, sec, cn.Config
}

// A way to sign in turned off on Save ends with its secret gone from the
// keychain, even one the keychain could not read as the sheet opened;
// the sheet opened again has it off.
func TestUntickedSSHWayDeletesUnreadSecret(t *testing.T) {
	t.Parallel()
	a, sec, saved := sshKeychainApp(t)
	cn := a.conns[0]
	sec.lock(errors.New("the keychain is locked"))
	a.openConnForm(cn)
	sec.lock(nil)
	f := a.dialogSlots.connForm.Peek()
	if !f.sshPassword || f.unread["ssh-password"] == nil {
		t.Fatalf("password chip %v, unread %v", f.sshPassword, f.unread)
	}
	f.sshPassword = false
	f.saveConnForm(a, false)
	if f.err != "" {
		t.Fatal(f.err)
	}
	if pw, _ := sec.stored(trust.KeychainKey(&saved, "ssh-password")); pw != "" {
		t.Fatalf("the unticked password is still kept: %q", pw)
	}
	a.openConnForm(cn)
	if a.dialogSlots.connForm.Peek().sshPassword {
		t.Fatal("opened again, the password is ticked")
	}
}

// Turning off Key file, which changes the SSH secrets' keychain keys,
// leaves nothing under the old keys: the passphrase goes, and the
// password moves to its new key.
func TestUntickedKeyFileDeletesOldSecrets(t *testing.T) {
	t.Parallel()
	a, sec, saved := sshKeychainApp(t)
	cn := a.conns[0]
	a.openConnForm(cn)
	f := a.dialogSlots.connForm.Peek()
	f.sshKey = false
	f.saveConnForm(a, false)
	if f.err != "" {
		t.Fatal(f.err)
	}
	for _, what := range []string{"ssh-passphrase", "ssh-password"} {
		if v, _ := sec.stored(trust.KeychainKey(&saved, what)); v != "" {
			t.Errorf("%s still under the old key: %q", what, v)
		}
	}
	if v, _ := sec.stored(trust.KeychainKey(&cn.Config, "ssh-password")); v != "sp" {
		t.Errorf("the password under its new key: %q", v)
	}
	if v, _ := sec.stored(trust.KeychainKey(&cn.Config, "ssh-passphrase")); v != "" {
		t.Errorf("a passphrase under the new key: %q", v)
	}
}

// With its secret from a command, a refused SSH sign-in points at the
// command, the field there is.
func TestSSHCommandRefusalPointsAtCommand(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.envChosen = "c", true
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "deploy", PasswordCommand: "op read x"}
	f.sshSource = sshSources[1]
	f.initSSHChips()
	f.sync()
	tt.Frame()
	failTest(f, errors.New("ssh: unable to authenticate"))
	tt.Frame()
	if err := tt.Click("Show Field"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.errField != fieldSSHSecret || !tt.Focused("SSH command") {
		t.Fatalf("pointed at %d: %q", f.errField, tt.Texts())
	}
}

// The SSH secrets' note names only the accounts Save will keep: not one
// under a way turned off.
func TestSSHNoteListsOnlySavedSecrets(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	_, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name = "c"
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "deploy", KeyPath: "~/.ssh/id", KeyPassphrase: "pp", Password: "sp"}
	f.initSSHChips()
	f.sshPassword = false
	note := f.sshSecretNote(a)
	if strings.Contains(note, "ssh-password") || !strings.Contains(note, "ssh-passphrase") {
		t.Fatalf("note %q", note)
	}
}

// In the sheet's test agreement too, a hop listing its facts does not
// say its own line beside them.
func TestSheetAgreementHopHasNoDuplicateLine(t *testing.T) {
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
	settleSurface(tt)
	q := f.question
	if q == nil || q.step != stepAgree {
		t.Fatalf("not asked: %q", tt.Texts())
	}
	route := shownRoute(f, ptr(f.config()))
	rows, _ := agreementRows(route, q)
	checked := 0
	for i, h := range route {
		if len(rows[i]) == 0 {
			continue
		}
		checked++
		for _, s := range tt.Texts() {
			if s == h.detail {
				t.Errorf("%s says %q beside its facts", h.title, h.detail)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no hop lists facts")
	}
}

// sshSheet opens the sheet of a new connection with its SSH tunnel on.
func sshSheet(t *testing.T) (*App, *ui.Tester, *connForm) {
	t.Helper()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.envChosen = "c", true
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "deploy"}
	f.focus = fieldSSHHost
	f.sync()
	f.bumpFocus()
	tt.Frame()
	tt.Advance(time.Second)
	return a, tt, f
}

// clickChip clicks the way to sign in named name.
func clickChip(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	box, ok := tt.AccessByRole(ui.RoleCheckBox, name)
	if !ok {
		t.Fatalf("no chip %q: %q", name, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: box.Bounds.X + box.Bounds.W/2, Y: box.Bounds.Y + box.Bounds.H/2})
}

// Sign in with is three chips and Jump hosts: each shows only its own
// fields, and the chips are check boxes.
func TestSSHSignInChips(t *testing.T) {
	t.Parallel()
	_, tt, f := sshSheet(t)
	for _, name := range []string{"SSH agent", "Key file", "Password", "Jump hosts…"} {
		if box, ok := tt.AccessByRole(ui.RoleCheckBox, name); !ok || box.Checked {
			t.Fatalf("%s: %v %+v: %q", name, ok, box, tt.Texts())
		}
	}
	if shown(tt, "Choose a Private Key") || shown(tt, "Passphrase") || shown(tt, "SSH password") || shown(tt, "Jump hosts") {
		t.Fatalf("fields with no chip on: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "polish-ssh-none")
	for chip, fields := range map[string][]string{
		"SSH agent":   nil,
		"Key file":    {"Choose a Private Key", "Passphrase"},
		"Password":    {"SSH password"},
		"Jump hosts…": {"Jump hosts"},
	} {
		clickChip(t, tt, chip)
		tt.Frame()
		for _, l := range fields {
			if !shown(tt, l) {
				t.Errorf("%s on: no %s: %q", chip, l, tt.Texts())
			}
		}
	}
	if !f.cfg.SSH.UseAgent || !f.sshKey || !f.sshPassword || !f.sshJump {
		t.Fatalf("chips: agent %v key %v password %v jump %v", f.cfg.SSH.UseAgent, f.sshKey, f.sshPassword, f.sshJump)
	}
	f.sshPassword, f.sshJump = false, false
	f.cfg.SSH.KeyPath, f.cfg.SSH.KeyPassphrase = "~/.ssh/id_ed25519", "pp"
	f.focus = fieldSSHKey
	f.sync()
	f.bumpFocus()
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "polish-ssh-key")
	f.sshKey = false
	f.focus = fieldSSHUser
	f.sync()
	f.bumpFocus()
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "polish-ssh-agent")
}

// A saved connection's SSH sign-in, opened and saved untouched, saves
// what it saved before, whatever ways it signs in with.
func TestSSHSignInSavesWhatIsShown(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		ssh  db.SSHConfig
	}{
		{"nothing", db.SSHConfig{}},
		{"agent", db.SSHConfig{UseAgent: true}},
		{"key", db.SSHConfig{KeyPath: "~/.ssh/id"}},
		{"key and passphrase", db.SSHConfig{KeyPath: "~/.ssh/id", KeyPassphrase: "pp"}},
		{"password", db.SSHConfig{Password: "sp"}},
		{"key and password", db.SSHConfig{KeyPath: "~/.ssh/id", Password: "sp", UseAgent: true}},
		{"jump", db.SSHConfig{UseAgent: true, Jump: "jump.example.com"}},
		{"passphrase without key", db.SSHConfig{KeyPassphrase: "pp"}},
		{"command with key", db.SSHConfig{KeyPath: "~/.ssh/id", PasswordCommand: "op read x"}},
		{"command for the password", db.SSHConfig{PasswordCommand: "op read x"}},
	} {
		a := newTestApp(t)
		ssh := c.ssh
		ssh.Enabled, ssh.Host, ssh.User, ssh.Port = true, "bastion", "deploy", 22
		cfg := db.Config{ID: "c", Name: "c", Engine: db.Postgres, Host: "db", Port: 5432, Env: db.Development, TLS: db.TLSPrefer, SSH: ssh}
		cn := addConn(a, cfg)
		a.saveSecrets(&cn.Config, true, nil)
		cn.Config.SSH.Password, cn.Config.SSH.KeyPassphrase = "", ""
		a.openConnForm(cn)
		if got := a.dialogSlots.connForm.Peek().config().SSH; got != ssh {
			t.Errorf("%s: config gives %+v, want %+v", c.name, got, ssh)
		}
	}
}

// A chip off clears its ways' values on Save; while the sheet is open,
// turning it on again brings back what was typed.
func TestSSHChipOffClearsOnSave(t *testing.T) {
	t.Parallel()
	a, tt, f := sshSheet(t)
	f.sshKey, f.sshPassword, f.sshJump = true, true, true
	f.cfg.SSH.KeyPath, f.cfg.SSH.KeyPassphrase, f.cfg.SSH.Password, f.cfg.SSH.Jump = "~/.ssh/id", "pp", "sp", "jump"
	f.sync()
	tt.Frame()
	f.sshKey, f.sshPassword, f.sshJump = false, false, false
	f.sync()
	tt.Frame()
	if s := f.config().SSH; s.KeyPath != "" || s.KeyPassphrase != "" || s.Password != "" || s.Jump != "" {
		t.Fatalf("hidden values kept: %+v", s)
	}
	f.saveConnForm(a, false)
	if len(a.conns) != 1 || a.conns[0].Config.SSH.KeyPath != "" || a.conns[0].Config.SSH.Jump != "" {
		t.Fatalf("saved %+v", a.conns)
	}
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&a.conns[0].Config, "ssh-password")); pw != "" {
		t.Fatalf("a hidden SSH password was kept: %q", pw)
	}
}

// Turned off and on again while the sheet is open, a chip keeps what was
// typed under it.
func TestSSHChipKeepsTypedWhileOpen(t *testing.T) {
	t.Parallel()
	_, tt, f := sshSheet(t)
	clickChip(t, tt, "Key file")
	tt.Frame()
	f.cfg.SSH.KeyPath = "~/.ssh/id"
	f.sync()
	tt.Frame()
	clickChip(t, tt, "Key file")
	tt.Frame()
	clickChip(t, tt, "Key file")
	tt.Frame()
	if f.config().SSH.KeyPath != "~/.ssh/id" || !shown(tt, "Choose a Private Key") {
		t.Fatalf("key %q", f.config().SSH.KeyPath)
	}
}

// A secret the keychain could not read keeps its chip on, with the
// warning under its field.
func TestSSHUnreadSecretKeepsChipOn(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cfg := db.Config{ID: "c", Name: "c", Engine: db.Postgres, Host: "db", Env: db.Development,
		SSH: db.SSHConfig{Enabled: true, Host: "bastion", User: "deploy"}}
	cn := addConn(a, cfg)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.openConnForm(cn)
	f := a.dialogSlots.connForm.Peek()
	f.unread = map[string]error{"ssh-password": errors.New("the keychain is locked"), "ssh-passphrase": errors.New("the keychain is locked")}
	f.initSSHChips()
	f.focus = fieldSSHHost
	f.sync()
	f.bumpFocus()
	tt.Frame()
	if !f.sshPassword || !f.sshKey || !testutil.HasTextContaining(tt, "Couldn't read the saved SSH password") || !testutil.HasTextContaining(tt, "Couldn't read the saved key passphrase") {
		t.Fatalf("chips key %v password %v: %q", f.sshKey, f.sshPassword, tt.Texts())
	}
}

// A command printing a key's passphrase leaves no SSH password to give:
// the Password chip is unavailable while Key file is on.
func TestSSHCommandWithKeyDisablesPassword(t *testing.T) {
	t.Parallel()
	_, tt, f := sshSheet(t)
	f.sshSource, f.sshKey = sshSources[1], true
	f.cfg.SSH.KeyPath, f.cfg.SSH.PasswordCommand = "~/.ssh/id", `op read "op://Vault/Bastion/passphrase"`
	f.focus = fieldSSHSecret
	f.sync()
	f.bumpFocus()
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "polish-ssh-command")
	box, _ := tt.AccessByRole(ui.RoleCheckBox, "Password")
	if !box.Disabled || !strings.Contains(box.Description, "prints the key's passphrase") || !tt.HasText("Command that prints the passphrase") {
		t.Fatalf("password chip %+v: %q", box, tt.Texts())
	}
	f.sshKey = false
	f.sshPassword = true
	f.sync()
	tt.Frame()
	if box, _ := tt.AccessByRole(ui.RoleCheckBox, "Password"); box.Disabled || !tt.HasText("Command that prints the password") {
		t.Fatalf("without a key: %+v: %q", box, tt.Texts())
	}
}

// A hop of the agreement that lists its facts does not also say its own
// line: each fact once. The facts themselves are as before.
func TestAgreementHopHasNoDuplicateLine(t *testing.T) {
	t.Parallel()
	a, tt := surfaceApp(t, false, 1200, 840)
	cfg := billing
	cfg.Proxy = db.ProxyConfig{Kind: "socks5", Host: "proxy.example.com", Port: 1080, User: "me"}
	cfg.SSH.Jump = "jump.example.com"
	cn := addConn(a, cfg)
	pulled(a)
	cn.Config.SSH.Host = "bastion-2.example.com"
	a.Connect(cn, nil)
	settleSurface(tt)
	fl := asked(a, stepAgree)
	if fl == nil {
		t.Fatal("not asked")
	}
	testutil.Snapshot(t, tt, "polish-trust")
	rows, _ := agreementRows(formRoute(cn.Config), fl)
	for i, h := range formRoute(cn.Config) {
		if len(rows[i]) == 0 {
			continue
		}
		for _, s := range tt.Texts() {
			if s == h.detail {
				t.Errorf("%s says %q beside its facts", h.title, h.detail)
			}
		}
	}
	for _, d := range fl.details {
		if !tt.HasText(d.Value) {
			t.Errorf("row %s: %q not shown", d.Label, d.Value)
		}
	}
}
