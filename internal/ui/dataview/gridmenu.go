package dataview

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/export"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// duplicateRow adds a new row with the values of a row, its key columns
// left to their defaults so that the copy does not collide.
func (g *Grid) duplicateRow(src *Source, row int, keys map[int]bool) {
	g.checkpoint()
	copyRow := make([]any, len(src.Cols))
	for col := range src.Cols {
		v, _ := g.value(src, row, col)
		if keys[col] {
			v = unset
		}
		copyRow[col] = v
	}
	g.edits.inserted = append(g.edits.inserted, copyRow)
	g.invalidateOrder()
	g.ViewOrder(src)
	g.selKey.Set(len(src.Rows) + len(g.edits.inserted) - 1)
	g.selection.Clear()
	g.bumpRows()
	g.bumpEdit()
	g.ScrollToEnd()
}

func (g *Grid) setCellDefault(src *Source, row, col int) {
	if row >= len(src.Rows) {
		g.edits.inserted[row-len(src.Rows)][col] = unset
		g.bumpEdit()
		return
	}
	g.setValue(src, row, col, db.Default)
}

// defaultAllowed says whether a cell of row can be set to DEFAULT: added
// rows always, read rows only where the database allows it in an UPDATE.
func (g *Grid) defaultAllowed(src *Source, row int) bool {
	return row >= len(src.Rows) || !g.noDefaultUpdate
}

// revertCell forgets the change of a cell.
func (g *Grid) revertCell(src *Source, row, col int) {
	g.checkpoint()
	g.forgetCell(src, row, col)
}

func (g *Grid) forgetCell(src *Source, row, col int) {
	if row >= len(src.Rows) {
		g.edits.inserted[row-len(src.Rows)][col] = unset
	} else {
		delete(g.edits.updates[row], col)
	}
	g.bumpEdit()
}

func (g *Grid) forgetRow(src *Source, row int) {
	if row >= len(src.Rows) {
		i := row - len(src.Rows)
		g.edits.inserted = append(g.edits.inserted[:i], g.edits.inserted[i+1:]...)
	} else {
		delete(g.edits.updates, row)
		delete(g.edits.deleted, row)
	}
	g.invalidateOrder()
	g.bumpRows()
	g.bumpEdit()
}

// editableSelection calls fn on every chosen cell that can be edited,
// skipping read-only columns and rows marked deleted, as paste does.
func (g *Grid) editableSelection(src *Source, fn func(row, col int)) {
	cols := g.selectedCols(src)
	for _, row := range g.selectedRows(src) {
		if row < len(src.Rows) && g.edits.deleted[row] {
			continue
		}
		for _, col := range cols {
			if g.readOnlyCols[col] == "" {
				fn(row, col)
			}
		}
	}
}

// setSelectedNull sets every editable chosen cell to NULL, as one undo step.
func (g *Grid) setSelectedNull(src *Source) {
	g.checkpoint()
	g.editableSelection(src, func(row, col int) { g.setValue(src, row, col, nil) })
}

// setSelectedDefault sets every chosen cell that allows it to its default,
// as one undo step.
func (g *Grid) setSelectedDefault(src *Source) {
	g.checkpoint()
	g.editableSelection(src, func(row, col int) {
		if g.defaultAllowed(src, row) {
			g.setCellDefault(src, row, col)
		}
	})
}

// revertSelectedCells forgets the changes of every chosen cell, as one
// undo step.
func (g *Grid) revertSelectedCells(src *Source) {
	g.checkpoint()
	g.editableSelection(src, func(row, col int) { g.forgetCell(src, row, col) })
}

// revertSelectedRows forgets the changes of every chosen row, as one undo
// step.
func (g *Grid) revertSelectedRows(src *Source) {
	g.checkpoint()
	rows := g.selectedRows(src)
	// From the last: an added row taken out moves those after it.
	slices.SortFunc(rows, func(x, y int) int { return y - x })
	for _, row := range rows {
		g.forgetRow(src, row)
	}
}

