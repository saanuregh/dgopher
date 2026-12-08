package db

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"dgopher/internal/netproxy"
	"dgopher/internal/secretcmd"
	"dgopher/internal/sshtunnel"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/otan/gopgkrb5"
	"modernc.org/sqlite"
)

// appName is how the app introduces itself to servers that ask.
const appName = "DGopher"

// DB is an open SQL connection pool, with what it needs to read the
// schema and to start sessions.
type DB struct {
	Config  Config
	Dialect Dialect
	SQL     *sql.DB

	// who is the connection the pool's sends are recorded as, shared with
	// the pools of its other databases.
	who *sendsAs

	// route is the local port the driver reaches the server by, through
	// an SSH tunnel or a proxy, nil when it connects directly; the DB
	// closes it when it owns it, as its other databases do not.
	route     route
	ownsRoute bool
	// single is set when the pool holds exactly one connection, which
	// every session shares: in-memory SQLite, private to its connection,
	// and DuckDB. DuckDB's driver opens one database per connector, which
	// all its connections share, but how their concurrent writes conflict
	// is unchecked.
	single bool
	// sharedTx is the transaction of that one connection, which all its
	// sessions see.
	txMu     sync.Mutex
	sharedTx TxState
	txOwner  *Session // the session that began sharedTx
	// lastTxID is DuckDB's transaction id as read after the last statement
	// on that connection (duckTxState).
	lastTxID int64

	// tlsState is whether the connection opened over TLS, as TLSState
	// says it.
	tlsState string

	// mysqlConnector makes the MySQL pool's connections, and those outside
	// it that cancel a statement (killQuery), the same way: through the
	// tunnel or proxy, with the TLS and identity token of the pool's.
	mysqlConnector driver.Connector
	// apart makes connections to the pool's database outside the pool
	// (Apart); nil for an engine without them.
	apart driver.Connector

	mu        sync.Mutex
	databases map[string]*DB // other databases of a PostgreSQL server
	// sessions are the pool's sessions not closed yet (KeepAlive).
	sessions map[*Session]struct{}

	catalog catalogLog

	// used is when the pool, or one of its other databases', last sent
	// something to the server, since clockStart (LastUsed).
	used *atomic.Int64

	// retired counts RetireConnections, which its connections compare
	// with (wire.retired).
	retired *atomic.Int64
}

// route is a local port leading to the server: an SSH tunnel's or a
// proxy's.
type route interface {
	LocalPort() int
	Close() error
	Done() <-chan struct{}
	Err() error
}

// RouteDone closes when the SSH tunnel the pool connects through ends; nil
// when there is none.
func (d *DB) RouteDone() <-chan struct{} {
	if d.route == nil {
		return nil
	}
	return d.route.Done()
}

// RouteErr is why the route ended, as a *TunnelClosedError, nil while it runs
// or after the pool closed it.
func (d *DB) RouteErr() error {
	if d.route == nil {
		return nil
	}
	if err := d.route.Err(); err != nil {
		return &TunnelClosedError{Err: err}
	}
	return nil
}

// endpoint is where the driver connects, and the host its certificate
// must name.
type endpoint struct {
	host       string
	port       int
	serverName string
}

// openRoute starts the SSH tunnel of a configuration, or the forwarding
// through its proxy, if it has either, and returns where the driver
// should connect.
func openRoute(ctx context.Context, cfg *Config, knownHosts []string) (endpoint, route, error) {
	ep := endpoint{host: cfg.Host, port: cfg.port(), serverName: cfg.Host}
	var r route
	var err error
	switch {
	case cfg.SSH.Enabled:
		r, err = sshtunnel.Open(ctx, sshConfig(cfg), cfg.Host, cfg.port(), knownHosts)
	case cfg.Proxy.Kind != "":
		r, err = netproxy.Forward(net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.port())), cfg.Proxy.dialer())
	default:
		return ep, nil, nil
	}
	if err != nil {
		return ep, nil, err
	}
	ep.host, ep.port = "127.0.0.1", r.LocalPort()
	return ep, r, nil
}

