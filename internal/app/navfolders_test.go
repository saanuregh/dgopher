package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// folderApp is an app of one project with connections named names, and
// the tester drawing it.
func folderApp(t *testing.T, names ...string) (*App, *ui.Tester, *project.Project, []*connection.Conn) {
	t.Helper()
	a := newBareApp(t)
	p, err := a.addProject(newProjectDir(t, "shop"))
	if err != nil {
		t.Fatal(err)
	}
	var conns []*connection.Conn
	for _, name := range names {
		conns = append(conns, a.addConn(p, db.Config{Name: name, Engine: db.SQLite, Database: ":memory:"}))
	}
	tt := testutil.NewTester(t, a.viewMain, 1200, 760)
	tt.Frame()
	return a, tt, p, conns
}

// navLabels are the navigator's rows as their kinds and names, in order.
func navLabels(a *App) []string {
	var out []string
	for i := range a.nav.tree.Rows() {
		n := a.nav.tree.Item(i)
		switch n.kind {
		case nodeConnFolder:
			out = append(out, "folder "+n.name)
		case nodeConn:
			out = append(out, "conn "+a.connByID(n.conn).Config.Name)
		}
	}
	return out
}

func projectFile(t *testing.T, p *project.Project) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.Dir, project.File))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func chooseOn(t *testing.T, tt *ui.Tester, row string, item ...string) {
	t.Helper()
	if err := tt.RightClick(row); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	if err := chooseMenuItem(tt, item...); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	tt.Frame()
}

// Folders are made, filled, renamed and deleted from the navigator's
// menus, and kept in dgopher.json; a connection is never deleted with
// its folder.
func TestConnectionFolders(t *testing.T) {
	t.Parallel()
	a, tt, p, conns := folderApp(t, "zeta", "Alpha", "mid")
	zeta, alpha := conns[0], conns[1]
	if got := navLabels(a); !slices.Equal(got, []string{"conn Alpha", "conn mid", "conn zeta"}) {
		t.Fatalf("top level by name: %q", got)
	}

	// From the project's name: its connections have no heading of their own.
	chooseOn(t, tt, a.projectLabel(p), "New Folder…")
	if r := a.dialogSlots.renaming.Peek(); r == nil || r.action != "Create" {
		t.Fatalf("no new folder form: %+v", r)
	}
	for _, bad := range []string{" ", "a/b"} {
		if err := a.dialogSlots.renaming.Peek().rename(bad); err == nil {
			t.Errorf("folder %q was made", bad)
		}
	}
	if err := a.dialogSlots.renaming.Peek().rename("Prod"); err != nil {
		t.Fatal(err)
	}
	a.dialogSlots.renaming.Clear()
	a.askNewFolder(p, "", nil)
	if err := a.dialogSlots.renaming.Peek().rename("prod"); err == nil {
		t.Error("a second Prod, by case, was made")
	}
	a.dialogSlots.renaming.Clear()
	tt.Frame()
	if got := navLabels(a); !slices.Equal(got, []string{"folder Prod", "conn Alpha", "conn mid", "conn zeta"}) {
		t.Fatalf("folders first: %q", got)
	}

	chooseOn(t, tt, "Prod", "New Folder…")
	if err := a.dialogSlots.renaming.Peek().rename("EU"); err != nil {
		t.Fatal(err)
	}
	a.dialogSlots.renaming.Clear()
	tt.Frame()
	chooseOn(t, tt, "zeta", "Move to Folder", "Prod/EU")
	if zeta.Config.Folder != "Prod/EU" {
		t.Fatalf("moved to %q", zeta.Config.Folder)
	}
	// New Folder… on a connection makes it beside it, and moves it in.
	chooseOn(t, tt, "Alpha", "New Folder…")
	if err := a.dialogSlots.renaming.Peek().rename("Mine"); err != nil {
		t.Fatal(err)
	}
	a.dialogSlots.renaming.Clear()
	if alpha.Config.Folder != "Mine" {
		t.Fatalf("Alpha in %q", alpha.Config.Folder)
	}
	tt.Frame()
	if got := navLabels(a); !slices.Equal(got, []string{"folder Mine", "conn Alpha", "folder Prod", "folder Prod/EU", "conn zeta", "conn mid"}) {
		t.Fatalf("tree: %q", got)
	}
	testutil.Snapshot(t, tt, "connection-folders")
	file := projectFile(t, p)
	for _, want := range []string{`"folder": "Prod/EU"`, `"Prod/EU": {}`, `"Mine": {}`} {
		if !strings.Contains(file, want) {
			t.Errorf("the file lacks %s:\n%s", want, file)
		}
	}

	chooseOn(t, tt, "Prod", "Rename…")
	if err := a.dialogSlots.renaming.Peek().rename("Live"); err != nil {
		t.Fatal(err)
	}
	a.dialogSlots.renaming.Clear()
	if zeta.Config.Folder != "Live/EU" || !slices.Equal(p.Folders, []string{"Live", "Live/EU", "Mine"}) {
		t.Fatalf("renamed: zeta in %q, folders %q", zeta.Config.Folder, p.Folders)
	}
	if file := projectFile(t, p); strings.Contains(file, "Prod") {
		t.Errorf("the file keeps Prod:\n%s", file)
	}

	// Deleted, with its subfolder; its connections go to its parent.
	tt.Frame()
	chooseOn(t, tt, "Live", "Delete…")
	if a.closing.Peek() == nil || !strings.Contains(a.closing.Peek().reason, "will not be deleted") {
		t.Fatalf("no question: %+v", a.closing.Peek())
	}
	a.closing.Peek().onClose()
	a.closing.Clear()
	if zeta.Config.Folder != "" || !slices.Equal(p.Folders, []string{"Mine"}) || len(a.projectConns(p)) != 3 {
		t.Fatalf("deleted: zeta in %q, folders %q, %d connections", zeta.Config.Folder, p.Folders, len(a.projectConns(p)))
	}

	// A save refused by a changed file leaves the folders as they were.
	os.WriteFile(filepath.Join(p.Dir, project.File), []byte(projectFile(t, p)+" "), 0o644)
	a.moveConnsToFolder(p, []string{zeta.Config.ID}, "Mine")
	if zeta.Config.Folder != "" {
		t.Errorf("moved though not saved: %q", zeta.Config.Folder)
	}
	a.askNewFolder(p, "", nil)
	if err := a.dialogSlots.renaming.Peek().rename("Other"); err == nil || slices.Contains(p.Folders, "Other") {
		t.Errorf("made though not saved: %v, %q", err, p.Folders)
	}
}

