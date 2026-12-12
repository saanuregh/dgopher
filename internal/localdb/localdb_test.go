package localdb

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/servers"
)

func TestMain(m *testing.M) { os.Exit(testutil.Main(m)) }

// describe is one row as the tests compare it: name, engine, server,
// login, database and sources.
func describe(f Found) string {
	c := f.Config
	src := make([]string, len(f.Sources))
	for i, s := range f.Sources {
		src[i] = s.String()
	}
	return fmt.Sprintf("%s %s %s:%d %s:%s/%s [%s]", c.Name, c.Engine, c.Host, c.Port, c.User, c.Password, c.Database, strings.Join(src, "; "))
}

func describeAll(r Result) []string {
	out := make([]string, len(r.Found))
	for i, f := range r.Found {
		out[i] = describe(f)
	}
	return out
}

// Files reads the project's compose file and .env files into one row per
// server, each naming where it was found, with notes for what it could
// not offer.
func TestFiles(t *testing.T) {
	for _, c := range []struct {
		dir   string
		rows  []string
		notes []string
	}{
		{
			// A compose service and the .env URL on it are one row, the
			// login the .env's; a service built from source or of an image
			// of no engine is skipped; .envrc and folders are not read.
			dir: "basic",
			rows: []string{
				"db postgres localhost:5432 app:envpw/shop [.env: DATABASE_URL; compose: db]",
				"cache redis localhost:6379 :/ [compose: cache]",
			},
		},
		{
			// The first override file is merged: !override replaces the
			// ports, !reset clears them or the environment, a list is
			// appended and the environment merged by key.
			dir: "override",
			rows: []string{
				"db postgres localhost:15432 postgres:overpw/base [compose: db]",
				"mysql mysql localhost:13306 root:mysqlbase/dev [compose: mysql]",
				"mongo mongodb localhost:27017 :/ [compose: mongo]",
			},
			notes: []string{"compose: cache publishes no fixed port"},
		},
		{
			// Variables come from the sibling .env, with defaults, $$ and
			// a note naming a required variable that is not set.
			dir: "interpolation",
			rows: []string{
				"db postgres localhost:15432 ${literal}:interp-secret/appdb [compose: db]",
				"mysql mysql localhost:3306 root:/ [compose: mysql]",
			},
			notes: []string{"compose.yaml: MYSQL_PASSWORD is not set"},
		},
		{
			// env_file entries in every form are read, environment wins
			// over them, and one outside the folder is not read.
			dir: "envfile",
			rows: []string{
				"db postgres localhost:5432 postgres:filepw/fromenvironment [compose: db]",
				"mysql mysql localhost:3306 root:mysqlpw/ [compose: mysql]",
			},
			notes: []string{"compose: db names an env_file outside the project folder, which is not read"},
		},
		{
			// Every port form; a remote host comes last.
			dir: "ports",
			rows: []string{
				"pg-tcp postgres localhost:5432 postgres:/ [compose: pg-tcp]",
				"mysql-plain mysql localhost:3307 root:/ [compose: mysql-plain]",
				"redis-ipv6 redis localhost:6380 :/ [compose: redis-ipv6]",
				"mongo-long mongodb localhost:27018 :/ [compose: mongo-long]",
				"cockroach-long cockroachdb localhost:26258 root:/ [compose: cockroach-long]",
				"ch-remote clickhouse 192.168.1.5:19000 default:/ [compose: ch-remote]",
			},
			notes: []string{
				"compose: mariadb-udp publishes no fixed port",
				"compose: valkey-range publishes a range of ports, which is not read",
				"compose: pg-random publishes no fixed port",
				"compose: pg-host uses the host's network, so it publishes no fixed port",
			},
		},
		{
			// .env URLs on a service's name or container_name reach its
			// published port; on an unpublished one they give a note;
			// host.docker.internal is this computer.
			dir: "inside",
			rows: []string{
				"db postgres localhost:15432 app:insidepw/app [.env: DATABASE_URL; .env: REPLICA_URL; compose: db]",
				"localhost/events mongodb localhost:27017 :/events [.env: MONGO_URL]",
			},
			notes: []string{
				"compose: cache publishes no fixed port",
				".env: REDIS_URL points at compose service cache, which publishes no port",
			},
		},
		{
			// One server found three ways is one row, its login from
			// .env.local, which ranks first.
			dir: "threeways",
			rows: []string{
				"db postgres localhost:5432 app:localpw/app [.env.local: DATABASE_URL; .env: DATABASE_URL; compose: db]",
			},
		},
		{
			// An example file ranks after every other source: it gives no
			// login where compose has one, only what nothing else names.
			dir: "example",
			rows: []string{
				"localhost/shop mysql localhost:3306 root:localpw/shop [.env.local: MYSQL_URL]",
				"db postgres localhost:5432 postgres:composepw/app [compose: db; .env.example: DATABASE_URL]",
				"localhost redis localhost:6379 :/ [.env.example: REDIS_URL]",
			},
		},
	} {
		t.Run(c.dir, func(t *testing.T) {
			r := Files(filepath.Join("testdata", c.dir))
			if got := describeAll(r); !slices.Equal(got, c.rows) {
				t.Errorf("rows:\n got %q\nwant %q", got, c.rows)
			}
			if !slices.Equal(r.Notes, c.notes) {
				t.Errorf("notes:\n got %q\nwant %q", r.Notes, c.notes)
			}
			for _, n := range r.Notes {
				for _, secret := range []string{"interp-secret", "interp-hint-value", "filepw", "insidepw"} {
					if strings.Contains(n, secret) {
						t.Errorf("note %q holds %q", n, secret)
					}
				}
			}
		})
	}
}

