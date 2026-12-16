package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/db"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/s3server"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/query"

	"github.com/egoist/mygo/ui"
)

// fakeInstalled stands for DuckDB's list of installed extensions.
type fakeInstalled struct {
	mu    sync.Mutex
	names map[string]bool
	calls atomic.Int32
}

func installedAre(t *testing.T, names ...string) *fakeInstalled {
	t.Helper()
	f := &fakeInstalled{}
	f.set(names...)
	old := installedExtensions
	installedExtensions = func(context.Context) (map[string]bool, error) {
		f.calls.Add(1)
		f.mu.Lock()
		defer f.mu.Unlock()
		out := map[string]bool{}
		for n := range f.names {
			out[n] = true
		}
		return out, nil
	}
	t.Cleanup(func() { installedExtensions = old })
	return f
}

func (f *fakeInstalled) set(names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = map[string]bool{}
	for _, n := range names {
		f.names[n] = true
	}
}

// fakeLister stands for a bucket's listing: list answers each prefix,
// followed by the glob a filter's listing matches names with.
func fakeLister(t *testing.T, list func(ctx context.Context, prefix string, seen *atomic.Int64) (bucketPage, error)) {
	t.Helper()
	old := listBucket
	listBucket = func(ctx context.Context, _ cloudstorage.Credential, prefix, match string, seen *atomic.Int64) (bucketPage, error) {
		return list(ctx, prefix+match, seen)
	}
	t.Cleanup(func() { listBucket = old })
}

func lakeCredential() cloudstorage.Credential {
	return cloudstorage.Credential{ID: "lake", Name: "lake", Kind: cloudstorage.S3, Scope: "s3://lake/", SignIn: cloudstorage.AWSChain, Env: db.Production}
}

// filesRowOf is the row of n in the pane of the projects' files, -1 if
// it does not show.
func filesRowOf(a *App, n navNode) int {
	for i := range a.nav.files.Rows() {
		if a.nav.files.Item(i) == n {
			return i
		}
	}
	return -1
}

// chooseFilesRow chooses n in the files' pane and gives it the keys.
func chooseFilesRow(t *testing.T, a *App, tt *ui.Tester, n navNode) {
	t.Helper()
	at := filesRowOf(a, n)
	if at < 0 {
		t.Fatalf("no row of %+v: %q", n, tt.Texts())
	}
	a.nav.files.selectIndex(at)
	a.nav.files.chose = n
	a.focusedWindow().requestFocus(host.FocusNavFiles)
	tt.Frame()
	tt.Frame()
}

func credNode(a *App, id string) navNode {
	return navNode{kind: nodeCredential, projectDir: a.projects[0].Dir, folder: id}
}

