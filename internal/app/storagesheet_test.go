package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/cloudstorage"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/s3server"
	"dgopher/internal/ui/query"

	"github.com/egoist/mygo/ui"
)

// newSheet opens the credential sheet on a new credential of the app's
// project, from the palette's command.
func newSheet(t *testing.T, a *App, tt *ui.Tester) *storageSheet {
	t.Helper()
	tt.Frame()
	a.openPalette(false)
	tt.Frame()
	a.dialogSlots.palette.Peek().query.Set("New Storage Credential")
	tt.Frame()
	if err := tt.Click("New Storage Credential…"); err != nil {
		t.Fatalf("no palette command: %v", err)
	}
	settleSheet(tt)
	if a.dialogSlots.storageSheet.Peek() == nil || !tt.HasText("New Storage Credential") {
		t.Fatalf("the sheet did not open: %q", tt.Texts())
	}
	return a.dialogSlots.storageSheet.Peek()
}

// settleSheet draws a frame, then one after what it set moving has ended, as
// a dialog coming in.
func settleSheet(tt *ui.Tester) {
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
}

func setEnv(s *storageSheet, e db.Environment) { s.shared.env = slices.Index(db.Environments(), e) }

// The project file keeps a new credential without its secret; the
// keychain keeps the secret.
func TestNewS3CredentialSavesWithoutSecretInProject(t *testing.T) {
	t.Parallel()
	sec := storetest.MemorySecrets()
	a := newTestAppOn(t, sec)
	tt := testutil.NewTester(t, a.viewMain, 1000, 800)
	s := newSheet(t, a, tt)
	s.cred.Name, s.cred.Scope, s.cred.Region = "prod-lake", "s3://acme-prod-lake/", "eu-west-1"
	setEnv(s, db.Production)
	s.bump()
	tt.Frame()
	if !tt.HasText("Profile, environment, SSO or instance role, in the AWS CLI's order. No key is kept.") ||
		!tt.HasText("Writes under this scope ask you to type the name first") {
		t.Fatalf("frame B's hints missing: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "storage-new-s3-chain")
	s.s3 = 1
	s.cred.KeyID, s.secret = "AKIAEXAMPLE", "very-secret-key"
	s.bump()
	tt.Frame()
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dialogSlots.storageSheet.Peek() != nil {
		t.Fatalf("the sheet stayed open: %q", s.err)
	}
	p := a.projects[0]
	file, err := os.ReadFile(filepath.Join(p.Dir, project.File))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(file), "very-secret-key") || !strings.Contains(string(file), "AKIAEXAMPLE") || !strings.Contains(string(file), `"prod-lake"`) {
		t.Fatalf("%s:\n%s", project.File, file)
	}
	if len(p.StorageCredentials) != 1 || p.StorageCredentials[0].Secret != "" || p.StorageCredentials[0].Env != db.Production {
		t.Fatalf("credentials %+v", p.StorageCredentials)
	}
	if got, err := sec.Get(storageSecretKey(p, p.StorageCredentials[0].ID)); err != nil || got != "very-secret-key" {
		t.Fatalf("keychain has %q, %v", got, err)
	}
}

// Each kind shows its own sign-in fields.
func TestKindChangesFields(t *testing.T) {
	t.Parallel()
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 800)
	s := newSheet(t, a, tt)
	s.cred.Name = "lake"
	for _, c := range []struct {
		kind, shot  string
		has, hasNot []string
	}{
		{"Amazon S3", "", []string{"AWS chain", "Access keys", "Profile"}, []string{"Endpoint", "Account ID"}},
		{"S3-compatible", "", []string{"Endpoint", "URL style", "HTTPS", "Secret key"}, []string{"AWS chain"}},
		{"Cloudflare R2", "storage-r2", []string{"Account ID", "Secret access key"}, []string{"AWS chain", "URL style"}},
		{"Google Cloud Storage", "storage-gcs", []string{"Make them in Cloud Storage → Settings → Interoperability.", "Access ID"}, []string{"Region"}},
		{"Azure Blob", "storage-azure", []string{"Storage account", "Azure CLI", "Managed identity", "Connection string",
			"Uses the account you signed in to with az login. No key is kept."}, []string{"Region", "Access key ID"}},
	} {
		s.kind = c.kind
		if c.kind == "Cloudflare R2" {
			s.cred.Account = "9f2c41d0a7"
		}
		s.bump()
		tt.Frame()
		for _, want := range c.has {
			if !tt.HasText(want) {
				t.Errorf("%s: no %q: %q", c.kind, want, tt.Texts())
			}
		}
		for _, not := range c.hasNot {
			if tt.HasText(not) {
				t.Errorf("%s: shows %q", c.kind, not)
			}
		}
		if c.kind == "Cloudflare R2" && !tt.HasText("Endpoint: 9f2c41d0a7.r2.cloudflarestorage.com") {
			t.Errorf("R2 shows no endpoint: %q", tt.Texts())
		}
		if c.shot != "" {
			testutil.Snapshot(t, tt, c.shot)
		}
	}
	s.azure = 2
	s.bump()
	tt.Frame()
	if got := s.credential(); got.SignIn != cloudstorage.ConnectionString || !tt.HasText("Connection string") {
		t.Fatalf("Azure connection string: %+v", got)
	}
}