// A compose file that is not YAML, and URLs that do not parse, give a note
// naming the file and line, never a value from them.
func TestFilesBadYAMLKeepsSecrets(t *testing.T) {
	r := Files(filepath.Join("testdata", "badyaml"))
	if len(r.Found) != 0 {
		t.Errorf("rows: %q", describeAll(r))
	}
	if len(r.Notes) != 1 || !strings.HasPrefix(r.Notes[0], "compose.yaml: ") || !strings.Contains(r.Notes[0], "line ") {
		t.Errorf("notes: %q", r.Notes)
	}
	for _, n := range r.Notes {
		if strings.Contains(n, "badyaml-secret") {
			t.Errorf("note %q holds the secret", n)
		}
	}
}

// At most 20 .env files are read, each at most 1 MiB, with a note for
// what is left out.
func TestFilesEnvLimits(t *testing.T) {
	dir := t.TempDir()
	for i := range 22 {
		url := fmt.Sprintf("DATABASE_URL=postgres://u:p@localhost:%d/app\n", 6000+i)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf(".env.n%02d", i)), []byte(url), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	big := "DATABASE_URL=postgres://u:p@localhost:7000/app\n" + strings.Repeat("#\n", 1<<19+1)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	r := Files(dir)
	// The 20 are .env, too big, and .env.n00 to .env.n18.
	if len(r.Found) != 19 {
		t.Errorf("rows: %d, want 19", len(r.Found))
	}
	want := []string{".env is over 1 MiB, so it is not read", "only the first 20 of 23 .env files are read"}
	if !slices.Equal(r.Notes, want) {
		t.Errorf("notes:\n got %q\nwant %q", r.Notes, want)
	}
}

// The repository's own compose.yaml gives each integration server's engine
// and port as internal/testutil/servers has them.
func TestFilesOnRepoCompose(t *testing.T) {
	want := map[string]struct {
		engine db.Engine
		port   int
	}{
		servers.Postgres.Service:        {db.Postgres, servers.Postgres.Port},
		servers.MySQL.Service:           {db.MySQL, servers.MySQL.Port},
		servers.MariaDB.Service:         {db.MariaDB, servers.MariaDB.Port},
		servers.TiDB.Service:            {db.TiDB, servers.TiDB.Port},
		servers.CockroachDB.Service:     {db.CockroachDB, servers.CockroachDB.Port},
		servers.YugabyteDB.Service:      {db.YugabyteDB, servers.YugabyteDB.Port},
		servers.TimescaleDB.Service:     {db.TimescaleDB, servers.TimescaleDB.Port},
		servers.ClickHouse.Service:      {db.ClickHouse, servers.ClickHouse.Port},
		servers.SQLServer.Service:       {db.SQLServer, servers.SQLServer.Port},
		servers.Oracle.Service:          {db.Oracle, servers.Oracle.Port},
		servers.MongoPrimary.Service:    {db.MongoDB, servers.MongoPrimary.Port},
		servers.MongoStandalone.Service: {db.MongoDB, servers.MongoStandalone.Port},
		servers.FerretDB.Service:        {db.FerretDB, servers.FerretDB.Port},
		"redis":                         {db.Redis, servers.Redis.Port},
		"redis8":                        {db.Redis, servers.Redis.ModulesPort},
		"valkey":                        {db.Valkey, servers.Valkey.Port},
	}
	r := Files(filepath.Join("..", ".."))
	seen := map[string]bool{}
	for _, f := range r.Found {
		name := f.Sources[0].Name
		w, ok := want[name]
		if !ok {
			t.Errorf("unexpected row %s", describe(f))
			continue
		}
		seen[name] = true
		if f.Config.Engine != w.engine || f.Config.Port != w.port || f.Config.Host != "localhost" {
			t.Errorf("%s: %s localhost:%d, want %s localhost:%d", name, f.Config.Engine, f.Config.Port, w.engine, w.port)
		}
	}
	for _, name := range []string{"postgres", "mysql", "clickhouse", "redis", "mongo"} {
		if !seen[name] {
			t.Errorf("%s not found; notes %q", name, r.Notes)
		}
	}
}