// A folder is muted until a connection in it, at any depth, is
// connected.
func TestConnectionFolderConnected(t *testing.T) {
	t.Parallel()
	a, _, p, conns := folderApp(t, "deep")
	p.Folders = []string{"A", "A/B"}
	conns[0].Config.Folder = "A/B"
	if a.folderConnected(p, "A") {
		t.Fatal("connected while idle")
	}
	conns[0].Status = connection.StatusConnected
	if !a.folderConnected(p, "A") || !a.folderConnected(p, "A/B") {
		t.Fatal("not connected")
	}
}

// Connections and folders are dragged onto folders and onto the
// Connections section; never into another project, nor a folder into
// itself.
func TestDragConnectionToFolder(t *testing.T) {
	t.Parallel()
	a, tt, p, conns := folderApp(t, "orders")
	cn := conns[0]
	other, err := a.addProject(newProjectDir(t, "else"))
	if err != nil {
		t.Fatal(err)
	}
	other.Folders = []string{"Theirs"}
	p.Folders = []string{"Live", "Live/EU", "Mine"}
	a.saveProject(p)
	a.saveProject(other)
	a.nav.expand(navNode{kind: nodeProject, projectDir: p.Dir})
	a.nav.expand(navNode{kind: nodeProject, projectDir: other.Dir})
	a.nav.expand(navNode{kind: nodeConnections, projectDir: other.Dir})
	a.expandFolder(p, "Live/EU")
	tt.Frame()

	dragTo(t, tt, "orders", "Mine")
	if cn.Config.Folder != "Mine" {
		t.Fatalf("dropped on Mine: %q", cn.Config.Folder)
	}
	if !strings.Contains(projectFile(t, p), `"folder": "Mine"`) {
		t.Errorf("not saved:\n%s", projectFile(t, p))
	}
	dragTo(t, tt, "orders", "Theirs")
	if cn.Config.Folder != "Mine" || cn.Project != p {
		t.Fatalf("dropped in another project: %q", cn.Config.Folder)
	}
	// A folder goes into another, with what it holds.
	dragTo(t, tt, "Mine", "EU")
	if cn.Config.Folder != "Live/EU/Mine" || !slices.Contains(p.Folders, "Live/EU/Mine") || slices.Contains(p.Folders, "Mine") {
		t.Fatalf("folder moved: %q, folders %q", cn.Config.Folder, p.Folders)
	}
	if !slices.Contains(navLabels(a), "conn orders") {
		t.Fatalf("the folder moved closed: %q", navLabels(a))
	}
	// Not into itself, nor a folder in it.
	dragTo(t, tt, "Live", "EU")
	if !slices.Equal(p.Folders, []string{"Live", "Live/EU", "Live/EU/Mine"}) {
		t.Fatalf("moved into itself: %q", p.Folders)
	}
	// The project's name takes it to the top level: its row in the
	// database tree, under the files' pane, which shows the name too.
	tree, _ := tt.AccessNamed("Navigator")
	for i := range a.nav.tree.Rows() {
		if a.nav.tree.Item(i) == (navNode{kind: nodeProject, projectDir: p.Dir}) {
			dragToPoint(t, tt, "orders", tree.Bounds.X+tree.Bounds.W/2, tree.Bounds.Y+(float32(i)+0.5)*navRowHeight)
		}
	}
	if cn.Config.Folder != "" {
		t.Fatalf("dropped on the project's name: %q", cn.Config.Folder)
	}
}

