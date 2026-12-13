// Package querybuilder is the visual SELECT query builder dialog: it picks
// tables, joins, columns, aggregates, conditions, ordering and limits and
// writes the SQL to copy or open in an editor.
package querybuilder

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// Dialog builds a SELECT from tables, columns, conditions and an order
// chosen rather than typed.
type Dialog struct {
	open     bool
	conn     *connection.Conn
	database string
	tables   []*qbTable
	columns  []qbColumn
	conds    []dataview.FilterCond
	any      int
	sorts    []qbSort
	limit    string
	distinct bool

	schemaTables []db.Object // the first table's schema's, for a join chosen by hand
	add          string      // the candidate chosen to join
	colKeys      widgets.RowKeys
	condKeys     widgets.RowKeys
	sortKeys     widgets.RowKeys
	dismiss      widgets.DismissGuard
}

// inputs are what the user chose in the builder (widgets.DismissGuard):
// its tables and their columns chosen, as read, and the rest.
func (b *Dialog) inputs() any {
	type table struct {
		schema, name, alias string
		chosen              []string
		left                int
		on                  []qbOn
	}
	tables := make([]table, len(b.tables))
	for i, t := range b.tables {
		var chosen []string
		for k, on := range t.chosen {
			if on {
				chosen = append(chosen, t.cols[k].Name)
			}
		}
		tables[i] = table{t.schema, t.name, t.alias, chosen, t.left, t.on}
	}
	return struct {
		tables   []table
		columns  []qbColumn
		conds    []dataview.FilterCond
		any      int
		sorts    []qbSort
		limit    string
		distinct bool
	}{tables, b.columns, b.conds, b.any, b.sorts, b.limit, b.distinct}
}

// Open builds a query of a table, which can then join others.
func Open(a host.Base, cn *connection.Conn, database string, obj db.Object) *Dialog {
	b := &Dialog{open: true, conn: cn, database: database, limit: "100"}
	b.addTable(a, obj.Schema, obj.Name, nil)
	poolOf := cn.PoolFor(database)
	a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var objs []db.Object
		if err == nil {
			objs, err = d.Dialect.Objects(ctx, d.Catalog(), obj.Schema)
		}
		return func() {
			if err == nil {
				// Tables first, then views: both join.
				b.schemaTables = append(connection.SortedObjects(objs, false), connection.SortedObjects(objs, true)...)
			}
		}
	})
	return b
}

// addTable adds a table, joined by on, and reads its columns and keys.
func (b *Dialog) addTable(a host.Base, schema, name string, on []qbOn) {
	t := &qbTable{schema: schema, name: name, alias: b.aliasFor(name), loading: true, on: on}
	b.tables = append(b.tables, t)
	poolOf := b.conn.PoolFor(b.database)
	host.BackgroundResetOnPanic(a, func() { t.loading = false }, func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var cols []db.Column
		var fks []db.ForeignKey
		var refs []db.Reference
		var fkErr, refErr error
		if err == nil {
			cols, err = d.Dialect.Columns(ctx, d.Catalog(), schema, name)
		}
		if err == nil {
			fks, fkErr = d.Dialect.ForeignKeys(ctx, d.Catalog(), schema, name)
			refs, refErr = d.Dialect.ReferencedBy(ctx, d.Catalog(), schema, name)
		}
		return func() {
			t.loading = false
			if err != nil {
				t.err = err.Error()
				return
			}
			t.cols, t.fks, t.refs, t.chosen = cols, fks, refs, make([]bool, len(cols))
			if fe := cmp.Or(fkErr, refErr); fe != nil {
				t.fkErr = fe.Error()
			}
			if others := b.labels(t); len(t.on) == 0 && len(b.tables) > 1 && len(cols) > 0 && len(others) > 0 {
				// Joined by hand: on its first column, to be chosen.
				t.on = []qbOn{{column: cols[0].Name, other: others[0]}}
			}
		}
	})
}

