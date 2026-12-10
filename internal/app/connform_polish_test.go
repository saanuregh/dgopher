package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"

	"github.com/egoist/mygo/ui"
)

// sshSheet opens the sheet of a new connection with its SSH tunnel on.
func sshSheet(t *testing.T) (*App, *ui.Tester, *connForm) {
	t.Helper()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.envChosen = "c", true
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "deploy"}
	f.focus = fieldSSHHost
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
	tt.ClickAt(box.Bounds.X+box.Bounds.W/2, box.Bounds.Y+box.Bounds.H/2)
}

// shown reports whether a field labelled label is on screen.
func shown(tt *ui.Tester, label string) bool {
	_, ok := tt.Find(label)
	return ok
}

// Sign in with is three chips and Jump hosts: each shows only its own
// fields, and the chips are check boxes.
func TestSSHSignInChips(t *testing.T) {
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
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "polish-ssh-key")
	f.sshKey = false
	f.focus = fieldSSHUser
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "polish-ssh-agent")
}

// A saved connection's SSH sign-in, opened and saved untouched, saves
// what it saved before, whatever ways it signs in with.
func TestSSHSignInSavesWhatIsShown(t *testing.T) {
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
		if got := a.dialogSlots.connForm.config().SSH; got != ssh {
			t.Errorf("%s: config gives %+v, want %+v", c.name, got, ssh)
		}
	}
}

// A chip off clears its ways' values on Save; while the sheet is open,
// turning it on again brings back what was typed.
func TestSSHChipOffClearsOnSave(t *testing.T) {
	a, tt, f := sshSheet(t)
	f.sshKey, f.sshPassword, f.sshJump = true, true, true
	f.cfg.SSH.KeyPath, f.cfg.SSH.KeyPassphrase, f.cfg.SSH.Password, f.cfg.SSH.Jump = "~/.ssh/id", "pp", "sp", "jump"
	tt.Frame()
	f.sshKey, f.sshPassword, f.sshJump = false, false, false
	tt.Frame()
	if s := f.config().SSH; s.KeyPath != "" || s.KeyPassphrase != "" || s.Password != "" || s.Jump != "" {
		t.Fatalf("hidden values kept: %+v", s)
	}
	a.saveConnForm(f, false)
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
	_, tt, f := sshSheet(t)
	clickChip(t, tt, "Key file")
	tt.Frame()
	f.cfg.SSH.KeyPath = "~/.ssh/id"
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
	a := newTestApp(t)
	cfg := db.Config{ID: "c", Name: "c", Engine: db.Postgres, Host: "db", Env: db.Development,
		SSH: db.SSHConfig{Enabled: true, Host: "bastion", User: "deploy"}}
	cn := addConn(a, cfg)
	tt := ui.NewTester(a.view, 1200, 840)
	a.openConnForm(cn)
	f := a.dialogSlots.connForm
	f.unread = map[string]error{"ssh-password": errors.New("the keychain is locked"), "ssh-passphrase": errors.New("the keychain is locked")}
	f.initSSHChips()
	f.focus = fieldSSHHost
	tt.Frame()
	if !f.sshPassword || !f.sshKey || !testutil.HasTextContaining(tt, "Couldn't read the saved SSH password") || !testutil.HasTextContaining(tt, "Couldn't read the saved key passphrase") {
		t.Fatalf("chips key %v password %v: %q", f.sshKey, f.sshPassword, tt.Texts())
	}
}

// A command printing a key's passphrase leaves no SSH password to give:
// the Password chip is unavailable while Key file is on.
func TestSSHCommandWithKeyDisablesPassword(t *testing.T) {
	_, tt, f := sshSheet(t)
	f.sshSource, f.sshKey = sshSources[1], true
	f.cfg.SSH.KeyPath, f.cfg.SSH.PasswordCommand = "~/.ssh/id", `op read "op://Vault/Bastion/passphrase"`
	f.focus = fieldSSHSecret
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "polish-ssh-command")
	box, _ := tt.AccessByRole(ui.RoleCheckBox, "Password")
	if !box.Disabled || !strings.Contains(box.Description, "prints the key's passphrase") || !tt.HasText("Command that prints the passphrase") {
		t.Fatalf("password chip %+v: %q", box, tt.Texts())
	}
	f.sshKey = false
	f.sshPassword = true
	tt.Frame()
	if box, _ := tt.AccessByRole(ui.RoleCheckBox, "Password"); box.Disabled || !tt.HasText("Command that prints the password") {
		t.Fatalf("without a key: %+v: %q", box, tt.Texts())
	}
}

