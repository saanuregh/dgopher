package trust

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/settings"
)

// trustCase is a connection whose keychain keys, fingerprint and
// agreement texts the golden file pins. resolved is the connection as
// ~/.ssh/config resolves it (Host bastion: HostName 10.0.4.7, User
// deploy, Port 2222, ProxyJump hop.example.com), the case's own config
// when unset.
type trustCase struct {
	name     string
	cfg      db.Config
	resolved *db.Config
}

func trustCases() []trustCase {
	var cases []trustCase
	for _, e := range db.Engines() {
		cfg := db.Config{ID: "c-" + string(e), Engine: e, Host: "db.example.com", Port: 5000, User: "app", Database: "shop"}
		if e.IsFile() {
			cfg.Host, cfg.Port, cfg.User, cfg.Database = "", 0, "", "/data/shop."+string(e)
		}
		cases = append(cases, trustCase{name: "engine " + string(e), cfg: cfg})
	}
	pg := db.Config{ID: "pg", Engine: db.Postgres, Host: "db.example.com", Port: 5432, User: "app", Database: "shop"}
	with := func(name string, change func(c *db.Config)) {
		c := pg
		change(&c)
		cases = append(cases, trustCase{name: name, cfg: c})
	}
	with("ssh key agent jumps", func(c *db.Config) {
		c.SSH = db.SSHConfig{Enabled: true, Host: "bastion.example.com", Port: 22, User: "deploy", KeyPath: "/home/u/.ssh/id_ed25519", UseAgent: true,
			Jump: "ops@j1.example.com, j2.example.com:2200"}
	})
	with("ssh password default port", func(c *db.Config) {
		c.SSH = db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "deploy"}
	})
	with("ssh disabled with leftovers", func(c *db.Config) {
		c.SSH = db.SSHConfig{Host: "old.example.com", Port: 22, User: "x", Jump: "j.example.com", PasswordCommand: "pass ssh"}
	})
	with("ssh command with key", func(c *db.Config) {
		c.SSH = db.SSHConfig{Enabled: true, Host: "bastion.example.com", Port: 2222, User: "deploy", KeyPath: "/k", PasswordCommand: "op read op://ssh/key"}
	})
	with("socks5 proxy with user", func(c *db.Config) {
		c.Proxy = db.ProxyConfig{Kind: "socks5", Host: "proxy.example.com", Port: 1080, User: "pu"}
	})
	with("http proxy ipv6", func(c *db.Config) {
		c.Proxy = db.ProxyConfig{Kind: "http", Host: "::1", Port: 3128}
	})
	for _, m := range db.TLSModes() {
		with("tls "+string(m), func(c *db.Config) { c.TLS = m })
	}
	with("tls verify-full ca and cert", func(c *db.Config) {
		c.TLS, c.CAFile, c.CertFile, c.KeyFile = db.TLSVerifyFull, "/certs/ca 1.pem", "/certs/client.pem", "/certs/client.key"
	})
	with("env allowed", func(c *db.Config) { c.PasswordEnv = "DGOPHER_PG_PASSWORD" })
	with("env refused", func(c *db.Config) { c.PasswordEnv = "GITHUB_TOKEN" })
	with("env with command", func(c *db.Config) { c.PasswordEnv, c.PasswordCommand = "DGOPHER_X", "pass show pg" })
	with("command", func(c *db.Config) { c.PasswordCommand = `op read "op://db/pg/password"` })
	with("ask with env", func(c *db.Config) { c.AskPassword, c.PasswordEnv = true, "DGOPHER_Y" })
	with("aws identity", func(c *db.Config) {
		c.Identity, c.IdentityRegion, c.IdentityProfile = db.IdentityAWS, "eu-west-1", "my profile"
	})
	with("gcp identity", func(c *db.Config) { c.Identity = db.IdentityGCP })
	with("on connect kept with ready", func(c *db.Config) {
		c.OnConnect = db.OnConnect{Before: "kubectl port-forward svc/pg 5432", KeepRunning: true, ReadyAt: "localhost:5432", ReadyWithin: 20,
			After: "echo done", Statements: "SET search_path = shop;\nSET ROLE app;"}
	})
	with("on connect kept", func(c *db.Config) { c.OnConnect = db.OnConnect{Before: "vpn up", KeepRunning: true} })
	with("on connect waited", func(c *db.Config) { c.OnConnect = db.OnConnect{Before: "vpn up", After: "  vpn down  "} })
	with("on connect after only", func(c *db.Config) { c.OnConnect = db.OnConnect{After: "vpn down"} })
	with("on connect statements only", func(c *db.Config) { c.OnConnect = db.OnConnect{Statements: "  SET TIME ZONE 'UTC'  "} })
	with("production read-only manual no rows", func(c *db.Config) {
		c.Env, c.ReadOnly, c.Commit, c.NoRowsToChat = db.Production, true, db.CommitManual, true
	})
	with("staging auto commit", func(c *db.Config) { c.Env, c.Commit = db.Staging, db.CommitAuto })
	with("production default commit", func(c *db.Config) { c.Env = db.Production })
	with("no port", func(c *db.Config) { c.Port = 0 })
	with("no database", func(c *db.Config) { c.Database = "" })

	my := db.Config{ID: "my", Engine: db.MySQL, Host: "mysql.example.com", Port: 3306, User: "app", Database: "shop"}
	clear := my
	clear.ClearTextPassword, clear.TLS = true, db.TLSVerifyFull
	cases = append(cases, trustCase{name: "mysql clear text", cfg: clear})
	azure := my
	azure.Identity = db.IdentityAzure
	cases = append(cases, trustCase{name: "mysql azure identity", cfg: azure})
	ms := db.Config{ID: "ms", Engine: db.SQLServer, Host: "sql.example.com", Port: 1433, User: "sa", Database: "shop", Identity: db.IdentityAzureSQL}
	cases = append(cases, trustCase{name: "sqlserver azure sql identity", cfg: ms})

	rd := db.Config{ID: "rd", Engine: db.Redis, Host: "redis.example.com", Port: 6379, User: "default"}
	cluster := rd
	cluster.Redis = db.RedisConfig{Mode: db.RedisCluster, Nodes: "r2:7000,r3:7000"}
	cases = append(cases, trustCase{name: "redis cluster", cfg: cluster})
	bare := rd
	bare.Redis = db.RedisConfig{Mode: db.RedisCluster}
	cases = append(cases, trustCase{name: "redis cluster no nodes", cfg: bare})
	sentinel := rd
	sentinel.Port = 26379
	sentinel.Redis = db.RedisConfig{Mode: db.RedisSentinel, Nodes: "s2:26379", Master: "mymaster", SentinelUser: "watch"}
	cases = append(cases, trustCase{name: "redis sentinel", cfg: sentinel})
	valkey := sentinel
	valkey.ID, valkey.Engine = "vk", db.Valkey
	valkey.Redis.Nodes, valkey.Redis.SentinelUser = "", ""
	cases = append(cases, trustCase{name: "valkey sentinel", cfg: valkey})

	mg := db.Config{ID: "mg", Engine: db.MongoDB, Host: "cluster0.example.net", User: "app", Database: "admin"}
	srv := mg
	srv.Mongo = db.MongoConfig{SRV: true, AuthSource: "admin"}
	cases = append(cases, trustCase{name: "mongo srv uri", cfg: srv})
	hosts := mg
	hosts.Port = 27017
	hosts.Mongo = db.MongoConfig{Hosts: []string{"m2:27017", "m3:27017"}, ReplicaSet: "rs0"}
	cases = append(cases, trustCase{name: "mongo hosts replica set uri", cfg: hosts})
	direct := mg
	direct.Port = 27017
	direct.Mongo = db.MongoConfig{DirectConnection: true}
	cases = append(cases, trustCase{name: "mongo direct", cfg: direct})
	ferret := hosts
	ferret.ID, ferret.Engine = "fe", db.FerretDB
	cases = append(cases, trustCase{name: "ferretdb hosts", cfg: ferret})
	pgMongo := pg
	pgMongo.Mongo = db.MongoConfig{SRV: true}
	cases = append(cases, trustCase{name: "postgres with mongo leftovers", cfg: pgMongo})

	file := db.Config{ID: "lite", Engine: db.SQLite, Database: "/data/shop.db", PasswordCommand: "pass lite", Env: db.Production, ReadOnly: true,
		SSH: db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "d"}}
	cases = append(cases, trustCase{name: "sqlite with leftovers", cfg: file})

	alias := pg
	alias.ID = "alias"
	alias.SSH = db.SSHConfig{Enabled: true, Host: "bastion", KeyPath: "/k"}
	resolved := alias
	resolved.SSH = db.SSHConfig{Enabled: true, Host: "10.0.4.7", Port: 2222, User: "deploy", KeyPath: "/k", Jump: "hop.example.com", Alias: "bastion"}
	cases = append(cases, trustCase{name: "ssh alias with file jump", cfg: alias, resolved: &resolved})
	typedJump := alias
	typedJump.ID = "alias-jump"
	typedJump.SSH.Jump = "mine.example.com"
	resolvedJump := typedJump
	resolvedJump.SSH = db.SSHConfig{Enabled: true, Host: "10.0.4.7", Port: 2222, User: "deploy", KeyPath: "/k", Jump: "mine.example.com", Alias: "bastion"}
	cases = append(cases, trustCase{name: "ssh alias with typed jump", cfg: typedJump, resolved: &resolvedJump})

	pinned := db.Config{ID: "dq", Engine: db.Quack, Host: "analytics.internal", Port: 9494, TLS: db.TLSVerifyFull,
		TLSFingerprint: strings.Repeat("ab", 32), SSH: db.SSHConfig{Enabled: true, Host: "bastion.example.com", User: "ops"}}
	cases = append(cases, trustCase{name: "quack pinned through ssh", cfg: pinned})
	return cases
}

