package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file naming a connection the project lacks opens for its line to be
// fixed, on another connection that it never connects nor runs on.
func TestQueryFileHeaderMustNameAConnection(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	prod := addConn(a, db.Config{ID: "prod", Name: "prod", Engine: db.SQLite, Database: ":memory:", Env: db.Production})
	a.nav.tree.selectIndex(-1)
	os.MkdirAll(p.Queries, 0o755)
	os.WriteFile(p.Queries+"/q.sql", []byte("-- connection: staging\nDELETE FROM t;"), 0o644)
	a.openQueryFile(p, "q.sql", nil)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	q, ok := a.ActiveTab().(*query.Tab)
	if !ok || prod.Status != connection.StatusIdle || !tt.HasText("which is not a SQL connection of") {
		t.Fatalf("the file: tab %v, status %v, %q", ok, prod.Status, tt.Texts())
	}
	testutil.SetCaret(tt, q.Editor, 30)
	q.Run(query.RunStatement)
	tt.Frame()
	if a.frontAlert() == nil || prod.Status != connection.StatusIdle {
		t.Fatalf("ran on a connection the file does not name: status %v", prod.Status)
	}
}

func TestAutosave(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	a.NewQueryTab(cn, "", "SELECT 1;")
	testutil.WaitFor(t, tt, "the editor", func() bool { _, ok := a.ActiveTab().(*query.Tab); return ok })
	q := a.ActiveTab().(*query.Tab)
	q.Editor.Replace(len(q.Editor.Text()), len(q.Editor.Text()), "\nSELECT 2;")
	tt.Frame()
	if disk, _ := os.ReadFile(q.Path); strings.Contains(string(disk), "SELECT 2") {
		t.Fatal("saved while typing")
	}
	testutil.WaitFor(t, tt, "autosave", func() bool {
		disk, _ := os.ReadFile(q.Path)
		return strings.Contains(string(disk), "SELECT 2")
	})
}

func TestAutosaveNeverOverwritesChangedFile(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	a.NewQueryTab(cn, "", "SELECT 1;")
	testutil.WaitFor(t, tt, "the editor", func() bool { _, ok := a.ActiveTab().(*query.Tab); return ok })
	q := a.ActiveTab().(*query.Tab)
	pulled := "-- connection: lite\n\nSELECT 'pulled';"
	os.WriteFile(q.Path, []byte(pulled), 0o644)
	q.Editor.Replace(len(q.Editor.Text()), len(q.Editor.Text()), " -- mine")
	testutil.WaitFor(t, tt, "the conflict", func() bool { return q.DiskConflict != "" })
	if disk, _ := os.ReadFile(q.Path); string(disk) != pulled {
		t.Fatalf("the pulled file was overwritten: %q", disk)
	}
	testutil.Snapshot(t, tt, "editor-conflict")
	if q.CloseReason() == "" {
		t.Fatal("closing would drop the editor's text without asking")
	}
	if err := tt.Click("Reload"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if q.Editor.Text() != pulled || q.DiskConflict != "" {
		t.Fatalf("after using the file: %q %q", q.Editor.Text(), q.DiskConflict)
	}
}

func TestUntouchedEditorFileIsDeleted(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	look := newAppEditor(t, a, tt, cn, "SELECT * FROM t;")
	kept := newAppEditor(t, a, tt, cn, "")
	kept.Editor.Replace(len(kept.Editor.Text()), len(kept.Editor.Text()), "SELECT 'kept';")
	a.closeTab(a.focusedWindow().tabs().Index(widgets.Tab(look)))
	a.closeTab(a.focusedWindow().tabs().Index(widgets.Tab(kept)))
	if _, err := os.Stat(look.Path); err == nil {
		t.Fatal("an untouched editor left its file")
	}
	if disk, err := os.ReadFile(kept.Path); err != nil || !strings.Contains(string(disk), "kept") {
		t.Fatalf("an edited editor lost its file: %v", err)
	}
}

func TestRenameQueryFile(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "SELECT 1;")
	old := q.Path
	a.askRename(p, old)
	if err := a.dialogSlots.renaming.Peek().rename("monthly report"); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(p.Queries, "monthly report.sql")
	if q.Path != want || q.Name != "monthly report.sql" {
		t.Fatalf("editor at %s named %s", q.Path, q.Name)
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("the old file is still there")
	}
	// Renamed, it is kept on close, as a file the user named.
	a.closeTab(0)
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("the renamed file went on close: %v", err)
	}
	// A name in use is refused.
	os.WriteFile(filepath.Join(p.Queries, "taken.sql"), nil, 0o644)
	a.askRename(p, want)
	if err := a.dialogSlots.renaming.Peek().rename("taken"); err == nil {
		t.Fatal("renamed over another file")
	}
}

