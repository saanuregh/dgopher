package dataview

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/lists"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// cellMenu offers to choose a foreign key's value, to follow a foreign
// key from its cell, and to filter by a cell's value: what needs a
// table, only for rows of one, and what needs a value, only for rows
// read.
func (v *Viewer) cellMenu(m *ui.Menu, row, col int) {
	if v.source.Table == nil {
		return
	}
	if fk, ok := v.refOf(col); ok && v.grid.edits != nil && v.grid.columnReadOnly(col) == "" {
		m.Separator()
		keymap.Item(m.Item("Choose from "+fk.RefTable+"…"), keymap.PickReference).OnClick(func() {
			v.openRefPicker(row, col, fk)
		})
	}
	if row >= len(v.src.Rows) {
		return
	}
	name := v.tableName(col)
	value := v.src.Rows[row][col]
	m.Separator()
	m.Submenu("Navigate", func(m *ui.Menu) {
		found := false
		for _, fk := range v.fks {
			if len(fk.Columns) == 1 && fk.Columns[0] == name && value != nil && len(fk.RefColumns) == 1 {
				found = true
				m.Item("Go to Referenced Row in " + fk.RefTable).OnClick(func() {
					where := v.dialect().Quote(fk.RefColumns[0]) + " = " + db.Literal(v.source.Conn.Config.Engine, value)
					v.openRefWhere(fk, where)
				})
			}
		}
		if v.refs == nil {
			v.loadRefs(nil)
			m.Item("Reading the tables that refer here…").Disabled(true)
			return
		}
		for _, r := range v.refs {
			where, ok := v.referencingWhere(r, row)
			if !ok {
				continue
			}
			found = true
			m.Item("Rows of " + r.Table + " Referring Here").OnClick(func() {
				v.openTableWhere(r.Schema, r.Table, where)
			})
		}
		if !found && v.fkErr != "" {
			m.Item("Couldn't read foreign keys: " + widgets.OneLine(widgets.FirstLine(v.fkErr), 120)).Disabled(true)
		} else if !found {
			m.Item("No foreign keys from or to this cell").Disabled(true)
		}
	})
	v.a.TrackConn(v.source.Conn)
	if v.source.Table.Kind == db.KindTable && !v.source.Conn.Config.ReadOnly {
		m.Submenu("Logical Structure", func(m *ui.Menu) {
			m.Item("Virtual Key…").OnClick(func() {
				openKeyForm(v.a, v)
			})
		})
	}
	m.Submenu("Generate SQL", func(m *ui.Menu) {
		rows := v.selectedReadRows()
		for _, kind := range []struct{ id, label string }{{"select", "SELECT by Key"}, {"insert", "INSERT"}, {"update", "UPDATE"}, {"delete", "DELETE"}} {
			k := kind
			widgets.MenuItem(m.Item(k.label), widgets.When(len(rows) == 0, "Select a saved row first")).OnClick(func() {
				showSQL(v.a, k.label+" of "+v.source.Table.Name, v.tableStatements().Rows(k.id, v.src.Cols, lists.Map(rows, func(r int) []any { return v.src.Rows[r] })), v.source.Conn, v.source.Database)
			})
		}
		m.Separator()
		for _, kind := range []struct{ id, label string }{{"select", "Table: SELECT"}, {"insert", "Table: INSERT"}, {"update", "Table: UPDATE"},
			{"delete", "Table: DELETE"}, {"upsert", "Table: INSERT or UPDATE"}, {"join", "Table: JOIN Referenced Tables"}} {
			if kind.id == "join" && len(v.fks) == 0 {
				continue
			}
			m.Item(kind.label).OnClick(func() {
				showSQL(v.a, kind.label+" of "+v.source.Table.Name, v.tableStatements().Template(kind.id, v.src.Cols, v.fks), v.source.Conn, v.source.Database)
			})
		}
		if v.source.ShowDDL != nil {
			m.Separator()
			m.Item("DDL").OnClick(func() {
				v.source.ShowDDL()
			})
		}
	})

}