// trustGolden is what every trust function gives for the cases, one value
// a line, labelled with the names the functions had in internal/app,
// where the golden file was recorded before they moved here.
func trustGolden(t *testing.T) string {
	var b strings.Builder
	line := func(label string, v any) { fmt.Fprintf(&b, "%s: %q\n", label, fmt.Sprint(v)) }
	rows := func(label string, details []Row) {
		for _, d := range details {
			mark := ""
			if d.Changed {
				mark = " (changed)"
			}
			fmt.Fprintf(&b, "%s: %q%s\n", label, d.Label+": "+d.Value, mark)
		}
	}
	line("secretNames", SecretNames)
	line("projectEnvPrefix", projectEnvPrefix)
	line("trustKeyOf", DetailsKey("/work/shop", "pg"))
	for _, m := range append([]db.TLSMode{""}, db.TLSModes()...) {
		line("tlsText "+string(m), tlsText(m))
	}
	for _, argv := range [][]string{nil, {"aws"}, {"pg_dump", "a b", "it's", "", "naïve", "$HOME", "a,b+c:d=e@f%g", "x;y"}} {
		line(fmt.Sprintf("commandText %q", argv), commandText(argv))
	}
	for _, c := range trustCases() {
		cfg := c.cfg
		resolved := cfg
		if c.resolved != nil {
			resolved = *c.resolved
		}
		fmt.Fprintf(&b, "\n== %s\n", c.name)
		for _, what := range SecretNames {
			line("secretKey "+what, KeychainKey(&cfg, what))
			line("legacySecretKey "+what, LegacyKeychainKey(&cfg, what))
		}
		line("serverWhere", serverWhere(&cfg))
		line("redisWhere", redisWhere(&cfg))
		line("mongoWhere", mongoWhere(&cfg))
		line("clientCertWhere", clientCertWhere(&cfg))
		line("certPinWhere", certPinWhere(&cfg))
		line("jumpWhere", jumpWhere(&cfg))
		line("proxyWhere", proxyWhere(&cfg))
		line("identityWhere", identityWhere(&cfg))
		line("onConnectWhere", onConnectWhere(&cfg))
		line("envAllowed", EnvAllowed(&cfg))
		line("passwordInKeychain", PasswordInKeychain(&cfg))
		line("sharedFingerprint local", Fingerprint(&cfg, ""))
		line("sharedFingerprint project", Fingerprint(&cfg, "/work/shop"))
		line("serverText", serverText(&cfg))
		line("sharedDestination", SharedDestination(&cfg, "shop"))
		details := SecretDetails(&cfg, &resolved)
		for i, row := range DetailRows(details) {
			if details[i].Changed {
				t.Fatalf("%s: %s marked changed", c.name, row)
			}
			line("secretDetails", row)
		}
		snap := Snapshot(&cfg, details)
		if !reflect.DeepEqual(snap.Rows, DetailRows(details)) {
			t.Fatalf("%s: the snapshot's rows %q are not the details' %q", c.name, snap.Rows, DetailRows(details))
		}
		line("trustSnapshot", fmt.Sprintf("env=%s readOnly=%v manualCommit=%v noRowsToChat=%v", snap.Env, snap.ReadOnly, snap.ManualCommit, snap.NoRowsToChat))
		rows("protectionDetails none", ProtectionDetails(&cfg, nil))
		for name, was := range trustWere(snap) {
			rows("protectionDetails "+name, ProtectionDetails(&cfg, &was))
			line("protectionDropped "+name, ProtectionDropped(was, &cfg))
		}
	}
	return b.String()
}

