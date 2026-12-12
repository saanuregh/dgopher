package db

import (
	"context"
	"net"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"dgopher/internal/netproxy"
	"dgopher/internal/netproxy/proxytest"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"
	"dgopher/internal/testutil/redisserver"
	"dgopher/internal/testutil/servers"
)

// deadPort is a port on 127.0.0.1 nothing listens on.
func deadPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}

// proxyOf is a connection's proxy setting for a test proxy.
func proxyOf(p netproxy.Config) ProxyConfig {
	return ProxyConfig{Kind: p.Kind, Host: p.Host, Port: p.Port, User: p.User, Password: p.Password}
}

// trustedSSH starts an SSH server whose host key a known_hosts file
// trusts, and returns the setting that logs in to it, and the file.
func trustedSSH(t *testing.T) (SSHConfig, string) {
	t.Helper()
	s := sshtest.Start(t, "secret", nil)
	known := filepath.Join(t.TempDir(), "known_hosts")
	if err := sshtunnel.Trust(known, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	return SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "tester", Password: "secret"}, known
}

// openReporting opens cfg's store with a progress function, and returns
// the stages it reported and the error.
func openReporting(ctx context.Context, cfg Config, known []string) ([]ConnectStage, error) {
	var stages []ConnectStage
	s, err := OpenStore(WithConnectProgress(ctx, func(s ConnectStage) { stages = append(stages, s) }), cfg, known)
	if err == nil {
		s.Close()
	}
	return stages, err
}

// Opening reports each step of the route as it starts, in route order,
// and only the steps the configuration has; done once the store is open.
func TestConnectProgress(t *testing.T) {
	t.Parallel()
	ssh, known := trustedSSH(t)
	socks := proxyOf(proxytest.SOCKS5(t, "proxy-user", "proxy-pass"))
	web := proxyOf(proxytest.HTTP(t, "web-user", "web-pass"))
	dead := deadPort(t)
	pg := Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: dead, User: "postgres", Database: "postgres"}
	redis := Config{Name: "r", Engine: Redis, Host: "127.0.0.1", Port: dead}
	mongo := Config{Name: "m", Engine: MongoDB, Host: "127.0.0.1", Port: dead}
	with := func(cfg Config, ssh SSHConfig, proxy ProxyConfig) Config {
		cfg.SSH, cfg.Proxy = ssh, proxy
		return cfg
	}
	wrongSSH := ssh
	wrongSSH.Password = "wrong"
	for _, c := range []struct {
		name string
		cfg  Config
		ok   bool
		want []ConnectStage
	}{
		{"sqlite", Config{Name: "lite", Engine: SQLite, Database: ":memory:"}, true, []ConnectStage{StageServer, StageDone}},
		{"pg direct", pg, false, []ConnectStage{StageServer}},
		{"pg ssh", with(pg, ssh, ProxyConfig{}), false, []ConnectStage{StageSSH, StageServer}},
		{"pg ssh refused", with(pg, wrongSSH, ProxyConfig{}), false, []ConnectStage{StageSSH}},
		{"pg socks5", with(pg, SSHConfig{}, socks), false, []ConnectStage{StageProxy, StageServer}},
		{"pg http", with(pg, SSHConfig{}, web), false, []ConnectStage{StageProxy, StageServer}},
		{"pg socks5 then ssh", with(pg, ssh, socks), false, []ConnectStage{StageProxy, StageSSH, StageServer}},
		{"redis ssh", with(redis, ssh, ProxyConfig{}), false, []ConnectStage{StageSSH, StageServer}},
		{"redis http", with(redis, SSHConfig{}, web), false, []ConnectStage{StageProxy, StageServer}},
		{"redis http then ssh", with(redis, ssh, web), false, []ConnectStage{StageProxy, StageSSH, StageServer}},
		{"mongo ssh", with(mongo, ssh, ProxyConfig{}), false, []ConnectStage{StageSSH, StageServer}},
		{"mongo socks5", with(mongo, SSHConfig{}, socks), false, []ConnectStage{StageProxy, StageServer}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// MongoDB waits for a server until its context ends.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			got, err := openReporting(ctx, c.cfg, []string{known})
			if (err == nil) != c.ok {
				t.Fatalf("opened = %v, want %v: %v", err == nil, c.ok, err)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("stages %v, want %v (%v)", got, c.want, err)
			}
		})
	}

	// Without a progress function, opening reports nothing and still opens.
	d, err := OpenStore(context.Background(), Config{Name: "lite", Engine: SQLite, Database: ":memory:"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	d, err = OpenStore(WithConnectProgress(context.Background(), nil), Config{Name: "lite", Engine: SQLite, Database: ":memory:"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
}

// Through a real server, PostgreSQL and Redis reach done, through an SSH
// tunnel behind a proxy as directly.
func TestIntegrationConnectProgress(t *testing.T) {
	servers.Integration(t)
	rs := redisserver.Get(t)
	checkProgressToDone(t, Config{Name: "pg", Engine: Postgres, Host: servers.Host, Port: servers.Postgres.Port, User: servers.Postgres.User, Password: servers.Postgres.Password, Database: servers.Postgres.Database})
	checkProgressToDone(t, Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port})
}

// MongoDB reaches done too, through an SSH tunnel behind a proxy as
// directly.
func TestIntegrationConnectProgressMongoDB(t *testing.T) {
	checkProgressToDone(t, mongoStandalone(t))
}

// checkProgressToDone opens cfg directly, then through an SSH tunnel
// behind a SOCKS5 proxy, and checks the stages each reports.
func checkProgressToDone(t *testing.T, cfg Config) {
	t.Helper()
	ssh, known := trustedSSH(t)
	viaBoth := cfg
	viaBoth.SSH, viaBoth.Proxy = ssh, proxyOf(proxytest.SOCKS5(t, "proxy-user", "proxy-pass"))
	for _, c := range []struct {
		cfg  Config
		want []ConnectStage
	}{
		{cfg, []ConnectStage{StageServer, StageDone}},
		{viaBoth, []ConnectStage{StageProxy, StageSSH, StageServer, StageDone}},
	} {
		got, err := openReporting(context.Background(), c.cfg, []string{known})
		if err != nil {
			t.Fatalf("%s: %v", c.cfg.Name, err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: stages %v, want %v", c.cfg.Name, got, c.want)
		}
	}
}