// selectedReadRows are the chosen rows that were read, not added.
func (v *Viewer) selectedReadRows() []int {
	return slices.DeleteFunc(v.grid.selectedRows(&v.src), func(r int) bool { return r >= len(v.src.Rows) })
}

// loadRefs reads the foreign keys of other tables that point at this one,
// then runs then.
func (v *Viewer) loadRefs(then func()) {
	if then != nil {
		v.refsWaiting = append(v.refsWaiting, then)
	}
	if v.refsLoading {
		return
	}
	v.refsLoading = true
	poolOf, schema, name := v.source.Conn.PoolFor(v.source.Database), v.source.Table.Schema, v.source.Table.Name
	host.BackgroundResetOnPanic(v.a, func() { v.refsLoading, v.refsWaiting = false, nil }, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		refs := []db.Reference{}
		if d, err := poolOf(ctx); err == nil {
			if found, err := d.Dialect.ReferencedBy(ctx, d.Catalog(), schema, name); err == nil {
				// Appended: none found is still read, not nil, which
				// would read them again for ever.
				refs = append(refs, found...)
			}
		}
		return func() {
			v.refsLoading = false
			waiting := v.refsWaiting
			v.refsWaiting = nil
			if v.released {
				return
			}
			v.refs = refs
			for _, then := range waiting {
				then()
			}
		}
	})
}

// referencingWhere is the filter of the rows of a referencing table that
// point at a row of this one.
func (v *Viewer) referencingWhere(r db.Reference, row int) (string, bool) {
	var parts []string
	for i, col := range r.Columns {
		at := -1
		for j := range v.src.Cols {
			if i < len(r.RefColumns) && v.tableName(j) == r.RefColumns[i] {
				at = j
			}
		}
		if at < 0 || v.src.Rows[row][at] == nil {
			return "", false
		}
		parts = append(parts, v.dialect().Quote(col)+" = "+db.Literal(v.source.Conn.Config.Engine, v.src.Rows[row][at]))
	}
	return strings.Join(parts, " AND "), len(parts) > 0
}

// openTableWhere opens a table of the connection, filtered.
func (v *Viewer) openTableWhere(schema, table, where string) {
	obj := db.Object{Schema: schema, Name: table, Kind: db.KindTable, Rows: -1, Bytes: -1}
	for _, o := range v.source.Conn.Objects[connection.SchemaKey{Database: v.source.Database, Schema: schema}] {
		if o.Name == table {
			obj = o
		}
	}
	v.a.OpenTable(v.source.Conn, v.source.Database, obj, PageData)
	v.filterActiveRef(where)
}

// openRefWhere opens the table a foreign key refers to, filtered.
func (v *Viewer) openRefWhere(fk db.ForeignKey, where string) {
	v.openRef(fk)
	v.filterActiveRef(where)
}

// filterActiveRef filters the table tab just opened, when it is another
// Viewer's, on where.
func (v *Viewer) filterActiveRef(where string) {
	if rt, ok := v.a.ActiveTab().(*TableTab); ok && rt.view != v {
		rv := rt.view
		rv.where, rv.typedWhere, rv.menuFilters, rv.count = where, where, nil, -1
		rv.whereIn.Set(where)
		rv.grid.bumpFilter()
		rv.bump()
		if rv.columns != nil {
			rv.RequestReload()
		}
	}
}

// openRef opens the table a foreign key refers to.
func (v *Viewer) openRef(fk db.ForeignKey) {
	schema := cmp.Or(fk.RefSchema, v.source.Table.Schema)
	for _, o := range v.source.Conn.Objects[connection.SchemaKey{Database: v.source.Database, Schema: schema}] {
		if o.Name == fk.RefTable {
			v.a.OpenTable(v.source.Conn, v.source.Database, o, PageData)
			return
		}
	}
	v.a.OpenTable(v.source.Conn, v.source.Database, db.Object{Schema: schema, Name: fk.RefTable, Kind: db.KindTable, Rows: -1, Bytes: -1}, PageData)
}

