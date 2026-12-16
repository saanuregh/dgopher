package dataview

import (
	"slices"

	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
)

// What an owner outside the package, which keeps edits of its own, sets
// and reads of a grid it shows read only.

// SetTint colours the cells tint names, by data row and column, as the
// owner's pending edits mark them.
func (g *Grid) SetTint(tint func(row, col int, pal *widgets.Palette) (s.Color, bool)) {
	g.tint = tint
}

// SelectedRows are the data rows chosen, in the order shown: the cursor's
// row when none is.
func (g *Grid) SelectedRows(src *Source) []int { return g.selectedRows(src) }

// Reset forgets the choice, order and widths of the rows shown, for rows
// of another result.
func (g *Grid) Reset() { g.reset() }

// ShiftSelection shifts chosen data rows at or after from by delta when
// delta > 0, or drops them when delta <= 0, and moves the cursor row to match
// prevChosen in src's updated view order.
func (g *Grid) ShiftSelection(src *Source, prevChosen, from, delta int) {
	if g.selection.PeekLen() > 0 {
		var kept []int
		for _, r := range g.selection.PeekKeys() {
			switch {
			case r < from:
				kept = append(kept, r)
			case delta > 0:
				kept = append(kept, r+delta)
			}
		}
		g.selection.Replace(kept...)
		g.selGen++
	}
	order := g.ViewOrder(src)
	switch {
	case prevChosen >= from && delta > 0:
		if slices.Contains(order, prevChosen+delta) {
			g.selKey.Set(prevChosen + delta)
		} else {
			g.selKey.Set(-1)
		}
	case prevChosen >= from && delta <= 0:
		next := -1
		if from > 0 {
			if slices.Contains(order, from-1) {
				next = from - 1
			} else {
				for i := len(order) - 1; i >= 0; i-- {
					if order[i] < from {
						next = order[i]
						break
					}
				}
			}
		}
		g.selKey.Set(next)
	case prevChosen >= 0:
		if slices.Contains(order, prevChosen) {
			g.selKey.Set(prevChosen)
		} else {
			g.selKey.Set(-1)
		}
	}
}
