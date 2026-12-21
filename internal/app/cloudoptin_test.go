package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/settings"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/s3server"
	"dgopher/internal/ui/query"

	"github.com/egoist/mygo/ui"
)

const bucketTitle = "Write to a production bucket?"

// bucketEditor is an editor on Files with the local S3 server's lake
// bucket signed by a credential of env, and text.
func bucketEditor(t *testing.T, env db.Environment, text string) (*App, *ui.Tester, *s3server.Server, *connection.Conn, *query.Tab) {
	t.Helper()
	s := s3server.Start(t)
	s.Bucket(t, "lake")
	duckhome.Isolate(t, "httpfs")
	a := newTestAppOn(t, storetest.MemorySecrets())
	cred := localCredential(s)
	cred.Env = env
	addCredential(t, a, cred)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn, q := filesEditor(t, a, tt, text)
	return a, tt, s, cn, q
}

const copyToLake = "COPY (SELECT 42 AS answer) TO 's3://lake/out/answer.csv'"

func written(s *s3server.Server) bool {
	_, err := os.Stat(filepath.Join(s.Root, "lake", "out", "answer.csv"))
	return err == nil
}

// A COPY into a production credential's bucket asks as production does,
// for the credential's name typed, on a development connection too.
// Cancel writes nothing; the name typed writes the object.
func TestCopyToProductionBucketAsksTypedName(t *testing.T) {
	a, tt, s, cn, q := bucketEditor(t, db.Production, copyToLake)
	startRun(t, tt, q)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText(bucketTitle) })
	for _, want := range []string{"Local S3 · Production", "Local S3"} {
		if !tt.HasText(want) {
			t.Errorf("no %q in %q", want, tt.Texts())
		}
	}
	if !tt.HasText("COPY writes to s3://lake/out/answer.csv, signed by Local S3 (Production)") {
		t.Errorf("no reason: %q", tt.Texts())
	}
	if cf := a.confirm.Peek(); cf == nil || !cf.TypeName || cf.TypeWhat != "Local S3" {
		t.Fatalf("the question: %+v", cf)
	}
	testutil.Snapshot(t, tt, "prod-bucket-confirm")
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if q.Running || runs(t, a, cn, copyToLake) != 0 || written(s) {
		t.Fatal("Cancel wrote")
	}

	startRun(t, tt, q)
	testutil.WaitFor(t, tt, "the question again", func() bool { return tt.HasText(bucketTitle) })
	// The connection's name is not the one asked for.
	tt.Type(cn.Config.Name)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !tt.HasText(bucketTitle) || runs(t, a, cn, copyToLake) != 0 {
		t.Fatal("the connection's name ran it")
	}
	a.confirm.Peek().Typed.Set("")
	tt.Frame()
	tt.Type("Local S3")
	tt.Frame()
	testutil.Snapshot(t, tt, "prod-bucket-confirm-typed")
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the write", func() bool { return runs(t, a, cn, copyToLake) == 1 && !q.Running })
	if !written(s) {
		t.Fatal("the object was not written")
	}
}

// A development credential's bucket is written without asking.
func TestCopyToDevBucketRunsUnasked(t *testing.T) {
	a, tt, s, cn, q := bucketEditor(t, db.Development, copyToLake)
	startRun(t, tt, q)
	testutil.WaitFor(t, tt, "the write", func() bool { return runs(t, a, cn, copyToLake) == 1 && !q.Running })
	if a.confirm.Peek() != nil || !written(s) {
		t.Fatalf("asked %+v, written %v", a.confirm.Peek(), written(s))
	}
}

// blockedQuery reads a URL nothing listens on: refused before any
// request without cloud access, a connection error with it.
const blockedQuery = "SELECT * FROM read_csv('http://127.0.0.1:1/x.csv')"

// blockedFileEditor is an editor on a DuckDB file without cloud access,
// whose project has a storage credential.
func blockedFileEditor(t *testing.T) (*App, *ui.Tester, *connection.Conn, *query.Tab) {
	t.Helper()
	duckhome.Isolate(t, "httpfs")
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeKeys)
	cn := duckFileConn(t, a)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	return a, tt, cn, newAppEditor(t, a, tt, cn, blockedQuery)
}

