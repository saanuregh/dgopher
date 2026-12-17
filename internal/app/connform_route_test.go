package app

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/netproxy"
	"dgopher/internal/project"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"

	"github.com/egoist/mygo/ui"
)

// The route of a connection lists the hops a connect takes, in order: a
// proxy, an SSH tunnel with its jump hosts, then the server and the
// sign-in as one hop, named for what the connection reaches.
func TestFormRoute(t *testing.T) {
	t.Parallel()
	type hop struct {
		title, detail string
		stage         db.ConnectStage
		tls           db.TLSMode
		field         formField
	}
	ssh := db.SSHConfig{Enabled: true, Host: "bastion.example.com", Port: 22, User: "deploy"}
	jumps := ssh
	jumps.Jump = "jump1, ops@jump2:2222"
	proxy := db.ProxyConfig{Kind: netproxy.SOCKS5, Host: "proxy.example.com", Port: 1080}
	server := hop{"Server and sign in", "app · db.example.com:5432", db.StageServer, db.TLSPrefer, fieldHost}
	for _, c := range []struct {
		name string
		cfg  db.Config
		want []hop
	}{
		{"local", db.Config{Engine: db.Postgres, Host: "localhost", User: "postgres", TLS: db.TLSPrefer},
			[]hop{{"Server and sign in", "postgres · localhost:5432", db.StageServer, db.TLSPrefer, fieldHost}}},
		{"no TLS, no user", db.Config{Engine: db.MySQL, Host: "db", Port: 3307, TLS: db.TLSDisable},
			[]hop{{"Server and sign in", "db:3307", db.StageServer, "", fieldHost}}},
		{"SSH with jump hosts", db.Config{Engine: db.Postgres, Host: "db.example.com", User: "app", TLS: db.TLSPrefer, SSH: jumps},
			[]hop{{"SSH tunnel", "deploy@bastion.example.com:22 through jump1, ops@jump2:2222", db.StageSSH, "", fieldSSHHost}, server}},
		{"proxy", db.Config{Engine: db.Postgres, Host: "db.example.com", User: "app", TLS: db.TLSPrefer, Proxy: proxy},
			[]hop{{"SOCKS5 proxy", "proxy.example.com:1080", db.StageProxy, "", fieldProxyHost}, server}},
		{"proxy and SSH", db.Config{Engine: db.Postgres, Host: "db.example.com", User: "app", TLS: db.TLSPrefer, SSH: ssh,
			Proxy: db.ProxyConfig{Kind: netproxy.HTTP, Host: "proxy", Port: 3128, User: "me"}},
			[]hop{{"HTTP proxy", "me@proxy:3128", db.StageProxy, "", fieldProxyHost},
				{"SSH tunnel", "deploy@bastion.example.com:22", db.StageSSH, "", fieldSSHHost}, server}},
		{"file", db.Config{Engine: db.SQLite, Database: "/data/shop.sqlite"},
			[]hop{{"File", "/data/shop.sqlite", db.StageServer, "", fieldDatabase}}},
		{"replica set", db.Config{Engine: db.MongoDB, Host: "mongo-1", User: "app", TLS: db.TLSDisable,
			Mongo: db.MongoConfig{ReplicaSet: "rs0", Hosts: []string{"mongo-2", "mongo-3:27018"}}},
			[]hop{{"Replica set rs0 and sign in", "app · mongo-1:27017, mongo-2, mongo-3:27018", db.StageServer, "", fieldHost}}},
		{"DNS SRV", db.Config{Engine: db.MongoDB, Host: "cluster0.example.net", User: "app", TLS: db.TLSVerifyFull, Mongo: db.MongoConfig{SRV: true}},
			[]hop{{"Server and sign in", "app · cluster0.example.net (DNS SRV)", db.StageServer, db.TLSVerifyFull, fieldHost}}},
		{"cluster", db.Config{Engine: db.Redis, Host: "10.0.0.1", Port: 7000, TLS: db.TLSDisable,
			Redis: db.RedisConfig{Mode: db.RedisCluster, Nodes: "10.0.0.2:7000"}},
			[]hop{{"Cluster and sign in", "10.0.0.1:7000, 10.0.0.2:7000", db.StageServer, "", fieldHost}}},
		{"command and statements", db.Config{Engine: db.Postgres, Host: "127.0.0.1", Port: 15432, User: "app", TLS: db.TLSPrefer,
			OnConnect: db.OnConnect{Before: "kubectl port-forward svc/pg 15432:5432", KeepRunning: true, ReadyAt: "127.0.0.1:15432",
				Statements: "SET search_path = billing, public;\nSET TIME ZONE 'UTC';"}},
			[]hop{{"Command", "kubectl port-forward svc/pg 15432:5432", db.StageCommand, "", fieldBefore},
				{"Server and sign in", "app · 127.0.0.1:15432", db.StageServer, db.TLSPrefer, fieldHost},
				{"Statements", "SET search_path = billing, public · +1", db.StageStatements, "", fieldStatements}}},
		{"one statement, file", db.Config{Engine: db.SQLite, Database: "/data/a.db", OnConnect: db.OnConnect{Statements: "PRAGMA foreign_keys = ON"}},
			[]hop{{"File", "/data/a.db", db.StageServer, "", fieldDatabase},
				{"Statements", "PRAGMA foreign_keys = ON", db.StageStatements, "", fieldStatements}}},
		{"SSH alias", db.Config{Engine: db.Postgres, Host: "db.example.com", User: "app", TLS: db.TLSPrefer,
			SSH: db.SSHConfig{Enabled: true, Alias: "bastion", Host: "10.0.4.7", Port: 22, User: "deploy", Jump: "deploy@jump.corp.example.com:22"}},
			[]hop{{"SSH tunnel", "bastion → deploy@10.0.4.7:22 through deploy@jump.corp.example.com:22", db.StageSSH, "", fieldSSHHost}, server}},
		{"sentinel", db.Config{Engine: db.Valkey, Host: "10.0.0.1", User: "default", TLS: db.TLSRequire,
			Redis: db.RedisConfig{Mode: db.RedisSentinel, Master: "mymaster"}},
			[]hop{{"Sentinel and sign in", "default · 10.0.0.1:26379", db.StageServer, db.TLSRequire, fieldHost}}},
	} {
		got := formRoute(c.cfg)
		if len(got) != len(c.want) {
			t.Errorf("%s: %d hops, want %d: %+v", c.name, len(got), len(c.want), got)
			continue
		}
		for i, h := range got {
			if w := c.want[i]; h.title != w.title || h.detail != w.detail || h.stage != w.stage || h.tls != w.tls || h.field != w.field {
				t.Errorf("%s hop %d: %+v, want %+v", c.name, i, h, w)
			}
		}
	}
}

