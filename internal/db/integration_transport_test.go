package db

import (
	"context"
	"dgopher/internal/netproxy"
	"dgopher/internal/netproxy/proxytest"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"
	"dgopher/internal/testutil/redisserver"
	"dgopher/internal/testutil/servers"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationTLSPreferFallsBack(t *testing.T) {
	servers.Integration(t)
	rs := redisserver.Get(t)
	ctx := context.Background()
	ch, err := Open(ctx, Config{Name: "ch", Engine: ClickHouse, Host: servers.Host, Port: servers.ClickHouse.Port, User: servers.ClickHouse.User, Password: servers.ClickHouse.Password, TLS: TLSPrefer}, nil)
	if err != nil {
		t.Fatalf("ClickHouse prefer: %v", err)
	}
	ch.Close()
	k, err := OpenRedis(ctx, Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, TLS: TLSPrefer}, nil)
	if err != nil {
		t.Fatalf("Redis prefer: %v", err)
	}
	k.Close()
}

// A connection goes through a SOCKS5 or HTTP proxy: to its server, or to
// its SSH host. MySQL, whose server speaks first, goes through HTTP.
func TestIntegrationThroughProxy(t *testing.T) {
	servers.Integration(t)
	rs := redisserver.Get(t)
	ctx := context.Background()
	socks := proxytest.SOCKS5(t, "proxy-user", "proxy-pass")
	web := proxytest.HTTP(t, "web-user", "web-pass")
	proxy := func(p netproxy.Config) ProxyConfig {
		return ProxyConfig{Kind: p.Kind, Host: p.Host, Port: p.Port, User: p.User, Password: p.Password}
	}
	pg := Config{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database, Proxy: proxy(socks)}
	my := Config{Name: "my", Engine: MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database, Proxy: proxy(web)}
	for _, cfg := range []Config{pg, my} {
		d, err := Open(ctx, cfg, nil)
		if err != nil {
			t.Fatalf("%s: %v", cfg.Name, err)
		}
		if d.route == nil {
			t.Fatalf("%s connected without the proxy", cfg.Name)
		}
		if _, err := d.Database(ctx, "template1"); cfg.Engine == Postgres && err != nil {
			t.Fatalf("another database: %v", err)
		}
		d.Close()
	}
	wrong := pg
	wrong.Proxy.Password = "wrong-pass"
	if _, err := Open(ctx, wrong, nil); err == nil || strings.Contains(err.Error(), "wrong-pass") {
		t.Fatalf("a refused proxy login: %v", err)
	}

	s := sshtest.Start(t, "secret", nil)
	known := filepath.Join(t.TempDir(), "known_hosts")
	if err := sshtunnel.Trust(known, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	viaSSH := pg
	viaSSH.SSH = SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "tester", Password: "secret"}
	d, err := Open(ctx, viaSSH, []string{known})
	if err != nil {
		t.Fatal(err)
	}
	d.Close()

	k, err := OpenRedis(ctx, Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Proxy: proxy(socks)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if _, err := k.Do(ctx, []string{"PING"}); err != nil {
		t.Fatal(err)
	}
}

// fakeCLI puts a program named name first on PATH, which prints token
// and counts its runs in the file it returns.
func fakeCLI(t *testing.T, name, token string) string {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	script := "#!/bin/sh\necho run >> '" + runs + "'\necho '" + token + "'\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return runs
}

func countRuns(path string) int {
	data, _ := os.ReadFile(path)
	return strings.Count(string(data), "run")
}

// A cloud identity logs in with the token its CLI prints, made again for
// the connections opened once it is old.
func TestIntegrationCloudIdentity(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	runs := fakeCLI(t, "aws", "dgopher")
	// The token needs verify-full, which the test server's certificate
	// cannot pass: made by MySQL for itself, it names no host. Its
	// connections are opened as Open would, over unverified TLS.
	my := Config{Name: "my", Engine: MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Database: servers.MySQL.Database, TLS: TLSRequire, Identity: IdentityAWS}
	if err := my.Validate(); err == nil || !strings.Contains(err.Error(), "verify-full") {
		t.Fatalf("a token allowed over unverified TLS: %v", err)
	}
	d, err := openWith(ctx, my, endpoint{host: my.Host, port: my.Port, serverName: my.Host}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if n := countRuns(runs); n != 1 {
		t.Fatalf("the CLI ran %d times", n)
	}
	// A token past its reuse is made again for the next connection.
	tokens.Lock()
	for k, tok := range tokens.byCommand {
		tok.made = tok.made.Add(-tokenReuse)
		tokens.byCommand[k] = tok
	}
	tokens.Unlock()
	d.SQL.SetMaxIdleConns(0)
	if err := d.SQL.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	if n := countRuns(runs); n != 2 {
		t.Fatalf("the CLI ran %d times, not again for a new connection", n)
	}

	// PostgreSQL's test server has no TLS, which Validate asks for: its
	// connections are opened as Open would.
	pg := Config{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Database: servers.Postgres.Database, Identity: IdentityAWS, IdentityRegion: "eu-west-1"}
	fakeCLI(t, "aws", "dgopher")
	sqldb, _, err := openPostgres(pg, endpoint{host: pg.Host, port: pg.Port, serverName: pg.Host}, nil, wire{who: newSendsAs(pg), engine: pg.Engine}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	if err := sqldb.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []TLSMode{TLSPrefer, TLSRequire} {
		if err := (&Config{Name: "x", Engine: Postgres, Host: "h", User: "u", Identity: IdentityAWS, TLS: mode}).Validate(); err == nil {
			t.Fatalf("a token allowed under %s", mode)
		}
	}
}
