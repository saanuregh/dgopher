package app

import (
	"crypto/sha256"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// keyIs reports whether a key pressed is one of the action's of one key.
func keyIs(id string, mods ui.Modifiers, key ui.Key) bool {
	for _, b := range keymap.Bindings(id) {
		if !b.Keys.Sequence() && b.Keys.First == (keymap.Chord{Mods: mods, Key: key}) {
			return true
		}
	}
	return false
}

// viewMain is the main window's view function for single-window tests.
func (a *App) viewMain() { a.windowView(a.main)() }

func (a *App) closeTab(i int) {
	w := a.focusedWindow()
	if i < 0 || i >= w.tabs().Len() {
		return
	}
	a.closeTabOf(w.tabs().At(i))
}

// navRoots are the projects; one alone shows its sections, a level less
// deep, its name above the tree (sidebarBar).
func (a *App) navRoots() []navNode { return a.paneRoots(false) }

// navFileRoots are the roots of the pane of the projects' files: one
// project's sections, or several projects, each holding its own.
func (a *App) navFileRoots() []navNode { return a.paneRoots(true) }

// newTestApp returns an app with one project, in a folder of the test.
func newTestApp(t *testing.T) *App {
	t.Helper()
	a, _ := newAppWithProject(t, "proj")
	return a
}

// newAppWithProject returns an app with one project, in a folder of the
// test named name, and its store, for a second app to open again.
func newAppWithProject(t *testing.T, name string) (*App, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir(), storetest.MemorySecrets())
	if err != nil {
		t.Fatal(err)
	}
	a := startApp(t, st)
	if _, err := a.addProject(newProjectDir(t, name)); err != nil {
		t.Fatal(err)
	}
	return a, st
}

// newBareApp returns an app without a project, as at first start.
func newBareApp(t *testing.T) *App {
	t.Helper()
	st, err := store.Open(t.TempDir(), storetest.MemorySecrets())
	if err != nil {
		t.Fatal(err)
	}
	return startApp(t, st)
}

// startApp makes an app on st that quits, as on shutdown, when the test
// ends: before the test's folders are removed, as Windows cannot remove
// a file still open.
func startApp(t *testing.T, st *store.Store) *App {
	ui.TakeTurn(t)
	a := newApp(st, nil)
	t.Cleanup(checkStateReleased(t, a))
	return a
}

// waitIdle waits until no tab works on its own, as a table reading its
// first rows: a session one opened just before the test ends would reach
// it only in a frame after shutdown, and stay open.
func waitIdle(t *testing.T, a *App, tt *ui.Tester) {
	t.Helper()
	testutil.WaitFor(t, tt, "the tabs to be idle", func() bool {
		for _, tb := range a.everyTab() {
			if w, ok := tb.(widgets.Worker); ok && w.Busy() {
				return false
			}
		}
		return true
	})
}

// addConn adds a connection to the app's first project, trusted as one
// the user made, with its ID prefixed as the project's are.
func addConn(a *App, cfg db.Config) *connection.Conn {
	p := a.projects[0]
	cfg.ID = p.Prefix + cfg.ID
	cn := &connection.Conn{Config: cfg, Project: p}
	cn.Reset()
	a.ensureConnSig(cn)
	a.conns = append(a.conns, cn)
	a.bumpConns()
	a.trust(cn)
	return cn
}

// importNew imports a file into a new table of cn, and waits for it.
func importNew(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn, schema, path string, edit func(*importState)) *importState {
	t.Helper()
	a.startImport(cn, "", schema, nil, path)
	x := a.dialogSlots.importing.Peek()
	testutil.WaitFor(t, tt, "the file", func() bool { return !x.loading.Peek() })
	if x.err.Peek() != "" {
		t.Fatal(x.err.Peek())
	}
	if edit != nil {
		edit(x)
	}
	a.confirmImport(x)
	confirmIfAsked(a)
	testutil.WaitFor(t, tt, "the import", func() bool { return !x.running.Peek() })
	return x
}

// runFile surveys a file of SQL, then runs it as the dialog's Run does,
// agreeing to what the policy asks.
func runFile(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn, path string, edit func(*sqlFileRun)) *sqlFileRun {
	t.Helper()
	a.startSQLFileRun(cn, "", path, "")
	x := a.dialogSlots.sqlFile.Peek()
	testutil.WaitFor(t, tt, "the survey", func() bool { return !x.reading.Peek() })
	if edit != nil {
		edit(x)
	}
	a.confirmSQLFile(x)
	confirmIfAsked(a)
	testutil.WaitFor(t, tt, "the run", func() bool { return !x.running.Peek() })
	return x
}