// followKey opens the row the chosen cell refers to by foreign key, as
// Alt+Space does in DBeaver.
func (v *Viewer) followKey() {
	order := v.grid.ViewOrder(&v.src)
	sel := v.grid.selRowPeek()
	if sel < 0 || sel >= len(order) || order[sel] >= len(v.src.Rows) {
		return
	}
	row, col := order[sel], v.grid.selColPeek()
	value := v.src.Rows[row][col]
	for _, fk := range v.fks {
		if len(fk.Columns) == 1 && fk.Columns[0] == v.tableName(col) && value != nil && len(fk.RefColumns) == 1 {
			v.openRefWhere(fk, v.dialect().Quote(fk.RefColumns[0])+" = "+db.Literal(v.source.Conn.Config.Engine, value))
			return
		}
	}
}

// referencingRows reads, for each table that refers to this one, up to
// 50 of its rows that refer to a row.
func (v *Viewer) referencingRows(row int, then func([]refRows, error)) {
	if v.refs == nil {
		v.loadRefs(func() { v.referencingRows(row, then) })
		return
	}
	if v.refSelects == nil && len(v.refs) > 0 {
		v.loadRefSelects(func() { v.referencingRows(row, then) })
		return
	}
	type refJob struct {
		ref   db.Reference
		where string
		sql   string
	}
	var jobs []refJob
	for i, r := range v.refs {
		where, ok := v.referencingWhere(r, row)
		if !ok {
			continue
		}
		q := v.refSelects[i] + " WHERE " + where
		jobs = append(jobs, refJob{
			ref:   r,
			where: where,
			sql:   db.LimitSQL(v.dialect().Engine(), q, " ", 50),
		})
	}
	if len(jobs) == 0 {
		then(nil, nil)
		return
	}
	out := make([]refRows, 0, len(jobs))
	var firstErr error
	finish := func() {
		sort.Slice(out, func(i, j int) bool { return out[i].title < out[j].title })
		then(out, firstErr)
	}
	runJob := func(j refJob, done func()) {
		v.queryRows(j.sql, nil, 50, func(cols []string, rows [][]any, err error) {
			if err != nil && firstErr == nil {
				firstErr = err
			}
			out = append(out, refRows{
				title: j.ref.Schema + "." + j.ref.Table,
				where: j.where,
				cols:  cols,
				rows:  rows,
				open:  func() { v.openTableWhere(j.ref.Schema, j.ref.Table, j.where) },
			})
			done()
		})
	}
	if v.source.CountOnSession {
		// Session reads are exclusive (v.sessionReads); run them sequentially.
		var next func(int)
		next = func(i int) {
			if i >= len(jobs) {
				finish()
				return
			}
			runJob(jobs[i], func() { next(i + 1) })
		}
		next(0)
		return
	}
	left := len(jobs)
	for _, j := range jobs {
		runJob(j, func() {
			if left--; left == 0 {
				finish()
			}
		})
	}
}

// loadRefSelects reads the columns of refs' tables for refSelects, then
// runs then.
func (v *Viewer) loadRefSelects(then func()) {
	poolOf, refs, dialect := v.source.Conn.PoolFor(v.source.Database), v.refs, v.dialect()
	host.BackgroundResetOnPanic(v.a, func() {}, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		selects := make([]string, len(refs))
		d, err := poolOf(ctx)
		for i, r := range refs {
			var cols []db.Column
			if err == nil {
				cols, _ = d.Dialect.Columns(ctx, d.Catalog(), r.Schema, r.Table) // without them, the select reads every column
			}
			selects[i] = db.TableSelectSQL(dialect, r.Schema, r.Table, cols)
		}
		return func() {
			if v.released {
				return
			}
			v.refSelects = selects
			then()
		}
	})
}
