package servers_test

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"dgopher/internal/testutil/servers"

	"go.yaml.in/yaml/v3"
)

type composeFile struct {
	Services map[string]composeService `yaml:"services"`
}

type composeService struct {
	Profiles    []string          `yaml:"profiles"`
	Ports       []string          `yaml:"ports"`
	Environment map[string]string `yaml:"environment"`
	Command     []string          `yaml:"command"`
	Entrypoint  []string          `yaml:"entrypoint"`
	Healthcheck struct {
		Test []string `yaml:"test"`
	} `yaml:"healthcheck"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod above %s", dir)
		}
		dir = parent
	}
}

func parseCompose(t *testing.T, root string) composeFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var c composeFile
	if err := yaml.Unmarshal(data, &c); err != nil {
		t.Fatalf("parse compose.yaml: %v", err)
	}
	return c
}

func publishedHostPorts(t *testing.T, svcName string, ports []string) []int {
	t.Helper()
	var out []int
	for _, p := range ports {
		parts := strings.Split(p, ":")
		if len(parts) != 3 {
			t.Errorf("service %s: port %q does not have host:hostPort:containerPort form", svcName, p)
			continue
		}
		if parts[0] != servers.Host {
			t.Errorf("service %s: port %q binds %q, want %q", svcName, p, parts[0], servers.Host)
		}
		n, err := strconv.Atoi(parts[1])
		if err != nil {
			t.Errorf("service %s: invalid host port in %q: %v", svcName, p, err)
			continue
		}
		out = append(out, n)
	}
	return out
}

func checkProfile(t *testing.T, svcName string, got []string, want string) {
	t.Helper()
	if want == "" {
		if len(got) != 0 {
			t.Errorf("service %s: compose profiles = %v, servers expects no profile", svcName, got)
		}
		return
	}
	if !slices.Equal(got, []string{want}) {
		t.Errorf("service %s: compose profiles = %v, want [%s]", svcName, got, want)
	}
}

func TestComposeMatchesServers(t *testing.T) {
	root := repoRoot(t)
	compose := parseCompose(t, root)

	coveredServices := map[string]bool{}
	coveredPorts := map[string]map[int]bool{}
	portOwner := map[int]string{}

	for _, s := range servers.All() {
		svc, ok := compose.Services[s.Service]
		if !ok {
			t.Errorf("servers.%s (port %d): missing service %q in compose.yaml", s.Service, s.Port, s.Service)
			continue
		}
		coveredServices[s.Service] = true
		checkProfile(t, s.Service, svc.Profiles, s.Profile)

		hostPorts := publishedHostPorts(t, s.Service, svc.Ports)
		if !slices.Contains(hostPorts, s.Port) {
			t.Errorf("service %s: servers port %d not published in compose.yaml ports %v", s.Service, s.Port, hostPorts)
		}
		if coveredPorts[s.Service] == nil {
			coveredPorts[s.Service] = map[int]bool{}
		}
		coveredPorts[s.Service][s.Port] = true

		if prev, exists := portOwner[s.Port]; exists && prev != s.Service {
			t.Errorf("port %d claimed by both %q and %q", s.Port, prev, s.Service)
		}
		portOwner[s.Port] = s.Service
	}

	// Every published port on a Server service must be listed in servers.All().
	for svcName, ports := range coveredPorts {
		for _, p := range publishedHostPorts(t, svcName, compose.Services[svcName].Ports) {
			if !ports[p] {
				t.Errorf("service %s publishes port %d in compose.yaml, but servers.All() omits it", svcName, p)
			}
		}
	}

	// Verify credentials and databases for every Server service.
	checkEnv := func(svcName, key, want string) {
		t.Helper()
		if got := compose.Services[svcName].Environment[key]; got != want {
			t.Errorf("service %s env %s = %q, want %q", svcName, key, got, want)
		}
	}
	checkContains := func(svcName, label, haystack, needle string) {
		t.Helper()
		if !strings.Contains(haystack, needle) {
			t.Errorf("service %s %s does not contain %q", svcName, label, needle)
		}
	}

	// postgres
	checkEnv("postgres", "POSTGRES_PASSWORD", servers.Postgres.Password)
	checkContains("postgres", "healthcheck", strings.Join(compose.Services["postgres"].Healthcheck.Test, " "), "-U "+servers.Postgres.User)

	// mysql
	checkEnv("mysql", "MYSQL_ROOT_PASSWORD", servers.MySQL.Password)
	checkEnv("mysql", "MYSQL_DATABASE", servers.MySQL.Database)

	// mariadb
	checkEnv("mariadb", "MARIADB_ROOT_PASSWORD", servers.MariaDB.Password)
	checkEnv("mariadb", "MARIADB_DATABASE", servers.MariaDB.Database)

	// tidb
	tidbEntry := strings.Join(compose.Services["tidb"].Entrypoint, " ")
	checkContains("tidb", "entrypoint", tidbEntry, fmt.Sprintf("User = '%s'", servers.TiDB.User))
	checkContains("tidb", "entrypoint", tidbEntry, fmt.Sprintf("SHA1('%s')", servers.TiDB.Password))
	checkContains("tidb", "entrypoint", tidbEntry, "CREATE DATABASE IF NOT EXISTS "+servers.TiDB.Database)

	// cockroachdb
	checkEnv("cockroachdb", "COCKROACH_USER", servers.CockroachDB.User)
	checkEnv("cockroachdb", "COCKROACH_PASSWORD", servers.CockroachDB.Password)
	checkEnv("cockroachdb", "COCKROACH_DATABASE", servers.CockroachDB.Database)

	// yugabytedb
	checkEnv("yugabytedb", "YSQL_PASSWORD", servers.YugabyteDB.Password)
	checkEnv("yugabytedb", "YSQL_DB", servers.YugabyteDB.Database)
	ybHC := strings.Join(compose.Services["yugabytedb"].Healthcheck.Test, " ")
	checkContains("yugabytedb", "healthcheck", ybHC, "-U "+servers.YugabyteDB.User)
	checkContains("yugabytedb", "healthcheck", ybHC, "-d "+servers.YugabyteDB.Database)

	// timescaledb
	checkEnv("timescaledb", "POSTGRES_PASSWORD", servers.TimescaleDB.Password)
	checkEnv("timescaledb", "POSTGRES_DB", servers.TimescaleDB.Database)
	tsHC := strings.Join(compose.Services["timescaledb"].Healthcheck.Test, " ")
	checkContains("timescaledb", "healthcheck", tsHC, "-U "+servers.TimescaleDB.User)
	checkContains("timescaledb", "healthcheck", tsHC, "-d "+servers.TimescaleDB.Database)

	// sqlserver
	checkEnv("sqlserver", "MSSQL_SA_PASSWORD", servers.SQLServer.Password)
	msHC := strings.Join(compose.Services["sqlserver"].Healthcheck.Test, " ")
	checkContains("sqlserver", "healthcheck", msHC, "-U "+servers.SQLServer.User)
	checkContains("sqlserver", "healthcheck", msHC, "-P "+servers.SQLServer.Password)
	checkContains("sqlserver", "healthcheck", msHC, "CREATE DATABASE "+servers.SQLServer.Database)

	// oracle
	checkEnv("oracle", "ORACLE_PASSWORD", servers.OracleSystem.Password)
	for _, s := range []servers.Server{servers.Oracle, servers.OracleTCPS, servers.OracleMTLS} {
		checkEnv("oracle", "APP_USER", s.User)
		checkEnv("oracle", "APP_USER_PASSWORD", s.Password)
	}

	// clickhouse
	for _, s := range []servers.Server{servers.ClickHouse, servers.ClickHouseHTTP} {
		checkEnv("clickhouse", "CLICKHOUSE_USER", s.User)
		checkEnv("clickhouse", "CLICKHOUSE_PASSWORD", s.Password)
	}

	// ferretdb + ferretdb-postgres backing service
	if pgURL, err := url.Parse(compose.Services["ferretdb"].Environment["FERRETDB_POSTGRESQL_URL"]); err != nil {
		t.Errorf("ferretdb FERRETDB_POSTGRESQL_URL: %v", err)
	} else {
		if got := pgURL.User.Username(); got != servers.FerretDB.User {
			t.Errorf("ferretdb url user = %q, want %q", got, servers.FerretDB.User)
		}
		if pw, _ := pgURL.User.Password(); pw != servers.FerretDB.Password {
			t.Errorf("ferretdb url password = %q, want %q", pw, servers.FerretDB.Password)
		}
	}
	if _, ok := compose.Services["ferretdb-postgres"]; !ok {
		t.Errorf("missing ferretdb-postgres service in compose.yaml")
	} else {
		coveredServices["ferretdb-postgres"] = true
		checkProfile(t, "ferretdb-postgres", compose.Services["ferretdb-postgres"].Profiles, servers.FerretDB.Profile)
		checkEnv("ferretdb-postgres", "POSTGRES_USER", servers.FerretDB.User)
		checkEnv("ferretdb-postgres", "POSTGRES_PASSWORD", servers.FerretDB.Password)
	}

	// quack token in serve.py
	servePy, err := os.ReadFile(filepath.Join(root, "internal", "db", "testdata", "quack", "serve.py"))
	if err != nil {
		t.Fatalf("read quack serve.py: %v", err)
	}
	checkContains("quack", "serve.py", string(servePy), fmt.Sprintf("TOKEN = %q", servers.Quack.Password))
	if servers.QuackTLS.Password != servers.Quack.Password {
		t.Errorf("QuackTLS.Password = %q, want %q", servers.QuackTLS.Password, servers.Quack.Password)
	}

	// Redis and Valkey families
	checkRedisFamily := func(f servers.RedisFamily, standaloneSvc, modulesSvc, clusterSvc, sentinelSvc string) {
		t.Helper()
		for _, name := range []string{standaloneSvc, modulesSvc, clusterSvc, sentinelSvc} {
			svc, ok := compose.Services[name]
			if !ok {
				t.Errorf("%s family: missing service %q in compose.yaml", f.Engine, name)
				return
			}
			coveredServices[name] = true
			checkProfile(t, name, svc.Profiles, f.Profile)
		}

		standalonePorts := publishedHostPorts(t, standaloneSvc, compose.Services[standaloneSvc].Ports)
		if !slices.Equal(standalonePorts, []int{f.Port}) {
			t.Errorf("service %s ports = %v, want [%d]", standaloneSvc, standalonePorts, f.Port)
		}
		modulesPorts := publishedHostPorts(t, modulesSvc, compose.Services[modulesSvc].Ports)
		if !slices.Equal(modulesPorts, []int{f.ModulesPort}) {
			t.Errorf("service %s ports = %v, want [%d]", modulesSvc, modulesPorts, f.ModulesPort)
		}

		clusterCmd := strings.Join(compose.Services[clusterSvc].Command, " ")
		for _, p := range f.ClusterPorts {
			checkContains(clusterSvc, "command", clusterCmd, fmt.Sprintf("%s:%d", servers.Host, p))
		}
		checkContains(clusterSvc, "command", clusterCmd, "--requirepass "+servers.RedisPassword)
		checkContains(clusterSvc, "command", clusterCmd, "--masterauth "+servers.RedisPassword)

		sentinelCmd := strings.Join(compose.Services[sentinelSvc].Command, " ")
		checkContains(sentinelSvc, "command", sentinelCmd, fmt.Sprintf("--port %d", f.MasterPort))
		checkContains(sentinelSvc, "command", sentinelCmd, "--requirepass "+servers.RedisPassword)
		checkContains(sentinelSvc, "command", sentinelCmd, fmt.Sprintf("port %d", f.SentinelPort))
		checkContains(sentinelSvc, "command", sentinelCmd, "requirepass "+servers.SentinelPassword)
		checkContains(sentinelSvc, "command", sentinelCmd, fmt.Sprintf("sentinel monitor mymaster %s %d", servers.Host, f.MasterPort))
		checkContains(sentinelSvc, "command", sentinelCmd, "sentinel auth-pass mymaster "+servers.RedisPassword)
	}

	checkRedisFamily(servers.Redis, "redis", "redis8", "redis-cluster", "redis-sentinel")
	checkRedisFamily(servers.Valkey, "valkey", "valkey", "valkey-cluster", "valkey-sentinel")

	// Every service in compose.yaml must be represented in servers.go.
	for svcName := range compose.Services {
		if !coveredServices[svcName] {
			t.Errorf("compose.yaml service %q is not covered by internal/testutil/servers", svcName)
		}
	}
}