// noKeychain is a system without a keychain to keep secrets in.
type noKeychain struct{ store.Secrets }

func (noKeychain) Available() bool { return false }

// newTestAppOn is newTestApp on a keychain of the test's.
func newTestAppOn(t *testing.T, secrets store.Secrets) *App {
	t.Helper()
	st, err := store.Open(t.TempDir(), secrets)
	if err != nil {
		t.Fatal(err)
	}
	a := startApp(t, st)
	dir := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(dir, 0o755)
	if _, err := a.addProject(dir); err != nil {
		t.Fatal(err)
	}
	return a
}

// Every refusal of the form's three save steps is about a field, which
// shows it under itself, or about none, shown over the buttons: never
// both, and never neither.
func TestFormErrorField(t *testing.T) {
	t.Parallel()
	ssh := func(f *connForm) { f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "u"} }
	for _, c := range []struct {
		name    string
		secrets store.Secrets
		set     func(a *App, f *connForm)
		want    formField
		// line: the field is not shown, as the project's while there is
		// one, so the refusal shows over the buttons.
		line bool
	}{
		{"port", nil, func(_ *App, f *connForm) { f.port = "54322x" }, fieldPort, false},
		{"SSH port", nil, func(_ *App, f *connForm) { ssh(f); f.sshPort = "22x" }, fieldSSHPort, false},
		{"proxy port", nil, func(_ *App, f *connForm) { f.proxy, f.cfg.Proxy.Host, f.proxyPort = 1, "proxy", "99999" }, fieldProxyPort, false},
		{"host", nil, func(_ *App, f *connForm) { f.cfg.Host = "" }, fieldHost, false},
		{"file", nil, func(a *App, f *connForm) { f.syncEngineChoice(db.SQLite); f.cfg.Database = "" }, fieldDatabase, false},
		{"Redis database", nil, func(a *App, f *connForm) { f.syncEngineChoice(db.Redis); f.cfg.Database = "x" }, fieldDatabase, false},
		{"sentinel master", nil, func(a *App, f *connForm) {
			f.syncEngineChoice(db.Redis)
			f.redisMode = slices.Index(redisModes, db.RedisSentinel)
		}, fieldMaster, false},
		{"cluster nodes", nil, func(a *App, f *connForm) {
			f.syncEngineChoice(db.Redis)
			f.redisMode, f.cfg.Redis.Nodes = slices.Index(redisModes, db.RedisCluster), "h:port"
		}, fieldNodes, false},
		{"client key", nil, func(_ *App, f *connForm) { f.cfg.CertFile = "/c.pem" }, fieldClientKey, false},
		{"client certificate without TLS", nil, func(_ *App, f *connForm) {
			f.tls, f.cfg.CertFile, f.cfg.KeyFile = tlsLabels[db.TLSDisable], "/c.pem", "/c.key"
		}, fieldTLS, false},
		{"Warpgate ticket as the user", nil, func(_ *App, f *connForm) { f.cfg.User = "ticket-Zm9vYmFy" }, fieldUser, false},
		{"Warpgate ticket as the SSH user", nil, func(_ *App, f *connForm) { ssh(f); f.cfg.SSH.User = "Ticket-Zm9vYmFy" }, fieldSSHUser, false},
		{"SSH host", nil, func(_ *App, f *connForm) { ssh(f); f.cfg.SSH.Host = "" }, fieldSSHHost, false},
		{"SSH user", nil, func(_ *App, f *connForm) { ssh(f); f.cfg.SSH.User = "" }, fieldSSHUser, false},
		{"jump hosts", nil, func(_ *App, f *connForm) { ssh(f); f.cfg.SSH.Jump = "jump:port" }, fieldSSHJump, false},
		{"proxy host", nil, func(_ *App, f *connForm) { f.proxy, f.proxyPort = 1, "1080" }, fieldProxyHost, false},
		{"proxy without port", nil, func(_ *App, f *connForm) { f.proxy, f.cfg.Proxy.Host = 1, "proxy" }, fieldProxyPort, false},
		{"identity without verified TLS", nil, func(a *App, f *connForm) {
			f.syncEngineChoice(db.MySQL)
			f.source = passwordSources[trust.SourceIdentity]
		}, fieldTLS, false},
		{"project", nil, func(_ *App, f *connForm) { f.project = nil }, fieldProject, true},
		{"variable not allowed", nil, func(_ *App, f *connForm) { f.source, f.cfg.PasswordEnv = passwordSources[trust.SourceEnv], "HOME" }, fieldPassword, false},
		{"color", nil, func(_ *App, f *connForm) { f.cfg.Color = "red" }, fieldColor, false},
		{"command unreadable", nil, func(_ *App, f *connForm) {
			f.source, f.cfg.PasswordCommand = passwordSources[trust.SourceCommand], `op read "x`
		}, fieldPassword, false},
		{"SSH command unreadable", nil, func(_ *App, f *connForm) {
			ssh(f)
			f.sshSource, f.cfg.SSH.PasswordCommand = sshSources[1], `op read "x`
		}, fieldSSHSecret, false},
		{"sentinel password without keychain", noKeychain{storetest.MemorySecrets()}, func(a *App, f *connForm) {
			f.syncEngineChoice(db.Redis)
			f.redisMode, f.cfg.Redis.Master = slices.Index(redisModes, db.RedisSentinel), "m"
			f.cfg.Redis.SentinelPassword = "s"
		}, fieldSentinelPassword, false},
		{"proxy password without keychain", noKeychain{storetest.MemorySecrets()}, func(_ *App, f *connForm) {
			f.proxy, f.cfg.Proxy.Host, f.proxyPort, f.cfg.Proxy.Password = 1, "proxy", "1080", "p"
		}, fieldProxyPassword, false},
		{"ID", nil, func(a *App, f *connForm) {
			cn := addConn(a, db.Config{ID: "c", Name: "c", Engine: db.Postgres, Host: "localhost", Env: db.Development})
			a.openConnForm(cn)
			*f = *a.dialogSlots.connForm.Peek()
			a.dialogSlots.connForm.Set(f)
			f.id = "Bad ID"
		}, fieldID, false},
		{"environment", nil, func(_ *App, f *connForm) { f.cfg.Host, f.envChosen = "db.example.com", false }, fieldEnvironment, false},
		{"project file changed", nil, func(a *App, f *connForm) {
			os.WriteFile(filepath.Join(f.project.Dir, project.File), []byte(`{"connections": []}`), 0o644)
		}, fieldNone, false},
		{"keychain refuses", failingSecrets{storetest.MemorySecrets(), errors.New("the keychain is locked")}, func(_ *App, f *connForm) {
			f.cfg.Password = "pw"
		}, fieldNone, false},
	} {
		var a *App
		if c.secrets != nil {
			a = newTestAppOn(t, c.secrets)
		} else {
			a = newTestApp(t)
		}
		tt := testutil.NewTester(t, a.viewMain, 1200, 840)
		a.openConnForm(nil)
		f := a.dialogSlots.connForm.Peek()
		f.cfg.Name, f.cfg.Host, f.envChosen = "c", "localhost", true
		c.set(a, f)
		f.initSSHChips()
		f.sync()
		tt.Frame()
		f.saveConnForm(a, false)
		if f.err == "" || f.errField != c.want {
			t.Errorf("%s: refused %q about field %d, want %d", c.name, f.err, f.errField, c.want)
			continue
		}
		f.optionsOpen = true
		f.sync()
		tt.Frame()
		shown := 0
		for _, text := range tt.Texts() {
			if text == f.err || text == sentence(f.err) {
				shown++
			}
		}
		if shown != 1 || f.errShown != (c.want != fieldNone && !c.line) {
			t.Errorf("%s: %q shown %d times, under its field %v: %q", c.name, f.err, shown, f.errShown, tt.Texts())
		}
	}
}

