package app

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/state"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The layout is kept in the UI state file as it changes, and read back by
// the next run; a sidebar width the settings kept comes over once.
func TestLayoutPersists(t *testing.T) {
	t.Parallel()
	cfg, data := t.TempDir(), t.TempDir()
	st, err := store.Open(cfg, storetest.MemorySecrets())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveJSON("settings.json", map[string]any{"theme": "dark", "sidebarWidth": 333}); err != nil {
		t.Fatal(err)
	}
	run := func() (*App, *ui.Tester) {
		db, err := state.OpenUI(data)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		a := startApp(t, st)
		a.useUIState(db)
		return a, testutil.NewTester(t, a.viewMain, 1000, 600)
	}

	a, tt := run()
	if a.layout.SidebarWidth.Peek() != 333 {
		t.Fatalf("the settings' sidebar width did not come over: %v", a.layout.SidebarWidth.Peek())
	}
	tt.Frame()
	if err := tt.Click("Hide Sidebar"); err != nil {
		t.Fatal(err)
	}
	a.layout.EditorPercent.Set(60)
	a.layout.RedisPanelHeight.Set(300) // as dragged
	// Values that start empty are kept as the others are.
	a.layout.ChatWidth.Set(420)
	a.layout.NavFilesHeight.Set(180)
	a.layout.NavClosed.Set("connections:/p")
	tt.Advance(400 * time.Millisecond)

	a, tt = run()
	want := widgets.DefaultLayout()
	want.SidebarWidth, want.SidebarHidden, want.EditorPercent, want.RedisPanelHeight = 333, true, 60, 300
	want.ChatWidth, want.NavFilesHeight, want.NavClosed = 420, 180, "connections:/p"
	if got := a.layout.Peek(); got != want {
		t.Fatalf("the next run's layout %+v, want %+v", got, want)
	}
	// And one set back to empty is empty in the run after.
	a.layout.ChatWidth.Set(0)
	a.layout.NavClosed.Set("")
	tt.Advance(400 * time.Millisecond)
	a, _ = run()
	want.ChatWidth, want.NavClosed = 0, ""
	if got := a.layout.Peek(); got != want {
		t.Fatalf("after two values were emptied, the next run's layout %+v, want %+v", got, want)
	}
}

// An editor the next run restores takes the percentage above its results
// dragged last, as a new one does.
func TestRestoredEditorTakesSavedPercent(t *testing.T) {
	t.Parallel()
	cfg, data, projDir := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(projDir, 0o755)
	hint := "Output" // the button in the results' bar
	run := func() (*App, *ui.Tester) {
		st, err := store.Open(cfg, storetest.MemorySecrets())
		if err != nil {
			t.Fatal(err)
		}
		uiDB, err := state.OpenUI(data)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { uiDB.Close() })
		ui.TakeTurn(t)
		a := newApp(st, uiDB)
		t.Cleanup(a.shutdown)
		return a, testutil.NewTester(t, a.viewMain, 1000, 700)
	}
	// resultsTop is where the results under the editor start, once it
	// connects.
	resultsTop := func(a *App, tt *ui.Tester) float32 {
		t.Helper()
		q := a.ActiveTab().(*query.Tab)
		a.Connect(q.Conn, nil)
		testutil.WaitFor(t, tt, "the results' bar", func() bool { return q.Conn.Status == connection.StatusConnected && tt.HasText(hint) })
		r, _ := tt.Find(hint)
		return float32(r.Y)
	}

	a, tt := run()
	p, err := a.addProject(projDir)
	if err != nil {
		t.Fatal(err)
	}
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	a.saveProject(p)
	newAppEditor(t, a, tt, cn, "SELECT 1;")
	before := resultsTop(a, tt)
	a.layout.EditorPercent.Set(a.layout.EditorPercent.Peek() + 25) // as dragged
	tt.Advance(400 * time.Millisecond)
	a.saveWorkspace(true)

	b, tt2 := run()
	if b.focusedWindow().tabs().Len() != 1 {
		t.Fatalf("restored %d tabs", b.focusedWindow().tabs().Len())
	}
	// A quarter of a room some 600 high.
	if after := resultsTop(b, tt2); after < before+100 || after > before+200 {
		t.Fatalf("the restored editor's results start at %v, %v before: want about 150 lower", after, before)
	}
}

// MyGo's window states are kept in the UI state file: nothing saved loads
// as none, and what is saved, the next run loads back.
func TestWindowStateInUIState(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	open := func() *state.DB {
		uiDB, err := state.OpenUI(data)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { uiDB.Close() })
		return uiDB
	}
	if got, err := (windowStates{open()}).LoadWindowStates(); len(got) != 0 || err != nil {
		t.Fatalf("nothing saved loads %v, %v", got, err)
	}
	saved := map[string]mygo.WindowState{"main": {X: 40, Y: 50, Width: 800, Height: 600, Maximized: true}}
	if err := (windowStates{open()}).SaveWindowStates(saved); err != nil {
		t.Fatal(err)
	}
	if got, err := (windowStates{open()}).LoadWindowStates(); err != nil || !maps.Equal(got, saved) {
		t.Fatalf("the next run loads %v, %v; want %v", got, err, saved)
	}
}
