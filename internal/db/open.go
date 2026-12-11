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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dgopher/internal/connectwait"
	"dgopher/internal/netproxy"
	"dgopher/internal/sshtunnel"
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

	// bindMessages is openedPool's.
	bindMessages func(*sql.Conn, *messageLog)
	// prompts shows what the server says as the pool's connections open
	// (WithConnectPrompts), for the pools of other databases.
	prompts AskFunc
	// cancelConnector makes the pool's connections, and those outside it
	// that cancel a statement (killQuery), the same way: through the
	// tunnel or proxy, with the TLS and identity token of the pool's.
	cancelConnector driver.Connector
	// apart makes connections to the pool's database outside the pool
	// (Apart); nil for an engine without them.
	apart driver.Connector

	mu        sync.Mutex
	closed    bool
	databases map[string]*DB // other databases of a PostgreSQL server
	// sessions are the pool's sessions not closed yet (KeepAlive, Close).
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
	ep := endpoint{host: cfg.Host, port: cfg.EffectivePort(), serverName: cfg.Host}
	var r route
	var err error
	switch {
	case cfg.SSH.Enabled:
		r, err = sshtunnel.Open(ctx, sshConfig(ctx, cfg), cfg.Host, cfg.EffectivePort(), knownHosts)
	case cfg.Proxy.Kind != "":
		r, err = netproxy.Forward(net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.EffectivePort())), cfg.Proxy.dialer())
	default:
		return ep, nil, nil
	}
	if err != nil {
		return ep, nil, err
	}
	ep.host, ep.port = "127.0.0.1", r.LocalPort()
	return ep, r, nil
}

// dialRoute returns how to reach an address under a configuration:
// through its SSH server, which it connects to first and returns for the
// caller to close, through its proxy, or directly.
func dialRoute(ctx context.Context, cfg *Config, knownHosts []string) (func(context.Context, string) (net.Conn, error), *sshtunnel.Tunnel, error) {
	switch {
	case cfg.SSH.Enabled:
		tunnel, err := sshtunnel.Connect(ctx, sshConfig(ctx, cfg), knownHosts)
		if err != nil {
			return nil, nil, err
		}
		return tunnel.Dial, tunnel, nil
	case cfg.Proxy.Kind != "":
		proxy := cfg.Proxy.dialer()
		return func(ctx context.Context, addr string) (net.Conn, error) { return proxy(ctx, "tcp", addr) }, nil, nil
	}
	return func(ctx context.Context, addr string) (net.Conn, error) {
		d := net.Dialer{Timeout: 15 * time.Second}
		return d.DialContext(ctx, "tcp", addr)
	}, nil, nil
}

