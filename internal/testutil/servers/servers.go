// Package servers is the one home of the integration test servers'
// addresses and sign-ins, which must match compose.yaml. It imports
// nothing that imports internal/db, so db's own tests use it too.
package servers

import (
	"math/rand/v2"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"dgopher/internal/testutil/serverlock"
)

// Host is where every test server listens.
const Host = "127.0.0.1"

// The compose.yaml profiles that start the optional servers; the others
// start without one.
const (
	Compat     = "compat"
	Enterprise = "enterprise"
)

// Server is one listener of a compose.yaml service and how the tests sign
// in to it.
type Server struct {
	Service, Profile         string
	Port                     int
	User, Password, Database string
}

// Address is the server's host:port.
func (s Server) Address() string { return Address(s.Port) }

// MongoURI is the server's MongoDB URI. A replica set's member names
// itself by its address inside the container, so a client that discovered
// the set from the host would dial the wrong port: directConnection=true
// keeps it on the published one.
func (s Server) MongoURI() string {
	sign := ""
	if s.User != "" {
		sign = s.User + ":" + s.Password + "@"
	}
	return "mongodb://" + sign + s.Address() + "/?directConnection=true"
}

// Address is Host's address at port.
func Address(port int) string { return net.JoinHostPort(Host, strconv.Itoa(port)) }

var (
	Postgres    = Server{Service: "postgres", Port: 15432, User: "postgres", Password: "dgopher", Database: "postgres"}
	MySQL       = Server{Service: "mysql", Port: 13306, User: "root", Password: "dgopher", Database: "shop"}
	MariaDB     = Server{Service: "mariadb", Profile: Compat, Port: 13307, User: "root", Password: "dgopher", Database: "shop"}
	TiDB        = Server{Service: "tidb", Profile: Compat, Port: 14000, User: "root", Password: "dgopher", Database: "shop"}
	CockroachDB = Server{Service: "cockroachdb", Profile: Compat, Port: 26257, User: "dgopher", Password: "dgopher", Database: "shop"}
	YugabyteDB  = Server{Service: "yugabytedb", Profile: Compat, Port: 15433, User: "yugabyte", Password: "dgopher", Database: "shop"}
	TimescaleDB = Server{Service: "timescaledb", Profile: Compat, Port: 15434, User: "postgres", Password: "dgopher", Database: "shop"}
	ClickHouse  = Server{Service: "clickhouse", Port: 19000, User: "default", Password: "dgopher", Database: "default"}
	// ClickHouseHTTP is the clickhouse service's HTTP interface.
	ClickHouseHTTP = Server{Service: "clickhouse", Port: 18123, User: "default", Password: "dgopher", Database: "default"}
	SQLServer      = Server{Service: "sqlserver", Profile: Enterprise, Port: 11433, User: "sa", Password: "Dgopher-1", Database: "shop"}
	// Oracle signs in as the app user that owns the test schema;
	// OracleSystem as the administrator, whose password is ORACLE_PASSWORD.
	Oracle       = Server{Service: "oracle", Profile: Enterprise, Port: 11521, User: "dgopher", Password: "dgopher", Database: "FREEPDB1"}
	OracleSystem = Server{Service: "oracle", Profile: Enterprise, Port: 11521, User: "system", Password: "dgopher", Database: "FREEPDB1"}
	// OracleTCPS and OracleMTLS are the oracle service's TCPS listeners,
	// the second asking for a client certificate. They are absent from a
	// container made before compose.yaml had them.
	OracleTCPS = Server{Service: "oracle", Profile: Enterprise, Port: 12484, User: "dgopher", Password: "dgopher", Database: "FREEPDB1"}
	OracleMTLS = Server{Service: "oracle", Profile: Enterprise, Port: 12485, User: "dgopher", Password: "dgopher", Database: "FREEPDB1"}
	// MongoPrimary is the replica set rs0's only member, with
	// transactions and change streams; MongoStandalone has neither.
	MongoPrimary    = Server{Service: "mongo", Port: 27018}
	MongoStandalone = Server{Service: "mongo-standalone", Profile: Compat, Port: 27019}
	// FerretDB takes the user of the PostgreSQL server behind it.
	FerretDB = Server{Service: "ferretdb", Profile: Compat, Port: 27020, User: "dgopher", Password: "dgopher"}
	// Quack is a DuckDB server over Quack on plain HTTP, QuackTLS the same
	// server over HTTPS with a certificate it made itself; the token is
	// the password.
	Quack    = Server{Service: "quack", Profile: Compat, Port: 19494, Password: "dgopher"}
	QuackTLS = Server{Service: "quack", Profile: Compat, Port: 19495, Password: "dgopher"}
)

