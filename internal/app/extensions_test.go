package app

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/cloudstorage"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/s3server"
	"dgopher/internal/ui/query"

	"github.com/egoist/mygo/ui"
)

// fakeInstalls stands for the extensions' download in a test: each call
// is kept, and fails with the next of errs, then succeeds, installing
// nothing.
type fakeInstalls struct {
	mu    sync.Mutex
	calls [][]string
	errs  []error
}

func fakeInstall(t *testing.T, errs ...error) *fakeInstalls {
	t.Helper()
	f := &fakeInstalls{errs: errs}
	old := installExtensions
	installExtensions = func(_ context.Context, _ *sql.DB, names []string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, slices.Clone(names))
		if len(f.errs) == 0 {
			return nil
		}
		err := f.errs[0]
		f.errs = f.errs[1:]
		return err
	}
	t.Cleanup(func() { installExtensions = old })
	return f
}

// installed is every extension asked for, in order.
func (f *fakeInstalls) installed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Concat(f.calls...)
}

func (f *fakeInstalls) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

const extensionTitle = "Download DuckDB extensions?"

// s3Query reads a bucket, which needs httpfs: with no extension in the
// test's DuckDB home, DuckDB says it must be installed first.
const s3Query = "SELECT count(*) FROM 's3://lake/a.parquet'"

// filesEditor is an editor on a connected Files connection, with text.
func filesEditor(t *testing.T, a *App, tt *ui.Tester, text string) (*connection.Conn, *query.Tab) {
	t.Helper()
	cn := filesConn(a)
	connectNow(t, a, tt, cn)
	return cn, newAppEditor(t, a, tt, cn, text)
}

func countText(tt *ui.Tester, s string) int {
	n := 0
	for _, x := range tt.Texts() {
		if x == s {
			n++
		}
	}
	return n
}

// runs counts the audit's entries of a statement run on cn.
func runs(t *testing.T, a *App, cn *connection.Conn, stmt string) int {
	t.Helper()
	events, err := a.projects[0].Audit.Read(0, true)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		if e.Kind == audit.KindStatement && e.ConnectionID == cn.Config.ID && e.Statement == stmt {
			n++
		}
	}
	return n
}