const blockedTitle = "Cloud access is off for shared.duckdb"

func runBlocked(t *testing.T, tt *ui.Tester, q *query.Tab) {
	t.Helper()
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the error", func() bool { return !q.Running && tt.HasText(blockedTitle) })
}

// A DuckDB file's read refused for want of cloud access says so, and
// offers to allow it.
func TestBlockedFileShowsAllowButton(t *testing.T) {
	_, tt, _, q := blockedFileEditor(t)
	runBlocked(t, tt, q)
	if !tt.HasText("This query tried to read from the web. Cloud reads are off for DuckDB files until you allow them, so a shared file's views can't read your private buckets.") {
		t.Errorf("no reason: %q", tt.Texts())
	}
	if !tt.HasText("Allow Cloud Access…") {
		t.Fatalf("no button: %q", tt.Texts())
	}
	if !testutil.HasTextContaining(tt, "has been disabled by configuration") {
		t.Errorf("DuckDB's own text is not in the detail: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "cloud-blocked-card")
}

// An in-memory DuckDB, which always has cloud access, offers nothing,
// even refused by a SET of its own.
func TestBlockedInMemoryOffersNothing(t *testing.T) {
	duckhome.Isolate(t, "httpfs")
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	_, q := filesEditor(t, a, tt, "SET disabled_filesystems='HTTPFileSystem';\n"+blockedQuery)
	runAt(t, tt, q, "SET", query.RunScript)
	testutil.WaitFor(t, tt, "the error", func() bool {
		return !q.Running && testutil.HasTextContaining(tt, "has been disabled by configuration")
	})
	if tt.HasText("Allow Cloud Access…") || testutil.HasTextContaining(tt, "This query tried to read from") {
		t.Fatalf("offered cloud access: %q", tt.Texts())
	}
}

// Allow keeps the file's path in the user's settings, not the project,
// and reconnects: the same query is then not refused.
func TestAllowReconnectsWithAccess(t *testing.T) {
	a, tt, cn, q := blockedFileEditor(t)
	projectFile := filepath.Join(a.projects[0].Dir, project.File)
	before, err := os.ReadFile(projectFile)
	if err != nil {
		t.Fatal(err)
	}
	runBlocked(t, tt, q)
	if err := tt.Click("Allow Cloud Access…"); err != nil {
		t.Fatal(err)
	}
	const title = "Allow cloud access for shared.duckdb?"
	testutil.WaitFor(t, tt, "the dialog", func() bool { return tt.HasText(title) })
	abs, _ := filepath.Abs(cn.Config.Database)
	for _, want := range []string{
		abs,
		"Its views and your queries will read https://, s3://, gs:// and az:// URLs, signed by Lake and your AWS chain, if set up.",
		"Kept in your own settings for this file only, never in the project. Turn it off from the connection's menu.",
		"Allow and Reconnect",
	} {
		if !tt.HasText(want) {
			t.Errorf("no %q in %q", want, tt.Texts())
		}
	}
	if !tt.Focused("Cancel") {
		t.Error("Cancel does not have the focus")
	}
	testutil.Snapshot(t, tt, "cloud-optin-dialog")
	// Enter is Cancel's: nothing is allowed.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if tt.HasText(title) || a.settings.CloudAccessAllowed(cn.Config.Database) {
		t.Fatal("Enter allowed cloud access")
	}
	if err := tt.Click("Allow Cloud Access…"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the dialog again", func() bool { return tt.HasText(title) })
	pool := cn.DB()
	if err := tt.Click("Allow and Reconnect"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the reconnect", func() bool {
		return cn.Status == connection.StatusConnected && cn.DB() != nil && cn.DB() != pool
	})
	if !a.settings.CloudAccessAllowed(cn.Config.Database) {
		t.Fatal("the settings do not hold the file")
	}
	var saved settings.Settings
	if err := a.st.LoadJSON("settings.json", &saved); err != nil || !slices.Equal(saved.CloudAccessFiles, []string{abs}) {
		t.Fatalf("the saved settings hold %q, %v", saved.CloudAccessFiles, err)
	}
	if after, err := os.ReadFile(projectFile); err != nil || string(after) != string(before) {
		t.Fatalf("the project file changed: %v", err)
	}
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool {
		return !q.Running && q.Conn.Status == connection.StatusConnected && runs(t, a, cn, blockedQuery) == 2
	})
	tt.Frame()
	if tt.HasText(blockedTitle) || testutil.HasTextContaining(tt, "has been disabled by configuration") {
		t.Fatalf("still refused: %q", tt.Texts())
	}
}

