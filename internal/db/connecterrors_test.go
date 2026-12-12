package db

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"dgopher/internal/netproxy"
	"dgopher/internal/netproxy/proxytest"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/testutil/servers"

	"github.com/ClickHouse/clickhouse-go/v2/lib/proto"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestClassifyConnectError reads each driver's and tunnel's failure as the
// problem it most likely means, also when it is wrapped.
func TestClassifyConnectError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want ProblemKind
	}{
		{"pg wrong password", &pgconn.PgError{Code: "28P01"}, ProblemAuth},
		{"pg no database", &pgconn.PgError{Code: "3D000"}, ProblemUnknownDatabase},
		{"mysql wrong password", &mysql.MySQLError{Number: 1045}, ProblemAuth},
		{"mysql no database", &mysql.MySQLError{Number: 1049}, ProblemUnknownDatabase},
		{"clickhouse wrong password", &proto.Exception{Code: 516}, ProblemAuth},
		{"clickhouse password required", &proto.Exception{Code: 194}, ProblemPasswordRequired},
		{"clickhouse no database", &proto.Exception{Code: 81}, ProblemUnknownDatabase},
		{"redis wrong password", errors.New("WRONGPASS invalid username-password pair"), ProblemAuth},
		{"redis password required", errors.New("NOAUTH Authentication required."), ProblemPasswordRequired},
		{"refused", &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, ProblemRefused},
		{"refused on Windows", &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connectex", syscall.Errno(10061))}, ProblemRefused},
		// pg_hba.conf rejections and unknown roles: not a wrong password.
		{"pg 28000", &pgconn.PgError{Code: "28000"}, ProblemUnknown},
		{"host not found", &net.DNSError{Name: "nowhere.invalid", IsNotFound: true}, ProblemHostNotFound},
		{"timeout", context.DeadlineExceeded, ProblemTimeout},
		{"unknown authority", x509.UnknownAuthorityError{}, ProblemTLS},
		{"certificate not verified", &tls.CertificateVerificationError{}, ProblemTLS},
		{"ssh auth", errors.New("ssh: unable to authenticate, attempted methods [none password]"), ProblemSSHAuth},
		{"ssh host key", &sshtunnel.HostKeyError{Host: "bastion:22", Fingerprint: "SHA256:x", Mismatch: true}, ProblemSSHHostKey},
		{"tunnel closed", &TunnelClosedError{Err: errors.New("EOF")}, ProblemTunnelClosed},
		{"keychain", &SecretReadError{Name: "password", Err: errors.New("locked")}, ProblemKeychain},
		{"read-only setting refused", &mysql.MySQLError{Number: 1235, Message: "function READ ONLY has only noop implementation in tidb now, use tidb_enable_noop_functions to enable these functions"}, ProblemReadOnlyRefused},
		{"another feature not supported", &mysql.MySQLError{Number: 1235, Message: "This version of MySQL doesn't yet support 'x'"}, ProblemUnknown},
		{"unknown", errors.New("something else"), ProblemUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ClassifyConnectError(c.err); got != c.want {
				t.Errorf("ClassifyConnectError(%v) = %v, want %v", c.err, got, c.want)
			}
			if got := ClassifyConnectError(fmt.Errorf("x: %w", c.err)); got != c.want {
				t.Errorf("wrapped: ClassifyConnectError = %v, want %v", got, c.want)
			}
		})
	}

	if hint := ProblemUnknown.Hint(); hint != "" {
		t.Errorf("ProblemUnknown.Hint() = %q, want empty", hint)
	}

	// A pg error quoting the password is redacted to text only, yet keeps its class.
	cfg := Config{Password: "hunter2secret"}
	quoting := &pgconn.PgError{Code: "28P01", Message: "password hunter2secret rejected"}
	redacted := redact(fmt.Errorf("connect: %w", quoting), cfg)
	var pgErr *pgconn.PgError
	if errors.As(redacted, &pgErr) {
		t.Fatalf("redacted error still reaches the PgError: %v", redacted)
	}
	if got := ClassifyConnectError(redacted); got != ProblemAuth {
		t.Errorf("redacted: ClassifyConnectError = %v, want %v", got, ProblemAuth)
	}
}

// TestHintsForEveryKind gives every known problem a hint to show.
func TestHintsForEveryKind(t *testing.T) {
	for k := ProblemUnknown + 1; k <= lastProblemKind; k++ {
		if k.Hint() == "" {
			t.Errorf("ProblemKind %d has no hint", k)
		}
	}
}

