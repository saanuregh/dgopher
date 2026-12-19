package app

import (
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/style"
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

// Selected query file rows brighten their right-aligned connection subtitle
// via RowSecondaryColor, and mountNavPane paints active and inactive pane
// selection tints via ChosenRowsTheme and ChosenRowsElsewhereTheme.
func TestSidebarSelectedRowSecondaryContrast(t *testing.T) {
	t.Parallel()
	// Capture the default dark theme and sidebar background so we can verify
	// mountNavPane applies ChosenRowsTheme / ChosenRowsElsewhereTheme tints.
	var darkTh ui.Theme
	var sidebarBg style.Color
	probe := testutil.NewTester(t, func() {
		c := ui.Current()
		widgets.ApplyTheme("")
		ui.Effect(func() {
			darkTh = *c.Theme()
			sidebarBg = widgets.PaletteOf().Sidebar
		})
		ui.Text("probe")
	}, 120, 60)
	probe.SetDark(true)
	probe.Frame()

	a, tt, cn := filterApp(t)
	tt.SetDark(true)
	a.nav.expand(navNode{kind: nodeConn, conn: cn.Config.ID})
	a.nav.expand(navNode{kind: nodeFolder, conn: cn.Config.ID, schema: cn.DefaultSchema})
	tt.Frame()
	tt.Frame()

	if err := tt.Click("cleanup.sql"); err != nil {
		t.Fatal(err)
	}
	tt.MoveTo(ui.Point{X: -1, Y: -1})
	tt.Frame()
	tt.Frame()

	cleanupRow, ok1 := tt.AccessNamed("cleanup.sql shop")
	ordersRow, ok2 := tt.AccessNamed("orders-by-day.sql shop")
	if !ok1 || !ok2 {
		t.Fatalf("missing query file rows: cleanup=%v orders=%v texts=%q", ok1, ok2, tt.Texts())
	}
	cleanupRect := cleanupRow.Bounds
	ordersRect := ordersRow.Bounds

	// The connection name "shop" is right-aligned at the end of each query file row.
	rightBand := func(row ui.Rect) ui.Rect {
		w := min(float32(50), row.W/3)
		return ui.Rect{X: row.X + row.W - w, Y: row.Y, W: w, H: row.H}
	}
	selConn := rightBand(cleanupRect)
	unselConn := rightBand(ordersRect)

	maxLuma := func(img *image.RGBA, r ui.Rect) int {
		best := 0
		for y := int(r.Y); y < int(r.Y+r.H); y++ {
			for x := int(r.X); x < int(r.X+r.W); x++ {
				px := img.RGBAAt(x, y)
				luma := (299*int(px.R) + 587*int(px.G) + 114*int(px.B)) / 1000
				if luma > best {
					best = luma
				}
			}
		}
		return best
	}
	img := tt.Image()
	selLuma := maxLuma(img, selConn)
	unselLuma := maxLuma(img, unselConn)
	if selLuma < unselLuma+20 {
		t.Errorf("selected query file connection label peak luma = %d, unselected = %d: want selected >= unselected+20 (RowSecondaryColor)", selLuma, unselLuma)
	}

	// Verify active and inactive pane selection backgrounds match ChosenRowsTheme
	// and ChosenRowsElsewhereTheme blended over the sidebar background.
	blend := func(bg, fg style.Color) color.RGBA {
		a := float64(fg.A) / 255.0
		return color.RGBA{
			R: uint8(float64(fg.R)*a + float64(bg.R)*(1-a) + 0.5),
			G: uint8(float64(fg.G)*a + float64(bg.G)*(1-a) + 0.5),
			B: uint8(float64(fg.B)*a + float64(bg.B)*(1-a) + 0.5),
			A: 255,
		}
	}
	closeColor := func(got, want color.RGBA, tol int) bool {
		diff := func(a, b uint8) int {
			if a > b {
				return int(a - b)
			}
			return int(b - a)
		}
		return diff(got.R, want.R) <= tol && diff(got.G, want.G) <= tol && diff(got.B, want.B) <= tol
	}

	side, _ := tt.AccessNamed("Navigator")
	sampleX := int(side.Bounds.X) + 8
	activePx := img.RGBAAt(sampleX, int(cleanupRect.Y+cleanupRect.H/2))
	wantActive := blend(sidebarBg, widgets.ChosenRowsTheme(&darkTh).Accent)
	if !closeColor(activePx, wantActive, 4) {
		t.Errorf("active nav pane selection pixel = %+v, want ChosenRowsTheme tint %+v", activePx, wantActive)
	}

	// An inactive window dims the active pane's selection to ChosenRowsTheme.InactiveAccent
	// (calibrated 0.14 alpha rather than the old 0.24 alpha).
	tt.SetWindowActive(false)
	tt.Frame()
	tt.Frame()
	inactiveWinPx := tt.Image().RGBAAt(sampleX, int(cleanupRect.Y+cleanupRect.H/2))
	wantInactiveWin := blend(sidebarBg, widgets.ChosenRowsTheme(&darkTh).InactiveAccent)
	if !closeColor(inactiveWinPx, wantInactiveWin, 4) {
		t.Errorf("inactive-window nav pane selection pixel = %+v, want ChosenRowsTheme.InactiveAccent tint %+v", inactiveWinPx, wantInactiveWin)
	}

	// Moving selection to the database tree flips inFilesSig to false so the
	// database tree gets ChosenRowsTheme and Project files gets ChosenRowsElsewhereTheme.
	tt.SetWindowActive(true)
	if err := tt.Click("customers"); err != nil {
		t.Fatal(err)
	}
	tt.MoveTo(ui.Point{X: -1, Y: -1})
	tt.Frame()
	tt.Frame()
	if a.nav.inFilesSig.Peek() {
		t.Error("inFilesSig stayed true after focusing Navigator tree")
	}
	customersRect, ok := tt.Find("customers")
	if !ok {
		t.Fatalf("customers not found; texts=%q", tt.Texts())
	}
	tablePx := tt.Image().RGBAAt(sampleX, int(customersRect.Y+customersRect.H/2))
	if !closeColor(tablePx, wantActive, 4) {
		t.Errorf("active Navigator tree selection pixel = %+v, want ChosenRowsTheme tint %+v", tablePx, wantActive)
	}
	if filePx := tt.Image().RGBAAt(sampleX, int(cleanupRect.Y+cleanupRect.H/2)); closeColor(filePx, wantActive, 4) {
		t.Errorf("unfocused Project files row kept active accent tint %+v", filePx)
	}
}
