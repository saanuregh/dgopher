package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/query"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// A key recorded for an action is kept in keymap.json and works; one
// another action has is refused; Reset gives the action its own back.
func TestKeysEditor(t *testing.T) {
	a := newTestApp(t)
	defer func() {
		keymap.Use(nil)
		keymap.NotifyReload()
	}()
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	ke := newKeysEditor()
	ke.recording.Set(keymap.Format)
	a.dialogSlots.keys.Set(ke)
	testutil.WaitFor(t, tt, "the recorder", func() bool { return testutil.HasTextContaining(tt, "Press a key") })
	tt.Frame()
	tt.Key(ui.Alt|ui.Shift, ui.KeyF)
	tt.Frame()
	tt.Key(0, ui.KeyEnter) // one key, not two
	tt.Frame()
	file, _ := a.st.ReadFile(keymap.FileName)
	if !strings.Contains(string(file), `"alt-shift-f": "editor::Format"`) || !keyIs(keymap.Format, ui.Alt|ui.Shift, ui.KeyF) || !keyIs(keymap.Format, ui.Cmd|ui.Shift, ui.KeyF) {
		t.Fatalf("format's keys %v, recording %q, file:\n%s", keymap.Bindings(keymap.Format), ke.recording.Peek(), file)
	}

	// Two keys in a row.
	ke.recording.Set(keymap.Explain)
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyX)
	tt.Frame()
	if !slices.ContainsFunc(keymap.Bindings(keymap.Explain), func(b keymap.Binding) bool { return b.Keys.String() == "cmd-k cmd-x" }) {
		t.Fatalf("explain's keys %v", keymap.Bindings(keymap.Explain))
	}

	ke.recording.Set(keymap.Explain)
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyP)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if ke.err.Peek() == "" || keyIs(keymap.Explain, ui.Cmd, ui.KeyP) {
		t.Fatalf("explain took the file finder's key: %q", ke.err.Peek())
	}
	testutil.Snapshot(t, tt, "keys-editor")

	ke.filter.Set("format")
	tt.Frame()
	if err := tt.Click("Reset"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	file, _ = a.st.ReadFile(keymap.FileName)
	if strings.Contains(string(file), "editor::Format") || keymap.Changed(keymap.Format) {
		t.Fatalf("format not reset:\n%s", file)
	}
}

// keymap.json changed on disk is read again; the settings' keys of an
// older version move there; two keys in a row run their action.
func TestKeymapFile(t *testing.T) {
	a := newTestApp(t)
	defer func() {
		keymap.Use(nil)
		keymap.NotifyReload()
	}()
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	tt.Frame()
	if err := a.st.WriteFile(keymap.FileName, []byte(`// mine
[{"bindings": {"cmd-k cmd-h": "workspace::QueryHistory",}}]`)); err != nil {
		t.Fatal(err)
	}
	a.keymapFile.checkedAt = time.Time{}
	a.keymapFile.modTime = time.Time{}
	tt.Advance(time.Second)
	tt.Frame()
	if keymap.Label(keymap.History) == keymap.Of(ui.Cmd, ui.KeyY).Label() {
		t.Fatalf("not read again: %v %v", keymap.Bindings(keymap.History), a.keymapFile.errs)
	}
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if keymap.PendingIn(a.main.ctx) == "" {
		t.Fatal("the first key is not waiting")
	}
	tt.Key(ui.Cmd, ui.KeyH)
	tt.Frame()
	tt.Frame()
	if a.dialogSlots.history.Peek() == nil {
		t.Fatal("cmd-k cmd-h did not open the history")
	}

	b := newTestApp(t)
	b.settings.Keys = map[string][]string{"editor.format": {"Alt+Shift+F"}}
	if err := os.Remove(filepath.Join(b.st.Dir(), keymap.FileName)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	b.loadKeymap()
	file, _ := b.st.ReadFile(keymap.FileName)
	if b.settings.Keys != nil || !strings.Contains(string(file), `"alt-shift-f": "editor::Format"`) {
		t.Fatalf("not moved: %v\n%s", b.settings.Keys, file)
	}
}

// A dialog does what it is for with its key from any of its fields, and
// the key changed in the settings does it in its place.
func TestDialogKey(t *testing.T) {
	a := newTestApp(t)
	defer func() {
		keymap.Use(nil)
		keymap.NotifyReload()
	}()
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	var renamed []string
	ask := func() {
		a.openRename("Rename", "new", "", func(n string) error { renamed = append(renamed, n); return nil })
		tt.Frame()
		tt.Frame()
	}
	ask()
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if len(renamed) != 1 || renamed[0] != "new" {
		t.Fatalf("renamed %q", renamed)
	}
	keymap.SetBindings(keymap.ConfirmDialog, []keymap.Binding{{Keys: keymap.Of(ui.Alt, ui.KeyEnter)}})
	keymap.NotifyReload()
	ask()
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyEnter)
	tt.Frame()
	if len(renamed) != 2 {
		t.Fatalf("with the key changed, renamed %q", renamed)
	}
}

