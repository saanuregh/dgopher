package db

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"maps"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"dgopher/internal/sshtunnel"

	"github.com/redis/rueidis"
)

// KV is an open Redis connection.
type KV struct {
	Config Config
	Client rueidis.Client
	// who is the connection the client's commands are recorded as.
	who    *sendsAs
	tunnel *sshtunnel.Tunnel
	// readOnly and commands hold the names of the server's read-only
	// commands, and of all, from COMMAND; nil when the server does not
	// list them.
	readOnly, commands map[string]bool

	// masters are the clients of a cluster's masters, by address, as the
	// last scan from the start found them.
	mu      sync.Mutex
	masters []rueidis.Client

	// docs are the commands' help, read once by CommandDocs.
	docsMu sync.Mutex
	docs   map[string]CommandDoc

	// info is INFO's server section, read once by serverInfo: connecting
	// both identifies the server and reads its version from it.
	infoMu sync.Mutex
	info   string

	// dial reaches a node as the client does, through the tunnel or the
	// proxy and TLS, for a connection the client cannot hold, as MONITOR.
	dial func(ctx context.Context, addr string) (net.Conn, error)

	// tlsState is whether the client uses TLS, as TLSState says it.
	tlsState string
}

// TLSState says whether the connection uses TLS, "TLS" or "no TLS": under
// prefer, as the server's answer to a first handshake decided.
func (k *KV) TLSState() string { return k.tlsState }

