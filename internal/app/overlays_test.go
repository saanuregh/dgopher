package app

import (
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// With two dialogs open, Escape closes the one on top (opened last),
// and leaves the other open until a second Escape.
func TestEscapeClosesTopOverlayOnly(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	a.dialogSlots.keys.Set(newKeysEditor())
	a.openRename("Rename x", "x", "", func(string) error { return nil })
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.dialogSlots.renaming.Peek() != nil {
		t.Fatal("Escape left the rename form, opened on top, open")
	}
	if k := a.dialogSlots.keys.Peek(); k == nil || !k.open.Peek() {
		t.Fatal("Escape closed the keys editor under the rename form too")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.dialogSlots.keys.Peek() != nil {
		t.Fatal("a second Escape left the keys editor open")
	}
}

// A dialog closed while its work is under way, as a file of SQL being
// read, cancels that work and is gone.
func TestClosingOverlayCancelsItsWork(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "o.sqlite", "")})
	tt := testutil.NewTester(t, a.viewMain, 1000, 900)
	for _, c := range []struct {
		name string
		open func(cancel func())
		gone func() bool
	}{
		{"sql file", func(cancel func()) {
			a.dialogSlots.sqlFile.Set(&sqlFileRun{
				open:        ui.NewSignal(true),
				conn:        cn,
				path:        "big.sql",
				reading:     ui.NewSignal(true),
				stopOnError: ui.NewSignal(true),
				oneTx:       ui.NewSignal(false),
				running:     ui.NewSignal(false),
				finished:    ui.NewSignal(false),
				err:         ui.NewSignal(""),
				ver:         ui.NewSignal[uint64](0),
				tick:        ui.NewSignal[uint64](0),
				cancel:      cancel,
			})
		}, func() bool { return a.dialogSlots.sqlFile.Peek() == nil }},
		{"copy", func(cancel func()) {
			a.openCopy(cn, "", "main", []string{"t"})
			a.dialogSlots.copying.Peek().cancel = cancel
		}, func() bool { return a.dialogSlots.copying.Peek() == nil }},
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
