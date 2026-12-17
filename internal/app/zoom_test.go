package app

import (
	"math"
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/keymap"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"

	"github.com/egoist/mygo/ui"
)

// ⌘= and ⌘- zoom the whole window, the sidebar with the rest, a step at a
// time, and ⌘0 puts it back; the zoom is kept in the layout.
func TestWindowZoom(t *testing.T) {
	t.Parallel()
	a, tt, _ := filterApp(t)
	height := func() float32 {
		t.Helper()
		tt.Frame()
		tt.Frame()
		r, ok := tt.Find("Filter the navigator")
		if !ok {
			t.Fatalf("the sidebar's filter does not show: %q", tt.Texts())
		}
		return r.H
	}
	actual := height()
	tt.Key(ui.Cmd, ui.KeyEqual)
	tt.Key(ui.Cmd, ui.KeyEqual)
	if got := height(); a.layout.Zoom.Peek() != 1.25 || math.Abs(float64(got/actual-1.25)) > 0.02 {
		t.Fatalf("after ⌘= twice the zoom is %v and the sidebar's filter %v high, was %v: want 1.25 of it", a.layout.Zoom.Peek(), got, actual)
	}
	tt.Key(ui.Cmd, ui.KeyMinus)
	tt.Key(ui.Cmd, ui.KeyMinus)
	tt.Key(ui.Cmd, ui.KeyMinus)
	if got := height(); a.layout.Zoom.Peek() != 0.9 || got >= actual {
		t.Fatalf("after ⌘- three times the zoom is %v and the filter %v high, was %v", a.layout.Zoom.Peek(), got, actual)
	}
	tt.Key(ui.Cmd, ui.Key0)
	if got := height(); a.layout.Zoom.Peek() != 1 || got != actual {
		t.Fatalf("after ⌘0 the zoom is %v and the filter %v high, was %v", a.layout.Zoom.Peek(), got, actual)
	}
	// The steps end, and a zoom between two goes to the next one.
	for range 40 {
		a.menuAction(keymap.ZoomIn)()
	}
	if a.layout.Zoom.Peek() != 3 {
		t.Errorf("zoomed in as far as it goes, the zoom is %v, want 3", a.layout.Zoom.Peek())
	}
	a.layout.Zoom.Set(1.2)
	a.menuAction(keymap.ZoomIn)()
	if a.layout.Zoom.Peek() != 1.25 {
		t.Errorf("a step in from 1.2 is %v, want 1.25", a.layout.Zoom.Peek())
	}
	a.layout.Zoom.Set(1.2)
	a.menuAction(keymap.ZoomOut)()
	if a.layout.Zoom.Peek() != 1.1 {
		t.Errorf("a step out from 1.2 is %v, want 1.1", a.layout.Zoom.Peek())
	}
}

// The keys zoom the window from a grid too, which had them for its text,
// and a pinch zooms it over the sidebar as over an editor.
func TestWindowZoomFromAGridAndByAPinch(t *testing.T) {
	t.Parallel()
	a, tt, cn := filterApp(t)
	for _, o := range cn.Objects[connection.SchemaKey{Schema: cn.DefaultSchema}] {
		if o.Name == "orders" {
			a.OpenTable(cn, "", o, dataview.PageData)
		}
	}
	testutil.WaitFor(t, tt, "the table's grid", func() bool { _, ok := tt.Find("Filter rows"); return ok })
	grid, _ := tt.AccessNamed("Results")
	tt.ClickAt(ui.Point{X: grid.Bounds.X + grid.Bounds.W/2, Y: grid.Bounds.Y + grid.Bounds.H/2})
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEqual)
	tt.Frame()
	if a.layout.Zoom.Peek() != 1.1 {
		t.Fatalf("⌘= with the grid in focus left the zoom %v, want 1.1", a.layout.Zoom.Peek())
	}
	a.layout.Zoom.Set(1)
	tt.Frame()
	side, _ := tt.AccessNamed("Navigator")
	p := ui.Point{X: side.Bounds.X + side.Bounds.W/2, Y: side.Bounds.Y + side.Bounds.H/2}
	tt.MoveTo(p)
	tt.Pinch(p, 1.3)
	tt.Frame()
	if a.layout.Zoom.Peek() != 1.1 {
		t.Errorf("a pinch out over the sidebar left the zoom %v, want 1.1", a.layout.Zoom.Peek())
	}
	grid, _ = tt.AccessNamed("Results")
	p = ui.Point{X: grid.Bounds.X + grid.Bounds.W/2, Y: grid.Bounds.Y + grid.Bounds.H/2}
	tt.MoveTo(p)
	tt.Pinch(p, 0.7)
	tt.Frame()
	if a.layout.Zoom.Peek() != 1 {
		t.Errorf("a pinch in over the grid left the zoom %v, want 1", a.layout.Zoom.Peek())
	}
}

