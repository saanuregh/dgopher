package db

import (
	"context"
	"database/sql/driver"
	"slices"
	"strings"
	"testing"
)

// The statements that attach a server: the token in a secret alone,
// HTTPS said either way, as DuckDB would take a tunnel's 127.0.0.1 for a
// local server, and the pin when TLS is on.
func TestQuackAttachStatements(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		ep   endpoint
		want []string
	}{
		{"remote host, TLS by default",
			Config{Host: "analytics.internal", Password: "t'ok"}, endpoint{host: "analytics.internal", port: 9494},
			[]string{
				"CREATE SECRET IF NOT EXISTS dg_quack (TYPE quack, TOKEN 't''ok', SCOPE 'quack:analytics.internal:9494')",
				"ATTACH IF NOT EXISTS 'quack:analytics.internal:9494' AS remote (TYPE quack, DISABLE_SSL false)",
			}},
		{"localhost, plain by default, no token",
			Config{Host: "localhost"}, endpoint{host: "localhost", port: 9494},
			[]string{"ATTACH IF NOT EXISTS 'quack:localhost:9494' AS remote (TYPE quack, DISABLE_SSL true)"}},
		{"through a tunnel, pinned",
			Config{Host: "analytics.internal", TLS: TLSVerifyFull, TLSFingerprint: strings.Repeat("ab", 32), Password: "x"},
			endpoint{host: "127.0.0.1", port: 40001},
			[]string{
				"CREATE SECRET IF NOT EXISTS dg_quack (TYPE quack, TOKEN 'x', SCOPE 'quack:127.0.0.1:40001')",
				"ATTACH IF NOT EXISTS 'quack:127.0.0.1:40001' AS remote (TYPE quack, DISABLE_SSL false, SSL_FINGERPRINT '" + strings.Repeat("ab", 32) + "')",
			}},
		{"TLS off drops the pin",
			Config{Host: "h", TLS: TLSDisable, TLSFingerprint: strings.Repeat("ab", 32)}, endpoint{host: "h", port: 1},
			[]string{"ATTACH IF NOT EXISTS 'quack:h:1' AS remote (TYPE quack, DISABLE_SSL true)"}},
		{"an IPv6 address",
			Config{Host: "::1"}, endpoint{host: "::1", port: 9494},
			[]string{"ATTACH IF NOT EXISTS 'quack:[::1]:9494' AS remote (TYPE quack, DISABLE_SSL true)"}},
	}
	for _, c := range cases {
		a := quackEngine{}.attach(c.cfg, c.ep)
		if strings.Join(a.setup, "\n") != strings.Join(c.want, "\n") || a.use != "remote" {
			t.Errorf("%s:\n got %q use %q\nwant %q", c.name, a.setup, a.use, c.want)
		}
		for _, stmt := range a.setup {
			if strings.HasPrefix(stmt, "ATTACH") && strings.Contains(stmt, "TOKEN") {
				t.Errorf("%s: the token is in the ATTACH, which duckdb_databases() shows: %s", c.name, stmt)
			}
		}
	}
}

func TestQuackAttachNormalizesFingerprint(t *testing.T) {
	want := strings.Repeat("ab", 32)
	wantAttach := "ATTACH IF NOT EXISTS 'quack:analytics.internal:9494' AS remote (TYPE quack, DISABLE_SSL false, SSL_FINGERPRINT '" + want + "')"
	for _, raw := range []string{
		strings.ToUpper(want),
		strings.Repeat("AB:", 31) + "AB",
		" " + strings.Repeat("ab ", 32),
		strings.Repeat("AB-", 31) + "AB",
	} {
		a := quackEngine{}.attach(Config{Host: "analytics.internal", TLS: TLSVerifyFull, TLSFingerprint: raw}, endpoint{host: "analytics.internal", port: 9494})
		if len(a.setup) != 1 || a.setup[0] != wantAttach {
			t.Errorf("fingerprint %q:\n got %q\nwant %q", raw, a.setup, wantAttach)
		}
	}
}

