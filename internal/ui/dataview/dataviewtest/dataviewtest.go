// Package dataviewtest holds FakeHost, a dataview.Host for the tests of
// the packages built on the data view.
package dataviewtest

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/host/hosttest"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// FakeHost is hosttest.FakeHost with the data view's dialogs, drawn over
// the active tab, and its tables.
type FakeHost struct {
	*hosttest.FakeHost
	dialogs dataview.Dialogs
}

var _ dataview.Host = (*FakeHost)(nil)

// NewFakeHost returns a host with one empty project, in a folder of the
// test's.
func NewFakeHost(t host.TB) *FakeHost {
	t.Helper()
	h := &FakeHost{FakeHost: hosttest.NewFakeHost(t)}
	h.Overlay = func(c *ui.Context) {
		if dataview.ExportOpen(h) {
			dataview.ExportView(h, c)
		}
		dataview.DialogsView(h, c)
	}
	return h
}

func (h *FakeHost) Dialogs() *dataview.Dialogs { return &h.dialogs }

// OpenTable brings forward the table's tab, or connects and opens one.
func (h *FakeHost) OpenTable(cn *connection.Conn, database string, obj db.Object, page int) {
	if h.ActivateTab(func(t widgets.Tab) bool {
		tt, ok := t.(*dataview.TableTab)
		if ok && tt.Conn == cn && tt.Database == database && tt.Object.Schema == obj.Schema && tt.Object.Name == obj.Name {
			tt.Page = page
			return true
		}
		return false
	}) {
		return
	}
	h.Connect(cn, func() { h.AddTab(dataview.NewTableTab(h, cn, database, obj, page)) })
}