// A read-only connection saved as MySQL that reaches TiDB fails to
// connect, as TiDB refuses the read-only setting: the hint names the fix.
func TestIntegrationTiDBRefusesReadOnlyAsMySQL(t *testing.T) {
	servers.Integration(t)
	cfg := fixtureOf(t, TiDB).cfg
	cfg.Engine, cfg.ReadOnly = MySQL, true
	d, err := Open(context.Background(), cfg, nil)
	if err == nil {
		d.Close()
		t.Fatal("connected")
	}
	if kind := ClassifyConnectError(err); kind != ProblemReadOnlyRefused || !strings.Contains(kind.Hint(), "engine to TiDB") {
		t.Fatalf("%v: %v %q", err, kind, kind.Hint())
	}
}

// A proxy that is down, or refuses its user and password, is the proxy's
// problem, whatever the engine; a server the proxy cannot reach is the
// server's. The error keeps its text, which names the proxy.
func TestClassifyProxyError(t *testing.T) {
	t.Parallel()
	socks := proxytest.SOCKS5(t, "proxy-user", "proxy-pass")
	web := proxytest.HTTP(t, "web-user", "web-pass")
	down := ProxyConfig{Kind: netproxy.SOCKS5, Host: "127.0.0.1", Port: deadPort(t)}
	wrong := func(p netproxy.Config) ProxyConfig {
		c := proxyOf(p)
		c.Password = "wrong-pass"
		return c
	}
	server := func(p netproxy.Config) ProxyConfig { return proxyOf(p) }
	ssh, known := trustedSSH(t)
	dead := deadPort(t)
	pg := Config{Name: "pg", Engine: Postgres, Host: "127.0.0.1", Port: dead, User: "postgres", Database: "postgres"}
	redis := Config{Name: "r", Engine: Redis, Host: "127.0.0.1", Port: dead}
	mongo := Config{Name: "m", Engine: MongoDB, Host: "127.0.0.1", Port: dead}
	for _, c := range []struct {
		name  string
		cfg   Config
		proxy ProxyConfig
		ssh   bool
		want  ConnectStage
		// driverText: the error is the driver's, which dialed a local port
		// forwarding through the proxy and saw it close; it keeps that text.
		driverText bool
	}{
		{"pg proxy down", pg, down, false, StageProxy, true},
		{"redis proxy down", redis, down, false, StageProxy, false},
		{"mongo proxy down", mongo, down, false, StageProxy, false},
		{"ssh proxy down", pg, down, true, StageProxy, false},
		{"pg socks5 login refused", pg, wrong(socks), false, StageProxy, true},
		{"pg http login refused", pg, wrong(web), false, StageProxy, true},
		{"redis socks5 login refused", redis, wrong(socks), false, StageProxy, false},
		{"redis http login refused", redis, wrong(web), false, StageProxy, false},
		{"redis socks5 server refused", redis, server(socks), false, StageServer, false},
		{"redis http server refused", redis, server(web), false, StageServer, false},
		{"pg socks5 server refused", pg, server(socks), false, StageServer, false},
		// Some proxies answer so for a server beyond them that is down.
		{"redis socks5 general failure", redis, answeringSOCKS(t, 0x01), false, StageServer, false},
		{"redis http 404", redis, answeringHTTP(t, 404), false, StageServer, false},
		{"redis http 400", redis, answeringHTTP(t, 400), false, StageServer, false},
		{"redis socks5 not allowed", redis, answeringSOCKS(t, 0x02), false, StageProxy, false},
		{"redis http 403", redis, answeringHTTP(t, 403), false, StageProxy, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cfg := c.cfg
			cfg.Proxy = c.proxy
			if c.ssh {
				cfg.SSH = ssh
			}
			// MongoDB waits for a server until its context ends.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			s, err := OpenStore(ctx, cfg, []string{known})
			if err == nil {
				s.Close()
				t.Fatal("connected")
			}
			kind := ClassifyConnectError(err)
			if (kind == ProblemProxy) != (c.want == StageProxy) {
				t.Errorf("ClassifyConnectError(%v) = %v", err, kind)
			}
			if got := HopOf(err); got != c.want {
				t.Errorf("HopOf(%v) = %v, want %v", err, got, c.want)
			}
			if c.want == StageProxy && !c.driverText && !strings.Contains(err.Error(), "proxy "+net.JoinHostPort(c.proxy.Host, strconv.Itoa(c.proxy.Port))) {
				t.Errorf("the error does not name the proxy: %v", err)
			}
			if strings.Contains(err.Error(), "wrong-pass") {
				t.Errorf("the error shows the proxy's password: %v", err)
			}
		})
	}
	if ProblemProxy.Hint() == "" {
		t.Error("ProblemProxy has no hint")
	}
}

