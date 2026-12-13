package dataview

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// Host is what the data view needs of the app: what every tab needs
// (host.Base), the tables it opens and its dialogs.
type Host interface {
	host.Base
	OpenTable(cn *connection.Conn, database string, obj db.Object, page int)
	Dialogs() *Dialogs
}

// OverlaysView draws the data view's export dialog (when open) and its other
// open dialogs.
func OverlaysView(a Host, c *ui.Context) {
	if ExportOpen(a) {
		ExportView(a, c)
	}
	DialogsView(a, c)
}

// OpenOrActivateTable brings forward the table's tab if already open, or
// connects and opens one.
func OpenOrActivateTable(a Host, cn *connection.Conn, database string, obj db.Object, page int) {
	if a.ActivateTab(func(t widgets.Tab) bool {
		tt, ok := t.(*TableTab)
		if ok && tt.Conn == cn && tt.Database == database && tt.Object.Schema == obj.Schema && tt.Object.Name == obj.Name {
			tt.Page = page
			return true
		}
		return false
	}) {
		return
	}
	a.Connect(cn, func() { a.AddTab(NewTableTab(a, cn, database, obj, page)) })
}