// Same says whether two connections reach one server.
func TestSame(t *testing.T) {
	pg := func(host string, port int) *db.Config { return &db.Config{Engine: db.Postgres, Host: host, Port: port} }
	ssh := pg("localhost", 5432)
	ssh.SSH.Enabled = true
	proxy := pg("localhost", 5432)
	proxy.Proxy.Kind = "socks5"
	chHTTP := &db.Config{Engine: db.ClickHouse, Host: "localhost", ClickHouseProtocol: db.ClickHouseHTTP}
	for _, c := range []struct {
		x, y *db.Config
		same bool
	}{
		{pg("localhost", 5432), pg("127.0.0.1", 5432), true},
		{pg("localhost", 0), pg("::1", 5432), true},
		{pg("", 0), pg("localhost", 5432), true},
		{pg("localhost", 5432), pg("localhost", 5433), false},
		{pg("db.example.com", 5432), pg("DB.example.com", 0), true},
		{pg("db.example.com", 5432), pg("localhost", 5432), false},
		{pg("localhost", 5432), &db.Config{Engine: db.TimescaleDB, Host: "localhost"}, true},
		{pg("localhost", 5432), &db.Config{Engine: db.MySQL, Host: "localhost", Port: 5432}, false},
		{&db.Config{Engine: db.ClickHouse, Host: "localhost", Port: 8123}, chHTTP, true},
		{&db.Config{Engine: db.ClickHouse, Host: "localhost"}, chHTTP, false},
		{ssh, pg("localhost", 5432), false},
		{pg("localhost", 5432), proxy, false},
	} {
		if got := Same(c.x, c.y); got != c.same {
			t.Errorf("%s %s:%d vs %s %s:%d: %v", c.x.Engine, c.x.Host, c.x.Port, c.y.Engine, c.y.Host, c.y.Port, got)
		}
	}
}

func TestFilesRefusesSymlinksOutsideRoot(t *testing.T) {
	outside := t.TempDir()
	write := func(dir, name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	outCompose := write(outside, "compose.yaml", "services:\n  db:\n    image: postgres:16\n    ports: ['5432:5432']\n")
	outOverride := write(outside, "compose.override.yaml", "services:\n  cache:\n    image: redis:7\n    ports: ['6379:6379']\n")
	outEnvFile := write(outside, "secret.env", "POSTGRES_PASSWORD=outside-secret\n")
	outDotEnv := write(outside, "dot.env", "OUT_PORT=9999\nDATABASE_URL=postgres://dot:pw@localhost:5434/dotdb\n")
	outDotEnvLocal := write(outside, "dot.env.local", "DATABASE_URL=postgres://local:pw@localhost:5435/localdb\n")

	t.Run("symlinked compose and dotenv", func(t *testing.T) {
		dir := t.TempDir()
		for name, target := range map[string]string{
			"compose.yaml": outCompose,
			".env":         outDotEnv,
			".env.local":   outDotEnvLocal,
		} {
			if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
				t.Skip(err)
			}
		}
		r := Files(dir)
		if len(r.Found) != 0 {
			t.Errorf("read files through symlinks outside root: %q", describeAll(r))
		}
	})

	t.Run("symlinked env_file override and interpolation dotenv", func(t *testing.T) {
		dir := t.TempDir()
		write(dir, "compose.yaml", "services:\n  db:\n    image: postgres:16\n    env_file: linked.env\n    ports: ['${OUT_PORT:-5432}:5432']\n")
		for name, target := range map[string]string{
			"compose.override.yaml": outOverride,
			"linked.env":            outEnvFile,
			".env":                  outDotEnv,
		} {
			if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
				t.Skip(err)
			}
		}
		r := Files(dir)
		got := describeAll(r)
		want := []string{"db postgres localhost:5432 postgres:/ [compose: db]"}
		if !slices.Equal(got, want) {
			t.Errorf("rows:\n got %q\nwant %q", got, want)
		}
		wantNote := "compose: db names an env_file outside the project folder, which is not read"
		if !slices.Contains(r.Notes, wantNote) {
			t.Errorf("notes %q missing %q", r.Notes, wantNote)
		}
	})
}

func TestComposeFileSizeCap(t *testing.T) {
	dir := t.TempDir()
	body := "services:\n  db:\n    image: postgres:16\n    ports: ['5432:5432']\n# " + strings.Repeat("a", (2<<20)+1024) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	r := Files(dir)
	if len(r.Found) != 0 {
		t.Fatalf("oversized compose file read: %q", describeAll(r))
	}
	wantNote := "compose.yaml is over 2 MiB, so it is not read"
	if !slices.Contains(r.Notes, wantNote) {
		t.Fatalf("notes %q missing %q", r.Notes, wantNote)
	}
}