// A project without a credential has no Storage heading; its + menu
// makes the first.
func TestStorageGroupHiddenWithoutCredentials(t *testing.T) {
	installedAre(t, "httpfs", "aws")
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	if tt.HasText("Storage") {
		t.Fatalf("a project without credentials shows Storage: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "storage-first-run")
	if err := tt.Click("New…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "storage-plus-menu")
	if err := tt.Click("New Storage Credential…"); err != nil {
		t.Fatalf("the + menu has no New Storage Credential…: %v; %q", err, tt.Texts())
	}
	settleSheet(tt)
	if s := a.dialogSlots.storageSheet.Peek(); s == nil || !s.open.Peek() {
		t.Fatal("the sheet did not open")
	}
	a.dialogSlots.storageSheet.Clear()
	addCredential(t, a, lakeCredential())
	a.bumpProjects()
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Storage") || !tt.HasText("lake") || !tt.HasText("AWS chain") {
		t.Fatalf("with a credential: %q", tt.Texts())
	}
}

// Expanding a credential lists the folders, then the files with their
// sizes, of its scope.
func TestExpandListsFoldersThenFiles(t *testing.T) {
	srv := s3server.Start(t)
	duckhome.Isolate(t, "httpfs")
	srv.Bucket(t, "lake")
	for name, body := range map[string]string{"2025/a.parquet": "x", "2026/b.parquet": "x", "top.csv": "id\n1\n2\n"} {
		if err := os.WriteFile(srv.Path(t, "lake", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, localCredential(srv))
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	a.nav.expand(credNode(a, "local"))
	testutil.WaitFor(t, tt, "the listing", func() bool { return tt.HasText("top.csv") })
	texts := strings.Join(tt.Texts(), "\n")
	i25, i26, itop := strings.Index(texts, "2025/"), strings.Index(texts, "2026/"), strings.Index(texts, "top.csv")
	if i25 < 0 || i26 < i25 || itop < i26 || !tt.HasText("7 B") {
		t.Fatalf("want 2025/, 2026/, then top.csv with its size: %q", tt.Texts())
	}
	a.nav.expand(navNode{kind: nodeBucketFolder, projectDir: a.projects[0].Dir, folder: "local", name: "s3://lake/2026/", under: "s3://lake/"})
	testutil.WaitFor(t, tt, "the folder's listing", func() bool { return tt.HasText("b.parquet") })
	testutil.Snapshot(t, tt, "storage-expanded")
}

// Past 10,000 objects the list says it is incomplete.
func TestListingCapsAt10000(t *testing.T) {
	installedAre(t, "httpfs", "aws")
	fakeLister(t, func(_ context.Context, prefix string, _ *atomic.Int64) (bucketPage, error) {
		var files []string
		for i := range listCap + 1 {
			files = append(files, fmt.Sprintf("%sraw/%05d.json", prefix, i))
		}
		return groupObjects(prefix, files), nil
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeCredential())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	a.nav.expand(credNode(a, "lake"))
	testutil.WaitFor(t, tt, "the listing", func() bool { return tt.HasText("10,000+ objects · list incomplete") })
	if !tt.HasText("raw/") {
		t.Fatalf("no folder: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "storage-capped")
}

// Esc on a credential being listed stops the listing.
func TestEscStopsListing(t *testing.T) {
	installedAre(t, "httpfs", "aws")
	stopped := make(chan struct{})
	fakeLister(t, func(ctx context.Context, _ string, seen *atomic.Int64) (bucketPage, error) {
		seen.Store(2410)
		<-ctx.Done()
		close(stopped)
		return bucketPage{}, ctx.Err()
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeCredential())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	cred := credNode(a, "lake")
	a.nav.expand(cred)
	testutil.WaitFor(t, tt, "the listing", func() bool { return tt.HasText("Listing… 2,410 objects") })
	testutil.Snapshot(t, tt, "storage-listing")
	chooseFilesRow(t, a, tt, cred)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the listing did not stop")
	}
	testutil.WaitFor(t, tt, "the listing gone", func() bool { return !testutil.HasTextContaining(tt, "Listing…") })
}

// A listing that fails shows its error on a row, whole on Enter.
func TestListingFailureShowsError(t *testing.T) {
	installedAre(t, "httpfs", "aws")
	fakeLister(t, func(context.Context, string, *atomic.Int64) (bucketPage, error) {
		return bucketPage{}, errors.New(`HTTP Error: Unable to connect to URL "s3://lake/" (HTTP 403 Forbidden)`)
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeCredential())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	a.nav.expand(credNode(a, "lake"))
	testutil.WaitFor(t, tt, "the error row", func() bool { return tt.HasText("Access denied (403)") })
	clearNavAlerts(a)
	tt.Frame()
	testutil.Snapshot(t, tt, "storage-failed")
	note := -1
	for i := range a.nav.files.Rows() {
		if n := a.nav.files.Item(i); n.kind == nodeInfo && n.name == "Access denied (403)" {
			note = i
		}
	}
	if note < 0 {
		t.Fatal("no error note")
	}
	chooseFilesRow(t, a, tt, a.nav.files.Item(note))
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the alert", func() bool { return a.frontAlert() != nil })
	if rep := a.frontAlert().report; !strings.Contains(rep.Detail, "HTTP 403") {
		t.Fatalf("the alert: %+v", rep)
	}
}

// Saving a credential, as after fixing its keys, lists its scope again:
// the failure read with the old keys does not stay.
func TestSavedCredentialListsAgain(t *testing.T) {
	ext := installedAre(t, "httpfs", "aws")
	var lists atomic.Int32
	fakeLister(t, func(context.Context, string, *atomic.Int64) (bucketPage, error) {
		if lists.Add(1) == 1 {
			return bucketPage{}, errors.New(`HTTP Error: Unable to connect to URL "s3://lake/" (HTTP 403 Forbidden)`)
		}
		return bucketPage{entries: []bucketEntry{{url: "s3://lake/orders.parquet", size: -1}}}, nil
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	p := a.projects[0]
	addCredential(t, a, lakeCredential())
	if err := p.Save(a.ProjectConfigs(p)); err != nil {
		t.Fatal(err)
	}
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	a.nav.expand(credNode(a, "lake"))
	testutil.WaitFor(t, tt, "the error row", func() bool { return tt.HasText("Access denied (403)") })
	clearNavAlerts(a)
	a.openStorageSheet(p, "lake")
	settleSheet(tt)
	s := a.dialogSlots.storageSheet.Peek()
	beforeExt := ext.calls.Load()
	a.saveStorageSheet(s)
	if s.open.Peek() {
		t.Fatalf("not saved: %q", s.err)
	}
	testutil.WaitFor(t, tt, "the listing again", func() bool { return tt.HasText("orders.parquet") && ext.calls.Load() > beforeExt })
	if tt.HasText("Access denied (403)") || lists.Load() != 2 {
		t.Fatalf("listed %d times: %q", lists.Load(), tt.Texts())
	}
}

// Delete in a credential's menu asks, then removes the credential and
// its secret.
func TestDeleteRemovesKeychainSecret(t *testing.T) {
	installedAre(t, "httpfs")
	sec := storetest.MemorySecrets()
	a := newTestAppOn(t, sec)
	c := cloudstorage.Credential{ID: "minio", Name: "local-minio", Kind: cloudstorage.S3Compatible, Scope: "s3://lake/", SignIn: cloudstorage.Keys,
		Endpoint: "127.0.0.1:9000", KeyID: "k", Secret: "s3cret"}
	addCredential(t, a, c)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	tt.Frame()
	if err := tt.RightClick("local-minio"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "storage-credential-menu")
	for _, want := range []string{"Open URL in local-minio…", "Edit", "Test", "Refresh", "Copy Scope URL", "Delete…"} {
		if !tt.HasText(want) {
			t.Errorf("the menu has no %q: %q", want, tt.Texts())
		}
	}
	if err := tt.Click("Delete…"); err != nil {
		t.Fatal(err)
	}
	settleSheet(tt)
	if err := tt.Click("Delete"); err != nil {
		t.Fatalf("no confirm: %v; %q", err, tt.Texts())
	}
	tt.Frame()
	p := a.projects[0]
	if len(p.StorageCredentials) != 0 {
		t.Fatalf("still has %+v", p.StorageCredentials)
	}
	if _, err := sec.Get(storageSecretKey(p, "minio")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the secret stays: %v", err)
	}
	tt.Frame()
	if tt.HasText("Storage") {
		t.Fatalf("Storage shows with no credential: %q", tt.Texts())
	}
}

// Enter on a file opens an editor reading it in place.
func TestFileEnterOpensEditor(t *testing.T) {
	srv := s3server.Start(t)
	duckhome.Isolate(t, "httpfs")
	srv.Bucket(t, "lake")
	if err := os.WriteFile(srv.Path(t, "lake", "top.csv"), []byte("id\n1\n2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, localCredential(srv))
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	a.nav.expand(credNode(a, "local"))
	testutil.WaitFor(t, tt, "the listing", func() bool { return tt.HasText("top.csv") })
	file := navNode{kind: nodeBucketFile, projectDir: a.projects[0].Dir, folder: "local", name: "s3://lake/top.csv", under: "s3://lake/"}
	if err := tt.RightClick("top.csv"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "storage-file-menu")
	for _, want := range []string{"Open", "Import into a Connection…", "Copy URL"} {
		if !tt.HasText(want) {
			t.Errorf("the file menu has no %q: %q", want, tt.Texts())
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	chooseFilesRow(t, a, tt, file)
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the editor's rows", func() bool {
		q, ok := a.ActiveTab().(*query.Tab)
		return ok && q.Name == "top.csv" && tt.HasText("2")
	})
	waitIdle(t, a, tt)
}

// A folder's menu opens its Parquet files, imports them, copies its URL.
func TestFolderMenu(t *testing.T) {
	installedAre(t, "httpfs", "aws")
	fakeLister(t, func(_ context.Context, prefix string, _ *atomic.Int64) (bucketPage, error) {
		return groupObjects(prefix, []string{prefix + "2026/orders.parquet"}), nil
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeCredential())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	a.nav.expand(credNode(a, "lake"))
	testutil.WaitFor(t, tt, "the listing", func() bool { return tt.HasText("2026/") })
	if err := tt.RightClick("2026/"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "storage-folder-menu")
	for _, want := range []string{"Open All Parquet Files", "Import All into a Connection…", "Copy URL", "Refresh"} {
		if !tt.HasText(want) {
			t.Errorf("the folder menu has no %q: %q", want, tt.Texts())
		}
	}
	if err := tt.Click("Copy URL"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != "s3://lake/2026/" {
		t.Fatalf("copied %q", got)
	}
}

// A credential whose extension is not installed says so; expanding it
// asks to download it, then lists.
func TestNeedsExtensionRow(t *testing.T) {
	duckhome.Isolate(t)
	installed := installedAre(t, "httpfs")
	installs := fakeInstall(t)
	fakeLister(t, func(_ context.Context, prefix string, _ *atomic.Int64) (bucketPage, error) {
		return groupObjects(prefix, []string{prefix + "top.csv"}), nil
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeCredential())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	testutil.WaitFor(t, tt, "the row's state", func() bool { return tt.HasText("needs aws") })
	testutil.Snapshot(t, tt, "storage-needs-extension")
	a.nav.expand(credNode(a, "lake"))
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Download and List") })
	installed.set("httpfs", "aws")
	tt.Key(ui.Cmd, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the listing", func() bool { return tt.HasText("top.csv") && !tt.HasText("needs aws") })
	if installs.count() != 1 {
		t.Fatalf("installs %q", installs.calls)
	}
}

// A credential whose secret this computer's keychain lacks says so.
func TestSecretMissingRow(t *testing.T) {
	installedAre(t, "httpfs", "aws")
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, cloudstorage.Credential{ID: "minio", Name: "local-minio", Kind: cloudstorage.S3Compatible, Scope: "s3://lake/", SignIn: cloudstorage.Keys,
		Endpoint: "127.0.0.1:9000", KeyID: "k"})
	addCredential(t, a, lakeCredential())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	testutil.WaitFor(t, tt, "the row's state", func() bool { return tt.HasText("no secret") })
	if testutil.HasTextContaining(tt, "needs") {
		t.Fatalf("the chain credential shows a state: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "storage-secret-missing")
}
