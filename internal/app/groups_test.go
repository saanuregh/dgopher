package app

import (
	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/query"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// A tab split right shows in a group of its own beside the other; the
// focused group's tab in front takes the keys, the status bar and the
// window's commands; keys move the focus between groups; a group goes
// with its last tab.
func TestEditorGroups(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(a.view, 1300, 800)
	connectNow(t, a, tt, cn)
	left := query.New(a, cn, "", "left", "SELECT 'left one';")
	right := query.New(a, cn, "", "right", "SELECT 'right one';")
	a.AddTab(left)
	a.AddTab(right)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Frame()
	groups := a.current.panes.Groups()
	if len(groups) != 2 || groups[0].Tabs.Active() != left || groups[1].Tabs.Active() != right || a.ActiveTab() != right {
		t.Fatalf("groups %d, active %v", len(groups), a.ActiveTab())
	}
	testutil.Snapshot(t, tt, "editor-groups")
	if !a.KeysTo(right) || a.KeysTo(left) {
		t.Fatal("the keys go to the group not focused")
	}
	// Each group has its tab bar: both tabs show.
	if !tt.HasText("left") || !tt.HasText("right") {
		t.Fatalf("texts %q", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyLeft)
	tt.Frame()
	tt.Frame()
	if a.ActiveTab() != left {
		t.Fatalf("focused %v", a.ActiveTab())
	}
	ran := func(sql string) bool {
		events, _ := cn.Project.Audit.Read(0, false)
		return slices.ContainsFunc(events, func(e audit.Event) bool { return strings.Contains(e.Statement, sql) })
	}
	testutil.WaitFor(t, tt, "the editor's focus", func() bool { return left.Editor.HasFocus() })
	tt.Key(ui.Cmd, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the run", func() bool { return !left.Running && ran("left one") })
	if ran("right one") {
		t.Fatal("the editor beside ran too")
	}
	// Closing the last tab of a group takes the group away.
	a.closeActive()
	tt.Frame()
	tt.Frame()
	if a.current.panes.Len() != 1 || a.ActiveTab() != right {
		t.Fatalf("after closing: %d groups, active %v", a.current.panes.Len(), a.ActiveTab())
	}
	// Moving a tab to a side makes a group there; Close Group moves its
	// tabs back, unclosed.
	other := query.New(a, cn, "", "other", "SELECT 2;")
	a.AddTab(other)
	a.moveTabToward(a.current, panes.Down)
	tt.Frame()
	if a.current.panes.Len() != 2 || a.current.panes.Root().Axis != panes.Column || a.ActiveTab() != other {
		t.Fatalf("after moving down: %d groups", a.current.panes.Len())
	}
	a.current.closeGroup(a.current.panes.Focused())
	tt.Frame()
	if a.current.panes.Len() != 1 || a.current.tabs().Len() != 2 || other.Editor.Text() != "SELECT 2;" {
		t.Fatalf("after closing the group: %d groups, %d tabs", a.current.panes.Len(), a.current.tabs().Len())
	}
}