// HTTPS off warns for a host that is not this computer.
func TestS3CompatibleWarnsWithoutHTTPS(t *testing.T) {
	t.Parallel()
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 800)
	s := newSheet(t, a, tt)
	s.kind, s.cred.Name, s.cred.Endpoint = "S3-compatible", "local-minio", "minio.lab.internal:9000"
	const warning = "Keys and data cross the network unencrypted to minio.lab.internal"
	s.bump()
	tt.Frame()
	if tt.HasText(warning) {
		t.Fatal("warns with HTTPS on")
	}
	s.https = false
	s.bump()
	settleSheet(tt)
	if !tt.HasText(warning) {
		t.Fatalf("no warning: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "storage-s3-compatible-no-https")
	if c := s.credential(); !c.NoTLS || !c.PathStyle {
		t.Errorf("credential %+v", c)
	}
	for _, local := range []string{"localhost:9000", "127.0.0.1:9000", "[::1]:9000"} {
		s.cred.Endpoint = local
		s.bump()
		tt.Frame()
		if testutil.HasTextContaining(tt, "unencrypted") {
			t.Errorf("%s warns", local)
		}
	}
}

// A scope inside another credential's names it.
func TestOverlapWarning(t *testing.T) {
	t.Parallel()
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, cloudstorage.Credential{ID: "lake", Name: "prod-lake", Kind: cloudstorage.S3, Scope: "s3://acme/", SignIn: cloudstorage.AWSChain})
	tt := testutil.NewTester(t, a.viewMain, 1000, 800)
	s := newSheet(t, a, tt)
	s.cred.Name, s.cred.Scope = "raw", "s3://acme/raw/"
	s.bump()
	tt.Frame()
	if !tt.HasText("Overlaps prod-lake: the longer scope signs.") {
		t.Fatalf("no overlap: %q", tt.Texts())
	}
	s.cred.Scope = "s3://other/"
	s.bump()
	tt.Frame()
	if testutil.HasTextContaining(tt, "Overlaps") {
		t.Fatal("warns without overlap")
	}
	// Editing a credential does not overlap itself.
	s.open.Set(false)
	tt.Frame()
	a.openStorageSheet(a.projects[0], "lake")
	tt.Frame()
	if testutil.HasTextContaining(tt, "Overlaps") || !tt.HasText("Edit Storage Credential") {
		t.Fatalf("edit: %q", tt.Texts())
	}
}

