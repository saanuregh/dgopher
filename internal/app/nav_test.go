package app

import (
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/query"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The tree goes no deeper than it needs: one project shows its sections,
// its name above them, and a database of one schema its folders, the
// schema named on its row.
func TestNavigatorShallow(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	a.openSample()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	cn := a.focusedWindow().tabs().At(0).(*query.Tab).Conn
	conn := navNode{kind: nodeConn, conn: cn.Config.ID}
	a.nav.expand(conn)
	testutil.WaitFor(t, tt, "the schema's folders", func() bool {
		kids := a.navChildren(conn)
		return len(kids) > 0 && kids[0].kind == nodeFolder && kids[0].schema == "main"
	})
	// The one project's connections are under the tree's one heading,
	// and its files' sections are those of the pane under it.
	if roots, files := a.navRoots(), a.navFileRoots(); len(roots) != 1 || roots[0].kind != nodeConnections || files[0].kind != nodeQueries {
		t.Fatalf("roots %v, files %v", roots, files)
	}
	if !tt.HasText("main") || !tt.HasText(a.projectLabel(a.projects[0])) {
		t.Fatalf("the schema or the project is not named: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "navigator-shallow")

	if _, err := a.addProject(newProjectDir(t, "second")); err != nil {
		t.Fatal(err)
	}
	if roots, files := a.navRoots(), a.navFileRoots(); len(roots) != 2 || roots[0].kind != nodeProject || len(files) != 2 || !files[0].files {
		t.Fatalf("with two projects, roots %v, files %v", roots, files)
	}
}

// A note of the navigator, as "No connections yet", is never chosen: the
// choice goes past it the way it moves, and a click on it leaves the
// choice where it was.
func TestNavigatorSkipsNotes(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	filesOfEveryKind(t, a)
	tt := testutil.NewTester(t, a.viewMain, 1000, 400)
	tt.Frame()
	files := a.nav.panes()[1]
	chosen := func() navNode {
		n, _ := files.chosen()
		return n
	}
	dir := a.projects[0].Dir
	// Queries is open, over its note that there are no files yet.
	if err := tt.Click("Queries"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if got := chosen(); got != (navNode{kind: nodeDashboards, projectDir: dir}) {
		t.Fatalf("down from Queries chose %+v", got)
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if got := chosen(); got != (navNode{kind: nodeQueries, projectDir: dir}) {
		t.Fatalf("up from Dashboards chose %+v", got)
	}
	// In the database tree, whose only row is a note.
	if err := tt.Click("No connections yet"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got, ok := a.nav.panes()[0].chosen(); ok && got.kind == nodeInfo {
		t.Fatalf("a click chose the note")
	}
}

// F4 on a connection in the navigator edits it; Delete asks to delete it.
func TestNavigatorConnectionKeys(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := writeSQL(t, "n.sqlite", "")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	node := navNode{kind: nodeConn, conn: cn.Config.ID}
	testutil.WaitFor(t, tt, "the connection row", func() bool {
		for i := range a.nav.tree.Rows() {
			if a.nav.tree.Item(i) == node {
				a.nav.tree.selectIndex(i)
				return true
			}
		}
		return false
	})
	a.focusedWindow().requestFocus(host.FocusNav)
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyF4)
	testutil.WaitFor(t, tt, "the form", func() bool {
		f := a.dialogSlots.connForm.Peek()
		return f != nil && f.open.Peek() && f.editing == cn
	})
	a.dialogSlots.connForm.Peek().open.Set(false)
	tt.Frame()
	a.focusedWindow().requestFocus(host.FocusNav)
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyDelete)
	testutil.WaitFor(t, tt, "the question", func() bool { return a.closing.Peek() != nil && a.closing.Peek().title == "Delete lite?" })
}
