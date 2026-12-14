package dataview

import (
	"slices"

	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// What an owner outside the package, which keeps edits of its own, sets
// and reads of a grid it shows read only.

// SetTint colours the cells tint names, by data row and column, as the
// owner's pending edits mark them.
func (g *Grid) SetTint(tint func(row, col int, pal *widgets.Palette) (ui.Color, bool)) {
	g.tint = tint
}

// SelectedRows are the data rows chosen, in the order shown: the cursor's
// row when none is.
func (g *Grid) SelectedRows(src *Source) []int { return g.selectedRows(src) }

// Reset forgets the choice, order and widths of the rows shown, for rows
// of another result.
func (g *Grid) Reset() { g.reset() }

// ShiftSelection shifts chosen data rows at or after from by delta when
// delta > 0, or drops them when delta <= 0, and moves SelRow to match
// prevChosen in src's updated view order.
func (g *Grid) ShiftSelection(src *Source, prevChosen, from, delta int) {
	if g.selection.Len() > 0 {
		var kept []int
		for r := range g.selection.All() {
			switch {
			case r < from:
				kept = append(kept, r)
			case delta > 0:
				kept = append(kept, r+delta)
			}
		}
		g.selection.Clear()
		for _, r := range kept {
			g.selection.Add(r)
		}
		g.selGen++
	}
	order := g.ViewOrder(src)
	switch {
	case prevChosen >= from && delta > 0:
		if idx := slices.Index(order, prevChosen+delta); idx >= 0 {
			g.SelRow = idx
		}
	case prevChosen >= from && delta <= 0:
		if from <= 0 || len(order) == 0 {
			g.SelRow = -1
		} else if idx := slices.Index(order, from-1); idx >= 0 {
			g.SelRow = idx
		} else {
			g.SelRow = min(from-1, len(order)-1)
		}
	case prevChosen >= 0:
		if idx := slices.Index(order, prevChosen); idx >= 0 {
			g.SelRow = idx
		}
	}
}
