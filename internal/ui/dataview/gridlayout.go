package dataview

import (
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/settings"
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

// weightedTextLen estimates relative horizontal width for fast candidate
// ranking before calling ShapeText on only the widest few candidates.
func weightedTextLen(str string) (weight float32, runes int) {
	for _, r := range str {
		runes++
		switch {
		case r == 'i' || r == 'l' || r == 'I' || r == 't' || r == 'j' || r == 'f' || r == 'r' ||
			r == '.' || r == ',' || r == ':' || r == ';' || r == '!' || r == '|' || r == ' ' || r == '\'':
			weight += 0.5
		case (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || r == 'm' || r == 'w' || r == '@' || r == '%' || r == '_' || r > 0x7f:
			weight += 1.0
		default:
			weight += 0.85
		}
	}
	return weight, runes
}

// gridFontMetrics resolves the active grid cell font, header font, and
// ViewFormat for width measurement without subscribing the caller to theme
// changes.
func gridFontMetrics(c *ui.Context, a Host) (cellFont, headerFont float32, vf settings.ViewFormat) {
	gridDIP := (settings.Settings{}).GridFontSize()
	if a != nil {
		gridDIP = a.Settings().GridFontSize()
		vf = a.Settings().ViewFormat
	}
	var th *ui.Theme
	if c != nil {
		th = ui.Untrack(c.Theme)
	}
	cellFont = widgets.ScaleDIP(th, gridDIP)
	headerFont = widgets.GridHeaderFontSize(th, gridDIP)
	return cellFont, headerFont, vf
}

// mygoTableCellPadX is the horizontal padding MyGo's CellSelect table cells
// and sortable headers paint with: cellselect.go:277 and table.go:311 call
// e.setStyle(id, n.base) directly, bypassing composeStyle's Spacing scale so
// tableCellStyle's Padding(_, 10) stays 10 DIPs as long as dense.Spacing stays
// constant for a mounted tableView (tablePresentation remounts on spacing
// changes so restyleTree never rescales mounted CellSelect cells).
const mygoTableCellPadX float32 = 10

// cellOuterRect expands r to MyGo's unscaled 10-DIP CellSelect cell edges.
func cellOuterRect(r ui.Rect) ui.Rect {
	return ui.Rect{X: r.X - mygoTableCellPadX, Y: r.Y, W: r.W + 2*mygoTableCellPadX, H: r.H}
}

// cellChromeRect adjusts r so widgets.PaintTableCellChrome (which expands by
// widgets.TableCellPadX(p.Theme())) lands flush on MyGo's unscaled 10-DIP
// CellSelect cell edges at every GridFontSize and TextScale.
func cellChromeRect(th *ui.Theme, r ui.Rect) ui.Rect {
	delta := mygoTableCellPadX - widgets.TableCellPadX(th)
	return ui.Rect{X: r.X - delta, Y: r.Y, W: r.W + 2*delta, H: r.H}
}

// measureColumnWidth measures a single column's width from its header title
// and up to sampleRows formatted values, shaping only the top few widest
// candidates when c != nil and falling back to a font-scaled estimate when
// c == nil.
func (g *Grid) measureColumnWidth(c *ui.Context, a Host, src *Source, col, sampleRows, maxRunes int, minW, maxW float32) float32 {
	cellFont, headerFont, _ := gridFontMetrics(c, a)
	type cand struct {
		text   string
		weight float32
	}
	var top [3]cand
	topN := 0
	var longestText string
	maxRunesSeen := 0
	var maxWeighted float32

	limit := min(len(src.Rows), sampleRows)
	for r := range limit {
		text := g.cellDisplayText(a, src, r, col, maxRunes)
		if text == "" {
			continue
		}
		w, n := weightedTextLen(text)
		if w > maxWeighted {
			maxWeighted = w
		}
		if n > maxRunesSeen {
			maxRunesSeen = n
			longestText = text
		}
		dup := false
		for i := range topN {
			if top[i].text == text {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		if topN < len(top) {
			top[topN] = cand{text: text, weight: w}
			topN++
		} else {
			minIdx := 0
			for i := 1; i < len(top); i++ {
				if top[i].weight < top[minIdx].weight {
					minIdx = i
				}
			}
			if w > top[minIdx].weight {
				top[minIdx] = cand{text: text, weight: w}
			}
		}
	}

	var best float32
	if c != nil {
		innerPad := 2 * widgets.Space(widgets.SpaceXXS)
		cellPad := mygoTableCellPadX * 2
		headerSlack := cellPad + innerPad + 22
		cellSlack := cellPad + innerPad + 6
		best = c.ShapeText(src.Cols[col].Name, s.Of(s.FontSize(headerFont), s.FontWeight(s.Semibold)), 0).Width + headerSlack
		cellStyle := s.Of(s.FontSize(cellFont), s.FontFeatures("tnum"))
		measureCand := func(text string) {
			if text == "" {
				return
			}
			cw := c.ShapeText(text, cellStyle, 0).Width + cellSlack
			if cw > best {
				best = cw
			}
		}
		longestInTop := false
		for i := range topN {
			if top[i].text == longestText {
				longestInTop = true
			}
			measureCand(top[i].text)
		}
		if !longestInTop {
			measureCand(longestText)
		}
	} else {
		headerW := float32(len([]rune(src.Cols[col].Name))+2)*headerFont*0.64 + 32
		cellW := maxWeighted*cellFont*0.64 + 28
		best = max(headerW, cellW)
	}
	w := float32(math.Ceil(float64(best)))
	return min(max(w, minW), maxW)
}

// columnWidths sizes the columns to their names and first rows without a UI
// context (headless fallback and cache callers).
func (g *Grid) columnWidths(src *Source) []float32 {
	return g.columnWidthsFor(nil, nil, src)
}

// columnWidthsFor sizes every column for the current font, text scale, and
// ViewFormat, caching the result until any input changes.
func (g *Grid) columnWidthsFor(c *ui.Context, a Host, src *Source) []float32 {
	cellFont, headerFont, vf := gridFontMetrics(c, a)
	key := widthsCacheKey{
		hasRows:    len(src.Rows) > 0,
		cellFont:   cellFont,
		headerFont: headerFont,
		format:     vf,
		measured:   c != nil,
	}
	if g.widths != nil && slices.Equal(g.widthsCols, src.Cols) && g.widthsKey == key {
		return g.widths
	}
	g.widthsCols = slices.Clone(src.Cols)
	g.widthsKey = key
	g.widths = make([]float32, len(src.Cols))
	for i := range src.Cols {
		g.widths[i] = g.measureColumnWidth(c, a, src, i, 100, 60, 64, 240)
	}
	return g.widths
}

// rowNumberWidth measures the fixed "#" row-number column width at mount.
func (g *Grid) rowNumberWidth(c *ui.Context, a Host, src *Source) float32 {
	_, headerFont, _ := gridFontMetrics(c, a)
	digits := max(len(strconv.Itoa(len(src.Rows)+1)), 3)
	if c != nil {
		sample := strings.Repeat("9", digits)
		tw := c.ShapeText(sample, s.Of(s.FontSize(headerFont), s.FontFeatures("tnum")), 0).Width
		return float32(math.Ceil(float64(max(tw+mygoTableCellPadX*2+8, 36))))
	}
	return float32(math.Ceil(float64(float32(digits)*headerFont*0.7 + 20)))
}

func (g *Grid) markUserResized(id string) {
	if g.userResized == nil {
		g.userResized = map[string]bool{}
	}
	g.userResized[id] = true
}

// recordUserResizes marks any column whose layout width differs from the last
// auto-measured width so live font/format width updates preserve user drags.
func (g *Grid) recordUserResizes(lay ui.TableLayout) {
	if len(lay.Widths) == 0 {
		return
	}
	for id, w := range lay.Widths {
		if g.userResized[id] {
			continue
		}
		if autoW, ok := g.lastAutoWidths[id]; !ok || math.Abs(float64(w-autoW)) > 0.5 {
			g.markUserResized(id)
		}
	}
}

// snapshotUserLayout returns the column order plus only user-resized column
// widths so refreshes keep manual drags while allowing auto-sized columns to
// re-measure newly loaded rows and live-sync on subsequent font/format changes.
func (g *Grid) snapshotUserLayout() ui.TableLayout {
	lay := g.colLayout.Peek()
	g.recordUserResizes(lay)
	out := ui.TableLayout{Order: slices.Clone(lay.Order)}
	for id, w := range lay.Widths {
		if g.userResized[id] {
			if out.Widths == nil {
				out.Widths = map[string]float32{}
			}
			out.Widths[id] = w
		}
	}
	return out
}

// seedAutoWidths records the initial auto-measured widths at table mount,
// preserving any prior user-resized flags across remounts and pruning stale
// auto-synced widths from colLayout (posted outside the owned build scope) so
// fresh mount widths take effect.
func (g *Grid) seedAutoWidths(c *ui.Context, src *Source, widths []float32) {
	lay := g.colLayout.Peek()
	g.recordUserResizes(lay)
	if g.lastAutoWidths == nil {
		g.lastAutoWidths = make(map[string]float32, len(src.Cols))
	}
	hasStaleAuto := false
	for id := range lay.Widths {
		if !g.userResized[id] {
			hasStaleAuto = true
			break
		}
	}
	for i := range src.Cols {
		g.lastAutoWidths[colID(i)] = widths[i]
	}
	g.widthSyncGen++
	gen := g.widthSyncGen
	if hasStaleAuto {
		prune := func() {
			if g.widthSyncGen != gen {
				return
			}
			cur := g.colLayout.Peek()
			if len(cur.Widths) == 0 {
				return
			}
			var kept map[string]float32
			pruned := false
			for id, w := range cur.Widths {
				if g.userResized[id] {
					if kept == nil {
						kept = make(map[string]float32, len(cur.Widths))
					}
					kept[id] = w
				} else {
					pruned = true
				}
			}
			if !pruned {
				return
			}
			cur.Widths = kept
			g.colLayout.Set(cur)
		}
		if c != nil {
			c.Post(prune)
		} else {
			prune()
		}
	}
}

// syncAutoWidths updates colLayout.Widths for all non-user-resized columns in
// place without remounting the table or clobbering user drags or column order.
func (g *Grid) syncAutoWidths(c *ui.Context, a Host, src *Source) {
	if len(src.Cols) == 0 {
		return
	}
	lay := g.colLayout.Peek()
	g.recordUserResizes(lay)
	widths := g.columnWidthsFor(c, a, src)
	if g.lastAutoWidths == nil {
		g.lastAutoWidths = make(map[string]float32, len(src.Cols))
	}
	nextWidths := maps.Clone(lay.Widths)
	if nextWidths == nil {
		nextWidths = make(map[string]float32, len(src.Cols))
	}
	changed := false
	for i := range src.Cols {
		id := colID(i)
		g.lastAutoWidths[id] = widths[i]
		if g.userResized[id] {
			continue
		}
		if cur, ok := nextWidths[id]; !ok || cur != widths[i] {
			nextWidths[id] = widths[i]
			changed = true
		}
	}
	g.widthSyncGen++
	if !changed {
		return
	}
	lay.Widths = nextWidths
	g.colLayout.Set(lay)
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

// tableColumnsFor builds the table's column descriptors (starting with the row
// number column, then pinned visible columns, then unpinned visible columns)
// and the matching visible source column indices.
func (g *Grid) tableColumnsFor(c *ui.Context, a Host, src *Source) ([]ui.TableColumn, []int) {
	widths := g.columnWidthsFor(c, a, src)
	g.seedAutoWidths(c, src, widths)
	cols := make([]ui.TableColumn, 0, len(src.Cols)+1)
	cols = append(cols, ui.TableColumn{Title: "#", ID: "#", Width: g.rowNumberWidth(c, a, src), Fixed: true, Frozen: true, RowHeader: true})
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

func (g *Grid) cell(a Host, src *Source, data, col int, fixedRow bool) {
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
			pal := widgets.PaletteIn(p)
			if fixedRow {
				widgets.PaintTableCellChrome(p, cellChromeRect(p.Theme(), r), true, p.Theme().Background, s.Color{}, pal.GridLine)
			} else {
				widgets.PaintTableCellChrome(p, r, false, p.Theme().Background, s.Color{}, s.Color{})
			}
		})
		wrap.DrawOver(func(p *ui.Painter, r ui.Rect) {
			borderRect := widgets.TableCellRect(p.Theme(), r, false)
			if fixedRow {
				borderRect = cellOuterRect(r)
			}
			p.Border(borderRect, p.Theme().Focus, 2, 0)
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
			if fixedRow {
				widgets.PaintTableCellChrome(p, cellChromeRect(p.Theme(), r), true, fill, bar, pal.GridLine)
			} else {
				widgets.PaintTableCellChrome(p, r, false, fill, bar, s.Color{})
			}
		})
		box.DrawOver(func(p *ui.Painter, r ui.Rect) {
			if data == g.selKey.Peek() && col == g.selColPeek() && g.table != nil && g.table.Valid() && g.table.Rows.Focused() && g.editing.Peek() == nil {
				borderRect := widgets.TableCellRect(p.Theme(), r, false)
				if fixedRow {
					borderRect = cellOuterRect(r)
				}
				p.Border(borderRect, p.Theme().Accent, 1.5, 0)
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
				return g.cellDisplayText(a, src, data, col, cellTextRunes)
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
