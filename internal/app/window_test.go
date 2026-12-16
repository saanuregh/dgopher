package app

import (
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
)

// A tab moved to a new window shows there alone, without the sidebar;
// dialogs show in the window used; a tab of another window comes forward
// there; closing the window brings its tabs back, as does its last tab
// leaving it; a connection that goes closes its tabs in every window.
func TestWindows(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	main := testutil.NewTester(t, a.windowView(a.main), 1000, 700)
	a.NewQueryTab(cn, "", "SELECT 1")
	a.NewQueryTab(cn, "", "SELECT 2")
	testutil.WaitFor(t, main, "the editors", func() bool { return a.main.tabs().Len() == 2 })
	first, second := a.main.tabs().At(0), a.main.tabs().At(1)

	a.moveToWindow(second, nil)
	if len(a.windows) != 2 || a.main.tabs().Len() != 1 {
		t.Fatalf("windows %d, main's tabs %d", len(a.windows), a.main.tabs().Len())
	}
	w := a.windows[1]
	other := testutil.NewTester(t, a.windowView(w), 800, 600)
	a.setFocusedWindow(w)
	other.Frame()
	if other.HasText("Projects") || !other.HasText(second.Title()) {
		t.Fatalf("the other window shows %q", other.Texts())
	}

	a.openSettings()
	other.Frame()
	main.Frame()
	if !other.HasText("Settings") || main.HasText("Customize Keyboard Shortcuts…") {
		t.Fatal("the settings show in a window not used")
	}
	a.dialogSlots.settings.Clear()

	a.setFocusedWindow(a.main)
	if !a.ActivateTab(func(t widgets.Tab) bool { return t == second }) || a.focusedWindow() != w || w.ActiveTab() != second {
		t.Fatal("the other window's tab did not come forward there")
	}

	a.closeWindow(w)
	if len(a.windows) != 1 || a.main.tabs().Len() != 2 {
		t.Fatalf("after closing: windows %d, main's tabs %d", len(a.windows), a.main.tabs().Len())
	}
	a.moveToWindow(first, nil)
	a.moveToWindow(first, a.main)
	main.Frame()
	if len(a.windows) != 1 || a.main.tabs().Len() != 2 {
		t.Fatal("a window kept without tabs")
	}

	// A window's only tab put in its place stays there, the window too.
	a.moveToWindow(first, nil)
	w = a.windows[1]
	a.SwitchConnection(first.(*query.Tab), "lite")
	main.Frame()
	if len(a.windows) != 2 || w.tabs().Len() != 1 || w.tabs().At(0) == first {
		t.Fatalf("after switching: windows %d, its tabs %d", len(a.windows), w.tabs().Len())
	}
	first = w.tabs().At(0)

	// Brought forward while another window renders, a tab stays in its
	// window and focuses it without disturbing the main window's view.
	other2 := testutil.NewTester(t, a.windowView(w), 800, 600)
	a.setFocusedWindow(a.main)
	if !a.ActivateTab(func(t widgets.Tab) bool { return t == first }) || a.focusedWindow() != w || w.ActiveTab() != first || a.main.holds(first) {
		t.Fatal("bringing a tab forward moved it out of its window")
	}
	main.Frame()
	other2.Frame()
	// Match the tab bar's "Close <title>" buttons rather than bare titles so an
	// async sidebar ScanQueries listing query-1.sql in main does not false-match.
	if !main.HasText("Close "+second.Title()) || main.HasText("Close "+first.Title()) || !other2.HasText("Close "+first.Title()) {
		t.Fatalf("after ActivateTab: main=%q other=%q", main.Texts(), other2.Texts())
	}

	a.closeConnection(cn)
	main.Frame()
	if a.main.tabs().Len() != 0 || len(a.windows) != 1 {
		t.Fatalf("after the connection went: main's tabs %d, windows %d", a.main.tabs().Len(), len(a.windows))
	}
}