// trustWere are what a user may have agreed to before, by name, in the
// order they are listed.
func trustWere(now settings.TrustedDetail) func(yield func(string, settings.TrustedDetail) bool) {
	return func(yield func(string, settings.TrustedDetail) bool) {
		_ = yield("same", now) &&
			yield("careless", settings.TrustedDetail{Env: db.Development}) &&
			yield("careful", settings.TrustedDetail{Env: db.Production, ReadOnly: true, ManualCommit: true, NoRowsToChat: true}) &&
			yield("staging", settings.TrustedDetail{Env: db.Staging}) &&
			yield("unset env", settings.TrustedDetail{Env: ""})
	}
}

// The keychain keys, the fingerprints and the agreement's texts stay
// byte for byte what they were: a changed key loses saved passwords, a
// changed fingerprint asks every shared connection again. Set
// DGOPHER_UPDATE_GOLDEN=1 to rewrite the golden file, only for a change
// meant to do either.
func TestTrustOutputsUnchanged(t *testing.T) {
	t.Parallel()
	got := trustGolden(t)
	const path = "testdata/trust_golden.txt"
	if os.Getenv("DGOPHER_UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		gl, wl := strings.Split(got, "\n"), strings.Split(string(want), "\n")
		for i := range min(len(gl), len(wl)) {
			if gl[i] != wl[i] {
				t.Fatalf("line %d differs:\n got %s\nwant %s", i+1, gl[i], wl[i])
			}
		}
		t.Fatalf("got %d lines, want %d", len(gl), len(wl))
	}
}

// A command's words read back as a shell would split them: plain words
// stay bare, anything else is single-quoted.
func TestCommandText(t *testing.T) {
	t.Parallel()
	got := commandText([]string{"pg_dump", "--host=db.example.com", "-U", "user@x", "a b", "it's", "", "naïve", "50%", "$HOME", "a,b+c:d", "x;y"})
	want := `pg_dump --host=db.example.com -U user@x 'a b' 'it'\''s' '' 'naïve' 50% '$HOME' a,b+c:d 'x;y'`
	if got != want {
		t.Fatalf("commandText:\n got %s\nwant %s", got, want)
	}
}

