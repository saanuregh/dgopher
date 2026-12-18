package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/redisserver"
	"dgopher/internal/ui/dashboard"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/er"
	"dgopher/internal/ui/modelview"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/redis"
	"dgopher/internal/ui/widgets"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The tab kinds say what the tab bar, the status bar and the idle check
// ask of them: a method misnamed would fall back unnoticed.
var (
	_ widgets.Iconed           = (*dataview.TableTab)(nil)
	_ widgets.Iconed           = (*er.Tab)(nil)
	_ widgets.Iconed           = (*redis.Tab)(nil)
	_ widgets.Iconed           = (*activityTab)(nil)
	_ widgets.Iconed           = (*usersTab)(nil)
	_ widgets.Iconed           = (*dashboard.Tab)(nil)
	_ widgets.Iconed           = (*modelview.Tab)(nil)
	_ widgets.Placed           = (*query.Tab)(nil)
	_ widgets.Placed           = (*dataview.TableTab)(nil)
	_ widgets.Placed           = (*er.Tab)(nil)
	_ widgets.Placed           = (*dashboard.Tab)(nil)
	_ widgets.Placed           = (*modelview.Tab)(nil)
	_ widgets.ConnectionHolder = (*query.Tab)(nil)
	_ widgets.ConnectionHolder = (*dashboard.Tab)(nil)
	_ widgets.ShownNotifier    = (*query.Tab)(nil)
)

// plainTab is a tab with a title and nothing else.
type plainTab struct{ title string }

func (t *plainTab) Title() string                { return t.title }
func (t *plainTab) Connection() *connection.Conn { return nil }
func (t *plainTab) View()                        { ui.Text(t.title) }
func (t *plainTab) CloseReason() string          { return "" }
func (t *plainTab) Close()                       {}

func plainTabs(names ...string) []widgets.Tab {
	out := make([]widgets.Tab, len(names))
	for i, n := range names {
		out[i] = &plainTab{n}
	}
	return out
}

func order(w *window) string {
	var names []string
	for _, t := range w.tabs().All() {
		n := t.Title()
		if w.tabs().Pinned(t) {
			n += "*"
		}
		names = append(names, n)
	}
	return strings.Join(names, " ")
}

// tabsApp is an app showing plain tabs a, b, c and d.
func tabsApp(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a := newTestApp(t)
	for _, tb := range plainTabs("a", "b", "c", "d") {
		a.AddTab(tb)
	}
	a.focusedWindow().tabs().SelectAt(0)
	tt := testutil.NewTester(t, a.viewMain, 1200, 700)
	tt.Frame()
	return a, tt
}

// dragTo drags the tab or row titled from onto the one titled to.
func dragTo(t *testing.T, tt *ui.Tester, from, to string) {
	t.Helper()
	// Where the tabs rest, once those a drag before moved slid there.
	g := testutil.Settled(t, tt, to)
	dragToPoint(t, tt, from, g.X+g.W/2, g.Y+g.H/2)
}

// dragToPoint drags what shows from to a point: for a target whose text
// shows twice, as a project's name in each of the navigator's panes.
func dragToPoint(t *testing.T, tt *ui.Tester, from string, x1, y1 float32) {
	t.Helper()
	f := testutil.Settled(t, tt, from)
	x, y := f.X+f.W/2, f.Y+f.H/2
	tt.Press(ui.Point{X: x, Y: y}, 0)
	for i := 1; i <= 8; i++ {
		tt.MoveTo(ui.Point{X: x + (x1-x)*float32(i)/8, Y: y + (y1-y)*float32(i)/8})
		tt.Frame()
	}
	tt.Release(ui.Point{X: x1, Y: y1})
	tt.Frame()
	tt.Frame()
}

// A tab dragged onto another takes its place, the tab in front staying.
func TestDragReordersTabs(t *testing.T) {
	t.Parallel()
	a, tt := tabsApp(t)
	front := a.ActiveTab()
	dragTo(t, tt, "a", "c")
	if got := order(a.focusedWindow()); got != "b c a d" || a.ActiveTab() != front {
		t.Fatalf("dragged right: %s, front %s", got, a.ActiveTab().Title())
	}
	dragTo(t, tt, "d", "b")
	if got := order(a.focusedWindow()); got != "d b c a" {
		t.Fatalf("dragged left: %s", got)
	}
}