// editMenu is the Edit submenu of a cell of an editable grid. Its value
// actions act on the whole selection, which always holds the clicked cell.
func (g *Grid) editMenu(m *ui.Menu, a Host, src *Source, row, col int) {
	m.Submenu("Edit", func(m *ui.Menu) {
		if col != wholeRow {
			widgets.MenuItem(
				m.Item("Edit Cell").Shortcut(0, ui.KeyF2),
				widgets.When(g.isMasked(col), "Show the column's values to edit it"),
			).OnClick(func() {
				g.startEdit(a, src, row, col)
			})
		}
		m.Separator()
		keymap.Item(m.Item("Add Row"), keymap.AddRow).OnClick(func() {
			g.addRow(src)
		})
		keymap.Item(m.Item("Duplicate Row"), keymap.DuplicateRow).OnClick(func() {
			g.duplicateRow(src, row, g.keyCols)
		})
		m.Item("Delete Row").Shortcut(0, ui.KeyDelete).OnClick(func() {
			g.deleteSelected(src)
		})
		m.Separator()
		rows := g.selectedRows(src)
		cells := len(rows) * len(g.selectedCols(src))
		cellLabel := func(single, format string) string {
			if cells <= 1 {
				return single
			}
			return fmt.Sprintf(format, cells)
		}
		m.Item(cellLabel("Set to NULL", "Set %d Cells to NULL")).OnClick(func() {
			g.setSelectedNull(src)
		})
		defaultOK := slices.ContainsFunc(rows, func(r int) bool { return g.defaultAllowed(src, r) })
		// ⌘⌫ deletes rows here, as on a Mac keyboard without Delete: DEFAULT
		// has no key of its own.
		widgets.MenuItem(m.Item(cellLabel("Set to DEFAULT", "Set %d Cells to DEFAULT")), widgets.When(!defaultOK, "This database only allows DEFAULT on new rows")).OnClick(func() {
			g.setSelectedDefault(src)
		})
		m.Separator()
		m.Item(cellLabel("Revert Cell", "Revert %d Cells")).OnClick(func() {
			g.revertSelectedCells(src)
		})
		rowLabel := "Revert Row"
		if len(rows) > 1 {
			rowLabel = fmt.Sprintf("Revert %d Rows", len(rows))
		}
		m.Item(rowLabel).OnClick(func() {
			g.revertSelectedRows(src)
		})
	})
}

// headerMenu is the context menu of a column's header.
func (g *Grid) headerMenu(m *ui.Menu, a Host, src *Source, col int) {
	name := src.Cols[col].Name
	m.Item("Show Card").OnClick(func() {
		g.showHeaderCard(col)
	})
	m.Separator()
	keymap.Item(m.Item("Select Column"), keymap.SelectColumn).OnClick(func() {
		if g.table != nil && g.table.Valid() {
			g.table.SelectColumns(colID(col), colID(col))
		}
	})
	m.Item("Copy Column Name").OnClick(func() {
		a.WriteClipboard(name)
	})
	m.Item("Copy All Column Names").OnClick(func() {
		var names []string
		for i, c := range src.Cols {
			if !g.hidden[i] {
				names = append(names, c.Name)
			}
		}
		a.WriteClipboard(strings.Join(names, ", "))
	})
	m.Separator()
	g.orderMenu(m, col)
	m.Separator()
	pin := "Pin Column"
	if g.pinned[col] {
		pin = "Unpin Column"
	}
	m.Item(pin).OnClick(func() {
		g.togglePin(src, col)
	})
	m.Item("Fit Width to Values").OnClick(func() {
		g.setWidth(col, g.fitWidth(a, src, col))
	})
	m.Item("Fit All Columns to Screen").OnClick(func() {
		g.fitToScreen(src)
	})
	m.Separator()
	m.Item("Hide Column").OnClick(func() {
		g.hide(src, col)
	})
	if g.valuesMenu != nil {
		g.valuesMenu(m, col)
	}
	m.Item("Hide Columns with No Data").OnClick(func() {
		for i := range src.Cols {
			if g.columnEmpty(src, i) {
				g.hide(src, i)
			}
		}
	})
	g.showAllMenu(m, src)
}

// togglePin pins or unpins col and normalizes the frozen column prefix.
func (g *Grid) togglePin(src *Source, col int) {
	if g.pinned == nil {
		g.pinned = map[int]bool{}
	}
	g.pinned[col] = !g.pinned[col]
	g.normalizeLayoutOrder(len(src.Cols))
	g.bumpSchema()
}

// showAllMenu offers to show the hidden columns again.
func (g *Grid) showAllMenu(m *ui.Menu, src *Source) {
	n := 0
	for _, h := range g.hidden {
		if h {
			n++
		}
	}
	widgets.MenuItem(m.Item(fmt.Sprintf("Show All Columns (%d hidden)", n)), widgets.When(n == 0, "No columns are hidden")).OnClick(func() {
		clear(g.hidden)
		g.normalizeLayoutOrder(len(src.Cols))
		g.bumpSchema()
	})
}

func (g *Grid) hide(src *Source, col int) {
	if g.hidden == nil {
		g.hidden = map[int]bool{}
	}
	g.hidden[col] = true
	if g.selColPeek() == col {
		next := -1
		for i := range src.Cols {
			if !g.hidden[i] {
				next = i
				break
			}
		}
		g.setCursorCol(next)
	}
	g.bumpSchema()
}

// columnEmpty reports whether a column is NULL in every row read.
func (g *Grid) columnEmpty(src *Source, col int) bool {
	for _, r := range src.Rows {
		if r[col] != nil {
			return false
		}
	}
	return len(src.Rows) > 0
}