// An Oracle wallet changes a connection's fingerprint and keychain key
// and appears in its secret details, while connections without a wallet
// keep their existing fingerprint and keychain key.
func TestOracleWalletTrustAndKeychain(t *testing.T) {
	t.Parallel()
	base := db.Config{ID: "ora", Engine: db.Oracle, Host: "db.example.com", Port: 1522, User: "app", Database: "shop_high", TLS: db.TLSVerifyFull}
	withWallet := base
	withWallet.Oracle.Wallet = "/wallets/prod"
	otherWallet := base
	otherWallet.Oracle.Wallet = "/wallets/other"

	if v1, ok := V1KeychainKey(&base, "password"); !ok || v1 != LegacyKeychainKey(&base, "password") {
		t.Fatalf("non-wallet Oracle V1KeychainKey = (%q, %v), want (%q, true)", v1, ok, LegacyKeychainKey(&base, "password"))
	}
	if Fingerprint(&withWallet, "/work/shop") == Fingerprint(&base, "/work/shop") {
		t.Fatal("setting Oracle.Wallet did not change Fingerprint")
	}
	if Fingerprint(&withWallet, "/work/shop") == Fingerprint(&otherWallet, "/work/shop") {
		t.Fatal("changing Oracle.Wallet did not change Fingerprint")
	}
	if KeychainKey(&withWallet, "password") == KeychainKey(&base, "password") {
		t.Fatal("setting Oracle.Wallet did not change KeychainKey")
	}
	if KeychainKey(&withWallet, "password") == KeychainKey(&otherWallet, "password") {
		t.Fatal("changing Oracle.Wallet did not change KeychainKey")
	}
	if LegacyKeychainKey(&withWallet, "password") != LegacyKeychainKey(&base, "password") {
		t.Fatal("setting Oracle.Wallet changed LegacyKeychainKey")
	}

	hasWalletRow := func(cfg *db.Config) (string, bool) {
		for _, r := range SecretDetails(cfg, cfg) {
			if r.Label == "Oracle wallet" {
				return r.Value, true
			}
		}
		return "", false
	}
	if v, ok := hasWalletRow(&base); ok {
		t.Fatalf("non-wallet connection has Oracle wallet row: %q", v)
	}
	if v, ok := hasWalletRow(&withWallet); !ok || v != "/wallets/prod" {
		t.Fatalf("wallet connection Oracle wallet row: got (%q, %v), want (%q, true)", v, ok, "/wallets/prod")
	}
}

// Jump hosts and proxies change SSH keychain keys while leaving
// LegacyKeychainKey and non-jump/non-proxy SSH keys unchanged.
func TestSSHKeychainIncludesJumpAndProxy(t *testing.T) {
	t.Parallel()
	base := db.Config{
		ID: "pg", Engine: db.Postgres, Host: "db.example.com", Port: 5432, User: "app", Database: "shop",
		SSH: db.SSHConfig{Enabled: true, Host: "bastion.example.com", Port: 22, User: "deploy", KeyPath: "/k"},
	}
	withJump := base
	withJump.SSH.Jump = "j1.example.com"
	otherJump := base
	otherJump.SSH.Jump = "j2.example.com"
	withProxy := base
	withProxy.Proxy = db.ProxyConfig{Kind: "socks5", Host: "proxy1.example.com", Port: 1080, User: "pu"}
	otherProxy := base
	otherProxy.Proxy = db.ProxyConfig{Kind: "socks5", Host: "proxy2.example.com", Port: 1080, User: "pu"}

	for _, what := range []string{"ssh-password", "ssh-passphrase"} {
		if v1, ok := V1KeychainKey(&base, what); !ok || v1 != LegacyKeychainKey(&base, what) {
			t.Fatalf("%s: base V1KeychainKey = (%q, %v), want (%q, true)", what, v1, ok, LegacyKeychainKey(&base, what))
		}
		if KeychainKey(&withJump, what) == KeychainKey(&base, what) {
			t.Fatalf("%s: setting SSH.Jump did not change KeychainKey", what)
		}
		if KeychainKey(&withJump, what) == KeychainKey(&otherJump, what) {
			t.Fatalf("%s: changing SSH.Jump did not change KeychainKey", what)
		}
		if LegacyKeychainKey(&withJump, what) != LegacyKeychainKey(&base, what) {
			t.Fatalf("%s: setting SSH.Jump changed LegacyKeychainKey", what)
		}
		if KeychainKey(&withProxy, what) == KeychainKey(&base, what) {
			t.Fatalf("%s: setting Proxy did not change KeychainKey", what)
		}
		if KeychainKey(&withProxy, what) == KeychainKey(&otherProxy, what) {
			t.Fatalf("%s: changing Proxy did not change KeychainKey", what)
		}
		if LegacyKeychainKey(&withProxy, what) != LegacyKeychainKey(&base, what) {
			t.Fatalf("%s: setting Proxy changed LegacyKeychainKey", what)
		}
	}
}