// slowToStop starts work on cn that ends a while after it is stopped,
// holding cn's pool open past a disconnect.
func slowToStop(a *App, cn *connection.Conn) {
	ctx, cancel := context.WithCancel(context.Background())
	finish := a.StartJob(cn, "Slow: stopping it loses nothing.", cancel)
	go func() {
		<-ctx.Done()
		time.Sleep(300 * time.Millisecond)
		finish()
	}()
}

// Allowed while work on one of two connections to the file is slow to
// stop, the connection reconnects only once every old pool closed:
// DuckDB hands a file still open back as it is, with its reads still
// refused. The other, deleted meanwhile, does not connect again.
func TestAllowWaitsForOldPoolsToClose(t *testing.T) {
	duckhome.Isolate(t, "httpfs")
	a := newTestAppOn(t, storetest.MemorySecrets())
	cn := duckFileConn(t, a)
	other := addConn(a, db.Config{ID: "other", Name: "other", Engine: db.DuckDB, Database: cn.Config.Database, Env: db.Development})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	connectNow(t, a, tt, other)
	slowToStop(a, other)
	pool := cn.DB()
	a.setCloudAccess(cn, true)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Reconnect") })
	if err := tt.Click("Reconnect"); err != nil {
		t.Fatal(err)
	}
	a.closeConnection(other)
	testutil.WaitFor(t, tt, "the reconnect", func() bool {
		return cn.Status == connection.StatusConnected && cn.DB() != nil && cn.DB() != pool
	})
	if _, err := cn.DB().SQL.Exec(blockedQuery); err == nil || strings.Contains(err.Error(), "disabled by configuration") {
		t.Errorf("with access: %v", err)
	}
	if other.Status != connection.StatusIdle || other.Store != nil {
		t.Errorf("the deleted connection connected again: %v", other.Status)
	}
}

// A DuckDB file turned read-only and saved with Connect, while work on
// it is slow to stop, connects once its old pool closed: DuckDB refuses
// to open again, read-only, a file still open to write.
func TestApplyReadOnlyWaitsForOldPool(t *testing.T) {
	duckhome.Isolate(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	cn := duckFileConn(t, a)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	slowToStop(a, cn)
	pool := cn.DB()
	a.openConnForm(cn)
	tt.Frame()
	f := a.dialogSlots.connForm.Peek()
	f.cfg.ReadOnly = true
	f.saveConnForm(a, true)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Apply the changes to shared?") })
	if err := tt.Click("Apply"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the connect", func() bool {
		return cn.Status == connection.StatusFailed || cn.Status == connection.StatusConnected && cn.DB() != pool
	})
	if cn.Status != connection.StatusConnected {
		t.Fatalf("not connected: %s", cn.Err)
	}
	if _, err := cn.DB().SQL.Exec("CREATE TABLE t (a INT)"); err == nil {
		t.Fatal("wrote to the read-only file")
	}
}

