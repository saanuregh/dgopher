package db

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"
	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/servers"
)

// quackConfig is the quack service's plain HTTP listener, with its
// token.
func quackConfig(s servers.Server) Config {
	return Config{Name: "quack", Engine: Quack, Host: servers.Host, Port: s.Port, Password: s.Password}
}

// openQuack opens cfg against the quack service, with DuckDB's extensions
// in a home of the test's own; pin, when set, first pins the certificate.
func openQuack(t *testing.T, cfg Config, pin bool) *DB {
	t.Helper()
	servers.Integration(t)
	skipUnlessRunning(t, cfg)
	if pin {
		cfg.TLS, cfg.TLSFingerprint = TLSVerifyFull, quackFingerprint(t)
	}
	duckhome.Isolate(t, "httpfs", "quack")
	d, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// quackFingerprint reads the SHA-256 of the TLS listener's certificate.
func quackFingerprint(t *testing.T) string {
	t.Helper()
	conn, err := tls.Dial("tcp", servers.QuackTLS.Address(), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("read the certificate: %v", err)
	}
	defer conn.Close()
	sum := sha256.Sum256(conn.ConnectionState().PeerCertificates[0].Raw)
	return hex.EncodeToString(sum[:])
}

func quackValue(t *testing.T, d *DB, q string) string {
	t.Helper()
	var v string
	if err := d.SQL.QueryRow(q).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

// A Quack connection works in the server's database: the catalog,
// edits, transactions, the server's version, and no token in what
// DuckDB shows of its databases.
func TestIntegrationQuackConnect(t *testing.T) {
	cfg := quackConfig(servers.Quack)
	d := openQuack(t, cfg, false)
	ctx := context.Background()

	if got := quackValue(t, d, "SELECT current_database()"); got != quackCatalog {
		t.Fatalf("current database %q, want %q", got, quackCatalog)
	}
	schemas, err := d.Dialect.Schemas(ctx, d.SQL)
	if err != nil || !strings.Contains(strings.Join(schemas, ","), "shop") {
		t.Fatalf("schemas %v %v, want shop among them", schemas, err)
	}
	objs, err := d.Dialect.Objects(ctx, d.SQL, "shop")
	if err != nil || len(objs) != 1 || objs[0].Name != "orders" {
		t.Fatalf("objects %+v %v, want orders", objs, err)
	}
	cols, err := d.Dialect.Columns(ctx, d.SQL, "shop", "orders")
	if err != nil || len(cols) != 3 || !cols[0].PrimaryKey {
		t.Fatalf("columns %+v %v, want 3 with id the key", cols, err)
	}

	if _, err := d.SQL.Exec("UPDATE shop.orders SET total = 13 WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.SQL.Exec("UPDATE shop.orders SET total = 12.50 WHERE id = 1") })
	tx, err := d.SQL.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("DELETE FROM shop.orders"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := quackValue(t, d, "SELECT count(*)::VARCHAR FROM shop.orders WHERE id = 1 AND total = 13"); got != "1" {
		t.Fatalf("after the rollback, %s rows, want the update kept", got)
	}

	if v := d.ServerVersion(ctx); !strings.HasPrefix(v, "v") {
		t.Fatalf("server version %q", v)
	}
	if d.TLSState() != "no TLS" {
		t.Fatalf("TLS state %q", d.TLSState())
	}
	if opts := quackValue(t, d, "SELECT string_agg(options::VARCHAR, ';') FROM duckdb_databases()"); strings.Contains(opts, cfg.Password) {
		t.Fatalf("duckdb_databases() shows the token: %s", opts)
	}
	// A statement without the server's tables runs here: it may read no
	// URL, as a DuckDB file without cloud access may not.
	var text string
	err = d.SQL.QueryRow("SELECT content FROM read_text('http://" + servers.Quack.Address() + "/x')").Scan(&text)
	if err == nil || !strings.Contains(err.Error(), "disabled by configuration") {
		t.Fatalf("a URL read: %v, want it refused", err)
	}
}

// A wrong token, and a wrong pin, are told apart, without the token.
func TestIntegrationQuackRefusals(t *testing.T) {
	cfg := quackConfig(servers.Quack)
	servers.Integration(t)
	skipUnlessRunning(t, cfg)
	duckhome.Isolate(t, "httpfs", "quack")
	ctx := context.Background()

	cfg.Password = "wrong-token-xyz"
	_, err := Open(ctx, cfg, nil)
	if ClassifyConnectError(err) != ProblemAuth || strings.Contains(err.Error(), cfg.Password) {
		t.Fatalf("wrong token: %v (%v)", err, ClassifyConnectError(err))
	}

	tlsCfg := quackConfig(servers.QuackTLS)
	tlsCfg.TLS, tlsCfg.TLSFingerprint = TLSVerifyFull, strings.Repeat("ab", 32)
	_, err = Open(ctx, tlsCfg, nil)
	if ClassifyConnectError(err) != ProblemTLS {
		t.Fatalf("wrong pin: %v (%v)", err, ClassifyConnectError(err))
	}

	tlsCfg.TLSFingerprint = ""
	_, err = Open(ctx, tlsCfg, nil)
	if ClassifyConnectError(err) != ProblemTLS {
		t.Fatalf("self-signed, unpinned: %v (%v)", err, ClassifyConnectError(err))
	}
}

// A pinned certificate is trusted whatever names it.
func TestIntegrationQuackPinned(t *testing.T) {
	d := openQuack(t, quackConfig(servers.QuackTLS), true)
	if got := quackValue(t, d, "SELECT count(*)::VARCHAR FROM shop.orders"); got != "3" {
		t.Fatalf("%s orders", got)
	}
	if d.TLSState() != "TLS" {
		t.Fatalf("TLS state %q", d.TLSState())
	}
}

// Cancelling stops the statement on the server, which a local interrupt
// does not, and the session goes on.
func TestIntegrationQuackCancel(t *testing.T) {
	d := openQuack(t, quackConfig(servers.Quack), false)
	s, err := d.Session(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	slow := "SELECT count(*) FROM shop.orders a, shop.orders b, shop.orders c, shop.orders d, shop.orders e, shop.orders f, " +
		"shop.orders g, shop.orders h, shop.orders i, shop.orders j, shop.orders k, shop.orders l, shop.orders m, shop.orders n, " +
		"shop.orders o, shop.orders p, shop.orders q, shop.orders r, shop.orders s, shop.orders t, shop.orders u, shop.orders v, " +
		"range(1000000000) w"
	start := time.Now()
	err = queryErr(s, cancelAt(t, 2*time.Second), slow)
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want cancelled", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("the cancel took %s", took)
	}
	if err := queryErr(s, context.Background(), "SELECT count(*) FROM shop.orders"); err != nil {
		t.Fatalf("after the cancel: %v", err)
	}
}

// Without its extensions, a Quack connection stops before reaching the
// server and names them all.
func TestQuackNeedsExtensions(t *testing.T) {
	duckhome.Isolate(t)
	_, err := Open(context.Background(), Config{Name: "q", Engine: Quack, Host: "127.0.0.1", Port: 1, Password: "x"}, nil)
	var need *ExtensionsNeededError
	if !errors.As(err, &need) || strings.Join(need.Names, ",") != "httpfs,quack" {
		t.Fatalf("got %v, want the two extensions named", err)
	}
}

// Through an SSH tunnel DuckDB reaches the server at 127.0.0.1: TLS
// there is pinned, and spoken although the address is local.
func TestIntegrationQuackThroughSSH(t *testing.T) {
	s := sshtest.Start(t, "secret", nil)
	known := filepath.Join(t.TempDir(), "known_hosts")
	if err := sshtunnel.Trust(known, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	cfg := quackConfig(servers.QuackTLS)
	servers.Integration(t)
	skipUnlessRunning(t, cfg)
	cfg.TLS, cfg.TLSFingerprint = TLSVerifyFull, quackFingerprint(t)
	cfg.SSH = SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "tester", Password: "secret"}
	duckhome.Isolate(t, "httpfs", "quack")
	d, err := Open(context.Background(), cfg, []string{known})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	if got := quackValue(t, d, "SELECT count(*)::VARCHAR FROM shop.orders"); got != "3" || d.RouteDone() == nil {
		t.Fatalf("%s orders, route %v", got, d.RouteDone())
	}
}

// The certificate read to be pinned is the one DuckDB checks; a plain
// listener says it has no TLS.
func TestIntegrationReadServerCertificate(t *testing.T) {
	cfg := quackConfig(servers.QuackTLS)
	servers.Integration(t)
	skipUnlessRunning(t, cfg)
	ctx := context.Background()
	got, err := ReadServerCertificate(ctx, cfg, nil)
	if err != nil || got.Fingerprint != quackFingerprint(t) || !got.SelfSigned {
		t.Fatalf("got %+v %v", got, err)
	}
	if _, err := ReadServerCertificate(ctx, quackConfig(servers.Quack), nil); err == nil || !strings.Contains(err.Error(), "without TLS") {
		t.Fatalf("plain listener: %v", err)
	}
}
