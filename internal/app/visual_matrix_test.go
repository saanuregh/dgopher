package app

import (
	"math"
	"slices"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// TestVisualMatrixThemesZoomHighContrast renders real workspace screens
// (pinned grid columns, modified cell bar, Production connection sheet)
// across all 5 built-in themes, High Contrast light/dark, 125% window zoom,
// and 1.25x OS TextScale, checking layout invariants and emitting PNG
// snapshots when DGOPHER_SNAPSHOTS is set.
func TestVisualMatrixThemesZoomHighContrast(t *testing.T) {
	t.Cleanup(func() { widgets.UseTheme(nil) })

	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)

	a.openSample()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	cn := a.focusedWindow().tabs().At(0).(*query.Tab).Conn
	testutil.WaitFor(t, tt, "objects", func() bool { return cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] != nil })
	var ordersObj db.Object
	for _, o := range cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] {
		if o.Name == "orders" {
			ordersObj = o
			break
		}
	}
	if ordersObj.Name == "" {
		t.Fatal("sample database missing orders table")
	}
	a.OpenTable(cn, "", ordersObj, dataview.PageData)
	testutil.WaitFor(t, tt, "orders rows", func() bool { return testutil.HasTextContaining(tt, "rows loaded") })

	// Pin the id column via the header context menu and stage one edited cell
	// so the matrix captures both pinned-column indicator styling and
	// pending-change bar contrast.
	idHdr, ok := tt.Find("id")
	if !ok {
		t.Fatalf("missing id column header: %q", tt.Texts())
	}
	tt.RightClickAt(ui.Point{X: idHdr.X + idHdr.W/2, Y: idHdr.Y + idHdr.H/2})
	tt.Frame()
	if err := tt.Click("Pin Column"); err != nil {
		t.Fatalf("pin id column: %v", err)
	}
	tt.Frame()
	statusHdr, ok := tt.Find("status")
	if !ok {
		t.Fatalf("missing status column header: %q", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: statusHdr.X + 10, Y: statusHdr.Y + statusHdr.H + 12})
	tt.Key(0, ui.KeyF2)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("shipped")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	variants := []struct {
		slug  string
		theme string
		dark  bool
		prefs ui.Preferences
		zoom  float32
	}{
		{"light", "light", false, ui.Preferences{TextScale: 1}, 0},
		{"dark", "dark", true, ui.Preferences{TextScale: 1}, 0},
		{"nord", "Nord", true, ui.Preferences{TextScale: 1}, 0},
		{"dracula", "Dracula", true, ui.Preferences{TextScale: 1}, 0},
		{"solarized-light", "Solarized Light", false, ui.Preferences{TextScale: 1}, 0},
		{"hc-light", "light", false, ui.Preferences{HighContrast: true, TextScale: 1}, 0},
		{"hc-dark", "dark", true, ui.Preferences{HighContrast: true, TextScale: 1}, 0},
		{"zoom-125", "light", false, ui.Preferences{TextScale: 1}, 1.25},
		{"textscale-125", "light", false, ui.Preferences{TextScale: 1.25}, 0},
	}

	applyMatrixTheme := func(name string, dark bool) {
		if i := slices.IndexFunc(widgets.BuiltinThemes, func(th widgets.Theme) bool { return th.Name == name }); i >= 0 {
			th := widgets.BuiltinThemes[i]
			widgets.UseTheme(&th)
		} else {
			widgets.UseTheme(nil)
		}
		tt.SetDark(dark)
	}

	// Register a Production connection once so we can inspect its EnvBand in
	// the connection sheet across themes without touching a live server.
	prod := addConn(a, db.Config{
		ID: "prod-pg", Name: "prod-primary", Engine: db.Postgres,
		Host: "db.prod.internal", Port: 5432, User: "readonly", Database: "app", Env: db.Production,
	})

	for _, v := range variants {
		applyMatrixTheme(v.theme, v.dark)
		tt.SetPreferences(v.prefs)
		a.layout.Zoom.Set(v.zoom)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()

		// Statusbar hairline parity between sidebar memory footer and workspace statusbar.
		mem, okM := tt.AccessNamed("Memory used")
		env, okE := tt.Find("Development")
		if !okM || !okE {
			t.Fatalf("%s: missing footer/statusbar nodes (mem=%v env=%v)", v.slug, okM, okE)
		}
		memMid := mem.Bounds.Y + mem.Bounds.H/2
		envMid := env.Y + env.H/2
		if math.Abs(float64(memMid-envMid)) > 4 {
			t.Fatalf("%s: sidebar footer and workspace statusbar vertically misaligned: memMid=%v envMid=%v", v.slug, memMid, envMid)
		}

		// Verify 125% zoom reset chip shows in the titlebar and statusbar count text stays single-line.
		if v.zoom == 1.25 {
			if !tt.HasExactText("125%") {
				t.Fatalf("%s: missing 125%% zoom reset button in titlebar: %q", v.slug, tt.Texts())
			}
			if rc, ok := tt.Find("500 rows loaded"); !ok {
				t.Fatalf("%s: missing row count text", v.slug)
			} else if rc.H > 24 {
				t.Fatalf("%s: row count wrapped to multiple lines at 125%% zoom: H=%v", v.slug, rc.H)
			}
		}

		testutil.Snapshot(t, tt, "matrix-table-"+v.slug)

		// Capture Production connection sheet with EnvBand for key themes.
		if v.slug == "nord" || v.slug == "dracula" || v.slug == "solarized-light" || v.slug == "hc-dark" || v.slug == "textscale-125" {
			a.openConnForm(prod)
			tt.Frame()
			tt.Advance(400 * time.Millisecond)
			tt.Frame()
			if !tt.HasText("Production") {
				t.Fatalf("%s: Production EnvBand missing in connection sheet: %q", v.slug, tt.Texts())
			}
			testutil.Snapshot(t, tt, "matrix-connform-prod-"+v.slug)
			a.dialogSlots.connForm.Clear()
			tt.Frame()
		}
	}

	// Verify clicking the 125% titlebar zoom button resets zoom to 100%.
	applyMatrixTheme("light", false)
	tt.SetPreferences(ui.Preferences{TextScale: 1})
	a.layout.Zoom.Set(1.25)
	tt.Frame()
	if err := tt.Click("125%"); err != nil {
		t.Fatalf("click 125%% zoom reset: %v", err)
	}
	tt.Frame()
	if got := a.layout.Zoom.Peek(); got != 1 && got != 0 {
		t.Fatalf("zoom after clicking 125%% reset = %v, want 1 (100%%)", got)
	}
	if tt.HasExactText("125%") {
		t.Fatalf("125%% zoom button stayed visible after reset: %q", tt.Texts())
	}

	// Capture a Staging query tab with wide numeric+text results, Explain split
	// button, RunsOn badge, and selected connection badge in dark and light.
	cn.Config.Env = db.Staging
	cn.Changed()
	a.connsVer.Set(a.connsVer.Peek() + 1)
	qt := a.focusedWindow().tabs().At(0).(*query.Tab)
	a.focusedWindow().tabs().Select(qt)
	qt.Editor.SetText(`SELECT
  printf('01a1d451-12f4-7142-a029-%012d', o.id) AS order_id,
  0 AS slice_number,
  'bkzrd' AS broker,
  10000000 + o.id AS cycle_id,
  printf('QSwGXL%02d', o.id % 100) AS node_id,
  221900 + o.id AS scrip_code,
  -65 AS quantity,
  'nrml' AS product_type,
  0 AS margin,
  25139250 AS underlying,
  o.ordered_at AS created_at,
  o.status AS status
FROM orders o LIMIT 15;`)
	qt.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "staging query rows", func() bool { return testutil.HasTextContaining(tt, "10000001") })
	a.nav.tree.sel.Set(navNode{kind: nodeConn, conn: cn.Config.ID})
	for _, m := range []struct {
		slug string
		dark bool
	}{{"dark", true}, {"light", false}} {
		applyMatrixTheme(m.slug, m.dark)
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
		testutil.Snapshot(t, tt, "matrix-query-staging-"+m.slug)
	}
}
