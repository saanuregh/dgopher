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
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "x", "db", "typed"
	f.envChosen = true
	f.source = passwordSources[trust.SourceCommand]
	f.cfg.PasswordCommand = "printf pw"
	f.saveConnForm(a, false)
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
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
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
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host, f.cfg.PasswordEnv = "env", "db", "DGOPHER_X"
	f.envChosen = true
	f.source = passwordSources[trust.SourceEnv]
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "u", Password: "sshpw"}
	f.initSSHChips()
	f.saveConnForm(a, false)
	cn := a.conns[0]
	a.openConnForm(cn)
	a.dialogSlots.connForm.Peek().saveConnForm(a, false)
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&cn.Config, "ssh-password")); pw != "sshpw" {
		t.Fatalf("SSH password after an edit that changed nothing: %q", pw)
	}
	a.openConnForm(nil)
	f = a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "kc", "db2", "s3cret"
	f.envChosen = true
	f.saveConnForm(a, false)
	a.duplicateConn(a.conns[1])
	dup := a.conns[2]
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&dup.Config, "password")); pw != "s3cret" {
		t.Fatalf("duplicate's password %q", pw)
	}
}

// Test asks for a password that is asked every time, and keeps nothing.
func TestTestConnectionAsksForThePassword(t *testing.T) {
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	pg := testutil.PGConfig()
	f.cfg.Name, f.cfg.Host, f.cfg.User, f.cfg.Database = "ask", pg.Host, pg.User, pg.Database
	f.port = "15432"
	f.source = passwordSources[trust.SourceAsk]
	f.testConnection(a)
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
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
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

// A connection to one server keeps its clean v1 keychain key for
// promotion while moving to a 128-bit v2 key; adding cluster nodes
// changes both the key and the trust fingerprint.
func TestSecretKeyUnchangedForOneServer(t *testing.T) {
	t.Parallel()
	cfg := db.Config{ID: "p.r", Engine: db.Redis, Host: "cache", Port: 6379, User: "u", Database: "2"}
	where := fmt.Sprintf("%s|%s|%d|%s|%s|%v|%s|%d|%s", cfg.Engine, cfg.Host, cfg.Port, cfg.User, cfg.Database, false, "", 0, "")
	sum := sha256.Sum256([]byte(where))
	wantV1 := "conn/p.r/" + hex.EncodeToString(sum[:6]) + "/password"
	if got, ok := trust.V1KeychainKey(&cfg, "password"); !ok || got != wantV1 {
		t.Fatalf("v1 key (%s, %v), want (%s, true)", got, ok, wantV1)
	}
	v2 := trust.KeychainKey(&cfg, "password")
	parts := strings.Split(v2, "/")
	if len(parts) != 4 || parts[0] != "conn" || parts[1] != "p.r" || len(parts[2]) != 32 || parts[3] != "password" {
		t.Fatalf("v2 key %q, want 32-hex-char 128-bit key", v2)
	}
	// A node added, as by a pull, is a new destination: a new key, and
	// the trust asked again.
	cluster := cfg
	cluster.Redis = db.RedisConfig{Mode: db.RedisCluster, Nodes: "evil:6379"}
	if trust.KeychainKey(&cluster, "password") == v2 || trust.Fingerprint(&cluster, "/p") == trust.Fingerprint(&cfg, "/p") {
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
	if v1, ok := trust.V1KeychainKey(&noProxy, "password"); !ok || v1 != legacyPasswordKey(&noProxy) {
		t.Fatalf("a connection without a proxy lost its v1 key: (%q, %v)", v1, ok)
	}
}

// A connection whose keychain password is gone, as when its key changed,
// asks for it and offers to keep it; one that never had one asks nothing.
func TestMissingKeychainPasswordAsks(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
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

type failingSetSecrets struct {
	store.Secrets
	setErr error
	getErr map[string]error
}

func (f failingSetSecrets) Set(key, value string) error {
	if f.setErr != nil {
		return f.setErr
	}
	return f.Secrets.Set(key, value)
}

func (f failingSetSecrets) Get(key string) (string, error) {
	if err, ok := f.getErr[key]; ok {
		return "", err
	}
	return f.Secrets.Get(key)
}

// Clean v1 keychain entries across all 5 SecretNames (and the non-keychain
// fallback read) promote seamlessly to v2 on load, clean up on save/delete,
// preserve v1 when Set fails, propagate non-ErrNotFound v1 errors, and
// refuse dirty v1 configs.
func TestV1SecretPromotionAndCleanup(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	sec := a.st.Secrets()
	cfg := db.Config{
		ID: "p.r", Engine: db.Redis, Host: "redis.example.com", Port: 26379, User: "app",
		Redis: db.RedisConfig{Mode: db.RedisSentinel, Master: "mymaster", SentinelUser: "watch"},
		Proxy: db.ProxyConfig{Kind: "socks5", Host: "proxy.example.com", Port: 1080, User: "pu"},
		SSH:   db.SSHConfig{Enabled: true, Host: "bastion.example.com", Port: 22, User: "deploy", KeyPath: "/k"},
	}
	want := map[string]string{
		"password":          "db-pw",
		"ssh-password":      "ssh-pw",
		"ssh-passphrase":    "ssh-pass",
		"sentinel-password": "sent-pw",
		"proxy-password":    "proxy-pw",
	}
	for _, what := range trust.SecretNames {
		v1, ok := trust.V1KeychainKey(&cfg, what)
		if !ok {
			t.Fatalf("%s: clean config rejected by V1KeychainKey", what)
		}
		if err := sec.Set(v1, want[what]); err != nil {
			t.Fatal(err)
		}
	}
	loaded := cfg
	if unread := a.loadSecrets(&loaded); len(unread) != 0 {
		t.Fatalf("unexpected unread errors: %v", unread)
	}
	for _, what := range trust.SecretNames {
		if got := secretValue(&loaded, what); got != want[what] {
			t.Errorf("%s: loaded %q, want %q", what, got, want[what])
		}
		if got, err := sec.Get(trust.KeychainKey(&cfg, what)); err != nil || got != want[what] {
			t.Errorf("%s: v2 after promotion = (%q, %v), want %q", what, got, err, want[what])
		}
		v1, _ := trust.V1KeychainKey(&cfg, what)
		if _, err := sec.Get(v1); err == nil {
			t.Errorf("%s: v1 key %q still present after promotion", what, v1)
		}
	}

	// Non-keychain-source fallback read also promotes v1 -> v2.
	envCfg := db.Config{ID: "p.env", Engine: db.Postgres, Host: "db.example.com", Port: 5432, User: "app", PasswordEnv: "DGOPHER_UNSET_FOR_TEST"}
	v1Env, ok := trust.V1KeychainKey(&envCfg, "password")
	if !ok {
		t.Fatal("clean env config rejected by V1KeychainKey")
	}
	sec.Set(v1Env, "fallback-pw")
	envLoaded := envCfg
	a.loadSecrets(&envLoaded)
	if envLoaded.Password != "fallback-pw" {
		t.Fatalf("fallback loaded %q, want fallback-pw", envLoaded.Password)
	}
	if got, err := sec.Get(trust.KeychainKey(&envCfg, "password")); err != nil || got != "fallback-pw" {
		t.Fatalf("fallback v2 = (%q, %v)", got, err)
	}
	if _, err := sec.Get(v1Env); err == nil {
		t.Fatal("fallback v1 still present after promotion")
	}

	// Dirty config (pipe in Host, disabled SSH leftovers, ClickHouse protocol override)
	// refuses silent v1 migration.
	for name, dirty := range map[string]db.Config{
		"pipe host":     {ID: "d1", Engine: db.Postgres, Host: "a|b", Port: 5432, User: "u"},
		"ssh leftovers": {ID: "d2", Engine: db.Postgres, Host: "db", Port: 5432, User: "u", SSH: db.SSHConfig{Enabled: false, User: "stale"}},
		"ch override":   {ID: "d3", Engine: db.ClickHouse, Host: "ch", Port: 0, User: "u", ClickHouseProtocol: db.ClickHouseHTTP},
	} {
		sec.Set(trust.LegacyKeychainKey(&dirty, "password"), "dirty-pw")
		c := dirty
		a.loadSecrets(&c)
		if c.Password != "" {
			t.Errorf("%s: dirty v1 secret was migrated into Password=%q", name, c.Password)
		}
		if _, err := sec.Get(trust.KeychainKey(&dirty, "password")); err == nil {
			t.Errorf("%s: dirty v1 secret was promoted to v2", name)
		}
	}

	// saveSecrets deleting a secret also removes v1 so it cannot resurrect.
	clearCfg := db.Config{ID: "p.clear", Engine: db.Postgres, Host: "db", Port: 5432, User: "u"}
	v1Clear, _ := trust.V1KeychainKey(&clearCfg, "password")
	sec.Set(v1Clear, "stale")
	if err := a.saveSecrets(&clearCfg, true, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := sec.Get(v1Clear); err == nil {
		t.Fatal("saveSecrets left v1 entry when clearing secret")
	}

	// deleteSecrets removes v2, v1, and legacy keys.
	delCfg := db.Config{ID: "p.del", Engine: db.Postgres, Host: "db", Port: 5432, User: "u",
		Proxy: db.ProxyConfig{Kind: "socks5", Host: "proxy", Port: 1080}}
	v1Del, _ := trust.V1KeychainKey(&delCfg, "password")
	sec.Set(trust.KeychainKey(&delCfg, "password"), "v2pw")
	sec.Set(v1Del, "v1pw")
	sec.Set(trust.LegacyKeychainKey(&delCfg, "password"), "legacypw")
	a.deleteSecrets(&delCfg)
	for label, k := range map[string]string{
		"v2":     trust.KeychainKey(&delCfg, "password"),
		"v1":     v1Del,
		"legacy": trust.LegacyKeychainKey(&delCfg, "password"),
	} {
		if _, err := sec.Get(k); err == nil {
			t.Errorf("deleteSecrets left %s key %q", label, k)
		}
	}

	// When Set fails during promotion, the secret is still returned and v1 is NOT deleted;
	// non-ErrNotFound errors on v1 read are reported in unread.
	mem := storetest.MemorySecrets()
	failCfg := db.Config{ID: "p.fail", Engine: db.Postgres, Host: "db", Port: 5432, User: "u"}
	v1Fail, _ := trust.V1KeychainKey(&failCfg, "password")
	mem.Set(v1Fail, "keep-me")
	stFail, err := store.Open(t.TempDir(), failingSetSecrets{Secrets: mem, setErr: fmt.Errorf("keychain locked")})
	if err != nil {
		t.Fatal(err)
	}
	aFail := startApp(t, stFail)
	gotFail := failCfg
	if unread := aFail.loadSecrets(&gotFail); len(unread) != 0 {
		t.Fatalf("unexpected unread on failed Set: %v", unread)
	}
	if gotFail.Password != "keep-me" {
		t.Fatalf("loaded %q when Set failed, want keep-me", gotFail.Password)
	}
	if v, err := mem.Get(v1Fail); err != nil || v != "keep-me" {
		t.Fatalf("v1 deleted despite failed Set: (%q, %v)", v, err)
	}

	errCfg := db.Config{ID: "p.err", Engine: db.Postgres, Host: "db", Port: 5432, User: "u"}
	v1Err, _ := trust.V1KeychainKey(&errCfg, "password")
	stErr, err := store.Open(t.TempDir(), failingSetSecrets{
		Secrets: storetest.MemorySecrets(),
		getErr:  map[string]error{v1Err: fmt.Errorf("denied")},
	})
	if err != nil {
		t.Fatal(err)
	}
	aErr := startApp(t, stErr)
	gotErr := errCfg
	unread := aErr.loadSecrets(&gotErr)
	if unread["password"] == nil || !strings.Contains(unread["password"].Error(), "denied") {
		t.Fatalf("unread = %v, want password error containing denied", unread)
	}
}