// menu chooses an item of a tab's menu.
func menu(t *testing.T, tt *ui.Tester, tab, item string) {
	t.Helper()
	if err := tt.RightClick(tab); err != nil {
		t.Fatal(err)
	}
	if err := chooseMenuItem(tt, item); err != nil {
		t.Fatalf("%s: %v", item, err)
	}
	tt.Frame()
	tt.Frame()
}

// Pins move a tab first, and keep it from Close to the Right, Close All
// and its key; its menu's Close closes it. Reopen opens what closed last.
func TestPinCloseAndReopen(t *testing.T) {
	t.Parallel()
	a, tt := tabsApp(t)
	menu(t, tt, "c", "Pin")
	if got := order(a.focusedWindow()); got != "c* a b d" {
		t.Fatalf("pinned: %s", got)
	}
	menu(t, tt, "a", "Close to the Right")
	if got := order(a.focusedWindow()); got != "c* a" {
		t.Fatalf("closed to the right: %s", got)
	}
	a.focusedWindow().tabs().SelectAt(0)
	a.closeActive()
	tt.Frame()
	if got := order(a.focusedWindow()); got != "c* a" || !testutil.HasTextContaining(tt, "is pinned") {
		t.Fatalf("the key closed a pinned tab: %s", got)
	}
	menu(t, tt, "a", "Close All")
	if got := order(a.focusedWindow()); got != "c*" {
		t.Fatalf("closed all: %s", got)
	}
	menu(t, tt, "c", "Close")
	if a.focusedWindow().tabs().Len() != 0 {
		t.Fatalf("Close left %s", order(a.focusedWindow()))
	}
	// Plain tabs do not open again: nothing was kept.
	if len(a.closedTabs) != 0 {
		t.Fatalf("kept %d plain tabs", len(a.closedTabs))
	}
}

// Reopen Closed Tab opens the tabs closed, the last first, at their
// places; a file gone since says so.
func TestReopenClosedTab(t *testing.T) {
	t.Parallel()
	a, tt, cn := idleApp(t, false)
	q := newAppEditor(t, a, tt, cn, "SELECT a FROM t")
	q.Editor.Replace(len(q.Editor.Text()), len(q.Editor.Text()), "\n-- kept")
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "t", Kind: db.KindTable}, 0)
	testutil.WaitFor(t, tt, "the table", func() bool { return a.focusedWindow().tabs().Len() == 2 })
	path := q.Path
	a.closeTabOf(q)
	a.closeTabOf(a.focusedWindow().tabs().At(0))
	tt.Frame()
	if a.focusedWindow().tabs().Len() != 0 || len(a.closedTabs) != 2 {
		t.Fatalf("%d tabs, %d kept", a.focusedWindow().tabs().Len(), len(a.closedTabs))
	}
	a.reopenTab()
	a.reopenTab()
	testutil.WaitFor(t, tt, "both back", func() bool { return a.focusedWindow().tabs().Len() == 2 })
	if r, ok := a.focusedWindow().tabs().At(0).(*query.Tab); !ok || r.Path != path || !strings.Contains(r.Editor.Text(), "-- kept") {
		t.Fatalf("first %T %s", a.focusedWindow().tabs().At(0), a.focusedWindow().tabs().At(0).Title())
	}
	if _, ok := a.focusedWindow().tabs().At(1).(*dataview.TableTab); !ok {
		t.Fatalf("second %T", a.focusedWindow().tabs().At(1))
	}
	a.closeTabOf(a.focusedWindow().tabs().At(0))
	tt.Frame()
	os.Remove(path)
	a.reopenTab()
	tt.Frame()
	if a.focusedWindow().tabs().Len() != 1 || !testutil.HasTextContaining(tt, "is gone") {
		t.Fatalf("a gone file: %d tabs, %q", a.focusedWindow().tabs().Len(), tt.Texts())
	}
}

