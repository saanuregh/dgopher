package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/query"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDarkMode(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(a.view, 1280, 800)
	tt.SetDark(true)
	a.openSample()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.current.tabs().Len() == 1 })
	q := a.current.tabs().At(0).(*query.Tab)
	testutil.SetCaret(tt, q.Editor, 80)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "sample query", func() bool { return resultRows(tt, q, -1) })

	testutil.Snapshot(t, tt, "dark-query")
	cn := q.Conn
	testutil.WaitFor(t, tt, "objects", func() bool { return cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] != nil })
	for _, o := range cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] {
		if o.Name == "orders" {
			a.OpenTable(cn, "", o, dataview.PageData)
		}
	}
	testutil.WaitFor(t, tt, "rows", func() bool { return testutil.HasTextContaining(tt, "rows loaded") })
	// A pending change and a chosen cell, as the user makes them: the
	// first row's ordered_at, down to the third row's status, edited.
	h, ok := tt.Find("ordered_at")
	if !ok {
		t.Fatal("no ordered_at column")
	}
	tt.ClickAt(h.X+10, h.Y+h.H+12)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyRight)
	tt.Key(0, ui.KeyF2)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("shipped")
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if !testutil.HasTextContaining(tt, "1 pending change") {
		t.Fatalf("no pending change: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "dark-table")
}

// The dialogs keep their open flag in a local while they build: closing
// one must still reach the App.
func TestSettingsCloseWithEscape(t *testing.T) {
	a := newTestApp(t)
	tt := testutil.NewTester(a.view, 1200, 800)
	a.settingsDialog.open = true
	tt.Frame()
	if !tt.HasText("Settings") {
		t.Fatal("settings not shown")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.settingsDialog.open {
		t.Fatal("Escape left the settings open")
	}
}