// sshConfig is the SSH server a configuration reaches its database
// through.
func sshConfig(cfg *Config) sshtunnel.Config {
	jumps, _ := cfg.SSH.Jumps() // Validate refused them, when they do not read
	return sshtunnel.Config{
		Jumps:         jumps,
		Dial:          cfg.Proxy.dialer(),
		Host:          cfg.SSH.Host,
		Port:          cfg.SSH.Port,
		User:          cfg.SSH.User,
		Password:      cfg.SSH.Password,
		KeyPath:       cfg.SSH.KeyPath,
		KeyPassphrase: cfg.SSH.KeyPassphrase,
		UseAgent:      cfg.SSH.UseAgent,
	}
}

// tlsConfig returns the TLS settings of a mode, nil for none, with the
// client certificate when there is one.
func tlsConfig(cfg *Config, serverName string) (*tls.Config, error) {
	tc, err := serverTLS(cfg, serverName)
	if tc == nil || err != nil || cfg.CertFile == "" {
		return tc, err
	}
	cert, err := tls.LoadX509KeyPair(ExpandPath(cfg.CertFile), ExpandPath(cfg.KeyFile))
	if err != nil {
		return nil, fmt.Errorf("reading the client certificate: %w", err)
	}
	tc.Certificates = []tls.Certificate{cert}
	return tc, nil
}

// serverTLS returns how a mode trusts the server, nil for no TLS.
func serverTLS(cfg *Config, serverName string) (*tls.Config, error) {
	switch cfg.TLS {
	case "", TLSDisable:
		return nil, nil
	case TLSPrefer, TLSRequire:
		// Encrypted but unverified, as PostgreSQL's sslmode=require.
		return &tls.Config{InsecureSkipVerify: true, ServerName: serverName}, nil
	case TLSVerifyFull:
		tc := &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12}
		if cfg.CAFile != "" {
			pem, err := os.ReadFile(ExpandPath(cfg.CAFile))
			if err != nil {
				return nil, fmt.Errorf("reading the CA certificate: %w", err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("%s holds no PEM certificate", cfg.CAFile)
			}
			tc.RootCAs = pool
		}
		return tc, nil
	}
	return nil, fmt.Errorf("unknown TLS mode %q", cfg.TLS)
}