// The middle button closes a tab, but a pinned one, which stays and says
// why (TestMiddleClickOnPinnedTabSaysWhy); the primary button does not.
func TestMiddleClickClosesTab(t *testing.T) {
	t.Parallel()
	a, tt := tabsApp(t)
	click(t, tt, 0, "b")
	if got := order(a.focusedWindow()); got != "a b c d" {
		t.Fatalf("clicked b: %s", got)
	}
	click(t, tt, middleButton, "b")
	if got := order(a.focusedWindow()); got != "a c d" {
		t.Fatalf("middle-clicked b: %s", got)
	}
	a.focusedWindow().tabs().SetPinned(a.focusedWindow().tabs().At(0), true)
	tt.Frame()
	click(t, tt, middleButton, "a")
	if got := order(a.focusedWindow()); got != "a* c d" {
		t.Fatalf("middle-clicked pinned a: %s", got)
	}
}

// click presses and releases the pointer's button on the text shown,
// then draws the frames that follow.
func click(t *testing.T, tt *ui.Tester, button int, text string) {
	t.Helper()
	r, ok := tt.Find(text)
	if !ok {
		t.Fatalf("no %q: %q", text, tt.Texts())
	}
	p := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
	tt.PressButton(p, button, 1)
	tt.ReleaseButton(p, button)
	tt.Frame()
	tt.Frame()
}

