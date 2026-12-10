package dataview

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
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
	h := &FakeHost{FakeHost: hosttest.NewFakeHost(t)}
	h.Overlay = func(c *ui.Context) {
		if ExportOpen(h) {
			ExportView(h, c)
		}
		DialogsView(h, c)
	}
	return h
}

func (h *FakeHost) Dialogs() *Dialogs { return &h.dialogs }

func (h *FakeHost) OpenTable(cn *connection.Conn, database string, obj db.Object, page int) {
	if !h.ActivateTab(func(t widgets.Tab) bool {
		tt, ok := t.(*TableTab)
		if ok && tt.Conn == cn && tt.Database == database && tt.Object.Schema == obj.Schema && tt.Object.Name == obj.Name {
			tt.Page = page
			return true
		}
		return false
	}) {
		h.Connect(cn, func() { h.AddTab(NewTableTab(h, cn, database, obj, page)) })
	}
}
