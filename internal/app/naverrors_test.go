package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"
)

// failCatalog connects an in-memory SQLite and makes its tables fail to
// read with full, returning the schema's key.
func failCatalog(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn, full string) connection.SchemaKey {
	t.Helper()
	testutil.WaitFor(t, tt, "the tables", func() bool { return len(cn.Objects) > 0 })
	var key connection.SchemaKey
	for k := range cn.Objects {
		key = k
	}
	delete(cn.Objects, key)
	cn.LoadErr[key] = full
	cn.Changed()
	return key
}

// clearNavAlerts removes every queued alert through removeAlert so reactive
// alert overlays unmount cleanly.
func clearNavAlerts(a *App) {
	for al := a.frontAlert(); al != nil; al = a.frontAlert() {
		a.removeAlert(al)
	}
}

// clearNavFlows removes every queued connect flow through dropFlow so reactive
// connect overlays unmount cleanly.
func clearNavFlows(a *App) {
	for fl := a.frontFlow(); fl != nil; fl = a.frontFlow() {
		a.dropFlow(fl)
	}
}

// countAlerts counts the alerts queued with title.
func countAlerts(a *App, title string) int {
	n := 0
	for _, al := range a.alerts {
		if al.report.Title == title {
			n++
		}
	}
	return n
}

// A catalog error raises its dialog the first time its row shows, once
// however many frames show it; after Refresh, a new failure raises again.
func TestCatalogErrorRaisesDialogOnce(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.windowView(a.main), 1200, 760)
	a.activate(navNode{kind: nodeConn, conn: cn.Config.ID})
	key := failCatalog(t, a, tt, cn, "permission denied for schema main")
	for range 4 {
		tt.Frame()
	}
	if got := countAlerts(a, "Could not read the tables"); got != 1 {
		t.Fatalf("raised %d times, want 1", got)
	}
	if rep := a.frontAlert().report; rep.Detail != "permission denied for schema main" || len(rep.Actions) != 1 || rep.Actions[0].Label != "Refresh" {
		t.Fatalf("the alert: %+v", rep)
	}
	clearNavAlerts(a)
	for range 4 {
		tt.Frame()
	}
	if got := countAlerts(a, "Could not read the tables"); got != 0 {
		t.Fatalf("raised again %d times while the error stayed", got)
	}
	a.refresh(cn)
	testutil.WaitFor(t, tt, "the tables again", func() bool { return cn.LoadErr[key] == "" && len(cn.Objects) > 0 })
	failCatalog(t, a, tt, cn, "permission denied for schema main")
	for range 3 {
		tt.Frame()
	}
	if got := countAlerts(a, "Could not read the tables"); got != 1 {
		t.Fatalf("after Refresh, a new failure raised %d times, want 1", got)
	}
}

// An error note takes the keyboard's choice; Enter on it raises its dialog.
func TestErrorRowTakesKeyboardSelection(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.windowView(a.main), 1200, 760)
	a.activate(navNode{kind: nodeConn, conn: cn.Config.ID})
	failCatalog(t, a, tt, cn, "permission denied for schema main")
	tt.Frame()
	clearNavAlerts(a)
	tt.Frame()
	at := -1
	for i := range a.nav.tree.Rows() {
		if _, ok := a.nav.errors[a.nav.tree.Item(i)]; ok {
			at = i
		}
	}
	if at < 1 {
		t.Fatalf("no error row in the tree")
	}
	testutil.Snapshot(t, tt, "sidebar-catalog-error")
	a.nav.tree.selectIndex(at - 1)
	a.nav.tree.chose = a.nav.tree.Item(at - 1)
	a.focusedWindow().requestFocus(host.FocusNav)
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if got := a.nav.tree.indexOf(a.nav.tree.sel.Peek()); got != at {
		t.Fatalf("down chose row %d, want the error's %d", got, at)
	}
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the alert", func() bool { return a.frontAlert() != nil })
	if rep := a.frontAlert().report; rep.Title != "Could not read the tables" {
		t.Fatalf("the alert: %+v", rep)
	}
}

