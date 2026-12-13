package dataview

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/export"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// clone copies pending edits, for undo.
func (p *pendingEdits) clone() *pendingEdits {
	c := newPendingEdits()
	for r, cols := range p.updates {
		c.updates[r] = maps.Clone(cols)
	}
	maps.Copy(c.deleted, p.deleted)
	for _, row := range p.inserted {
		c.inserted = append(c.inserted, slices.Clone(row))
	}
	return c
}

// checkpoint keeps the pending edits as they are, for undo, before a
// change; a change drops what could be redone.
func (g *Grid) checkpoint() {
	if g.edits == nil {
		return
	}
	g.undoStack = append(g.undoStack, g.edits.clone())
	if len(g.undoStack) > 200 {
		g.undoStack = g.undoStack[1:]
	}
	g.redoStack = nil
}

func (g *Grid) undo() { g.swapHistory(&g.undoStack, &g.redoStack) }

func (g *Grid) redo() { g.swapHistory(&g.redoStack, &g.undoStack) }

// swapHistory takes the edits back to the last of from, keeping the
// current ones on to.
func (g *Grid) swapHistory(from, to *[]*pendingEdits) {
	if g.edits == nil || len(*from) == 0 {
		return
	}
	*to = append(*to, g.edits.clone())
	*g.edits = *(*from)[len(*from)-1]
	*from = (*from)[:len(*from)-1]
	g.editing = nil
	g.invalidateOrder()
}

// copyFromNeighbour sets the chosen cell to the value of the row above
// (-1) or below (1), in the order shown. A default, an added row's or a
// pending DEFAULT, is no value: an added row takes its own default, a
// read row stays as it is.
func (g *Grid) copyFromNeighbour(src *Source, step int) {
	order := g.ViewOrder(src)
	from := g.SelRow + step
	if g.SelRow < 0 || g.SelRow >= len(order) || from < 0 || from >= len(order) {
		return
	}
	row := order[g.SelRow]
	v, _ := g.value(src, order[from], g.selCol)
	if v == unset || v == db.Default {
		if row < len(src.Rows) {
			return
		}
		v = unset
	}
	g.checkpoint()
	g.setValue(src, row, g.selCol, v)
}

// viewKeys handles the grid's presentation, navigation, clipboard and edit
// shortcuts for a frame.
func (g *Grid) viewKeys(c *ui.Context, a Host, src *Source, order []int, table ui.Element) {
	// Tab shows the chosen row as a record, ⌘` switches presentations.
	if g.mode == viewGrid && g.List.Shortcut(c, 0, ui.KeyTab) {
		g.mode, g.keysBack = viewRecord, true
	}
	if g.keys && keymap.Pressed(c, keymap.NextPresentation) {
		g.mode, g.keysBack = (g.mode+1)%3, true
	}
	g.moveKeys(c, a, src, order)
	escaped := g.selectKeys(c, src, order)
	if keymap.ListPressed(c, &g.List, keymap.ValuePanel) || keymap.ListPressed(c, &g.recList, keymap.ValuePanel) {
		g.ShowValue = !g.ShowValue
	}
	if keymap.ListPressed(c, &g.List, keymap.Copy) {
		a.WriteClipboard(g.copySelection(src, export.TSV, false))
	}
	if keymap.ListPressed(c, &g.List, keymap.AdvancedCopy) {
		openAdvancedCopy(a, g, src)
	}
	if keymap.ListPressed(c, &g.List, keymap.Paste) {
		pasteInto(a, g, src, c.ReadClipboard(), pasteOptions{NullText: "NULL"})
	}
	if keymap.ListPressed(c, &g.List, keymap.AdvancedPaste) {
		openAdvancedPaste(a, g, src)
	}
	if g.edits != nil && g.readOnly == "" {
		g.editKeys(c, src, order, escaped)
		if g.List.Shortcut(c, 0, ui.KeyF2) || table.Submitted() {
			if g.SelRow >= 0 && g.SelRow < len(order) {
				g.startEdit(src, order[g.SelRow], g.selCol)
			}
		}
	}
}

// editKeys are DBeaver's keys of an editable grid.
func (g *Grid) editKeys(c *ui.Context, src *Source, order []int, escaped bool) {
	pressed := func(id string) bool { return keymap.ListPressed(c, &g.List, id) }
	row := -1
	if g.SelRow >= 0 && g.SelRow < len(order) {
		row = order[g.SelRow]
	}
	switch {
	case pressed(keymap.Undo):
		g.undo()
	case pressed(keymap.Redo):
		g.redo()
	case pressed(keymap.AddRow):
		g.addRow(src)
	case row >= 0 && pressed(keymap.DuplicateRow):
		g.duplicateRow(src, row, g.keyCols)
	case pressed(keymap.DeleteRows):
		g.deleteSelected(src)
	case pressed(keymap.CopyAbove):
		g.copyFromNeighbour(src, -1)
	case pressed(keymap.CopyBelow):
		g.copyFromNeighbour(src, 1)
	case !escaped && row >= 0 && g.editing == nil && g.changed(src, row, g.selCol) && g.List.Shortcut(c, 0, ui.KeyEscape):
		// Only a changed cell takes Escape, which otherwise closes what
		// is open over the grid.
		g.revertCell(src, row, g.selCol)
	}
}