// answeringSOCKS is a SOCKS5 proxy that answers every connect with code.
func answeringSOCKS(t *testing.T, code byte) ProxyConfig {
	return answering(t, netproxy.SOCKS5, func(c net.Conn) {
		buf := make([]byte, 262)
		c.Read(buf) // the ways of logging in
		c.Write([]byte{0x05, 0x00})
		c.Read(buf) // the connect
		c.Write([]byte{0x05, code, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	})
}

// answeringHTTP is an HTTP proxy that answers every CONNECT with status.
func answeringHTTP(t *testing.T, status int) ProxyConfig {
	return answering(t, netproxy.HTTP, func(c net.Conn) {
		c.Read(make([]byte, 4096))
		fmt.Fprintf(c, "HTTP/1.1 %d Nope\r\nContent-Length: 0\r\n\r\n", status)
	})
}

// answering is a proxy of kind that answers each connection with answer.
func answering(t *testing.T, kind string, answer func(net.Conn)) ProxyConfig {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				answer(c)
			}()
		}
	}()
	return ProxyConfig{Kind: kind, Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port}
}

// A driver's own cause, as a member's refused login, stays its cause when
// another dial through the proxy failed; a cause it cannot tell is the
// proxy's.
func TestProxyFailureKeepsDriversCause(t *testing.T) {
	proxyErr := &netproxy.Error{Proxy: "127.0.0.1:1080", Err: errors.New("connection refused")}
	auth := errors.New("connection() error occurred during connection handshake: auth error: sasl conversation error: unable to authenticate using mechanism \"SCRAM-SHA-256\": (AuthenticationFailed) Authentication failed.")
	if kind := ClassifyConnectError(withProxyFailure(auth, proxyErr)); kind != ProblemAuth {
		t.Errorf("a member's refused login: %v", kind)
	}
	if kind := ClassifyConnectError(withProxyFailure(errors.New("server selection error: connection closed"), proxyErr)); kind != ProblemProxy {
		t.Errorf("an unknown cause: %v", kind)
	}
}

// An SSH host that refuses the connection is a refused connection, as a
// server's, yet it happened at the SSH tunnel; a server the SSH host
// cannot reach is the server's.
func TestHopOfSSHHost(t *testing.T) {
	ssh, known := trustedSSH(t)
	dead := deadPort(t)
	ctx := context.Background()
	cfg := Config{Name: "r", Engine: Redis, Host: "127.0.0.1", Port: dead}
	cfg.SSH = ssh
	cfg.SSH.Port = deadPort(t)
	_, err := OpenRedis(ctx, cfg, []string{known})
	if kind := ClassifyConnectError(err); kind != ProblemRefused {
		t.Errorf("SSH host down: ClassifyConnectError(%v) = %v, want ProblemRefused", err, kind)
	}
	if hop := HopOf(err); hop != StageSSH {
		t.Errorf("SSH host down: HopOf(%v) = %v, want StageSSH", err, hop)
	}
	cfg.SSH = ssh
	if _, err = OpenRedis(ctx, cfg, []string{known}); err == nil {
		t.Fatal("connected to a server that is down")
	}
	if hop := HopOf(err); hop != StageServer {
		t.Errorf("server down beyond SSH: HopOf(%v) = %v, want StageServer", err, hop)
	}
	// A redacted error keeps where it came from.
	quoting := fmt.Errorf("sshtunnel: dial bastion:22: %w %s", &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, "hunter2secret")
	if hop := HopOf(redact(&sshtunnel.HopError{Op: "dial", Addr: "bastion:22", Err: quoting}, Config{SSH: SSHConfig{Password: "hunter2secret"}})); hop != StageSSH {
		t.Errorf("redacted: HopOf = %v, want StageSSH", hop)
	}
}

// Each problem belongs to one step of the route; one the app cannot place
// is the server's.
func TestProblemHop(t *testing.T) {
	want := map[ProblemKind]ConnectStage{
		ProblemUnknown:          StageServer,
		ProblemAuth:             StageServer,
		ProblemPasswordRequired: StageServer,
		ProblemUnknownDatabase:  StageServer,
		ProblemRefused:          StageServer,
		ProblemHostNotFound:     StageServer,
		ProblemTimeout:          StageServer,
		ProblemTLS:              StageServer,
		ProblemSSHAuth:          StageSSH,
		ProblemSSHHostKey:       StageSSH,
		ProblemTunnelClosed:     StageSSH,
		ProblemKeychain:         StageSecrets,
		ProblemReadOnlyRefused:  StageServer,
		ProblemProxy:            StageProxy,
		ProblemClearTextRefused: StageServer,
		ProblemVersion:          StageServer,
	}
	for k := ProblemUnknown; k <= lastProblemKind; k++ {
		w, ok := want[k]
		if !ok {
			t.Errorf("ProblemKind %d is not in the table", k)
			continue
		}
		if got := k.Hop(); got != w {
			t.Errorf("ProblemKind %d: Hop() = %v, want %v", k, got, w)
		}
	}
	if len(want) != int(lastProblemKind)+1 {
		t.Errorf("the table has %d kinds, the package %d", len(want), lastProblemKind+1)
	}
}
