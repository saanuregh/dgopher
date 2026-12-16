package app

import (
	"slices"
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dashboard"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/query"

	"github.com/egoist/mygo/ui"
)

// The navigator chooses what the tab in front shows, opening the nodes
// above it, and a dashboard's status bar names its panels' connections.
func TestNavigatorFollowsTab(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	a.openSample()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	cn := a.focusedWindow().tabs().At(0).(*query.Tab).Conn
	// Chosen in its own pane: a file among the files, a table in the tree.
	chosen := func(n navNode) bool {
		got, ok := a.nav.paneOf(n).chosen()
		return ok && got == n
	}
	file := navNode{kind: nodeQueryFile, projectDir: cn.Project.Dir, name: "query-1.sql"}
	testutil.WaitFor(t, tt, "the editor's file chosen", func() bool { return chosen(file) })

	key := connection.SchemaKey{Database: "", Schema: "main"}
	testutil.WaitFor(t, tt, "objects", func() bool { return cn.Objects[key] != nil })
	for _, o := range cn.Objects[key] {
		if o.Name == "orders" {
			a.OpenTable(cn, "", o, dataview.PageData)
		}
	}
	orders := navNode{kind: nodeObject, conn: cn.Config.ID, schema: "main", name: "orders"}
	testutil.WaitFor(t, tt, "the table chosen", func() bool { return chosen(orders) })

	// Back to the editor, its file is chosen again.
	tt.Key(ui.Cmd, ui.Key1)
	testutil.WaitFor(t, tt, "the file chosen again", func() bool { return chosen(file) })

	p := cn.Project
	d := &dashboard.Dashboard{Name: "Sales", Panels: []dashboard.Panel{
		{Title: "Orders", Connection: strings.TrimPrefix(cn.Config.ID, p.Prefix), SQL: "SELECT count(*) FROM orders", View: dashboard.ViewValue, Width: 1},
	}}
	path := dashboard.File(p, "", d.Name)
	if _, err := d.Save(path, nil); err != nil {
		t.Fatal(err)
	}
	a.invalidateFileLists()
	a.openDashboard(p, path)
	testutil.WaitFor(t, tt, "the dashboard chosen", func() bool {
		return chosen(dashboardsSection.fileNode(p, "sales.json"))
	})
	if cn.Config.Env != db.Development || tt.HasText("No connection") || !tt.HasText(cn.Config.Env.Label()) {
		t.Fatalf("the status bar does not name the panels' connection: %q", tt.Texts())
	}
}

// An editor's tab shows its file is not saved until the text typed is.
func TestTabShowsUnsaved(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	a.openSample()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	q := a.focusedWindow().tabs().At(0).(*query.Tab)
	a.NewQueryTab(q.Conn, "", "")
	testutil.WaitFor(t, tt, "a second editor", func() bool { return a.focusedWindow().tabs().Len() == 2 })
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if q.Unsaved() {
		t.Fatal("unsaved before typing")
	}
	q.Editor.Replace(len(q.Editor.Text()), len(q.Editor.Text()), "\nSELECT 2;")
	tt.Frame()
	if !q.Unsaved() {
		t.Fatal("typed text not shown unsaved")
	}
	testutil.Snapshot(t, tt, "tab-unsaved")
	testutil.WaitFor(t, tt, "the file saved", func() bool { return !q.Unsaved() })
}

// A new editor's file is listed and chosen as the editor opens, before
// the scan of the queries folder finds it, which the navigator would
// otherwise stop looking for.
func TestNavigatorChoosesNewQueryFile(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	cn := addConn(a, db.Config{ID: "lite", Name: "Lite DB", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	a.nav.expand(navNode{kind: nodeQueries, projectDir: p.Dir})
	newAppEditor(t, a, tt, cn, "SELECT 1")
	a.NewQueryTab(cn, "", "SELECT 2")
	if !slices.Contains(p.Files, "query-2.sql") {
		t.Fatalf("listed as the editor opens: %q", p.Files)
	}
	file := navNode{kind: nodeQueryFile, projectDir: p.Dir, name: "query-2.sql"}
	testutil.WaitFor(t, tt, "the new file chosen", func() bool {
		got, ok := a.nav.paneOf(file).chosen()
		return ok && got == file
	})
}