// Tabs that do not fit are listed by a button at the bar's end, which
// brings the one chosen to the front.
func TestTabOverflowList(t *testing.T) {
	t.Parallel()
	a, tt := tabsApp(t)
	if _, ok := tt.Find("Open Tabs"); ok {
		t.Fatal("a list of four tabs that fit")
	}
	for i := range 30 {
		a.AddTab(&plainTab{title: "a tab with a long title " + string(rune('A'+i))})
	}
	a.focusedWindow().tabs().SelectAt(0)
	tt.Frame()
	tt.Frame()
	if err := tt.Click("Open Tabs"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	// The last of the list, by the keys: its title shows in the tab strip
	// too.
	tt.Frame()
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.ActiveTab().Title() != a.focusedWindow().tabs().At(a.focusedWindow().tabs().Len()-1).Title() || a.focusedWindow().tabs().ActiveIndex() != a.focusedWindow().tabs().Len()-1 {
		t.Fatalf("in front: %s", a.ActiveTab().Title())
	}
}

// A pinned editor is pinned again, first, after a restart.
func TestPinnedEditorRestored(t *testing.T) {
	t.Parallel()
	a, st := newAppWithProject(t, "p")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	a.saveProject(a.projects[0])
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	newAppEditor(t, a, tt, cn, "SELECT 1;")
	second := newAppEditor(t, a, tt, cn, "SELECT 2;")
	a.focusedWindow().tabs().SetPinned(second, true)
	a.saveWorkspace(true)

	b := startApp(t, st)
	tt = testutil.NewTester(t, b.viewMain, 1000, 700)
	tt.Frame()
	if b.focusedWindow().tabs().Len() != 2 || !b.main.tabs().Pinned(b.focusedWindow().tabs().At(0)) || !strings.Contains(b.focusedWindow().tabs().At(0).(*query.Tab).Editor.Text(), "SELECT 2") || b.main.tabs().Pinned(b.focusedWindow().tabs().At(1)) {
		t.Fatalf("restored: %s", order(b.main))
	}
}

// A query file shows under its name the connection its header names, an
// ID no connection has as it is, and nothing without a header; an editor's
// tab shows its connection, and its database when not the connection's.
func TestQueryFileShowsConnection(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	cn := addConn(a, db.Config{ID: "lite", Name: "Lite DB", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	os.MkdirAll(p.Queries, 0o755)
	for name, text := range map[string]string{
		"a.sql": "-- connection: lite\n\nSELECT 1",
		"b.sql": "SELECT 2",
		"c.sql": "-- connection: ghost\n\nSELECT 3",
	} {
		os.WriteFile(filepath.Join(p.Queries, name), []byte(text), 0o600)
	}
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	a.ScanQueries(p, true)
	testutil.WaitFor(t, tt, "the files", func() bool { return len(p.Files) == 3 })
	a.nav.expand(navNode{kind: nodeQueries, projectDir: p.Dir})
	tt.Frame()
	if got := []string{p.FileConnections["a.sql"].ID, p.FileConnections["b.sql"].ID, p.FileConnections["c.sql"].ID}; strings.Join(got, ",") != "lite,,ghost" {
		t.Fatalf("headers %q", got)
	}
	if !tt.HasText("Lite DB") || !tt.HasText("ghost") {
		t.Fatalf("the sidebar: %q", tt.Texts())
	}
	q := newAppEditor(t, a, tt, cn, "SELECT 1")
	a.focusedWindow().tabs().SetPinned(q, true)
	newAppEditor(t, a, tt, cn, "SELECT 2")
	testutil.Snapshot(t, tt, "tabs-sidebar-connections")
	if got := tabSubtitle(q); got != "Lite DB" {
		t.Fatalf("tab: %q", got)
	}
	q.Database = "other"
	if got := tabSubtitle(q); got != "Lite DB · other" {
		t.Fatalf("tab in another database: %q", got)
	}
	// A dashboard shows its panels' connections.
	addConn(a, db.Config{ID: "two", Name: "Two", Engine: db.SQLite, Database: writeSQL(t, "2.sqlite", "")})
	path := dashboard.File(p, "", "D")
	panel := func(conn string) dashboard.Panel {
		return dashboard.Panel{Title: conn, Connection: conn, SQL: "SELECT 1", View: dashboard.Views[0], Width: 1}
	}
	(&dashboard.Dashboard{Name: "D", Panels: []dashboard.Panel{panel("lite"), panel("two"), panel("lite")}}).Save(path, nil)
	a.openDashboard(p, path)
	// Problems first: which comes first follows the connections' states.
	if got := tabSubtitle(a.ActiveTab()); got != "Lite DB +1" && got != "Two +1" {
		t.Fatalf("dashboard: %q", got)
	}
	// A data model shows the connection it is read from.
	model := datamodel.File(p, "", "M")
	(&datamodel.Model{Name: "M", Engine: db.SQLite, Source: &datamodel.Source{Connection: "two"}}).Save(model, nil)
	a.openModel(p, model)
	if got := tabSubtitle(a.ActiveTab()); got != "Two" {
		t.Fatalf("model: %q", got)
	}
}

// lossyTab is a plain tab whose closing loses something.
type lossyTab struct{ plainTab }

func (t *lossyTab) CloseReason() string { return "unsaved" }

// Unpinning a tab from its pin, ahead of another pinned, moves it after
// them once the bar is drawn.
func TestUnpinFirstOfTwo(t *testing.T) {
	t.Parallel()
	a, tt := tabsApp(t)
	a.focusedWindow().tabs().SetPinned(a.focusedWindow().tabs().At(0), true)
	a.focusedWindow().tabs().SetPinned(a.focusedWindow().tabs().At(1), true)
	tt.Frame()
	if err := tt.Click("Unpin a"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if got := order(a.focusedWindow()); got != "b* a c d" {
		t.Fatalf("unpinned: %s", got)
	}
}

// Close All asks once about what every tab closing loses, and closes
// them all as agreed, none when declined; with nothing lost, at once.
func TestCloseAllAsksOnce(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	for _, tb := range []widgets.Tab{&lossyTab{plainTab{"a"}}, &plainTab{"b"}, &lossyTab{plainTab{"c"}}, &plainTab{"d"}} {
		a.AddTab(tb)
	}
	tt := testutil.NewTester(t, a.viewMain, 1200, 700)
	all := func(int, widgets.Tab) bool { return true }
	a.closeTabs(a.focusedWindow().panes.Focused(), all)
	tt.Frame()
	r := a.closing.Peek()
	if r == nil || r.title != "Close 4 tabs?" || r.reason != "c: unsaved\n\na: unsaved" || order(a.focusedWindow()) != "a b c d" {
		t.Fatalf("question: %+v, %s", r, order(a.focusedWindow()))
	}
	a.closing.Clear() // declined
	tt.Frame()
	if order(a.focusedWindow()) != "a b c d" {
		t.Fatalf("declined: %s", order(a.focusedWindow()))
	}
	a.closeTabs(a.focusedWindow().panes.Focused(), all)
	tt.Frame()
	r = a.closing.Peek()
	r.open.Set(false)
	r.onClose()
	tt.Frame()
	if a.closing.Peek() != nil || order(a.focusedWindow()) != "" {
		t.Fatalf("agreed: %+v, %s", a.closing.Peek(), order(a.focusedWindow()))
	}
	for _, name := range []string{"e", "f"} {
		a.AddTab(&plainTab{name})
	}
	a.closeTabs(a.focusedWindow().panes.Focused(), all)
	tt.Frame()
	if a.closing.Peek() != nil || order(a.focusedWindow()) != "" {
		t.Fatalf("nothing lost: %+v, %s", a.closing.Peek(), order(a.focusedWindow()))
	}
}

// An open transaction among the tabs closing is offered a commit, as
// quitting does.
func TestCloseAllOffersCommit(t *testing.T) {
	t.Parallel()
	a, tt, q, file := txApp(t, 0)
	a.AddTab(&lossyTab{plainTab{"other"}})
	a.closeTabs(a.focusedWindow().panes.Focused(), func(int, widgets.Tab) bool { return true })
	tt.Frame()
	r := a.closing.Peek()
	if r == nil || len(r.txs) != 1 || r.txs[0] != q {
		t.Fatalf("question: %+v", r)
	}
	r.open.Set(false)
	a.commitThen(r.txs, r.onClose)
	testutil.WaitFor(t, tt, "the commit and the close", func() bool { return a.focusedWindow().tabs().Len() == 0 })
	if got := rowsIn(t, file); got != "1" {
		t.Fatalf("rows after the commit: %q", got)
	}
}

// Switching a pinned editor's connection keeps it pinned, in its place.
func TestSwitchConnectionKeepsPin(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	one := addConn(a, db.Config{ID: "one", Name: "one", Engine: db.SQLite, Database: writeSQL(t, "1.sqlite", "")})
	addConn(a, db.Config{ID: "two", Name: "two", Engine: db.SQLite, Database: writeSQL(t, "2.sqlite", "")})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	first := newAppEditor(t, a, tt, one, "SELECT 1")
	second := newAppEditor(t, a, tt, one, "SELECT 2")
	a.focusedWindow().tabs().SetPinned(first, true)
	a.focusedWindow().tabs().SetPinned(second, true)
	a.SwitchConnection(first, "two")
	tt.Frame()
	q, ok := a.focusedWindow().tabs().At(0).(*query.Tab)
	if !ok || q.Conn.Config.Name != "two" || !a.focusedWindow().tabs().Pinned(q) || !a.focusedWindow().tabs().Pinned(a.focusedWindow().tabs().At(1)) {
		t.Fatalf("switched: %s", order(a.focusedWindow()))
	}
}

// A tab reopened that was open in another window, which comes forward,
// leaves that window's tabs where they are.
func TestReopenInAnotherWindow(t *testing.T) {
	t.Parallel()
	a, _ := tabsApp(t)
	other := a.openWindow()
	for _, tb := range plainTabs("p", "q", "r") {
		other.tabs().Add(tb)
	}
	a.closedTabs = append(a.closedTabs, closedTab{title: "r", at: 0, open: func() string { a.setFocusedWindow(other); return "" }})
	a.reopenTab()
	if got := order(other); got != "p q r" {
		t.Fatalf("the other window: %s", got)
	}
}

// A tab's places are where it runs, grouped by connection, problems
// first; its subtitle names one, its database, a count of databases, or
// the first connection and how many more; its tooltip lists them all.
func TestTabPlaces(t *testing.T) {
	t.Parallel()
	conn := func(name, database string, st connection.Status) *connection.Conn {
		return &connection.Conn{Config: db.Config{Name: name, Database: database}, Status: st, Err: "password authentication failed"}
	}
	a := conn("A", "app", connection.StatusConnected)
	b := conn("B", "", connection.StatusIdle)
	c := conn("C", "", connection.StatusFailed)
	place := func(cn *connection.Conn, database string) connection.Place {
		return connection.Place{Conn: cn, Database: database}
	}
	for _, tc := range []struct {
		places          []connection.Place
		subtitle, first string
	}{
		{nil, "", ""},
		{[]connection.Place{place(a, "")}, "A", "A"},
		{[]connection.Place{place(a, "other")}, "A · other", "A"},
		{[]connection.Place{place(a, ""), place(a, "other"), place(a, "")}, "A · 2 databases", "A"},
		{[]connection.Place{place(a, ""), place(b, ""), place(c, "")}, "C +2", "C"},
		{[]connection.Place{place(a, ""), place(b, "x")}, "B · x +1", "B"},
	} {
		groups := byConnection(tc.places)
		if got := placesSubtitle(groups); got != tc.subtitle {
			t.Errorf("%v: subtitle %q, want %q", tc.places, got, tc.subtitle)
		}
		if len(groups) > 0 && groups[0].conn.Config.Name != tc.first {
			t.Errorf("%v: first %s, want %s", tc.places, groups[0].conn.Config.Name, tc.first)
		}
	}
	tip := placesTooltip(byConnection([]connection.Place{place(a, ""), place(a, "other"), place(c, "")}))
	for _, line := range []string{"C — failed: password authentication failed", "A · app — connected", "A · other — connected"} {
		if !strings.Contains(tip, line) {
			t.Errorf("tooltip %q lacks %q", tip, line)
		}
	}
	if strings.Index(tip, "C —") > strings.Index(tip, "A · app") {
		t.Errorf("tooltip not problems first: %q", tip)
	}
}

// A dashboard on five connections shows three chips in the status bar,
// a failed one first, and the others behind "+2 more"; an editor in
// another database names it there.
func TestStatusBarPlaces(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	var panels []dashboard.Panel
	for _, name := range []string{"one", "two", "three", "four"} {
		addConn(a, db.Config{ID: name, Name: name, Engine: db.SQLite, Database: writeSQL(t, name+".sqlite", "")})
		panels = append(panels, dashboard.Panel{Title: name, Connection: name, SQL: "SELECT 1", View: dashboard.ViewValue, Width: 1})
	}
	broken := addConn(a, db.Config{ID: "broken", Name: "broken", Engine: db.SQLite, Database: filepath.Join(t.TempDir(), "no", "such", "x.sqlite")})
	panels = append(panels, dashboard.Panel{Title: "broken", Connection: "broken", SQL: "SELECT 1", View: dashboard.ViewValue, Width: 1})
	path := dashboard.File(p, "", "Five")
	(&dashboard.Dashboard{Name: "Five", Panels: panels}).Save(path, nil)
	tt := testutil.NewTester(t, a.viewMain, 1400, 800)
	a.openDashboard(p, path)
	four := a.connByID(p.Prefix + "four")
	testutil.WaitFor(t, tt, "the connections", func() bool {
		return broken.Status == connection.StatusFailed && four.Status == connection.StatusConnected
	})
	tt.Frame()
	groups := byConnection(tabPlaces(a.ActiveTab()))
	if len(groups) != 5 || groups[0].conn != broken {
		t.Fatalf("groups: %d, first %s", len(groups), groups[0].conn.Config.Name)
	}
	testutil.Snapshot(t, tt, "status-bar-five-connections")
	if !tt.HasText("+2 more") {
		t.Fatalf("no more button: %q", tt.Texts())
	}
	// The failed connection says so in its panel, without an alert, whose
	// backdrop would take the click.
	if a.frontAlert() != nil || !tt.HasText("Could not connect to broken: ") {
		t.Fatalf("alert %+v; texts %q", a.frontAlert(), tt.Texts())
	}
	if err := tt.Click("+2 more"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("four — connected") {
		t.Fatalf("+2 more opened no list: %q", tt.Texts())
	}
	if tt.HasText("broken — failed: " + widgets.FirstLine(broken.Err)) {
		t.Fatal("the failed connection is behind +2 more")
	}
	if err := chooseMenuItem(tt, "four — connected", "Disconnect"); err != nil {
		t.Fatalf("%v; texts %q", err, tt.Texts())
	}
	tt.Frame()
	if four.Status != connection.StatusIdle {
		t.Fatalf("four: %v", four.Status)
	}
	cn := a.connByID(p.Prefix + "one")
	q := newAppEditor(t, a, tt, cn, "SELECT 1")
	q.Database = "other"
	q.SyncSettings()
	tt.Frame()
	if !slices.Contains(tt.Texts(), "· other") {
		t.Fatalf("no database in the status bar: %q", tt.Texts())
	}
}

// A tab names its connection under its title only while another tab
// shares the title.
func TestTabSubtitleOnlyForSharedTitles(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	alpha := addConn(a, db.Config{ID: "alpha", Name: "alpha", Engine: db.SQLite, Database: ":memory:"})
	beta := addConn(a, db.Config{ID: "beta", Name: "beta", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1400, 800)
	a.main.tabs().Append(query.New(a, alpha, "", "report", "SELECT 1;"))
	a.main.tabs().Append(query.New(a, beta, "", "notes", "SELECT 1;"))
	tt.Frame()
	count := func(s string) int {
		n := 0
		for _, x := range tt.Texts() {
			if x == s {
				n++
			}
		}
		return n
	}
	alphas, betas := count("alpha"), count("beta")
	a.main.tabs().Append(query.New(a, beta, "", "report", "SELECT 1;"))
	tt.Frame()
	// Both report tabs name theirs; notes, alone, does not.
	if got := count("alpha") - alphas; got != 1 {
		t.Errorf("alpha shows %d more times, want 1 (the first report's subtitle)", got)
	}
	if got := count("beta") - betas; got != 1 {
		t.Errorf("beta shows %d more times, want 1 (the second report's subtitle)", got)
	}
}

// Close All Tabs' key closes every tab of the focused group but the pinned
// ones.
func TestCloseAllTabsKey(t *testing.T) {
	t.Parallel()
	a, tt := tabsApp(t)
	a.focusedWindow().tabs().SetPinned(a.focusedWindow().tabs().At(0), true)
	a.menuAction(keymap.CloseAllTabs)()
	tt.Frame()
	if got := order(a.focusedWindow()); got != "a*" {
		t.Fatalf("after Close All Tabs: %s", got)
	}
}

// A new editor on a Redis connection is its Redis tab, opened once.
func TestRedisTab(t *testing.T) {
	testutil.Integration(t)
	rs := redisserver.Get(t)
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "r", Name: "Cache", Engine: db.Engine(rs.Engine), Host: redisserver.Host, Port: rs.Port, Database: "2", Env: db.Staging})
	tt := testutil.NewTester(t, a.viewMain, 1100, 760)
	a.NewQueryTab(cn, "", "")
	testutil.WaitFor(t, tt, "the redis tab", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	if _, ok := a.focusedWindow().tabs().At(0).(*redis.Tab); !ok {
		t.Fatalf("tab %T", a.focusedWindow().tabs().At(0))
	}
	a.NewQueryTab(cn, "", "")
	tt.Frame()
	if a.focusedWindow().tabs().Len() != 1 || a.focusedWindow().tabs().ActiveIndex() != 0 {
		t.Fatalf("%d tabs, active %d", a.focusedWindow().tabs().Len(), a.focusedWindow().tabs().ActiveIndex())
	}
}

// reactiveTab is a tab whose title and busy state come from signals, counting
// how many times its View is mounted.
type reactiveTab struct {
	title  *ui.Signal[string]
	busy   *ui.Signal[bool]
	mounts int
}

func (t *reactiveTab) Title() string                { return t.title.Get() }
func (t *reactiveTab) Busy() bool                   { return t.busy.Get() }
func (t *reactiveTab) Connection() *connection.Conn { return nil }
func (t *reactiveTab) CloseReason() string          { return "" }
func (t *reactiveTab) Close()                       {}
func (t *reactiveTab) View() {
	t.mounts++
	ui.Text("reactive body")
}

// Updating a tab's title or busy state in the tab bar does not remount the
// active tab's view or remake reactive subtrees.
func TestTabBarUpdatesDoNotRemountActiveTab(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	rt := &reactiveTab{title: ui.NewSignal("first"), busy: ui.NewSignal(false)}
	a.AddTab(rt)
	a.AddTab(&plainTab{title: "other"})
	a.focusedWindow().tabs().SelectAt(0)
	tt := testutil.NewTester(t, a.viewMain, 1200, 700)
	tt.Frame()
	tt.Frame()

	mountsBefore := rt.mounts
	before := len(tt.Remakes())
	rt.title.Set("renamed")
	tt.Frame()
	rt.busy.Set(true)
	tt.Frame()
	rt.title.Set("done")
	rt.busy.Set(false)
	tt.Frame()

	if !tt.HasText("done") || !tt.HasText("reactive body") {
		t.Fatalf("tab bar did not update: %q", tt.Texts())
	}
	if rt.mounts != mountsBefore {
		t.Fatalf("active tab remounted %d times (before %d, after %d)", rt.mounts-mountsBefore, mountsBefore, rt.mounts)
	}
	if after := tt.Remakes()[before:]; len(after) != 0 {
		t.Fatalf("tab title/busy updates remade %d subtrees: %+v", len(after), after)
	}
}

// The tab bar exposes RoleTabList/RoleTab and supports Left/Right/Home/End
// keyboard navigation via ui.TabsBase while keeping active tab selection synced.
func TestTabBarKeyboardNavigation(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	a.AddTab(&plainTab{title: "alpha"})
	a.AddTab(&plainTab{title: "beta"})
	a.AddTab(&plainTab{title: "gamma"})
	a.focusedWindow().tabs().SelectAt(0)
	tt := testutil.NewTester(t, a.viewMain, 1200, 700)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleTabList, "Open tabs"); !ok {
		t.Fatalf("tab bar missing RoleTabList 'Open tabs'")
	}
	alphaTab, ok := tt.AccessByRole(ui.RoleTab, "alpha")
	if !ok || !alphaTab.Selected {
		t.Fatalf("alpha tab not found or not selected: found=%v selected=%v", ok, alphaTab.Selected)
	}

	// Click beta to focus inside the tab list, then steer with keyboard.
	if err := tt.Click("beta"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.ActiveTab().Title(); got != "beta" {
		t.Fatalf("after clicking beta, active=%q", got)
	}

	// Give the active RoleTab keyboard focus and navigate with arrows, Home, End.
	betaInfo, ok := tt.AccessByRole(ui.RoleTab, "beta")
	if !ok {
		t.Fatal("beta RoleTab missing")
	}
	tt.ClickAt(ui.Point{X: betaInfo.Bounds.X + betaInfo.Bounds.W/2, Y: betaInfo.Bounds.Y + betaInfo.Bounds.H/2})
	tt.Frame()

	// Ensure focus is on the tab bar (click focuses tab in TabsBase).
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if got := a.ActiveTab().Title(); got != "gamma" {
		t.Fatalf("after KeyRight from beta, active=%q, want gamma", got)
	}

	tt.Key(0, ui.KeyHome)
	tt.Frame()
	if got := a.ActiveTab().Title(); got != "alpha" {
		t.Fatalf("after KeyHome, active=%q, want alpha", got)
	}

	tt.Key(0, ui.KeyEnd)
	tt.Frame()
	if got := a.ActiveTab().Title(); got != "gamma" {
		t.Fatalf("after KeyEnd, active=%q, want gamma", got)
	}

	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if got := a.ActiveTab().Title(); got != "beta" {
		t.Fatalf("after KeyLeft from gamma, active=%q, want beta", got)
	}
	if betaInfo, ok := tt.AccessByRole(ui.RoleTab, "beta"); !ok || !betaInfo.Selected {
		t.Fatalf("beta RoleTab not selected after keyboard navigation: found=%v selected=%v", ok, betaInfo.Selected)
	}
}
