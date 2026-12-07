package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/s3server"

	"github.com/duckdb/duckdb-go/v2"
)

// openDuckConfig opens cfg as the app does, closed when the test ends.
func openDuckConfig(t *testing.T, cfg Config) *DB {
	t.Helper()
	cfg.Name, cfg.Engine = "duck", DuckDB
	if cfg.Database == "" {
		cfg.Database = ":memory:"
	}
	d, err := Open(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// duckQueryErr runs q and reads its rows, returning the error of either.
func duckQueryErr(d *sql.DB, q string) error {
	rows, err := d.Query(q)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

// noStoredSecrets fails the test if DuckDB wrote secrets under home.
func noStoredSecrets(t *testing.T, home string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(home, ".duckdb", "stored_secrets")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("DuckDB keeps secrets under the home folder: %v", err)
	}
}

func TestDuckDBRefusesPersistentSecrets(t *testing.T) {
	home := duckhome.Isolate(t)
	for name, access := range map[string]*CloudAccess{"no cloud access": nil, "cloud access": {Allowed: true}} {
		d := openDuckConfig(t, Config{Cloud: access})
		err := duckQueryErr(d.SQL, "CREATE PERSISTENT SECRET kept (TYPE http)")
		if err == nil || !strings.Contains(err.Error(), "Persistent secrets are disabled") {
			t.Errorf("%s: CREATE PERSISTENT SECRET: %v", name, err)
		}
	}
	noStoredSecrets(t, home)
}

func TestDuckDBWithoutCloudAccessBlocksURLs(t *testing.T) {
	// With httpfs at hand, DuckDB would load it and fetch: the block holds
	// even so.
	duckhome.Isolate(t, "httpfs")
	for name, access := range map[string]*CloudAccess{"nil": nil, "not allowed": {Secrets: []string{"CREATE SECRET x (TYPE http)"}}} {
		d := openDuckConfig(t, Config{Cloud: access})
		for _, url := range []string{"https://example.invalid/x.csv", "s3://bucket/x.parquet"} {
			err := duckQueryErr(d.SQL, "SELECT * FROM '"+url+"'")
			if err == nil || !strings.Contains(err.Error(), "has been disabled by configuration") {
				t.Errorf("%s: %s: %v", name, url, err)
			}
		}
		if err := duckQueryErr(d.SQL, "SET disabled_filesystems=''"); err == nil || !strings.Contains(err.Error(), "cannot be re-enabled") {
			t.Errorf("%s: typed re-enable: %v", name, err)
		}
		var secrets int
		if err := d.SQL.QueryRow("SELECT count(*) FROM duckdb_secrets()").Scan(&secrets); err != nil || secrets != 0 {
			t.Errorf("%s: %d secrets loaded without cloud access, %v", name, secrets, err)
		}
	}
}

func TestDuckDBAutoinstallOff(t *testing.T) {
	home := duckhome.Isolate(t)
	d := openDuckConfig(t, Config{Cloud: &CloudAccess{Allowed: true}})
	err := duckQueryErr(d.SQL, "SELECT * FROM 'https://example.invalid/x.csv'")
	if name, ok := MissingExtension(err); !ok || name != "httpfs" {
		t.Fatalf("MissingExtension = %q %v, of %v", name, ok, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".duckdb", "extensions")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("DuckDB downloaded an extension unasked: %v", err)
	}
	if got := DescribeError(err); got.Message != "This query needs DuckDB's httpfs extension" || got.Hint != "It isn't built into DGopher, which downloads it only after asking." {
		t.Errorf("message %q, hint %q", got.Message, got.Hint)
	}
}

func TestMissingExtensionParses(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		// As DuckDB v2.0.1 says it, the extension's quote unclosed.
		{&duckdb.Error{Type: duckdb.ErrorTypeAutoLoad, Msg: "Extension Autoloading Error: An error occurred while trying to automatically install the required extension 'httpfs:\n" +
			"Extension \"/home/u/.duckdb/extensions/v2.0.1/linux_amd64/httpfs.duckdb_extension\" not found.\nExtension \"httpfs\" is an existing extension.\n\nInstall it first using \"INSTALL httpfs\"."}, "httpfs"},
		{errors.New(`Install it first using "INSTALL azure".`), "azure"},
		{errors.New("Missing Extension Error: the required extension 'aws' is not loaded"), "aws"},
		{errors.New("wrapped: " + `Install it first using "INSTALL spatial_x2".`), "spatial_x2"},
		{errors.New(`Install it first using "INSTALL Bad;Name"`), ""},
		{errors.New("Catalog Error: Table with name x does not exist!"), ""},
		{nil, ""},
	} {
		got, ok := MissingExtension(c.err)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("MissingExtension(%v) = %q %v, want %q", c.err, got, ok, c.want)
		}
	}
}

