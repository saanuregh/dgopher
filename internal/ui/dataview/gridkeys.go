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

	s "github.com/egoist/mygo/style"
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
	g.setEditing(nil)
	g.invalidateOrder()
	g.bumpRows()
	g.bumpEdit()
}

// copyFromNeighbour sets the chosen cell to the value of the row above
// (-1) or below (1), in the order shown. A default, an added row's or a
// pending DEFAULT, is no value: an added row takes its own default, a
// read row stays as it is.
func (g *Grid) copyFromNeighbour(src *Source, step int) {
	order := g.ViewOrder(src)
	sel := g.selRowPeek()
	from := sel + step
	if sel < 0 || sel >= len(order) || from < 0 || from >= len(order) {
		return
	}
	row := order[sel]
	col := g.selColPeek()
	v, _ := g.value(src, order[from], col)
	if v == unset || v == db.Default {
		if row < len(src.Rows) {
			return
		}
		v = unset
	}
	g.checkpoint()
	g.setValue(src, row, col, v)
}

// attachGridKeys attaches the grid's scope, pending-chord interception,
// navigation, selection, clipboard and edit shortcuts to rows.
func (g *Grid) attachGridKeys(a Host, src *Source, rows ui.Element) {
	c := ui.Current()
	keymap.ScopeElement(rows, keymap.Grid)
	keymap.InterceptPending(rows)

	// Tab shows the chosen row as a record.
	rows.OnShortcut(0, ui.KeyTab, func() {
		g.keysBack = true
		g.mode.Set(viewRecord)
	})

	// Escape collapses a multi-cell selection, else reverts a changed cell;
	// otherwise it propagates so overlays/dialogs still close.
	rows.OnKey(func(ev ui.KeyEvent) bool {
		if ev.Key != ui.KeyEscape || ev.Mods != 0 || g.editing.Peek() != nil {
			return false
		}
		order := g.ViewOrder(src)
		if g.multiCell(src) {
			g.collapse(order)
			return true
		}
		if g.edits != nil && g.readOnly == "" {
			sel := g.selRowPeek()
			col := g.selColPeek()
			if sel >= 0 && sel < len(order) && g.changed(src, order[sel], col) {
				g.revertCell(src, order[sel], col)
				return true
			}
		}
		return false
	})

	rows.OnShortcut(0, ui.KeyF2, func() {
		if g.edits == nil || g.readOnly != "" {
			return
		}
		order := g.ViewOrder(src)
		if sel := g.selRowPeek(); sel >= 0 && sel < len(order) {
			g.startEdit(a, src, order[sel], g.selColPeek())
		}
	})

	g.attachMoveKeys(a, src, rows)
	g.attachSelectKeys(src, rows)

	keymap.OnElement(rows, keymap.ValuePanel, func() {
		g.ShowValue.Set(!g.ShowValue.Peek())
	})
	keymap.OnElement(rows, keymap.Copy, func() {
		g.copyToClipboard(a, src, export.TSV, false)
	})
	keymap.OnElement(rows, keymap.AdvancedCopy, func() {
		openAdvancedCopy(a, g, src)
	})
	keymap.OnElement(rows, keymap.Paste, func() {
		pasteInto(a, g, src, c.Clipboard().Text(), pasteOptions{NullText: "NULL"})
	})
	keymap.OnElement(rows, keymap.AdvancedPaste, func() {
		openAdvancedPaste(a, g, src)
	})

	g.attachEditKeys(src, rows)

	if g.attachKeys != nil {
		g.attachKeys(rows)
	}
}

// attachEditKeys registers DBeaver's shortcuts for an editable grid.
func (g *Grid) attachEditKeys(src *Source, rows ui.Element) {
	editable := func() bool { return g.edits != nil && g.readOnly == "" }
	keymap.OnElementWhen(rows, keymap.Undo, editable, g.undo)
	keymap.OnElementWhen(rows, keymap.Redo, editable, g.redo)
	keymap.OnElementWhen(rows, keymap.AddRow, editable, func() { g.addRow(src) })
	keymap.OnElementWhen(rows, keymap.DuplicateRow, editable, func() {
		order := g.ViewOrder(src)
		if sel := g.selRowPeek(); sel >= 0 && sel < len(order) {
			g.duplicateRow(src, order[sel], g.keyCols)
		}
	})
	keymap.OnElementWhen(rows, keymap.DeleteRows, editable, func() { g.deleteSelected(src) })
	keymap.OnElementWhen(rows, keymap.CopyAbove, editable, func() { g.copyFromNeighbour(src, -1) })
	keymap.OnElementWhen(rows, keymap.CopyBelow, editable, func() { g.copyFromNeighbour(src, 1) })
}