// Open connects to a SQL database and checks the connection.
// knownHosts are the known_hosts files an SSH tunnel verifies hosts with.
func Open(ctx context.Context, cfg Config, knownHosts []string) (*DB, error) {
	if !cfg.Engine.IsSQL() {
		return nil, fmt.Errorf("%s is not a SQL database", cfg.Engine.Label())
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	// A proxy alone only listens here, and is dialed as the driver first
	// connects: its stage, then the server's, are reported before either
	// is reached.
	reportRoute(ctx, &cfg)
	ep, r, err := openRoute(ctx, &cfg, knownHosts)
	if err != nil {
		return nil, redact(err, cfg)
	}
	reportStage(ctx, StageServer)
	d, err := openWith(ctx, cfg, ep, r)
	if err != nil {
		if f, ok := r.(*netproxy.Forwarder); ok {
			err = withProxyFailure(err, f.DialErr())
		}
		if r != nil {
			r.Close()
		}
		return nil, redact(err, cfg)
	}
	d.ownsRoute = r != nil
	reportStage(ctx, StageDone)
	return d, nil
}

// openWith opens the pool of a connection's own database.
func openWith(ctx context.Context, cfg Config, ep endpoint, r route) (*DB, error) {
	return openWire(ctx, cfg, ep, r, wire{who: newSendsAs(cfg), engine: cfg.Engine})
}

// openWire opens a pool that records its sends as w's.
func openWire(ctx context.Context, cfg Config, ep endpoint, r route, w wire) (*DB, error) {
	tc, err := tlsConfig(&cfg, ep.serverName)
	if err != nil {
		return nil, err
	}
	rules, ok := SQL(cfg.Engine)
	if !ok {
		return nil, fmt.Errorf("%s is not a SQL database", cfg.Engine.Label())
	}
	w.retired = new(atomic.Int64)
	w.statements = cfg.OnConnectStatements()
	p, err := rules.open(ctx, cfg, ep, tc, w)
	if err != nil {
		return nil, err
	}
	sqldb, single := p.sql, p.single
	if single {
		sqldb.SetMaxOpenConns(1)
		sqldb.SetMaxIdleConns(1)
	} else {
		sqldb.SetMaxOpenConns(8)
		sqldb.SetMaxIdleConns(pooledIdleConns)
		sqldb.SetConnMaxIdleTime(5 * time.Minute)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := sqldb.PingContext(pingCtx); err != nil {
		sqldb.Close()
		return nil, redact(err, cfg)
	}
	d := &DB{Config: cfg, Dialect: DialectOf(cfg.Engine), SQL: sqldb, who: w.who, route: r, single: single, mysqlConnector: p.connector, apart: p.apart, used: new(atomic.Int64),
		retired: w.retired}
	d.touch()
	d.tlsState = rules.tlsState(pingCtx, sqldb, cfg, p.tls)
	return d, nil
}

// pooledIdleConns is how many idle connections a pool of more than one
// keeps.
const pooledIdleConns = 2

// RetireConnections closes the pool's idle connections, and those in use
// once given back, so that none opened until now is used again: each
// keeps the settings the server gave it as it opened, as a database's
// own. A pool of one connection keeps it.
func (d *DB) RetireConnections() {
	if d.single || d.retired == nil {
		return
	}
	d.retired.Add(1)
	d.SQL.SetMaxIdleConns(0)
	d.SQL.SetMaxIdleConns(pooledIdleConns)
}

// openedPool is what an engine's open makes.
type openedPool struct {
	sql *sql.DB
	// connector makes the pool's connections, for the MySQL pool's
	// mysqlConnector; nil for the other engines.
	connector driver.Connector
	// apart makes connections to the pool's database outside the pool,
	// for DB.Apart; nil for an engine without them.
	apart driver.Connector
	// single: the pool is one connection every session shares.
	single bool
	// tls is the TLS configuration the pool connects with, nil for none.
	tls *tls.Config
}

// TLSState says whether the connection opened over TLS, "TLS" or
// "no TLS", as the server negotiated it: under prefer either may be. ""
// for a file, or when it could not be read.
func (d *DB) TLSState() string { return d.tlsState }

func tlsWord(on bool) string {
	if on {
		return "TLS"
	}
	return "no TLS"
}

// negotiatedMySQLTLS reads whether a connection of a MySQL pool uses TLS,
// from the session's cipher.
func negotiatedMySQLTLS(ctx context.Context, sqldb *sql.DB) string {
	var name, cipher string
	if err := sqldb.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Ssl_cipher'").Scan(&name, &cipher); err != nil {
		return ""
	}
	return tlsWord(cipher != "")
}

// negotiatedPostgresTLS reads whether a connection of a PostgreSQL pool
// uses TLS, from pgx's connection.
func negotiatedPostgresTLS(ctx context.Context, sqldb *sql.DB) string {
	conn, err := sqldb.Conn(ctx)
	if err != nil {
		return ""
	}
	defer conn.Close()
	state := ""
	conn.Raw(func(dc any) error {
		if c, ok := driverConn(dc).(*stdlib.Conn); ok {
			_, on := c.Conn().PgConn().Conn().(*tls.Conn)
			state = tlsWord(on)
		}
		return nil
	})
	return state
}

func init() {
	// A server asking for Kerberos gets the ticket of the user's kinit:
	// the credentials cache of KRB5CCNAME, as /etc/krb5.conf or
	// KRB5_CONFIG configure; on Windows, the user's own credentials.
	pgconn.RegisterGSSProvider(func() (pgconn.GSS, error) {
		gss, err := gopgkrb5.NewGSS()
		if err != nil {
			return nil, fmt.Errorf("Kerberos: %w", err)
		}
		return gss, nil
	})
}

func openPostgres(cfg Config, ep endpoint, tc *tls.Config, w wire) (*sql.DB, error) {
	pc, err := postgresConfig(cfg, ep, tc)
	if err != nil {
		return nil, err
	}
	opts := []stdlib.OptionOpenDB{stdlib.OptionShouldPing(postgresShouldPing)}
	if cfg.Identity != "" {
		opts = append(opts, stdlib.OptionBeforeConnect(func(ctx context.Context, cc *pgx.ConnConfig) error {
			token, err := identityToken(ctx, cfg)
			cc.Password = token
			return err
		}))
	}
	return sql.OpenDB(w.connector(stdlib.GetConnector(*pc, opts...))), nil
}

// postgresConfig is the pgx configuration of a connection, made of the
// connection's settings alone. pgx, as libpq, also reads the PG*
// environment variables, ~/.pgpass, the service file and the files under
// ~/.postgresql: every setting they could give is set here, so that none
// of them changes where the connection goes, as whom, or how it uses TLS.
func postgresConfig(cfg Config, ep endpoint, tc *tls.Config) (*pgx.ConnConfig, error) {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(cfg.User, cfg.Password),
		Host:   net.JoinHostPort(ep.host, strconv.Itoa(ep.port)),
		Path:   "/" + cfg.Database,
	}
	q := url.Values{}
	q.Set("connect_timeout", "15")
	switch cfg.TLS {
	case "", TLSDisable:
		q.Set("sslmode", "disable")
	case TLSPrefer:
		q.Set("sslmode", "prefer")
	default:
		q.Set("sslmode", "require")
	}
	// Empty, they hide what the environment and the home directory hold:
	// PGSSLROOTCERT=system alone would turn prefer into verify-full.
	for _, k := range []string{"sslrootcert", "sslcert", "sslkey", "sslpassword", "passfile", "require_auth",
		"min_protocol_version", "max_protocol_version"} {
		q.Set(k, "")
	}
	q.Set("sslnegotiation", "postgres")
	q.Set("sslsni", "1")
	q.Set("target_session_attrs", "any")
	q.Set("channel_binding", "prefer")
	u.RawQuery = q.Encode()
	pc, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, redact(err, cfg)
	}
	// The URL leaves out what is empty, which pgx then fills from the
	// environment, the operating system's user, or ~/.pgpass.
	pc.Database, pc.Password = cfg.Database, cfg.Password
	pc.User = cfg.User
	if pc.User == "" {
		pc.User = osUserName()
	}
	pc.KerberosSrvName, pc.KerberosSpn = "", ""
	// Only the app's parameters: PGOPTIONS, PGTZ, PGAPPNAME and a service
	// file's would land here too. Set here rather than in the URL, whose
	// query writes a space as +.
	pc.RuntimeParams = map[string]string{"application_name": appName}
	if cfg.TLS == TLSPrefer || cfg.TLS == TLSRequire {
		// A server that declines TLS, or whoever sits in the middle with a
		// certificate of its own, which neither mode checks, would
		// otherwise be sent the password as it is.
		pc.RequireAuth = "!password"
	}
	// A cancelled query asks the server to stop it, and keeps the
	// connection, its session settings and its transaction; pgx would
	// otherwise close the connection.
	pc.BuildContextWatcherHandler = func(c *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: c, DeadlineDelay: 10 * time.Second}
	}
	if tc != nil {
		// Our own TLS settings: verification against the real host name
		// even through a tunnel, and the CA the user chose.
		pc.TLSConfig = tc
		for _, fb := range pc.Fallbacks {
			if fb.TLSConfig != nil {
				fb.TLSConfig = tc
			}
		}
	}
	if cfg.ReadOnly {
		// The server refuses writes in every transaction of the session.
		pc.RuntimeParams["default_transaction_read_only"] = "on"
	}
	return pc, nil
}