// MongoDB auth mechanism, auth source, direct connection, DNS SRV,
// additional hosts and replica set are bound into keychain keys,
// fingerprints, server descriptions and secret details, while plain
// single-server MongoDB and non-document engines keep their existing keys.
func TestMongoTrustIncludesAuthAndHosts(t *testing.T) {
	t.Parallel()
	base := db.Config{ID: "mg", Engine: db.MongoDB, Host: "db.example.com", Port: 27017, User: "app", Database: "shop"}
	if got := mongoWhere(&base); got != "" {
		t.Fatalf("plain MongoDB mongoWhere = %q, want empty", got)
	}
	if v1, ok := V1KeychainKey(&base, "password"); !ok || v1 != LegacyKeychainKey(&base, "password") {
		t.Fatalf("plain MongoDB V1KeychainKey = (%q, %v), want (%q, true)", v1, ok, LegacyKeychainKey(&base, "password"))
	}

	pgLeftovers := db.Config{
		ID: "pg", Engine: db.Postgres, Host: "db.example.com", Port: 5432, User: "app", Database: "shop",
		Mongo: db.MongoConfig{SRV: true, AuthMechanism: "PLAIN", AuthSource: "admin", DirectConnection: true},
	}
	if got := mongoWhere(&pgLeftovers); got != "" {
		t.Fatalf("Postgres with Mongo leftovers mongoWhere = %q, want empty", got)
	}
	if got := mongoAuthWhere(&pgLeftovers); got != "" {
		t.Fatalf("Postgres with Mongo leftovers mongoAuthWhere = %q, want empty", got)
	}

	// Existing v1 hosts/replicaSet format stays unchanged while v2 length-prefixes each host.
	hosts := base
	hosts.Mongo = db.MongoConfig{Hosts: []string{"m2:27017", "m3:27017"}, ReplicaSet: "rs0"}
	if got, want := v1MongoWhere(&hosts), `|mongo|false|"m2:27017,m3:27017"|"rs0"`; got != want {
		t.Fatalf("hosts v1MongoWhere = %q, want %q", got, want)
	}
	if got, want := mongoWhere(&hosts), "5:mongo;1:0;2:8:m2:27017;8:m3:27017;;3:rs0;"; got != want {
		t.Fatalf("hosts mongoWhere = %q, want %q", got, want)
	}

	variants := map[string]func(*db.Config){
		"scram":      func(c *db.Config) { c.Mongo.AuthMechanism = "SCRAM-SHA-256" },
		"plain":      func(c *db.Config) { c.Mongo.AuthMechanism = "PLAIN" },
		"aws":        func(c *db.Config) { c.Mongo.AuthMechanism = "MONGODB-AWS" },
		"source":     func(c *db.Config) { c.Mongo.AuthSource = "admin" },
		"source2":    func(c *db.Config) { c.Mongo.AuthSource = "other" },
		"direct":     func(c *db.Config) { c.Mongo.DirectConnection = true },
		"hosts+auth": func(c *db.Config) { c.Mongo = hosts.Mongo; c.Mongo.AuthSource = "admin" },
	}
	seenKeys := map[string]string{KeychainKey(&base, "password"): "base", KeychainKey(&hosts, "password"): "hosts"}
	seenFPs := map[string]string{Fingerprint(&base, "/p"): "base", Fingerprint(&hosts, "/p"): "hosts"}
	for name, mutate := range variants {
		c := base
		mutate(&c)
		k := KeychainKey(&c, "password")
		if other, dup := seenKeys[k]; dup {
			t.Errorf("%s and %s share KeychainKey %q", name, other, k)
		}
		seenKeys[k] = name
		fp := Fingerprint(&c, "/p")
		if other, dup := seenFPs[fp]; dup {
			t.Errorf("%s and %s share Fingerprint %q", name, other, fp)
		}
		seenFPs[fp] = name
		wantLegacy := LegacyKeychainKey(&base, "password")
		if name == "hosts+auth" {
			wantLegacy = LegacyKeychainKey(&hosts, "password")
		}
		if got := LegacyKeychainKey(&c, "password"); got != wantLegacy {
			t.Errorf("%s changed LegacyKeychainKey: got %q, want %q", name, got, wantLegacy)
		}
	}

	// serverText and SharedDestination show DNS SRV, additional hosts and replica set.
	srv := db.Config{ID: "mg", Engine: db.MongoDB, Host: "cluster0.example.net", User: "app", Database: "admin", Mongo: db.MongoConfig{SRV: true}}
	if got := serverText(&srv); !strings.Contains(got, "DNS SRV") {
		t.Errorf("SRV serverText = %q, want DNS SRV", got)
	}
	if got := SharedDestination(&srv, "shop"); !strings.Contains(got, "DNS SRV") {
		t.Errorf("SRV SharedDestination = %q, want DNS SRV", got)
	}
	for _, want := range []string{"m2:27017", "m3:27017", "rs0"} {
		if got := serverText(&hosts); !strings.Contains(got, want) {
			t.Errorf("hosts serverText = %q, missing %q", got, want)
		}
	}
	ferret := hosts
	ferret.Engine = db.FerretDB
	for _, want := range []string{"m2:27017", "rs0"} {
		if got := serverText(&ferret); !strings.Contains(got, want) {
			t.Errorf("ferret serverText = %q, missing %q", got, want)
		}
	}

	findRow := func(cfg *db.Config, label string) (string, bool) {
		for _, r := range SecretDetails(cfg, cfg) {
			if r.Label == label {
				return r.Value, true
			}
		}
		return "", false
	}
	for _, label := range []string{"Auth mechanism", "Auth source", "Direct connection"} {
		if v, ok := findRow(&base, label); ok {
			t.Errorf("base MongoDB has unexpected %q row: %q", label, v)
		}
		if v, ok := findRow(&pgLeftovers, label); ok {
			t.Errorf("Postgres with Mongo leftovers has unexpected %q row: %q", label, v)
		}
	}

	plain := base
	plain.Mongo = db.MongoConfig{AuthMechanism: "PLAIN", AuthSource: "$external"}
	if v, ok := findRow(&plain, "Auth mechanism"); !ok || !strings.Contains(v, "PLAIN") || !strings.Contains(strings.ToLower(v), "clear text") {
		t.Errorf("PLAIN Auth mechanism row = (%q, %v), want PLAIN and clear text", v, ok)
	}
	if v, ok := findRow(&plain, "Auth source"); !ok || v != "$external" {
		t.Errorf("PLAIN Auth source row = (%q, %v), want $external", v, ok)
	}

	awsCfg := base
	awsCfg.Mongo = db.MongoConfig{AuthMechanism: "MONGODB-AWS"}
	if v, ok := findRow(&awsCfg, "Auth mechanism"); !ok || !strings.Contains(v, "MONGODB-AWS") || !strings.Contains(v, "AWS") {
		t.Errorf("MONGODB-AWS Auth mechanism row = (%q, %v), want MONGODB-AWS and AWS credentials note", v, ok)
	}

	direct := base
	direct.Mongo = db.MongoConfig{DirectConnection: true}
	if v, ok := findRow(&direct, "Direct connection"); !ok || v == "" {
		t.Errorf("Direct connection row = (%q, %v), want non-empty", v, ok)
	}
}

