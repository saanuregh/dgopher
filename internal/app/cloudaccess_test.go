package app

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"dgopher/internal/audit"
	"dgopher/internal/cloudstorage"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/s3server"
)

// addCredential gives the app's project a storage credential, its secret
// in the keychain only.
func addCredential(t *testing.T, a *App, c cloudstorage.Credential) {
	t.Helper()
	p := a.projects[0]
	if err := a.saveStorageSecret(p, c); err != nil {
		t.Fatal(err)
	}
	c.Secret = ""
	p.StorageCredentials = append(p.StorageCredentials, c)
	a.bumpProjects()
}

// filesConn is the project's Files (DuckDB) connection, in memory.
func filesConn(a *App) *connection.Conn {
	return addConn(a, db.Config{ID: "files", Name: "Files (DuckDB)", Engine: db.DuckDB, Database: ":memory:", Env: db.Development})
}

// duckFileConn is a connection to a new DuckDB file of the test's.
func duckFileConn(t *testing.T, a *App) *connection.Conn {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shared.duckdb")
	d, err := sql.Open("duckdb", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Ping(); err != nil {
		t.Fatal(err)
	}
	d.Close()
	return addConn(a, db.Config{ID: "shared", Name: "shared", Engine: db.DuckDB, Database: path, Env: db.Development})
}

func queryStrings(t *testing.T, cn *connection.Conn, q string) []string {
	t.Helper()
	rows, err := cn.DB().SQL.Query(q)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	return got
}

var lakeKeys = cloudstorage.Credential{ID: "lake", Name: "Lake", Kind: cloudstorage.S3, Scope: "s3://lake/", SignIn: cloudstorage.Keys,
	Region: "eu-west-1", KeyID: "AKIA-LAKE", Secret: "lake-secret-value"}

// The Files connection loads the project's credentials, their secrets
// read from the keychain; one whose secret the keychain lacks is left out.
func TestFilesConnectionLoadsProjectSecrets(t *testing.T) {
	duckhome.Isolate(t, "httpfs")
	secrets := storetest.MemorySecrets()
	a := newTestAppOn(t, secrets)
	addCredential(t, a, lakeKeys)
	noSecret := lakeKeys
	noSecret.ID, noSecret.Name, noSecret.Scope, noSecret.Secret = "other", "Other", "s3://other/", ""
	addCredential(t, a, noSecret)
	if v, err := secrets.Get("storage/" + a.projects[0].Prefix + "lake/secret"); err != nil || v != lakeKeys.Secret {
		t.Fatalf("keychain holds %q, %v", v, err)
	}
	cn := filesConn(a)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	if got := queryStrings(t, cn, "SELECT name FROM duckdb_secrets() ORDER BY name"); !slices.Equal(got, []string{"dg_lake"}) {
		t.Fatalf("secrets %q, want dg_lake", got)
	}
	if got := queryStrings(t, cn, "SELECT secret_string FROM duckdb_secrets()"); len(got) != 1 || !strings.Contains(got[0], "AKIA-LAKE") {
		t.Fatalf("secret %q does not hold the key ID", got)
	}
	if cn.Config.Cloud != nil {
		t.Error("the connection keeps its cloud access in its settings")
	}
	lite := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: filepath.Join(t.TempDir(), "x.sqlite")})
	if g := a.cloudAccessFor(lite); g != nil {
		t.Errorf("SQLite gets cloud access %+v", g)
	}
}

// A DuckDB file reads no URL until the user allows it.
func TestDuckDBFileWithoutOptInBlocksURLs(t *testing.T) {
	// With httpfs at hand, as DuckDB would otherwise load it and fetch.
	duckhome.Isolate(t, "httpfs")
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeKeys)
	cn := duckFileConn(t, a)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	_, err := cn.DB().SQL.Exec("SELECT * FROM read_csv('https://example.invalid/x.csv')")
	if err == nil || !strings.Contains(err.Error(), "disabled by configuration") {
		t.Fatalf("https read: %v", err)
	}
	if hint := db.DescribeError(err).Hint; hint == "" {
		t.Errorf("no hint for %v", err)
	}
	if got := queryStrings(t, cn, "SELECT name FROM duckdb_secrets()"); len(got) != 0 {
		t.Errorf("secrets loaded without the opt-in: %q", got)
	}
}