// Zoom shortcuts work everywhere (including Cmd+Shift+= and over open modals),
// the titlebar zoom chip appears only when zoom != 1 and resets on click,
// Palette and F1 match reset/zoom/100%, Settings controls adjust zoom live,
// and Cmd+K Cmd+0 focuses the navigator.
func TestZoomResetChipPaletteSettingsAndModal(t *testing.T) {
	t.Parallel()
	a, tt, _ := filterApp(t)
	tt.Frame()

	// At 100% zoom, no zoom chip is shown.
	if _, ok := tt.Find("100%"); ok {
		t.Fatalf("zoom chip shown at 100%%: %q", tt.Texts())
	}

	// Cmd+= and Cmd+Shift+= both zoom in; Cmd+- zooms out; Cmd+0 resets.
	tt.Key(ui.Cmd, ui.KeyEqual)
	tt.Frame()
	if a.layout.Zoom.Peek() != 1.1 {
		t.Fatalf("Cmd+= zoom = %v, want 1.1", a.layout.Zoom.Peek())
	}
	if _, ok := tt.Find("110%"); !ok {
		t.Fatalf("zoom-indicator chip missing at 110%%: %q", tt.Texts())
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyEqual)
	tt.Frame()
	if a.layout.Zoom.Peek() != 1.25 {
		t.Fatalf("Cmd+Shift+= zoom = %v, want 1.25", a.layout.Zoom.Peek())
	}
	if _, ok := tt.Find("125%"); !ok {
		t.Fatalf("zoom-indicator chip missing at 125%%: %q", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyMinus)
	tt.Frame()
	if a.layout.Zoom.Peek() != 1.1 {
		t.Fatalf("Cmd+- zoom = %v, want 1.1", a.layout.Zoom.Peek())
	}

	// Clicking the titlebar chip resets zoom to 100% and hides the chip.
	if err := tt.Click("Reset zoom from 110% to 100%"); err != nil {
		t.Fatalf("click zoom-indicator: %v", err)
	}
	tt.Frame()
	if a.layout.Zoom.Peek() != 1 {
		t.Fatalf("after clicking zoom chip, zoom = %v, want 1", a.layout.Zoom.Peek())
	}
	if _, ok := tt.Find("100%"); ok {
		t.Fatalf("zoom chip still visible at 100%%: %q", tt.Texts())
	}

	// Zoom shortcuts work inside an open Command Palette modal, and search
	// matches "reset", "zoom", and "100%".
	a.openPalette(false)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEqual)
	tt.Frame()
	if a.layout.Zoom.Peek() != 1.1 {
		t.Fatalf("Cmd+= inside Palette modal: zoom = %v, want 1.1", a.layout.Zoom.Peek())
	}
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	if a.layout.Zoom.Peek() != 1 {
		t.Fatalf("Cmd+0 inside Palette modal: zoom = %v, want 1", a.layout.Zoom.Peek())
	}
	p := a.dialogSlots.palette.Peek()
	for _, q := range []string{"reset", "zoom", "100%"} {
		p.query.Set(q)
		tt.Frame()
		found := false
		for _, it := range p.shown {
			if it.key == keymap.ZoomReset && it.title == "Reset Zoom" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Palette query %q did not match Reset Zoom", q)
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// F1 Keyboard Shortcuts matches "reset" and "zoom".
	tt.Key(0, ui.KeyF1)
	tt.Frame()
	if a.dialogSlots.shortcuts.Peek() == nil {
		t.Fatal("F1 did not open shortcuts dialog")
	}
	for _, q := range []string{"reset", "zoom"} {
		rows := shortcutRows(keymap.Global, q)
		found := false
		for _, r := range rows {
			if strings.Contains(strings.ToLower(r[1]), "reset zoom") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("F1 shortcuts query %q did not match Reset zoom: %+v", q, rows)
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Settings -> Appearance Window zoom controls work live, and Cmd+= / Cmd+0
	// work while Settings modal is open.
	a.openSettings()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEqual)
	tt.Frame()
	if a.layout.Zoom.Peek() != 1.1 {
		t.Fatalf("Cmd+= inside Settings modal: zoom = %v, want 1.1", a.layout.Zoom.Peek())
	}
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	if a.layout.Zoom.Peek() != 1 {
		t.Fatalf("Cmd+0 inside Settings modal: zoom = %v, want 1", a.layout.Zoom.Peek())
	}
	if err := tt.Click("Zoom in"); err != nil {
		t.Fatalf("click Settings Zoom in: %v", err)
	}
	tt.Frame()
	if a.layout.Zoom.Peek() != 1.1 {
		t.Fatalf("Settings Zoom in: zoom = %v, want 1.1", a.layout.Zoom.Peek())
	}
	if err := tt.Click("Reset"); err != nil {
		t.Fatalf("click Settings Reset: %v", err)
	}
	tt.Frame()
	if a.layout.Zoom.Peek() != 1 {
		t.Fatalf("Settings Reset: zoom = %v, want 1", a.layout.Zoom.Peek())
	}
	if err := tt.Click("Zoom out"); err != nil {
		t.Fatalf("click Settings Zoom out: %v", err)
	}
	tt.Frame()
	if a.layout.Zoom.Peek() != 0.9 {
		t.Fatalf("Settings Zoom out: zoom = %v, want 0.9", a.layout.Zoom.Peek())
	}
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Cmd+K Cmd+0 focuses the navigator.
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	tt.Frame()
	if a.focusedWindow().focusWant.Peek().Target != host.FocusNone || !tt.Focused("Navigator") {
		t.Fatalf("Cmd+K Cmd+0 did not focus Navigator: focusWant=%q", a.focusedWindow().focusWant.Peek().Target)
	}
}
