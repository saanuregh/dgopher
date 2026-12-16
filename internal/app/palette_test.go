package app

import (
	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/lists"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dashboard"
	"dgopher/internal/ui/query"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The palette offers the tab's own commands first, each with its key,
// and runs them as the key would.
func TestPaletteTabCommands(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	q := query.New(a, cn, "", "q", "SELECT 1 AS one;")
	a.AddTab(q)
	tt.Frame()

	a.openPalette(false)
	tt.Frame()
	if first := a.dialogSlots.palette.Peek().shown[0]; first.title != "Run Statement" || first.key != keymap.Run {
		t.Fatalf("the first command is %+v", first)
	}
	if !tt.HasText(keymap.First(keymap.Run)) {
		t.Fatalf("the palette shows no key of Run: %q", tt.Texts())
	}
	titles := func() []string {
		return lists.Map(a.dialogSlots.palette.Peek().items, func(it paletteItem) string { return it.title })
	}
	if slices.Contains(titles(), "Commit") || slices.Contains(titles(), "Refresh Rows") {
		t.Fatalf("commands of a transaction or rows not there: %q", titles())
	}
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the result", func() bool { return resultRows(tt, q, 1) })

	// The result's commands follow.
	a.openPalette(false)
	tt.Frame()
	if !slices.Contains(titles(), "Refresh Rows") || !slices.Contains(titles(), "Show Chart") {
		t.Fatalf("no commands of the result: %q", titles())
	}
	a.dialogSlots.palette.Peek().query.Set("show chart")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	a.openPalette(false)
	tt.Frame()
	if !slices.Contains(titles(), "Hide Chart") {
		t.Fatalf("Show Chart did not show it: %q", titles())
	}
	a.dialogSlots.palette.Clear()
}

// ⌘P offers the projects' query files, those added since the palette
// opened too, and opens one in its editor.
func TestPaletteQueryFiles(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	p := a.projects[0]
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	if err := os.MkdirAll(p.Queries, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Queries, "daily.sql"), []byte("-- connection: lite\nSELECT 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.Scanned = time.Time{} // as long after the last scan as a rescan needs

	a.openPalette(true)
	a.dialogSlots.palette.Peek().query.Set("daily")
	testutil.WaitFor(t, tt, "the file offered", func() bool {
		p := a.dialogSlots.palette.Peek()
		return len(p.shown) > 0 && p.shown[0].title == "daily.sql"
	})
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "its editor", func() bool {
		q, ok := a.ActiveTab().(*query.Tab)
		return ok && q.Path == filepath.Join(p.Queries, "daily.sql")
	})
}

// The palette opens the dashboard chosen, not what a data model listed
// after it holds at its place.
func TestPaletteOpensItsDashboard(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	p := a.projects[0]
	path := dashboard.File(p, "", "terst")
	if _, err := (&dashboard.Dashboard{Name: "terst", Panels: []dashboard.Panel{}}).Save(path, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := (&datamodel.Model{Name: "mkt", Engine: db.Postgres}).Save(datamodel.File(p, "", "mkt"), nil); err != nil {
		t.Fatal(err)
	}
	a.invalidateFileLists()
	a.openPalette(false)
	a.dialogSlots.palette.Peek().query.Set("terst")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if d, ok := a.ActiveTab().(*dashboard.Tab); !ok || d.Path != path {
		t.Fatalf("opened %v", a.ActiveTab())
	}
}

// The palette acts on the current connection: connect, edit, duplicate,
// delete, back up, restore, import.
func TestPaletteConnectionCommands(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := writeSQL(t, "p.sqlite", "")
	addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	a.openPalette(false)
	titles := lists.Map(a.dialogSlots.palette.Peek().items, func(it paletteItem) string { return it.title })
	for _, want := range []string{"Connect", "Edit Connection…", "Duplicate Connection", "Delete Connection…", "Back Up…", "Restore…", "Import File as New Table…"} {
		if !slices.Contains(titles, want) {
			t.Errorf("no %q in %q", want, titles)
		}
	}
	for _, it := range a.dialogSlots.palette.Peek().items {
		if it.title == "Edit Connection…" {
			it.run()
		}
	}
	if f := a.dialogSlots.connForm.Peek(); f == nil || !f.open.Peek() || f.editing == nil {
		t.Fatal("Edit Connection opened no form")
	}
}