// The opt-in is the user's, kept in their settings by the file's path:
// the project file does not change, and a reconnect takes it up.
func TestOptInKeptInUserSettingsNotProject(t *testing.T) {
	duckhome.Isolate(t, "httpfs")
	a := newTestAppOn(t, storetest.MemorySecrets())
	cn := duckFileConn(t, a)
	projectFile := filepath.Join(a.projects[0].Dir, project.File)
	before, err := os.ReadFile(projectFile)
	if err != nil {
		t.Fatal(err)
	}
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	// Nothing listens there: a read that may go out fails to connect.
	const unreachable = "SELECT * FROM read_csv('http://127.0.0.1:1/x.csv')"
	if _, err := cn.DB().SQL.Exec(unreachable); err == nil || !strings.Contains(err.Error(), "disabled by configuration") {
		t.Fatalf("before the opt-in: %v", err)
	}
	// The path as the user may have typed it: .. resolves.
	if a.settings.AllowCloudAccess(filepath.Join(filepath.Dir(cn.Config.Database), "..", filepath.Base(filepath.Dir(cn.Config.Database)), "shared.duckdb")) {
		a.SaveSettings()
	}
	a.disconnect(cn)
	connectNow(t, a, tt, cn)
	if _, err := cn.DB().SQL.Exec(unreachable); err == nil || strings.Contains(err.Error(), "disabled by configuration") {
		t.Fatalf("after the opt-in: %v", err)
	}
	if after, _ := os.ReadFile(projectFile); string(after) != string(before) {
		t.Errorf("%s changed:\n%s", project.File, after)
	}
	var saved struct {
		CloudAccessFiles []string `json:"cloudAccessFiles"`
	}
	if err := a.st.LoadJSON("settings.json", &saved); err != nil || !slices.Equal(saved.CloudAccessFiles, []string{cn.Config.Database}) {
		t.Errorf("settings keep %q, %v; want %q", saved.CloudAccessFiles, err, cn.Config.Database)
	}
	if !a.settings.RemoveCloudAccess(cn.Config.Database) || a.settings.CloudAccessAllowed(cn.Config.Database) {
		t.Error("the opt-in did not go")
	}
}

// The audit log names the credentials a connect loaded, never their
// secrets nor the statements that loaded them.
func TestAuditNamesCredentialsNotSecrets(t *testing.T) {
	duckhome.Isolate(t, "httpfs")
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeKeys)
	gcs := cloudstorage.Credential{ID: "gcs", Name: "Warehouse", Kind: cloudstorage.GCS, Scope: "gs://warehouse/", SignIn: cloudstorage.Keys, KeyID: "GOOG1", Secret: "gcs-hmac-secret"}
	addCredential(t, a, gcs)
	cn := filesConn(a)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	events, err := a.projects[0].Audit.Read(0, true)
	if err != nil {
		t.Fatal(err)
	}
	var connects []audit.Event
	for _, e := range events {
		if e.Kind == audit.KindConnect && e.ConnectionID == cn.Config.ID {
			connects = append(connects, e)
		}
	}
	if len(connects) != 1 || !strings.Contains(connects[0].Detail, "storage credentials loaded: Warehouse, Lake") &&
		!strings.Contains(connects[0].Detail, "storage credentials loaded: Lake, Warehouse") {
		t.Fatalf("connect events %+v", connects)
	}
	all, _ := json.Marshal(events)
	for _, leak := range []string{lakeKeys.Secret, gcs.Secret, "CREATE OR REPLACE SECRET", "dg_lake"} {
		if strings.Contains(string(all), leak) {
			t.Errorf("the audit log holds %q: %s", leak, all)
		}
	}
	if h, _ := a.projects[0].Local.History(10); len(h) != 0 {
		t.Errorf("history got %+v", h)
	}
}

// Through the Files connection, a query reads a bucket of a local S3
// server with the project's s3-compatible credential.
func TestFilesConnectionReadsBucketWithCredential(t *testing.T) {
	s := s3server.Start(t)
	duckhome.Isolate(t, "httpfs")
	s.Bucket(t, "lake")
	scratch, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scratch.Exec("COPY (SELECT range AS id FROM range(42)) TO " + db.Literal(db.DuckDB, s.Path(t, "lake", "2026/a.parquet"))); err != nil {
		t.Fatal(err)
	}
	scratch.Close()
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, cloudstorage.Credential{ID: "local", Name: "Local S3", Kind: cloudstorage.S3Compatible, Scope: "s3://lake/", SignIn: cloudstorage.Keys,
		KeyID: s3server.KeyID, Secret: s3server.Secret, Region: s3server.Region, Endpoint: s.Endpoint, PathStyle: true, NoTLS: true})
	cn := filesConn(a)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	var n int
	if err := cn.DB().SQL.QueryRow("SELECT count(*) FROM 's3://lake/2026/*.parquet'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 42 {
		t.Fatalf("rows = %d, want 42", n)
	}
}

// A grant is read by several goroutines at once, as the import dialog
// reads its file again on each change of its options: reading the
// secrets changes nothing of it (go test -race).
func TestCloudGrantReadConcurrently(t *testing.T) {
	t.Parallel()
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeKeys)
	g := a.cloudAccessFor(filesConn(a))
	sec := a.st.Secrets()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if access, names := g.access(sec); len(access.Secrets) != 1 || names["dg_lake"] != "Lake" {
				t.Errorf("secrets %d, names %v", len(access.Secrets), names)
			}
		})
	}
	wg.Wait()
}