// changed reports whether a cell holds a value not applied yet.
func (g *Grid) changed(src *Source, row, col int) bool {
	_, changed := g.value(src, row, col)
	return changed
}

// moveKeys are DBeaver's keys of every grid: the value editor, going to a
// row or a column, the first and last rows, the column's order.
func (g *Grid) moveKeys(c *ui.Context, a Host, src *Source, order []int) {
	pressed := func(id string) bool { return keymap.ListPressed(c, &g.List, id) }
	switch {
	case pressed(keymap.EditValue) && g.SelRow >= 0 && g.SelRow < len(order):
		openValueEditor(a, g, src, order[g.SelRow], g.selCol)
	case pressed(keymap.ShowCellCard) && g.SelRow >= 0 && g.SelRow < len(order) && g.selCol >= 0 && g.selCol < len(src.Cols) && g.hasCard(src, order[g.SelRow], g.selCol):
		// As an Alt+click on the cell asks, for the hands on the keys.
		g.cardCell, g.cardAsked = gridCell{order[g.SelRow], g.selCol}, true
	case pressed(keymap.GoToRow):
		openGoTo(a, g, src, false)
	case pressed(keymap.GoToColumn):
		openGoTo(a, g, src, true)
	case pressed(keymap.FirstRow) && len(order) > 0:
		g.SelRow = 0
		g.List.ScrollIntoView(0)
	case pressed(keymap.LastRow) && len(order) > 0:
		g.SelRow = len(order) - 1
		g.List.ScrollToEnd()
	case pressed(keymap.DistinctValues) && g.selCol < len(src.Cols):
		apply, _ := g.filterFuncs()
		openDistinct(a, g, src, g.selCol, apply)
	case pressed(keymap.FilterEquals) && g.SelRow >= 0 && g.SelRow < len(order) && g.selCol < len(src.Cols):
		g.filterByCell(src, order[g.SelRow], g.selCol, false)
	case pressed(keymap.FilterNotEquals) && g.SelRow >= 0 && g.SelRow < len(order) && g.selCol < len(src.Cols):
		g.filterByCell(src, order[g.SelRow], g.selCol, true)
	case pressed(keymap.SortColumn):
		// Ascending, descending, none: the chosen column's order in turn.
		id := colID(g.selCol)
		switch {
		case len(g.sort) == 0 || g.sort[0].Column != id:
			g.sort = []ui.SortOrder{{Column: id}}
		case !g.sort[0].Descending:
			g.sort = slices.Clone(g.sort)
			g.sort[0].Descending = true
		default:
			g.sort = nil
		}
	}
}

// filterByCell filters the column by the cell's value, as the Filter
// submenu does: = or <>, IS NULL or IS NOT NULL for a NULL cell.
func (g *Grid) filterByCell(src *Source, row, col int, not bool) {
	apply, _ := g.filterFuncs()
	apply(cellCond(g.plainValue(src, row, col), col, not))
}

func cellCond(v any, col int, not bool) rowCond {
	switch {
	case v == nil && not:
		return rowCond{col: col, op: "notnull"}
	case v == nil:
		return rowCond{col: col, op: "null"}
	case not:
		return rowCond{col: col, op: "<>", vals: []any{v}}
	}
	return rowCond{col: col, op: "=", vals: []any{v}}
}

// goToForm asks for a row number, or a column name.
type goToForm struct {
	open   bool
	g      *Grid
	src    *Source
	column bool
	text   string
}

func openGoTo(a Host, g *Grid, src *Source, column bool) {
	a.Dialogs().goTo = &goToForm{open: true, g: g, src: src, column: column}
}

func goToView(a Host, c *ui.Context) {
	f := a.Dialogs().goTo
	title, hint := "Go to Row", "Row number"
	if f.column {
		title, hint = "Go to Column", "Column name, or its start"
	}
	widgets.Modal(c, &f.open, widgets.DialogSmall, func() {
		ui.Column(c).Gap(10).Children(func() {
			widgets.DialogTitle(c, title)
			submit := ui.TextInput(c, &f.text).Placeholder(hint).AutoFocus().Label(hint).Submitted()
			if widgets.DialogFooter(c, &f.open, "Go", submit) {
				f.open = false
				f.g.goTo(f.src, f.text, f.column)
			}
		})
	})
	dropClosed(&a.Dialogs().goTo, f, f.open)
}

// goTo chooses the row of a number, or the first column whose name starts
// with text.
func (g *Grid) goTo(src *Source, text string, column bool) {
	text = strings.TrimSpace(text)
	if column {
		for i, c := range src.Cols {
			if !g.hidden[i] && strings.HasPrefix(strings.ToLower(c.Name), strings.ToLower(text)) {
				g.setCursorCol(i)
				return
			}
		}
		return
	}
	n, err := strconv.Atoi(text)
	order := g.ViewOrder(src)
	if err != nil || len(order) == 0 {
		return
	}
	n = min(max(n, 1), len(order))
	g.SelRow = n - 1
	g.List.ScrollIntoView(n - 1)
}
