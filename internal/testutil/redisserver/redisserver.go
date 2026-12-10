// Package redisserver says where the Redis integration tests' servers
// are: Redis's, or with DGOPHER_REDIS=valkey Valkey's, so that one suite
// tests both (compose.yaml).
package redisserver

import (
	"fmt"
	"os"
	"testing"

	"dgopher/internal/testutil/optionalserver"
	"dgopher/internal/testutil/servers"
)

// Host is where every test server listens.
const Host = servers.Host

// Servers are the test servers of one engine of Redis's family
// (servers.Redis or servers.Valkey).
type Servers struct{ servers.RedisFamily }

var (
	redis  = Servers{servers.Redis}
	valkey = Servers{servers.Valkey}
)

// Get returns the servers DGOPHER_REDIS names, Redis's when unset, and
// skips the test when Valkey's standalone server is not running.
func Get(t testing.TB) Servers {
	t.Helper()
	s, err := pick(os.Getenv("DGOPHER_REDIS"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Valkey() {
		optionalserver.SkipUnless(t, "valkey")
	}
	return s
}

func pick(name string) (Servers, error) {
	switch name {
	case "", "redis":
		return redis, nil
	case "valkey":
		return valkey, nil
	}
	return Servers{}, fmt.Errorf("DGOPHER_REDIS=%q: use redis or valkey", name)
}

// Valkey reports whether the servers are Valkey's.
func (s Servers) Valkey() bool { return s.Engine == "valkey" }

// Address is host:port of the port given.
func Address(port int) string { return servers.Address(port) }

// RequireCluster skips the test when the cluster is optional and not
// running.
func (s Servers) RequireCluster(t testing.TB) {
	t.Helper()
	optionalserver.SkipUnlessRunningAt(t, Address(s.ClusterPorts[0]))
}

// RequireSentinel skips the test when the sentinel is optional and not
// running.
func (s Servers) RequireSentinel(t testing.TB) {
	t.Helper()
	optionalserver.SkipUnlessRunningAt(t, Address(s.SentinelPort))
}

// SkipOnValkey skips a test of a feature Valkey lacks, saying which.
func (s Servers) SkipOnValkey(t testing.TB, lacks string) {
	t.Helper()
	if s.Valkey() {
		t.Skipf("Valkey has no %s", lacks)
	}
}
