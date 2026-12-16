package dataview

import (
	"os"
	"path/filepath"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/host/hosttest"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// FakeHost is dataviewtest.FakeHost, which imports this package.
type FakeHost struct {
	*hosttest.FakeHost
	dialogs Dialogs
}

func NewFakeHost(t host.TB) *FakeHost {
	if tt, ok := t.(interface {
		Name() string
		Cleanup(func())
	}); ok {
		ui.TakeTurn(tt)
	}
	h := &FakeHost{FakeHost: hosttest.NewFakeHost(t)}
	h.Overlay = func() { OverlaysView(h) }
	return h
}

func (h *FakeHost) Dialogs() *Dialogs { return &h.dialogs }

func (h *FakeHost) OpenTable(cn *connection.Conn, database string, obj db.Object, page int) {
	OpenOrActivateTable(h, cn, database, obj, page)
}

func (h *FakeHost) NewTableTab(cn *connection.Conn, database string, obj db.Object, page int) widgets.Tab {
	return NewTableTab(h, cn, database, obj, page)
}

// designHost is a host with a SQLite file holding a table of two rows.
func designHost(t *testing.T) (*FakeHost, *ui.Tester, *connection.Conn) {
	t.Helper()
	a := NewFakeHost(t)
	file := filepath.Join(t.TempDir(), "x.sqlite")
	os.WriteFile(file, nil, 0o600)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.View, 1300, 800)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	for _, q := range []string{`CREATE TABLE items (id INTEGER PRIMARY KEY, label TEXT, price TEXT)`,
		`INSERT INTO items (label, price) VALUES ('pen', '1.5'), ('ink', '3')`} {
		if _, err := cn.DB().SQL.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return a, tt, cn
}
