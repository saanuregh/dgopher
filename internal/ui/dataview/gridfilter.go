package dataview

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/params"
	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// rowCond is a filter of a column: op is "=", "<>", ">", "<", "null",
// "notnull", "contains", "in" or "notin", which the grid also matches rows with
// itself, or ">=", "<=", "notcontains", "prefix", "suffix" or "between",
// which the filter builder writes as SQL.
type rowCond struct {
	col  int
	op   string
	vals []any
}

// matches reports whether a row passes the condition, as the database
// would: NULL passes none but "null".
func (c rowCond) matches(row []any) bool {
	v := row[c.col]
	switch c.op {
	case "null":
		return v == nil
	case "notnull":
		return v != nil
	case "in":
		if v == nil {
			return slices.Contains(c.vals, nil)
		}
	case "notin":
		if v == nil {
			return !slices.Contains(c.vals, nil)
		}
		return !slices.ContainsFunc(c.vals, func(x any) bool { return x != nil && compareValues(v, x) == 0 })
	}
	if v == nil {
		return false
	}
	switch c.op {
	case "=":
		return compareValues(v, c.vals[0]) == 0
	case "<>":
		return compareValues(v, c.vals[0]) != 0
	case ">":
		return compareValues(v, c.vals[0]) > 0
	case "<":
		return compareValues(v, c.vals[0]) < 0
	case "contains":
		return strings.Contains(strings.ToLower(db.Display(v)), strings.ToLower(db.Display(c.vals[0])))
	case "in":
		for _, x := range c.vals {
			if x != nil && compareValues(v, x) == 0 {
				return true
			}
		}
	}
	return false
}

// addCond filters the grid's rows on a column, besides the filters it has.
func (g *Grid) addCond(c rowCond) {
	g.conds = append(g.conds, c)
	g.invalidateOrder()
	g.bumpRows()
	g.bumpFilter()
}

// clearConds drops the filters of a column, or all of them for -1.
func (g *Grid) clearConds(col int) {
	g.conds = slices.DeleteFunc(g.conds, func(c rowCond) bool { return col < 0 || c.col == col })
	g.invalidateOrder()
	g.bumpRows()
	g.bumpFilter()
}

func condsEqual(a, b []rowCond) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].col != b[i].col || a[i].op != b[i].op || len(a[i].vals) != len(b[i].vals) {
			return false
		}
		for j := range a[i].vals {
			if compareValues(a[i].vals[j], b[i].vals[j]) != 0 {
				return false
			}
		}
	}
	return true
}

func cloneConds(conds []rowCond) []rowCond {
	if len(conds) == 0 {
		return nil
	}
	out := make([]rowCond, len(conds))
	for i, c := range conds {
		out[i] = rowCond{col: c.col, op: c.op, vals: slices.Clone(c.vals)}
	}
	return out
}

func (g *Grid) passes(row []any) bool {
	return !slices.ContainsFunc(g.conds, func(c rowCond) bool { return !c.matches(row) })
}

// condSQL writes a filter of a column as SQL of an engine.
func condSQL(d db.Dialect, e db.Engine, column string, c rowCond) string {
	return db.ConditionSQL(e, d.Quote(column), c.op, c.vals)
}

