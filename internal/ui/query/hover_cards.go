package query

import (
	"cmp"
	"slices"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// object is a table or a view of the catalog, by schema ("" for the
// editor's) and name; reading the schema when it is not read.
func (q *Tab) object(schema, name string) (db.Object, bool) {
	if schema == "" {
		schema = q.currentSchema()
	}
	cn := q.Conn
	if cn.Status != connection.StatusConnected {
		return db.Object{}, false
	}
	objs, _ := connection.ObjectsOf(q.a, cn, q.Database, schema)
	i := slices.IndexFunc(objs, func(o db.Object) bool { return strings.EqualFold(o.Name, name) })
	if i < 0 {
		return db.Object{}, false
	}
	o := objs[i]
	if o.Schema == "" {
		o.Schema = schema
	}
	return o, true
}

// columnOf is a column of a table, its columns read when they are not.
func (q *Tab) columnOf(obj db.Object, name string) (db.Column, bool) {
	cols, _ := connection.ColumnsOf(q.a, q.Conn, q.Database, obj.Schema, obj.Name)
	i := slices.IndexFunc(cols, func(c db.Column) bool { return strings.EqualFold(c.Name, name) })
	if i < 0 {
		return db.Column{}, false
	}
	return cols[i], true
}

// routine is a function or a procedure of the editor's schema.
func (q *Tab) routine(name string) (db.Item, bool) {
	items := q.Conn.Items[connection.SchemaKey{Database: q.Database, Schema: q.currentSchema()}]
	i := slices.IndexFunc(items, func(it db.Item) bool {
		return (it.Kind == db.ItemFunction || it.Kind == db.ItemProcedure) && strings.EqualFold(it.Name, name)
	})
	if i < 0 {
		return db.Item{}, false
	}
	return items[i], true
}

// hoverCard fills the card of a target.
func (q *Tab) hoverCard(c *ui.Context, card *widgets.Card, h hoverTarget) {
	if q.closed {
		card.Header(c, widgets.IconCode, widgets.ToneTable, "Closed", "")
		card.Note(c, "The editor this card is of was closed.")
		return
	}
	cn := q.Conn
	switch h.kind {
	case hoverTable:
		o := dataview.TableCardOptions{
			Insert:        func(col string) { q.insertColumn(h, col) },
			Used:          h.used,
			Join:          func(r dataview.Relation) { q.insertJoin(h, r, h.start) },
			Usages:        func() { q.GoTo(h.start); q.findUsages() },
			Alias:         h.alias,
			StructureKeys: "F12",
		}
		if card.Pinned() {
			// The text has moved on since: the join goes in the statement
			// at the caret, and the usages, of a place, are left out.
			o.Join = func(r dataview.Relation) { q.insertJoin(h, r, q.Editor.Caret()) }
			o.Usages = nil
		}
		dataview.TableCard(c, card, q.a, cn, q.Database, h.obj, o)
	case hoverColumn:
		dataview.ColumnCard(c, card, q.a, cn, q.Database, h.obj.Schema, h.obj.Name, h.col, dataview.ColumnCardOptions{})
	case hoverColumns:
		card.Header(c, widgets.IconColumns, widgets.ToneColumn, h.col.Name, "in "+strings.Join(h.tables, ", "))
		card.Note(c, "More than one of the statement's tables has it: qualify it to say which.")
	case hoverRoutine:
		kind := "Function"
		if h.item.Kind == db.ItemProcedure {
			kind = "Procedure"
		}
		card.Header(c, widgets.IconCode, widgets.ToneFunction, h.item.Name, h.item.Schema)
		card.Mono(c, h.item.Name+"("+h.item.Detail+")")
		card.Meta(c, kind)
		card.Actions(c, func(a *widgets.CardActions) {
			if a.Button(c, "Open Definition", "") {
				dataview.OpenItemDefinition(q.a, cn, q.Database, h.item)
			}
			a.Copy(c, "Copy Name", h.item.Name)
		})
	case hoverFunction:
		q.functionCard(c, card, h)
	case hoverParam:
		q.paramCard(c, card, h)
	case hoverStar:
		q.starCard(c, card, h)
	case hoverDerived:
		q.derivedCard(c, card, h)
	}
}

// functionCard shows a built-in function's signatures, the ones taking as
// many arguments as the call gives first.
func (q *Tab) functionCard(c *ui.Context, card *widgets.Card, h hoverTarget) {
	card.Header(c, widgets.IconCode, widgets.ToneFunction, h.fn, "")
	sigs, read := q.Conn.Signatures[strings.ToLower(h.fn)]
	if q.Conn.Signatures == nil {
		if q.Conn.Status == connection.StatusConnected {
			connection.LoadSignatures(q.a, q.Conn, nil)
			card.Placeholder(c, 2)
			return
		}
		read = false
	}
	if !read || len(sigs) == 0 {
		card.Note(c, "No signature known for this function.")
		return
	}
	// Sorted once while the card shows: those taking as many arguments as
	// the call gives first.
	sigs = *widgets.Keep(card, "signatures", func() []db.Signature {
		sorted := slices.Clone(sigs)
		slices.SortStableFunc(sorted, func(a, b db.Signature) int {
			return arityDistance(a.Args, h.args) - arityDistance(b.Args, h.args)
		})
		return sorted
	})
	sig := sigs[card.Pages(c, len(sigs))]
	line := sig.Name + "(" + sig.Args + ")"
	if sig.Result != "" {
		line += " → " + sig.Result
	}
	card.Mono(c, line)
	card.Comment(c, sig.Description)
	kind := "Built-in"
	if sig.Aggregate {
		kind = "Built-in aggregate"
	}
	card.Meta(c, kind)
}

// arityDistance is how far a signature's arguments are from n.
func arityDistance(args string, n int) int {
	if strings.Contains(args, "...") {
		return 0
	}
	count := 0
	if strings.TrimSpace(args) != "" {
		count = 1 + strings.Count(args, ",")
	}
	if count > n {
		return count - n
	}
	return n - count
}

// paramCard shows the value a parameter is sent with.
func (q *Tab) paramCard(c *ui.Context, card *widgets.Card, h hoverTarget) {
	card.Header(c, widgets.IconCode, widgets.ToneParam, h.param, "parameter")
	q.readKeptParams()
	in := q.paramsBarState.keptOf(h.param)
	if in == blankParam || in.Value == "" {
		card.Note(c, "Asked when run: no value is kept for it on this connection.")
	} else {
		card.Rows(c, [][2]string{{"value", in.Value}, {"sent as", in.Kind}})
	}
	card.Actions(c, func(a *widgets.CardActions) { a.Copy(c, "Copy Name", h.param) })
}

// starCard shows the columns a * reads, and expands it to them.
func (q *Tab) starCard(c *ui.Context, card *widgets.Card, h hoverTarget) {
	refs := h.refs
	if h.alias != "" {
		refs = slices.DeleteFunc(slices.Clone(refs), func(r sqltext.TableRef) bool {
			return !strings.EqualFold(r.Alias, h.alias) && !strings.EqualFold(r.Name, h.alias)
		})
	}
	derived := derivedTables(q.statementTokens(h.start), q.Editor.Dialect)
	var cols []widgets.CardColumn
	var names []string
	reading := false
	qualify := len(refs) > 1 || h.alias != ""
	for _, r := range refs {
		prefix := ""
		if qualify {
			prefix = cmp.Or(r.Alias, r.Name) + "."
		}
		if dt, ok := derived[strings.ToLower(r.Name)]; ok {
			for _, c := range dt.columns {
				cols = append(cols, widgets.CardColumn{Name: prefix + c})
				names = append(names, prefix+c)
			}
			continue
		}
		obj, ok := q.object(r.Schema, r.Name)
		if !ok {
			continue
		}
		list, ok := connection.ColumnsOf(q.a, q.Conn, q.Database, obj.Schema, obj.Name)
		if !ok {
			reading = reading || q.Conn.Loading[connection.ObjectKey{Database: q.Database, Schema: obj.Schema, Name: obj.Name}]
			continue
		}
		for _, c := range list {
			cols = append(cols, widgets.CardColumn{Name: prefix + c.Name, Type: c.Type, Key: c.PrimaryKey})
			names = append(names, prefix+q.quoteName(c.Name))
		}
	}
	label := "*"
	if h.alias != "" {
		label = h.alias + ".*"
	}
	card.Header(c, widgets.IconColumns, widgets.ToneColumn, label, widgets.Count(len(cols), "column"))
	switch {
	case reading:
		card.Placeholder(c, 3)
		return
	case len(cols) == 0:
		card.Note(c, "The statement's tables are not read yet.")
		return
	}
	card.Columns(c, cols, widgets.ColumnsOptions{})
	switch {
	case slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, "?") }):
		card.Note(c, "An expression without a name gives a column: name it with AS to expand the *.")
	default:
		card.Actions(c, func(a *widgets.CardActions) {
			if a.AnchoredButton(c, "Expand") {
				q.replaceText(h.start, h.end, strings.Join(names, ", "))
			}
		})
	}
}

// derivedCard shows a CTE's or a subquery's columns.
func (q *Tab) derivedCard(c *ui.Context, card *widgets.Card, h hoverTarget) {
	dt := h.derived
	where := "subquery"
	if dt.cte {
		where = "common table expression"
	}
	card.Header(c, widgets.IconTable, widgets.ToneTable, dt.name, where)
	card.Meta(c, "Defined in this statement")
	cols := make([]widgets.CardColumn, len(dt.columns))
	for i, c := range dt.columns {
		cols[i] = widgets.CardColumn{Name: c}
	}
	if len(cols) > 0 {
		card.Columns(c, cols, widgets.ColumnsOptions{Insert: func(col string) {
			q.Editor.State.Insert(dt.name + "." + col)
		}})
	}
	card.Actions(c, func(a *widgets.CardActions) {
		if a.AnchoredButton(c, "Go to Definition") {
			q.GoTo(dt.at)
		}
		a.Copy(c, "Copy Name", dt.name)
	})
}
