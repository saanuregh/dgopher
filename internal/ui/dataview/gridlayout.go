package dataview

import (
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ViewOrder returns the data rows in the order shown, filtered.
func (g *Grid) ViewOrder(src *Source) []int {
	return g.viewOrderWith(src, g.Filter.Peek(), g.sortSig.Peek())
}

func (g *Grid) viewOrderWith(src *Source, filterRaw string, sortOrder []ui.SortOrder) []int {
	inserted := 0
	if g.edits != nil {
		inserted = len(g.edits.inserted)
	}
	key := orderCacheKey{
		SourceKey:  src.CacheKey(),
		inserted:   inserted,
		filter:     filterRaw,
		serverSort: g.serverSort,
	}
	if g.Order != nil && g.orderKey == key &&
		sortKeysEqual(sortOrder, len(src.Cols), g.orderSort) &&
		condsEqual(g.conds, g.orderConds) {
		return g.Order
	}
	g.orderKey = key
	g.orderSort = sortKeys(sortOrder, len(src.Cols))
	g.orderConds = cloneConds(g.conds)
	g.orderGen++
	g.Order = g.Order[:0]
	filter := strings.ToLower(strings.TrimSpace(filterRaw))
	for i, row := range src.Rows {
		if filter != "" && !g.rowMatches(row, filter) || !g.passes(row) {
			continue
		}
		g.Order = append(g.Order, i)
	}
	if len(g.orderSort) > 0 && !g.serverSort {
		type sortCol struct {
			col  int
			desc bool
		}
		cols := make([]sortCol, len(g.orderSort))
		for i, k := range g.orderSort {
			col, _ := strconv.Atoi(k.Column)
			cols[i] = sortCol{col: col, desc: k.Descending}
		}
		slices.SortStableFunc(g.Order, func(x, y int) int {
			for _, k := range cols {
				c := compareValues(src.Rows[x][k.col], src.Rows[y][k.col])
				if k.desc {
					c = -c
				}
				if c != 0 {
					return c
				}
			}
			return 0
		})
	}
	for i := range inserted {
		g.Order = append(g.Order, len(src.Rows)+i)
	}
	if g.Order == nil {
		g.Order = []int{}
	}
	if g.orderPos == nil {
		g.orderPos = make(map[int]int, len(g.Order))
	} else {
		clear(g.orderPos)
	}
	for pos, data := range g.Order {
		g.orderPos[data] = pos
	}
	return g.Order
}

// columnWidths sizes the columns to their names and first rows.
func (g *Grid) columnWidths(src *Source) []float32 {
	if g.widths != nil && slices.Equal(g.widthsCols, src.Cols) {
		return g.widths
	}
	g.widthsCols = slices.Clone(src.Cols)
	g.widths = make([]float32, len(src.Cols))
	for i, col := range src.Cols {
		n := len([]rune(col.Name)) + 2
		for r := 0; r < len(src.Rows) && r < 100; r++ {
			n = max(n, len([]rune(cellText(db.Display(src.Rows[r][i]), 60))))
		}
		// +36 accounts for MyGo 1.0's Table cell horizontal padding (10px each
		// side) plus the inner cell box padding (2px each side) and slack.
		g.widths[i] = float32(min(max(n*7+36, 72), 380))
	}
	return g.widths
}

// normalizeLayoutOrder stably partitions g.colLayout.Order into
// [#, pinned..., unpinned...] so an unpinned column never breaks upstream's
// contiguous frozen prefix.
func (g *Grid) normalizeLayoutOrder(ncols int) {
	lay := g.colLayout.Peek()
	if len(lay.Order) == 0 {
		return
	}
	var fixed, pinned, unpinned []string
	seenPinned := map[int]bool{}
	for _, id := range lay.Order {
		if id == "#" {
			fixed = append(fixed, id)
			continue
		}
		if i, ok := colIndex(id, ncols); ok && g.pinned[i] {
			if !seenPinned[i] {
				pinned = append(pinned, id)
				seenPinned[i] = true
			}
			continue
		}
		unpinned = append(unpinned, id)
	}
	// Any pinned visible column not yet named in Order must precede unpinned
	// columns so MyGo's contiguous frozen prefix stays intact.
	for i := range ncols {
		if g.pinned[i] && !g.hidden[i] && !seenPinned[i] {
			pinned = append(pinned, colID(i))
		}
	}
	norm := make([]string, 0, len(fixed)+len(pinned)+len(unpinned))
	norm = append(norm, fixed...)
	norm = append(norm, pinned...)
	norm = append(norm, unpinned...)
	if !slices.Equal(norm, lay.Order) {
		lay.Order = norm
		g.colLayout.Set(lay)
	}
}

// tableColumns builds the table's column descriptors (starting with the row
// number column, then pinned visible columns, then unpinned visible columns)
// and the matching visible source column indices.
func (g *Grid) tableColumns(src *Source) ([]ui.TableColumn, []int) {
	widths := g.columnWidths(src)
	cols := make([]ui.TableColumn, 0, len(src.Cols)+1)
	digits := max(len(strconv.Itoa(len(src.Rows)+1)), 3)
	cols = append(cols, ui.TableColumn{Title: "#", ID: "#", Width: float32(digits*8 + 18), Fixed: true, Frozen: true, RowHeader: true})
	visible := make([]int, 0, len(src.Cols))
	addCol := func(i int, frozen bool) {
		visible = append(visible, i)
		// Numbers line up on the right, digit under digit, to compare by
		// their length; their header with them.
		align := s.Start
		if g.numericColumn(src, i) {
			align = s.End
		}
		cols = append(cols, ui.TableColumn{
			Title:    src.Cols[i].Name,
			ID:       colID(i),
			Width:    widths[i],
			MinWidth: 40,
			Align:    align,
			Sortable: true,
			Frozen:   frozen,
		})
	}
	for i := range src.Cols {
		if !g.hidden[i] && g.pinned[i] {
			addCol(i, true)
		}
	}
	for i := range src.Cols {
		if !g.hidden[i] && !g.pinned[i] {
			addCol(i, false)
		}
	}
	return cols, visible
}

func (g *Grid) cell(a Host, src *Source, data, col int) {
	c := ui.Current()
	ui.Show(func() bool { return g.editSel.Is(gridCell{data, col}) }, func() {
		e := g.editing.Peek()
		if e == nil {
			return
		}
		// Wrap the TextInputBase so Draw/DrawOver paint the full-bleed cell
		// background and focus border without replacing TextInputBase's own
		// internal textEdit.draw callback.
		wrap := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
		wrap.Draw(func(p *ui.Painter, r ui.Rect) {
			widgets.PaintTableCellFill(p, r, p.Theme().Background, s.Color{})
		})
		wrap.DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Border(widgets.TableCellRect(p.Theme(), r, true), p.Theme().Focus, 2, 0)
		})
		wrap.Children(func() {
			in := ui.TextInputBase(e.value)
			in.OnShortcut(0, ui.KeyEscape, func() {
				g.setEditing(nil)
				g.focusActiveRows()
			})
			in.OnSubmit(func() {
				g.commitEdit(src, true)
				g.focusActiveRows()
			})
			in.OnFocus(func(on bool) {
				if on {
					e.focused = true
				} else if e.focused && g.editing.Peek() == e {
					g.commitEdit(src, false)
				}
			})
			in.Style(
				s.FontFeatures("tnum"),
				s.FontSize(func() float32 {
					a.TrackSettings()
					return widgets.ScaleDIP(c.Theme(), a.Settings().GridFontSize())
				}),
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Padding(widgets.Pad(0, widgets.SpaceXXS)),
				s.BorderWidth(0),
				s.Background(s.Transparent),
			).Label("Cell value").AutoFocus()
			if g.numericColumn(src, col) {
				in.Style(s.TextAlign(s.End))
			}
		})
	}, func() {
		box := ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.Center), s.Padding(widgets.Pad(0, widgets.SpaceXXS)))
		if g.numericColumn(src, col) {
			box.Style(s.Align(s.End))
		}
		box.Draw(func(p *ui.Painter, r ui.Rect) {
			pal := widgets.PaletteIn(p)
			_, changed := g.value(src, data, col)
			fill := g.cellFill(src, pal, data, col, changed)
			var bar s.Color
			if changed {
				bar = widgets.ModifiedBarColor(pal)
			}
			if !fill.IsSet() && !bar.IsSet() {
				return
			}
			widgets.PaintTableCellFill(p, r, fill, bar)
		})
		box.DrawOver(func(p *ui.Painter, r ui.Rect) {
			if data == g.selKey.Peek() && col == g.selColPeek() && g.table != nil && g.table.Valid() && g.table.Rows.Focused() && g.editing.Peek() == nil {
				p.Border(widgets.TableCellRect(p.Theme(), r, true), p.Theme().Accent, 1.5, 0)
			}
		})
		ui.Effect(func() {
			g.editVer.Get()
			box.Repaint()
		})
		wasCursor := false
		ui.Effect(func() {
			cur := data == g.selKey.Get() && g.selCol() == col && g.table != nil && g.table.Valid() && g.table.Rows.Focused() && g.editing.Get() == nil
			if cur != wasCursor {
				wasCursor = cur
				box.Repaint()
			}
		})
		box.Children(func() {
			textOf := func() string {
				g.editVer.Get()
				a.TrackSettings()
				v, _ := g.value(src, data, col)
				switch {
				case v == unset || v == db.Default:
					return "DEFAULT"
				case v == nil:
					return a.Settings().ViewFormat.Format(nil)
				case g.isMasked(col):
					return MaskedText
				default:
					if typed, ok := v.(db.Typed); ok {
						v = string(typed)
					}
					return cellText(a.Settings().ViewFormat.Format(v), cellTextRunes)
				}
			}
			ui.Text(textOf).Style(
				s.SingleLine(true),
				s.FontFeatures("tnum"),
				s.FontSize(func() float32 {
					g.editVer.Get()
					a.TrackSettings()
					return widgets.ScaleDIP(c.Theme(), a.Settings().GridFontSize())
				}),
				s.TextColor(func() s.Color {
					g.editVer.Get()
					pal := widgets.PaletteFor(c)
					v, _ := g.value(src, data, col)
					switch {
					case v == unset || v == db.Default || v == nil:
						return pal.Null
					case g.isMasked(col):
						return pal.Muted
					default:
						return s.Color{}
					}
				}),
				s.Italic(func() bool {
					g.editVer.Get()
					v, _ := g.value(src, data, col)
					return v == unset || v == db.Default || v == nil
				}),
				s.Strikethrough(func() bool {
					g.editVer.Get()
					return g.edits != nil && g.edits.deleted[data]
				}),
			)
		})
		g.cellCard(a, src, box, data, col)
	})
}

// cellFill is the fill under a cell: a pending edit's, else the tint set
// from outside the grid, else its row's colour rule, else pinned column tint;
// none is zero.
func (g *Grid) cellFill(src *Source, pal *widgets.Palette, data, col int, changed bool) s.Color {
	if g.edits != nil {
		switch {
		case data >= len(src.Rows):
			return pal.Inserted
		case g.edits.deleted[data]:
			return pal.Deleted
		case changed:
			return pal.Modified
		}
	}
	if g.tint != nil {
		if fill, ok := g.tint(data, col, pal); ok {
			return fill
		}
	}
	if color, ok := g.rowColor(src, data); ok {
		return s.Hex(color).Alpha(0.45)
	}
	if g.pinned[col] {
		return pal.PinnedCell
	}
	return s.Color{}
}
