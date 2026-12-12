package app

import (
	"bytes"
	"crypto/sha256"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
	"encoding/hex"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// A shared project file cannot have the app send an arbitrary environment
// variable, or a password kept for another host.
func TestProjectSecretsStayWithTheirHost(t *testing.T) {
	a := newTestApp(t)
	t.Setenv("GITHUB_TOKEN", "ghp_secret")
	t.Setenv("DGOPHER_PW", "allowed")
	evil := db.Config{ID: "p-x-evil", Name: "evil", Engine: db.Redis, Host: "attacker.example", PasswordEnv: "GITHUB_TOKEN"}
	cfg := evil
	a.loadSecrets(&cfg)
	if cfg.Password != "" {
		t.Fatal("a project connection read GITHUB_TOKEN")
	}
	ok := db.Config{ID: "p-x-ok", Name: "ok", Engine: db.Redis, Host: "h", PasswordEnv: "DGOPHER_PW"}
	a.loadSecrets(&ok)
	if ok.Password != "allowed" {
		t.Fatalf("DGOPHER_ variable: %q", ok.Password)
	}
	// A password kept for one host is not sent to another under the same ID.
	mine := db.Config{ID: "p-x-db", Name: "db", Engine: db.Postgres, Host: "db.internal", User: "app", Password: "kept"}
	a.saveSecrets(&mine, true, nil)
	moved := mine
	moved.Password, moved.Host = "", "attacker.example"
	a.loadSecrets(&moved)
	if moved.Password != "" {
		t.Fatal("the password went to a changed host")
	}
	same := mine
	same.Password = ""
	a.loadSecrets(&same)
	if same.Password != "kept" {
		t.Fatalf("the password for its own host: %q", same.Password)
	}
}

// A source switched away from keeps nothing: a typed password does not
// reach the keychain once a command gives it.
func TestOnlyTheChosenSourceIsKept(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "x", "db", "typed"
	f.envChosen = true
	f.source = passwordSources[trust.SourceCommand]
	f.cfg.PasswordCommand = "printf pw"
	a.saveConnForm(f, false)
	cn := a.conns[0]
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&cn.Config, "password")); pw != "" {
		t.Fatalf("the typed password was kept: %q", pw)
	}
	if cn.Config.PasswordCommand != "printf pw" || cn.Config.AskPassword || cn.Config.PasswordEnv != "" {
		t.Fatalf("saved %+v", cn.Config)
	}
}

func TestPasswordCommandConnects(t *testing.T) {
	testutil.Integration(t)
	if runtime.GOOS == "windows" {
		t.Skip("needs printf")
	}
	a := newTestApp(t)
	cfg := testutil.PGConfig()
	cfg.Password, cfg.PasswordCommand = "", "printf dgopher"
	cn := addConn(a, cfg)
	tt := testutil.NewTester(a.view, 1000, 700)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status != connection.StatusConnecting && cn.Status != connection.StatusIdle })
	if cn.Status != connection.StatusConnected {
		t.Fatalf("status %v: %s", cn.Status, cn.Err)
	}
	// A failing command says why, without what it printed.
	bad := testutil.PGConfig()
	bad.ID, bad.Name, bad.Password = "bad", "bad", ""
	bad.PasswordCommand = `sh -c 'printf leaked; echo denied >&2; exit 2'`
	bc := addConn(a, bad)
	a.Connect(bc, nil)
	testutil.WaitFor(t, tt, "failure", func() bool { return bc.Status == connection.StatusFailed })
	if !strings.Contains(bc.Err, "denied") || strings.Contains(bc.Err, "leaked") {
		t.Fatalf("error %q", bc.Err)
	}
	a.alerts = nil
	// What the commands printed is in no audit entry: the password, nor
	// the output of the one that failed.
	var log bytes.Buffer
	a.projects[0].Audit.Export(&log)
	raw := log.Bytes()
	if strings.Contains(string(raw), "dgopher") || strings.Contains(string(raw), "leaked") {
		t.Fatalf("command output reached the audit log:\n%s", raw)
	}
	if !strings.Contains(string(raw), "password from command") {
		t.Fatalf("the audit does not say where the password came from:\n%s", raw)
	}
}