// Stop ends a running test at once: the test says it stopped, with no
// error, and what the connect says later is dropped.
func TestTestStops(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var held []net.Conn
	var mu sync.Mutex
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c) // accepted, never answered
			mu.Unlock()
		}
	}()
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			c.Close()
		}
	}()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.cfg.Name, f.cfg.Host, f.port, f.envChosen = "c", "127.0.0.1", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port), true
	f.tls = tlsLabels[db.TLSDisable]
	f.sync()
	tt.Frame()
	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the server stage", func() bool { return f.testing && f.testStage == db.StageServer })
	if f.testStarted[db.StageSecrets].IsZero() || f.testStarted[db.StageServer].IsZero() {
		t.Fatalf("stages started %v", f.testStarted)
	}
	tt.Advance(time.Second)
	if err := tt.Click("Stop"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	tt.Frame()
	if f.testing || !f.testStopped || f.testResult != "" || !tt.HasText("Stopped") {
		t.Fatalf("after Stop: testing %v, stopped %v, result %q: %q", f.testing, f.testStopped, f.testResult, tt.Texts())
	}
	for range 10 {
		tt.Advance(50 * time.Millisecond)
	}
	if f.testResult != "" || testutil.HasTextContaining(tt, "Failed") || testutil.HasTextContaining(tt, "canceled") {
		t.Fatalf("a stopped test reported %q: %q", f.testResult, tt.Texts())
	}
}

