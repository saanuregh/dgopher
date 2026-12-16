package app

import (
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestStorageNotes(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "Billing", "db", "pw"
	f.envChosen = true
	cfg := f.config()
	note := f.storageNote(a, &cfg)
	id := a.projects[0].Prefix + "billing"
	for _, want := range []string{keychainName(), `"DGopher"`, `"conn/` + id + `/`, "/password\"", project.File} {
		if !strings.Contains(note, want) {
			t.Errorf("keychain note lacks %q: %s", want, note)
		}
	}
	for src, want := range map[trust.PasswordSource]string{trust.SourceEnv: "Not stored. Read from $DGOPHER_X", trust.SourceCommand: "Not stored. The command runs", trust.SourceAsk: "Not stored. Asked for"} {
		f.source = passwordSources[src]
		f.cfg.PasswordEnv = "DGOPHER_X"
		cfg := f.config()
		if note := f.storageNote(a, &cfg); !strings.HasPrefix(note, want) {
			t.Errorf("%s: %s", passwordSources[src], note)
		}
	}
	// What the note promises is where the password goes.
	f.source = passwordSources[trust.SourceKeychain]
	f.cfg.PasswordEnv = ""
	f.saveConnForm(a, false)
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&a.conns[0].Config, "password")); pw != "pw" || !strings.Contains(note, trust.KeychainKey(&a.conns[0].Config, "password")) {
		t.Fatalf("saved under another account than the note said: %q", pw)
	}
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.openConnForm(a.conns[0])
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-form-storage")
}

// The keychain account a secret's tooltip names is the one it is saved
// under.
func TestSecretTooltipNamesSavedAccount(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.envChosen = "", "db.example.com", true
	f.proxy, f.cfg.Proxy.Host, f.proxyPort, f.cfg.Proxy.Password = 1, "proxy", "1080", "pp"
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "u", Password: "sp"}
	f.initSSHChips()
	f.sync()
	tt.Frame()
	proxyNote := f.optionalSecretNote(a, f.cfg.Proxy.Password, "proxy-password", "")
	sshNote := f.sshSecretNote(a)
	f.saveConnForm(a, false)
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

// Without a keychain, each kept secret's field says so: the SSH
// passphrase and password, the proxy's and the sentinels'.
func TestNoKeychainLineUnderEachSecret(t *testing.T) {
	t.Parallel()
	a := newTestAppOn(t, noKeychain{storetest.MemorySecrets()})
	tt, f := openSheet(t, a, 1200, 1400, nil)
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "deploy"}
	f.sshKey, f.sshPassword = true, true
	f.proxy, f.cfg.Proxy.Host = 1, "proxy"
	f.sync()
	tt.Frame()
	if n := strings.Count(strings.Join(tt.Texts(), "\n"), "No system keychain here to keep it"); n != 3 {
		t.Errorf("%d lines for the SSH passphrase, password and the proxy: %q", n, tt.Texts())
	}
	f.chooseEngine("Redis")
	f.redisMode = 2
	f.sync()
	tt.Frame()
	if !tt.HasText("No system keychain here to keep it") || !tt.HasText("Sentinel password") {
		t.Errorf("sentinels: %q", tt.Texts())
	}
}

// A password kept in the keychain says so by a lock in its field, whose
// tooltip says where; no line under it.
func TestKeychainLockInField(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Password = "Billing", "pw"
	f.sync()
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
	t.Parallel()
	a := newTestAppOn(t, noKeychain{storetest.MemorySecrets()})
	tt, _ := openSheet(t, a, 1200, 840, nil)
	testutil.Snapshot(t, tt, "polish-no-keychain")
	if !tt.HasText("No system keychain here: asked at each connect.") {
		t.Fatalf("%q", tt.Texts())
	}
}
