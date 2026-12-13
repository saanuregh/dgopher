package dataview

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/host/hosttest"

	"github.com/egoist/mygo/ui"
)

// FakeHost is dataviewtest.FakeHost, which imports this package.
type FakeHost struct {
	*hosttest.FakeHost
	dialogs Dialogs
}

func NewFakeHost(t host.TB) *FakeHost {
	h := &FakeHost{FakeHost: hosttest.NewFakeHost(t)}
	h.Overlay = func(c *ui.Context) { OverlaysView(h, c) }
	return h
}

func (h *FakeHost) Dialogs() *Dialogs { return &h.dialogs }

func (h *FakeHost) OpenTable(cn *connection.Conn, database string, obj db.Object, page int) {
	OpenOrActivateTable(h, cn, database, obj, page)
}
