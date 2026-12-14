package db

import (
	"cmp"
	"context"
	"strings"
	"testing"
)

func TestValidatePasswordSources(t *testing.T) {
	base := Config{Name: "x", Engine: Postgres, Host: "h"}
	cases := []struct {
		name string
		edit func(*Config)
		bad  bool
	}{
		{"keychain", func(*Config) {}, false},
		{"env", func(c *Config) { c.PasswordEnv = "DGOPHER_PW" }, false},
		{"command", func(c *Config) { c.PasswordCommand = "op read op://a/b/c" }, false},
		{"ask", func(c *Config) { c.AskPassword = true }, false},
		{"env and command", func(c *Config) { c.PasswordEnv, c.PasswordCommand = "DGOPHER_PW", "op read x" }, true},
		{"ask and command", func(c *Config) { c.AskPassword, c.PasswordCommand = true, "op read x" }, true},
		{"ask and env", func(c *Config) { c.AskPassword, c.PasswordEnv = true, "DGOPHER_PW" }, true},
	}
	for _, tc := range cases {
		c := base
		tc.edit(&c)
		err := c.Validate()
		if (err != nil) != tc.bad {
			t.Errorf("%s: %v", tc.name, err)
		}
		if err != nil && !strings.Contains(err.Error(), "one way") {
			t.Errorf("%s: unclear error %v", tc.name, err)
		}
	}
}

func TestValidColor(t *testing.T) {
	for s, want := range map[string]bool{"#16a34a": true, "#ABCDEF": true, "": false, "16a34a": false, "#16a34": false, "#16a34g": false, "red": false} {
		if got := ValidColor(s); got != want {
			t.Errorf("ValidColor(%q) = %v", s, got)
		}
	}
}

func TestJumps(t *testing.T) {
	s := SSHConfig{User: "deploy", Jump: " ops@jump1.example.com , jump2:2222,[::1]:22"}
	hops, err := s.Jumps()
	if err != nil || len(hops) != 3 || hops[0].User != "ops" || hops[0].Host != "jump1.example.com" ||
		hops[1].User != "deploy" || hops[1].Port != 2222 || hops[2].Host != "::1" {
		t.Fatalf("%+v %v", hops, err)
	}
	for _, bad := range []string{"jump:99999", "@host", "a b"} {
		if _, err := (&SSHConfig{User: "u", Jump: bad}).Jumps(); err == nil {
			t.Errorf("%q read", bad)
		}
	}
}

func TestIdentityCommand(t *testing.T) {
	cfg := Config{Engine: MySQL, Host: "db.example.com; rm -rf /", Port: 3307, User: "app user", Identity: IdentityAWS, IdentityProfile: "prod"}
	got := IdentityCommand(&cfg)
	want := []string{"aws", "rds", "generate-db-auth-token", "--hostname", "db.example.com; rm -rf /", "--port", "3307", "--username", "app user", "--profile", "prod"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("%q", got)
	}
	if cmd := IdentityCommand(&Config{Identity: IdentityAzure}); cmd[0] != "az" {
		t.Fatalf("%q", cmd)
	}
}

// A cloud identity's token and a clear-text password go only to a server
// whose certificate and name are verified: unverified TLS hands them to
// whoever sits in the middle.
func TestIdentityNeedsVerifyFull(t *testing.T) {
	for _, mode := range TLSModes() {
		for _, cfg := range []Config{
			{Name: "x", Engine: MySQL, Host: "db.example.com", User: "app", Identity: IdentityAWS, TLS: mode},
			{Name: "x", Engine: Postgres, Host: "db.example.com", User: "app", Identity: IdentityGCP, TLS: mode},
			{Name: "x", Engine: MySQL, Host: "db.example.com", User: "app", ClearTextPassword: true, TLS: mode},
		} {
			err := cfg.Validate()
			if mode == TLSVerifyFull {
				if err != nil {
					t.Errorf("%s %s under verify-full: %v", cfg.Engine, cfg.Identity, err)
				}
				continue
			}
			if err == nil || !strings.Contains(err.Error(), "verify-full") || !strings.Contains(err.Error(), "CA") {
				t.Errorf("%s %s under %q: %v", cfg.Engine, cfg.Identity, mode, err)
			}
		}
	}
}