// The connection form chooses a connection's folder: preset from the
// folder a new one is made in, reset when its project changes.
func TestConnectionFormFolder(t *testing.T) {
	t.Parallel()
	a, tt, p, conns := folderApp(t, "lite")
	cn := conns[0]
	p.Folders = []string{"Prod"}
	a.saveProject(p)

	a.openConnForm(cn)
	tt.Frame()
	if !tt.HasText("Folder") {
		t.Fatalf("no Folder field: %q", tt.Texts())
	}
	tall := testutil.NewTester(t, a.viewMain, 1200, 1000)
	tall.Frame()
	tall.Advance(time.Second) // the dialog comes in
	testutil.Snapshot(t, tall, "connection-form-folder")
	a.dialogSlots.connForm.Peek().cfg.Folder = "Prod"
	a.dialogSlots.connForm.Peek().saveConnForm(a, false)
	if cn.Config.Folder != "Prod" || !strings.Contains(projectFile(t, p), `"folder": "Prod"`) {
		t.Fatalf("saved in %q:\n%s", cn.Config.Folder, projectFile(t, p))
	}
	a.dialogSlots.connForm.Clear()

	a.newConnIn(p, "Prod")
	if f := a.dialogSlots.connForm.Peek(); f == nil || f.cfg.Folder != "Prod" {
		t.Fatalf("new connection form: %+v", f)
	}
	other, err := a.addProject(newProjectDir(t, "else"))
	if err != nil {
		t.Fatal(err)
	}
	a.dialogSlots.connForm.Peek().project = other
	tt.Frame()
	if a.dialogSlots.connForm.Peek().cfg.Folder != "" {
		t.Errorf("kept Prod in another project: %q", a.dialogSlots.connForm.Peek().cfg.Folder)
	}
}

// A press on a row's button that moves a little still clicks it, though
// the rows drag.
func TestNavigatorButtonClicksThoughRowsDrag(t *testing.T) {
	t.Parallel()
	a, tt, _, _ := folderApp(t, "orders")
	r, ok := tt.Find("New Connection…")
	if !ok {
		t.Fatalf("no button: %q", tt.Texts())
	}
	x, y := float32(r.X+r.W/2), float32(r.Y+r.H/2)
	tt.MoveTo(ui.Point{X: x, Y: y})
	tt.Frame()
	tt.Press(ui.Point{X: x, Y: y}, 0)
	tt.MoveTo(ui.Point{X: x + 3, Y: y + 3})
	tt.MoveTo(ui.Point{X: x + 6, Y: y + 5})
	tt.Release(ui.Point{X: x + 6, Y: y + 5})
	tt.Frame()
	if a.dialogSlots.connForm.Peek() == nil {
		t.Fatal("the button did not click")
	}
}

// A double-click on a folder opens it, and another closes it, as on the
// project's sections, and a click chooses a connection: rows that drag
// keep their clicks.
func TestDoubleClickFolder(t *testing.T) {
	t.Parallel()
	a, tt, p, conns := folderApp(t, "zeta")
	a.moveConnsToFolder(p, []string{conns[0].Config.ID}, "Prod")
	folder := navNode{kind: nodeConnFolder, projectDir: p.Dir, name: "Prod"}
	a.nav.tree.open.Delete(folder)
	tt.Frame()
	doubleClick := func() {
		t.Helper()
		r, ok := tt.Find("Prod")
		if !ok {
			t.Fatalf("no Prod row: %q", tt.Texts())
		}
		p := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
		tt.ClickCount(p, 1)
		tt.ClickCount(p, 2)
		tt.Frame()
		tt.Frame()
	}
	doubleClick()
	if !a.nav.tree.open.PeekHas(folder) {
		t.Fatalf("double-click did not open the folder: %q", navLabels(a))
	}
	// A connection's row, which drags too, is chosen by a click.
	tt.Advance(time.Second)
	if err := tt.Click("zeta"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if n := a.nav.tree.sel.Peek(); a.nav.tree.indexOf(n) < 0 || n.kind != nodeConn {
		t.Fatalf("a click on zeta chose %+v", n)
	}
	tt.Advance(time.Second) // a click then is not the first's third
	doubleClick()
	if a.nav.tree.open.PeekHas(folder) {
		t.Fatalf("double-click did not close the folder: %q", navLabels(a))
	}
}