func TestQuackCheckConfig(t *testing.T) {
	pin := strings.Repeat("AB:", 31) + "AB"
	cases := []struct {
		name string
		cfg  Config
		want string // part of the one problem, "" for none
	}{
		{"default", Config{Host: "h"}, ""},
		{"verified", Config{Host: "h", TLS: TLSVerifyFull}, ""},
		{"pinned, colons", Config{Host: "h", TLS: TLSVerifyFull, TLSFingerprint: pin}, ""},
		{"unverified", Config{Host: "h", TLS: TLSRequire}, "off, verified or pinned"},
		{"a CA file", Config{Host: "h", TLS: TLSVerifyFull, CAFile: "/ca.pem"}, "no certificate files"},
		{"a short pin", Config{Host: "h", TLS: TLSVerifyFull, TLSFingerprint: "abcd"}, "64 hex digits"},
		{"a pin without TLS", Config{Host: "h", TLS: TLSDisable, TLSFingerprint: pin}, "needs TLS"},
		{"verified through SSH", Config{Host: "h", TLS: TLSVerifyFull, SSH: SSHConfig{Enabled: true}}, "pin its certificate"},
		{"default TLS through a proxy", Config{Host: "h", Proxy: ProxyConfig{Kind: "socks5"}}, "pin its certificate"},
		{"pinned through SSH", Config{Host: "h", TLS: TLSVerifyFull, TLSFingerprint: pin, SSH: SSHConfig{Enabled: true}}, ""},
		{"off through SSH", Config{Host: "h", TLS: TLSDisable, SSH: SSHConfig{Enabled: true}}, ""},
		{"localhost through SSH", Config{Host: "localhost", SSH: SSHConfig{Enabled: true}}, ""},
	}
	for _, c := range cases {
		got := strings.Join(quackEngine{}.checkConfig(&c.cfg), "; ")
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestNormalizeFingerprint(t *testing.T) {
	want := strings.Repeat("ab", 32)
	for _, in := range []string{want, strings.ToUpper(want), strings.Repeat("AB:", 31) + "AB", " " + strings.Repeat("ab ", 32)} {
		if got, err := NormalizeFingerprint(in); got != want || err != nil {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "abcd", strings.Repeat("zz", 32), strings.Repeat("ab", 33)} {
		if _, err := NormalizeFingerprint(in); err == nil {
			t.Errorf("%q taken", in)
		}
	}
}

// What attaching a server can fail with, in DuckDB 2.0.1's quack words.
func TestRemoteProblem(t *testing.T) {
	for msg, want := range map[string]ProblemKind{
		"Invalid Input Error: Authentication failed":                                                                                               ProblemAuth,
		"Invalid Input Error: Could not find a Quack authentication token for quack:h:1":                                                           ProblemPasswordRequired,
		"IO Error: Failed to send message: IO Error: SSL peer certificate or SSH remote key was not OK error for HTTP POST to 'https://h:1/quack'": ProblemTLS,
		"IO Error: Failed to send message: the certificate presented by https://h:1 does not match the pinned ssl_fingerprint":                     ProblemTLS,
		"IO Error: Failed to send message: IO Error: SSL connect error error for HTTP POST to 'https://h:1/quack'":                                 ProblemTLS,
		"IO Error: Failed to send message: IO Error: Could not resolve hostname error for HTTP POST to 'http://nohost:9494/quack'":                 ProblemHostNotFound,
		"IO Error: Failed to send message: IO Error: Could not connect to server error for HTTP POST to 'http://h:1/quack'":                        ProblemRefused,
		"IO Error: Failed to send message: HTTP Error: Request returned HTTP 500 for HTTP POST to 'http://h:1/quack'":                              ProblemVersion,
		"Invalid Input Error: DuckDB version v2.0.1 is not supported by MotherDuck":                                                                ProblemVersion,
		"Catalog Error: something else": ProblemUnknown,
	} {
		if got := remoteProblem(msg); got != want {
			t.Errorf("%q: %v, want %v", msg, got, want)
		}
	}
}

type fakeRemoteDuckDB struct{}

func (fakeRemoteDuckDB) connectExtensions() []string { return nil }
func (fakeRemoteDuckDB) attach(Config, endpoint) remoteAttach {
	return remoteAttach{use: "memory"}
}

// Remote DuckDB's cancel connector and Apart connections go through SetOnSend
// (audit logging) without executing the user's OnConnect.Statements.
func TestOpenRemoteDuckDBWiresCancelAndApartWithoutUserStatements(t *testing.T) {
	ctx := context.Background()
	cfg := Config{Name: "remote-duck-wire", Engine: Quack}
	l := captureSends(t, cfg.Name)
	w := wire{who: newSendsAs(cfg), engine: Quack, statements: []string{"SET threads = 2"}}
	p, err := openRemoteDuckDB(ctx, cfg, endpoint{}, w, fakeRemoteDuckDB{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.sql.Close()

	// Pool connection runs OnConnect.Statements and audits both.
	if _, err := p.sql.ExecContext(ctx, "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	if got := texts(l.take()); !slices.Equal(got, []string{"SET threads = 2", "SELECT 1"}) {
		t.Fatalf("pool sends = %q, want [SET threads = 2, SELECT 1]", got)
	}

	// Cancel connector audits statements without running OnConnect.Statements.
	cc, err := p.connector.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	exec := cc.(driver.ExecerContext)
	if _, err := exec.ExecContext(ctx, "SELECT 2", nil); err != nil {
		cc.Close()
		t.Fatal(err)
	}
	cc.Close()
	if got := texts(l.take()); !slices.Equal(got, []string{"SELECT 2"}) {
		t.Fatalf("cancelConnector sends = %q, want [SELECT 2]", got)
	}

	// Apart connection audits statements without running OnConnect.Statements.
	d := &DB{Config: cfg, SQL: p.sql, apart: p.apart, single: true}
	apart, err := d.Apart()
	if err != nil {
		t.Fatal(err)
	}
	defer apart.Close()
	if _, err := apart.ExecContext(ctx, "SELECT 3"); err != nil {
		t.Fatal(err)
	}
	if got := texts(l.take()); !slices.Equal(got, []string{"SELECT 3"}) {
		t.Fatalf("Apart sends = %q, want [SELECT 3]", got)
	}
}