// TLS says its state in every mode: Prefer and Require check no one.
func TestTLSStateAlwaysShown(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	for mode, want := range map[db.TLSMode]string{
		db.TLSDisable: "not encrypted", db.TLSPrefer: "if offered, not verified",
		db.TLSRequire: "not verified", db.TLSVerifyFull: "server checked",
	} {
		f.tls = tlsLabels[mode]
		tt.Frame()
		if !tt.HasText(want) {
			t.Errorf("%s: no %q: %q", mode, want, tt.Texts())
		}
	}
}

// The network rows say only what changes: SSH's user@host once on, the
// proxy's host:port once chosen.
func TestNetworkRowsSayWhatChanges(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.focus = fieldTLS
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
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "polish-network-set")
	if !tt.HasText("deploy@bastion.example.com") || !tt.HasText("proxy.example.com:1080") {
		t.Fatalf("set: %q", tt.Texts())
	}
}

// A password kept in the keychain says so by a lock in its field, whose
// tooltip says where; no line under it.
func TestKeychainLockInField(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Password = "Billing", "pw"
	tt.Frame()
	testutil.Snapshot(t, tt, "polish-keychain-lock")
	box, _ := tt.AccessByRole(ui.RoleTextField, "Password")
	if tt.HasText("Kept in the system keychain") || !strings.Contains(box.Description, keychainName()) {
		t.Fatalf("password %+v: %q", box, tt.Texts())
	}
}

// With no keychain on the computer, the line under the password says so,
// in the warning color.
func TestNoKeychainStillSaysSo(t *testing.T) {
	a := newTestAppOn(t, noKeychain{storetest.MemorySecrets()})
	tt, _ := openSheet(t, a, 1200, 840, nil)
	testutil.Snapshot(t, tt, "polish-no-keychain")
	if !tt.HasText("No system keychain here: asked at each connect.") {
		t.Fatalf("%q", tt.Texts())
	}
}

// MongoDB's menus read Default when unset, not cut; what it means is in
// their tooltips.
func TestMongoDefaultLabelsFit(t *testing.T) {
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	a.chooseEngine(f, "MongoDB")
	tt.Frame()
	tt.Advance(time.Second)
	testutil.Snapshot(t, tt, "polish-mongo")
	for _, name := range []string{"Auth mechanism", "Read preference"} {
		value := ""
		for _, n := range tt.AccessAll() {
			if n.Name == name && n.Value != "" {
				value = n.Value
			}
		}
		if value != "Default" {
			t.Errorf("%s reads %q", name, value)
		}
	}
	if f.config().Mongo.AuthMechanism != "" || f.config().Mongo.ReadPreference != "" {
		t.Fatalf("saved %+v", f.config().Mongo)
	}
	for _, r := range []string{"Default: the server's", "Default: primary"} {
		if !strings.Contains(strings.Join(tooltips(tt), "\n"), r) {
			t.Errorf("no tooltip %q", r)
		}
	}
}

// tooltips are the descriptions assistive technology reads in the frame.
func tooltips(tt *ui.Tester) []string {
	var out []string
	for _, n := range tt.AccessAll() {
		out = append(out, n.Description)
	}
	return out
}

// Editing, the project shows in the header, not as a row of the form, at
// every window width.
func TestEditShowsProjectInHeader(t *testing.T) {
	for _, w := range []int{1200, 700} {
		a := newTestApp(t)
		cn := addConn(a, db.Config{ID: "billing", Name: "Billing", Engine: db.Postgres, Host: "db", Env: db.Staging, Color: "#7c3aed"})
		tt := themedTester(a, w, 840, true)
		a.openConnForm(cn)
		f := a.dialogSlots.connForm
		f.focus = fieldName
		tt.Frame()
		tt.Advance(time.Second)
		if w == 1200 {
			testutil.Snapshot(t, tt, "polish-edit-header-dark")
		}
		where, ok := tt.Find("in " + a.projectLabel(a.projects[0]))
		title, _ := tt.Find("· edit")
		if !ok || abs(where.Y-title.Y) > 6 || shown(tt, "Project") {
			t.Errorf("%d: in-project at %v, title %v: %q", w, where, title, tt.Texts())
		}
	}
}

// A hop of the agreement that lists its facts does not also say its own
// line: each fact once. The facts themselves are as before.
func TestAgreementHopHasNoDuplicateLine(t *testing.T) {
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
