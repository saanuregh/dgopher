package er

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/ui/designer"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// erLink is a column being dragged onto a table, to refer to it by a
// foreign key: where the drag started, and where the pointer is.
type erLink struct {
	from   *erTable
	column string
	x0, y0 float32
	x, y   float32
	moved  bool
}

// editable says why the diagram cannot change the schema, "" when it can.
func (e *Tab) editable() string {
	r, isSQL := db.SQL(e.conn.Config.Engine)
	switch {
	case e.conn.Config.ReadOnly:
		return e.conn.Config.Name + " is read-only."
	case isSQL && !r.HasForeignKeys():
		return e.conn.Config.Engine.Label() + " has no foreign keys."
	}
	return ""
}

// trackEditable is editable with a reactive subscription to e.conn's config.
func (e *Tab) trackEditable() string {
	if e.a != nil {
		e.a.TrackConn(e.conn)
	}
	return e.editable()
}

// dragColumn follows a column dragged out of its table; dropped on another
// table, it offers to refer to it.
func (e *Tab) dragColumn(t *erTable, column string, row ui.Element) {
	var pressing bool
	var startX, startY float32
	row.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 || e.editable() != "" {
				return
			}
			pressing = true
			startX, startY = ev.X, ev.Y
		case ui.PointerMove:
			if !pressing {
				return
			}
			dx, dy := ev.X-startX, ev.Y-startY
			if e.linking == nil && dx*dx+dy*dy < 9 {
				return
			}
			// The pointer where it is on the diagram, from where it is on the
			// row: the row's top is half a row above its middle.
			x, y := t.x+ev.X, t.rowY(column)-erRowH/2+ev.Y
			if e.linking == nil {
				e.linking = &erLink{from: t, column: column, x0: t.x + erBoxW, y0: t.rowY(column)}
				e.linkOn = -1
			}
			e.linking.x, e.linking.y, e.linking.moved = x, y, true
			e.bumpLink()
		case ui.PointerRelease, ui.PointerCancel:
			if !pressing {
				return
			}
			pressing = false
			if l := e.linking; l != nil && l.from == t && l.column == column {
				e.linking = nil
				e.bumpLink()
				if ev.Kind == ui.PointerRelease && l.moved {
					if target := e.tableAt(l.x, l.y); target != nil && target != t {
						e.proposeForeignKey(t, column, target)
					}
				}
			}
		}
	})
}

// tableAt is the table whose box holds a point of the diagram, nil for none.
func (e *Tab) tableAt(x, y float32) *erTable {
	for _, t := range e.tables {
		if x >= t.x && x <= t.x+erBoxW && y >= t.y && y <= t.y+t.height() {
			return t
		}
	}
	return nil
}

// drawLinking draws the column being dragged to its target, dashed.
func (e *Tab) drawLinking(p *ui.Painter, r ui.Rect) {
	l := e.linking
	if l == nil || !l.moved {
		return
	}
	col := s.Palette.Accent
	// Dashes of 6 along the line.
	dx, dy := l.x-l.x0, l.y-l.y0
	n := int(max(1, (abs32(dx)+abs32(dy))/6))
	for i := 0; i < n; i += 2 {
		a, b := float32(i)/float32(n), float32(min(i+1, n))/float32(n)
		p.Line(r.X+l.x0+dx*a, r.Y+l.y0+dy*a, r.X+l.x0+dx*b, r.Y+l.y0+dy*b, 2, col)
	}
	if target := e.tableAt(l.x, l.y); target != nil && target != l.from {
		p.Border(ui.Rect{X: r.X + target.x - 2, Y: r.Y + target.y - 2, W: erBoxW + 4, H: target.height() + 4}, col, 2, 10)
	}
}

func abs32(f float32) float32 {
	if f < 0 {
		return -f
	}
	return f
}

// proposeForeignKey offers to make a column of a table refer to another
// table's primary key.
func (e *Tab) proposeForeignKey(from *erTable, column string, to *erTable) {
	var key []string
	for _, c := range to.cols {
		if c.PrimaryKey {
			key = append(key, c.Name)
		}
	}
	if len(key) != 1 {
		e.a.ShowError("No foreign key added", fmt.Sprintf("%s has no primary key of one column for %s.%s to refer to.", to.obj.Name, from.obj.Name, column))
		return
	}
	fk := db.ForeignKeyDesign{Columns: []string{column}, RefSchema: to.schema, RefTable: to.obj.Name, RefColumns: key}
	why := fmt.Sprintf("%s.%s will refer to %s.%s: a value with no row there is refused, and the rows there already must all have one.", from.obj.Name, column, to.obj.Name, key[0])
	e.changeTable(from, "Add a foreign key to "+from.obj.Name+"?", why, func(t *db.TableDesign) {
		t.ForeignKeys = append(t.ForeignKeys, fk)
	})
}

