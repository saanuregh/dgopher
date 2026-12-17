package dataview

import (
	"slices"

	"dgopher/internal/db"

	"github.com/egoist/mygo/ui"
)

// unset marks a cell of a new row that the user left to its default.
type unsetValue struct{}

var unset = unsetValue{}

// pendingEdits are changes of a grid not yet applied to the database.
type pendingEdits struct {
	updates  map[int]map[int]any // data row → column → new value
	deleted  map[int]bool
	inserted [][]any // rows added, each cell a value or unset
}

func newPendingEdits() *pendingEdits {
	return &pendingEdits{updates: map[int]map[int]any{}, deleted: map[int]bool{}}
}

func (p *pendingEdits) count() int {
	if p == nil {
		return 0
	}
	n := len(p.deleted) + len(p.inserted)
	for _, cols := range p.updates {
		n += len(cols)
	}
	return n
}

func (p *pendingEdits) clear() {
	clear(p.updates)
	clear(p.deleted)
	p.inserted = nil
}

type cellEdit struct {
	row, col int // data row, column
	value    *ui.Signal[string]
	initial  string // the text the edit started with
	focused  bool
}

func (g *Grid) setEditing(e *cellEdit) {
	g.editing.Set(e)
	if e == nil {
		g.editCell.Set(gridCell{-1, -1})
	} else {
		g.editCell.Set(gridCell{e.row, e.col})
	}
}

func (g *Grid) startEdit(a Host, src *Source, row, col int) {
	if g.edits != nil && g.edits.deleted[row] || g.readOnlyCols[col] != "" {
		return
	}
	if g.isMasked(col) {
		g.toastMasked(a, src, col, "edit")
		return
	}
	v, _ := g.value(src, row, col)
	text := editText(v)
	g.setEditing(&cellEdit{row: row, col: col, value: ui.NewSignal(text), initial: text})
	// The cell edited is the only one chosen, as in DBeaver.
	order := g.ViewOrder(src)
	if at := slices.Index(order, row); at >= 0 {
		g.selKey.Set(row)
		g.setCursorCol(col)
		g.collapse(order)
	}
}

// editText is a value as an edit starts from: as the database gives it,
// never in the grid's display format, which the edit would write back.
func editText(v any) string {
	switch x := v.(type) {
	case nil, unsetValue:
		return ""
	case db.Typed:
		return string(x)
	}
	return db.Display(v)
}

// commitEdit ends the cell edit, keeping its value. Untouched, a NULL
// stays NULL, unless submitted on a text column: Enter there sets it to
// the empty text.
func (g *Grid) commitEdit(src *Source, submitted bool) {
	e := g.editing.Peek()
	g.setEditing(nil)
	if e == nil || g.edits == nil {
		return
	}
	val := e.value.Peek()
	if val == e.initial {
		if v, _ := g.value(src, e.row, e.col); !submitted || v != nil || !holdsText(src.Cols[e.col].Type) {
			return
		}
	}
	g.checkpoint()
	g.setValue(src, e.row, e.col, db.Typed(val))
}

// openEditChanged says whether the cell editor open holds a value typed
// and not yet kept.
func (g *Grid) openEditChanged() bool {
	e := g.editing.Get()
	return e != nil && g.edits != nil && e.value.Get() != e.initial
}

// commitOpenEdit keeps what the cell editor open holds as a pending
// change, before something counts, applies or drops the changes.
func (g *Grid) commitOpenEdit(src *Source) {
	e := g.editing.Peek()
	if e != nil && g.edits != nil && e.value.Peek() != e.initial {
		g.commitEdit(src, false)
	}
}

// pendingCount is the number of pending changes, with a value typed in
// the cell editor open.
func (g *Grid) pendingCount() int {
	g.editVer.Get()
	n := g.edits.count()
	if g.openEditChanged() {
		n++
	}
	return n
}

// columnReadOnly says why a column's cells cannot be edited, "" when they
// can.
func (g *Grid) columnReadOnly(col int) string {
	if g.readOnly != "" {
		return g.readOnly
	}
	return g.readOnlyCols[col]
}

// setValue records a new value of a cell, nil for NULL.
func (g *Grid) setValue(src *Source, row, col int, v any) {
	defer g.bumpEdit()
	if g.readOnlyCols[col] != "" {
		return
	}
	if row >= len(src.Rows) {
		g.edits.inserted[row-len(src.Rows)][col] = v
		return
	}
	if v == unset {
		// An added row's default: a read row has none to take.
		delete(g.edits.updates[row], col)
		return
	}
	orig := src.Rows[row][col]
	if typed, ok := v.(db.Typed); ok && orig != nil && string(typed) == db.Display(orig) || v == nil && orig == nil {
		delete(g.edits.updates[row], col)
		return
	}
	if g.edits.updates[row] == nil {
		g.edits.updates[row] = map[int]any{}
	}
	g.edits.updates[row][col] = v
}

func (g *Grid) deleteSelected(src *Source) {
	g.checkpoint()
	rows := g.selectedRows(src)
	// From the last: an added row taken out moves those after it.
	slices.SortFunc(rows, func(x, y int) int { return y - x })
	// The read rows chosen are all marked, unless they all are already:
	// then they are all restored.
	restore := true
	for _, r := range rows {
		if r < len(src.Rows) && !g.edits.deleted[r] {
			restore = false
		}
	}
	for _, r := range rows {
		if r >= len(src.Rows) {
			i := r - len(src.Rows)
			if i < len(g.edits.inserted) {
				g.edits.inserted = slices.Delete(g.edits.inserted, i, i+1)
			}
			continue
		}
		if restore {
			delete(g.edits.deleted, r)
		} else {
			g.edits.deleted[r] = true
		}
	}
	g.invalidateOrder()
	g.bumpRows()
	g.bumpEdit()
}

// addRow adds a new row, left to its defaults, and starts editing it.
func (g *Grid) addRow(src *Source) {
	if len(src.Cols) == 0 {
		return
	}
	g.checkpoint()
	row := make([]any, len(src.Cols))
	for i := range row {
		row[i] = unset
	}
	g.edits.inserted = append(g.edits.inserted, row)
	g.invalidateOrder()
	order := g.ViewOrder(src)
	data := len(src.Rows) + len(g.edits.inserted) - 1
	g.selKey.Set(data)
	g.selection.Clear()
	editCol := -1
	for i := range src.Cols {
		if g.columnReadOnly(i) == "" && !g.isMasked(i) {
			editCol = i
			break
		}
	}
	if editCol >= 0 {
		g.setCursorCol(editCol)
		g.setEditing(&cellEdit{row: data, col: editCol, value: ui.NewSignal("")})
	} else {
		g.setCursorCol(0)
		g.setEditing(nil)
	}
	g.bumpRows()
	g.bumpEdit()
	_ = order
	g.ScrollToEnd()
}