// ⌘1…⌘9 put the keys in the tab chosen: an editor's text, a table's rows.
func TestTabKeyFocus(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	a.openSample()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	cn := a.focusedWindow().tabs().At(0).(*query.Tab).Conn
	testutil.WaitFor(t, tt, "objects", func() bool { return cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] != nil })
	for _, o := range cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] {
		if o.Name == "orders" {
			a.OpenTable(cn, "", o, dataview.PageData)
		}
	}
	testutil.WaitFor(t, tt, "rows", func() bool { return testutil.HasTextContaining(tt, " rows") && tt.HasText("status") })
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	tt.Frame()
	if !a.focusedWindow().tabs().At(0).(*query.Tab).Editor.HasFocus() {
		t.Fatal("⌘1 left the editor without the keys")
	}
	tt.Key(ui.Cmd, ui.Key2)
	tt.Frame()
	tt.Frame()
	rowsFocused := tt.Focused("paid") || tt.Focused("shipped") || tt.Focused("new") || tt.Focused("cancelled")
	if a.focusedWindow().focusWant.Peek().Target != host.FocusNone || !rowsFocused {
		t.Fatalf("⌘2 left the rows without the keys: focus wanted %q", a.focusedWindow().focusWant.Peek().Target)
	}
}

// A table chosen in the navigator takes the keys of its menu's items.
func TestNavigatorObjectKeys(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	a.openSample()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	cn := a.focusedWindow().tabs().At(0).(*query.Tab).Conn
	testutil.WaitFor(t, tt, "objects", func() bool { return cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] != nil })
	a.nav.expand(navNode{kind: nodeConn, conn: cn.Config.ID})
	a.nav.expand(navNode{kind: nodeSchema, conn: cn.Config.ID, schema: "main"})
	a.nav.expand(navNode{kind: nodeFolder, conn: cn.Config.ID, schema: "main", folder: folderTables})
	orders := navNode{kind: nodeObject, conn: cn.Config.ID, schema: "main", name: "orders"}
	testutil.WaitFor(t, tt, "orders", func() bool {
		for i := range a.nav.tree.Rows() {
			if a.nav.tree.Item(i) == orders {
				a.nav.tree.selectIndex(i)
				return true
			}
		}
		return false
	})
	a.focusedWindow().requestFocus(host.FocusNav)
	tt.Frame()
	tt.Frame()
	var copied string
	a.system.clipboard = func(s string) { copied = s }
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if copied != `"main"."orders"` {
		t.Fatalf("copied %q", copied)
	}
	tt.Key(0, ui.KeyF4)
	testutil.WaitFor(t, tt, "the structure", func() bool {
		tb, ok := a.ActiveTab().(*dataview.TableTab)
		return ok && tb.Page.Peek() == dataview.PageStructure
	})
	a.focusedWindow().requestFocus(host.FocusNav)
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyDelete)
	testutil.WaitFor(t, tt, "the DROP", func() bool {
		q, ok := a.ActiveTab().(*query.Tab)
		return ok && strings.Contains(q.Editor.Text(), `DROP TABLE "main"."orders";`)
	})
}