// Draw draws the query builder modal and reports whether it remains open.
func (b *Dialog) Draw(a host.Base, c *ui.Context) bool {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	_, winH := c.Size()
	sql, err := b.sql()
	section := func(title string) {
		ui.Text(c, title).FontSize(widgets.TextSmall).Bold().TextColor(pal.Muted).Padding(6, 0, 0, 0)
	}
	dlg := widgets.Modal(c, &b.open, widgets.DialogWide, func() {
		// A height of its own, for its sections to scroll in.
		ui.Column(c).Height(min(winH-60, 860)).Gap(8).Children(func() {
			widgets.DialogTitle(c, "Build a Query · "+b.conn.Config.Name)
			ui.Scroll(c).Grow(1).Children(func() {
				ui.Column(c).Gap(6).Padding(0, 0, 8, 0).Children(func() {
					section("Tables")
					b.tablesView(a, c)
					section("Columns")
					b.columnsView(c)
					section("Rows where")
					b.condsView(c)
					section("Order and limit")
					b.orderView(c)
				})
			})
			ui.Scroll(c).MaxHeight(180).Radius(widgets.RadiusMedium).Background(pal.EditorBg).Border(1, th.Border).Children(func() {
				if err != nil {
					ui.Text(c, widgets.Sentence(err.Error())).FontSize(widgets.TextBody).TextColor(pal.Muted).Padding(8, 10)
					return
				}
				ui.Text(c, sql).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Padding(8, 10).Selectable()
			})
			ui.Row(c).Gap(8).Children(func() {
				ui.Spacer(c)
				if ui.Button(c, "Cancel").Clicked() {
					b.open = false
				}
				if widgets.Clicked(ui.Button(c, "Copy SQL"), widgets.WhyNot(err)) {
					a.WriteClipboard(sql)
				}
				if widgets.ActivatedUnless(c, ui.PrimaryButton(c, "Open in Editor"), widgets.WhyNot(err)) {
					a.NewQueryTab(b.conn, b.database, sql+";\n")
					b.open = false
				}
			})
		})
	})
	b.dismiss.Keep(c, dlg, &b.open, b.inputs(), false)
	return b.open
}

func (b *Dialog) tablesView(a host.Base, c *ui.Context) {
	pal := widgets.PaletteOf(c)
	var drop *qbTable
	for i, t := range b.tables {
		ui.Column(c.Key(fmt.Sprintf("qb-table-%p", t))).Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t.alias).Font(widgets.MonoFont).Bold()
				ui.Text(c, t.schema+"."+t.name).FontSize(widgets.TextSmall).TextColor(pal.Muted)
				if t.err != "" {
					widgets.FormError(c, t.err).Shrink(1)
				}
				if t.fkErr != "" {
					ui.Text(c, "Couldn't read foreign keys").FontSize(widgets.TextSmall).TextColor(pal.Muted).Tooltip(t.fkErr)
				}
				if i == 0 {
					return
				}
				ui.Segmented(c, &t.left, "Join", "Left Join").Label("Join of " + t.alias)
				ui.Spacer(c)
				if widgets.IconButton(c, widgets.IconX, "Remove "+t.alias).Clicked() {
					drop = t
				}
			})
			if i == 0 {
				return
			}
			names := lists.Map(t.cols, func(col db.Column) string { return col.Name })
			others := b.labels(t)
			remove := -1
			for k := range t.on {
				on := &t.on[k]
				ui.Row(c.Key(fmt.Sprint("on-", k))).Gap(6).AlignItems(ui.Center).PaddingX(24).Children(func() {
					if k == 0 {
						ui.Text(c, "on").FontSize(widgets.TextSmall).TextColor(pal.Muted).Width(28)
					} else {
						ui.Text(c, "and").FontSize(widgets.TextSmall).TextColor(pal.Muted).Width(28)
					}
					ui.Text(c, t.alias+".").Font(widgets.MonoFont).FontSize(widgets.TextSmall)
					ui.Select(c, &on.column, names).Width(180).Label("Column of " + t.alias)
					ui.Text(c, "=").TextColor(pal.Muted)
					ui.Select(c, &on.other, others).Width(240).Label("Column it equals")
					if widgets.Clicked(widgets.IconButton(c, widgets.IconX, "Remove the condition"), widgets.When(len(t.on) == 1, "A join keeps one condition")) {
						remove = k
					}
				})
			}
			if remove >= 0 {
				t.on = slices.Delete(t.on, remove, remove+1)
			}
			if len(names) > 0 && len(others) > 0 && ui.Link(c, "and on another column", "").FontSize(widgets.TextSmall).Clicked() {
				t.on = append(t.on, qbOn{column: names[0], other: others[0]})
			}
		})
	}
	if drop != nil {
		b.removeTable(drop)
	}
	cands := b.candidates()
	labels := lists.Map(cands, func(cand qbCandidate) string { return cand.label })
	if len(labels) == 0 {
		return
	}
	if !slices.Contains(labels, b.add) {
		b.add = labels[0]
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Select(c, &b.add, labels).Width(520).Label("Table to join").AutoFocus()
		if ui.Button(c, "Join").Clicked() {
			cand := cands[slices.Index(labels, b.add)]
			b.addTable(a, cand.schema, cand.name, cand.on)
		}
	})
}