// filterMenu is the Filter submenu of a cell: its value, or the values
// of the rows chosen, against the column.
func (g *Grid) filterMenu(m *ui.Menu, a Host, src *Source, row, col int, apply func(rowCond), clear func(col int)) {
	v := g.plainValue(src, row, col)
	name := src.Cols[col].Name
	masked := g.isMasked(col)
	m.Submenu("Filter", func(m *ui.Menu) {
		if v == nil || masked {
			nullItem := m.Item(name + " IS NULL")
			if v == nil {
				keymap.Item(nullItem, keymap.FilterEquals)
			}
			nullItem.OnClick(func() {
				apply(rowCond{col: col, op: "null"})
			})
		}
		if v != nil && !masked {
			shown := cellText(db.Display(v), 40)
			for _, op := range []string{"=", "<>", ">", "<"} {
				op := op
				item := m.Item(fmt.Sprintf("%s %s %s", name, op, shown))
				switch op {
				case "=":
					keymap.Item(item, keymap.FilterEquals)
				case "<>":
					keymap.Item(item, keymap.FilterNotEquals)
				}
				item.OnClick(func() {
					apply(rowCond{col: col, op: op, vals: []any{v}})
				})
			}
			m.Item(fmt.Sprintf("%s contains %s", name, shown)).OnClick(func() {
				apply(rowCond{col: col, op: "contains", vals: []any{v}})
			})
		}
		notNull := m.Item(name + " IS NOT NULL")
		if v == nil {
			keymap.Item(notNull, keymap.FilterNotEquals)
		}
		notNull.OnClick(func() {
			apply(rowCond{col: col, op: "notnull"})
		})
		ops := []string{"=", "<>", ">", "<", "contains"}
		m.Submenu("By Entered Value", func(m *ui.Menu) {
			for _, op := range ops {
				op := op
				m.Item(fmt.Sprintf("%s %s …", name, op)).OnClick(func() {
					a.Dialogs().filterPrompt.set(&filterPrompt{
						open:  ui.NewSignal(true),
						label: name + " " + op,
						value: ui.NewSignal(""),
						apply: func(s string) {
							apply(rowCond{col: col, op: op, vals: []any{typedFilterValue(s)}})
						},
					})
				})
			}
		})
		// The clipboard is read once an item is chosen: reading it as the
		// menu builds can block on the program that owns it (Wayland).
		m.Submenu("By Clipboard Value", func(m *ui.Menu) {
			for _, op := range ops {
				op := op
				m.Item(fmt.Sprintf("%s %s clipboard value", name, op)).OnClick(func() {
					if clip := a.ReadClipboard(); clip != "" {
						apply(rowCond{col: col, op: op, vals: []any{typedFilterValue(clip)}})
					}
				})
			}
		})
		widgets.MenuItem(
			keymap.Item(m.Item("Distinct Values…"), keymap.DistinctValues),
			widgets.When(masked, "Show the column's values to view distinct values"),
		).OnClick(func() {
			openDistinct(a, g, src, col, apply)
		})
		if !masked {
			if rows := g.selectedRows(src); len(rows) > 1 {
				vals := g.chosenValues(src, rows, col)
				if len(vals) > 0 {
					m.Item(fmt.Sprintf("%s IN (%s chosen)", name, widgets.Count(len(vals), "value"))).OnClick(func() {
						apply(rowCond{col: col, op: "in", vals: vals})
					})
					m.Item(fmt.Sprintf("%s NOT IN (%s chosen)", name, widgets.Count(len(vals), "value"))).OnClick(func() {
						apply(rowCond{col: col, op: "notin", vals: vals})
					})
				}
			}
		}
		m.Separator()
		m.Item("Remove the Filters of " + name).OnClick(func() {
			clear(col)
		})
		m.Item("Clear All Filters").OnClick(func() {
			clear(-1)
		})
	})
}

// orderMenu is the Order submenu of a column.
func (g *Grid) orderMenu(m *ui.Menu, col int) {
	id := colID(col)
	cur := g.sortSig.Peek()
	m.Submenu("Order", func(m *ui.Menu) {
		m.Item("Ascending").OnClick(func() {
			g.sortSig.Set([]ui.SortOrder{{Column: id}})
		})
		m.Item("Descending").OnClick(func() {
			g.sortSig.Set([]ui.SortOrder{{Column: id, Descending: true}})
		})
		if len(cur) > 0 && cur[0].Column != id {
			m.Item("Then by This, Ascending").OnClick(func() {
				g.sortSig.Set(append(withoutSort(g.sortSig.Peek(), id), ui.SortOrder{Column: id}))
			})
			m.Item("Then by This, Descending").OnClick(func() {
				g.sortSig.Set(append(withoutSort(g.sortSig.Peek(), id), ui.SortOrder{Column: id, Descending: true}))
			})
		}
		widgets.MenuItem(m.Item("No Order"), widgets.When(len(cur) == 0, "Rows are not sorted")).OnClick(func() {
			g.sortSig.Set(nil)
		})
	})
}

// withoutSort is a new order of order's columns but id: the grid's order
// changes to a new slice, as the table's SortBy does.
func withoutSort(order []ui.SortOrder, id string) []ui.SortOrder {
	return slices.DeleteFunc(slices.Clone(order), func(o ui.SortOrder) bool { return o.Column == id })
}

// sortKeys is the columns of an order that the rows have, the first first.
func sortKeys(order []ui.SortOrder, ncols int) []ui.SortOrder {
	var out []ui.SortOrder
	for _, k := range order {
		if col, err := strconv.Atoi(k.Column); err == nil && col >= 0 && col < ncols {
			out = append(out, k)
		}
	}
	return out
}

func sortKeysEqual(order []ui.SortOrder, ncols int, cached []ui.SortOrder) bool {
	j := 0
	for _, k := range order {
		if col, err := strconv.Atoi(k.Column); err == nil && col >= 0 && col < ncols {
			if j >= len(cached) || cached[j] != k {
				return false
			}
			j++
		}
	}
	return j == len(cached)
}

// typedFilterValue is a value typed for a filter: a number when it reads
// as one, else text.
func typedFilterValue(s string) any {
	if n, ok := params.NumberOf(s); ok {
		return n
	}
	return s
}

// filterHistoryFile keeps each table's recent filters, in the project's
// own folder.
const filterHistoryFile = "filters.json"

func filterHistory(p *project.Project, key string) []string {
	var all map[string][]string
	if p.Local == nil || p.Local.LoadJSON(filterHistoryFile, &all) != nil {
		return nil
	}
	return all[key]
}