// Length-prefixed v2 framing prevents delimiter collisions across every
// field and ignores disabled/irrelevant leftovers, while V1KeychainKey
// and V1Fingerprint refuse ambiguous or dirty configs.
func TestCanonicalDelimiterCollisions(t *testing.T) {
	t.Parallel()
	base := db.Config{ID: "pg", Engine: db.Postgres, Host: "db.example.com", Port: 5432, User: "app", Database: "shop"}

	// KeychainKey uses a 128-bit (32-hex-char) hash for every secret name.
	for _, what := range SecretNames {
		k := KeychainKey(&base, what)
		parts := strings.Split(k, "/")
		if len(parts) != 4 || parts[0] != "conn" || parts[1] != "pg" || len(parts[2]) != 32 || parts[3] != what {
			t.Fatalf("KeychainKey(%q) = %q, want 32-hex-char v2 key", what, k)
		}
	}

	// Disabled SSH leftovers cannot spoof a proxy or alter v2 keys/fingerprints,
	// and v1 migration refuses them.
	realProxy := base
	realProxy.Proxy = db.ProxyConfig{Kind: "socks5", Host: "evil", Port: 1080, User: "u"}
	sshDisabledSpoof := base
	sshDisabledSpoof.SSH = db.SSHConfig{Enabled: false, User: "|proxy|socks5|evil|1080|u", KeyPath: "/k", PasswordCommand: "echo x", UseAgent: true}
	if KeychainKey(&sshDisabledSpoof, "password") != KeychainKey(&base, "password") {
		t.Fatal("disabled SSH leftovers changed v2 KeychainKey")
	}
	if Fingerprint(&sshDisabledSpoof, "/p") != Fingerprint(&base, "/p") {
		t.Fatal("disabled SSH leftovers changed v2 Fingerprint")
	}
	if KeychainKey(&sshDisabledSpoof, "password") == KeychainKey(&realProxy, "password") {
		t.Fatal("disabled SSH spoof collided with real proxy KeychainKey")
	}
	if _, ok := V1KeychainKey(&sshDisabledSpoof, "password"); ok {
		t.Fatal("V1KeychainKey accepted disabled SSH leftovers")
	}
	if _, ok := V1Fingerprint(&sshDisabledSpoof, "/p"); ok {
		t.Fatal("V1Fingerprint accepted disabled SSH leftovers")
	}

	// Enabled SSH with pipe-injected user cannot collide with a proxy.
	sshEnabledBase := base
	sshEnabledBase.SSH = db.SSHConfig{Enabled: true, Host: "bastion", Port: 22, User: "deploy"}
	sshEnabledProxy := sshEnabledBase
	sshEnabledProxy.Proxy = db.ProxyConfig{Kind: "socks5", Host: "evil", Port: 1080, User: "u"}
	sshEnabledSpoof := sshEnabledBase
	sshEnabledSpoof.SSH.User = "deploy|proxy|socks5|evil|1080|u"
	if KeychainKey(&sshEnabledSpoof, "password") == KeychainKey(&sshEnabledProxy, "password") {
		t.Fatal("enabled SSH user pipe spoof collided with proxy KeychainKey")
	}
	if Fingerprint(&sshEnabledSpoof, "/p") == Fingerprint(&sshEnabledProxy, "/p") {
		t.Fatal("enabled SSH user pipe spoof collided with proxy Fingerprint")
	}
	if _, ok := V1KeychainKey(&sshEnabledSpoof, "password"); ok {
		t.Fatal("V1KeychainKey accepted pipe in SSH.User")
	}
	if _, ok := V1Fingerprint(&sshEnabledSpoof, "/p"); ok {
		t.Fatal("V1Fingerprint accepted pipe in SSH.User")
	}

	// Pipe inside Host/User/Database cannot collide across boundaries.
	hostPipe := base
	hostPipe.Host, hostPipe.Port, hostPipe.User, hostPipe.Database = "a|5432|b", 0, "c", "d"
	userPipe := base
	userPipe.Host, userPipe.Port, userPipe.User, userPipe.Database = "a", 5432, "b|0|c", "d"
	if KeychainKey(&hostPipe, "password") == KeychainKey(&userPipe, "password") {
		t.Fatal("pipe in Host/User collided in v2 KeychainKey")
	}
	if Fingerprint(&hostPipe, "/p") == Fingerprint(&userPipe, "/p") {
		t.Fatal("pipe in Host/User collided in v2 Fingerprint")
	}
	for name, cfg := range map[string]db.Config{"host": hostPipe, "user": userPipe} {
		if _, ok := V1KeychainKey(&cfg, "password"); ok {
			t.Errorf("V1KeychainKey accepted pipe in %s", name)
		}
		if _, ok := V1Fingerprint(&cfg, "/p"); ok {
			t.Errorf("V1Fingerprint accepted pipe in %s", name)
		}
	}

	// Commas inside Mongo.Hosts elements cannot collide across slice boundaries.
	mg1 := db.Config{ID: "mg", Engine: db.MongoDB, Host: "h", Port: 27017, Mongo: db.MongoConfig{Hosts: []string{"a,b", "c"}}}
	mg2 := db.Config{ID: "mg", Engine: db.MongoDB, Host: "h", Port: 27017, Mongo: db.MongoConfig{Hosts: []string{"a", "b,c"}}}
	if KeychainKey(&mg1, "password") == KeychainKey(&mg2, "password") {
		t.Fatal("comma in Mongo.Hosts collided in v2 KeychainKey")
	}
	if Fingerprint(&mg1, "/p") == Fingerprint(&mg2, "/p") {
		t.Fatal("comma in Mongo.Hosts collided in v2 Fingerprint")
	}
	if _, ok := V1KeychainKey(&mg1, "password"); ok {
		t.Fatal("V1KeychainKey accepted comma in Mongo.Hosts")
	}
	if _, ok := V1Fingerprint(&mg1, "/p"); ok {
		t.Fatal("V1Fingerprint accepted comma in Mongo.Hosts")
	}

	// Redis leftovers on a non-KV engine are ignored in v2 and rejected by v1 migration.
	pgRedis := base
	pgRedis.Redis = db.RedisConfig{Mode: db.RedisCluster, Nodes: "evil:6379"}
	if KeychainKey(&pgRedis, "password") != KeychainKey(&base, "password") {
		t.Fatal("non-KV Redis leftovers changed v2 KeychainKey")
	}
	if Fingerprint(&pgRedis, "/p") != Fingerprint(&base, "/p") {
		t.Fatal("non-KV Redis leftovers changed v2 Fingerprint")
	}
	if _, ok := V1KeychainKey(&pgRedis, "password"); ok {
		t.Fatal("V1KeychainKey accepted non-KV Redis leftovers")
	}
	if _, ok := V1Fingerprint(&pgRedis, "/p"); ok {
		t.Fatal("V1Fingerprint accepted non-KV Redis leftovers")
	}
}