func TestCloudSecretsLoadedAtConnect(t *testing.T) {
	const s3Keys = "CREATE OR REPLACE SECRET dg_one (TYPE s3, KEY_ID 'id', SECRET 'shh', REGION 'eu-west-1', SCOPE 's3://one/')"
	secretsOn := func(t *testing.T, d *sql.DB) {
		t.Helper()
		ctx := context.Background()
		// Both held at once: two connections of the pool, each opened
		// through the init hook.
		var conns []*sql.Conn
		for range 2 {
			c, err := d.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			conns = append(conns, c)
		}
		for i, c := range conns {
			var names string
			if err := c.QueryRowContext(ctx, "SELECT coalesce(string_agg(name, ',' ORDER BY name), '') FROM duckdb_secrets()").Scan(&names); err != nil {
				t.Fatal(err)
			}
			if names != "dg_one" {
				t.Errorf("connection %d: secrets %q, want dg_one", i, names)
			}
		}
	}

	t.Run("on every pooled connection", func(t *testing.T) {
		duckhome.Isolate(t, "httpfs")
		d, err := OpenScratchDuckDB(&CloudAccess{Allowed: true, Secrets: []string{s3Keys}})
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		secretsOn(t, d)
	})

	t.Run("a secret whose extension is missing is skipped", func(t *testing.T) {
		duckhome.Isolate(t)
		http := "CREATE OR REPLACE SECRET dg_one (TYPE http)"
		azure := "CREATE OR REPLACE SECRET dg_two (TYPE azure, CONNECTION_STRING 'AccountName=a;AccountKey=k')"
		d, err := OpenScratchDuckDB(&CloudAccess{Allowed: true, Secrets: []string{azure, http}})
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		secretsOn(t, d)
	})

	t.Run("any other failure fails the connection, its secret hidden", func(t *testing.T) {
		duckhome.Isolate(t)
		d, err := OpenScratchDuckDB(&CloudAccess{Allowed: true, Secrets: []string{"CREATE SECRET dg_bad (TYPE http, BEARER_TOKEN 'tok-123' NOPE 'x')"}})
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		err = d.Ping()
		if err == nil {
			t.Fatal("a broken secret connected")
		}
		if strings.Contains(err.Error(), "tok-123") {
			t.Errorf("the error shows the secret: %v", err)
		}
		if !strings.Contains(err.Error(), "storage credential") {
			t.Errorf("error %q does not say what failed", err)
		}
	})
}

func TestReadOnlyDuckDBKeepsLockDown(t *testing.T) {
	home := duckhome.Isolate(t)
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "kept.duckdb")
	if err := CreateFile(ctx, DuckDB, file); err != nil {
		t.Fatal(err)
	}
	d := openDuckConfig(t, Config{Database: file, ReadOnly: true})
	var mode, autoinstall, persistent string
	if err := d.SQL.QueryRow("SELECT current_setting('access_mode'), current_setting('autoinstall_known_extensions')::VARCHAR, current_setting('allow_persistent_secrets')::VARCHAR").
		Scan(&mode, &autoinstall, &persistent); err != nil {
		t.Fatal(err)
	}
	if mode != "read_only" || autoinstall != "false" || persistent != "false" {
		t.Errorf("access_mode %s, autoinstall %s, persistent secrets %s", mode, autoinstall, persistent)
	}
	if err := duckQueryErr(d.SQL, "CREATE PERSISTENT SECRET kept (TYPE http)"); err == nil || !strings.Contains(err.Error(), "Persistent secrets are disabled") {
		t.Errorf("CREATE PERSISTENT SECRET: %v", err)
	}
	if err := duckQueryErr(d.SQL, "CREATE TABLE t (a INT)"); err == nil {
		t.Error("a read-only file took a write")
	}
	noStoredSecrets(t, home)
}

