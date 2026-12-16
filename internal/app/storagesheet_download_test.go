package app

import (
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"

	"github.com/egoist/mygo/ui"
)

const saveQuestion = "local-lake needs DuckDB's httpfs and aws extensions."

// saveLakeSheet saves a new S3 credential, local-lake, signing in through
// the AWS chain, which needs httpfs and aws.
func saveLakeSheet(t *testing.T, a *App, tt *ui.Tester) {
	t.Helper()
	s := newSheet(t, a, tt)
	s.cred.Name, s.cred.Scope, s.cred.Region = "local-lake", "s3://lake/", "eu-west-1"
	setEnv(s, db.Development)
	s.bump()
	tt.Frame()
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dialogSlots.storageSheet.Peek() != nil {
		t.Fatalf("the sheet stayed open: %q", s.err)
	}
}

// Saving a credential whose extensions are missing asks once to download
// them all; Download Now downloads them and the row's state clears.
func TestSaveAsksForMissingExtensions(t *testing.T) {
	duckhome.Isolate(t)
	installed := installedAre(t)
	installs := fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	saveLakeSheet(t, a, tt)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText(saveQuestion) })
	if a.dialogSlots.extensions.Peek() == nil || !tt.HasText("Later") || !tt.HasText("Download Now") || !tt.HasText("httpfs") || !tt.HasText("aws") {
		t.Fatalf("want the question listing httpfs and aws: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "storage-save-needs-extensions")
	installed.set("httpfs", "aws")
	if err := tt.Click("Download Now"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the download", func() bool {
		return a.dialogSlots.extensions.Peek() == nil && tt.HasText("local-lake") && !testutil.HasTextContaining(tt, "needs ")
	})
	if len(installs.installed()) != 2 {
		t.Fatalf("installs %q", installs.calls)
	}
}

// Later downloads nothing; the row still says what it needs.
func TestSaveLaterKeepsRowState(t *testing.T) {
	duckhome.Isolate(t)
	installedAre(t)
	installs := fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	saveLakeSheet(t, a, tt)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText(saveQuestion) })
	if err := tt.Click("Later"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the row's state", func() bool { return !tt.HasText(saveQuestion) && tt.HasText("needs httpfs, aws") })
	if installs.count() != 0 {
		t.Fatalf("Later downloaded %q", installs.calls)
	}
}

// With its extensions installed, a saved credential, new or edited, asks
// nothing.
func TestSaveWithExtensionsInstalledAsksNothing(t *testing.T) {
	duckhome.Isolate(t)
	installedAre(t, "httpfs", "aws")
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	saveLakeSheet(t, a, tt)
	testutil.WaitFor(t, tt, "the row", func() bool {
		return tt.HasText("local-lake") && !a.nav.storage.status.reading && a.nav.storage.status.read
	})
	for range 5 {
		tt.Frame()
	}
	a.openStorageSheet(a.projects[0], a.projects[0].StorageCredentials[0].ID)
	settleSheet(tt)
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		tt.Frame()
	}
	if a.dialogSlots.extensions.Peek() != nil || tt.HasText(extensionTitle) {
		t.Fatalf("asked with everything installed: %q", tt.Texts())
	}
}