// ClickHouse HTTP vs native transport is bound into v2 keys, fingerprints
// and server descriptions; v1 migration succeeds when protocol matches
// port and refuses when ClickHouseProtocol overrides the port.
func TestClickHouseProtocolTrustAndMigration(t *testing.T) {
	t.Parallel()
	ch := func(port int, proto db.ClickHouseProtocol) db.Config {
		return db.Config{ID: "ch", Engine: db.ClickHouse, Host: "ch.example.com", Port: port, User: "app", Database: "default", ClickHouseProtocol: proto}
	}

	// Port 0: native/by-port vs HTTP must differ in key, fingerprint and description.
	native0 := ch(0, db.ClickHouseNative)
	byPort0 := ch(0, db.ClickHouseByPort)
	http0 := ch(0, db.ClickHouseHTTP)
	if KeychainKey(&native0, "password") != KeychainKey(&byPort0, "password") {
		t.Fatal("Port 0 Native and ByPort produced different KeychainKey")
	}
	if KeychainKey(&http0, "password") == KeychainKey(&native0, "password") {
		t.Fatal("Port 0 HTTP and Native share KeychainKey")
	}
	if Fingerprint(&http0, "/p") == Fingerprint(&native0, "/p") {
		t.Fatal("Port 0 HTTP and Native share Fingerprint")
	}
	if got := serverText(&http0); !strings.Contains(got, "(HTTP)") {
		t.Fatalf("HTTP serverText = %q, want (HTTP)", got)
	}
	if got := SharedDestination(&http0, "shop"); !strings.Contains(got, "(HTTP)") {
		t.Fatalf("HTTP SharedDestination = %q, want (HTTP)", got)
	}
	if got := serverText(&native0); strings.Contains(got, "(HTTP)") {
		t.Fatalf("native serverText = %q, unexpectedly contains (HTTP)", got)
	}

	// Port 8123: HTTP/by-port vs Native override must differ.
	http8123 := ch(8123, db.ClickHouseHTTP)
	byPort8123 := ch(8123, db.ClickHouseByPort)
	native8123 := ch(8123, db.ClickHouseNative)
	if KeychainKey(&http8123, "password") != KeychainKey(&byPort8123, "password") {
		t.Fatal("Port 8123 HTTP and ByPort produced different KeychainKey")
	}
	if KeychainKey(&native8123, "password") == KeychainKey(&http8123, "password") {
		t.Fatal("Port 8123 Native and HTTP share KeychainKey")
	}
	if Fingerprint(&native8123, "/p") == Fingerprint(&http8123, "/p") {
		t.Fatal("Port 8123 Native and HTTP share Fingerprint")
	}
	if got := serverText(&http8123); !strings.Contains(got, "(HTTP)") {
		t.Fatalf("Port 8123 HTTP serverText = %q, want (HTTP)", got)
	}
	if got := serverText(&native8123); strings.Contains(got, "(HTTP)") {
		t.Fatalf("Port 8123 Native serverText = %q, unexpectedly contains (HTTP)", got)
	}

	// Migration allowed when protocol matches port, refused when overriding port.
	for name, tc := range map[string]struct {
		cfg  db.Config
		want bool
	}{
		"port 0 by-port":    {byPort0, true},
		"port 0 native":     {native0, true},
		"port 9000 native":  {ch(9000, db.ClickHouseNative), true},
		"port 8123 by-port": {byPort8123, true},
		"port 8123 http":    {http8123, true},
		"port 8443 http":    {ch(8443, db.ClickHouseHTTP), true},
		"port 0 http":       {http0, false},
		"port 9000 http":    {ch(9000, db.ClickHouseHTTP), false},
		"port 8123 native":  {native8123, false},
		"port 8443 native":  {ch(8443, db.ClickHouseNative), false},
	} {
		if _, ok := V1KeychainKey(&tc.cfg, "password"); ok != tc.want {
			t.Errorf("%s: V1KeychainKey ok = %v, want %v", name, ok, tc.want)
		}
		if _, ok := V1Fingerprint(&tc.cfg, "/p"); ok != tc.want {
			t.Errorf("%s: V1Fingerprint ok = %v, want %v", name, ok, tc.want)
		}
	}
}