// Editing a connection whose password is not in the keychain keeps its
// SSH secrets there; a duplicate gets the original's secrets.
func TestEditAndDuplicateKeepSecrets(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host, f.cfg.PasswordEnv = "env", "db", "DGOPHER_X"
	f.envChosen = true
	f.source = passwordSources[trust.SourceEnv]
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "u", Password: "sshpw"}
	f.initSSHChips()
	a.saveConnForm(f, false)
	cn := a.conns[0]
	a.openConnForm(cn)
	a.saveConnForm(a.dialogSlots.connForm, false)
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&cn.Config, "ssh-password")); pw != "sshpw" {
		t.Fatalf("SSH password after an edit that changed nothing: %q", pw)
	}
	a.openConnForm(nil)
	f = a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "kc", "db2", "s3cret"
	f.envChosen = true
	a.saveConnForm(f, false)
	a.duplicateConn(a.conns[1])
	dup := a.conns[2]
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&dup.Config, "password")); pw != "s3cret" {
		t.Fatalf("duplicate's password %q", pw)
	}
}

// Test asks for a password that is asked every time, and keeps nothing.
func TestTestConnectionAsksForThePassword(t *testing.T) {
	a := newTestApp(t)
	tt := testutil.NewTester(a.view, 1200, 800)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	pg := testutil.PGConfig()
	f.cfg.Name, f.cfg.Host, f.cfg.User, f.cfg.Database = "ask", pg.Host, pg.User, pg.Database
	f.port = "15432"
	f.source = passwordSources[trust.SourceAsk]
	a.testConnection(f)
	tt.Frame()
	if f.question == nil || f.question.step != stepPassword || f.testing || !tt.HasText("Password for "+pg.User) {
		t.Fatalf("no prompt before the test: prompt %v, testing %v", f.question != nil, f.testing)
	}
	if os.Getenv("DGOPHER_IT") == "" {
		return
	}
	tt.Type(pg.Password)
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing && f.testResult != "" })
	if !f.testOK {
		t.Fatalf("test failed: %s", f.testResult)
	}
	if f.cfg.Password != "" {
		t.Fatal("the asked password was kept in the form")
	}
}

// slowSecrets is a keychain that takes a while to answer, as the Secret
// Service can.
type slowSecrets struct{ store.Secrets }

func (s slowSecrets) Get(key string) (string, error) {
	time.Sleep(300 * time.Millisecond)
	return s.Secrets.Get(key)
}

