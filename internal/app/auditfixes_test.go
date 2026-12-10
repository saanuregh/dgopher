package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"

	"github.com/egoist/mygo/ui"
)

// writeCSV writes a small CSV file and returns its path.
func writeCSV(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "people.csv")
	if err := os.WriteFile(path, []byte("id,name\n1,Ada\n2,Grace\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// An import dialog whose connection was dropped draws without the pool,
// and refuses to import.
func TestImportAfterDisconnect(t *testing.T) {
	a, tt, cn, _ := liteApp(t, "")
	a.startImport(cn, "", "main", nil, writeCSV(t))
	x := a.dialogSlots.importing
	testutil.WaitFor(t, tt, "the file", func() bool { return !x.loading && x.file != nil })
	a.dropConnection(cn, "test")
	tt.Frame()
	tt.Frame()
	a.confirmImport(x)
	if x.err == "" || x.running {
		t.Fatalf("imported without a connection: err %q", x.err)
	}
}

// An open import dialog holds its connection, as the copy dialog does,
// so the idle disconnect leaves it.
func TestImportHoldsConnection(t *testing.T) {
	a, tt, cn, _ := liteApp(t, "")
	tt.Frame()
	if a.connectionHeld(cn) {
		t.Skip("held without the dialog")
	}
	a.startImport(cn, "", "main", nil, writeCSV(t))
	if !a.connectionHeld(cn) {
		t.Fatal("an open import dialog does not hold its connection")
	}
	a.dialogSlots.importing.open = false
	tt.Frame()
	if a.connectionHeld(cn) {
		t.Fatal("a closed import dialog holds its connection")
	}
}

// A re-read that fails leaves no file to import.
func TestImportFailedRereadClearsFile(t *testing.T) {
	a, tt, cn, _ := liteApp(t, "")
	a.startImport(cn, "", "main", nil, writeCSV(t))
	x := a.dialogSlots.importing
	testutil.WaitFor(t, tt, "the file", func() bool { return !x.loading && x.file != nil })
	x.path = filepath.Join(t.TempDir(), "gone.csv")
	a.readImportFile(x)
	testutil.WaitFor(t, tt, "the re-read", func() bool { return !x.loading })
	if x.file != nil || x.err == "" {
		t.Fatalf("after a failed re-read: file %v, err %q", x.file != nil, x.err)
	}
}

// The result of an older read never lands over a newer one's.
func TestImportStaleReadIgnored(t *testing.T) {
	a, tt, cn, _ := liteApp(t, "")
	good := writeCSV(t)
	a.startImport(cn, "", "main", nil, good)
	x := a.dialogSlots.importing
	testutil.WaitFor(t, tt, "the file", func() bool { return !x.loading && x.file != nil })
	x.path = filepath.Join(t.TempDir(), "gone.csv")
	a.readImportFile(x)
	waitPosted(t, a)
	x.path = good
	a.readImportFile(x)
	testutil.WaitFor(t, tt, "the re-read", func() bool { return !x.loading })
	tt.Frame()
	if x.file == nil || x.err != "" {
		t.Fatalf("the older read landed: file %v, err %q", x.file != nil, x.err)
	}
}

// When the table's columns fail to load, the dialog says why.
func TestImportColumnLoadError(t *testing.T) {
	a, tt, cn, _ := liteApp(t, "")
	obj := db.Object{Schema: "nosuch", Name: "t", Kind: db.KindTable}
	a.startImport(cn, "", "", &obj, writeCSV(t))
	x := a.dialogSlots.importing
	key := connection.ObjectKey{Database: "", Schema: "nosuch", Name: "t"}
	testutil.WaitFor(t, tt, "the load error", func() bool { return !x.loading && cn.LoadErr[key] != "" })
	tt.Frame()
	if !tt.HasText(cn.LoadErr[key]) {
		t.Fatalf("the load error %q is not shown: %q", cn.LoadErr[key], tt.Texts())
	}
	a.confirmImport(x)
	if strings.Contains(x.err, "map at least one") || !strings.Contains(x.err, cn.LoadErr[key]) {
		t.Fatalf("import error %q", x.err)
	}
}

// formWith opens a new connection form for PostgreSQL on localhost.
func formWith(t *testing.T, a *App) *connForm {
	t.Helper()
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	setFormEngine(f, db.Postgres)
	f.cfg.Name, f.cfg.Host, f.cfg.User = "pg", "localhost", "u"
	return f
}

// A port that is not a number is refused on its field, which takes the
// focus, not saved as the default.
func TestConnFormRefusesBadPorts(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1000, 900)
	for _, c := range []struct {
		name  string
		set   func(f *connForm)
		field formField
	}{
		{"port", func(f *connForm) { f.port = "5433x" }, fieldPort},
		{"SSH port", func(f *connForm) {
			f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "u"}
			f.sshPort = "22x"
		}, fieldSSHPort},
		{"proxy port", func(f *connForm) {
			f.proxy, f.cfg.Proxy.Host = 1, "proxy"
			f.proxyPort = "99999"
		}, fieldProxyPort},
	} {
		n := len(a.conns)
		f := formWith(t, a)
		c.set(f)
		f.optionsOpen = true
		a.saveConnForm(f, false)
		tt.Frame()
		if len(a.conns) != n || !strings.Contains(f.err, c.name) {
			t.Fatalf("%s: saved, or error %q", c.name, f.err)
		}
		if f.errField != c.field {
			t.Fatalf("%s: about field %d, want %d", c.name, f.errField, c.field)
		}
		if !strings.Contains(strings.Join(tt.Texts(), "\n"), "must be a number") {
			t.Fatalf("%s: the field shows no error: %q", c.name, tt.Texts())
		}
		f.open = false
		tt.Frame()
	}
}