// changed reports whether a cell holds a value not applied yet.
func (g *Grid) changed(src *Source, row, col int) bool {
	_, changed := g.value(src, row, col)
	return changed
}

// attachMoveKeys registers DBeaver's navigation/filter/sort shortcuts of every grid.
func (g *Grid) attachMoveKeys(a Host, src *Source, rows ui.Element) {
	keymap.OnElement(rows, keymap.EditValue, func() {
		order := g.ViewOrder(src)
		if sel := g.selRowPeek(); sel >= 0 && sel < len(order) {
			openValueEditor(a, g, src, order[sel], g.selColPeek())
		}
	})
	keymap.OnElement(rows, keymap.ShowCellCard, func() {
		order := g.ViewOrder(src)
		sel, col := g.selRowPeek(), g.selColPeek()
		if sel >= 0 && sel < len(order) && col >= 0 && col < len(src.Cols) && g.hasCard(src, order[sel], col) {
			// As an Alt+click on the cell asks, for the hands on the keys.
			g.showCellCard(order[sel], col)
		}
	})
	keymap.OnElement(rows, keymap.GoToRow, func() { openGoTo(a, g, src, false) })
	keymap.OnElement(rows, keymap.GoToColumn, func() { openGoTo(a, g, src, true) })
	keymap.OnElement(rows, keymap.FirstRow, func() {
		if order := g.ViewOrder(src); len(order) > 0 {
			g.selKey.Set(order[0])
			g.ScrollIntoView(0)
		}
	})
	keymap.OnElement(rows, keymap.LastRow, func() {
		if order := g.ViewOrder(src); len(order) > 0 {
			g.selKey.Set(order[len(order)-1])
			g.ScrollToEnd()
		}
	})
	keymap.OnElement(rows, keymap.DistinctValues, func() {
		if col := g.selColPeek(); col < len(src.Cols) {
			apply, _ := g.filterFuncs()
			openDistinct(a, g, src, col, apply)
		}
	})
	keymap.OnElement(rows, keymap.FilterEquals, func() {
		order := g.ViewOrder(src)
		sel, col := g.selRowPeek(), g.selColPeek()
		if sel >= 0 && sel < len(order) && col < len(src.Cols) {
			g.filterByCell(a, src, order[sel], col, false)
		}
	})
	keymap.OnElement(rows, keymap.FilterNotEquals, func() {
		order := g.ViewOrder(src)
		sel, col := g.selRowPeek(), g.selColPeek()
		if sel >= 0 && sel < len(order) && col < len(src.Cols) {
			g.filterByCell(a, src, order[sel], col, true)
		}
	})
	keymap.OnElement(rows, keymap.SortColumn, func() {
		// Ascending, descending, none: the chosen column's order in turn.
		id := colID(g.selColPeek())
		cur := g.sortSig.Peek()
		switch {
		case len(cur) == 0 || cur[0].Column != id:
			g.sortSig.Set([]ui.SortOrder{{Column: id}})
		case !cur[0].Descending:
			next := slices.Clone(cur)
			next[0].Descending = true
			g.sortSig.Set(next)
		default:
			g.sortSig.Set(nil)
		}
	})
}

// filterByCell filters the column by the cell's value, as the Filter
// submenu does: = or <>, IS NULL or IS NOT NULL for a NULL cell.
func (g *Grid) filterByCell(a Host, src *Source, row, col int, not bool) {
	v := g.plainValue(src, row, col)
	if g.isMasked(col) && v != nil {
		g.toastMasked(a, src, col, "filter by cell value")
		return
	}
	apply, _ := g.filterFuncs()
	apply(cellCond(v, col, not))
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
	open   *ui.Signal[bool]
	g      *Grid
	src    *Source
	column bool
	text   *ui.Signal[string]
}

func openGoTo(a Host, g *Grid, src *Source, column bool) {
	a.Dialogs().goTo.set(&goToForm{open: ui.NewSignal(true), g: g, src: src, column: column, text: ui.NewSignal("")})
}

func goToView(a Host, f *goToForm) {
	title, hint := "Go to Row", "Row number"
	if f.column {
		title, hint = "Go to Column", "Column name, or its start"
	}
	submit := func() {
		f.open.Set(false)
		f.g.goTo(f.src, f.text.Peek(), f.column)
	}
	widgets.Modal(f.open, widgets.DialogSmall, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle(title)
			ui.TextInput(f.text).Placeholder(hint).OnSubmit(submit).AutoFocus().Label(hint)
			widgets.DialogFooter(f.open, "Go", submit)
		})
	})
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
	g.selKey.Set(order[n-1])
	g.ScrollIntoView(n - 1)
}