// rememberFilter puts a filter first in a table's recent filters.
func rememberFilter(p *project.Project, key, filter string) {
	filter = strings.TrimSpace(filter)
	if p.Local == nil || filter == "" {
		return
	}
	all := map[string][]string{}
	p.Local.LoadJSON(filterHistoryFile, &all)
	h := slices.DeleteFunc(all[key], func(f string) bool { return f == filter })
	h = append([]string{filter}, h...)
	all[key] = h[:min(len(h), 20)]
	p.Local.SaveJSON(filterHistoryFile, all)
}

// filterPrompt asks the value of a filter.
type filterPrompt struct {
	open  *ui.Signal[bool]
	label string
	value *ui.Signal[string]
	apply func(string)
}

func filterPromptView(a Host, f *filterPrompt) {
	submit := func() {
		f.open.Set(false)
		f.apply(f.value.Peek())
	}
	widgets.Modal(f.open, widgets.DialogSmall, func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Filter: " + f.label)
			ui.TextInput(f.value).OnSubmit(submit).AutoFocus().Style(style.Font(widgets.MonoFont)).Label("Value")
			ui.Text("A number when it reads as one, else text.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			widgets.DialogFooter(f.open, "Filter", submit)
		})
	})
}

// filterFuncs are how the grid filters: on the server for a table, else
// on the rows read.
func (g *Grid) filterFuncs() (func(rowCond), func(int)) {
	if g.filterSQL != nil {
		return g.filterSQL, g.clearSQL
	}
	return g.addCond, g.clearConds
}

// chosenValues are the values of rows in col, each once in the order of
// the rows, NULL too: a value is the same as another of its type and text.
func (g *Grid) chosenValues(src *Source, rows []int, col int) []any {
	seen := map[string]bool{}
	var vals []any
	for _, r := range rows {
		x, _ := g.value(src, r, col)
		if x == unset || x == db.Default {
			continue
		}
		if k := fmt.Sprintf("%T\x00%s", x, db.Display(x)); !seen[k] {
			seen[k] = true
			vals = append(vals, x)
		}
	}
	return vals
}

// filterOn is the filter on a column, as its header's mark says it: the
// conditions on the rows read, and the one the server ran; "" for none.
func (g *Grid) filterOn(src *Source, col int) string {
	var parts []string
	name := src.Cols[col].Name
	masked := g.isMasked(col)
	for _, c := range g.conds {
		if c.col != col {
			continue
		}
		vals := c.vals
		if masked && len(vals) > 0 {
			vals = make([]any, len(c.vals))
			for i, v := range c.vals {
				if v != nil {
					vals[i] = MaskedText
				}
			}
		}
		if c.op == "contains" {
			// An engine's rules write LIKE, and the rows read need not
			// come from an engine: written as the Filter menu says it.
			parts = append(parts, name+" contains "+db.Literal("", vals[0]))
		} else {
			parts = append(parts, db.ConditionSQL("", name, c.op, vals))
		}
	}
	if g.sqlFilter != nil {
		if f := g.sqlFilter(col); f != "" {
			if masked {
				parts = append(parts, name+" ("+MaskedText+")")
			} else {
				parts = append(parts, f)
			}
		}
	}
	return strings.Join(parts, " AND ")
}

// filterMark marks the header of a column the filter is on, which rows
// are missing because of: the filter itself shows far from the column,
// in the box over the grid.
func (g *Grid) filterMark(src *Source, col int) {
	ui.Show(func() bool {
		g.filterVer.Get()
		return g.filterOn(src, col) != ""
	}, func() {
		ui.Icon(widgets.IconFilter).Style(style.FontSize(widgets.IconSmall), style.TextColor(style.Palette.Accent), style.Margin(0, 0, 0, 4)).
			Label(src.Cols[col].Name + " is filtered").
			Tooltip(func() string {
				g.filterVer.Get()
				g.editVer.Get()
				return "Filtered: " + widgets.OneLine(g.filterOn(src, col), 200) + "\nRight-click the header to clear it."
			})
	})
}

// emptyView says that there are no rows, under the header, where a blank
// grid would read as rows not read yet; with a filter on, that it is the
// filter, and the button that clears it: the one that hides rows here
// first, as the nearer cause.
func (g *Grid) emptyView(a Host) {
	c := ui.Current()
	top := func() float32 {
		g.editVer.Get()
		a.TrackSettings()
		return widgets.RowHeight(widgets.ScaleDIP(c.Theme(), a.Settings().GridFontSize())) + 28
	}
	ui.Column().Key("no-rows").Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Top(top), style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
		ui.Dynamic(func() {
			g.filterVer.Get()
			here := g.Filter.Get() != "" || len(g.conds) > 0
			onServer := g.sqlFilter != nil && g.sqlFilter(-1) != ""
			if !here && !onServer {
				ui.Text("No rows").Style(style.TextColor(widgets.MutedColor()))
				return
			}
			ui.Text("No rows match the filter").Style(style.TextColor(widgets.MutedColor()))
			ui.Button("Clear Filter").OnClick(func() {
				if here {
					g.Filter.Set("")
					g.clearConds(-1)
				} else if g.clearSQL != nil {
					g.clearSQL(-1)
				}
			})
		})
	})
}
