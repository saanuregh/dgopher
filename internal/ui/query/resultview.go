package query

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/dataview"
)

// newView shows a result's rows from the first page the run read. A
// filter, a count or an order wraps the statement, run again on the
// editor's session with its parameters; the rows edit when they are one
// table's.
func (q *Tab) newView(res *result, c *db.Cursor, rows [][]any, done bool, stop context.CancelFunc) *dataview.Viewer {
	s := res.stmt
	reads := s.Analysis.Class == sqltext.Read
	why := res.tableWhy
	switch {
	case why != "":
	case !reads:
		why = notReadReason(s.Analysis)
	case res.schemaErr != nil:
		why = "Could not read the editor's schema: " + res.schemaErr.Error()
	default:
		why = dataview.ReadingColumns
	}
	v := dataview.NewViewer(q.a, dataview.ViewerSource{
		Lead:           q.toolbarTabs,
		Trail:          q.toolbarDock,
		Keys:           func() bool { return q.a.KeysTo(q) },
		Conn:           q.Conn,
		Database:       q.Database,
		Statement:      s.SQL,
		Args:           s.Args,
		Wrap:           true,
		Reads:          reads,
		ReadOnly:       why,
		CountOnSession: true,
		CursorOpen:     q.cursorOpen,
		Session:        q.Session,
		AdoptSession:   func() func(*db.Session) bool { return q.Adopter(q.a, true) },
		SessionBusy:    func() string { return q.sessionBusy(res) },
		TxChanged:      q.setTx,
		Logged:         q.LogRan,
		TxOwner:        q.TxOwner,
		SessionReset:   q.rereadSchema,
		Rerun:          func() { q.rerun(res) },
		Bars:           q.previewBar(res),
		Note:           q.scan.note(q.a.CloudScan(q.Conn), q.Conn.Config.Engine, s.SQL),
	})
	if res.preview != nil {
		v.SetTint(res.preview.tint)
	}
	v.Adopt(c, rows, done, res.elapsed, stop)
	if res.tableWhy == "" && reads && res.schemaErr == nil {
		schema := cmp.Or(res.table.Schema, res.schema)
		q.bindTable(v, res.table, schema)
	}
	return v
}

// notReadReason says why the rows of a statement that does more than read,
// as one calling nextval or locking its rows, are not edited.
func notReadReason(a sqltext.Analysis) string {
	why := "The statement does more than read"
	if a.Reason != "" {
		why += ": it " + a.Reason
	}
	return why + ". Its rows are not edited: applying changes reads them again, which would run it again."
}

// bindTable finds, off the main thread, the table a result's rows are
// read from, with its columns and foreign keys, for the rows to edit as
// its own. An unqualified name is in schema, where the editor's session
// found it.
func (q *Tab) bindTable(v *dataview.Viewer, ref sqltext.TableRef, schema string) {
	cn, database, engine := q.Conn, q.Database, q.Conn.Config.Engine
	if ref.Schema != "" {
		if i := matchName(cn.Schemas[database], ref.Schema, ref.SchemaQuoted, engine); i >= 0 {
			schema = cn.Schemas[database][i]
		}
	}
	cached := cn.Objects[connection.SchemaKey{Database: database, Schema: schema}]
	poolOf := cn.PoolFor(database) // read on the main thread
	q.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		obj, found := findObject(cached, ref.Name, ref.Quoted, engine)
		d, err := poolOf(ctx)
		if err == nil && !found {
			// The schema's list may be older than the table.
			var objs []db.Object
			if objs, err = d.Dialect.Objects(ctx, d.Catalog(), schema); err == nil {
				obj, found = findObject(objs, ref.Name, ref.Quoted, engine)
			}
		}
		var cols []db.Column
		var fks []db.ForeignKey
		if err == nil && found {
			if obj.Schema == "" {
				obj.Schema = schema
			}
			if cols, err = d.Dialect.Columns(ctx, d.Catalog(), obj.Schema, obj.Name); err == nil {
				fks, _ = d.Dialect.ForeignKeys(ctx, d.Catalog(), obj.Schema, obj.Name)
			}
		}
		return func() {
			if q.closed {
				return
			}
			switch {
			case q.movedTo != "":
				v.SetReadOnly(q.movedReason())
			case err != nil:
				v.SetReadOnly("Could not read the table's columns: " + err.Error())
			case !found:
				v.SetReadOnly("The table " + ref.Name + " is not among the tables of " + schema + ".")
			default:
				cn.Columns[connection.ObjectKey{Database: database, Schema: obj.Schema, Name: obj.Name}] = cols
				v.BindTable(obj, cols, fks)
			}
		}
	})
}

// findObject finds a table by its name, as matchName does.
func findObject(objs []db.Object, name string, quoted bool, engine db.Engine) (db.Object, bool) {
	names := lists.Map(objs, func(o db.Object) string { return o.Name })
	if i := matchName(names, name, quoted, engine); i >= 0 {
		return objs[i], true
	}
	return db.Object{}, false
}

// matchName finds a name among names as the engine folds it, -1 when
// none: PostgreSQL folds an unquoted name to lower case, Oracle to upper
// case, ClickHouse folds none, and the others find names whatever the
// case, the exact one first.
func matchName(names []string, name string, quoted bool, engine db.Engine) int {
	folding := db.NamesIgnoreCase
	if r, ok := db.SQL(engine); ok {
		folding = r.NameFolding()
	}
	switch {
	case folding == db.NamesFoldToLower && !quoted:
		return slices.Index(names, strings.ToLower(name))
	case folding == db.NamesFoldToUpper && !quoted:
		return slices.Index(names, sqltext.FoldUnquoted(name, db.LexDialect(engine)))
	case folding == db.NamesFoldToLower || folding == db.NamesFoldToUpper || folding == db.NamesKeepCase:
		return slices.Index(names, name)
	}
	if i := slices.Index(names, name); i >= 0 {
		return i
	}
	found := -1
	for i, n := range names {
		if strings.EqualFold(n, name) {
			if found >= 0 {
				return -1
			}
			found = i
		}
	}
	return found
}
