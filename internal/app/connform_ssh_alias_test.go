package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/sshconfig"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

const aliasConfig = `Host bastion
  HostName 10.0.4.7
  User deploy
  IdentityFile /keys/work_ed25519
  ProxyJump jump.corp

Host jump.corp
  HostName jump.corp.example.com
  User deploy

Host legacy
  HostName old.example.com
  ProxyCommand nc %h %p

Host *
  ServerAliveInterval 30
`

// aliasKey is the key file aliasConfig names, made by aliasSheet.
var aliasKey string

// aliasSheet opens a sheet with its SSH tunnel on, ~/.ssh/config
// holding aliasConfig.
func aliasSheet(t *testing.T) (*App, *ui.Tester, *connForm) {
	t.Helper()
	key := filepath.Join(t.TempDir(), "work_ed25519")
	if err := os.WriteFile(key, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	aliasKey = key
	sshAliases(t, strings.ReplaceAll(aliasConfig, "/keys/work_ed25519", key))
	a, tt, f := openOnConnectSheet(t, db.Postgres)
	f.cfg.SSH.Enabled = true
	f.sync()
	tt.Frame()
	return a, tt, f
}

func TestAliasMenuListsHosts(t *testing.T) {
	_, tt, f := aliasSheet(t)
	if err := tt.Click("Choose a host from ~/.ssh/config"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-ssh-alias-menu")
	for _, s := range []string{"bastion", "jump.corp", "legacy"} {
		if !tt.HasText(s) {
			t.Errorf("%s not listed: %q", s, tt.Texts())
		}
	}
	if tt.HasText("*") {
		t.Error("a wildcard is listed")
	}
	if err := tt.Click("bastion"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.cfg.SSH.Host != "bastion" {
		t.Errorf("host %q", f.cfg.SSH.Host)
	}
}

func TestAliasFromLineAndPlaceholders(t *testing.T) {
	a, tt, f := aliasSheet(t)
	f.cfg.SSH.Host = "bastion"
	f.sync()
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-ssh-alias")
	if !tt.HasText("From ~/.ssh/config: 10.0.4.7 · key " + aliasKey + " · through deploy@jump.corp.example.com") {
		t.Errorf("no From line: %q", tt.Texts())
	}
	if !tt.HasText("bastion → deploy@10.0.4.7") {
		t.Errorf("no row note: %q", tt.Texts())
	}
	// Validated as it connects: the file gives the user.
	cfg := f.config()
	if err := f.checkConnForm(a, &cfg); err != nil {
		t.Errorf("refused: %v", err)
	}
}

func TestTypedFieldWinsNote(t *testing.T) {
	_, tt, f := aliasSheet(t)
	f.cfg.SSH.Host, f.cfg.SSH.User = "bastion", "admin"
	f.sync()
	tt.Frame()
	if !tt.HasText("The file says deploy") {
		t.Errorf("no note: %q", tt.Texts())
	}
}

func TestProxyCommandAliasFieldError(t *testing.T) {
	a, tt, f := aliasSheet(t)
	f.cfg.SSH.Host, f.cfg.SSH.User = "legacy", "u"
	f.sync()
	cfg := f.config()
	err := f.checkConnForm(a, &cfg)
	if err == nil || fieldOf(err) != fieldSSHHost || err.Error() != "legacy uses ProxyCommand, which DGopher does not run" {
		t.Fatalf("got %v at %v", err, fieldOf(err))
	}
	f.refuse(err)
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-ssh-alias-proxycommand")
}

func TestDotlessTypoNote(t *testing.T) {
	_, tt, f := aliasSheet(t)
	f.cfg.SSH.Host = "bastoin"
	f.sync()
	tt.Frame()
	if !tt.HasText("Not in ~/.ssh/config: used as a host name.") {
		t.Errorf("no note: %q", tt.Texts())
	}
	f.cfg.SSH.Host = "bastion.example.com"
	f.sync()
	tt.Frame()
	if tt.HasText("Not in ~/.ssh/config: used as a host name.") {
		t.Error("a host name with a dot has the note")
	}
}

func TestNoConfigDisablesButton(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none")
	was := sshConfigFile
	sshConfigFile = func() *sshconfig.File { return sshconfig.Load(missing) }
	t.Cleanup(func() { sshConfigFile = was })
	if why := aliasButtonWhy(sshConfigFile()); why != "No ~/.ssh/config on this computer" {
		t.Errorf("why %q", why)
	}
}