// osUserName is the user PostgreSQL's clients log in as when none is
// given: the operating system's, without a Windows domain.
func osUserName() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	name := u.Username
	if i := strings.LastIndex(name, `\`); i >= 0 {
		name = name[i+1:]
	}
	return name
}

// openMySQL returns the pool of a MySQL server, and the connector that
// makes its connections; readOnly is the session variable that makes a
// read-only connection's transactions read-only, "" for a server that has
// none, where the app's check alone refuses writes.
func openMySQL(cfg Config, ep endpoint, tc *tls.Config, w wire, readOnly string) (*sql.DB, driver.Connector, error) {
	mc := mysql.NewConfig()
	mc.User = cfg.User
	mc.Passwd = cfg.Password
	mc.Net = "tcp"
	mc.Addr = net.JoinHostPort(ep.host, strconv.Itoa(ep.port))
	mc.DBName = cfg.Database
	mc.Timeout = 15 * time.Second
	mc.ConnectionAttributes = "program_name:" + appName
	// Rows matched, not only those changed: an edit must touch exactly
	// one row, even one already holding the new value.
	mc.ClientFoundRows = true
	// Prefer is the driver's "preferred": unverified TLS when the server
	// offers it, else plain text; here with the client certificate too.
	mc.TLS, mc.AllowFallbackToPlaintext = tc, cfg.TLS == TLSPrefer
	// LDAP, PAM and the clouds' identities take the password, or the
	// token, as it is; Validate keeps that to TLS.
	mc.AllowCleartextPasswords = cfg.ClearTextPassword || cfg.Identity != ""
	// With a BeforeConnect the driver gives each connection a copy of the
	// configuration; without, prefer's fallback to plain text clears the
	// TLS of the one configuration every later connection of the pool
	// shares, which then never asks for TLS again.
	beforeConnect := func(context.Context, *mysql.Config) error { return nil }
	if cfg.Identity != "" {
		beforeConnect = func(ctx context.Context, c *mysql.Config) error {
			token, err := identityToken(ctx, cfg)
			c.Passwd = token
			return err
		}
	}
	if err := mc.Apply(mysql.BeforeConnect(beforeConnect)); err != nil {
		return nil, nil, err
	}
	var onConnect []string
	if cfg.ReadOnly && readOnly != "" {
		// Sent as SET on every new connection.
		mc.Params = map[string]string{readOnly: "1"}
		onConnect = append(onConnect, "SET "+readOnly+" = 1")
	}
	inner, err := mysql.NewConnector(mc)
	if err != nil {
		return nil, nil, err
	}
	conn := w.connector(inner, onConnect...)
	return sql.OpenDB(conn), conn, nil
}

// openClickHouse opens a pool; sendsReadOnly has each query refuse writes.
func openClickHouse(cfg Config, ep endpoint, tc *tls.Config, w wire, sendsReadOnly bool) *sql.DB {
	opt := &clickhouse.Options{
		Addr: []string{net.JoinHostPort(ep.host, strconv.Itoa(ep.port))},
		Auth: clickhouse.Auth{
			Database: cfg.Database,
			Username: cfg.User,
			Password: cfg.Password,
		},
		DialTimeout: 15 * time.Second,
		ClientInfo: clickhouse.ClientInfo{Products: []struct{ Name, Version string }{
			{Name: "dgopher", Version: "0.1"},
		}},
	}
	opt.TLS = tc
	if cfg.UsesHTTP() {
		opt.Protocol = clickhouse.HTTP
		opt.TransportFunc = clickhouseTransport(opt.Addr[0])
	}
	if sendsReadOnly {
		// 2: reads, and changes of settings, as in a query's SETTINGS clause.
		opt.Settings = clickhouse.Settings{"readonly": 2}
	}
	// The driver sends a context's deadline as max_execution_time, a
	// setting a user in readonly mode may not change: every query would fail.
	w.hidesDeadlines = true
	sqldb := sql.OpenDB(w.connector(clickhouse.Connector(opt)))
	// The driver's default, which its OpenDB gives the pool too.
	sqldb.SetConnMaxLifetime(time.Hour)
	return sqldb
}

// clickhouseTransport makes ClickHouse's HTTP transport go only to addr,
// directly. Its requests carry the password in X-ClickHouse-Key, which Go
// copies to wherever a redirect points; and the proxy of HTTP_PROXY or
// HTTPS_PROXY, which Go would use, is not the connection's.
func clickhouseTransport(addr string) func(*http.Transport) (http.RoundTripper, error) {
	return func(t *http.Transport) (http.RoundTripper, error) {
		t.Proxy = nil
		return onlyHost{addr: addr, next: t}, nil
	}
}

// onlyHost refuses requests to any address but addr.
type onlyHost struct {
	addr string
	next http.RoundTripper
}

func (o onlyHost) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != o.addr {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, fmt.Errorf("the ClickHouse server sent the request on to %s: refused, it would carry the password", r.URL.Host)
	}
	return o.next.RoundTrip(r)
}

// Database returns a pool for another database of the same PostgreSQL
// server, which needs a connection of its own; for other engines, where
// databases are schemas of one connection, it returns d.
func (d *DB) Database(ctx context.Context, name string) (*DB, error) {
	d.touch()
	if !rulesOf(d.Config.Engine).DatabasesNeedOwnConnection() || name == "" || name == d.Config.Database {
		return d, nil
	}
	d.mu.Lock()
	if other, ok := d.databases[name]; ok {
		d.mu.Unlock()
		return other, nil
	}
	d.mu.Unlock()
	cfg := d.Config
	cfg.Database = name
	ep := endpoint{serverName: cfg.Host}
	ep.host, ep.port = d.Address()
	other, err := openWire(ctx, cfg, ep, d.route, wire{who: d.who, engine: cfg.Engine, database: name})
	if err != nil {
		return nil, err
	}
	other.used = d.used
	d.mu.Lock()
	defer d.mu.Unlock()
	if existing, ok := d.databases[name]; ok {
		other.SQL.Close()
		return existing, nil
	}
	if d.databases == nil {
		d.databases = map[string]*DB{}
	}
	d.databases[name] = other
	return other, nil
}

// Close closes the pool, those of the other databases, and the tunnel.
func (d *DB) Close() error {
	d.mu.Lock()
	others := d.databases
	d.databases = nil
	d.mu.Unlock()
	for _, o := range others {
		o.SQL.Close()
	}
	err := d.SQL.Close()
	if d.ownsRoute {
		d.route.Close()
	}
	return err
}

// clockStart is what the pools' uses are kept from: a time read since it,
// kept as a duration, compares on the monotonic clock, which a change of
// the wall clock does not move.
var clockStart = time.Now()

// touch records a use of the pool, now.
func (d *DB) touch() {
	if d.used != nil {
		d.used.Store(int64(time.Since(clockStart)))
	}
}

// LastUsed is when the pool, or one of its other databases', last opened
// a session, ran a statement, read rows or read the catalog; or opened.
func (d *DB) LastUsed() time.Time {
	if d.used == nil {
		return time.Time{}
	}
	return clockStart.Add(time.Duration(d.used.Load()))
}

// Single reports whether the pool is one connection every session shares,
// as DuckDB's and an in-memory SQLite database's.
func (d *DB) Single() bool { return d.single }

// Ping checks that the server still answers.
func (d *DB) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return d.SQL.PingContext(ctx)
}

// ServerVersion returns the server's version string.
func (d *DB) ServerVersion(ctx context.Context) string {
	var v string
	if err := d.SQL.QueryRowContext(ctx, serverVersionQuery(d.Config.Engine)).Scan(&v); err != nil {
		return ""
	}
	return v
}

// serverVersionQuery is the statement that reads an engine's server version.
func serverVersionQuery(e Engine) string {
	if r, ok := SQL(e); ok {
		return r.VersionQuery()
	}
	return ""
}

func isMemory(path string) bool {
	return path == ":memory:" || strings.Contains(path, "mode=memory")
}

// ExpandPath resolves a leading ~ to the home directory, before either
// separator the system reads: ~\ on Windows as ~/ is.
func ExpandPath(p string) string {
	if p == "~" || len(p) > 1 && p[0] == '~' && os.IsPathSeparator(p[1]) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

func openSQLite(cfg Config, w wire) (*sql.DB, error) {
	path := ExpandPath(cfg.Database)
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	if cfg.ReadOnly {
		q.Set("mode", "ro")
		q.Add("_pragma", "query_only(1)")
	} else if !isMemory(path) {
		if _, err := os.Stat(path); err != nil {
			// Opening a missing file would create an empty database
			// where the user expected theirs.
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	dsn := path
	if !isMemory(path) {
		dsn = "file:" + (&url.URL{Path: path}).EscapedPath()
	}
	if strings.Contains(dsn, "?") {
		dsn += "&" + q.Encode()
	} else {
		dsn += "?" + q.Encode()
	}
	connector, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(w.connector(connector)), nil
}

// CreateFile makes an empty database of a file engine at path. A file
// already there is left as it is: it may hold someone's data.
func CreateFile(ctx context.Context, e Engine, path string) error {
	path = ExpandPath(path)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if r, ok := SQL(e); ok {
		return r.CreateFile(ctx, path)
	}
	return noFileError(e)
}

// noFileError is CreateFile's error for an engine without files.
func noFileError(e Engine) error { return fmt.Errorf("%s keeps no database in a file", e.Label()) }

// openDuckDB is the connector of the DuckDB database cfg names, whose
// connections record what they send.
func openDuckDB(cfg Config, w wire) (driver.Connector, error) {
	path := ExpandPath(cfg.Database)
	if path != ":memory:" && !cfg.ReadOnly {
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	if err := duckDBPathRefusal(path); err != nil {
		return nil, err
	}
	connector, err := duckDBConnector(path, cfg.ReadOnly, cfg.Cloud)
	if err != nil {
		return nil, err
	}
	return w.connector(connector), nil
}

// duckDBPathRefusal says why DuckDB's driver cannot open path, nil when
// it can. The driver cuts the path at its first ?, so a path holding one
// cannot be named; it reads the rest as a URL, so after a # the options,
// read-only and the lock-down among them, would be lost.
func duckDBPathRefusal(path string) error {
	for _, c := range []string{"?", "#"} {
		if strings.Contains(path, c) {
			return fmt.Errorf("%s: DuckDB cannot open a path that contains '%s'", path, c)
		}
	}
	return nil
}

// speaksTLS reports whether the server completes a TLS handshake, which
// "prefer" asks before choosing: the probe sends no credentials, so a
// server without TLS never gets a password meant for an encrypted link.
func speaksTLS(ctx context.Context, ep endpoint, tc *tls.Config) bool {
	var d net.Dialer
	dial := func(ctx context.Context, addr string) (net.Conn, error) { return d.DialContext(ctx, "tcp", addr) }
	return speaksTLSVia(ctx, dial, net.JoinHostPort(ep.host, strconv.Itoa(ep.port)), ep.serverName, tc)
}

// speaksTLSVia is speaksTLS for a server reached by dial at addr, whose
// name is serverName.
func speaksTLSVia(ctx context.Context, dial func(context.Context, string) (net.Conn, error), addr, serverName string, tc *tls.Config) bool {
	if ip := net.ParseIP(serverName); serverName == "localhost" || ip != nil && ip.IsLoopback() {
		return false // traffic that never leaves the computer
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	raw, err := dial(ctx, addr)
	if err != nil {
		return true // unreachable: let the real connection report it
	}
	defer raw.Close()
	conn := tls.Client(raw, tc)
	return conn.HandshakeContext(ctx) == nil
}

// redact takes the connection's secrets out of an error's message, as
// drivers may quote what they were given.
func redact(err error, cfg Config) error {
	if err == nil {
		return nil
	}
	msg := redactText(err.Error(), cfg)
	if msg == err.Error() {
		return err
	}
	re := &redactedError{msg: msg, kind: ClassifyConnectError(err), hop: HopOf(err)}
	var ce *secretcmd.CommandError
	var hk *sshtunnel.HostKeyError
	switch {
	case errors.As(err, &ce):
		kept := *ce
		kept.Command, kept.Stderr = redactText(kept.Command, cfg), redactText(kept.Stderr, cfg)
		re.kept = &kept
	case errors.As(err, &hk):
		re.kept = hk
	}
	return re
}

// redactText hides the connection's secrets, its cloud identity's token
// among them. A secret shorter than three bytes is hidden only where it
// stands as a word of its own: inside other words it would hide them.
func redactText(s string, cfg Config) string {
	for _, secret := range []string{cfg.Password, cfg.SSH.Password, cfg.SSH.KeyPassphrase, cfg.Redis.SentinelPassword, cfg.Proxy.Password,
		url.QueryEscape(cfg.Password), url.PathEscape(cfg.Password), cachedIdentityToken(cfg)} {
		switch {
		case len(secret) >= 3:
			s = strings.ReplaceAll(s, secret, "•••")
		case secret != "":
			s = replaceWord(s, secret, "•••")
		}
	}
	return s
}

// replaceWord replaces each occurrence of word in s that no letter or
// digit touches on either side.
func replaceWord(s, word, with string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, word)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		before, _ := utf8.DecodeLastRuneInString(s[:i])
		after, _ := utf8.DecodeRuneInString(s[i+len(word):])
		b.WriteString(s[:i])
		if i > 0 && isWordRune(before) || i+len(word) < len(s) && isWordRune(after) {
			b.WriteString(word)
		} else {
			b.WriteString(with)
		}
		s = s[i+len(word):]
	}
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// redactedError is an error with the connection's secrets taken out of its
// message. It still unwraps to what callers look for in it: a command's
// failure, its own text redacted too, for the audit log to leave out what
// the command printed; an unknown SSH host key, for the app to ask about.
// Nothing else of the original is reachable, as it may quote a secret, so
// it keeps the original's class for ClassifyConnectError, and where it
// happened for HopOf.
type redactedError struct {
	msg  string
	kept error
	kind ProblemKind
	hop  ConnectStage
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.kept }