// A change to what the form holds drops a test's result: the panel says
// it was not tested since.
func TestTestResultResetsOnChange(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	f.testResult, f.testOK = "Connected to PostgreSQL 17.2 in 4ms", true
	f.bump()
	tt.Frame()
	if !tt.HasText("Connected") || !tt.HasText("Test Again") {
		t.Fatalf("the result is not shown: %q", tt.Texts())
	}
	f.cfg.Host = "db2"
	f.sync()
	tt.Frame()
	if f.testResult != "" || !f.testStale || !tt.HasText("Not tested since the last change") || tt.HasText("Connected") {
		t.Fatalf("after a change: result %q, stale %v: %q", f.testResult, f.testStale, tt.Texts())
	}
	// Nothing changes on a frame alone.
	f.testResult, f.testOK = "dial tcp: refused", false
	f.bump()
	tt.Frame()
	tt.Frame()
	if f.testResult == "" {
		t.Fatal("a frame dropped the result")
	}
}

// A new connection to another machine shows no environment chosen, says
// to choose one, and has no color band; config() still says development,
// which a save refuses. Choosing one, even the one config() gave, ends it.
func TestEnvironmentUnchosenShown(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)
	if f.environmentUnchosen(ptr(f.config())) {
		t.Fatal("a local connection asks for its environment")
	}
	f.cfg.Host = "db.example.com"
	f.sync()
	tt.Frame()
	for _, e := range db.Environments() {
		if r, ok := tt.AccessByRole(ui.RoleRadio, e.Label()); !ok || r.Checked {
			t.Errorf("%s: found %v, chosen %v", e.Label(), ok, r.Checked)
		}
	}
	track, _ := tt.AccessByRole(ui.RoleRadioGroup, "Environment")
	if !tt.HasText("choose one") || !strings.Contains(track.Description, "Choose one. It sets how carefully statements run on db.example.com:5432.") || !tt.HasText("PostgreSQL · environment not chosen") {
		t.Fatalf("no call to choose: %+v %q", track, tt.Texts())
	}
	if got := f.config().Env; got != db.Development {
		t.Fatalf("config() gives %s", got)
	}
	testutil.Snapshot(t, tt, "connection-sheet-remote-unchosen")
	if err := tt.Click("Development"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if r, _ := tt.AccessByRole(ui.RoleRadio, "Development"); !f.envChosen || !r.Checked || tt.HasText("Choose one.") {
		t.Fatalf("after choosing: chosen %v, checked %v", f.envChosen, r.Checked)
	}
}