// A file someone else wrote into is not deleted when its untouched
// editor closes.
func TestUntouchedEditorKeepsOthersContent(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "")
	os.WriteFile(q.Path, []byte("SELECT 'someone else';"), 0o644)
	a.closeTab(0)
	if _, err := os.Stat(q.Path); err != nil {
		t.Fatal("another writer's content was deleted")
	}
}

// Text that could not be saved, as when the file changed on disk, is
// still there after a restart.
func TestConflictedTextSurvivesRestart(t *testing.T) {
	t.Parallel()
	cfgDir := t.TempDir()
	st, _ := store.Open(cfgDir, storetest.MemorySecrets())
	a := startApp(t, st)
	if _, err := a.addProject(newProjectDir(t, "p")); err != nil {
		t.Fatal(err)
	}
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	a.saveProject(a.projects[0])
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "SELECT 1;")
	os.WriteFile(q.Path, []byte("SELECT 'pulled';"), 0o644)
	q.Editor.SetText("SELECT 'mine';")
	testutil.WaitFor(t, tt, "the conflict", func() bool { return q.DiskConflict != "" })
	a.saveWorkspace(true) // as on quit
	b := startApp(t, st)
	r := b.focusedWindow().tabs().At(0).(*query.Tab)
	if r.Editor.Text() != "SELECT 'mine';" || r.Saved != "SELECT 'pulled';" || r.DiskConflict == "" {
		t.Fatalf("restored %q over %q, conflict %q", r.Editor.Text(), r.Saved, r.DiskConflict)
	}
}

// Off, as by default, a connection waits to be asked: an editor restored
// at start stays unconnected, says so, and Run connects it first.
func TestRestoredEditorWaitsToConnect(t *testing.T) {
	t.Parallel()
	a, st := newAppWithProject(t, "p")
	file := writeSQL(t, "x.sqlite", "")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	a.saveProject(a.projects[0])
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	a.NewQueryTab(cn, "", "SELECT 1 AS one;")
	testutil.WaitFor(t, tt, "the editor", func() bool { _, ok := a.ActiveTab().(*query.Tab); return ok })
	a.saveWorkspace(true)

	b := startApp(t, st)
	tt = testutil.NewTester(t, b.viewMain, 1000, 700)
	for range 5 {
		tt.Frame()
	}
	q := b.focusedWindow().tabs().At(0).(*query.Tab)
	if q.Conn.Status != connection.StatusIdle || !hasExact(tt, "Connect") {
		t.Fatalf("restored editor: status %v, %q", q.Conn.Status, tt.Texts())
	}
	testutil.SetCaret(tt, q.Editor, 3)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return resultRows(tt, q, 1) && len(q.Conn.Loading) == 0 })
}

// Duplicate opens a copy of an editor in a new file of its project, with
// its text as it is now, unsaved edits too, on its connection; the copy
// keeps its file when closed untouched.
func TestDuplicateEditor(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	a.saveProject(a.projects[0])
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "SELECT 1;")
	saved := q.Editor.Text()
	q.Editor.Replace(len(q.Editor.Text()), len(q.Editor.Text()), " -- edited")
	a.duplicateQuery(q)
	tt.Frame()
	d, ok := a.ActiveTab().(*query.Tab)
	if !ok || d == q || d.Conn != cn || d.Editor.Text() != q.Editor.Text() || d.Path == q.Path || filepath.Dir(d.Path) != filepath.Dir(q.Path) {
		t.Fatalf("the copy: %+v", d)
	}
	if disk, _ := os.ReadFile(d.Path); string(disk) != q.Editor.Text() {
		t.Fatalf("the copy's file holds %q, want %q", disk, q.Editor.Text())
	}
	if disk, _ := os.ReadFile(q.Path); string(disk) != saved {
		t.Fatalf("the original's file now holds %q", disk)
	}
	// Closed untouched, a copy keeps its file: it may hold the only text.
	a.closeTabOf(d)
	tt.Frame()
	if _, err := os.Stat(d.Path); err != nil {
		t.Fatalf("the copy closed untouched lost its file: %v", err)
	}
	a.duplicateQuery(q)
	tt.Frame()
	d = a.ActiveTab().(*query.Tab)
	// From the tab's menu, the sidebar hidden: it names the file too.
	a.layout.SidebarHidden.Set(true)
	testutil.Settled(t, tt, d.Title())
	if err := tt.RightClick(d.Title()); err != nil {
		t.Fatal(err)
	}
	if err := chooseMenuItem(tt, "Duplicate"); err != nil {
		t.Fatalf("%v: menu %q", err, tt.Menu())
	}
	testutil.WaitFor(t, tt, "the third copy", func() bool { return a.focusedWindow().tabs().Len() == 3 })
	// From the palette.
	for _, it := range a.paletteItems(false) {
		if it.title == "Duplicate Editor" {
			it.run()
		}
	}
	testutil.WaitFor(t, tt, "the fourth copy", func() bool { return a.focusedWindow().tabs().Len() == 4 })
}

