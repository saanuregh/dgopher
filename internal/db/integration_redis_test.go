package db

import (
	"context"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/sshtunnel/sshtest"
	"dgopher/internal/testutil/redisserver"
	"dgopher/internal/testutil/servers"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIntegrationRedis(t *testing.T) {
	servers.Integration(t)
	rs := redisserver.Get(t)
	ctx := context.Background()
	k, err := OpenRedis(ctx, Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Database: "1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	for _, cmd := range [][]string{
		{"FLUSHDB"},
		{"SET", "user:1:name", "Ada", "EX", "3600"},
		{"HSET", "user:1", "name", "Ada", "lang", "en"},
		{"RPUSH", "queue:jobs", "a", "b", "c"},
		{"SADD", "tags", "x", "y"},
		{"ZADD", "scores", "1", "ada", "2", "grace"},
		{"XADD", "events", "*", "kind", "login"},
	} {
		if _, err := k.Do(ctx, cmd); err != nil {
			t.Fatal(cmd, err)
		}
	}

	keys := scanKeys(t, k, "*")
	if len(keys) != 6 {
		t.Fatalf("keys %v", keys)
	}
	info, err := k.Info(ctx, "user:1:name")
	if err != nil || info.Type != "string" || info.TTL <= 0 || info.Length != 3 {
		t.Fatalf("info %+v %v", info, err)
	}
	for key, typ := range map[string]string{"user:1": "hash", "queue:jobs": "list", "tags": "set", "scores": "zset", "events": "stream"} {
		items, _, _, err := k.ReadItems(ctx, key, typ, ItemsPos{}, 100)
		if err != nil || len(items) == 0 {
			t.Errorf("value of %s: %v %v", key, items, err)
		}
	}
	args, _ := SplitCommand(`SET "a b" 'c d'`)
	if len(args) != 3 || args[1] != "a b" || args[2] != "c d" {
		t.Fatalf("split %q", args)
	}
	v, err := k.Do(ctx, []string{"LRANGE", "queue:jobs", "0", "-1"})
	if err != nil || FormatReply(v) != "1) \"a\"\n2) \"b\"\n3) \"c\"" {
		t.Fatalf("reply %q %v", FormatReply(v), err)
	}
	if !k.IsReadOnly("get") || k.IsReadOnly("set") || k.IsReadOnly("flushall") || k.IsReadOnly("client", "kill") || !k.IsReadOnly("client", "list") {
		t.Error("read-only command flags")
	}
	if RiskOf([]string{"flushall"}) == "" || RiskOf([]string{"GET", "x"}) != "" {
		t.Error("risky commands")
	}
	if k.readOnly == nil || !k.readOnly["GET"] || k.readOnly["SET"] {
		t.Error("read-only flags not read from COMMAND")
	}
	if v, err := k.Do(ctx, []string{"GET", "missing"}); err != nil || FormatReply(v) != "(nil)" {
		t.Fatalf("missing key %q %v", FormatReply(v), err)
	}
	items, _, _, err := k.ReadItems(ctx, "events", "stream", ItemsPos{}, 10)
	if err != nil || len(items) != 1 || items[0].Value != "kind=login" {
		t.Fatalf("stream %+v %v", items, err)
	}
	items, _, _, err = k.ReadItems(ctx, "scores", "zset", ItemsPos{}, 10)
	if err != nil || len(items) != 2 || items[1].Value != "grace" || items[1].Score != 2 {
		t.Fatalf("zset %+v %v", items, err)
	}

	// Every type reads page by page to its end.
	for i := range 25 {
		n := strconv.Itoa(i)
		for _, cmd := range [][]string{{"RPUSH", "big:list", n}, {"HSET", "big:hash", "f" + n, n}, {"SADD", "big:set", n},
			{"ZADD", "big:zset", n, "m" + n}, {"XADD", "big:stream", "*", "n", n}} {
			if _, err := k.Do(ctx, cmd); err != nil {
				t.Fatal(cmd, err)
			}
		}
	}
	for key, typ := range map[string]string{"big:list": "list", "big:hash": "hash", "big:set": "set", "big:zset": "zset", "big:stream": "stream"} {
		seen := map[string]bool{}
		var pos ItemsPos
		for pages := 0; ; pages++ {
			if pages > 30 {
				t.Fatalf("%s: no end", typ)
			}
			items, next, done, err := k.ReadItems(ctx, key, typ, pos, 10)
			if err != nil {
				t.Fatal(typ, err)
			}
			for _, it := range items {
				seen[it.Name+"="+it.Value] = true
			}
			if pos = next; done {
				break
			}
		}
		if len(seen) != 25 {
			t.Errorf("%s: %d items read page by page, want 25", typ, len(seen))
		}
	}
	if s, err := k.ReadString(ctx, "user:1:name", 2); err != nil || s != "Ad" {
		t.Fatalf("a string's start: %q %v", s, err)
	}
	if !k.FieldExpiry() {
		t.Fatal("Redis 7.4 keeps hash fields' expiry")
	}
	if _, err := k.Do(ctx, []string{"HEXPIRE", "big:hash", "100", "FIELDS", "1", "f1"}); err != nil {
		t.Fatal(err)
	}
	ttls, err := k.FieldTTLs(ctx, "big:hash", []string{"f1", "f2", "gone"})
	if err != nil || ttls[0] <= 90*time.Second || ttls[1] != -1 || ttls[2] != -1 {
		t.Fatalf("field TTLs %v %v", ttls, err)
	}
}

// A blocking command typed in the console takes its own connection, so
// the key browser's reads on the shared one are not held behind it.
func TestIntegrationRedisBlockingConsole(t *testing.T) {
	servers.Integration(t)
	rs := redisserver.Get(t)
	ctx := context.Background()
	k, err := OpenRedis(ctx, Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Database: "3"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	k.Do(ctx, []string{"SET", "k", "v"})
	defer k.Do(ctx, []string{"DEL", "k"})
	done := make(chan error, 1)
	go func() {
		_, err := k.Do(ctx, []string{"BLPOP", "nothing-here", "2"})
		done <- err
	}()
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	if _, _, _, err := k.Scan(ctx, ScanPos{}, "*", "", 100); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Info(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("reads waited %v behind BLPOP", d)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// redisCluster is the test cluster of three masters (docs/development.md).
func redisCluster(rs redisserver.Servers) Config {
	return Config{Name: "cluster", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.ClusterPorts[0], Password: servers.RedisPassword,
		Redis: RedisConfig{Mode: RedisCluster, Nodes: redisserver.Address(rs.ClusterPorts[1])}}
}

// A Valkey cluster's database other than 0 holds its keys on every node,
// apart from database 0's; one the servers do not have says what they
// need.
func TestIntegrationValkeyClusterDatabase(t *testing.T) {
	servers.Integration(t)
	rs := redisserver.Get(t)
	if !rs.Valkey() {
		t.Skip("a Redis cluster has only database 0")
	}
	rs.RequireCluster(t)
	ctx := context.Background()
	cfg := redisCluster(rs)
	cfg.Database = "3"
	k, err := OpenRedis(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	// Keys in each of the three masters' slots.
	keys := []string{"dgopher-db3:a", "dgopher-db3:b", "dgopher-db3:c", "dgopher-db3:d"}
	for _, key := range keys {
		if _, err := k.Do(ctx, []string{"SET", key, "x"}); err != nil {
			t.Fatal(err)
		}
		defer k.Do(ctx, []string{"DEL", key})
	}
	if got := scanKeys(t, k, "dgopher-db3:*"); len(got) != len(keys) {
		t.Fatalf("database 3 has %v", got)
	}
	zero, err := OpenRedis(ctx, redisCluster(rs), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer zero.Close()
	if got := scanKeys(t, zero, "dgopher-db3:*"); len(got) != 0 {
		t.Fatalf("database 0 has database 3's keys: %v", got)
	}
	cfg.Database = "99"
	if _, err := OpenRedis(ctx, cfg, nil); err == nil || !strings.Contains(err.Error(), "cluster-databases") {
		t.Fatalf("database 99 of a cluster of 16: %v", err)
	}
}

// redisSentinel is the test Sentinel, watching the master (docs/development.md).
func redisSentinel(rs redisserver.Servers) Config {
	return Config{Name: "sentinel", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.SentinelPort, Password: servers.RedisPassword,
		Redis: RedisConfig{Mode: RedisSentinel, Master: "mymaster", SentinelPassword: servers.SentinelPassword}}
}

// scanKeys reads every key a pattern matches.
func scanKeys(t *testing.T, k *KV, match string) []string {
	t.Helper()
	var keys []string
	var pos ScanPos
	for {
		batch, next, done, err := k.Scan(context.Background(), pos, match, "", 100)
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, batch...)
		if pos = next; done {
			return keys
		}
	}
}

// A cluster's keys are spread over its masters: the browser scans them
// all, and the console reaches a key wherever it is.
func TestIntegrationRedisCluster(t *testing.T) {
	servers.Integration(t)
	rs := redisserver.Get(t)
	rs.RequireCluster(t)
	ctx := context.Background()
	testCluster(t, ctx, redisCluster(rs), nil)

	standalone := Config{Name: "r", Engine: Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Redis: RedisConfig{Mode: RedisCluster}}
	if _, err := OpenRedis(ctx, standalone, nil); err == nil || !strings.Contains(err.Error(), "not a node of a cluster") {
		t.Fatalf("a single server opened as a cluster: %v", err)
	}
	// A Valkey cluster's databases: TestIntegrationValkeyClusterDatabase.
	if !rs.Valkey() {
		other := redisCluster(rs)
		other.Database = "1"
		if _, err := OpenRedis(ctx, other, nil); err == nil || !strings.Contains(err.Error(), "only database 0") {
			t.Fatalf("a cluster's database 1: %v", err)
		}
	}
}

// Through an SSH server, every node of a cluster is reached, the nodes it
// redirects to included.
func TestIntegrationRedisClusterThroughSSH(t *testing.T) {
	servers.Integration(t)
	rs := redisserver.Get(t)
	rs.RequireCluster(t)
	s := sshtest.Start(t, "secret", nil)
	known := filepath.Join(t.TempDir(), "known_hosts")
	if err := sshtunnel.Trust(known, s.Addr, s.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}
	cfg := redisCluster(rs)
	cfg.Redis.Nodes = "" // one address: the others come from the cluster
	cfg.SSH = SSHConfig{Enabled: true, Host: s.Host, Port: s.Port, User: "tester", Password: "secret"}
	testCluster(t, context.Background(), cfg, []string{known})
}

func testCluster(t *testing.T, ctx context.Context, cfg Config, known []string) {
	t.Helper()
	k, err := OpenRedis(ctx, cfg, known)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	const n = 300
	for i := range n {
		if _, err := k.Do(ctx, []string{"SET", fmt.Sprintf("dgopher-it:%d", i), strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		for i := range n {
			k.Do(ctx, []string{"DEL", fmt.Sprintf("dgopher-it:%d", i)})
		}
	}()
	if keys := scanKeys(t, k, "dgopher-it:*"); len(keys) != n {
		t.Fatalf("scanned %d keys of %d", len(keys), n)
	}
	if size, err := k.DBSize(ctx); err != nil || size < n {
		t.Fatalf("size %d: %v", size, err)
	}
	for _, i := range []int{0, 1, 2, 299} {
		v, err := k.Do(ctx, []string{"GET", fmt.Sprintf("dgopher-it:%d", i)})
		if err != nil || v != strconv.Itoa(i) {
			t.Fatalf("GET %d: %v %v", i, v, err)
		}
	}
	if info, err := k.Info(ctx, "dgopher-it:7"); err != nil || info.Type != "string" {
		t.Fatalf("info %+v: %v", info, err)
	}
}

// Through Sentinel the connection reaches the master it names, logging in
// to the sentinels with their own password, which no error shows.
func TestIntegrationRedisSentinel(t *testing.T) {
	servers.Integration(t)
	rs := redisserver.Get(t)
	rs.RequireSentinel(t)
	ctx := context.Background()
	cfg := redisSentinel(rs)
	k, err := OpenRedis(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if _, err := k.Do(ctx, []string{"SET", "dgopher-it", "via sentinel"}); err != nil {
		t.Fatal(err)
	}
	defer k.Do(ctx, []string{"DEL", "dgopher-it"})
	info, err := k.Do(ctx, []string{"INFO", "server"})
	if err != nil || !strings.Contains(fmt.Sprint(info), "tcp_port:"+strconv.Itoa(rs.MasterPort)) {
		t.Fatalf("not on the master: %v", err)
	}

	wrong := cfg
	wrong.Redis.SentinelPassword = "wrong-sentinel-secret"
	if _, err := OpenRedis(ctx, wrong, nil); err == nil || strings.Contains(err.Error(), "wrong-sentinel-secret") {
		t.Fatalf("a wrong sentinel password: %v", err)
	}
	unnamed := cfg
	unnamed.Redis.Master = ""
	if _, err := OpenRedis(ctx, unnamed, nil); err == nil || !strings.Contains(err.Error(), "name of the master") {
		t.Fatalf("no master name: %v", err)
	}
}
