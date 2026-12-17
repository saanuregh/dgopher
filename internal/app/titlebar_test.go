package app

import (
	"strings"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"

	"github.com/egoist/mygo/ui"
)

// The title bar is the sidebar's and the tabs' top rows: they hide and
// show the sidebar, open the palette and hold the app's menus; without the
// system's menu bar, the window takes the menus' first keys.
func TestTitleBar(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	a.AddTab(query.New(a, cn, "", "q", "SELECT 1;"))
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	testutil.Snapshot(t, tt, "title-bar")

	if err := tt.Click("Menu"); err != nil {
		t.Fatal(err)
	}
	if err := chooseMenuItem(tt, "Help", "Keyboard Shortcuts"); err != nil {
		t.Fatalf("%v; texts %q", err, tt.Texts())
	}
	tt.Frame()
	if a.dialogSlots.shortcuts.Peek() == nil {
		t.Fatal("Keyboard Shortcuts did not open the list")
	}
	tt.Key(0, ui.KeyEscape)

	if err := tt.Click("Search"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if p := a.dialogSlots.palette.Peek(); p == nil || p.tables {
		t.Fatalf("the search opened %+v", p)
	}
	tt.Key(0, ui.KeyEscape)
	if a.dialogSlots.palette.Peek() != nil {
		t.Fatal("Escape left the palette open")
	}

	if err := tt.Click("Hide Sidebar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Show Sidebar"); err != nil || a.layout.SidebarHidden.Peek() {
		t.Fatalf("the sidebar did not come back: %v", err)
	}
	tt.Frame()

	if !nativeMenuBar {
		tt.Key(ui.Cmd, ui.KeyB)
		tt.Frame()
		if !a.layout.SidebarHidden.Peek() {
			t.Fatal("the first key of Toggle Sidebar did nothing")
		}
	}
}

// ⌘/ in the editor comments out the line, and leaves the list of keys,
// which F1 opens, shut.
func TestCmdSlashCommentsInEditor(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	q := query.New(a, cn, "", "q", "SELECT 1;")
	a.AddTab(q)
	q.Editor.WantFocus = true
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeySlash)
	tt.Frame()
	if a.dialogSlots.shortcuts.Peek() != nil || q.Editor.Text() != "-- SELECT 1;" {
		t.Fatalf("⌘/: list of keys open %v, text %q", a.dialogSlots.shortcuts.Peek() != nil, q.Editor.Text())
	}
}

// ⌘⌥/ in the editor puts the line in a block comment.
func TestCmdAltSlashBlockCommentsInEditor(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	q := query.New(a, cn, "", "q", "SELECT 1;")
	a.AddTab(q)
	q.Editor.WantFocus = true
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd|ui.Alt, ui.KeySlash)
	tt.Frame()
	if text := q.Editor.Text(); !strings.HasPrefix(text, "/*") || !strings.Contains(text, "*/") {
		t.Fatalf("⌘⌥/: text %q", text)
	}
}

// While an update is available, the title bar's menu names it where it
// offers to check for one.
func TestTitleMenuNamesAnUpdate(t *testing.T) {
	own := availableUpdate
	t.Cleanup(func() { availableUpdate = own })
	version := "9.9.9"
	availableUpdate = func() string { return version }
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	if err := tt.Click("Menu"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Update to 9.9.9…") || tt.HasText("Check for Updates…") {
		t.Fatalf("an update available: texts %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	version = ""
	if err := tt.Click("Menu"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Check for Updates…") || tt.HasText("Update to") {
		t.Fatalf("no update available: texts %q", tt.Texts())
	}
}

// Where the app draws the window's buttons, as on Windows, they end the
// tabs' row at the window's right edge, maximize turning to restore as
// the window maximizes; elsewhere the system's stay.
func TestWindowButtons(t *testing.T) {
	own := drawsWindowButtons // true on Windows
	t.Cleanup(func() { drawsWindowButtons = own })
	drawsWindowButtons = false
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	if tt.HasText("Minimize") {
		t.Fatal("window buttons drawn where the system draws them")
	}
	drawsWindowButtons = true
	a = newTestApp(t)
	tt = testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	var right float32
	for _, label := range []string{"Minimize", "Maximize", "Close"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %s button; texts %q", label, tt.Texts())
		}
		if r.X < right || r.Y != 0 {
			t.Fatalf("%s at %v, after %v", label, r, right)
		}
		right = r.X + r.W
	}
	if right != 1000 {
		t.Fatalf("the buttons end at %v", right)
	}
	testutil.Snapshot(t, tt, "window-buttons")
	a.main.maximized.Set(true)
	tt.Frame()
	if !tt.HasText("Restore") || tt.HasText("Maximize") {
		t.Fatalf("maximized: texts %q", tt.Texts())
	}
	closeAt, _ := tt.Find("Close")
	tt.MoveTo(ui.Point{X: closeAt.X + closeAt.W/2, Y: closeAt.Y + closeAt.H/2})
	tt.Frame()
	testutil.Snapshot(t, tt, "window-buttons-maximized")
}