// sshConfig is the SSH server a configuration reaches its database
// through; its keyboard-interactive questions show with ctx's prompts,
// and are not offered without them.
func sshConfig(ctx context.Context, cfg *Config) sshtunnel.Config {
	jumps, _ := cfg.SSH.Jumps() // Validate refused them, when they do not read
	var ask func(context.Context, string, string, []string, []bool) ([]string, error)
	if prompts := ConnectPrompts(ctx); prompts != nil {
		ask = func(ctx context.Context, name, instruction string, questions []string, echo []bool) ([]string, error) {
			p := ConnectPrompt{Stage: StageSSH, Name: name, Instruction: instruction}
			for i, q := range questions {
				p.Questions = append(p.Questions, PromptQuestion{Text: q, Echo: i < len(echo) && echo[i]})
			}
			return connectPrompt(ctx, prompts, p)
		}
	}
	return sshtunnel.Config{
		Ask:           ask,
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
	// Lifted while the server asks the user something, as a gateway's
	// approval (ConnectPrompt).
	pingCtx, cancel := connectwait.Context(ctx, 20*time.Second)
	defer cancel()
	if err := sqldb.PingContext(pingCtx); err != nil {
		sqldb.Close()
		return nil, redact(err, cfg)
	}
	d := &DB{Config: cfg, Dialect: DialectOf(cfg.Engine), SQL: sqldb, who: w.who, route: r, single: single, cancelConnector: p.connector, apart: p.apart, bindMessages: p.bindMessages, prompts: ConnectPrompts(ctx), used: new(atomic.Int64),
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
	// connector makes the pool's connections, for DB.cancelConnector, where
	// the engine cancels a query from another connection (cancelQuerySQL);
	// nil for the other engines.
	connector driver.Connector
	// apart makes connections to the pool's database outside the pool,
	// for DB.Apart; nil for an engine without them.
	apart driver.Connector
	// bindMessages has what the server prints on a session's connection
	// kept for the session, where the driver hands notices to the
	// connection, not the statement; nil elsewhere.
	bindMessages func(*sql.Conn, *messageLog)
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

// ErrDBClosed is the error of operations on a pool after Close.
var ErrDBClosed = errors.New("the connection is closed")

func (d *DB) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

// Database returns a pool for another database of the same PostgreSQL
// server, which needs a connection of its own; for other engines, where
// databases are schemas of one connection, it returns d.
func (d *DB) Database(ctx context.Context, name string) (*DB, error) {
	d.touch()
	if !rulesOf(d.Config.Engine).DatabasesNeedOwnConnection() || name == "" || name == d.Config.Database {
		if d.isClosed() {
			return nil, ErrDBClosed
		}
		return d, nil
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, ErrDBClosed
	}
	if other, ok := d.databases[name]; ok {
		d.mu.Unlock()
		return other, nil
	}
	d.mu.Unlock()
	cfg := d.Config
	cfg.Database = name
	ep := endpoint{serverName: cfg.Host}
	ep.host, ep.port = d.Address()
	// Its connections show what the server says as the first pool's do,
	// as a gateway's approval link.
	other, err := openWire(WithConnectPrompts(ctx, d.prompts), cfg, ep, d.route, wire{who: d.who, engine: cfg.Engine, database: name})
	if err != nil {
		return nil, err
	}
	other.used = d.used
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		other.SQL.Close()
		return nil, ErrDBClosed
	}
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

// Close closes the pool's open sessions, the pool, those of the other
// databases, and the tunnel.
func (d *DB) Close() error {
	d.mu.Lock()
	d.closed = true
	others := d.databases
	d.databases = nil
	sessions := make([]*Session, 0, len(d.sessions))
	for s := range d.sessions {
		sessions = append(sessions, s)
	}
	d.mu.Unlock()
	for _, o := range others {
		o.mu.Lock()
		o.closed = true
		for s := range o.sessions {
			sessions = append(sessions, s)
		}
		o.mu.Unlock()
	}
	if !d.single {
		// Let active sessions finish rolling back before tearing down pools and
		// the SSH tunnel / proxy route underneath them. On a single-connection
		// pool (DuckDB, in-memory SQLite), rollBackOwnSharedTx waits on
		// d.SQL.Conn and relies on d.SQL.Close to end that wait and the
		// shared transaction.
		closeSessions(sessions, 5*time.Second)
	}
	for _, o := range others {
		if o.SQL != nil {
			o.SQL.Close()
		}
	}
	var err error
	if d.SQL != nil {
		err = d.SQL.Close()
	}
	if d.single {
		closeSessions(sessions, 5*time.Second)
	}
	if d.ownsRoute && d.route != nil {
		d.route.Close()
	}
	return err
}

func closeSessions(sessions []*Session, timeout time.Duration) {
	if len(sessions) == 0 {
		return
	}
	var wg sync.WaitGroup
	wg.Add(len(sessions))
	for _, s := range sessions {
		go func() {
			defer wg.Done()
			s.Close()
		}()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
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

// rules are the SQL rules of the pool's engine; false only for a DB built
// without one, as a test's DB{} is: opening refuses an engine without SQL.
func (d *DB) rules() (SQLRules, bool) { return SQL(d.Config.Engine) }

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
		return r.versionQuery()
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
