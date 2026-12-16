package er

import (
	"cmp"
	"context"
	"math"
	"slices"
	"sort"

	"dgopher/internal/db"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// erTable is a table drawn in an ER diagram.
type erTable struct {
	schema string
	obj    db.Object
	cols   []db.Column
	fks    []db.ForeignKey
	x, y   float32
	// unreadable says why the table's columns could not be read: it is
	// drawn as a box saying so.
	unreadable string
}

// erKey names a table across schemas.
func erKey(schema, name string) string { return schema + "\x00" + name }

// height is the height of a table's box as drawn: its header, its rows
// with their padding, and its border.
func (t *erTable) height() float32 {
	n := min(len(t.cols), erMaxCols)
	if t.unreadable != "" {
		n = 1
	}
	h := float32(erHeaderH + n*erRowH + 8 + 2)
	if len(t.cols) > erMaxCols {
		h += erRowH
	}
	return h
}

// inTheWay is a table that a table placed at x, y would come within
// erClear of, nil when there is none.
func (e *Tab) inTheWay(t *erTable, x, y float32) *erTable {
	for _, o := range e.tables {
		if o != t && x < o.x+erBoxW+erClear && o.x < x+erBoxW+erClear && y < o.y+o.height()+erClear && o.y < y+t.height()+erClear {
			return o
		}
	}
	return nil
}

// settle moves a table dropped over others to the free place nearest
// where it was dropped, so that no table hides another. A free place
// nearest the drop lies against the edges of other tables, along each
// axis, so those edges are where it is looked for; down the same column,
// below every table, there is always one.
func (e *Tab) settle(t *erTable) {
	if e.inTheWay(t, t.x, t.y) == nil {
		return
	}
	xs, ys := []float32{t.x}, []float32{t.y}
	for _, o := range e.tables {
		if o != t {
			xs = append(xs, o.x-erBoxW-erClear, o.x+erBoxW+erClear)
			ys = append(ys, o.y-t.height()-erClear, o.y+o.height()+erClear)
		}
	}
	bestX, bestY, best := t.x, t.y, float32(math.Inf(1))
	for _, x := range xs {
		for _, y := range ys {
			d := (x-t.x)*(x-t.x) + (y-t.y)*(y-t.y)
			if x >= 0 && y >= 0 && d < best && e.inTheWay(t, x, y) == nil {
				bestX, bestY, best = x, y, d
			}
		}
	}
	if math.IsInf(float64(best), 1) {
		// Below whatever is in the way: each step goes lower, and below the
		// lowest table nothing is.
		for o := e.inTheWay(t, t.x, bestY); o != nil; o = e.inTheWay(t, t.x, bestY) {
			bestY = o.y + o.height() + erClear
		}
	}
	t.x, t.y = bestX, bestY
	e.bumpPos()
}

// layout places the tables in columns by their references: a table
// stands to the right of the tables it refers to.
func (e *Tab) layout() {
	depth := map[*erTable]int{}
	var visit func(t *erTable, seen map[*erTable]bool) int
	visit = func(t *erTable, seen map[*erTable]bool) int {
		if d, ok := depth[t]; ok {
			return d
		}
		if seen[t] {
			return 0 // a cycle of references
		}
		seen[t] = true
		d := 0
		for _, fk := range t.fks {
			if ref := e.refOf(t, fk); ref != nil && ref != t {
				d = max(d, visit(ref, seen)+1)
			}
		}
		depth[t] = d
		return d
	}
	maxDepth := 0
	for _, t := range e.tables {
		maxDepth = max(maxDepth, visit(t, map[*erTable]bool{}))
	}
	columns := make([][]*erTable, maxDepth+1)
	for _, t := range e.tables {
		columns[depth[t]] = append(columns[depth[t]], t)
	}
	// Wide layers wrap into more columns, for a diagram that fits a screen.
	limit := max(4, int(math.Ceil(math.Sqrt(float64(len(e.tables))))))
	x := float32(24)
	for _, col := range columns {
		sort.SliceStable(col, func(i, j int) bool { return len(col[i].fks) > len(col[j].fks) })
		for start := 0; start < len(col); start += limit {
			stackTables(col[start:min(start+limit, len(col))], x)
			x += erBoxW + erGapX
		}
	}
	e.bumpPos()
}

// stackTables places tables one under another in a column at x.
func stackTables(ts []*erTable, x float32) {
	y := float32(24)
	for _, t := range ts {
		t.x, t.y = x, y
		y += t.height() + erGapY
	}
}

// rowY is the middle of a column's row in a table's box, nil column for
// the header.
func (t *erTable) rowY(column string) float32 {
	for i, c := range t.cols {
		if c.Name == column && i < erMaxCols {
			return t.y + erHeaderH + float32(i)*erRowH + erRowH/2 + 4
		}
	}
	return t.y + erHeaderH/2
}

// extent is the size of the diagram: its tables, with a margin.
func (e *Tab) extent() (w, h float32) {
	for _, t := range e.tables {
		w, h = max(w, t.x+erBoxW+40), max(h, t.y+t.height()+40)
	}
	return w, h
}

// refOf is the table a foreign key points at, among those drawn.
func (e *Tab) refOf(t *erTable, fk db.ForeignKey) *erTable {
	schema := cmp.Or(fk.RefSchema, t.schema)
	return e.byName[erKey(schema, fk.RefTable)]
}

// layoutFocus puts the tables that point at the focus on its left, those
// it points at on its right, each side stacked.
func (e *Tab) layoutFocus() {
	if len(e.tables) == 0 {
		return
	}
	focus := e.tables[0]
	var left, right []*erTable
	for _, t := range e.tables[1:] {
		if slices.ContainsFunc(t.fks, func(fk db.ForeignKey) bool { return e.refOf(t, fk) == focus }) {
			left = append(left, t)
		} else {
			right = append(right, t)
		}
	}
	x := float32(24)
	if len(left) > 0 {
		stackTables(left, x)
		x += erBoxW + erGapX
	}
	focus.x, focus.y = x, 24
	stackTables(right, x+erBoxW+erGapX)
	e.bumpPos()
}

// erConnector is a foreign key's line: from the referencing column of
// from to the referenced one of to, along pts.
type erConnector struct {
	from, to *erTable
	fk       db.ForeignKey
	pts      []ui.Point
	self     bool
}

// connectors are the lines of the foreign keys, in a canvas at r.
func (e *Tab) connectors(r ui.Rect) []erConnector {
	var out []erConnector
	for _, t := range e.tables {
		for _, fk := range t.fks {
			ref := e.refOf(t, fk)
			if ref == nil || len(fk.Columns) == 0 {
				continue
			}
			refCol := ""
			if len(fk.RefColumns) > 0 {
				refCol = fk.RefColumns[0]
			}
			y0 := r.Y + t.rowY(fk.Columns[0])
			y1 := r.Y + ref.rowY(refCol)
			if ref == t {
				// A reference to itself: a loop on the right.
				x := r.X + t.x + erBoxW
				out = append(out, erConnector{from: t, to: ref, fk: fk, self: true,
					pts: []ui.Point{{X: x, Y: y0}, {X: x + 18, Y: y0}, {X: x + 18, Y: y1}, {X: x, Y: y1}}})
				continue
			}
			// Leave from the side facing the other table.
			x0, x1 := r.X+t.x, r.X+ref.x+erBoxW
			if ref.x > t.x {
				x0, x1 = r.X+t.x+erBoxW, r.X+ref.x
			}
			mid := e.channel(r, x0, x1, y0, y1)
			out = append(out, erConnector{from: t, to: ref, fk: fk,
				pts: []ui.Point{{X: x0, Y: y0}, {X: mid, Y: y0}, {X: mid, Y: y1}, {X: x1, Y: y1}}})
		}
	}
	return out
}

// linkHit is how near a line the pointer is on it, in DIPs.
const linkHit = 4

// linkAt is the line the point (x, y) is on, -1 for none.
func linkAt(conns []erConnector, x, y float32) int {
	for i, cn := range conns {
		for j := 1; j < len(cn.pts); j++ {
			if segmentDistance(ui.Point{X: x, Y: y}, cn.pts[j-1], cn.pts[j]) <= linkHit {
				return i
			}
		}
	}
	return -1
}

// segmentDistance is how far p is from the segment from a to b.
func segmentDistance(p, a, b ui.Point) float32 {
	dx, dy := b.X-a.X, b.Y-a.Y
	t := float32(0)
	if l := dx*dx + dy*dy; l > 0 {
		t = max(0, min(1, ((p.X-a.X)*dx+(p.Y-a.Y)*dy)/l))
	}
	cx, cy := a.X+t*dx-p.X, a.Y+t*dy-p.Y
	return float32(math.Sqrt(float64(cx*cx + cy*cy)))
}

// drawLinks draws a connector for each foreign key, from the referencing
// column to the referenced one, as connectors found them at the canvas's
// origin; the one the pointer is on stands out.
func (e *Tab) drawLinks(p *ui.Painter, r ui.Rect, conns []erConnector) {
	for i, cn := range conns {
		col, width := s.Palette.Accent.Alpha(0.75), float32(1.5)
		if i == e.linkOn && e.linkOn >= 0 {
			col, width = s.Palette.Accent, 2.5
		}
		pts := cn.pts
		if cn.self {
			for j := 1; j < len(pts); j++ {
				p.Line(r.X+pts[j-1].X, r.Y+pts[j-1].Y, r.X+pts[j].X, r.Y+pts[j].Y, width, col)
			}
			continue
		}
		x0, y0, mid, x1, y1 := r.X+pts[0].X, r.Y+pts[0].Y, r.X+pts[1].X, r.X+pts[3].X, r.Y+pts[3].Y
		p.StrokePath(elbow(x0, y0, mid, x1, y1), width, col)
		// The referenced end: a bar, as crow's foot notation draws "one".
		dir := float32(1)
		if x1 < mid {
			dir = -1
		}
		p.Line(x1-dir*6, y1-5, x1-dir*6, y1+5, width, col)
		p.Fill(ui.Rect{X: x0 - 3, Y: y0 - 3, W: 6, H: 6}, col, 3)
	}
}

// channel is the x where a connector from (x0, y0) to (x1, y1) turns:
// halfway, unless a table stands there, then by the end it goes to or the
// one it leaves, so that no line runs under a table and seems to join it.
func (e *Tab) channel(r ui.Rect, x0, x1, y0, y1 float32) float32 {
	dir := float32(1)
	if x1 < x0 {
		dir = -1
	}
	const by = 24
	for _, x := range []float32{(x0 + x1) / 2, x1 - dir*by, x0 + dir*by} {
		if e.clear(r, x, x0, x1, y0, y1) {
			return x
		}
	}
	return (x0 + x1) / 2
}

// clear reports whether a connector turning at x crosses no table: its
// way along at y0, then down to y1, then along to x1. The ends sit on
// their tables' edges, which is not crossing them.
func (e *Tab) clear(r ui.Rect, x, x0, x1, y0, y1 float32) bool {
	// across reports whether a segment from a to b at c, along or down,
	// passes through the box from lo to hi there, between top and bottom.
	across := func(a, b, c, lo, hi, top, bottom float32) bool {
		return c > top && c < bottom && max(min(a, b), lo) < min(max(a, b), hi)
	}
	for _, t := range e.tables {
		bx, by := r.X+t.x, r.Y+t.y
		bw, bh := float32(erBoxW), t.height()
		if across(x0, x, y0, bx, bx+bw, by, by+bh) || across(y0, y1, x, by, by+bh, bx, bx+bw) || across(x, x1, y1, bx, bx+bw, by, by+bh) {
			return false
		}
	}
	return true
}

// elbow is a connector from (x0, y0) along to x, down to y1 and along to
// (x1, y1), its corners rounded.
func elbow(x0, y0, x, x1, y1 float32) *ui.Path {
	sign := func(v float32) float32 {
		if v < 0 {
			return -1
		}
		return 1
	}
	abs := func(v float32) float32 { return v * sign(v) }
	rr := min(6, abs(y1-y0)/2, abs(x-x0), abs(x1-x))
	path := (&ui.Path{}).MoveTo(x0, y0)
	if rr <= 0 {
		return path.LineTo(x, y0).LineTo(x, y1).LineTo(x1, y1)
	}
	a, b, v := sign(x-x0), sign(x1-x), sign(y1-y0)
	return path.LineTo(x-a*rr, y0).QuadTo(x, y0, x, y0+v*rr).
		LineTo(x, y1-v*rr).QuadTo(x, y1, x+b*rr, y1).LineTo(x1, y1)
}

// foreignKeysNote says that a table's foreign keys could not be read.
func foreignKeysNote(table string, err error) string {
	return "The foreign keys of " + table + " could not be read: " + err.Error()
}

// loadNeighbours reads a table, the tables its foreign keys point at, and
// those whose foreign keys point at it, with their columns and keys. Only
// the table itself must be read: a neighbour whose columns cannot be is
// drawn unreadable, and notes say which links could not be read.
func loadNeighbours(ctx context.Context, d *db.DB, focus db.Object) (tables []*erTable, notes []string, err error) {
	seen := map[string]bool{}
	add := func(schema string, obj db.Object) error {
		if seen[erKey(schema, obj.Name)] {
			return nil
		}
		seen[erKey(schema, obj.Name)] = true
		t := &erTable{schema: schema, obj: obj}
		var err error
		if t.cols, err = d.Dialect.Columns(ctx, d.Catalog(), schema, obj.Name); err != nil {
			if len(tables) == 0 {
				return err
			}
			t.unreadable = err.Error()
		} else if t.fks, err = d.Dialect.ForeignKeys(ctx, d.Catalog(), schema, obj.Name); err != nil {
			notes = append(notes, foreignKeysNote(obj.Name, err))
		}
		tables = append(tables, t)
		return nil
	}
	if err := add(focus.Schema, focus); err != nil {
		return nil, nil, err
	}
	for _, fk := range tables[0].fks {
		schema := cmp.Or(fk.RefSchema, focus.Schema)
		add(schema, db.Object{Schema: schema, Name: fk.RefTable, Kind: db.KindTable, Rows: -1})
	}
	refs, err := d.Dialect.ReferencedBy(ctx, d.Catalog(), focus.Schema, focus.Name)
	if err != nil {
		notes = append(notes, "The tables that refer to "+focus.Name+" could not be read: "+err.Error())
	}
	for _, r := range refs {
		add(r.Schema, db.Object{Schema: r.Schema, Name: r.Table, Kind: db.KindTable, Rows: -1})
	}
	return tables, notes, nil
}