// The values an AWS identity puts on the aws command line are plain
// names: no spaces, quotes, shell or batch characters, nor a leading dash
// read as an option.
func TestAWSIdentityValuesAllowlisted(t *testing.T) {
	base := Config{Name: "x", Engine: MySQL, Host: "orders.abc123.eu-west-1.rds.amazonaws.com", Port: 3306, User: "app_user.1@corp-x",
		Identity: IdentityAWS, IdentityRegion: "eu-west-1", IdentityProfile: "prod_2.a-b", TLS: TLSVerifyFull}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*Config){
		"host with a command":  func(c *Config) { c.Host = "db.example.com; rm -rf /" },
		"host with a batch &":  func(c *Config) { c.Host = "db&calc" },
		"host as an option":    func(c *Config) { c.Host = "-db" },
		"user with a space":    func(c *Config) { c.User = "app user" },
		"user with a quote":    func(c *Config) { c.User = `app"` },
		"user with a percent":  func(c *Config) { c.User = "%PATH%" },
		"region in capitals":   func(c *Config) { c.IdentityRegion = "EU-WEST-1" },
		"region with a caret":  func(c *Config) { c.IdentityRegion = "eu^west" },
		"profile with a pipe":  func(c *Config) { c.IdentityProfile = "a|b" },
		"profile as an option": func(c *Config) { c.IdentityProfile = "--debug" },
		"region as an option":  func(c *Config) { c.IdentityRegion = "-x" },
	} {
		c := base
		edit(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	// Other identities run commands without the connection's values.
	gcp := base
	gcp.Identity, gcp.Engine, gcp.User = IdentityGCP, Postgres, "app user@corp.iam"
	if err := gcp.Validate(); err != nil {
		t.Errorf("Google Cloud: %v", err)
	}
}

// Savepoints says which engines nest a savepoint in an open transaction:
// DuckDB's grammar has none, and ClickHouse holds no transactions.
func TestEngineSavepoints(t *testing.T) {
	for e, want := range map[Engine]bool{Postgres: true, MySQL: true, SQLite: true, DuckDB: false, ClickHouse: false, Redis: false} {
		if got := e.Savepoints(); got != want {
			t.Errorf("%s: Savepoints() = %v", e, got)
		}
	}
	ctx := context.Background()
	for _, e := range []Engine{SQLite, DuckDB} {
		d, err := Open(ctx, Config{Name: "s", Engine: e, Database: ":memory:"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := d.SQL.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
			t.Fatal(err)
		}
		_, err = conn.ExecContext(ctx, "SAVEPOINT p")
		if (err == nil) != e.Savepoints() {
			t.Errorf("%s: SAVEPOINT in a transaction: %v", e, err)
		}
		conn.ExecContext(ctx, "ROLLBACK")
		conn.Close()
		d.Close()
	}
}

func TestValidateIdleConnectionTimeout(t *testing.T) {
	for timeout, bad := range map[int]bool{-2: true, -1: false, 0: false, 3600: false} {
		c := Config{Name: "x", Engine: Postgres, Host: "h", IdleConnectionTimeout: timeout}
		if err := c.Validate(); (err != nil) != bad {
			t.Errorf("%d: %v", timeout, err)
		}
	}
}

func TestValidateKeepAlive(t *testing.T) {
	for interval, bad := range map[int]bool{-1: true, 0: false, 60: false} {
		c := Config{Name: "x", Engine: Postgres, Host: "h", KeepAlive: interval}
		if err := c.Validate(); (err != nil) != bad {
			t.Errorf("%d: %v", interval, err)
		}
	}
}

// A ClickHouse connection talks HTTP when it says so, or, saved before
// it could, on the HTTP ports; its default port follows the protocol and
// TLS that is sure to be on.
func TestClickHouseProtocol(t *testing.T) {
	for _, c := range []struct {
		cfg      Config
		http     bool
		fallback int
	}{
		{Config{Engine: ClickHouse}, false, 9000},
		{Config{Engine: ClickHouse, TLS: TLSPrefer}, false, 9000},
		{Config{Engine: ClickHouse, TLS: TLSRequire}, false, 9440},
		{Config{Engine: ClickHouse, TLS: TLSVerifyFull}, false, 9440},
		{Config{Engine: ClickHouse, ClickHouseProtocol: ClickHouseHTTP}, true, 8123},
		{Config{Engine: ClickHouse, ClickHouseProtocol: ClickHouseHTTP, TLS: TLSPrefer}, true, 8123},
		{Config{Engine: ClickHouse, ClickHouseProtocol: ClickHouseHTTP, TLS: TLSVerifyFull}, true, 8443},
		{Config{Engine: ClickHouse, Port: 8123}, true, 8123},
		{Config{Engine: ClickHouse, Port: 8443, TLS: TLSRequire}, true, 8443},
		{Config{Engine: ClickHouse, Port: 8123, ClickHouseProtocol: ClickHouseNative}, false, 9000},
		{Config{Engine: ClickHouse, Port: 9100, ClickHouseProtocol: ClickHouseHTTP}, true, 8123},
		{Config{Engine: Postgres, Port: 8123}, false, 5432},
		{Config{Engine: Redis, Redis: RedisConfig{Mode: RedisSentinel}}, false, SentinelPort},
	} {
		if got := c.cfg.UsesHTTP(); got != c.http {
			t.Errorf("%+v: UsesHTTP %v", c.cfg, got)
		}
		if got := c.cfg.DefaultPort(); got != c.fallback {
			t.Errorf("%+v: DefaultPort %d, want %d", c.cfg, got, c.fallback)
		}
		if want := cmp.Or(c.cfg.Port, c.fallback); c.cfg.EffectivePort() != want {
			t.Errorf("%+v: port %d, want %d", c.cfg, c.cfg.EffectivePort(), want)
		}
	}
	base := Config{Name: "x", Engine: ClickHouse, Host: "h"}
	for p, ok := range map[ClickHouseProtocol]bool{ClickHouseByPort: true, ClickHouseNative: true, ClickHouseHTTP: true, "grpc": false} {
		c := base
		c.ClickHouseProtocol = p
		if err := c.Validate(); (err == nil) != ok {
			t.Errorf("protocol %q: %v", p, err)
		}
	}
	pg := Config{Name: "x", Engine: Postgres, Host: "h", ClickHouseProtocol: ClickHouseHTTP}
	if err := pg.Validate(); err == nil || !strings.Contains(err.Error(), "ClickHouse only") {
		t.Errorf("a protocol on PostgreSQL: %v", err)
	}
}

// The SSH server's port is checked as the database's is: 0 takes SSH's
// default, anything outside 1–65535 is refused.
func TestValidateSSHPort(t *testing.T) {
	for port, ok := range map[int]bool{0: true, 22: true, 65535: true, -1: false, 65536: false, 222222: false} {
		cfg := Config{Name: "x", Engine: Postgres, Host: "db", User: "u",
			SSH: SSHConfig{Enabled: true, Host: "bastion", User: "deploy", Port: port}}
		err := cfg.Validate()
		if (err == nil) != ok || !ok && !strings.Contains(err.Error(), "SSH port") {
			t.Errorf("SSH port %d: %v", port, err)
		}
	}
}

func TestValidateSSHHosts(t *testing.T) {
	base := Config{
		Name:   "x",
		Engine: Postgres,
		Host:   "db",
		User:   "u",
		SSH:    SSHConfig{Enabled: true, Host: "bastion.example.com", User: "deploy"},
	}
	for _, host := range []string{"bastion", "bastion.example.com", "127.0.0.1", "::1", "[::1]"} {
		cfg := base
		cfg.SSH.Host = host
		if err := cfg.Validate(); err != nil {
			t.Errorf("valid SSH host %q refused: %v", host, err)
		}
	}
	for _, jump := range []string{"ops@jump1.example.com,jump2:2222,[::1]:22", "[::1]", "::1"} {
		cfg := base
		cfg.SSH.Jump = jump
		if err := cfg.Validate(); err != nil {
			t.Errorf("valid SSH jump %q refused: %v", jump, err)
		}
	}
	badHosts := []string{
		"bastion,victim.example.com",
		"*.example.com",
		"bastion?",
		"!bastion",
		"@cert-authority",
		"user@bastion",
		"|1|abc|def",
		"bastion\n* ssh-ed25519 AAAA",
		"bastion\r\n",
		"bastion\x00",
		"bastion\x7f",
		"bastion host",
		"[evil.example.com]",
		"[127.0.0.1]",
	}
	for _, host := range badHosts {
		cfg := base
		cfg.SSH.Host = host
		if err := cfg.Validate(); err == nil {
			t.Errorf("malicious SSH host %q accepted by Validate", host)
		}
	}
	badJumps := []string{
		"ops@*",
		"ops@jump?",
		"ops@!jump",
		"ops@a@b",
		"ops@|1|abc|def",
		"ops@jump\nevil",
		"ops@[evil.example.com]",
	}
	for _, jump := range badJumps {
		cfg := base
		cfg.SSH.Jump = jump
		if err := cfg.Validate(); err == nil {
			t.Errorf("malicious SSH jump %q accepted by Validate", jump)
		}
	}
}