// fitWidth is the width that shows a column's values read, up to a limit.
func (g *Grid) fitWidth(a Host, src *Source, col int) float32 {
	n := len([]rune(src.Cols[col].Name)) + 2
	for r := 0; r < len(src.Rows) && r < 2000; r++ {
		n = max(n, len([]rune(cellText(a.Settings().ViewFormat.Format(src.Rows[r][col]), 200))))
	}
	return float32(min(max(n*7+28, 60), 900))
}

func (g *Grid) setWidth(col int, w float32) {
	lay := g.colLayout.Peek()
	widths := maps.Clone(lay.Widths)
	if widths == nil {
		widths = map[string]float32{}
	}
	widths[colID(col)] = w
	lay.Widths = widths
	g.colLayout.Set(lay)
}

// fitToScreen shares the table's width among its visible columns, as
// they ask for room.
func (g *Grid) fitToScreen(src *Source) {
	widths := g.columnWidths(src)
	var want float32
	var cols []int
	for i := range src.Cols {
		if !g.hidden[i] {
			cols = append(cols, i)
			want += widths[i]
		}
	}
	room := g.viewW - 60 // the row numbers
	if room <= 0 || want <= 0 {
		return
	}
	lay := g.colLayout.Peek()
	next := maps.Clone(lay.Widths)
	if next == nil {
		next = map[string]float32{}
	}
	for _, i := range cols {
		next[colID(i)] = max(40, widths[i]*room/want)
	}
	lay.Widths = next
	g.colLayout.Set(lay)
}

func (g *Grid) cellMenu(m *ui.Menu, a Host, src *Source, row, col int) {
	if col != wholeRow && g.hasCard(src, row, col) {
		m.Item("Show Card").OnClick(func() {
			g.showCellCard(row, col)
		})
		m.Separator()
	}
	keymap.Item(m.Item("Copy"), keymap.Copy).OnClick(func() {
		g.copyToClipboard(a, src, export.TSV, false)
	})
	m.Item("Copy with Header").OnClick(func() {
		a.WriteClipboard(g.copySelection(src, export.TSV, true))
	})
	keymap.Item(m.Item("Advanced Copy…"), keymap.AdvancedCopy).OnClick(func() {
		openAdvancedCopy(a, g, src)
	})
	editWhy := cmp.Or(g.readOnly, widgets.When(g.edits == nil, "This result cannot be edited"))
	if col != wholeRow {
		keymap.Item(m.Item("Edit Value…"), keymap.EditValue).OnClick(func() {
			openValueEditor(a, g, src, row, col)
		})
	}
	widgets.MenuItem(keymap.Item(m.Item("Paste"), keymap.Paste), editWhy).OnClick(func() {
		pasteInto(a, g, src, a.ReadClipboard(), pasteOptions{NullText: "NULL"})
	})
	widgets.MenuItem(keymap.Item(m.Item("Advanced Paste…"), keymap.AdvancedPaste), editWhy).OnClick(func() {
		openAdvancedPaste(a, g, src)
	})
	m.Submenu("Copy as", func(m *ui.Menu) {
		for _, f := range []export.Format{export.CSV, export.TSV, export.JSON, export.SQL, export.Markdown} {
			f := f
			m.Item(f.Label()).OnClick(func() {
				a.WriteClipboard(g.copyText(a, src, string(f)))
			})
		}
		m.Item("Plain Text Table").OnClick(func() {
			a.WriteClipboard(g.copyText(a, src, "text"))
		})
		widgets.MenuItem(m.Item("SQL IN List"), widgets.When(len(g.selectedCols(src)) != 1, "Select cells in a single column")).OnClick(func() {
			inList, _ := g.copyInList(src)
			a.WriteClipboard(inList)
		})
		m.Item("Values List").OnClick(func() {
			a.WriteClipboard(g.copyValuesList(src))
		})
	})
	g.selectMenu(m, src, row, col)
	m.Submenu("Panels", func(m *ui.Menu) {
		for i, name := range panelNames {
			i := i
			m.Item(name).Checked(g.ShowValue.Peek() && g.panel.Peek() == i).OnClick(func() {
				g.ShowValue.Set(true)
				g.panel.Set(i)
			})
		}
		m.Separator()
		keymap.Item(m.Item("Show Panels").Checked(g.ShowValue.Peek()), keymap.ValuePanel).OnClick(func() {
			g.ShowValue.Set(!g.ShowValue.Peek())
		})
	})
	formatMenu(a, m, g.bumpEdit)
	g.colorMenu(m, src, row, col)
	m.Item("Open in Spreadsheet App").OnClick(func() {
		g.openWith(a, src)
	})
	if col != wholeRow {
		apply, clearF := g.filterFuncs()
		m.Separator()
		g.filterMenu(m, a, src, row, col, apply, clearF)
		g.orderMenu(m, col)
		if g.menu != nil {
			g.menu(m, row, col)
		}
	}
	if g.edits != nil && g.readOnly == "" {
		m.Separator()
		g.editMenu(m, a, src, row, col)
	}
}
