package dataview

import (
	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// multiCell reports whether more than one cell is chosen.
func (g *Grid) multiCell(src *Source) bool {
	return g.selection.PeekLen() > 1 || len(g.selectedCols(src)) > 1
}

// selectRows chooses the whole rows of the rows chosen.
func (g *Grid) selectRows() {
	c := g.cells.Peek()
	g.selGen++
	g.cells.Set(ui.ColumnRange{Cursor: c.Cursor, Anchor: c.Cursor, All: true})
}

// selectColumns chooses every row, in the columns chosen.
func (g *Grid) selectColumns() {
	c := g.cells.Peek()
	if c.All {
		c.Anchor = c.Cursor
	}
	if g.table != nil && g.table.Valid() {
		g.table.SelectColumns(c.Anchor, c.Cursor)
		return
	}
	g.selGen++
	g.selection.Replace(g.Order...)
	g.cells.Set(ui.ColumnRange{Cursor: c.Cursor, Anchor: c.Anchor})
}

// selectAll chooses every row, in every column.
func (g *Grid) selectAll(order []int) {
	g.selGen++
	g.selection.Replace(order...)
	g.selectRows()
}

// selectWhere chooses the rows shown that keep, alone, and keeps the
// cursor on one of them.
func (g *Grid) selectWhere(order []int, keep func(row int) bool) {
	g.selGen++
	cur := g.selRowPeek()
	var picked []int
	first := -1
	for i, r := range order {
		if keep(r) {
			picked = append(picked, r)
			if first < 0 || i == cur {
				first = i
			}
		}
	}
	g.selection.Replace(picked...)
	if first >= 0 {
		g.selKey.Set(order[first])
	}
}

// selectMatching chooses the rows whose value in col is that of row's.
func (g *Grid) selectMatching(src *Source, order []int, row, col int) {
	v := g.plainValue(src, row, col)
	g.selectWhere(order, func(r int) bool {
		return sameValue(g.plainValue(src, r, col), v)
	})
	g.setCursorCol(col)
}

// selectChanged chooses the rows with pending changes.
func (g *Grid) selectChanged(src *Source, order []int) {
	g.selectWhere(order, func(r int) bool {
		return g.edits != nil && (r >= len(src.Rows) || g.edits.deleted[r] || len(g.edits.updates[r]) > 0)
	})
}

// invertSelection chooses the rows shown that were not chosen, alone.
func (g *Grid) invertSelection(order []int) {
	was := map[int]bool{}
	for _, r := range g.selection.PeekKeys() {
		was[r] = true
	}
	g.selectWhere(order, func(r int) bool { return !was[r] })
}

// collapse leaves the cursor's cell chosen, alone.
func (g *Grid) collapse(order []int) {
	g.selGen++
	if sel := g.selRowPeek(); sel >= 0 && sel < len(order) {
		g.selection.Replace(order[sel])
	} else {
		g.selection.Clear()
	}
	g.setCursorCol(g.selColPeek())
}

// selectMenu is the Select submenu of a cell.
func (g *Grid) selectMenu(m *ui.Menu, src *Source, row, col int) {
	order := g.ViewOrder(src)
	m.Submenu("Select", func(m *ui.Menu) {
		keymap.Item(m.Item("Select Row"), keymap.SelectRow).OnClick(func() {
			g.selectRows()
		})
		keymap.Item(m.Item("Select Column"), keymap.SelectColumn).OnClick(func() {
			g.selectColumns()
		})
		m.Item("Select All").Shortcut(ui.Cmd, ui.KeyA).OnClick(func() {
			g.selectAll(order)
		})
		m.Separator()
		if col != wholeRow {
			keymap.Item(m.Item("Select Matching Rows"), keymap.SelectMatching).OnClick(func() {
				g.selectMatching(src, order, row, col)
			})
		}
		widgets.MenuItem(keymap.Item(m.Item("Select Changed Rows"), keymap.SelectChanged), widgets.When(g.edits == nil || g.edits.count() == 0, "No pending edits")).OnClick(func() {
			g.selectChanged(src, order)
		})
		keymap.Item(m.Item("Invert Selection"), keymap.InvertSelection).OnClick(func() {
			g.invertSelection(order)
		})
	})
}

// attachSelectKeys attaches the selection shortcuts on the grid's rows element.
func (g *Grid) attachSelectKeys(src *Source, rows ui.Element) {
	keymap.OnElement(rows, keymap.SelectRow, g.selectRows)
	keymap.OnElement(rows, keymap.SelectColumn, g.selectColumns)
	keymap.OnElement(rows, keymap.ExtendToFirstRow, func() {
		if len(g.ViewOrder(src)) > 0 && g.table != nil && g.table.Valid() {
			g.table.Rows.ExtendTo(0)
		}
	})
	keymap.OnElement(rows, keymap.ExtendToLastRow, func() {
		if order := g.ViewOrder(src); len(order) > 0 && g.table != nil && g.table.Valid() {
			g.table.Rows.ExtendTo(len(order) - 1)
		}
	})
	keymap.OnElement(rows, keymap.SelectMatching, func() {
		order := g.ViewOrder(src)
		sel := g.selRowPeek()
		col := g.selColPeek()
		if sel >= 0 && sel < len(order) && col < len(src.Cols) {
			g.selectMatching(src, order, order[sel], col)
		}
	})
	keymap.OnElement(rows, keymap.SelectChanged, func() {
		g.selectChanged(src, g.ViewOrder(src))
	})
	keymap.OnElement(rows, keymap.InvertSelection, func() {
		g.invertSelection(g.ViewOrder(src))
	})
}
