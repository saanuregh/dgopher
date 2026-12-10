package dataview

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/host"
)

// Host is what the data view needs of the app: what every tab needs
// (host.Base), the tables it opens and its dialogs.
type Host interface {
	host.Base
	OpenTable(cn *connection.Conn, database string, obj db.Object, page int)
	Dialogs() *Dialogs
}