func (b *Dialog) columnsView(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	for _, t := range b.tables {
		ui.Row(c.Key(fmt.Sprintf("qb-cols-%p", t))).Gap(10).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Text(c, t.alias).Font(widgets.MonoFont).FontSize(widgets.TextSmall).TextColor(pal.Muted).Width(120)
			for k, col := range t.cols {
				label := t.alias + "." + col.Name
				if ui.Checkbox(c, &t.chosen[k], col.Name).Changed() {
					b.setChosen(label, t.chosen[k])
				}
			}
		})
	}
	if len(b.columns) == 0 {
		ui.Text(c, "None chosen: every column, *.").FontSize(widgets.TextSmall).TextColor(pal.Muted)
		return
	}
	remove := -1
	for i := range b.columns {
		col := &b.columns[i]
		ui.Row(c.Key(b.colKeys.Key("qb-col-", i))).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, col.label).Font(widgets.MonoFont).FontSize(widgets.TextBody).Width(260).SingleLine()
			agg := cmp.Or(col.agg, noAggregate)
			if ui.Select(c, &agg, aggregates).Width(160).Label("Aggregate of " + col.label).Changed() {
				col.agg = agg
				if agg == noAggregate {
					col.agg = ""
				}
			}
			if widgets.IconButton(c, widgets.IconX, "Remove "+col.label).Clicked() {
				remove = i
			}
		})
	}
	if remove >= 0 {
		label := b.columns[remove].label
		b.setChosen(label, false)
		for _, t := range b.tables {
			for k, col := range t.cols {
				if t.alias+"."+col.Name == label {
					t.chosen[k] = false
				}
			}
		}
	}
	if slices.ContainsFunc(b.columns, func(c qbColumn) bool { return c.agg != "" }) {
		ui.Text(c, "With an aggregate, the rows are grouped by the other columns.").FontSize(widgets.TextSmall).TextColor(pal.Muted)
	}
}

func (b *Dialog) condsView(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	columns := b.labels(nil)
	ops := dataview.FilterOpLabels()
	remove := -1
	for i := range b.conds {
		bc := &b.conds[i]
		op := dataview.FilterOps[slices.IndexFunc(dataview.FilterOps, func(o dataview.FilterOp) bool { return o.Label == bc.Op })]
		ui.Row(c.Key(b.condKeys.Key("qb-cond-", i))).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Select(c, &bc.Column, columns).Width(260).Label("Column")
			ui.Select(c, &bc.Op, ops).Width(150).Label("Operator")
			if op.Values > 0 {
				placeholder := "value"
				if op.Op == "in" {
					placeholder = "a, b, c"
				}
				ui.TextInput(c, &bc.Value).Placeholder(placeholder).Font(widgets.MonoFont).Width(200).Label("Value")
			}
			if op.Values == 2 {
				ui.Text(c, "and").FontSize(widgets.TextSmall).TextColor(pal.Muted)
				ui.TextInput(c, &bc.To).Placeholder("value").Font(widgets.MonoFont).Width(200).Label("Second value")
			}
			if widgets.IconButton(c, widgets.IconX, "Remove the condition").Clicked() {
				remove = i
			}
		})
	}
	if remove >= 0 {
		widgets.DeleteRow(&b.conds, &b.condKeys, remove)
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if len(columns) > 0 && widgets.ToolButton(c, widgets.IconPlus, "Condition", "Add a condition").Clicked() {
			b.addCond(dataview.FilterCond{Column: columns[0], Op: dataview.FilterOps[0].Label})
		}
		if len(b.conds) > 1 {
			ui.Segmented(c, &b.any, "All", "Any").Label("Rows meeting")
		}
	})
}

func (b *Dialog) orderView(c *ui.Context) {
	choices := b.sortChoices()
	b.pruneSorts(choices)
	remove := -1
	for i := range b.sorts {
		s := &b.sorts[i]
		ui.Row(c.Key(b.sortKeys.Key("qb-sort-", i))).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Select(c, &s.label, choices).Width(260).Label("Sorted by")
			ui.Segmented(c, &s.desc, "Ascending", "Descending").Label("Direction")
			if widgets.IconButton(c, widgets.IconX, "Remove the order").Clicked() {
				remove = i
			}
		})
	}
	if remove >= 0 {
		widgets.DeleteRow(&b.sorts, &b.sortKeys, remove)
	}
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		if len(choices) > 0 && widgets.ToolButton(c, widgets.IconPlus, "Order", "Sort the rows by a column").Clicked() {
			b.addSort(qbSort{label: choices[0]})
		}
		ui.Text(c, "Limit").FontSize(widgets.TextSmall).TextColor(widgets.PaletteOf(c).Muted)
		ui.TextInput(c, &b.limit).Width(90).Placeholder("none").Label("Limit")
		ui.Checkbox(c, &b.distinct, "Distinct rows")
	})
}