// Test lists the scope of the credential as typed, unsaved, against a
// local S3 server; wrong keys fail with access denied.
func TestTestListsScope(t *testing.T) {
	srv := s3server.Start(t)
	duckhome.Isolate(t, "httpfs")
	a, tt, s := testScope(t, srv, "2025/a.parquet", "2026/b.parquet", "top.csv")
	if s.test.state != testListed || !testutil.HasTextContaining(tt, "Listed s3://lake/ in") || !tt.HasText("2025/ · 2026/ · top.csv") {
		t.Fatalf("test %+v: %q", s.test, tt.Texts())
	}
	testutil.Snapshot(t, tt, "storage-test-listed")
	if len(a.projects[0].StorageCredentials) != 0 {
		t.Fatal("Test saved the credential")
	}
	s.secret = "wrong"
	s.bump()
	tt.Frame()
	if err := tt.Click("Test Again"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the failure", func() bool { return s.test != nil && s.test.state != testRunning })
	if s.test.state != testFailed || !testutil.HasTextContaining(tt, "listing s3://lake/") {
		t.Fatalf("test %+v: %q", s.test, tt.Texts())
	}
	testutil.Snapshot(t, tt, "storage-test-failed")
	if strings.Contains(s.test.raw, "wrong") && strings.Contains(s.test.raw, "SECRET") {
		t.Fatalf("the error shows the secret: %s", s.test.raw)
	}
	// Running, as drawn while it waits.
	s.test = &storageTest{state: testRunning, scope: "s3://lake/", stop: func() {}}
	s.bump()
	tt.Frame()
	if !tt.HasText("Stop") {
		t.Fatalf("running: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "storage-test-running")
}

// testScope tests a credential for s3://lake/ on srv, the bucket
// holding objects, and waits for the result.
func testScope(t *testing.T, srv *s3server.Server, objects ...string) (*App, *ui.Tester, *storageSheet) {
	t.Helper()
	srv.Bucket(t, "lake")
	for _, name := range objects {
		if err := os.WriteFile(srv.Path(t, "lake", name), []byte("id\n1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 800)
	s := newSheet(t, a, tt)
	s.kind, s.cred.Name, s.cred.Scope, s.cred.Endpoint, s.cred.Region = "S3-compatible", "local", "s3://lake/", srv.Endpoint, s3server.Region
	s.https, s.cred.KeyID, s.secret = false, s3server.KeyID, s3server.Secret
	s.bump()
	tt.Frame()
	if err := tt.Click("Test"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the listing", func() bool { return s.test != nil && s.test.state != testRunning })
	return a, tt, s
}

// A bucket holding only folders lists them, not as empty; past three
// names the rest are counted.
func TestTestListsOnlyFolders(t *testing.T) {
	srv := s3server.Start(t)
	duckhome.Isolate(t, "httpfs")
	_, tt, s := testScope(t, srv, "a/1.csv", "b/1.csv", "c/1.csv", "d/1.csv", "e/2.csv")
	if s.test.state != testListed || !tt.HasText("a/ · b/ · c/ … and 2 more") {
		t.Fatalf("test %+v: %q", s.test, tt.Texts())
	}
}

// A scope with no objects says it is empty.
func TestTestEmptyScope(t *testing.T) {
	srv := s3server.Start(t)
	duckhome.Isolate(t, "httpfs")
	_, tt, s := testScope(t, srv)
	if s.test.state != testListed || !tt.HasText("Listed s3://lake/: empty") {
		t.Fatalf("test %+v: %q", s.test, tt.Texts())
	}
}

// Testing an AWS-chain credential without DuckDB's aws extension asks
// to download it, then tests again; the sheet's Ctrl+Enter is not taken
// by the question's.
func TestTestAsksForAwsExtension(t *testing.T) {
	duckhome.Isolate(t)
	installs := fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 800)
	s := newSheet(t, a, tt)
	s.cred.Name, s.cred.Scope = "prod-lake", "s3://acme-prod-lake/"
	s.bump()
	tt.Frame()
	if err := tt.Click("Test"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the strip", func() bool { return s.test != nil && s.test.state == testNeedsExtensions })
	if !slices.Contains(s.test.missing, "aws") || !testutil.HasTextContaining(tt, "Testing needs DuckDB's") {
		t.Fatalf("test %+v: %q", s.test, tt.Texts())
	}
	testutil.Snapshot(t, tt, "storage-test-needs-extension")
	if err := tt.Click("Download and Test"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText(extensionTitle) })
	k, ok := keymap.Primary(keymap.ConfirmDialog)
	if !ok {
		t.Fatal("no confirm key")
	}
	tt.Key(k.Mods, k.Key)
	testutil.WaitFor(t, tt, "the download and the test again", func() bool {
		return installs.count() > 0 && a.dialogSlots.extensions.Peek() == nil && s.test != nil && s.test.state != testRunning
	})
	if a.dialogSlots.storageSheet.Peek() != s || len(a.projects[0].StorageCredentials) != 0 {
		t.Fatal("Ctrl+Enter saved the sheet")
	}
	if got := installs.installed(); !slices.Contains(got, "aws") {
		t.Fatalf("installed %q", got)
	}
}

// A credential whose secret this computer's keychain lacks says so, and
// is not saved without one.
func TestTeammateCredentialAsksForSecret(t *testing.T) {
	installedAre(t, "httpfs", "aws")
	a := newTestAppOn(t, storetest.MemorySecrets())
	p := a.projects[0]
	p.StorageCredentials = append(p.StorageCredentials, cloudstorage.Credential{ID: "minio", Name: "local-minio", Kind: cloudstorage.S3Compatible,
		Scope: "s3://lake/", SignIn: cloudstorage.Keys, KeyID: "minioadmin", Endpoint: "localhost:9000"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 800)
	tt.Frame()
	a.openStorageSheet(p, "minio")
	settleSheet(tt)
	const note = "Not in this computer's keychain. Enter it to use local-minio here."
	if !tt.HasText(note) {
		t.Fatalf("no note: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "storage-teammate-secret")
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dialogSlots.storageSheet.Peek() == nil || !tt.HasText("A secret is required") {
		t.Fatalf("saved without a secret: %q", tt.Texts())
	}
	a.dialogSlots.storageSheet.Peek().secret = "minio-secret"
	a.dialogSlots.storageSheet.Peek().bump()
	tt.Frame()
	if tt.HasText(note) {
		t.Fatal("the note stays once typed")
	}
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got, _ := a.st.Secrets().Get(storageSecretKey(p, "minio")); got != "minio-secret" || a.dialogSlots.storageSheet.Peek() != nil {
		t.Fatalf("keychain %q", got)
	}
	// Edited again, an empty field keeps the saved secret.
	a.openStorageSheet(p, "minio")
	tt.Frame()
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got, _ := a.st.Secrets().Get(storageSecretKey(p, "minio")); got != "minio-secret" || a.dialogSlots.storageSheet.Peek() != nil {
		t.Fatalf("keychain after an edit %q", got)
	}
}

// Open URL offers a new credential for a bucket none signs, opening the
// sheet with its kind and scope.
func TestOpenURLOffersNewCredential(t *testing.T) {
	t.Parallel()
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, cloudstorage.Credential{ID: "lake", Name: "prod-lake", Kind: cloudstorage.S3, Scope: "s3://acme-prod-lake/", SignIn: cloudstorage.AWSChain})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	typeURL(t, a, tt, "s3://acme-prod-lake/a.csv")
	if testutil.HasTextContaining(tt, "New Storage Credential for") {
		t.Fatal("offered for a signed bucket")
	}
	typeURL(t, a, tt, "gs://partner-share/drop/orders.csv")
	const row = "New Storage Credential for gs://partner-share/…"
	if !tt.HasText(row) {
		t.Fatalf("no row: %q", shownTitles(a))
	}
	if err := tt.Click(row); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s := a.dialogSlots.storageSheet.Peek()
	if s == nil || s.kind != "Google Cloud Storage" || s.cred.Scope != "gs://partner-share/" {
		t.Fatalf("sheet %+v", s)
	}
}

// Delete asks, then removes the credential from the project and its
// secret from the keychain.
func TestDeleteCredentialRemovesKeychainSecret(t *testing.T) {
	t.Parallel()
	a := newTestAppOn(t, storetest.MemorySecrets())
	p := a.projects[0]
	addCredential(t, a, cloudstorage.Credential{ID: "minio", Name: "local-minio", Kind: cloudstorage.S3Compatible, Scope: "s3://lake/", SignIn: cloudstorage.Keys,
		KeyID: "k", Secret: "s", Endpoint: "localhost:9000"})
	if err := p.Save(a.ProjectConfigs(p)); err != nil {
		t.Fatal(err)
	}
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	a.deleteStorageCredential(p, "minio")
	tt.Frame()
	if !tt.HasText("Delete storage credential local-minio?") {
		t.Fatalf("no question: %q", tt.Texts())
	}
	if err := tt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(p.StorageCredentials) != 0 {
		t.Fatalf("still %+v", p.StorageCredentials)
	}
	if _, err := a.st.Secrets().Get(storageSecretKey(p, "minio")); err == nil {
		t.Fatal("the keychain keeps the secret")
	}
	file, _ := os.ReadFile(filepath.Join(p.Dir, project.File))
	if strings.Contains(string(file), "local-minio") {
		t.Fatalf("%s keeps it:\n%s", project.File, file)
	}
}

// A credential deleted while an editor of Files holds a transaction is
// dropped outside it: the editor's ROLLBACK does not bring it back.
func TestDeleteCredentialOutsideUserTransaction(t *testing.T) {
	duckhome.Isolate(t, "httpfs")
	a := newTestAppOn(t, storetest.MemorySecrets())
	p := a.projects[0]
	addCredential(t, a, lakeKeys)
	if err := p.Save(a.ProjectConfigs(p)); err != nil {
		t.Fatal(err)
	}
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	cn, q := filesEditor(t, a, tt, "BEGIN TRANSACTION;\nROLLBACK;\n")
	if got := queryStrings(t, cn, "SELECT name FROM duckdb_secrets()"); !slices.Equal(got, []string{"dg_lake"}) {
		t.Fatalf("secrets at connect %q", got)
	}
	runAt(t, tt, q, "BEGIN", query.RunStatement)
	a.deleteStorageCredential(p, lakeKeys.ID)
	tt.Frame()
	if err := tt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the credential dropped", func() bool {
		return slices.ContainsFunc(auditEvents(t, a), func(e audit.Event) bool {
			return e.Kind == audit.KindConfig && strings.HasPrefix(e.Detail, "storage credential Lake deleted")
		})
	})
	runAt(t, tt, q, "ROLLBACK", query.RunStatement)
	confirmIfAsked(a)
	testutil.WaitFor(t, tt, "the rollback", func() bool { return !q.Running && runs(t, a, cn, "ROLLBACK") == 1 })
	if got := queryStrings(t, cn, "SELECT name FROM duckdb_secrets()"); len(got) != 0 {
		t.Fatalf("the ROLLBACK brought back %q", got)
	}
}

// A saved credential loads again into the connected Files connection:
// the statements reach the audit's traffic with the secret hidden, and
// never the history.
func TestSavedCredentialReloadTrafficHidesSecret(t *testing.T) {
	duckhome.Isolate(t, "httpfs")
	a := newTestAppOn(t, storetest.MemorySecrets())
	p := a.projects[0]
	addCredential(t, a, lakeKeys)
	if err := p.Save(a.ProjectConfigs(p)); err != nil {
		t.Fatal(err)
	}
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, filesConn(a))
	a.openStorageSheet(p, lakeKeys.ID)
	settleSheet(tt)
	a.saveStorageSheet(a.dialogSlots.storageSheet.Peek())
	testutil.WaitFor(t, tt, "the reload", func() bool {
		return slices.ContainsFunc(auditEvents(t, a), func(e audit.Event) bool {
			return e.Kind == audit.KindConfig && e.Detail == "storage credential Lake saved, storage credentials loaded: Lake"
		})
	})
	events, err := p.Audit.Read(0, true)
	if err != nil {
		t.Fatal(err)
	}
	loaded := false
	for _, e := range events {
		if strings.Contains(e.Statement+e.Error, lakeKeys.Secret) {
			t.Fatalf("the audit holds the secret: %+v", e)
		}
		loaded = loaded || e.Kind == audit.KindTraffic && strings.HasPrefix(e.Statement, "CREATE OR REPLACE SECRET dg_lake")
	}
	if !loaded {
		t.Error("the reload is not in the traffic")
	}
	if h, _ := p.Local.History(10); len(h) != 0 {
		t.Errorf("history got %+v", h)
	}
}

// At a narrow window the fields stack and the dialog fits.
func TestStorageSheetNarrow(t *testing.T) {
	t.Parallel()
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 460, 800)
	s := newSheet(t, a, tt)
	s.cred.Name, s.cred.Scope = "prod-lake", "s3://acme-prod-lake/"
	setEnv(s, db.Production)
	s.bump()
	tt.Frame()
	name, ok1 := tt.Find("Name")
	kind, ok2 := tt.Find("Kind")
	if !ok1 || !ok2 || kind.Y <= name.Y {
		t.Fatalf("Kind is not under Name: %v %v", name, kind)
	}
	testutil.Snapshot(t, tt, "storage-narrow")
}

// Dirtying a field in storageSheet and pressing Escape asks before discarding.
func TestStorageSheetDismissGuard(t *testing.T) {
	t.Parallel()
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 800)
	s := newSheet(t, a, tt)
	s.cred.Name = "unsaved-lake"
	s.bump()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.dialogSlots.storageSheet.Peek() == nil || !tt.HasText("Discard your changes?") {
		t.Fatalf("Escape on dirty storageSheet did not ask to discard: open=%v texts=%q", a.dialogSlots.storageSheet.Peek() != nil, tt.Texts())
	}
	if err := tt.Click("Keep Editing"); err != nil {
		t.Fatalf("click Keep Editing: %v", err)
	}
	tt.Frame()
	if a.dialogSlots.storageSheet.Peek() == nil || !tt.HasText("New Storage Credential") {
		t.Fatal("Keep Editing did not keep storageSheet open")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if err := tt.Click("Discard"); err != nil {
		t.Fatalf("click Discard: %v", err)
	}
	tt.Frame()
	if a.dialogSlots.storageSheet.Peek() != nil {
		t.Fatal("Discard did not close storageSheet")
	}
}