// OpenRedis connects to a Redis server, a cluster, or the master Sentinel
// names, and checks the connection.
func OpenRedis(ctx context.Context, cfg Config, knownHosts []string) (*KV, error) {
	if !cfg.Engine.IsKeyValue() {
		return nil, fmt.Errorf("%s is not Redis", cfg.Engine.Label())
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	addrs, err := cfg.RedisAddrs()
	if err != nil {
		return nil, err
	}
	// Every connection, to the first server as to a node a cluster
	// redirects to, goes the same way: through the SSH server when there is
	// one, which reaches the addresses the nodes announce.
	reportRoute(ctx, &cfg)
	dialTCP, tunnel, err := dialRoute(ctx, &cfg, knownHosts)
	if err != nil {
		return nil, redact(err, cfg)
	}
	// The server is first reached as TLS is probed, or as the client dials;
	// a proxy alone is dialed there too.
	reportStage(ctx, StageServer)
	fail := func(err error) (*KV, error) {
		if tunnel != nil {
			tunnel.Close()
		}
		if cfg.Redis.Mode == RedisCluster && strings.Contains(err.Error(), "DB index is out of range") {
			err = fmt.Errorf("%w: a cluster has the databases its servers' cluster-databases sets, database 0 only unless set (Valkey 9.0 and later)", err)
		}
		return nil, redact(err, cfg)
	}
	tc, err := tlsConfig(&cfg, cfg.Host)
	if err != nil {
		return fail(err)
	}
	if cfg.TLS == TLSPrefer && !speaksTLSVia(ctx, dialTCP, addrs[0], cfg.Host, tc) {
		tc = nil
	}
	opt := redisClientOptions(cfg, addrs, dialTCP, tc)
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	raw, err := newRedisClient(pctx, opt)
	if err != nil {
		return fail(err)
	}
	who := newSendsAs(cfg)
	var client rueidis.Client = wiredClient{raw, who}
	if cfg.Redis.Mode == RedisCluster && client.Mode() != rueidis.ClientModeCluster {
		client.Close()
		return fail(fmt.Errorf("%s is not a node of a cluster: choose a single server", addrs[0]))
	}
	if err = client.Do(pctx, client.B().Ping().Build()).Error(); err != nil {
		client.Close()
		return fail(err)
	}
	k := &KV{Config: cfg, Client: client, who: who, tunnel: tunnel, tlsState: tlsWord(tc != nil),
		dial: func(ctx context.Context, addr string) (net.Conn, error) { return dialNode(ctx, dialTCP, addr, tc) }}
	k.readOnly, k.commands = readCommandFlags(pctx, client)
	reportStage(ctx, StageDone)
	return k, nil
}

// redisClientOptions are the client's options: every connection dials
// through dialTCP, with TLS when tc is set.
func redisClientOptions(cfg Config, addrs []string, dialTCP func(context.Context, string) (net.Conn, error), tc *tls.Config) rueidis.ClientOption {
	dbIndex := 0
	if cfg.Database != "" {
		dbIndex, _ = strconv.Atoi(cfg.Database)
	}
	opt := rueidis.ClientOption{
		InitAddress: addrs,
		Username:    cfg.User,
		Password:    cfg.Password,
		SelectDB:    dbIndex,
		TLSConfig:   tc,
		DialCtxFn: func(ctx context.Context, addr string, _ *net.Dialer, tc *tls.Config) (net.Conn, error) {
			return dialNode(ctx, dialTCP, addr, tc)
		},
		ConnWriteTimeout:  30 * time.Second,
		BlockingPoolSize:  4,
		ClientName:        "dgopher",
		AlwaysRESP2:       true, // replies as redis-cli shows them
		DisableCache:      true, // a browser shows live values
		ForceSingleClient: cfg.Redis.Mode == RedisStandalone,
	}
	if cfg.Redis.Mode == RedisSentinel {
		opt.Sentinel = rueidis.SentinelOption{
			MasterSet: cfg.Redis.Master,
			Username:  cfg.Redis.SentinelUser,
			Password:  cfg.Redis.SentinelPassword,
			TLSConfig: tc,
			// A missed failover event would keep the client on the old
			// master: asking again now and then catches it.
			TopologyRefreshInterval: 5 * time.Second,
		}
	}
	return opt
}

// newRedisClient makes the client, giving up when ctx ends.
func newRedisClient(ctx context.Context, opt rueidis.ClientOption) (rueidis.Client, error) {
	type dialed struct {
		client rueidis.Client
		err    error
	}
	ch := make(chan dialed, 1)
	// NewClient dials and handshakes without a context; it runs aside so
	// that the caller's context, or the 20 s limit, still ends the wait.
	go func() {
		client, err := rueidis.NewClient(opt)
		if err != nil {
			// rueidis returns a client even when the dial fails, which needs
			// closing, or a nil one of its own type, which Close would crash on.
			if client != nil && !reflect.ValueOf(client).IsNil() {
				client.Close()
			}
			client = nil
		}
		ch <- dialed{client, err}
	}()
	select {
	case d := <-ch:
		return d.client, d.err
	case <-ctx.Done():
		go func() {
			if d := <-ch; d.client != nil {
				d.client.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// readCommandFlags reads which commands the server knows and which of
// them only read, both nil when COMMAND fails.
func readCommandFlags(ctx context.Context, client rueidis.Client) (readOnly, commands map[string]bool) {
	// Each COMMAND entry is [name, arity, flags, ...].
	cmds, err := client.Do(ctx, client.B().Command().Build()).ToArray()
	if err != nil {
		return nil, nil
	}
	readOnly, commands = map[string]bool{}, map[string]bool{}
	for _, c := range cmds {
		entry, err := c.ToArray()
		if err != nil || len(entry) < 3 {
			continue
		}
		name, _ := entry[0].ToString()
		commands[strings.ToUpper(name)] = true
		flags, _ := entry[2].AsStrSlice()
		for _, f := range flags {
			if f == "readonly" {
				readOnly[strings.ToUpper(name)] = true
			}
		}
	}
	return readOnly, commands
}

// dialNode reaches a node by dialTCP, then TLS when tc is set, checking
// the node's certificate against its own name.
func dialNode(ctx context.Context, dialTCP func(context.Context, string) (net.Conn, error), addr string, tc *tls.Config) (net.Conn, error) {
	raw, err := dialTCP(ctx, addr)
	if err != nil || tc == nil {
		return raw, err
	}
	nc := tc.Clone()
	if host, _, err := net.SplitHostPort(addr); err == nil {
		nc.ServerName = host
	}
	conn := tls.Client(raw, nc)
	if err := conn.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

// RouteDone closes when the SSH tunnel the client connects through ends;
// nil when there is none.
func (k *KV) RouteDone() <-chan struct{} {
	if k.tunnel == nil {
		return nil
	}
	return k.tunnel.Done()
}

// RouteErr is why the tunnel ended, as a *TunnelClosedError, nil while it
// runs or after the client closed it.
func (k *KV) RouteErr() error {
	if k.tunnel == nil {
		return nil
	}
	if err := k.tunnel.Err(); err != nil {
		return &TunnelClosedError{Err: err}
	}
	return nil
}

// Close closes the connection and its tunnel.
func (k *KV) Close() error {
	k.Client.Close()
	if k.tunnel != nil {
		k.tunnel.Close()
	}
	return nil
}

// ServerVersion returns the server's version, as Redis's: Valkey says
// 7.2.4, the Redis it forked.
func (k *KV) ServerVersion(ctx context.Context) string {
	info, err := k.serverInfo(ctx)
	if err != nil {
		return ""
	}
	return infoField(info, "redis_version")
}

// serverInfo reads INFO's server section, once.
func (k *KV) serverInfo(ctx context.Context) (string, error) {
	k.infoMu.Lock()
	defer k.infoMu.Unlock()
	if k.info != "" {
		return k.info, nil
	}
	info, err := k.Client.Do(ctx, k.Client.B().Info().Section("server").Build()).ToString()
	if err == nil {
		k.info = info
	}
	return info, err
}

// infoField is the value of an INFO reply's field, "" when absent.
func infoField(info, name string) string {
	for _, line := range strings.Split(info, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), name+":"); ok {
			return v
		}
	}
	return ""
}

// KeyInfo describes a key.
type KeyInfo struct {
	Key    string
	Type   string        // string, list, set, zset, hash, stream, or "none" when gone
	TTL    time.Duration // -1 without expiry
	Length int64         // characters of a string, items of the others
	Memory int64         // bytes, -1 when the server does not say
}

// ScanPos is where a scan of the keys is: on which of the masters, and
// at which cursor there. Its zero value starts a scan.
type ScanPos struct {
	Master int
	Cursor uint64
}

// Scan returns a batch of keys matching a glob pattern, the position to
// go on from, and whether every key was seen. Type, when not empty,
// limits the keys to one type (Redis 6+). A cluster's keys are on its
// masters, which a scan visits in turn.
func (k *KV) Scan(ctx context.Context, pos ScanPos, match, typ string, count int64) ([]string, ScanPos, bool, error) {
	if match == "" {
		match = "*"
	}
	masters, err := k.mastersFor(ctx, pos == ScanPos{})
	if err != nil {
		return nil, pos, false, err
	}
	if pos.Master >= len(masters) {
		return nil, pos, true, nil // the cluster lost a master since
	}
	c := masters[pos.Master]
	cmd := c.B().Scan().Cursor(pos.Cursor).Match(match).Count(count)
	var e rueidis.ScanEntry
	if typ != "" {
		e, err = c.Do(ctx, cmd.Type(typ).Build()).AsScanEntry()
	} else {
		e, err = c.Do(ctx, cmd.Build()).AsScanEntry()
	}
	if err != nil {
		return nil, pos, false, err
	}
	next := ScanPos{Master: pos.Master, Cursor: e.Cursor}
	if e.Cursor == 0 {
		next = ScanPos{Master: pos.Master + 1}
	}
	return e.Elements, next, next.Master == len(masters), nil
}

// DBSize counts the keys of the database: of every master of a cluster.
func (k *KV) DBSize(ctx context.Context) (int64, error) {
	masters, err := k.mastersFor(ctx, false)
	if err != nil {
		return 0, err
	}
	var n int64
	for _, c := range masters {
		size, err := c.Do(ctx, c.B().Dbsize().Build()).AsInt64()
		if err != nil {
			return 0, err
		}
		n += size
	}
	return n, nil
}

// mastersFor returns the clients of the servers holding the keys: the one
// client, or a cluster's masters, in the order of their addresses, read
// again when fresh is set.
func (k *KV) mastersFor(ctx context.Context, fresh bool) ([]rueidis.Client, error) {
	if k.Client.Mode() != rueidis.ClientModeCluster {
		return []rueidis.Client{k.Client}, nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.masters != nil && !fresh {
		return k.masters, nil
	}
	nodes := k.Client.Nodes()
	addrs := slices.Sorted(maps.Keys(nodes))
	var masters []rueidis.Client
	for _, addr := range addrs {
		role, err := nodes[addr].Do(ctx, nodes[addr].B().Role().Build()).ToArray()
		if err != nil {
			return nil, fmt.Errorf("asking %s its role: %w", addr, err)
		}
		if len(role) > 0 {
			if r, _ := role[0].ToString(); r == "master" {
				masters = append(masters, nodes[addr])
			}
		}
	}
	if len(masters) == 0 {
		return nil, errors.New("the cluster has no master")
	}
	k.masters = masters
	return masters, nil
}

// Info returns what is known of a key.
func (k *KV) Info(ctx context.Context, key string) (KeyInfo, error) {
	info := KeyInfo{Key: key, Memory: -1}
	b := k.Client.B()
	typ, err := k.Client.Do(ctx, b.Type().Key(key).Build()).ToString()
	if err != nil {
		return info, err
	}
	info.Type = typ
	if typ == "none" {
		return info, nil
	}
	cmds := rueidis.Commands{b.Pttl().Key(key).Build(), b.MemoryUsage().Key(key).Build()}
	switch typ {
	case "string":
		cmds = append(cmds, b.Strlen().Key(key).Build())
	case "list":
		cmds = append(cmds, b.Llen().Key(key).Build())
	case "set":
		cmds = append(cmds, b.Scard().Key(key).Build())
	case "zset":
		cmds = append(cmds, b.Zcard().Key(key).Build())
	case "hash":
		cmds = append(cmds, b.Hlen().Key(key).Build())
	case "stream":
		cmds = append(cmds, b.Xlen().Key(key).Build())
	case "vectorset":
		cmds = append(cmds, b.Arbitrary("VCARD").Keys(key).Build())
	case "array":
		cmds = append(cmds, b.Arbitrary("ARCOUNT").Keys(key).Build())
	}
	res := k.Client.DoMulti(ctx, cmds...) // each command keeps its own error
	if ms, err := res[0].AsInt64(); err == nil {
		info.TTL = time.Duration(ms) * time.Millisecond
		if ms < 0 {
			info.TTL = -1
		}
	}
	if m, err := res[1].AsInt64(); err == nil {
		info.Memory = m
	}
	if len(res) > 2 {
		info.Length, _ = res[2].AsInt64()
	}
	return info, nil
}

// Do runs a command, as typed in a console.
func (k *KV) Do(ctx context.Context, args []string) (any, error) {
	if len(args) == 0 {
		return nil, errors.New("no command")
	}
	cmd := k.Client.B().Arbitrary(args[0]).Args(args[1:]...)
	var v any
	var err error
	if isBlocking(args) {
		v, err = k.Client.Do(ctx, cmd.Blocking()).ToAny()
	} else {
		v, err = k.Client.Do(ctx, cmd.Build()).ToAny()
	}
	if rueidis.IsRedisNil(err) {
		return nil, nil
	}
	return v, err
}

type redisEngine struct{}

var _ KeyValueRules = redisEngine{}

func (redisEngine) Label() string               { return "Redis" }
func (redisEngine) Base() Engine                { return Redis }
func (redisEngine) ColorHex() string            { return "#dc382d" }
func (redisEngine) Mark() string                { return "RD" }
func (redisEngine) DefaultPort() int            { return 6379 }
func (redisEngine) DefaultUser() string         { return "" }
func (redisEngine) Kind() EngineKind            { return KindKeyValue }
func (redisEngine) DefaultKeySeparator() string { return DefaultKeySeparator }
func (redisEngine) ClusterDatabases() bool      { return false }
func (redisEngine) BloomFilterType() string     { return "MBbloom--" }
func (redisEngine) NoSearchNote() string {
	return "This server has no Redis Search: it comes with Redis 8, or as a module before."
}
func (redisEngine) Transactions() bool              { return false }
func (redisEngine) Savepoints() bool                { return false }
func (redisEngine) TransactionalDDL() bool          { return false }
func (redisEngine) DatabaseField() (string, string) { return "Database index", "0" }
func (redisEngine) urlSchemes() []string            { return []string{"redis", "rediss"} }

// containerImage: only Bitnami's image reads a password from the
// environment (https://github.com/bitnami/containers/tree/main/bitnami/redis);
// the others' compose files often pass the same key to --requirepass.
func (redisEngine) containerImage() containerImage {
	return containerImage{
		repos:  []string{"redis", "redis/redis-stack", "redis/redis-stack-server", "bitnami/redis"},
		logins: []containerLogin{{password: "REDIS_PASSWORD"}},
	}
}

func (redisEngine) urlTLSParameters() map[string]map[string]TLSMode {
	return nil
}

func (redisEngine) CloudIdentities() []Identity      { return nil }
func (redisEngine) ClearTextPassword() bool          { return false }
func (redisEngine) OffersCancelChoice() bool         { return false }
func (redisEngine) WarpgatePort() int                { return 0 }
func (redisEngine) ServerEnforcesReadOnly() bool     { return false }
func (redisEngine) ServerReadOnlySince() string      { return "" }
func (redisEngine) DatabasesNeedOwnConnection() bool { return false }
func (redisEngine) DefaultSchemaName() string        { return "" }
func (redisEngine) FileExtensions() []string         { return nil }

func (redisEngine) ActivityPages() []ActivityPage {
	return []ActivityPage{{Name: "Clients", Live: true}}
}