// dropForeignKey offers to drop a foreign key of a table.
func (e *Tab) dropForeignKey(t *erTable, fk db.ForeignKey) {
	why := fmt.Sprintf("%s.%s will no longer have to refer to rows of %s.", t.obj.Name, strings.Join(fk.Columns, ", "), fk.RefTable)
	e.changeTable(t, "Drop the foreign key of "+t.obj.Name+"?", why, func(d *db.TableDesign) {
		d.ForeignKeys = slices.DeleteFunc(d.ForeignKeys, func(k db.ForeignKeyDesign) bool {
			return k.Name == fk.Name && slices.Equal(k.Columns, fk.Columns) && k.RefTable == fk.RefTable
		})
	})
}

// changeTable reads a table's design, changes it, and applies the change
// the engine writes for it, once agreed; then reads the diagram again.
func (e *Tab) changeTable(t *erTable, title, why string, change func(*db.TableDesign)) {
	poolOf, obj := e.conn.PoolFor(e.database), t.obj
	obj.Schema = t.schema
	e.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var ch db.SchemaChange
		if err == nil {
			var was db.TableDesign
			if was, err = db.ReadTableDesign(ctx, d, obj); err == nil {
				now := designer.CloneDesign(was)
				change(&now)
				ch, err = db.AlterTableChange(d.Dialect, was, now)
			}
		}
		return func() {
			if err != nil {
				e.a.ShowReport(widgets.ErrorReportOf("The schema was not changed", err))
				return
			}
			e.apply(title, why, ch)
		}
	})
}

// dropTable offers to drop a table, with its rows.
func (e *Tab) dropTable(t *erTable) {
	if e.conn.DB() == nil {
		e.a.ShowError("The table was not dropped", e.conn.Config.Name+" is not connected.")
		return
	}
	ch := db.StatementsChange([]string{"DROP TABLE " + db.QualifiedName(e.conn.DB().Dialect, t.schema, t.obj.Name)})
	e.apply("Drop "+t.obj.Name+"?", "The table and its rows go.", ch)
}

// apply runs a change of the schema, always asked first, then reads the
// diagram again, its tables where they stood.
func (e *Tab) apply(title, why string, ch db.SchemaChange) {
	host.ApplyChange(e.a, e.conn, e.database, title, ch, why, nil, func(err error) {
		if err != nil {
			e.a.ShowReport(widgets.ErrorReportOf("The schema was not changed", err))
		}
		e.conn.ForgetCatalog()
		e.reload()
	})
}

// reload reads the diagram again, keeping its tables where they stand;
// those new find a free place.
func (e *Tab) reload() {
	e.kept = map[string][2]float32{}
	for _, t := range e.tables {
		e.kept[erKey(t.schema, t.obj.Name)] = [2]float32{t.x, t.y}
	}
	e.loading, e.err = true, ""
	e.bumpSchema()
	e.load()
}

// place puts the tables where they stood before a reload; those new to
// the right of the others, where they hide none.
func (e *Tab) place() {
	right := float32(24)
	for _, t := range e.tables {
		if at, ok := e.kept[erKey(t.schema, t.obj.Name)]; ok {
			t.x, t.y = at[0], at[1]
			right = max(right, t.x+erBoxW+erGapX)
		}
	}
	for _, t := range e.tables {
		if _, ok := e.kept[erKey(t.schema, t.obj.Name)]; !ok {
			t.x, t.y = right, 24
			e.settle(t)
		}
	}
	e.kept = nil
}

// tableMenu is a table's menu in the diagram: open it, change it.
func (e *Tab) tableMenu(m *ui.Menu, t *erTable) {
	obj := t.obj
	obj.Schema = t.schema
	m.Item("Open Data").OnClick(func() {
		e.a.OpenTable(e.conn, e.database, obj, host.TablePageData)
	})
	m.Item("Open Structure").OnClick(func() {
		e.a.OpenTable(e.conn, e.database, obj, host.TablePageStructure)
	})
	why := e.editable()
	if why != "" || obj.Kind != db.KindTable {
		return
	}
	m.Separator()
	// Refer to another table from a column, as a column dragged onto it
	// does, from the keyboard.
	m.Submenu("Add Foreign Key", func(m *ui.Menu) {
		for _, col := range t.cols {
			col := col
			m.Submenu(col.Name, func(m *ui.Menu) {
				for _, to := range e.tables {
					to := to
					if to != t {
						m.Item("To " + to.obj.Name).OnClick(func() {
							e.proposeForeignKey(t, col.Name, to)
						})
					}
				}
			})
		}
	})
	if len(t.fks) > 0 {
		m.Submenu("Drop Foreign Key", func(m *ui.Menu) {
			for _, fk := range t.fks {
				label := strings.Join(fk.Columns, ", ") + " → " + fk.RefTable
				if fk.Name != "" {
					label = fk.Name + ": " + label
				}
				m.Item(label).OnClick(func() {
					e.dropForeignKey(t, fk)
				})
			}
		})
	}
	m.Item("Drop Table…").OnClick(func() {
		e.dropTable(t)
	})
}
