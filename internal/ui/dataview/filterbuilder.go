package dataview

import (
	"errors"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// FilterOp is an operator of the filter and query builders: its label, the
// condition's op, and how many values it takes.
type FilterOp struct {
	Label, Op string
	Values    int
}

// FilterOps are the filter operators shown in the filter and query builders.
var FilterOps = []FilterOp{
	{"=", "=", 1}, {"≠", "<>", 1}, {">", ">", 1}, {"≥", ">=", 1}, {"<", "<", 1}, {"≤", "<=", 1},
	{"contains", "contains", 1}, {"does not contain", "notcontains", 1}, {"starts with", "prefix", 1}, {"ends with", "suffix", 1},
	{"is one of", "in", 1}, {"is not one of", "notin", 1}, {"is between", "between", 2}, {"is NULL", "null", 0}, {"is not NULL", "notnull", 0},
}

// FilterOpLabels are the display labels of FilterOps in order.
func FilterOpLabels() []string {
	return lists.Map(FilterOps, func(o FilterOp) string { return o.Label })
}

func isListOp(op string) bool { return op == "in" || op == "notin" }

// filterBuilder builds the filter of the rows from conditions chosen
// rather than typed: a column, an operator and a value each.
type filterBuilder struct {
	// any joins the conditions with OR, else with AND.
	any   int
	conds []FilterCond
	keys  widgets.RowKeys
	// from is the filter of the rows it was filled from.
	from string
}

// FilterCond is one condition chosen in a filter or query builder.
type FilterCond struct {
	Column, Op string // labels the selects show
	Value, To  string
	// sql is the condition as applied, sent as it is while the column,
	// operator and values are still those shown: values made text again
	// may not mean what they did. Without a column, it is a filter typed,
	// which shows as its SQL.
	sql   string
	shown [4]string
}

// applied reports whether the condition is sent as it was applied.
func (bc FilterCond) applied() bool {
	return bc.sql != "" && (bc.Column == "" || bc.shown == [4]string{bc.Column, bc.Op, bc.Value, bc.To})
}

// builtFilter is what the filter builder last applied: the filter it
// wrote and its conditions.
type builtFilter struct {
	where string
	conds []FilterCond
	any   int
}

// newFilterBuilder shows the filter of the rows as conditions: those the
// builder applied, or the filter typed as its SQL, then those of the
// Filter menu.
func (v *Viewer) newFilterBuilder() *filterBuilder {
	b := &filterBuilder{from: v.where}
	typed := strings.TrimSpace(v.typedWhere)
	switch {
	case typed == "":
	// Conditions joined with OR stay one when the menu's join them.
	case typed == v.built.where && (v.built.any == 0 || len(v.menuFilters) == 0):
		b.any = v.built.any
		for _, bc := range v.built.conds {
			widgets.AppendRow(&b.conds, &b.keys, bc)
		}
	default:
		widgets.AppendRow(&b.conds, &b.keys, FilterCond{sql: typed})
	}
	for _, f := range v.menuFilters {
		op := slices.IndexFunc(FilterOps, func(o FilterOp) bool { return o.Op == f.cond.op })
		if op < 0 {
			widgets.AppendRow(&b.conds, &b.keys, FilterCond{sql: f.sql})
			continue
		}
		bc := FilterCond{Column: v.src.Cols[f.col].Name, Op: FilterOps[op].Label, sql: f.sql}
		vals := lists.Map(f.cond.vals, func(x any) string { return db.Display(x) })
		if isListOp(f.cond.op) {
			bc.Value = strings.Join(vals, ", ")
		} else if len(vals) > 0 {
			bc.Value = vals[0]
		}
		bc.shown = [4]string{bc.Column, bc.Op, bc.Value, bc.To}
		widgets.AppendRow(&b.conds, &b.keys, bc)
	}
	if len(b.conds) == 0 {
		b.add(v.src.Cols[0].Name)
	}
	return b
}

func (b *filterBuilder) add(column string) {
	widgets.AppendRow(&b.conds, &b.keys, FilterCond{Column: column, Op: FilterOps[0].Label})
}

// where writes the conditions as the filter of the rows.
func (b *filterBuilder) where(v *Viewer) (string, error) {
	d := v.dialect()
	return CondsSQL(v.source.Conn.Config.Engine, b.any == 1, b.conds, func(column string) (string, bool) {
		ok := slices.ContainsFunc(v.src.Cols, func(c db.ColumnInfo) bool { return c.Name == column })
		return d.Quote(column), ok
	})
}

// CondsSQL writes conditions chosen, each a column, an operator and its
// values, as SQL, all of them or one at least; expr writes a
// column as SQL, false for one not known. orJoined joins them with OR.
func CondsSQL(e db.Engine, orJoined bool, conds []FilterCond, expr func(column string) (string, bool)) (string, error) {
	var parts []string
	for _, bc := range conds {
		if bc.applied() {
			sql := bc.sql
			if len(conds) > 1 {
				sql = "(" + sql + ")"
			}
			parts = append(parts, sql)
			continue
		}
		col, ok := expr(bc.Column)
		op := FilterOps[slices.IndexFunc(FilterOps, func(o FilterOp) bool { return o.Label == bc.Op })]
		if !ok {
			return "", errors.New("choose a column")
		}
		c := rowCond{op: op.Op}
		switch {
		case isListOp(op.Op):
			for _, s := range strings.Split(bc.Value, ",") {
				if s = strings.TrimSpace(s); s != "" {
					c.vals = append(c.vals, typedFilterValue(s))
				}
			}
		case op.Values == 2:
			c.vals = []any{typedFilterValue(strings.TrimSpace(bc.Value)), typedFilterValue(strings.TrimSpace(bc.To))}
		case op.Values == 1:
			c.vals = []any{typedFilterValue(strings.TrimSpace(bc.Value))}
		}
		if op.Values > 0 && (strings.TrimSpace(bc.Value) == "" || op.Values == 2 && strings.TrimSpace(bc.To) == "" || isListOp(op.Op) && len(c.vals) == 0) {
			return "", errors.New("enter a value for " + bc.Column)
		}
		sql := db.ConditionSQL(e, col, c.op, c.vals)
		if orJoined && len(conds) > 1 {
			sql = "(" + sql + ")"
		}
		parts = append(parts, sql)
	}
	join := " AND "
	if orJoined {
		join = " OR "
	}
	return strings.Join(parts, join), nil
}

// builderView shows the conditions under the filter bar, and applies
// them as the filter of the rows. Its controls are as compact as the
// toolbar's above it.
func (v *Viewer) builderView(c *ui.Context) {
	if v.builder.from != v.where {
		v.builder = v.newFilterBuilder() // the filter changed elsewhere
	}
	b := v.builder
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	columns := lists.Map(v.src.Cols, func(col db.ColumnInfo) string { return col.Name })
	ops := FilterOpLabels()
	where, err := b.where(v)
	apply := func() {
		v.built = builtFilter{where: where, conds: slices.Clone(b.conds), any: b.any}
		v.setFilter(func() {
			v.where, v.typedWhere, v.menuFilters = where, where, nil
			v.whereIn, v.count = where, -1
		})
	}
	// The connectors' column: as wide as + Condition below them, so the
	// conditions and the preview start in line.
	const connectorWidth = 96
	compact := *th
	compact.Spacing, compact.FontSize = 2.5, 12.5
	c.SetTheme(&compact)
	defer c.SetTheme(th)
	ui.Column(c).Padding(widgets.PadBarY, widgets.PadBarX).Gap(4).Background(th.Surface).BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
		remove := -1
		submitted := false
		for i := range b.conds {
			bc := &b.conds[i]
			if bc.Column == "" {
				// A filter typed: its SQL, which only its removal changes.
				ui.Row(c.Key(b.keys.Key("cond-", i))).Gap(6).AlignItems(ui.Center).Children(func() {
					builderConnector(c, b, i, pal, compact.Space(3.5)+1, connectorWidth)
					ui.Text(c, bc.sql).Font(widgets.MonoFont).FontSize(widgets.TextBody).SingleLine().Shrink(1).Grow(1).
						Padding(compact.Space(1.5), compact.Space(2.5)).Radius(compact.Radius).Border(1, th.Border).Selectable().
						Tooltip("Typed in the filter bar: as SQL, it is kept as typed")
					if widgets.IconButton(c, widgets.IconX, "Remove the condition").Clicked() {
						remove = i
					}
				})
				continue
			}
			op := FilterOps[slices.IndexFunc(FilterOps, func(o FilterOp) bool { return o.Label == bc.Op })]
			ui.Row(c.Key(b.keys.Key("cond-", i))).Gap(6).AlignItems(ui.Center).Children(func() {
				builderConnector(c, b, i, pal, compact.Space(3.5)+1, connectorWidth)
				ui.Select(c, &bc.Column, columns).Label("Column").Width(180)
				ui.Select(c, &bc.Op, ops).Label("Operator").Width(130)
				if op.Values > 0 {
					placeholder := "value"
					if isListOp(op.Op) {
						placeholder = "a, b, c"
					}
					submitted = ui.TextInput(c, &bc.Value).Placeholder(placeholder).Font(widgets.MonoFont).FontSize(widgets.TextBody).Grow(1).Label("Value").Submitted() || submitted
				}
				if op.Values == 2 {
					ui.Text(c, "and").TextColor(pal.Muted)
					submitted = ui.TextInput(c, &bc.To).Placeholder("value").Font(widgets.MonoFont).FontSize(widgets.TextBody).Grow(1).Label("Second value").Submitted() || submitted
				}
				if (len(b.conds) > 1 || bc.sql != "") && widgets.IconButton(c, widgets.IconX, "Remove the condition").Clicked() {
					remove = i
				}
			})
		}
		if remove >= 0 {
			widgets.DeleteRow(&b.conds, &b.keys, remove)
			if len(b.conds) == 0 {
				b.add(columns[0])
			}
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if widgets.ToolButton(c, widgets.IconPlus, "Condition", "Add a condition").Width(connectorWidth).Clicked() {
				column := columns[0]
				if last := b.conds[len(b.conds)-1].Column; last != "" {
					column = last
				}
				b.add(column)
			}
			if err != nil {
				ui.Text(c, widgets.Sentence(err.Error())).TextColor(pal.Muted).SingleLine().Shrink(1)
			} else {
				ui.Text(c, "WHERE "+where).Font(widgets.MonoFont).TextColor(pal.Muted).SingleLine().Shrink(1).Tooltip(where).Selectable()
			}
			ui.Spacer(c)
			if ui.Button(c, "Close").Tooltip("Close the conditions; the filter applied stays").Clicked() {
				v.builder = nil
			}
			if widgets.Clicked(ui.PrimaryButton(c, "Apply"), widgets.WhyNot(err)) || submitted && err == nil {
				apply()
			}
		})
	})
}

// builderConnector shows how the condition i joins those before it: "Where" for
// the first, the choice of "and" or "or" for the second, which joins them
// all, and that choice again after. Its words line up with the text of a
// select, inset by inset.
func builderConnector(c *ui.Context, b *filterBuilder, i int, pal *widgets.Palette, inset, width float32) {
	joins := []string{"and", "or"}
	ui.Row(c).Width(width).Shrink(0).Children(func() {
		switch i {
		case 0:
			ui.Text(c, "Where").TextColor(pal.Muted).Padding(0, inset)
		case 1:
			join := joins[b.any]
			if ui.Select(c, &join, joins).Label("Join the conditions with").Grow(1).Changed() {
				b.any = slices.Index(joins, join)
			}
		default:
			ui.Text(c, joins[b.any]).TextColor(pal.Muted).Padding(0, inset)
		}
	})
}
