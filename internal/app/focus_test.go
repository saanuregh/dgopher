package app

import (
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/query"

	"github.com/egoist/mygo/ui"
)

// Pressing FocusFilter on a tab with no filter box drops the unconsumed
// focusWant at the end of the frame instead of hijacking focus when later
// switching to a tab that has a filter box.
func TestUnconsumedFocusFilterCleared(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	a.openSample()
	w := a.focusedWindow()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return w.tabs().Len() == 1 })
	cn := w.tabs().At(0).(*query.Tab).Conn
	testutil.WaitFor(t, tt, "objects", func() bool { return cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] != nil })
	for _, o := range cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] {
		if o.Name == "orders" {
			a.OpenTable(cn, "", o, dataview.PageData)
		}
	}
	testutil.WaitFor(t, tt, "rows", func() bool { return testutil.HasTextContaining(tt, " rows") })

	// Switch to the SQL editor tab (no filter box).
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	tt.Frame()
	if !w.tabs().At(0).(*query.Tab).Editor.HasFocus() {
		t.Fatal("⌘1 did not focus the SQL editor")
	}

	// Request FocusFilter while on the SQL editor tab.
	tt.Key(ui.Cmd, ui.KeyL)
	tt.Frame()
	if w.focusWant.Peek().Target != host.FocusNone {
		t.Fatalf("unconsumed FocusFilter lingered after frame: %q", w.focusWant.Peek().Target)
	}

	// Switching to the table tab (as by clicking its tab) must not hijack focus to Filter.
	w.tabs().SelectAt(1)
	tt.Frame()
	tt.Frame()
	if tt.Focused("Filter") {
		t.Fatal("stale FocusFilter hijacked focus on tab switch")
	}
}