// Clicking environment choices repeatedly or moving with the arrow keys updates
// the connection form's selected environment and radio state.
func TestEnvironmentChoiceSwitchesRepeatedly(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt, f := openSheet(t, a, 1200, 840, nil)

	clickAndCheck := func(label string, want db.Environment) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %s: %v", label, err)
		}
		tt.Frame()
		if got := f.config().Env; got != want {
			t.Fatalf("after clicking %s: config().Env = %s, want %s (envChosen=%v)", label, got, want, f.envChosen)
		}
		if r, ok := tt.AccessByRole(ui.RoleRadio, label); !ok || !r.Checked {
			t.Fatalf("after clicking %s: radio ok=%v checked=%v", label, ok, r.Checked)
		}
	}

	clickAndCheck("Staging", db.Staging)
	clickAndCheck("Production", db.Production)
	clickAndCheck("Development", db.Development)
	clickAndCheck("Production", db.Production)

	// Arrow keys in the radio group also switch environment after one is chosen.
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if got := f.config().Env; got != db.Staging {
		t.Fatalf("after KeyLeft from Production: config().Env = %s, want staging", got)
	}
}

// Clicking environment choices in the storage credential sheet updates the
// credential's environment.
func TestStorageSheetEnvironmentChoiceSwitches(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 800)
	s := newSheet(t, a, tt)
	if err := tt.Click("Production"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := s.credential().Env; got != db.Production {
		t.Fatalf("storage sheet after clicking Production: got %s, want production", got)
	}
	if err := tt.Click("Staging"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := s.credential().Env; got != db.Staging {
		t.Fatalf("storage sheet after clicking Staging: got %s, want staging", got)
	}
}

func ptr[T any](v T) *T { return &v }
