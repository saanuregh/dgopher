package query

import (
	"cmp"
	"slices"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/params"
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
	key := connection.SchemaKey{Database: q.Database, Schema: schema}
	objs, ok := cn.Objects[key]
	if !ok && cn.LoadErr[key] == "" {
		dbName := q.Database
		q.a.Post(func() { connection.ObjectsOf(q.a, cn, dbName, schema) })
	}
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
func (q *Tab) hoverCard(card *widgets.Card, h hoverTarget) {
	if q.closed {
		card.Header(widgets.IconCode, widgets.ToneTable, "Closed", "")
		card.Note("The editor this card is of was closed.")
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
		dataview.TableCard(card, q.a, cn, q.Database, h.obj, o)
	case hoverColumn:
		dataview.ColumnCard(card, q.a, cn, q.Database, h.obj.Schema, h.obj.Name, h.col, dataview.ColumnCardOptions{})
	case hoverColumns:
		card.Header(widgets.IconColumns, widgets.ToneColumn, h.col.Name, "in "+strings.Join(h.tables, ", "))
		card.Note("More than one of the statement's tables has it: qualify it to say which.")
	case hoverRoutine:
		kind := "Function"
		if h.item.Kind == db.ItemProcedure {
			kind = "Procedure"
		}
		card.Header(widgets.IconCode, widgets.ToneFunction, h.item.Name, h.item.Schema)
		card.Mono(h.item.Name + "(" + h.item.Detail + ")")
		card.Meta(kind)
		card.Actions(func(a *widgets.CardActions) {
			a.Button("Open Definition", "", func() {
				dataview.OpenItemDefinition(q.a, cn, q.Database, h.item)
			})
			a.Copy("Copy Name", h.item.Name)
		})
	case hoverFunction:
		q.functionCard(card, h)
	case hoverParam:
		q.paramCard(card, h)
	case hoverStar:
		q.starCard(card, h)
	case hoverDerived:
		q.derivedCard(card, h)
	}
}

// functionCard shows a built-in function's signatures, the ones taking as
// many arguments as the call gives first.
func (q *Tab) functionCard(card *widgets.Card, h hoverTarget) {
	card.Header(widgets.IconCode, widgets.ToneFunction, h.fn, "")
	ui.Dynamic(func() {
		q.a.TrackConn(q.Conn)
		sigs, read := q.Conn.Signatures[strings.ToLower(h.fn)]
		if q.Conn.Signatures == nil {
			if q.Conn.Status == connection.StatusConnected {
				q.a.Post(func() { connection.LoadSignatures(q.a, q.Conn, nil) })
				card.Placeholder(2)
				return
			}
			read = false
		}
		if !read || len(sigs) == 0 {
			card.Note("No signature known for this function.")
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
		page := card.Pages(len(sigs))
		ui.DynamicOn(page.Get, func(i int) {
			sig := sigs[min(max(i, 0), len(sigs)-1)]
			line := sig.Name + "(" + sig.Args + ")"
			if sig.Result != "" {
				line += " → " + sig.Result
			}
			card.Mono(line)
			card.Comment(sig.Description)
			kind := "Built-in"
			if sig.Aggregate {
				kind = "Built-in aggregate"
			}
			card.Meta(kind)
		})
	})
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
func (q *Tab) paramCard(card *widgets.Card, h hoverTarget) {
	card.Header(widgets.IconCode, widgets.ToneParam, h.param, "parameter")
	ui.DynamicOn(func() params.Input {
		keptParamsVer.Get()
		q.a.TrackConn(q.Conn)
		q.readKeptParams()
		return q.paramsBarState.keptOf(h.param)
	}, func(in params.Input) {
		if in == blankParam || in.Value == "" {
			card.Note("Asked when run: no value is kept for it on this connection.")
		} else {
			card.Rows([][2]string{{"value", in.Value}, {"sent as", in.Kind}})
		}
	})
	card.Actions(func(a *widgets.CardActions) { a.Copy("Copy Name", h.param) })
}

// starCard shows the columns a * reads, and expands it to them.
func (q *Tab) starCard(card *widgets.Card, h hoverTarget) {
	ui.Dynamic(func() {
		q.a.TrackConn(q.Conn)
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
			colKey := connection.ObjectKey{Database: q.Database, Schema: obj.Schema, Name: obj.Name}
			list, ok := q.Conn.Columns[colKey]
			if !ok {
				if q.Conn.LoadErr[colKey] == "" {
					dbName, sc, nm := q.Database, obj.Schema, obj.Name
					q.a.Post(func() { connection.ColumnsOf(q.a, q.Conn, dbName, sc, nm) })
					reading = true
				} else {
					reading = reading || q.Conn.Loading[colKey]
				}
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
		card.Header(widgets.IconColumns, widgets.ToneColumn, label, widgets.Count(len(cols), "column"))
		switch {
		case reading:
			card.Placeholder(3)
			return
		case len(cols) == 0:
			card.Note("The statement's tables are not read yet.")
			return
		}
		card.Columns(cols, widgets.ColumnsOptions{})
		switch {
		case slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, "?") }):
			card.Note("An expression without a name gives a column: name it with AS to expand the *.")
		default:
			card.Actions(func(a *widgets.CardActions) {
				a.AnchoredButton("Expand", func() {
					q.replaceText(h.start, h.end, strings.Join(names, ", "))
				})
			})
		}
	})
}

// derivedCard shows a CTE's or a subquery's columns.
func (q *Tab) derivedCard(card *widgets.Card, h hoverTarget) {
	dt := h.derived
	where := "subquery"
	if dt.cte {
		where = "common table expression"
	}
	card.Header(widgets.IconTable, widgets.ToneTable, dt.name, where)
	card.Meta("Defined in this statement")
	cols := make([]widgets.CardColumn, len(dt.columns))
	for i, c := range dt.columns {
		cols[i] = widgets.CardColumn{Name: c}
	}
	if len(cols) > 0 {
		card.Columns(cols, widgets.ColumnsOptions{Insert: func(col string) {
			q.Editor.State.Insert(dt.name + "." + col)
		}})
	}
	card.Actions(func(a *widgets.CardActions) {
		a.AnchoredButton("Go to Definition", func() {
			q.GoTo(dt.at)
		})
		a.Copy("Copy Name", dt.name)
	})
}