func TestDuckDBOpenRefusals(t *testing.T) {
	duckhome.Isolate(t)
	ctx := context.Background()
	dir := t.TempDir()
	if _, err := Open(ctx, Config{Name: "d", Engine: DuckDB, Database: filepath.Join(dir, "missing.duckdb")}, nil); err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.duckdb")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("opening a missing file made it: %v", err)
	}
	if _, err := Open(ctx, Config{Name: "d", Engine: DuckDB, Database: filepath.Join(dir, "a?b.duckdb"), ReadOnly: true}, nil); err == nil || !strings.Contains(err.Error(), "contains '?'") {
		t.Errorf("path with '?': %v", err)
	}
	// The driver reads the DSN as a URL, so after a '#' its options,
	// read-only and the lock-down among them, would be dropped.
	if _, err := Open(ctx, Config{Name: "d", Engine: DuckDB, Database: filepath.Join(dir, "a#b.duckdb"), ReadOnly: true}, nil); err == nil || !strings.Contains(err.Error(), "contains '#'") {
		t.Errorf("path with '#': %v", err)
	}
}

// Apart runs the app's statements on a connection of the DuckDB
// database outside the pool: a transaction open on the pool neither waits
// for them nor takes them, so its ROLLBACK keeps a secret created apart,
// which the pool's connection sees once its transaction ends.
func TestApartOutsidePoolTransaction(t *testing.T) {
	duckhome.Isolate(t, "httpfs")
	d := openDuckConfig(t, Config{Cloud: &CloudAccess{Allowed: true}})
	ctx := context.Background()
	if _, err := d.SQL.Exec("LOAD httpfs"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec("CREATE SECRET old (TYPE s3, KEY_ID 'k', SECRET 's', SCOPE 's3://old/')"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec("BEGIN TRANSACTION"); err != nil {
		t.Fatal(err)
	}
	apart, err := d.Apart()
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"CREATE OR REPLACE SECRET dg_new (TYPE s3, KEY_ID 'k', SECRET 's', SCOPE 's3://new/')", "DROP TEMPORARY SECRET IF EXISTS old"} {
		if _, err := apart.ExecContext(ctx, stmt); err != nil {
			t.Fatal(stmt, err)
		}
	}
	if err := apart.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	var names []string
	rows, err := d.SQL.Query("SELECT name FROM duckdb_secrets() ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		rows.Scan(&n)
		names = append(names, n)
	}
	if strings.Join(names, ",") != "dg_new" {
		t.Fatalf("secrets after the pool's ROLLBACK: %q", names)
	}
	// Closing what Apart opened leaves the pool's database open.
	if err := d.SQL.Ping(); err != nil {
		t.Fatalf("the pool after Apart closed: %v", err)
	}
}

// Only DuckDB has connections apart from its pool.
func TestApartOnlyDuckDB(t *testing.T) {
	d, err := Open(context.Background(), Config{Name: "lite", Engine: SQLite, Database: ":memory:"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Apart(); err == nil {
		t.Fatal("SQLite opened a connection apart")
	}
}

// CreateFile refuses what the open refuses: the driver would cut the
// path at its '?' or '#' and make another file.
func TestDuckDBCreateFileRefusesHash(t *testing.T) {
	duckhome.Isolate(t)
	dir := t.TempDir()
	chars := []string{"?", "#"}
	if runtime.GOOS == "windows" {
		chars = []string{"#"} // Windows itself refuses a '?' in a file name.
	}
	for _, c := range chars {
		path := filepath.Join(dir, "a"+c+"b.duckdb")
		if err := CreateFile(context.Background(), DuckDB, path); err == nil || !strings.Contains(err.Error(), "contains '"+c+"'") {
			t.Errorf("CreateFile of a path with '%s': %v", c, err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("files made: %v", entries)
	}
}

func TestInstallExtensionsRefusesOddNames(t *testing.T) {
	duckhome.Isolate(t)
	d, err := OpenScratchDuckDB(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, name := range []string{"", "httpfs; DROP TABLE t", "HTTPFS", "../x"} {
		if err := InstallExtensions(context.Background(), d, []string{name}); err == nil {
			t.Errorf("InstallExtensions(%q) ran", name)
		}
	}
}

func TestExtensionSize(t *testing.T) {
	for name, want := range map[string]string{"httpfs": "25 MB", "aws": "72 MB", "azure": "26 MB", "spatial": ""} {
		if got := ExtensionSize(name); got != want {
			t.Errorf("ExtensionSize(%q) = %q, want %q", name, got, want)
		}
	}
}

// The error texts are DuckDB v2.0.1's, as it said them to a scratch run.
func TestDescribeErrorCloudHints(t *testing.T) {
	for _, c := range []struct {
		name string
		err  *duckdb.Error
		hint string
	}{
		{"blocked", &duckdb.Error{Type: duckdb.ErrorTypePermission, Msg: "Permission Error: File system HTTPFileSystem has been disabled by configuration"},
			"Cloud access is off for this DuckDB connection."},
		{"blocked with a caret", &duckdb.Error{Type: duckdb.ErrorTypePermission, Msg: "Permission Error: File system HTTPFileSystem has been disabled by configuration\n\nLINE 1: SELECT * FROM read_csv('http://127.0.0.1:1/x.csv')\n                      ^^^^"},
			"Cloud access is off for this DuckDB connection."},
		{"missing extension", &duckdb.Error{Type: duckdb.ErrorTypeAutoLoad, Msg: "Extension Autoloading Error: An error occurred while trying to automatically install the required extension 'azure:\nExtension \"/h/.duckdb/extensions/v2.0.1/linux_amd64/azure.duckdb_extension\" not found.\nExtension \"azure\" is an existing extension.\n\nInstall it first using \"INSTALL azure\"."},
			"It isn't built into DGopher, which downloads it only after asking."},
		{"403", &duckdb.Error{Type: duckdb.ErrorTypeHTTP, Msg: "HTTP Error: HTTP GET error reading 's3://b/x.parquet' (HTTP 403 Forbidden)\n\nInvalidAccessKeyId: The Access Key Id you provided does not exist in our records.\n\nAuthentication Failure - this is usually caused by invalid or missing credentials.\n* Credentials are provided, but they did not work.\n* See https://duckdb.org/docs/stable/extensions/httpfs/s3api.html"},
			"Access denied: the storage credential that signs this URL can't read it."},
		{"unresolved", &duckdb.Error{Type: duckdb.ErrorTypeIO, Msg: "IO Error: Could not resolve hostname error for HTTP HEAD to 'https://example.invalid/x.csv'"},
			"Can't reach example.invalid: offline, or a proxy is needed."},
		{"refused", &duckdb.Error{Type: duckdb.ErrorTypeIO, Msg: "IO Error: Could not connect to server error for HTTP HEAD to 'http://127.0.0.1:1/b/x.parquet'"},
			"Can't reach 127.0.0.1:1: offline, or a proxy is needed."},
		{"download failed", &duckdb.Error{Type: duckdb.ErrorTypeIO, Msg: `IO Error: Failed to download extension "httpfs" at URL "http://extensions.duckdb.org/v2.0.1/linux_amd64/httpfs.duckdb_extension.gz"`},
			"Can't reach extensions.duckdb.org: offline, or a proxy is needed."},
		{"azure sign-in", &duckdb.Error{Type: duckdb.ErrorTypeIO, Msg: "IO Error: AzureStorageFileSystem could not open file: 'az://c/x.parquet', unknown error occurred, this could mean the credentials used were wrong. Original error message: 'Failed to get token from ChainedTokenCredential.'"},
			"Azure sign-in failed: run `az login`, or check the credential's sign-in."},
		{"404 gets none", &duckdb.Error{Type: duckdb.ErrorTypeHTTP, Msg: "HTTP Error: HTTP HEAD error on 'https://www.google.com/nonexistent-zzz.csv' (HTTP 404 Not Found)"}, ""},
		{"local file gets none", &duckdb.Error{Type: duckdb.ErrorTypeIO, Msg: `IO Error: No files found that match the pattern "/tmp/x.csv"`}, ""},
	} {
		if got := DescribeError(c.err).Hint; got != c.hint {
			t.Errorf("%s: hint %q, want %q", c.name, got, c.hint)
		}
	}
}

// A missing extension is named in the title, DuckDB's long text kept as
// the detail, as its first line names a path in the user's home.
func TestDescribeErrorNamesMissingExtension(t *testing.T) {
	msg := "Extension Autoloading Error: An error occurred while trying to automatically install the required extension 'httpfs:\nExtension \"/h/.duckdb/extensions/v2.0.1/linux_amd64/httpfs.duckdb_extension\" not found.\n\nInstall it first using \"INSTALL httpfs\"."
	info := DescribeError(&duckdb.Error{Type: duckdb.ErrorTypeAutoLoad, Msg: msg})
	if info.Message != "This query needs DuckDB's httpfs extension" || info.Detail != msg {
		t.Errorf("message %q, detail %q", info.Message, info.Detail)
	}
}

// The hints of errors DuckDB gives as it runs: the block, and a server
// it cannot reach.
func TestDescribeErrorCloudHintsFromDuckDB(t *testing.T) {
	duckhome.Isolate(t, "httpfs")
	blocked := openDuckConfig(t, Config{})
	err := duckQueryErr(blocked.SQL, "SELECT * FROM 'https://example.invalid/x.csv'")
	if got := DescribeError(err).Hint; got != "Cloud access is off for this DuckDB connection." {
		t.Errorf("blocked: hint %q of %v", got, err)
	}
	open := openDuckConfig(t, Config{Cloud: &CloudAccess{Allowed: true}})
	err = duckQueryErr(open.SQL, "SELECT * FROM read_csv('http://127.0.0.1:1/x.csv')")
	if got := DescribeError(err).Hint; got != "Can't reach 127.0.0.1:1: offline, or a proxy is needed." {
		t.Errorf("refused: hint %q of %v", got, err)
	}
}

func TestCloudSecretReadsBucket(t *testing.T) {
	s := s3server.Start(t)
	duckhome.Isolate(t, "httpfs")
	s.Bucket(t, "lake")
	local := openDuckConfig(t, Config{})
	mustExec(t, local, "COPY (SELECT range AS id FROM range(42)) TO "+Literal(DuckDB, s.Path(t, "lake", "2026/a.parquet")))

	d := openDuckConfig(t, Config{Cloud: &CloudAccess{Allowed: true, Secrets: []string{s.SecretSQL("dg_lake")}}})
	var n int
	if err := d.SQL.QueryRow("SELECT count(*) FROM 's3://lake/2026/a.parquet'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 42 {
		t.Fatalf("rows = %d, want 42", n)
	}

	wrong := openDuckConfig(t, Config{Cloud: &CloudAccess{Allowed: true, Secrets: []string{strings.Replace(s.SecretSQL("dg_lake"), s3server.Secret, "wrong", 1)}}})
	err := duckQueryErr(wrong.SQL, "SELECT count(*) FROM 's3://lake/2026/a.parquet'")
	if got := DescribeError(err).Hint; got != "Access denied: the storage credential that signs this URL can't read it." {
		t.Errorf("wrong secret: hint %q of %v", got, err)
	}
}
