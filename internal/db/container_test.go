package db

import (
	"fmt"
	"strings"
	"testing"
)

// A container of a database image becomes a connection to its published
// port, logged in as its environment says, for the engine of its image.
func TestContainerConfig(t *testing.T) {
	const odd = "p@ss:w/o?r#d% x"
	type want struct {
		engine     Engine
		user       string
		password   string
		database   string
		host       string
		port       int
		tls        TLSMode
		protocol   ClickHouseProtocol
		authSource string
		direct     bool
	}
	for _, c := range []struct {
		name      string
		image     string
		env       map[string]string
		published map[int]string
		want      want
	}{
		{"postgres", "docker.io/library/postgres:19",
			map[string]string{"POSTGRES_USER": "app", "POSTGRES_PASSWORD": "secret", "POSTGRES_DB": "shop"},
			map[int]string{5432: "127.0.0.1:15432"},
			want{engine: Postgres, user: "app", password: "secret", database: "shop", host: "127.0.0.1", port: 15432}},
		{"postgres password only", "postgres:17",
			map[string]string{"POSTGRES_PASSWORD": "secret"},
			map[int]string{5432: "127.0.0.1:5432"},
			want{engine: Postgres, user: "postgres", password: "secret", host: "127.0.0.1", port: 5432}},
		{"postgres odd password and database", "postgis/postgis:17-3.5",
			map[string]string{"POSTGRES_PASSWORD": odd, "POSTGRES_DB": "my db/x?#"},
			map[int]string{5432: "[::1]:15432"},
			want{engine: Postgres, user: "postgres", password: odd, database: "my db/x?#", host: "::1", port: 15432}},
		{"postgres no environment", "pgvector/pgvector:pg17", nil,
			map[int]string{5432: "localhost:15432"},
			want{engine: Postgres, user: "postgres", host: "localhost", port: 15432}},
		{"bitnami postgresql", "docker.io/bitnami/postgresql:17",
			map[string]string{"POSTGRESQL_USERNAME": "app", "POSTGRESQL_PASSWORD": "secret", "POSTGRESQL_DATABASE": "shop"},
			map[int]string{5432: "127.0.0.1:15432"},
			want{engine: Postgres, user: "app", password: "secret", database: "shop", host: "127.0.0.1", port: 15432}},
		{"nothing published", "postgres", map[string]string{"POSTGRES_PASSWORD": "secret"}, nil,
			want{engine: Postgres, user: "postgres", password: "secret", host: "localhost"}},
		{"cockroachdb", "docker.io/cockroachdb/cockroach:latest-v26.4",
			map[string]string{"COCKROACH_USER": "app", "COCKROACH_PASSWORD": "secret", "COCKROACH_DATABASE": "shop"},
			map[int]string{26257: "127.0.0.1:26257", 8080: "127.0.0.1:8080"},
			want{engine: CockroachDB, user: "app", password: "secret", database: "shop", host: "127.0.0.1", port: 26257}},
		{"yugabytedb", "yugabytedb/yugabyte:2025.2.9.0-b87",
			map[string]string{"YSQL_USER": "app", "YSQL_PASSWORD": "secret", "YSQL_DB": "shop"},
			map[int]string{5433: "127.0.0.1:15433"},
			want{engine: YugabyteDB, user: "app", password: "secret", database: "shop", host: "127.0.0.1", port: 15433}},
		{"yugabytedb password only", "yugabytedb/yugabyte",
			map[string]string{"YSQL_PASSWORD": "secret", "YSQL_DB": "shop"},
			map[int]string{5433: "127.0.0.1:15433"},
			want{engine: YugabyteDB, user: "yugabyte", password: "secret", database: "shop", host: "127.0.0.1", port: 15433}},
		{"timescaledb", "timescale/timescaledb:latest-pg18",
			map[string]string{"POSTGRES_USER": "app", "POSTGRES_PASSWORD": "secret", "POSTGRES_DB": "shop"},
			map[int]string{5432: "127.0.0.1:15434"},
			want{engine: TimescaleDB, user: "app", password: "secret", database: "shop", host: "127.0.0.1", port: 15434}},
		{"timescaledb-ha", "timescale/timescaledb-ha:pg17",
			map[string]string{"POSTGRES_PASSWORD": "secret"},
			map[int]string{5432: "127.0.0.1:15434"},
			want{engine: TimescaleDB, user: "postgres", password: "secret", host: "127.0.0.1", port: 15434}},
		{"mysql user before root", "mysql:9.7",
			map[string]string{"MYSQL_USER": "app", "MYSQL_PASSWORD": "secret", "MYSQL_ROOT_PASSWORD": "rootpw", "MYSQL_DATABASE": "shop"},
			map[int]string{3306: "127.0.0.1:13306", 33060: "127.0.0.1:33060"},
			want{engine: MySQL, user: "app", password: "secret", database: "shop", host: "127.0.0.1", port: 13306}},
		{"mysql root", "container-registry.oracle.com/mysql/mysql-server:8.0",
			map[string]string{"MYSQL_ROOT_PASSWORD": odd, "MYSQL_DATABASE": "shop"},
			map[int]string{3306: "127.0.0.1:13306"},
			want{engine: MySQL, user: "root", password: odd, database: "shop", host: "127.0.0.1", port: 13306}},
		{"mariadb's keys before mysql's", "mariadb:12.3",
			map[string]string{
				"MARIADB_USER": "app", "MARIADB_PASSWORD": "secret", "MARIADB_ROOT_PASSWORD": "rootpw", "MARIADB_DATABASE": "shop",
				"MYSQL_USER": "old", "MYSQL_PASSWORD": "oldpw", "MYSQL_ROOT_PASSWORD": "oldroot", "MYSQL_DATABASE": "olddb",
			},
			map[int]string{3306: "127.0.0.1:13307"},
			want{engine: MariaDB, user: "app", password: "secret", database: "shop", host: "127.0.0.1", port: 13307}},
		{"mariadb root by mysql's key", "mariadb",
			map[string]string{"MYSQL_ROOT_PASSWORD": "rootpw", "MYSQL_DATABASE": "shop"},
			map[int]string{3306: "127.0.0.1:13307"},
			want{engine: MariaDB, user: "root", password: "rootpw", database: "shop", host: "127.0.0.1", port: 13307}},
		{"tidb", "docker.io/pingcap/tidb:v8.5.8",
			map[string]string{"MYSQL_ROOT_PASSWORD": "ignored"},
			map[int]string{4000: "127.0.0.1:14000"},
			want{engine: TiDB, user: "root", host: "127.0.0.1", port: 14000}},
		{"clickhouse native first", "clickhouse/clickhouse-server:26.8",
			map[string]string{"CLICKHOUSE_USER": "app", "CLICKHOUSE_PASSWORD": "secret", "CLICKHOUSE_DB": "shop"},
			map[int]string{9000: "127.0.0.1:19000", 8123: "127.0.0.1:18123"},
			want{engine: ClickHouse, user: "app", password: "secret", database: "shop", host: "127.0.0.1", port: 19000}},
		{"clickhouse http only", "yandex/clickhouse-server:22.1",
			map[string]string{"CLICKHOUSE_PASSWORD": "secret"},
			map[int]string{8123: "127.0.0.1:18123"},
			want{engine: ClickHouse, user: "default", password: "secret", host: "127.0.0.1", port: 18123, protocol: ClickHouseHTTP}},
		{"sql server", "mcr.microsoft.com/mssql/server:2022-latest",
			map[string]string{"MSSQL_SA_PASSWORD": odd, "SA_PASSWORD": "old"},
			map[int]string{1433: "127.0.0.1:11433"},
			want{engine: SQLServer, user: "sa", password: odd, host: "127.0.0.1", port: 11433, tls: TLSPrefer}},
		{"sql server's old key", "mcr.microsoft.com/azure-sql-edge",
			map[string]string{"SA_PASSWORD": "Secret-1", "MSSQL_DB": "shop"},
			map[int]string{1433: "127.0.0.1:11433"},
			want{engine: SQLServer, user: "sa", password: "Secret-1", host: "127.0.0.1", port: 11433, tls: TLSPrefer}},
		{"oracle", "docker.io/gvenzl/oracle-free:slim-faststart",
			map[string]string{"ORACLE_PASSWORD": odd, "APP_USER": "app", "APP_USER_PASSWORD": "secret"},
			map[int]string{1521: "127.0.0.1:11521", 2484: "127.0.0.1:12484"},
			want{engine: Oracle, user: "system", password: odd, host: "127.0.0.1", port: 11521, tls: TLSDisable}},
		{"oracle xe", "gvenzl/oracle-xe:21",
			map[string]string{"ORACLE_PASSWORD": "secret"},
			map[int]string{1521: "127.0.0.1:1521"},
			want{engine: Oracle, user: "system", password: "secret", host: "127.0.0.1", port: 1521, tls: TLSDisable}},
		{"redis", "redis:7",
			map[string]string{"REDIS_PASSWORD": odd},
			map[int]string{6379: "127.0.0.1:16379"},
			want{engine: Redis, password: odd, host: "127.0.0.1", port: 16379}},
		{"redis no password", "redis/redis-stack-server:7.4.0-v1", nil,
			map[int]string{6379: "127.0.0.1:16379"},
			want{engine: Redis, host: "127.0.0.1", port: 16379}},
		{"bitnami redis", "bitnami/redis:7.4",
			map[string]string{"REDIS_PASSWORD": "secret"},
			map[int]string{6379: "127.0.0.1:16379"},
			want{engine: Redis, password: "secret", host: "127.0.0.1", port: 16379}},
		{"valkey", "docker.io/valkey/valkey:9.2.1", nil,
			map[int]string{6379: "127.0.0.1:16386"},
			want{engine: Valkey, host: "127.0.0.1", port: 16386}},
		{"bitnami valkey", "bitnami/valkey:8",
			map[string]string{"VALKEY_PASSWORD": "secret", "REDIS_PASSWORD": "not valkey's"},
			map[int]string{6379: "127.0.0.1:16386"},
			want{engine: Valkey, password: "secret", host: "127.0.0.1", port: 16386}},
		{"mongodb root", "mongo:8.3.13",
			map[string]string{"MONGO_INITDB_ROOT_USERNAME": "root", "MONGO_INITDB_ROOT_PASSWORD": odd, "MONGO_INITDB_DATABASE": "app"},
			map[int]string{27017: "127.0.0.1:27018"},
			want{engine: MongoDB, user: "root", password: odd, database: "app", host: "127.0.0.1", port: 27018, authSource: "admin", direct: true}},
		{"mongodb no login", "mongodb/mongodb-community-server:8.0-ubi9",
			map[string]string{"MONGO_INITDB_DATABASE": "app"},
			map[int]string{27017: "127.0.0.1:27018"},
			want{engine: MongoDB, database: "app", host: "127.0.0.1", port: 27018, direct: true}},
		{"mongodb community server's own keys", "mongodb/mongodb-community-server",
			map[string]string{"MONGODB_INITDB_ROOT_USERNAME": "root", "MONGODB_INITDB_ROOT_PASSWORD": "secret"},
			map[int]string{27017: "127.0.0.1:27018"},
			want{engine: MongoDB, user: "root", password: "secret", host: "127.0.0.1", port: 27018, authSource: "admin", direct: true}},
		{"ferretdb", "ghcr.io/ferretdb/ferretdb:2.7.0",
			map[string]string{"FERRETDB_POSTGRESQL_URL": "postgres://u:p@pg:5432/postgres"},
			map[int]string{27017: "127.0.0.1:27020"},
			want{engine: FerretDB, host: "127.0.0.1", port: 27020, direct: true}},
	} {
		cfg, ok := Container{Image: c.image, Env: c.env, Published: c.published}.Config()
		if !ok {
			t.Errorf("%s: no connection", c.name)
			continue
		}
		got := want{cfg.Engine, cfg.User, cfg.Password, cfg.Database, cfg.Host, cfg.Port, cfg.TLS,
			cfg.ClickHouseProtocol, cfg.Mongo.AuthSource, cfg.Mongo.DirectConnection}
		if got != c.want {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
	if cfg, ok := (Container{Image: "ghcr.io/ferretdb/postgres-documentdb:17-0.107.0-ferretdb-2.7.0"}).Config(); ok {
		t.Errorf("FerretDB's PostgreSQL is no engine's image, got %+v", cfg)
	}
}

// Every engine that names images reads a container with all its keys set,
// so a key added later cannot silently drop that engine's containers.
func TestContainerConfigEveryEngine(t *testing.T) {
	for _, e := range Engines() {
		img := rulesOf(e).containerImage()
		if len(img.repos) == 0 {
			continue
		}
		env := map[string]string{}
		set := func(key string) {
			if key != "" {
				env[key] = "v" + key
			}
		}
		for _, l := range img.logins {
			set(l.user)
			set(l.password)
		}
		for _, k := range img.database {
			set(k)
		}
		published := map[int]string{}
		for i, p := range img.ports {
			published[p.port] = fmt.Sprintf("127.0.0.1:%d", 20000+i)
		}
		if len(img.ports) == 0 {
			published[e.DefaultPort()] = "127.0.0.1:20000"
		}
		for _, repo := range img.repos {
			cfg, ok := Container{Image: repo + ":1", Env: env, Published: published}.Config()
			if !ok || cfg.Engine != e || cfg.Port != 20000 {
				t.Errorf("%s image %s: engine %q port %d ok %v", e, repo, cfg.Engine, cfg.Port, ok)
			}
		}
	}
}

// An image's engine is found whatever its registry, tag or digest, and
// through a mirror that keeps the repository's path at its end.
func TestImageEngine(t *testing.T) {
	for _, c := range []struct {
		image string
		want  Engine
	}{
		{"postgres", Postgres},
		{"docker.io/library/postgres:19", Postgres},
		{"localhost:5000/postgres:16", Postgres},
		{"localhost:5000/postgres", Postgres},
		{"postgres@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Postgres},
		{"postgres:17@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Postgres},
		{"harbor.corp/proxy/library/postgres:17", Postgres},
		{"mcr.microsoft.com/mssql/server:2022-latest", SQLServer},
		{"ghcr.io/ferretdb/ferretdb:2.7.0", FerretDB},
		{"docker.io/valkey/valkey-bundle:9.2.0", Valkey},
		{"timescale/timescaledb-ha:pg17", TimescaleDB},
		{"ghcr.io/ferretdb/postgres-documentdb:17-0.107.0-ferretdb-2.7.0", ""},
		{"nginx:latest", ""},
		{"example.com/postgres-tools:1", ""},
		{"example.com/mypostgres", ""},
		{"", ""},
	} {
		got, ok := ImageEngine(c.image)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%q: %q, %v; want %q", c.image, got, ok, c.want)
		}
	}
}

// No image belongs to two engines: no repository is another engine's, or
// the end of another's path.
func TestContainerReposUnique(t *testing.T) {
	for _, e := range Engines() {
		for _, repo := range rulesOf(e).containerImage().repos {
			for _, other := range Engines() {
				if other == e {
					continue
				}
				for _, o := range rulesOf(other).containerImage().repos {
					if repo == o || strings.HasSuffix(repo, "/"+o) {
						t.Errorf("%s's image %s is also %s's %s", e, repo, other, o)
					}
				}
			}
		}
	}
}

// The loopback, a socket path and no host at all are this computer.
func TestIsLocalHost(t *testing.T) {
	for _, c := range []struct {
		host  string
		local bool
	}{
		{"", true}, {"localhost", true}, {" localhost ", true}, {"localhost:5432", true},
		{"127.0.0.1", true}, {"127.8.0.1:5432", true}, {"::1", true}, {"[::1]:5432", true},
		{"/var/run/postgresql", true},
		{"LOCALHOST", false}, {"db.example.com", false}, {"10.0.0.5", false},
		{"0.0.0.0", false}, {"host.docker.internal", false}, {"[::1]", false},
	} {
		if got := IsLocalHost(c.host); got != c.local {
			t.Errorf("%q: %v", c.host, got)
		}
	}
}
