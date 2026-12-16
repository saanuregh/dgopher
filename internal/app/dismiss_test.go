package app

import (
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// escapeAsks presses Escape on a dialog and reports whether it stayed,
// asking whether to discard what was entered.
func escapeAsks(tt *ui.Tester) bool {
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	return tt.HasText("Discard your changes?")
}

// The connection form closes at Escape as it opened, asks once edited,
// and stays while Test Connection runs.
func TestConnFormKeepsEdits(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	a.openConnForm(nil)
	tt.Frame()
	if escapeAsks(tt) || a.dialogSlots.connForm.Peek() != nil {
		t.Fatalf("an untouched form: %v", a.dialogSlots.connForm.Peek() != nil)
	}
	a.openConnForm(nil)
	tt.Frame()
	tt.Frame()
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Host = "db.example.com"
	f.sync()
	tt.Frame()
	if !escapeAsks(tt) || a.dialogSlots.connForm.Peek() != f {
		t.Fatalf("an edited form closed: %q", tt.Texts())
	}
	if err := tt.Click("Discard"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dialogSlots.connForm.Peek() != nil {
		t.Fatal("discarded, still open")
	}
	a.openConnForm(nil)
	tt.Frame()
	f = a.dialogSlots.connForm.Peek()
	f.testing = true
	f.bump()
	if escapeAsks(tt) || a.dialogSlots.connForm.Peek() == nil || !f.open.Peek() {
		t.Fatal("closed while testing")
	}
	f.testing = false
	f.open.Set(false)
	f.bump()
	tt.Frame()
	// Editing a saved connection, as loaded, is no edit.
	cn := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "h", User: "u", Password: "secret", Env: db.Production})
	a.saveSecrets(&cn.Config, true, nil)
	a.openConnForm(cn)
	tt.Frame()
	tt.Frame()
	if escapeAsks(tt) || a.dialogSlots.connForm.Peek() != nil {
		t.Fatalf("an untouched edit asks: %q", tt.Texts())
	}
}

// A dialog whose job runs stays at Escape: its Stop ends the job. Once
// the job is done, it closes.
func TestJobDialogsStayWhileRunning(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "j.sqlite", "")})
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	for _, c := range []struct {
		name string
		open func() *ui.Signal[bool]
		set  func(running bool)
		gone func() bool
	}{
		{"copy", func() *ui.Signal[bool] {
			x := &copyDialog{
				open:      ui.NewSignal(true),
				from:      cn,
				tablesVer: ui.NewSignal[uint64](0),
				mode:      ui.NewSignal(copyCreate),
				running:   ui.NewSignal(true),
				err:       ui.NewSignal(""),
				done:      ui.NewSignal(false),
			}
			x.target.ensure()
			a.dialogSlots.copying.Set(x)
			return x.open
		},
			func(r bool) { a.dialogSlots.copying.Peek().running.Set(r) }, func() bool { return a.dialogSlots.copying.Peek() == nil }},
		{"import", func() *ui.Signal[bool] {
			x := &importState{
				open:      ui.NewSignal(true),
				conn:      cn,
				table:     ui.NewSignal(""),
				fileVer:   ui.NewSignal[uint64](0),
				loading:   ui.NewSignal(false),
				delimiter: ui.NewSignal(","),
				sheet:     ui.NewSignal(""),
				header:    ui.NewSignal(true),
				allText:   ui.NewSignal(false),
				xmlRows:   ui.NewSignal(""),
				running:   ui.NewSignal(true),
				done:      ui.NewSignal[int64](0),
				err:       ui.NewSignal(""),
			}
			a.dialogSlots.importing.Set(x)
			return x.open
		},
			func(r bool) { a.dialogSlots.importing.Peek().running.Set(r) }, func() bool { return a.dialogSlots.importing.Peek() == nil }},
		{"backup", func() *ui.Signal[bool] {
			x := newTestBackupDialog(cn, false, "")
			x.running.Set(true)
			a.dialogSlots.backup.Set(x)
			return x.open
		},
			func(r bool) { a.dialogSlots.backup.Peek().running.Set(r) }, func() bool { return a.dialogSlots.backup.Peek() == nil }},
	} {
		open := c.open()
		tt.Frame()
		if escapeAsks(tt) || !open.Peek() || c.gone() {
			t.Fatalf("%s: closed while running", c.name)
		}
		c.set(false)
		tt.Frame()
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if !c.gone() {
			t.Fatalf("%s: done, still open", c.name)
		}
	}
}

// What a dialog reads itself, as Run SQL File its file, is no edit: once
// read, it closes at Escape; a choice of the user's then asks.
func TestLoadedDialogClosesUntouched(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "s.sqlite", "")})
	// Long enough to be read after the dialog's first frame.
	script := writeSQL(t, "run.sql", "CREATE TABLE x (a INT);\n"+strings.Repeat("INSERT INTO x VALUES (1);\n", 50000))
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	open := func() *sqlFileRun {
		a.startSQLFileRun(cn, "", script, "")
		x := a.dialogSlots.sqlFile.Peek()
		tt.Frame()
		if !x.reading.Peek() {
			t.Fatal("read before the first frame")
		}
		testutil.WaitFor(t, tt, "the file read", func() bool { return !x.reading.Peek() })
		return x
	}
	open()
	if escapeAsks(tt) || a.dialogSlots.sqlFile.Peek() != nil {
		t.Fatalf("read, untouched, asks: %q", tt.Texts())
	}
	x := open()
	x.oneTx.Set(!x.oneTx.Peek())
	tt.Frame()
	if !escapeAsks(tt) || a.dialogSlots.sqlFile.Peek() != x {
		t.Fatalf("a choice changed closed: %q", tt.Texts())
	}
}