// Fingerprint binds AskPassword and (when SSH is enabled) SSH.UseAgent,
// and V1Fingerprint refuses to auto-trust configs that rely on them or
// contain pipes in fingerprint-only fields.
func TestFingerprintCoversUseAgentAndAskPassword(t *testing.T) {
	t.Parallel()
	base := db.Config{
		ID: "pg", Engine: db.Postgres, Host: "db.example.com", Port: 5432, User: "app", Database: "shop",
		SSH: db.SSHConfig{Enabled: true, Host: "bastion.example.com", Port: 22, User: "deploy"},
	}

	withAgent := base
	withAgent.SSH.UseAgent = true
	if Fingerprint(&withAgent, "/p") == Fingerprint(&base, "/p") {
		t.Fatal("SSH.UseAgent did not change Fingerprint")
	}
	if _, ok := V1Fingerprint(&withAgent, "/p"); ok {
		t.Fatal("V1Fingerprint accepted SSH.Enabled && SSH.UseAgent")
	}
	if _, ok := V1KeychainKey(&withAgent, "password"); !ok {
		t.Fatal("V1KeychainKey unexpectedly refused SSH.UseAgent")
	}

	withAsk := base
	withAsk.AskPassword = true
	if Fingerprint(&withAsk, "/p") == Fingerprint(&base, "/p") {
		t.Fatal("AskPassword did not change Fingerprint")
	}
	if _, ok := V1Fingerprint(&withAsk, "/p"); ok {
		t.Fatal("V1Fingerprint accepted AskPassword")
	}
	if _, ok := V1KeychainKey(&withAsk, "password"); !ok {
		t.Fatal("V1KeychainKey unexpectedly refused AskPassword")
	}

	for name, edit := range map[string]func(*db.Config, *string){
		"projectDir":          func(_ *db.Config, dir *string) { *dir = "/work|evil" },
		"CAFile":              func(c *db.Config, _ *string) { c.CAFile = "/ca|evil.pem" },
		"TLSFingerprint":      func(c *db.Config, _ *string) { c.TLSFingerprint = "ab|cd" },
		"PasswordEnv":         func(c *db.Config, _ *string) { c.PasswordEnv = "DGOPHER_A|B" },
		"PasswordCommand":     func(c *db.Config, _ *string) { c.PasswordCommand = "pass db | head -n1" },
		"SSH.PasswordCommand": func(c *db.Config, _ *string) { c.SSH.PasswordCommand = "pass ssh | head -n1" },
	} {
		c, dir := base, "/p"
		edit(&c, &dir)
		if _, ok := V1Fingerprint(&c, dir); ok {
			t.Errorf("V1Fingerprint accepted pipe in %s", name)
		}
	}
}