// The sidebar's menu of a query file duplicates it too: a file no editor
// has open is copied as it is on disk, on the connection its line names,
// without opening the original.
func TestDuplicateQueryFileFromSidebar(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	a.saveProject(p)
	os.MkdirAll(p.Queries, 0o755)
	text := "-- connection: lite\n\nSELECT 7;"
	os.WriteFile(filepath.Join(p.Queries, "report.sql"), []byte(text), 0o644)
	a.ScanQueries(p, true)
	a.nav.expand(navNode{kind: nodeQueries, projectDir: p.Dir})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	testutil.WaitFor(t, tt, "report.sql listed", func() bool { return tt.HasText("report.sql") })
	if err := tt.RightClick("report.sql"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	if err := chooseMenuItem(tt, "Duplicate"); err != nil {
		t.Fatalf("%v: menu %q", err, tt.Menu())
	}
	testutil.WaitFor(t, tt, "the copy", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	d := a.ActiveTab().(*query.Tab)
	if d.Conn != cn || d.Editor.Text() != text || filepath.Base(d.Path) == "report.sql" {
		t.Fatalf("the copy: %s on %s, %q", d.Path, d.Conn.Config.ID, d.Editor.Text())
	}
}

// Opening a query file shows it at once on the connection its header
// names, without connecting, as a restored editor does: one that asks for
// its password asks when the editor runs, not to open the file.
func TestOpenQueryFileWaitsToConnect(t *testing.T) {
	t.Parallel()
	a, _ := newAppWithProject(t, "p")
	p := a.projects[0]
	addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	addConn(a, db.Config{ID: "uat", Name: "UAT 2", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", AskPassword: true})
	a.saveProject(p)
	os.MkdirAll(p.Queries, 0o755)
	for name, id := range map[string]string{"uat.sql": "uat", "lite.sql": "lite"} {
		os.WriteFile(filepath.Join(p.Queries, name), []byte("-- connection: "+id+"\n\nSELECT 1 AS one;"), 0o644)
	}
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	var q *query.Tab
	for _, name := range []string{"uat.sql", "lite.sql"} {
		a.openQueryFile(p, name, nil)
		tt.Frame()
		var ok bool
		if q, ok = a.ActiveTab().(*query.Tab); !ok || filepath.Base(q.Path) != name {
			t.Fatalf("opening %s: no editor of it, password asked %v", name, a.frontFlow() != nil)
		}
		if q.Conn.Status != connection.StatusIdle || a.frontFlow() != nil {
			t.Fatalf("opening %s: status %v, password asked %v", name, q.Conn.Status, a.frontFlow() != nil)
		}
	}
	// Running connects it.
	testutil.SetCaret(tt, q.Editor, len(q.Editor.Text())-2)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return resultRows(tt, q, 1) && len(q.Conn.Loading) == 0 })
}

// A restored editor opens on the connection its file names, as after a
// pull that changed the header, not on the one it last had.
func TestRestoredEditorFollowsItsHeader(t *testing.T) {
	t.Parallel()
	a, st := newAppWithProject(t, "p")
	alpha := addConn(a, db.Config{ID: "alpha", Name: "alpha", Engine: db.SQLite, Database: ":memory:"})
	addConn(a, db.Config{ID: "beta", Name: "beta", Engine: db.SQLite, Database: ":memory:"})
	a.saveProject(a.projects[0])
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	q := newAppEditor(t, a, tt, alpha, "SELECT 1;")
	a.saveWorkspace(true)
	os.WriteFile(q.Path, []byte("-- connection: beta\n\nSELECT 1;"), 0o644)

	b := startApp(t, st)
	if b.focusedWindow().tabs().Len() != 1 || b.focusedWindow().tabs().At(0).Connection().Config.ID != b.projects[0].Prefix+"beta" {
		t.Fatalf("restored %v", b.focusedWindow().tabs().Tabs())
	}
}