// copyTables copies tables of a schema into a target, in the mode
// given, and waits for the copy to end.
func copyTables(t *testing.T, a *App, tt *ui.Tester, from *connection.Conn, schema string, tables []string, to *connection.Conn, toSchema string, mode int) *copyDialog {
	t.Helper()
	a.openCopy(from, "", schema, tables)
	x := a.dialogSlots.copying.Peek()
	x.target.label.Set(targetLabel(to))
	tt.Frame()
	x.target.schema.Set(toSchema)
	x.mode.Set(mode)
	tt.Frame()
	a.startCopy(x)
	confirmIfAsked(a)
	testutil.WaitFor(t, tt, "the copy", func() bool { return !x.running.Peek() && (x.done.Peek() || x.err.Peek() != "") })
	return x
}

// fillTable fills a table with generated rows, as the dialog suggests
// them after set changes them, and waits for the fill to end.
func fillTable(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn, schema, table, rows string, set func(x *fillDialog)) *fillDialog {
	t.Helper()
	a.openFill(cn, "", db.Object{Schema: schema, Name: table, Kind: db.KindTable})
	x := a.dialogSlots.filling.Peek()
	testutil.WaitFor(t, tt, "the columns", func() bool { return !x.loading.Peek() })
	if x.err.Peek() != "" {
		t.Fatalf("%s: %s", table, x.err.Peek())
	}
	x.count.Set(rows)
	if set != nil {
		set(x)
	}
	tt.Frame()
	a.startFill(x)
	confirmIfAsked(a)
	testutil.WaitFor(t, tt, "the fill", func() bool { return !x.running.Peek() })
	return x
}

func queryInt(t *testing.T, d *db.DB, q string) int {
	t.Helper()
	var n int
	if err := d.SQL.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(q, err)
	}
	return n
}

// hasExact reports whether a text or label of the last frame is s.
func hasExact(tt *ui.Tester, s string) bool {
	_, ok := tt.Find(s)
	return ok
}

// newAppEditor opens an editor on a new query file of the connection, as
// the active tab.
func newAppEditor(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn, text string) *query.Tab {
	t.Helper()
	w := a.focusedWindow()
	n := w.tabs().Len()
	a.NewQueryTab(cn, "", text)
	testutil.WaitFor(t, tt, "the editor", func() bool { return w.tabs().Len() == n+1 })
	return a.ActiveTab().(*query.Tab)
}

// resultRows reports whether the editor's run ended with a result of n
// rows, any number when n < 0.
func resultRows(tt *ui.Tester, q *query.Tab, n int) bool {
	got, ok := resultCount(tt, q)
	return ok && (n < 0 || got == n)
}

// resultCount reads the row count of the editor's result from its status:
// all rows read, or a page with more to scroll to. A result cut short says
// so in other words and does not count.
func resultCount(tt *ui.Tester, q *query.Tab) (int, bool) {
	if q.Running {
		return 0, false
	}
	for _, s := range tt.Texts() {
		var n int
		if _, err := fmt.Sscanf(s, "%d row", &n); err == nil && (s == widgets.Count(n, "row") || s == widgets.Count(n, "row")+" loaded") {
			return n, true
		}
	}
	return 0, false
}

// newProjectDir makes an empty folder for a project.
func newProjectDir(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// stepperClearOf fails the test when the first number input's + button
// reaches into the text after it.
func stepperClearOf(t *testing.T, tt *ui.Tester, after string) {
	t.Helper()
	plus, ok := tt.Find("Increase")
	next, ok2 := tt.Find(after)
	if !ok || !ok2 {
		t.Fatalf("no stepper or %q: %q", after, tt.Texts())
	}
	if plus.X+plus.W > next.X {
		t.Fatalf("the + button (x %.0f..%.0f) covers %q (from x %.0f)", plus.X, plus.X+plus.W, after, next.X)
	}
}

// legacyPasswordKey is the keychain key a password was kept under before
// the key named the proxy, the client certificate, the jump hosts and the
// identity.
func legacyPasswordKey(cfg *db.Config) string {
	where := fmt.Sprintf("%s|%s|%d|%s|%s|%v|%s|%d|%s", cfg.Engine, cfg.Host, cfg.Port, cfg.User, cfg.Database,
		cfg.SSH.Enabled, cfg.SSH.Host, cfg.SSH.Port, cfg.SSH.User)
	sum := sha256.Sum256([]byte(where))
	return "conn/" + cfg.ID + "/" + hex.EncodeToString(sum[:6]) + "/password"
}

// shown reports whether a field labelled label is on screen.
func shown(tt *ui.Tester, label string) bool {
	_, ok := tt.Find(label)
	return ok
}

// chooseMenuItem chooses a menu item under either SystemMenus or PopoverMenus
// (MyGo 1.0's Tester.ChooseMenuItem only inspects system menus).
func chooseMenuItem(tt *ui.Tester, path ...string) error {
	if tt.SystemMenu() != nil {
		return tt.ChooseMenuItem(path...)
	}
	if len(path) == 0 {
		return fmt.Errorf("ui: empty menu path")
	}
	for _, sub := range path[:len(path)-1] {
		if err := tt.Hover(sub); err != nil {
			return err
		}
		tt.Frame()
	}
	return tt.Click(path[len(path)-1])
}