// The menu of a DuckDB file with cloud access has it checked; choosing it
// takes the access back and reconnects, so reads are refused again.
func TestTurnOffFromMenu(t *testing.T) {
	duckhome.Isolate(t, "httpfs")
	a := newTestAppOn(t, storetest.MemorySecrets())
	cn := duckFileConn(t, a)
	a.settings.AllowCloudAccess(cn.Config.Database)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	pool := cn.DB()
	if _, err := cn.DB().SQL.Exec(blockedQuery); err == nil || strings.Contains(err.Error(), "disabled by configuration") {
		t.Fatalf("with access: %v", err)
	}
	if err := tt.RightClick("shared"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	item, ok := tt.AccessByRole(ui.RoleMenuItemCheckBox, "Cloud Access")
	if !ok || !item.Checked {
		t.Fatalf("no checked Cloud Access: %+v %v; %q", item, ok, tt.Texts())
	}
	testutil.Snapshot(t, tt, "cloud-access-menu")
	if err := chooseMenuItem(tt, "Cloud Access"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the reconnect", func() bool {
		return cn.Status == connection.StatusConnected && cn.DB() != nil && cn.DB() != pool
	})
	if a.settings.CloudAccessAllowed(cn.Config.Database) {
		t.Fatal("the settings still hold the file")
	}
	if _, err := cn.DB().SQL.Exec(blockedQuery); err == nil || !strings.Contains(err.Error(), "disabled by configuration") {
		t.Fatalf("without access: %v", err)
	}
	// Turned on from the menu, it asks first.
	if err := tt.RightClick("shared"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if item, ok := tt.AccessByRole(ui.RoleMenuItemCheckBox, "Cloud Access"); !ok || item.Checked {
		t.Fatalf("Cloud Access: %+v %v", item, ok)
	}
	if err := chooseMenuItem(tt, "Cloud Access"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the dialog", func() bool { return tt.HasText("Allow cloud access for shared.duckdb?") })
}

// A DuckDB file with cloud access shows a cloud on its row; other
// connections show none, and their menus no Cloud Access.
func TestCloudMarkOnRow(t *testing.T) {
	duckhome.Isolate(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	cn := duckFileConn(t, a)
	filesConn(a)
	addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: filepath.Join(t.TempDir(), "x.sqlite")})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	if tt.HasText(cloudMarkLabel) {
		t.Fatal("a cloud mark without access")
	}
	a.settings.AllowCloudAccess(cn.Config.Database)
	a.notifySettingsChanged()
	tt.Frame()
	if !tt.HasText(cloudMarkLabel) {
		t.Fatalf("no cloud mark: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "cloud-mark-row")
	if marks := countText(tt, cloudMarkLabel); marks != 1 {
		t.Fatalf("%d cloud marks, want the file's alone", marks)
	}
	for _, name := range []string{"Files (DuckDB)", "lite"} {
		if err := tt.RightClick(name); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if _, ok := tt.AccessByRole(ui.RoleMenuItemCheckBox, "Cloud Access"); ok || tt.HasText("Cloud Access") {
			t.Errorf("%s's menu has Cloud Access", name)
		}
		tt.CloseMenu()
		tt.Frame()
	}
}

// Turning cloud access off reconnects every connection to the same file,
// however its path is written, not only the one whose menu was used.
func TestTurnOffAppliesToSameFile(t *testing.T) {
	duckhome.Isolate(t, "httpfs")
	a := newTestAppOn(t, storetest.MemorySecrets())
	first := duckFileConn(t, a)
	// Both read only, as DuckDB opens a file for writing once.
	first.Config.ReadOnly = true
	dir, name := filepath.Split(first.Config.Database)
	second := addConn(a, db.Config{ID: "again", Name: "again", Engine: db.DuckDB, Database: dir + "." + string(filepath.Separator) + name,
		ReadOnly: true, Env: db.Development})
	other := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	a.settings.AllowCloudAccess(first.Config.Database)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	for _, cn := range []*connection.Conn{first, second, other} {
		connectNow(t, a, tt, cn)
	}
	pools := map[*connection.Conn]*db.DB{first: first.DB(), second: second.DB(), other: other.DB()}
	a.setCloudAccess(first, false)
	confirmIfAsked(a)
	testutil.WaitFor(t, tt, "both reconnected", func() bool {
		for _, cn := range []*connection.Conn{first, second} {
			if cn.Status != connection.StatusConnected || cn.DB() == nil || cn.DB() == pools[cn] {
				return false
			}
		}
		return true
	})
	for _, cn := range []*connection.Conn{first, second} {
		if _, err := cn.DB().SQL.Exec(blockedQuery); err == nil || !strings.Contains(err.Error(), "disabled by configuration") {
			t.Fatalf("%s without access: %v", cn.Config.Name, err)
		}
	}
	if other.DB() != pools[other] {
		t.Fatal("another connection reconnected")
	}
}