// All returns every Server listener declared in this package.
func All() []Server {
	return []Server{
		Postgres, MySQL, MariaDB, TiDB, CockroachDB, YugabyteDB, TimescaleDB,
		ClickHouse, ClickHouseHTTP, SQLServer,
		Oracle, OracleSystem, OracleTCPS, OracleMTLS,
		MongoPrimary, MongoStandalone, FerretDB,
		Quack, QuackTLS,
	}
}

// RedisFamily is the test servers of one engine of Redis's family.
type RedisFamily struct {
	// Engine is the db.Engine the tests' connections are set to.
	Engine string
	// Profile starts the family's servers; "" when they always run.
	Profile string
	// Port is the standalone server's.
	Port int
	// ModulesPort is the server with JSON and search, and on Redis 8
	// time series, vector sets and arrays.
	ModulesPort int
	// ClusterPorts are the cluster's three masters.
	ClusterPorts []int
	// MasterPort is the master the sentinel watches, as "mymaster".
	MasterPort int
	// SentinelPort is the sentinel's.
	SentinelPort int
}

// The cluster's nodes and the sentinel's master take RedisPassword, the
// sentinel SentinelPassword.
const (
	RedisPassword    = "dgopher"
	SentinelPassword = "sentinelpw"
)

var (
	Redis = RedisFamily{Engine: "redis", Port: 16379, ModulesPort: 16385, ClusterPorts: []int{17000, 17001, 17002}, MasterPort: 16380, SentinelPort: 26379}
	// Valkey's standalone server is valkey-bundle's, with its modules: the
	// integration tests take turns (serverlock), so they share it.
	Valkey = RedisFamily{Engine: "valkey", Profile: Compat, Port: 16386, ModulesPort: 16386, ClusterPorts: []int{17100, 17101, 17102}, MasterPort: 16390, SentinelPort: 26390}
)

// Integration skips the test unless DGOPHER_IT is set, and then holds
// the servers for it alone. The servers are compose.yaml's (see
// docs/development.md): go run ./tools/dev test --it -- ./internal/db/
func Integration(t testing.TB) {
	t.Helper()
	if os.Getenv("DGOPHER_IT") == "" {
		t.Skip("set DGOPHER_IT=1 to run against the test servers")
	}
	// The packages' tests run in parallel processes, and seed and change
	// the same schemas: one test at a time uses the servers.
	serverlock.Lock(t)
}

var (
	deadPortOnce sync.Once
	deadPortNext atomic.Int32
)

// DeadPort returns a port on 127.0.0.1 nothing listens on, chosen outside the
// OS ephemeral ranges (Linux 32768–60999, macOS/Windows 49152–65535) with a
// random per-process starting offset so concurrent tests and package test
// binaries cannot rebind the closed port while another test dials it.
func DeadPort(t testing.TB) int {
	t.Helper()
	const base, span = 29100, 900
	deadPortOnce.Do(func() {
		deadPortNext.Store(int32(rand.IntN(span)))
	})
	for range span {
		p := base + int(deadPortNext.Add(1)-1)%span
		l, err := net.Listen("tcp", net.JoinHostPort(Host, strconv.Itoa(p)))
		if err == nil {
			l.Close()
			return p
		}
	}
	l, err := net.Listen("tcp", net.JoinHostPort(Host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}