// Multi-window calls to moveToWindow, reopenTab, splitTab, and SwitchConnection
// keep each window rendering its own tabs and update focusedWindow cleanly.
func TestWindowsMidFrameCurrentPreserved(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	main := testutil.NewTester(t, a.windowView(a.main), 1000, 700)
	a.NewQueryTab(cn, "", "SELECT 1")
	a.NewQueryTab(cn, "", "SELECT 2")
	a.NewQueryTab(cn, "", "SELECT 3")
	testutil.WaitFor(t, main, "the editors", func() bool { return a.main.tabs().Len() == 3 })
	t1, t2, t3 := a.main.tabs().At(0), a.main.tabs().At(1), a.main.tabs().At(2)

	// moveToWindow moves t2 to a new window while main keeps rendering its own tabs.
	a.setFocusedWindow(a.main)
	a.moveToWindow(t2, nil)
	w := a.windows[1]
	other := testutil.NewTester(t, a.windowView(w), 800, 600)
	main.Frame()
	other.Frame()
	if a.focusedWindow() != w || !main.HasText("Close "+t1.Title()) || main.HasText("Close "+t2.Title()) || !other.HasText("Close "+t2.Title()) {
		t.Fatalf("moveToWindow: focused=%p (want %p), main=%q, other=%q", a.focusedWindow(), w, main.Texts(), other.Texts())
	}

	// Move t3 to w as well, close t3, then reopenTab while main is focused.
	t3.(*query.Tab).Created = "" // keep file on disk when closed so reopenTab reopens it
	a.moveToWindow(t3, w)
	a.closeTabOf(t3)
	if len(a.closedTabs) == 0 {
		t.Fatal("expected closed tab to be remembered")
	}
	a.setFocusedWindow(a.main)
	a.reopenTab()
	main.Frame()
	other.Frame()
	if a.focusedWindow() != w || w.tabs().Len() != 2 || a.main.tabs().Len() != 1 {
		t.Fatalf("reopenTab: focused=%p (want %p), w tabs=%d (want 2), main tabs=%d (want 1)", a.focusedWindow(), w, w.tabs().Len(), a.main.tabs().Len())
	}

	// splitTab on a single-tab group in w splits w without disturbing main.
	a.closeTabOf(w.tabs().At(1))
	a.setFocusedWindow(a.main)
	a.splitTab(w, w.panes.Focused(), panes.Right)
	main.Frame()
	other.Frame()
	if w.panes.Len() != 2 || a.main.panes.Len() != 1 || a.focusedWindow() != a.main {
		t.Fatalf("splitTab: w panes=%d, main panes=%d, focused=%p", w.panes.Len(), a.main.panes.Len(), a.focusedWindow())
	}

	// SwitchConnection on a tab in w replaces it in w while main keeps its own tab.
	q := t2.(*query.Tab)
	a.setFocusedWindow(a.main)
	a.SwitchConnection(q, "lite")
	main.Frame()
	other.Frame()
	if a.focusedWindow() != w || a.main.tabs().Len() != 1 || a.main.tabs().At(0) != t1 {
		t.Fatalf("SwitchConnection: focused=%p (want %p), main tabs=%d", a.focusedWindow(), w, a.main.tabs().Len())
	}
}

// Native menu bar Click handlers route to the clicked *mygo.Window, or the
// focused window when nil.
func TestMenuBarTargetsClickedWindow(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	main := testutil.NewTester(t, a.windowView(a.main), 1000, 700)
	a.NewQueryTab(cn, "", "SELECT 1")
	a.NewQueryTab(cn, "", "SELECT 2")
	a.NewQueryTab(cn, "", "SELECT 3")
	a.NewQueryTab(cn, "", "SELECT 4")
	testutil.WaitFor(t, main, "the editors", func() bool { return a.main.tabs().Len() == 4 })

	t3, t4 := a.main.tabs().At(2), a.main.tabs().At(3)
	a.moveToWindow(t3, nil)
	w := a.windows[1]
	a.moveToWindow(t4, w)

	a.main.native = &mygo.Window{}
	w.native = &mygo.Window{}
	t.Cleanup(func() {
		// Clear synthetic pointers before teardown so native.Close is not called.
		a.main.native = nil
		w.native = nil
	})

	var closeItem *mygo.MenuItem
	for _, sub := range a.nativeMenuItems(a.appMenus()[0]) {
		if sub.Label == "Close Tab" {
			closeItem = sub
		}
	}
	if closeItem == nil || closeItem.Click == nil {
		t.Fatal("File -> Close Tab item missing")
	}

	// Clicking Close Tab with w.native targets w even when lastFocused is a.main.
	a.setFocusedWindow(a.main)
	closeItem.Click(closeItem, w.native)
	a.drain()
	if w.tabs().Len() != 1 || a.main.tabs().Len() != 2 {
		t.Fatalf("Click(w.native): main tabs=%d (want 2), other tabs=%d (want 1)", a.main.tabs().Len(), w.tabs().Len())
	}
	if a.lastFocused.Peek() != w {
		t.Fatalf("Click(w.native) did not update lastFocused to w")
	}

	// Clicking Close Tab with nil window targets focusedWindow().
	a.setFocusedWindow(a.main)
	closeItem.Click(closeItem, nil)
	a.drain()
	if a.main.tabs().Len() != 1 || w.tabs().Len() != 1 {
		t.Fatalf("Click(nil): main tabs=%d (want 1), other tabs=%d (want 1)", a.main.tabs().Len(), w.tabs().Len())
	}
}
