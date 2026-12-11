// Package optionalserver skips the tests of an integration server that
// compose.yaml starts only in a profile, when it is not running.
package optionalserver

import (
	"net"
	"testing"
	"time"

	"dgopher/internal/testutil/servers"
)

// server is where an optional server listens, and compose.yaml's
// profile and service that start it.
type server struct {
	address, profile, service string
}

func of(s servers.Server) server { return server{s.Address(), s.Profile, s.Service} }

// optional are the optional servers, by compose.yaml's service name, or
// the service and a listener of its own.
var optional = map[string]server{
	"mariadb":     of(servers.MariaDB),
	"tidb":        of(servers.TiDB),
	"cockroachdb": of(servers.CockroachDB),
	"yugabytedb":  of(servers.YugabyteDB),
	"timescaledb": of(servers.TimescaleDB),
	// Valkey's, for the Redis tests under DGOPHER_REDIS=valkey
	// (internal/testutil/redisserver).
	"valkey":          {servers.Address(servers.Valkey.Port), servers.Valkey.Profile, "valkey"},
	"valkey-cluster":  {servers.Address(servers.Valkey.ClusterPorts[0]), servers.Valkey.Profile, "valkey-cluster"},
	"valkey-sentinel": {servers.Address(servers.Valkey.SentinelPort), servers.Valkey.Profile, "valkey-sentinel"},
	// MongoDB's standalone server and FerretDB
	// (internal/testutil/mongoserver).
	"mongo-standalone": of(servers.MongoStandalone),
	"ferretdb":         of(servers.FerretDB),
	"sqlserver":        of(servers.SQLServer),
	"oracle":           of(servers.Oracle),
	"oracle-tcps":      of(servers.OracleTCPS),
	"oracle-tcps-mtls": of(servers.OracleMTLS),
	"quack":            of(servers.Quack),
	"quack-tls":        of(servers.QuackTLS),
}

// SkipUnless skips the test unless the optional server service is
// running, naming the command that starts it.
func SkipUnless(t testing.TB, service string) {
	t.Helper()
	s, ok := optional[service]
	if !ok {
		t.Fatalf("no optional server %q", service)
	}
	skipUnlessListening(t, s)
}

// SkipUnlessRunningAt skips the test when address is an optional server's
// that is not running; any other address it leaves to the test.
func SkipUnlessRunningAt(t testing.TB, address string) {
	t.Helper()
	for _, s := range optional {
		if s.address == address {
			skipUnlessListening(t, s)
		}
	}
}

// skipUnlessListening skips the test unless something accepts a TCP
// connection at the server's address.
func skipUnlessListening(t testing.TB, s server) {
	t.Helper()
	c, err := net.DialTimeout("tcp", s.address, time.Second)
	if err != nil {
		t.Skipf("no server at %s: start it with go run ./tools/dev servers up --profile %s %s", s.address, s.profile, s.service)
	}
	c.Close()
}