// On a table, ⌘L focuses the WHERE; pressed there, the quick filter.
func TestFilterKeyTwice(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	a.openSample()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	cn := a.focusedWindow().tabs().At(0).(*query.Tab).Conn
	testutil.WaitFor(t, tt, "objects", func() bool { return cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] != nil })
	for _, o := range cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] {
		if o.Name == "orders" {
			a.OpenTable(cn, "", o, dataview.PageData)
		}
	}
	testutil.WaitFor(t, tt, "rows", func() bool { return testutil.HasTextContaining(tt, " rows") })
	tt.Key(ui.Cmd, ui.KeyL)
	tt.Frame()
	tt.Frame()
	if !tt.Focused("Filter") {
		t.Fatal("⌘L did not focus the WHERE")
	}
	tt.Key(ui.Cmd, ui.KeyL)
	tt.Frame()
	tt.Frame()
	if !tt.Focused("Filter rows") || a.focusedWindow().focusWant.Peek().Target != host.FocusNone {
		t.Fatalf("⌘L again did not focus the quick filter: focus wanted %q", a.focusedWindow().focusWant.Peek().Target)
	}
}

func TestKeyboard(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := writeSQL(t, "k.sqlite", "")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.viewMain, 1200, 760)
	connectNow(t, a, tt, cn)
	cn.DB().SQL.Exec("CREATE TABLE notes (id INTEGER PRIMARY KEY, title TEXT)")
	cn.DB().SQL.Exec("INSERT INTO notes (title) VALUES ('a'), ('b')")
	a.NewQueryTab(cn, "", "SELECT * FROM notes;")
	a.NewQueryTab(cn, "", "SELECT 2;")
	tt.Frame()
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if a.focusedWindow().tabs().ActiveIndex() != 0 {
		t.Fatalf("⌘1: tab %d", a.focusedWindow().tabs().ActiveIndex())
	}
	tt.Key(ui.Cmd, ui.Key9)
	tt.Frame()
	if a.focusedWindow().tabs().ActiveIndex() != 1 {
		t.Fatalf("⌘9: tab %d", a.focusedWindow().tabs().ActiveIndex())
	}
	// ⌘K ⌘0: the navigator has the keyboard; ↵ connects and opens.
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	tt.Frame()
	if a.focusedWindow().focusWant.Peek().Target != host.FocusNone || !tt.Focused("Navigator") && !tt.Focused("lite") {
		t.Fatalf("⌘K ⌘0: focus still wanted %q", a.focusedWindow().focusWant.Peek().Target)
	}
	// ⌘⇧J goes from the editor to the results and back.
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	q := a.focusedWindow().tabs().At(0).(*query.Tab)
	testutil.SetCaret(tt, q.Editor, 3)
	tt.Key(ui.Cmd, ui.KeyEnter)
	testutil.WaitFor(t, tt, "results", func() bool { return resultRows(tt, q, -1) })

	q.Editor.Focus()
	tt.Frame()
	tt.Frame()
	tt.Key(ui.Cmd|ui.Shift, ui.KeyJ)
	tt.Frame()
	tt.Frame()
	if a.focusedWindow().focusWant.Peek().Target != host.FocusNone || q.Editor.HasFocus() {
		t.Fatalf("⌘⇧J: focus wanted %q, editor focused %v", a.focusedWindow().focusWant.Peek().Target, q.Editor.HasFocus())
	}
	// F1 lists the keys.
	tt.Key(0, ui.KeyF1)
	tt.Frame()
	if a.dialogSlots.shortcuts.Peek() == nil || !tt.HasText("Keyboard Shortcuts") {
		t.Fatal("F1 showed no shortcuts")
	}
	testutil.Snapshot(t, tt, "shortcuts")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.dialogSlots.shortcuts.Peek() != nil || tt.HasText("Keyboard Shortcuts") {
		t.Fatal("Escape left the shortcuts open")
	}
}

func TestFileURL(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in, want string
	}{
		{"/home/alice/keymap.json", "file:///home/alice/keymap.json"},
		{"/home/alice/my config/keymap.json", "file:///home/alice/my%20config/keymap.json"},
		{"C:/Users/alice/AppData/Roaming/DGopher/keymap.json", "file:///C:/Users/alice/AppData/Roaming/DGopher/keymap.json"},
		{"C:/Users/alice smith/keymap.json", "file:///C:/Users/alice%20smith/keymap.json"},
	}
	for _, tc := range cases {
		if got := fileURL(tc.in); got != tc.want {
			t.Errorf("fileURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
