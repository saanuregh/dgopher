package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// homeIn makes a folder the user's home for the test, where the projects
// folder is made, and returns it.
func homeIn(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

// firstSheet opens the sheet of a first connection, with no project.
func firstSheet(t *testing.T) (*App, *ui.Tester, *connForm) {
	t.Helper()
	homeIn(t)
	a := newBareApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	a.openConnForm(nil)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	return a, tt, a.dialogSlots.connForm.Peek()
}

// The first connection opens the sheet at once: where it is kept is a
// row of the form, not a dialog before it.
func TestFirstConnectionOpensSheet(t *testing.T) {
	a, tt, f := firstSheet(t)
	if f == nil || a.dialogSlots.newProject.Peek() != nil {
		t.Fatalf("form %v, new project dialog %v", f != nil, a.dialogSlots.newProject.Peek() != nil)
	}
	want := filepath.Join("~", "dgopher-projects", "main")
	if f.saveIn != want || !tt.HasText("Save in") || !tt.HasText("A new project folder, to keep in Git: connections without passwords, and your .sql files.") ||
		!tt.HasText("Add Existing Folder…") || !tt.HasText("PostgreSQL · development · main") {
		t.Fatalf("save in %q: %q", f.saveIn, tt.Texts())
	}
	f.cfg.Name, f.cfg.Password = "Billing", "pw"
	cfg := f.config()
	note := f.storageNote(a, &cfg)
	dir := filepath.Join(os.Getenv("HOME"), "dgopher-projects", "main")
	if !strings.Contains(note, project.Prefix(dir)+"billing") {
		t.Fatalf("the keychain note names another account: %s", note)
	}
	f.cfg.Name, f.cfg.Password = "", ""
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-sheet-first")
}

// Save makes the project folder, with its queries folder and its
// dgopher.json, which holds the connection, audited as any is.
func TestFirstConnectionMakesProject(t *testing.T) {
	a, tt, f := firstSheet(t)
	f.cfg.Name, f.cfg.Host = "local", "localhost"
	f.sync()
	tt.Frame()
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	dir := filepath.Join(os.Getenv("HOME"), "dgopher-projects", "main")
	if len(a.projects) != 1 || a.projects[0].Dir != dir || len(a.conns) != 1 || a.dialogSlots.connForm.Peek() != nil {
		t.Fatalf("projects %d, connections %d, sheet open %v, err %q", len(a.projects), len(a.conns), a.dialogSlots.connForm.Peek() != nil, f.err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "queries")); err != nil || !fi.IsDir() {
		t.Fatalf("no queries folder: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, project.File))
	if err != nil || !strings.Contains(string(data), `"name": "local"`) {
		t.Fatalf("%s: %s %v", project.File, data, err)
	}
	if n := countEvents(t, a, a.conns[0], audit.KindConfig); n != 1 {
		t.Fatalf("%d config events", n)
	}
}

// A Save in folder that exists already is refused under the row, with
// New Project's words, and nothing is saved.
func TestSaveInRefusesExistingFolder(t *testing.T) {
	a, tt, f := firstSheet(t)
	taken := filepath.Join(os.Getenv("HOME"), "taken")
	os.MkdirAll(taken, 0o755)
	f.cfg.Name, f.cfg.Host, f.saveIn = "local", "localhost", taken
	f.sync()
	tt.Frame()
	f.saveConnForm(a, false)
	tt.Frame()
	want := taken + " exists already: use Add Existing Folder to list it."
	if f.errField != fieldSaveIn || f.err != want || !f.errShown || len(a.projects) != 0 || len(a.conns) != 0 {
		t.Fatalf("refused %q about %d shown %v; %d projects, %d connections", f.err, f.errField, f.errShown, len(a.projects), len(a.conns))
	}
}

// A Save in folder with no name, or a character a folder's name may not
// hold, is refused as New Project refuses it.
func TestSaveInRefusesBadName(t *testing.T) {
	for in, want := range map[string]string{
		filepath.Join("~", "projects", `bil?ling`): `A name may not hold / \ : * ? " < > or |.`,
		"": "choose the project to keep the connection in",
	} {
		a, tt, f := firstSheet(t)
		f.cfg.Name, f.cfg.Host, f.saveIn = "local", "localhost", in
		f.sync()
		tt.Frame()
		f.saveConnForm(a, false)
		tt.Frame()
		if f.err != want || len(a.projects) != 0 || len(a.conns) != 0 {
			t.Errorf("%q: refused %q about %d; %d projects", in, f.err, f.errField, len(a.projects))
		}
	}
	if _, err := newProjectFolder(t.TempDir(), " .. "); err == nil || err.Error() != "A name is required." {
		t.Errorf("no name: %v", err)
	}
}

// Test Connection needs no project: a file tests before any exists, and
// no folder is made.
func TestFirstConnectionTestNeedsNoProject(t *testing.T) {
	a, tt, f := firstSheet(t)
	file := filepath.Join(t.TempDir(), "shop.sqlite")
	if err := db.CreateFile(context.Background(), db.SQLite, file); err != nil {
		t.Fatal(err)
	}
	f.chooseEngine("SQLite")
	f.cfg.Database = file
	f.sync()
	tt.Frame()
	if err := tt.Click("Test Connection"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing })
	if !f.passed() || f.err != "" || len(a.projects) != 0 {
		t.Fatalf("passed %v, refused %q, %d projects", f.passed(), f.err, len(a.projects))
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "dgopher-projects")); err == nil {
		t.Fatal("the test made the projects folder")
	}
}

// Save in starts at the first free name: main, then main-2, main-3.
func TestSaveInPicksFreeName(t *testing.T) {
	home := homeIn(t)
	for _, name := range []string{"main", "main-2"} {
		os.MkdirAll(filepath.Join(home, "dgopher-projects", name), 0o755)
	}
	a := newBareApp(t)
	a.openConnForm(nil)
	if want := filepath.Join("~", "dgopher-projects", "main-3"); a.dialogSlots.connForm.Peek().saveIn != want {
		t.Fatalf("save in %q, want %q", a.dialogSlots.connForm.Peek().saveIn, want)
	}
}
