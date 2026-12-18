package dataview

import (
	"errors"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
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
	join  *ui.Signal[string]
	conds []FilterCond
	rows  []*filterCondRow
	keys  widgets.RowKeys
	ver   *ui.Signal[uint64]
	// from is the filter of the rows it was filled from.
	from string
}

type filterCondRow struct {
	id    int
	col   *ui.Signal[string]
	op    *ui.Signal[string]
	value *ui.Signal[string]
	to    *ui.Signal[string]
	sql   string
	shown [4]string
}

func (r *filterCondRow) cond() FilterCond {
	return FilterCond{
		Column: r.col.Get(),
		Op:     r.op.Get(),
		Value:  r.value.Get(),
		To:     r.to.Get(),
		sql:    r.sql,
		shown:  r.shown,
	}
}

func (r *filterCondRow) peekCond() FilterCond {
	return FilterCond{
		Column: r.col.Peek(),
		Op:     r.op.Peek(),
		Value:  r.value.Peek(),
		To:     r.to.Peek(),
		sql:    r.sql,
		shown:  r.shown,
	}
}

func (b *filterBuilder) bump() {
	if b.ver != nil {
		b.ver.Set(b.ver.Peek() + 1)
	}
}

func (b *filterBuilder) syncConds(track bool) []FilterCond {
	out := make([]FilterCond, len(b.rows))
	for i, r := range b.rows {
		if track {
			out[i] = r.cond()
		} else {
			out[i] = r.peekCond()
		}
	}
	b.conds = out
	return out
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
	b := &filterBuilder{
		from: v.where,
		join: ui.NewSignal("and"),
		ver:  ui.NewSignal[uint64](0),
	}
	typed := strings.TrimSpace(v.typedWhere)
	switch {
	case typed == "":
	// Conditions joined with OR stay one when the menu's join them.
	case typed == v.built.where && (v.built.any == 0 || len(v.menuFilters) == 0):
		b.any = v.built.any
		if b.any == 1 {
			b.join.Set("or")
		}
		for _, bc := range v.built.conds {
			b.appendCond(bc)
		}
	default:
		b.appendCond(FilterCond{sql: typed})
	}
	for _, f := range v.menuFilters {
		op := slices.IndexFunc(FilterOps, func(o FilterOp) bool { return o.Op == f.cond.op })
		if op < 0 {
			b.appendCond(FilterCond{sql: f.sql})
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
		b.appendCond(bc)
	}
	if len(b.rows) == 0 && len(v.src.Cols) > 0 {
		b.add(v.src.Cols[0].Name)
	}
	b.syncConds(false)
	return b
}

func (b *filterBuilder) appendCond(bc FilterCond) {
	widgets.AppendRow(&b.conds, &b.keys, bc)
	id := b.keys.ID(len(b.conds) - 1)
	b.rows = append(b.rows, &filterCondRow{
		id:    id,
		col:   ui.NewSignal(bc.Column),
		op:    ui.NewSignal(bc.Op),
		value: ui.NewSignal(bc.Value),
		to:    ui.NewSignal(bc.To),
		sql:   bc.sql,
		shown: bc.shown,
	})
	b.bump()
}

func (b *filterBuilder) removeAt(i int) {
	widgets.DeleteRow(&b.conds, &b.keys, i)
	b.rows = slices.Delete(b.rows, i, i+1)
	b.bump()
}

func (b *filterBuilder) add(column string) {
	b.appendCond(FilterCond{Column: column, Op: FilterOps[0].Label})
}

// where writes the conditions as the filter of the rows.
func (b *filterBuilder) where(v *Viewer) (string, error) {
	return b.whereTracked(v, false)
}

func (b *filterBuilder) whereTracked(v *Viewer, track bool) (string, error) {
	d := v.dialect()
	conds := b.conds
	orJoined := b.any == 1
	if len(b.rows) > 0 {
		conds = b.syncConds(track)
	}
	if track && b.join != nil {
		orJoined = b.join.Get() == "or"
	}
	return CondsSQL(v.source.Conn.Config.Engine, orJoined, conds, func(column string) (string, bool) {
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
func (v *Viewer) builderView(b *filterBuilder) {
	c := ui.Current()
	columns := func() []string {
		v.ver.Get()
		return lists.Map(v.src.Cols, func(col db.ColumnInfo) string { return col.Name })
	}
	ops := FilterOpLabels()
	eval := func() (string, error) {
		b.ver.Get()
		return b.whereTracked(v, true)
	}
	apply := func() {
		where, err := b.where(v)
		if err != nil {
			return
		}
		v.built = builtFilter{where: where, conds: slices.Clone(b.conds), any: b.any}
		v.setFilter(func() {
			v.where, v.typedWhere, v.menuFilters = where, where, nil
			b.from = where
			v.whereIn.Set(where)
			v.count = -1
			v.bump()
		})
	}
	// The connectors' column: as wide as + Condition below them, so the
	// conditions and the preview start in line.
	const connectorWidth = 96
	ui.Themed(func() *ui.Theme {
		compact := *c.Theme()
		compact.Spacing, compact.FontSize = 2.5, widgets.FontIn(c.Theme(), widgets.TextSmall)
		return &compact
	}).Style(style.Background(style.Transparent), style.NoShrink(true)).Children(func() {
		ui.Column().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(widgets.Space(widgets.SpaceXS)), style.Background(style.Palette.Surface), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			inset := float32(2.5*3.5 + 1)
			ui.DynamicOn(b.ver.Get, func(uint64) {
				for i, row := range b.rows {
					i, row := i, row
					if row.col.Peek() == "" {
						// A filter typed: its SQL, which only its removal changes.
						ui.Row().Key(b.keys.Key("cond-", i)).Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
							builderConnector(b, i, inset, connectorWidth)
							ui.Text(row.sql).Style(
								style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), style.SingleLine(true), style.Shrink(1), style.Grow(1),
								style.Padding(2.5*1.5, 2.5*2.5),
								style.Radius(func() float32 { return c.Theme().Radius }),
								style.BorderWidth(1), style.BorderColor(style.Palette.Border),
							).Selectable().Tooltip("Typed in the filter bar: as SQL, it is kept as typed")
							widgets.IconButton(widgets.IconX, "Remove the condition").OnClick(func() {
								b.removeAt(i)
								if len(b.rows) == 0 && len(v.src.Cols) > 0 {
									b.add(v.src.Cols[0].Name)
								}
							})
						})
						continue
					}
					ui.Row().Key(b.keys.Key("cond-", i)).Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
						builderConnector(b, i, inset, connectorWidth)
						ui.Select(row.col, columns).Label("Column").Style(style.Width(180))
						ui.Select(row.op, ops).Label("Operator").Style(style.Width(130))
						opInfo := func() FilterOp {
							lbl := row.op.Get()
							if idx := slices.IndexFunc(FilterOps, func(o FilterOp) bool { return o.Label == lbl }); idx >= 0 {
								return FilterOps[idx]
							}
							return FilterOps[0]
						}
						ui.Show(func() bool { return opInfo().Values > 0 }, func() {
							ui.TextInput(row.value).Placeholder(func() string {
								if isListOp(opInfo().Op) {
									return "a, b, c"
								}
								return "value"
							}).OnSubmit(apply).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), style.Grow(1)).Label("Value")
						})
						ui.Show(func() bool { return opInfo().Values == 2 }, func() {
							ui.Text("and").Style(style.TextColor(widgets.MutedColor()))
							ui.TextInput(row.to).Placeholder("value").OnSubmit(apply).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), style.Grow(1)).Label("Second value")
						})
						if len(b.rows) > 1 || row.sql != "" {
							widgets.IconButton(widgets.IconX, "Remove the condition").OnClick(func() {
								b.removeAt(i)
								if len(b.rows) == 0 && len(v.src.Cols) > 0 {
									b.add(v.src.Cols[0].Name)
								}
							})
						}
					})
				}
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
				widgets.ToolButton(widgets.IconPlus, "Condition", "Add a condition").Style(style.Width(connectorWidth)).OnClick(func() {
					if len(v.src.Cols) == 0 {
						return
					}
					column := v.src.Cols[0].Name
					if len(b.rows) > 0 {
						if last := b.rows[len(b.rows)-1].col.Peek(); last != "" {
							column = last
						}
					}
					b.add(column)
				})
				ui.Text(func() string {
					where, err := eval()
					if err != nil {
						return widgets.Sentence(err.Error())
					}
					return "WHERE " + where
				}).Style(
					style.Font(func() string {
						if _, err := eval(); err != nil {
							return ""
						}
						return widgets.MonoFont()
					}),
					style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1),
				).Tooltip(func() string {
					where, err := eval()
					if err != nil {
						return ""
					}
					return where
				}).Selectable()
				ui.Spacer()
				ui.Button("Close").Tooltip("Close the conditions; the filter applied stays").OnClick(func() {
					v.builder.Set(nil)
				})
				widgets.OnClick(ui.PrimaryButton("Apply"), func() string {
					_, err := eval()
					return widgets.WhyNot(err)
				}, apply)
			})
		})
	})
}

// builderConnector shows how the condition i joins those before it: "Where" for
// the first, the choice of "and" or "or" for the second, which joins them
// all, and that choice again after. Its words line up with the text of a
// select, inset by inset.
func builderConnector(b *filterBuilder, i int, inset, width float32) {
	joins := []string{"and", "or"}
	ui.Row().Style(style.Width(width), style.NoShrink(true)).Children(func() {
		switch i {
		case 0:
			ui.Text("Where").Style(style.TextColor(widgets.MutedColor()), style.Padding(0, inset))
		case 1:
			ui.Select(b.join, joins).Label("Join the conditions with").Style(style.Grow(1)).OnChange(func() {
				b.any = slices.Index(joins, b.join.Peek())
			})
		default:
			ui.Text(b.join).Style(style.TextColor(widgets.MutedColor()), style.Padding(0, inset))
		}
	})
}