// A save error about the SSH tunnel shows under its field, which takes
// the focus, and not over the buttons.
func TestConnFormSaveErrorShowsOnItsField(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1000, 900)
	f := formWith(t, a)
	f.cfg.SSH = db.SSHConfig{Enabled: true, User: "u"}
	tt.Frame()
	a.saveConnForm(f, false)
	if f.err == "" || f.errField != fieldSSHHost {
		t.Fatalf("error %q about field %d", f.err, f.errField)
	}
	tt.Frame()
	if !tt.HasText("The SSH host is required") || !f.errShown || !tt.Focused("SSH host") {
		t.Fatalf("not shown under the SSH host, focused %v: %q", tt.Focused("SSH host"), tt.Texts())
	}
}

// A failed test shows its whole error, which can be selected.
func TestConnFormTestErrorInFull(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1000, 900)
	f := formWith(t, a)
	f.testResult, f.testOK = "dial tcp: refused\n\nthe second line says why", false
	tt.Frame()
	if !tt.HasText("the second line says why") && !strings.Contains(strings.Join(tt.Texts(), "\n"), "the second line says why") {
		t.Fatalf("the full error is not shown: %q", tt.Texts())
	}
}

// Test Connection turns to Stop while it runs, in its place; where the
// route panel is not shown, a failure shows over the buttons, inside the
// dialog, which do not move as it comes.
func TestConnectionTestShowsProgressAndFailure(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1000, 900)
	f := formWith(t, a)
	tt.Frame()
	tt.Advance(time.Second) // the dialog has come in
	tt.Frame()
	before, _ := tt.Access("Test Connection")
	f.testing = true
	tt.Frame()
	tt.Advance(time.Second) // the label done changing
	during, ok := tt.Access("Stop")
	if !ok || !tt.HasText("Reading the saved passwords…") {
		t.Fatalf("a running test shows %q", tt.Texts())
	}
	if during.Bounds != before.Bounds {
		t.Errorf("the button moved from %v to %v as the test began", before.Bounds, during.Bounds)
	}
	if during.Disabled || !during.Focusable {
		t.Errorf("while testing Stop is disabled %v, focusable %v", during.Disabled, during.Focusable)
	}
	f.testing = false
	tt.SetSize(900, 700)
	tt.Frame()
	cancel, _ := tt.Find("Cancel")
	f.testResult, f.testOK = "dial tcp: refused", false
	tt.Frame()
	why, ok := tt.Find("dial tcp: refused")
	after, _ := tt.Find("Cancel")
	if !ok || why.Y > after.Y {
		t.Errorf("the failure at %v (found %v) is not over the buttons at %v", why, ok, after)
	}
	if after.Y != cancel.Y {
		t.Errorf("the buttons moved from %v to %v as the failure came", cancel.Y, after.Y)
	}
	testutil.Snapshot(t, tt, "connection-test-failed")
}

// The palette acts on the current connection: connect, edit, duplicate,
// delete, back up, restore, import.
func TestPaletteConnectionCommands(t *testing.T) {
	a := newTestApp(t)
	file := writeSQL(t, "p.sqlite", "")
	addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	a.openPalette(false)
	titles := lists.Map(a.dialogSlots.palette.items, func(it paletteItem) string { return it.title })
	for _, want := range []string{"Connect", "Edit Connection…", "Duplicate Connection", "Delete Connection…", "Back Up…", "Restore…", "Import File as New Table…"} {
		if !slices.Contains(titles, want) {
			t.Errorf("no %q in %q", want, titles)
		}
	}
	for _, it := range a.dialogSlots.palette.items {
		if it.title == "Edit Connection…" {
			it.run()
		}
	}
	if a.dialogSlots.connForm == nil || !a.dialogSlots.connForm.open || a.dialogSlots.connForm.editing == nil {
		t.Fatal("Edit Connection opened no form")
	}
}

// F4 on a connection in the navigator edits it; Delete asks to delete it.
func TestNavigatorConnectionKeys(t *testing.T) {
	a := newTestApp(t)
	file := writeSQL(t, "n.sqlite", "")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := ui.NewTester(a.view, 1280, 800)
	node := navNode{kind: nodeConn, conn: cn.Config.ID}
	testutil.WaitFor(t, tt, "the connection row", func() bool {
		for i := range a.nav.tree.Rows() {
			if a.nav.tree.Item(i) == node {
				a.nav.row = i
				return true
			}
		}
		return false
	})
	a.current.focusWant = host.FocusNav
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyF4)
	testutil.WaitFor(t, tt, "the form", func() bool {
		return a.dialogSlots.connForm != nil && a.dialogSlots.connForm.open && a.dialogSlots.connForm.editing == cn
	})
	a.dialogSlots.connForm.open = false
	tt.Frame()
	a.current.focusWant = host.FocusNav
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyDelete)
	testutil.WaitFor(t, tt, "the question", func() bool { return a.closing != nil && a.closing.title == "Delete lite?" })
}