// Cancel downloads nothing: the error stays, with its hint and a button
// that asks again.
func TestCancelLeavesErrorWithDownloadButton(t *testing.T) {
	duckhome.Isolate(t)
	installs := fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	_, q := filesEditor(t, a, tt, s3Query)
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText(extensionTitle) })
	if !tt.HasText("Download and Run") {
		t.Fatalf("no Download and Run: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "extensions-question")
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	const button = "Download httpfs (25 MB)…"
	testutil.WaitFor(t, tt, "the error's button", func() bool { return !tt.HasText(extensionTitle) && tt.HasText(button) })
	if !tt.HasText("This query needs DuckDB's httpfs extension") || !testutil.HasTextContaining(tt, "downloads it only after asking") {
		t.Errorf("the error shows no hint: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "extensions-cancelled")
	if n := installs.count(); n != 0 {
		t.Fatalf("Cancel downloaded %d times", n)
	}
	if err := tt.Click(button); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the question again", func() bool { return tt.HasText(extensionTitle) })
}

// Several missing extensions are asked in one dialog, which lists each
// with what it is for and its size, and their total; Ctrl+Enter
// downloads them all at once, then does what asked.
func TestOneDialogForSeveralExtensions(t *testing.T) {
	duckhome.Isolate(t)
	installs := fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn := filesConn(a)
	connectNow(t, a, tt, cn)
	ran := 0
	a.askExtensions(cn, []string{"httpfs", "aws"}, "Test", func() { ran++ })
	tt.Frame()
	tt.Frame()
	// One question lists both, and one asked while it is open adds none.
	a.askExtensions(cn, []string{"azure"}, "List", func() {})
	tt.Frame()
	if n := countText(tt, "Testing the credential needs 2 DuckDB extensions that aren't built into DGopher."); n != 1 || tt.HasText("azure") {
		t.Fatalf("%d dialogs: %q", n, tt.Texts())
	}
	for _, want := range []string{"httpfs", "aws", "reads s3://, gs:// and https://", "signs in through the AWS chain", "25 MB", "72 MB", "Download and Test"} {
		if !tt.HasText(want) {
			t.Errorf("no %q in %q", want, tt.Texts())
		}
	}
	for _, want := range []string{"97 MB", "extensions.duckdb.org", "signatures"} {
		if !testutil.HasTextContaining(tt, want) {
			t.Errorf("the note lacks %q: %q", want, tt.Texts())
		}
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the download and what followed", func() bool { return ran == 1 && !tt.HasText(extensionTitle) })
	if !slices.Equal(installs.installed(), []string{"httpfs", "aws"}) {
		t.Fatalf("installs %q", installs.calls)
	}
}

// A failed download shows why, with Retry; a retry that works does what
// was asked.
func TestDownloadFailureOffersRetry(t *testing.T) {
	duckhome.Isolate(t)
	installs := fakeInstall(t, errors.New(`INSTALL httpfs: IO Error: Failed to download extension "httpfs" at URL "http://extensions.duckdb.org/v2.0.1/linux_amd64/httpfs.duckdb_extension.gz"`))
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn := filesConn(a)
	connectNow(t, a, tt, cn)
	ran := 0
	a.askExtensions(cn, []string{"httpfs"}, "Run", func() { ran++ })
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Download and Run") })
	if err := tt.Click("Download and Run"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the failure", func() bool { return tt.HasText("Couldn't download httpfs") })
	for _, want := range []string{"Copy", "Cancel", "Retry"} {
		if !tt.HasText(want) {
			t.Errorf("no %s: %q", want, tt.Texts())
		}
	}
	testutil.Snapshot(t, tt, "extensions-failed")
	if ran != 0 {
		t.Fatal("ran after a failed download")
	}
	if err := tt.Click("Retry"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the retry", func() bool { return ran == 1 && !tt.HasText("Couldn't download httpfs") })
	if n := installs.count(); n != 2 {
		t.Fatalf("%d downloads", n)
	}
}

// While the download lasts, the dialog says so; Stop ends it, and what
// asked does not follow.
func TestStopEndsDownload(t *testing.T) {
	duckhome.Isolate(t)
	stopped := make(chan error, 1)
	old := installExtensions
	installExtensions = func(ctx context.Context, _ *sql.DB, _ []string) error {
		<-ctx.Done()
		stopped <- ctx.Err()
		return ctx.Err()
	}
	t.Cleanup(func() { installExtensions = old })
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn := filesConn(a)
	connectNow(t, a, tt, cn)
	ran := 0
	a.askExtensions(cn, []string{"httpfs", "aws"}, "Run", func() { ran++ })
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Download and Run") })
	if err := tt.Click("Download and Run"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the download", func() bool {
		return tt.HasText("Downloading DuckDB extensions") && tt.HasText("Downloading httpfs (25 MB)")
	})
	testutil.Snapshot(t, tt, "extensions-downloading")
	if err := tt.Click("Stop"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the dialog to close", func() bool { return !tt.HasText("Downloading DuckDB extensions") })
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Fatalf("the download ended with %v", err)
	}
	for range 3 {
		tt.Frame()
	}
	if ran != 0 || tt.HasText("Couldn't download httpfs") {
		t.Fatalf("after Stop: ran %d, %q", ran, tt.Texts())
	}
}

// A download for a connection that fails to connect ends on the
// connect's error, with Retry, not on a spinner that never stops.
func TestDownloadConnectFailureShowsError(t *testing.T) {
	duckhome.Isolate(t)
	installs := fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn := addConn(a, db.Config{ID: "gone", Name: "gone", Engine: db.DuckDB, Database: filepath.Join(t.TempDir(), "gone.duckdb"), Env: db.Development})
	a.askExtensions(cn, []string{"httpfs"}, "Run", func() { t.Error("ran without a connection") })
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Download and Run") })
	if err := tt.Click("Download and Run"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the failure", func() bool { return tt.HasText("Couldn't download httpfs") })
	if !testutil.HasTextContaining(tt, "gone.duckdb") || !tt.HasText("Retry") || tt.HasText("Downloading DuckDB extensions") {
		t.Fatalf("the failure: %q", tt.Texts())
	}
	if installs.count() != 0 {
		t.Fatalf("%d downloads", installs.count())
	}
}

// A download that never ends stops after its timeout, with the failure
// card, so the dialog cannot wait forever.
func TestDownloadTimesOut(t *testing.T) {
	duckhome.Isolate(t)
	old, oldTimeout := installExtensions, extensionsTimeout
	installExtensions = func(ctx context.Context, _ *sql.DB, _ []string) error {
		<-ctx.Done()
		return ctx.Err()
	}
	extensionsTimeout = 50 * time.Millisecond
	t.Cleanup(func() { installExtensions, extensionsTimeout = old, oldTimeout })
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn := filesConn(a)
	connectNow(t, a, tt, cn)
	a.askExtensions(cn, []string{"httpfs"}, "Run", func() { t.Error("ran after the timeout") })
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Download and Run") })
	if err := tt.Click("Download and Run"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the failure", func() bool { return tt.HasText("Couldn't download httpfs") })
	if !testutil.HasTextContaining(tt, "took longer than") {
		t.Fatalf("the failure does not say why: %q", tt.Texts())
	}
}

// Credentials that cannot be loaded again after a download say so, and
// what asked for the download still follows.
func TestReloadFailureShown(t *testing.T) {
	duckhome.Isolate(t)
	fakeInstall(t) // ignores the timeout, which has passed when the reload starts
	oldTimeout := extensionsTimeout
	// Negative timeout expires synchronously on every OS, independent of
	// Windows' coarse system clock tick.
	extensionsTimeout = -time.Second
	t.Cleanup(func() { extensionsTimeout = oldTimeout })
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeKeys)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn := filesConn(a)
	connectNow(t, a, tt, cn)
	ran := 0
	a.askExtensions(cn, []string{"httpfs"}, "Run", func() { ran++ })
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Download and Run") })
	if err := tt.Click("Download and Run"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the alert", func() bool { return a.frontAlert() != nil })
	if rep := a.frontAlert().report; rep.Title != "Storage credentials could not be loaded" || !strings.Contains(rep.Detail, "Files (DuckDB): ") {
		t.Fatalf("the alert: %+v", rep)
	}
	if ran != 1 {
		t.Fatalf("ran %d times", ran)
	}
}

// A run asks once: run again after the download, the same error shows
// without a question. The next run of the user's asks again.
func TestAskedOncePerRun(t *testing.T) {
	duckhome.Isolate(t)
	installs := fakeInstall(t) // succeeds, installing nothing
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn, q := filesEditor(t, a, tt, s3Query)
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Download and Run") })
	if err := tt.Click("Download and Run"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the run again", func() bool { return runs(t, a, cn, s3Query) == 2 && !q.Running })
	for range 5 {
		tt.Frame()
	}
	if tt.HasText(extensionTitle) || installs.count() != 1 {
		t.Fatalf("asked again: %d downloads, %q", installs.count(), tt.Texts())
	}
	if !tt.HasText("Download httpfs (25 MB)…") {
		t.Errorf("the error shows no button: %q", tt.Texts())
	}
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the next run's question", func() bool { return tt.HasText(extensionTitle) })
}

// Run again after the download, a script starts at the statement that
// failed: those before it ran already, and would write twice or fail.
func TestDownloadRerunsFromFailedStatement(t *testing.T) {
	duckhome.Isolate(t)
	installs := fakeInstall(t) // succeeds, installing nothing
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	const create = "CREATE TABLE t AS SELECT 1 AS one"
	const read = "SELECT * FROM 's3://lake/a.parquet'"
	cn, q := filesEditor(t, a, tt, create+";\n"+read+";\n")
	runAt(t, tt, q, "CREATE", query.RunScript)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Download and Run") })
	if err := tt.Click("Download and Run"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the run again", func() bool { return runs(t, a, cn, read) == 2 && !q.Running })
	for range 3 {
		tt.Frame()
	}
	if n := runs(t, a, cn, create); n != 1 || testutil.HasTextContaining(tt, "already exists") {
		t.Fatalf("CREATE TABLE ran %d times: %q", n, tt.Texts())
	}
	if installs.count() != 1 {
		t.Fatalf("%d downloads", installs.count())
	}
	var n int
	if err := cn.DB().SQL.QueryRow("SELECT count(*) FROM t").Scan(&n); err != nil || n != 1 {
		t.Fatalf("t holds %d rows: %v", n, err)
	}
}

// A SQLite error is not taken for a missing extension.
func TestNoQuestionOffDuckDB(t *testing.T) {
	duckhome.Isolate(t)
	fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	connectNow(t, a, tt, cn)
	// SQLite's error quotes the name, which reads as DuckDB's would.
	q := newAppEditor(t, a, tt, cn, `SELECT * FROM "Install it first using ""INSTALL httpfs"""`)
	runAt(t, tt, q, "SELECT", query.RunStatement)
	for range 3 {
		tt.Frame()
	}
	if !testutil.HasTextContaining(tt, `no such table: Install it first using "INSTALL httpfs"`) {
		t.Fatalf("not the error the test is for: %q", tt.Texts())
	}
	if tt.HasText(extensionTitle) || testutil.HasTextContaining(tt, "Download httpfs") {
		t.Fatalf("asked on SQLite: %q", tt.Texts())
	}
}

// A typed query of a bucket, on Files with httpfs missing, asks for it;
// confirmed, DuckDB downloads it into the test's home, the credential
// skipped at connect loads, and the query runs again and reads the rows.
func TestTypedS3QueryAsksForHttpfsThenRuns(t *testing.T) {
	s := s3server.Start(t)
	s.Bucket(t, "lake")
	home := duckhome.Isolate(t)
	scratch, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scratch.Exec("COPY (SELECT range AS id FROM range(42)) TO " + db.Literal(db.DuckDB, s.Path(t, "lake", "a.parquet"))); err != nil {
		t.Fatal(err)
	}
	scratch.Close()
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, cloudstorage.Credential{ID: "local", Name: "Local S3", Kind: cloudstorage.S3Compatible, Scope: "s3://lake/", SignIn: cloudstorage.Keys,
		KeyID: s3server.KeyID, Secret: s3server.Secret, Region: s3server.Region, Endpoint: s.Endpoint, PathStyle: true, NoTLS: true})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	const typed = "SELECT * FROM 's3://lake/a.parquet'"
	_, q := filesEditor(t, a, tt, typed)
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Download and Run") })
	if err := tt.Click("Download and Run"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the rows", func() bool {
		if tt.HasText("Couldn't download httpfs") {
			t.Fatalf("the download failed: %q", tt.Texts())
		}
		return resultRows(tt, q, 42)
	})
	if _, err := os.Stat(filepath.Join(home, ".duckdb", "extensions")); err != nil {
		t.Errorf("not downloaded into the test's home: %v", err)
	}
}

// Extensions download one at a time, and the dialog says which one it is
// on and which are done.
func TestDownloadShowsEachStep(t *testing.T) {
	duckhome.Isolate(t)
	release := make(chan struct{})
	var mu sync.Mutex
	var calls [][]string
	old := installExtensions
	installExtensions = func(ctx context.Context, _ *sql.DB, names []string) error {
		mu.Lock()
		calls = append(calls, slices.Clone(names))
		mu.Unlock()
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	t.Cleanup(func() { installExtensions = old })
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn := filesConn(a)
	connectNow(t, a, tt, cn)
	ran := 0
	a.askExtensions(cn, []string{"httpfs", "aws"}, "Run", func() { ran++ })
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Download and Run") })
	if err := tt.Click("Download and Run"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the first step", func() bool { return tt.HasText("Downloading httpfs (25 MB)") })
	release <- struct{}{}
	testutil.WaitFor(t, tt, "the second step", func() bool { return tt.HasText("Downloading aws (72 MB) · httpfs done") })
	testutil.Snapshot(t, tt, "extensions-downloading-steps")
	release <- struct{}{}
	testutil.WaitFor(t, tt, "the end", func() bool { return ran == 1 && a.dialogSlots.extensions.Peek() == nil })
	mu.Lock()
	defer mu.Unlock()
	if !slices.EqualFunc(calls, [][]string{{"httpfs"}, {"aws"}}, slices.Equal) {
		t.Fatalf("installs %q", calls)
	}
}

// A panic inside downloadExtensions resets the dialog to extensionsFailed and
// cancels its timeout context.
func TestExtensionsPanicResetsDialog(t *testing.T) {
	duckhome.Isolate(t)
	ctxCh := make(chan context.Context, 1)
	old := installExtensions
	installExtensions = func(ctx context.Context, _ *sql.DB, _ []string) error {
		ctxCh <- ctx
		panic("boom-ext")
	}
	t.Cleanup(func() { installExtensions = old })

	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn := filesConn(a)
	connectNow(t, a, tt, cn)
	a.askExtensions(cn, []string{"httpfs"}, "Run", func() {})
	x := a.dialogSlots.extensions.Peek()
	a.downloadExtensions(x)

	testutil.WaitFor(t, tt, "failed stage", func() bool { return x.stage.Peek() == extensionsFailed && a.frontAlert() != nil })
	ctx := <-ctxCh
	if ctx.Err() == nil {
		t.Fatal("downloadExtensions did not cancel ctx on panic")
	}
}

// A panic inside bucket listing marks the listing done with an error and
// cancels its context.
func TestBucketListPanicResetsListing(t *testing.T) {
	ctxCh := make(chan context.Context, 1)
	old := listBucket
	listBucket = func(ctx context.Context, _ cloudstorage.Credential, _, _ string, _ *atomic.Int64) (bucketPage, error) {
		ctxCh <- ctx
		panic("boom-list")
	}
	t.Cleanup(func() { listBucket = old })

	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	p := a.projects[0]
	c := cloudstorage.Credential{ID: "lake", Name: "Lake", Kind: cloudstorage.S3, Scope: "s3://lake/", SignIn: cloudstorage.AWSChain}
	key := bucketKey{project: p.Dir, cred: c.ID, prefix: c.Scope}
	l := a.listing(p, c, key)

	testutil.WaitFor(t, tt, "listing done on panic", func() bool { return l.done && l.err != nil })
	ctx := <-ctxCh
	if ctx.Err() == nil {
		t.Fatal("listing did not cancel ctx on panic")
	}
}