// A connection that failed inline raises nothing; Enter or a click on its
// row then raises its error instead of connecting again.
func TestFailedConnectionRowOpensErrorDialog(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "x", Database: "x"})
	tt := testutil.NewTester(t, a.windowView(a.main), 1200, 760)
	a.ConnectInline(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	tt.Frame()
	tt.Frame()
	if a.frontAlert() != nil {
		t.Fatalf("an inline failure raised %+v", a.frontAlert().report)
	}
	node := navNode{kind: nodeConn, conn: cn.Config.ID}
	at := -1
	for i := range a.nav.tree.Rows() {
		if a.nav.tree.Item(i) == node {
			at = i
		}
	}
	if at < 0 {
		t.Fatalf("no row of the connection")
	}
	a.nav.tree.selectIndex(at)
	a.nav.tree.chose = a.nav.tree.Item(at)
	a.focusedWindow().requestFocus(host.FocusNav)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the alert", func() bool { return a.frontAlert() != nil })
	check := func(how string) {
		t.Helper()
		rep := a.frontAlert().report
		var labels []string
		for _, act := range rep.Actions {
			labels = append(labels, act.Label)
		}
		if rep.Title != "Could not connect to pg" || rep.Hint != db.ProblemRefused.Hint() || rep.Detail != cn.Err || !slices.Equal(labels, []string{"Edit Connection", "Retry"}) || cn.Status != connection.StatusFailed {
			t.Fatalf("%s: the alert %+v, status %v", how, rep, cn.Status)
		}
	}
	check("Enter")
	clearNavAlerts(a)
	tt.Frame()
	if err := tt.Click("pg"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the alert", func() bool { return a.frontAlert() != nil })
	check("click")
	if got := countAlerts(a, "Could not connect to pg"); got != 1 {
		t.Fatalf("a click raised %d alerts", got)
	}
}

// Pressing mouse-down on a failed connection row (e.g. starting a drag) must
// not open the error dialog; a normal click (press + release without drag) does.
func TestNavErrorOpensOnClickNotPointerDown(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "x", Database: "x"})
	tt := testutil.NewTester(t, a.windowView(a.main), 1200, 760)
	a.ConnectInline(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	tt.Frame()
	r, ok := tt.Find("pg")
	if !ok {
		t.Fatalf("failed connection row not found: %q", tt.Texts())
	}
	center := ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}

	// PointerDown alone must not open the error dialog.
	tt.Press(center, 0)
	tt.Frame()
	tt.Frame()
	if a.frontAlert() != nil {
		t.Fatalf("PointerDown alone opened error dialog: %+v", a.frontAlert().report)
	}

	// Dragging away and releasing must not open the error dialog.
	tt.MoveTo(ui.Point{X: center.X + 40, Y: center.Y})
	tt.Release(ui.Point{X: center.X + 40, Y: center.Y})
	tt.Frame()
	tt.Frame()
	if a.frontAlert() != nil {
		t.Fatalf("drag from failed connection row opened error dialog: %+v", a.frontAlert().report)
	}

	// Dragging outside the row and releasing outside must not leave a stale
	// pressed state that fires on a later drag-in release from outside.
	outside := ui.Point{X: center.X, Y: center.Y + 80}
	tt.Press(center, 0)
	tt.MoveTo(outside)
	tt.Release(outside)
	tt.Frame()
	tt.Press(outside, 0)
	tt.MoveTo(center)
	tt.Release(center)
	tt.Frame()
	tt.Frame()
	if a.frontAlert() != nil {
		t.Fatalf("drag-out then drag-in release opened error dialog: %+v", a.frontAlert().report)
	}

	// A normal click (press + release at same point) opens the error dialog.
	tt.ClickAt(center)
	testutil.WaitFor(t, tt, "the alert", func() bool { return a.frontAlert() != nil })
	if rep := a.frontAlert().report; rep.Title != "Could not connect to pg" {
		t.Fatalf("unexpected alert on click: %+v", rep)
	}
}

// A failed connection shows no note under its row: the ⚠ on it says it.
func TestFailedConnectionHasNoHintRow(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "x", Database: "x"})
	tt := testutil.NewTester(t, a.windowView(a.main), 1200, 760)
	a.nav.expand(navNode{kind: nodeConn, conn: cn.Config.ID})
	a.ConnectInline(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	tt.Frame()
	if slices.Contains(tt.Texts(), db.ProblemRefused.Hint()) {
		t.Fatalf("a hint row in %q", tt.Texts())
	}
	for i := range a.nav.tree.Rows() {
		if n := a.nav.tree.Item(i); n.kind == nodeInfo && n.conn == cn.Config.ID {
			t.Fatalf("a note under the failed connection: %+v", n)
		}
	}
	testutil.Snapshot(t, tt, "sidebar-failed-connection")
}

// A failed connection's card on the start page says so, with a Retry that
// connects again; a click elsewhere on the card still opens an editor.
func TestWelcomeCardShowsFailure(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "x", Database: "x"})
	tt := testutil.NewTester(t, a.viewMain, 1200, 760)
	a.ConnectInline(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	tt.Frame()
	testutil.Snapshot(t, tt, "welcome-card-failed")
	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("no Retry in %q: %v", tt.Texts(), err)
	}
	testutil.WaitFor(t, tt, "the alert", func() bool { return failureShown(a) != nil && len(a.flows) == 1 })
	if n := a.focusedWindow().tabs().Len(); n != 0 {
		t.Fatalf("Retry opened %d tabs", n)
	}
	clearNavFlows(a)
	tt.Frame()
	if err := tt.Click("Open pg"); err != nil {
		t.Fatal(err)
	}
	if got := openedOn(a, cn, 0); !strings.HasPrefix(got, "tabs+1 (editor)") {
		t.Fatalf("a click on the card: %s", got)
	}
}
