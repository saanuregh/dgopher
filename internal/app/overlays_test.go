package app

import (
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// With two dialogs open, Escape closes the one drawn on top, which is
// the later in the drawing order whichever opened first, and leaves the
// other open.
func TestEscapeClosesTopOverlayOnly(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(a.view, 1000, 900)
	a.dialogSlots.keys = &keysEditor{open: true}
	a.dialogSlots.renaming = &renameForm{open: true, title: "Rename x", name: "x", rename: func(string) error { return nil }}
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.dialogSlots.keys != nil {
		t.Fatal("Escape left the keys editor, drawn on top, open")
	}
	if a.dialogSlots.renaming == nil || !a.dialogSlots.renaming.open {
		t.Fatal("Escape closed the rename form under the keys editor too")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.dialogSlots.renaming != nil {
		t.Fatal("a second Escape left the rename form open")
	}
}

// A dialog closed while its work is under way, as a file of SQL being
// read, cancels that work and is gone.
func TestClosingOverlayCancelsItsWork(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "o.sqlite", "")})
	tt := testutil.NewTester(a.view, 1000, 900)
	for _, c := range []struct {
		name string
		open func(cancel func())
		gone func() bool
	}{
		{"sql file", func(cancel func()) {
			a.dialogSlots.sqlFile = &sqlFileRun{open: true, conn: cn, path: "big.sql", reading: true, cancel: cancel}
		}, func() bool { return a.dialogSlots.sqlFile == nil }},
		{"copy", func(cancel func()) { a.dialogSlots.copying = &copyDialog{open: true, from: cn, cancel: cancel} },
			func() bool { return a.dialogSlots.copying == nil }},
	} {
		cancelled := 0
		c.open(func() { cancelled++ })
		tt.Frame()
		tt.Frame()
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if !c.gone() || cancelled != 1 {
			t.Fatalf("%s: gone %v, cancelled %d times", c.name, c.gone(), cancelled)
		}
	}
}