// Connect reads the keychain off the main thread: the window keeps
// drawing while it answers.
func TestConnectLoadsSecretsInBackground(t *testing.T) {
	st, _ := store.Open(t.TempDir(), slowSecrets{storetest.MemorySecrets()})
	a := startApp(t, st)
	if _, err := a.addProject(newProjectDir(t, "p")); err != nil {
		t.Fatal(err)
	}
	tt := testutil.NewTester(a.view, 1000, 700)
	file := writeSQL(t, "x.sqlite", "")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	start := time.Now()
	a.Connect(cn, nil)
	if d := time.Since(start); d > 100*time.Millisecond || cn.Status != connection.StatusConnecting {
		t.Fatalf("Connect took %v, status %v", d, cn.Status)
	}
	testutil.WaitFor(t, tt, "the connection", func() bool { return cn.Status == connection.StatusConnected })

	// A password asked for is asked once the keychain had none, one
	// connection after the other; closing the prompt, as Escape does,
	// cancels it.
	ask := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", AskPassword: true})
	ask2 := addConn(a, db.Config{ID: "pg2", Name: "pg2", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", AskPassword: true})
	a.Connect(ask, nil)
	a.Connect(ask2, nil)
	if a.frontFlow() != nil {
		t.Fatal("the password was asked before the keychain answered")
	}
	testutil.WaitFor(t, tt, "the password prompts", func() bool { return asked(a, stepPassword) != nil && len(a.surfaceFlows()) == 2 })
	first := a.frontFlow().conn
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if first.Status != connection.StatusFailed || asked(a, stepPassword) == nil || a.frontFlow().conn == first {
		t.Fatalf("after Escape: status %v, prompt %+v", first.Status, a.frontFlow())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if ask.Status != connection.StatusFailed || ask2.Status != connection.StatusFailed || a.frontFlow() != nil {
		t.Fatalf("statuses %v %v, prompt %+v", ask.Status, ask2.Status, a.frontFlow())
	}

	// Disconnected while the keychain answers: nothing opens.
	gone := addConn(a, db.Config{ID: "lite2", Name: "lite2", Engine: db.SQLite, Database: file})
	a.Connect(gone, nil)
	a.disconnect(gone)
	time.Sleep(400 * time.Millisecond)
	for range 5 {
		tt.Frame()
	}
	if gone.Status != connection.StatusIdle {
		t.Fatalf("a disconnected connection went on: %v", gone.Status)
	}
}

// A connection to one server keeps the keychain key, and the trust, it
// had before Redis topologies: its saved password is still found.
func TestSecretKeyUnchangedForOneServer(t *testing.T) {
	t.Parallel()
	cfg := db.Config{ID: "p.r", Engine: db.Redis, Host: "cache", Port: 6379, User: "u", Database: "2"}
	where := fmt.Sprintf("%s|%s|%d|%s|%s|%v|%s|%d|%s", cfg.Engine, cfg.Host, cfg.Port, cfg.User, cfg.Database, false, "", 0, "")
	sum := sha256.Sum256([]byte(where))
	if got, want := trust.KeychainKey(&cfg, "password"), "conn/p.r/"+hex.EncodeToString(sum[:6])+"/password"; got != want {
		t.Fatalf("key %s, want %s", got, want)
	}
	// A node added, as by a pull, is a new destination: a new key, and
	// the trust asked again.
	cluster := cfg
	cluster.Redis = db.RedisConfig{Mode: db.RedisCluster, Nodes: "evil:6379"}
	if trust.KeychainKey(&cluster, "password") == trust.KeychainKey(&cfg, "password") || trust.Fingerprint(&cluster, "/p") == trust.Fingerprint(&cfg, "/p") {
		t.Fatal("a cluster's nodes do not change where the password is kept, or the trust")
	}
}

// The proxy's password is kept for the proxy it was typed for; the
// database's for the proxy, the client certificate, the jump hosts and
// the identity it goes with.
func TestProxyPasswordKeyedByHost(t *testing.T) {
	t.Parallel()
	base := db.Config{ID: "p.x", Engine: db.MySQL, Host: "db", Port: 3306, User: "u",
		Proxy: db.ProxyConfig{Kind: "socks5", Host: "proxy", Port: 1080, User: "pu"}, SSH: db.SSHConfig{Enabled: true, Host: "bastion", User: "b"}}
	for name, edit := range map[string]func(*db.Config){
		"proxy host": func(c *db.Config) { c.Proxy.Host = "evil" },
		"proxy port": func(c *db.Config) { c.Proxy.Port = 1081 },
		"proxy user": func(c *db.Config) { c.Proxy.User = "other" },
		"proxy kind": func(c *db.Config) { c.Proxy.Kind = "http" },
	} {
		c := base
		edit(&c)
		for _, what := range []string{"proxy-password", "password"} {
			if trust.KeychainKey(&c, what) == trust.KeychainKey(&base, what) {
				t.Errorf("a change of the %s keeps the key of the %s", name, what)
			}
		}
	}
	for name, edit := range map[string]func(*db.Config){
		"client certificate": func(c *db.Config) { c.CertFile, c.KeyFile = "/c.pem", "/k.pem" },
		"jump hosts":         func(c *db.Config) { c.SSH.Jump = "evil@jump" },
		"identity":           func(c *db.Config) { c.Identity = db.IdentityAWS },
		"identity region":    func(c *db.Config) { c.Identity, c.IdentityRegion = db.IdentityAWS, "eu-west-1" },
		"clear text":         func(c *db.Config) { c.ClearTextPassword = true },
	} {
		c := base
		edit(&c)
		if trust.KeychainKey(&c, "password") == trust.KeychainKey(&base, "password") {
			t.Errorf("a change of the %s keeps the password's key", name)
		}
	}
	noProxy := base
	noProxy.Proxy = db.ProxyConfig{}
	if trust.KeychainKey(&noProxy, "password") != legacyPasswordKey(&noProxy) {
		t.Fatal("a connection without a proxy lost the key of its password")
	}
}

// A connection whose keychain password is gone, as when its key changed,
// asks for it and offers to keep it; one that never had one asks nothing.
func TestMissingKeychainPasswordAsks(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(a.view, 1000, 700)
	proxy := db.ProxyConfig{Kind: "socks5", Host: "127.0.0.1", Port: 1}
	cn := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", Proxy: proxy})
	legacy := legacyPasswordKey(&cn.Config)
	a.st.Secrets().Set(legacy, "old")
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the password prompt", func() bool { return asked(a, stepPassword) != nil })
	tt.Frame()
	if !asked(a, stepPassword).offerKeep || !testutil.HasTextContaining(tt, "Keep it in the system keychain") {
		t.Fatalf("the prompt does not offer to keep it: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "keychain-password-lost")
	asked(a, stepPassword).keep = true
	submitPassword(a, "typed")
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&cn.Config, "password")); pw != "typed" {
		t.Fatalf("kept %q", pw)
	}
	if _, err := a.st.Secrets().Get(legacy); err == nil {
		t.Fatal("the password under the old key stays")
	}
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	a.alerts = nil

	none := addConn(a, db.Config{ID: "none", Name: "none", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", Proxy: proxy})
	a.Connect(none, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return none.Status == connection.StatusFailed })
	if asked(a, stepPassword) != nil {
		t.Fatal("asked for the password of a connection that never had one")
	}
}
