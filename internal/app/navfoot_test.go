package app

import (
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"

	"github.com/egoist/mygo/ui"
)

// The sidebar's foot shows the memory the app uses, as the system counts
// it, with Go's part on hover.
func TestSidebarShowsMemoryUsed(t *testing.T) {
	t.Parallel()
	a, tt, _ := filterApp(t)
	tt.Frame()
	if !a.nav.memory.ok {
		t.Skip("this system cannot be asked")
	}
	foot, ok := tt.AccessNamed("Memory used")
	// Megabytes, or gigabytes when the tests run together in one process.
	if !ok || !testutil.HasTextContaining(tt, " MB") && !testutil.HasTextContaining(tt, " GB") {
		t.Fatalf("the sidebar shows no memory: %q", tt.Texts())
	}
	// At the sidebar's foot, under the tree.
	tree, _ := tt.AccessNamed("Navigator")
	if foot.Bounds.Y < tree.Bounds.Y+tree.Bounds.H-1 || foot.Bounds.Y+foot.Bounds.H < 760-12 {
		t.Errorf("the memory is at %v, the tree at %v: not at the sidebar's foot", foot.Bounds, tree.Bounds)
	}
	if m := a.nav.memory; m.used < 1<<20 || m.inGo == 0 || m.most < m.used {
		t.Errorf("the memory read is %d bytes, the most %d, of which Go's %d", m.used, m.most, m.inGo)
	}
}

// A click on the memory shows what is known of it: the most it has been,
// Go's part and the rest, the rows each tab holds, the connections open,
// and a button that frees what is not needed.
func TestMemoryDetails(t *testing.T) {
	t.Parallel()
	a, tt, cn := filterApp(t)
	tt.Frame()
	if !a.nav.memory.ok {
		t.Skip("this system cannot be asked")
	}
	for _, rows := range []string{"37", "120"} {
		q := newAppEditor(t, a, tt, cn, "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < "+rows+") SELECT i FROM n;\n")
		q.Run(query.RunStatement)
		testutil.WaitFor(t, tt, "the "+rows+" rows", func() bool { return resultRows(tt, q, -1) })
	}
	// The tab holding the most first.
	if held := a.rowsHeld(); len(held) != 2 || held[0].rows != 120 || held[1].rows != 37 {
		t.Fatalf("the tabs hold %+v, want 120 rows then 37", held)
	}
	if err := tt.Click("Memory used"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"Highest this run", "Go's", "Outside Go: databases, drawing", "Rows held in results", "157 in 2 tabs", "Open connections", "Free Memory"} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("the details do not show %q: %q", want, tt.Texts())
		}
	}
	read := a.nav.memory.at
	tt.Advance(time.Second)
	if err := tt.Click("Free Memory"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.nav.memory.at.After(read) || !a.nav.memory.shown.Peek() {
		t.Errorf("Free Memory read the memory again: %v, and left the details open: %v", a.nav.memory.at.After(read), a.nav.memory.shown.Peek())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.nav.memory.shown.Peek() {
		t.Error("Esc left the details open")
	}
}

// The sidebar footer and the workspace status bar share widgets.StatusBarStyle
// so their top hairlines align pixel-for-pixel at rest and when a StatusButton
// (such as Cancel) is visible.
func TestStatusBarAndNavFootParity(t *testing.T) {
	t.Parallel()
	a, tt, cn := filterApp(t)
	newAppEditor(t, a, tt, cn, "SELECT 1;")
	tt.Frame()
	if !a.nav.memory.ok {
		t.Skip("this system cannot be asked for process memory")
	}
	checkAligned := func(label string) {
		t.Helper()
		statusInfo, okS := tt.AccessNamed("Status bar")
		footInfo, okF := tt.AccessNamed("Sidebar footer")
		if !okS || !okF {
			t.Fatalf("%s: missing bars: status=%v foot=%v", label, okS, okF)
		}
		statusRect, footRect := statusInfo.Bounds, footInfo.Bounds
		diffY := statusRect.Y - footRect.Y
		if diffY < 0 {
			diffY = -diffY
		}
		diffH := statusRect.H - footRect.H
		if diffH < 0 {
			diffH = -diffH
		}
		if diffY > 1 || diffH > 1 {
			t.Errorf("%s: hairline mismatch: status=%+v foot=%+v", label, statusRect, footRect)
		}
		if statusRect.H < 27 || footRect.H < 27 {
			t.Errorf("%s: expected height >= 27, got status=%v foot=%v", label, statusRect.H, footRect.H)
		}
	}
	checkAligned("idle")
	// Simulate an active connection attempt long enough for Cancel StatusButton to appear.
	if a.connecting == nil {
		a.connecting = map[*connection.Conn]*connectAttempt{}
	}
	cn.Status = connection.StatusConnecting
	a.connecting[cn] = &connectAttempt{startedUI: a.Now().Add(-time.Second), cancel: func() {}}
	cn.Changed()
	a.connectVer.Set(a.connectVer.Peek() + 1)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if !tt.HasText("Cancel") {
		t.Fatalf("expected Cancel status button to appear: %q", tt.Texts())
	}
	checkAligned("with-cancel-button")
	delete(a.connecting, cn)
	cn.Status = connection.StatusConnected
	cn.Changed()
	a.connectVer.Set(a.connectVer.Peek() + 1)
	tt.Frame()
}
