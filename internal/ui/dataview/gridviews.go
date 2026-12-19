package dataview

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"dgopher/internal/keymap"
	"dgopher/internal/lists"
	"dgopher/internal/settings"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// gridPresent holds the grid's presentation mode (grid, record, or text)
// and per-presentation view state.
type gridPresent struct {
	// mode is the presentation: viewGrid, viewRecord or viewText; recRow
	// is the record's chosen field, text the text view's, for textKey.
	mode    *ui.Signal[int]
	recRow  *ui.Signal[int]
	text    string
	textKey textCacheKey
	// viewW is the table's width in the last frame, which fitting the
	// columns to the screen shares out.
	viewW float32
}

// The grid's presentations, as DBeaver's: rows in a grid, one row as a
// record of fields, or rows as plain text.
const (
	viewGrid = iota
	viewRecord
	viewText
)

// presentationButtons switches between the presentations, the chart
// among them.
func (v *Viewer) presentationButtons() {
	// One control of four choices, on a track as a segmented control's:
	// apart, they read as four unrelated tools.
	ui.Row().Key("presentation").Style(style.Gap(widgets.Space(widgets.SpaceXXS)), style.Padding(widgets.Pad(widgets.SpaceXXS)), style.Radius(widgets.RadiusMedium), style.Background(style.Palette.Surface), style.Align(style.Center)).Label("Show the rows as").Children(func() {
		for _, p := range []struct {
			mode  int
			icon  *ui.SVG
			label string
			tip   func() string
		}{
			{viewGrid, widgets.IconTable, "Grid", func() string { return "Grid: the rows as a table" }},
			{viewRecord, widgets.IconFile, "Record", func() string { return "Record: the chosen row as fields (Tab)" }},
			{viewText, widgets.IconCode, "Text", keymap.HintFn("Text: the rows as plain text", keymap.NextPresentation)},
		} {
			p := p
			widgets.ToggleIconButtonTip(p.icon, p.label, p.tip, func() bool {
				return !v.showChart.Get() && v.grid.mode.Get() == p.mode
			}).OnClick(func() {
				v.grid.mode.Set(p.mode)
				v.showChart.Set(false)
			})
		}
		widgets.ToggleIconButtonTip(widgets.IconChart, "Chart", keymap.HintFn("Chart: the rows drawn", keymap.ToggleChart), v.showChart).OnClick(func() {
			v.showChart.Set(!v.showChart.Peek())
		})
	})
}

// tablePresentation mounts the spreadsheet grid, remounting only when schema,
// hidden/pinned columns, or the header spacing scale (GridFontSize / OS
// TextScale) changes. Keeping dense.Spacing constant per mounted tableView
// prevents MyGo's Themed.restyleTree from rescaling mounted CellSelect cells'
// unscaled 10-DIP padding or clearing active cell selections.
func (g *Grid) tablePresentation(a Host, src *Source) {
	c := ui.Current()
	type tableMountKey struct {
		schema  uint64
		spacing float32
	}
	ui.Box().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
		ui.DynamicOn(func() tableMountKey {
			a.TrackSettings()
			rowH := widgets.RowHeight(widgets.ScaleDIP(c.Theme(), a.Settings().GridFontSize()))
			return tableMountKey{schema: g.schemaVer.Get(), spacing: max(float32(2.5), rowH/8)}
		}, func(k tableMountKey) {
			g.tableView(a, src, k.spacing)
		})
		ui.Show(func() bool {
			g.rowsVer.Get()
			return len(g.ViewOrder(src)) == 0 && !g.reading.Get()
		}, func() {
			g.emptyView(a)
		})
	})
}

// tableView draws the spreadsheet grid table with a fixed header spacing for
// its mount lifetime.
func (g *Grid) tableView(a Host, src *Source, spacing float32) {
	outer := ui.Current()
	items := func() []int {
		g.rowsVer.Get()
		return g.ViewOrder(src)
	}
	// Rows as dense as a spreadsheet's: spacing is fixed per mount (scaled in
	// tablePresentation) so header height tracks RowHeight without firing
	// restyleTree on mounted CellSelect cells.
	// Chosen cells tinted via GridCellsStyle, keeping values in their own
	// colors: NULL stays NULL-colored, a number a number's.
	ui.Themed(func() *ui.Theme {
		dense := *outer.Theme()
		dense.Spacing = spacing
		return &dense
	}).Style(style.Grow(1), style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Transparent)).Children(func() {
		c := ui.Current()
		cols, visible := g.tableColumnsFor(c, a, src)
		var tb *ui.TableElement[int, int]
		var pinnedHeads, scrollHeads []ui.Element
		// Workaround for MyGo TableElement.VirtualColumns: cells made lazily
		// during layout get a detached reactive.NewRoot() owner that
		// engine.close() does not dispose on window close. Tearing down cell
		// children in tableView's OnCleanup disposes every cell binding before
		// MyGo clears e.nodes; the proper fix belongs in MyGo (dispose cell
		// owners in virtual/table cleanup or engine.close).
		alive := ui.NewSignal(true)
		ui.OnCleanup(func() {
			alive.Set(false)
		})
		tb = ui.Table(items, func(data int) int { return data }, cols, func(data, col int) {
			ui.Show(alive, func() {
				if col == 0 {
					g.rowNumberCell(a, tb, src, data)
					return
				}
				g.cell(a, src, data, visible[col-1], true)
			})
		}).
			Select(g.selKey).
			SelectMany(g.selection).
			CellSelect(g.cells).
			CellsStyle(widgets.GridCellsStyle()).
			Columns(g.colLayout).
			SortBy(g.sortSig).
			VirtualColumns().
			KeepScrollbars(true).
			ScrollbarStyle(widgets.GridScrollbarStyle()).
			RowHeight(widgets.RowHeight(widgets.ScaleDIP(ui.Untrack(c.Theme), a.Settings().GridFontSize()))).
			HeaderCell(func(cell ui.Element, col int) {
				if col > 0 {
					srcCol := visible[col-1]
					g.headerCard(src, cell, srcCol)
					if g.pinned[srcCol] {
						pinnedHeads = append(pinnedHeads, cell)
						cell.Draw(func(p *ui.Painter, r ui.Rect) {
							p.Fill(r, p.Theme().Resolve(widgets.TintSubtle(style.Palette.Accent)), 0)
						})
						widgets.SmallIconButton(widgets.IconPin, "Unpin "+src.Cols[srcCol].Name).
							Tooltip("Pinned column — click to unpin").
							Style(style.TextColor(style.Palette.Accent), style.NoShrink(true), style.Margin(widgets.Pad(0, widgets.SpaceXS, 0, 0))).
							OnClick(func() { g.togglePin(src, srcCol) })
					} else {
						scrollHeads = append(scrollHeads, cell)
					}
					g.filterMark(src, srcCol)
				}
			}).
			HeaderMenu(func(m *ui.Menu, col int) {
				if col > 0 {
					g.headerMenu(m, a, src, visible[col-1])
				} else {
					g.showAllMenu(m, src)
				}
			}).
			CellMenu(func(m *ui.Menu, data, col int) {
				if col == 0 {
					g.cellMenu(m, a, src, data, wholeRow)
				} else {
					g.cellMenu(m, a, src, data, visible[col-1])
				}
			}).
			OnActivate(func(data int) {
				col := g.selColPeek()
				if g.edits != nil && g.readOnly == "" && g.columnReadOnly(col) == "" {
					g.startEdit(a, src, data, col)
				} else if col >= 0 && col < len(src.Cols) {
					g.setCursorCol(col)
					g.ShowValue.Set(true)
				}
			}).
			Style(style.Grow(1), style.Width(style.Fill), style.Height(style.Fill), style.FontSize(func() float32 {
				a.TrackSettings()
				return widgets.GridHeaderFontSize(c.Theme(), a.Settings().GridFontSize())
			})).
			Label("Results")

		if len(pinnedHeads) > 0 {
			tb.DrawOver(func(p *ui.Painter, r ui.Rect) {
				var maxEdge float32
				havePinned := false
				for _, h := range pinnedHeads {
					if !h.Valid() {
						continue
					}
					b := h.Bounds()
					edge := b.X + b.W
					if !havePinned || edge > maxEdge {
						maxEdge = edge
						havePinned = true
					}
				}
				if !havePinned {
					return
				}
				dx := maxEdge - tb.Bounds().X
				if dx <= 0 || dx >= r.W {
					return
				}
				var minScroll float32
				haveScroll := false
				for _, sh := range scrollHeads {
					if !sh.Valid() {
						continue
					}
					sx := sh.Bounds().X
					if !haveScroll || sx < minScroll {
						minScroll = sx
						haveScroll = true
					}
				}
				scrolled := haveScroll && minScroll < maxEdge-0.5
				widgets.PaintFreezeBoundary(p, r.X+dx, r.Y, r.H, scrolled)
			})
		}

		g.table = tb
		type tableMetricsKey struct {
			gridFont, textScale float32
			viewFormat          settings.ViewFormat
			hasRows             bool
		}
		ui.Watch(func() tableMetricsKey {
			g.editVer.Get()
			g.rowsVer.Get()
			a.TrackSettings()
			th := c.Theme()
			return tableMetricsKey{a.Settings().GridFontSize(), th.FontSize, a.Settings().ViewFormat, len(src.Rows) > 0}
		}, func(next, prev tableMetricsKey) {
			tb.RowHeight(widgets.RowHeight(widgets.ScaleDIP(ui.Untrack(c.Theme), next.gridFont)))
			if prev.gridFont == 0 {
				return
			}
			if next.gridFont != prev.gridFont || next.textScale != prev.textScale ||
				next.viewFormat != prev.viewFormat || (next.hasRows && !prev.hasRows) {
				g.syncAutoWidths(c, a, src)
			}
		})
		if g.pendingScrollRow >= 0 {
			row, align := g.pendingScrollRow, g.pendingScrollAlign
			g.pendingScrollRow = -1
			c.Post(func() { g.ScrollTo(row, align) })
		}
		ui.OnCleanup(func() {
			if g.table == tb {
				g.table = nil
			}
		})

		tb.Rows.OnWidth(func(w float32) { g.viewW = w })
		tb.OnChange(func() { g.selGen++ })

		// Alt+click anywhere in a cell, its padding too, asks for its card:
		// the click chose the cell.
		tb.Rows.OnPressInside(func() {
			if c.Modifiers()&ui.Alt != 0 && !g.headerPressed {
				data := g.selKey.Peek()
				col := g.selColPeek()
				if data >= 0 && col >= 0 && col < len(src.Cols) && g.hasCard(src, data, col) {
					g.showCellCard(data, col)
				}
			}
			g.headerPressed = false
		})

		// Infinite scroll near-end detection.
		ui.Watch(tb.Rows.AtEnd, func(atEnd, _ bool) {
			if atEnd && g.onScroll != nil {
				g.onScroll()
			}
		})
		// Attach OnScroll on the outer Table element rather than tb.Rows so the
		// virtual list keeps its own wheel/scroll handler intact.
		tb.OnScroll(func(ev ui.ScrollEvent) bool {
			if a.ZoomScroll(ev) {
				return true
			}
			if g.onScroll != nil {
				c.Post(g.onScroll)
			}
			return false
		})

		// Attach grid keymap scope, pending-chord interception, and shortcuts.
		g.attachGridKeys(a, src, tb.Rows.Element)

		if g.keysBack {
			g.keysBack = false
			c.Post(func() {
				if tb.Valid() {
					tb.Rows.Focus()
				}
			})
		}
	})
}

func (g *Grid) rowNumberCell(a Host, tb *ui.TableElement[int, int], src *Source, data int) {
	c := ui.Current()
	box := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.End), style.Justify(style.Center))
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		var fill style.Color
		if g.edits != nil {
			pal := widgets.PaletteIn(p)
			switch {
			case data >= len(src.Rows):
				fill = pal.Inserted
			case g.edits.deleted[data]:
				fill = pal.Deleted
			}
		}
		widgets.PaintTableCellChrome(p, cellChromeRect(p.Theme(), r), true, fill, style.Color{}, p.Theme().Border)
	})
	ui.Effect(func() {
		g.editVer.Get()
		box.Repaint()
	})
	box.Children(func() {
		ui.Text(func() string {
			g.rowsVer.Get()
			return strconv.Itoa(g.viewPos(data) + 1)
		}).Style(
			style.FontSize(func() float32 {
				a.TrackSettings()
				return widgets.GridHeaderFontSize(c.Theme(), a.Settings().GridFontSize())
			}),
			style.FontFeatures("tnum"),
			style.SingleLine(true),
			style.TextColor(func() style.Color {
				if tb.CellSelected(data, 0) {
					return c.Theme().Text
				}
				return widgets.PaletteFor(c).Muted
			}),
		)
	})
}

// recordView shows the chosen row as a list of its fields, editable as the
// grid is.
func (g *Grid) recordView(a Host, src *Source) {
	c := ui.Current()
	type recordKey struct {
		schemaVer uint64
		hasRow    bool
	}
	ui.DynamicOn(func() recordKey {
		sv := g.schemaVer.Get()
		g.rowsVer.Get()
		order := g.ViewOrder(src)
		selRow := g.SelRow()
		if selRow < 0 && len(order) > 0 {
			selRow = 0
			c.Post(func() {
				if g.selKey.Peek() < 0 && len(order) > 0 {
					g.selKey.Set(order[0])
				}
			})
		}
		return recordKey{schemaVer: sv, hasRow: selRow >= 0 && selRow < len(order)}
	}, func(k recordKey) {
		if !k.hasRow {
			widgets.EmptyState(widgets.IconFile, "No row to show.", "", nil)
			return
		}
		var fields []int
		for i := range src.Cols {
			if !g.hidden[i] {
				fields = append(fields, i)
			}
		}
		curData := func() int {
			g.rowsVer.Get()
			order := g.ViewOrder(src)
			selRow := g.SelRow()
			if selRow < 0 && len(order) > 0 {
				return order[0]
			}
			if selRow < 0 || selRow >= len(order) {
				return -1
			}
			return order[selRow]
		}
		curDataPeek := func() int {
			order := g.ViewOrder(src)
			selRow := g.selRowPeek()
			if selRow < 0 && len(order) > 0 {
				return order[0]
			}
			if selRow < 0 || selRow >= len(order) {
				return -1
			}
			return order[selRow]
		}
		ui.Column().Style(style.Grow(1)).Children(func() {
			widgets.Bar("Record", func() {
				widgets.OnClick(widgets.IconButton(widgets.IconPrev, "Previous row"), func() string {
					return widgets.When(g.SelRow() <= 0, "This is the first row")
				}, func() {
					if r := g.selRowPeek(); r > 0 {
						g.SetSelRow(src, r-1)
					}
				})
				ui.Text(func() string {
					g.rowsVer.Get()
					return "Row " + strconv.Itoa(g.SelRow()+1) + " of " + strconv.Itoa(len(g.ViewOrder(src)))
				}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				widgets.OnClick(widgets.IconButton(widgets.IconNext, "Next row"), func() string {
					g.rowsVer.Get()
					return widgets.When(g.SelRow() >= len(g.ViewOrder(src))-1, "This is the last row")
				}, func() {
					ord := g.ViewOrder(src)
					if r := g.selRowPeek(); r >= 0 && r < len(ord)-1 {
						g.SetSelRow(src, r+1)
					}
				})
			})
			cols := []ui.TableColumn{{Title: "Field", ID: "field", Width: 200}, {Title: "Value", ID: "value"}}
			fieldIdx := make([]int, len(fields))
			for i := range fields {
				fieldIdx[i] = i
			}
			tb := ui.Table(fieldIdx, func(i int) int { return i }, cols, func(r, col int) {
				field := fields[r]
				if col == 0 {
					ui.Text(src.Cols[field].Name).Style(style.FontWeight(style.Bold), style.SingleLine(true))
					return
				}
				ui.DynamicOn(curData, func(data int) {
					if data >= 0 {
						g.cell(a, src, data, field, false)
					}
				})
			}).
				Select(g.recRow).
				CellMenu(func(m *ui.Menu, r, col int) {
					if data := curDataPeek(); data >= 0 && col == 1 && r >= 0 && r < len(fields) {
						g.cellMenu(m, a, src, data, fields[r])
					}
				}).
				OnActivate(func(r int) {
					if data := curDataPeek(); data >= 0 && g.edits != nil && g.readOnly == "" && r >= 0 && r < len(fields) {
						g.startEdit(a, src, data, fields[r])
					}
				}).
				Style(style.Grow(1)).Label("Record")

			g.recTable = tb
			ui.OnCleanup(func() {
				if g.recTable == tb {
					g.recTable = nil
				}
			})

			ui.Watch(g.recRow.Get, func(r, _ int) {
				if r >= 0 && r < len(fields) && fields[r] != g.selColPeek() {
					g.setCursorCol(fields[r])
				}
			})

			keymap.ScopeElement(tb.Rows.Element, keymap.Grid)
			keymap.InterceptPending(tb.Rows.Element)
			keymap.OnElement(tb.Rows.Element, keymap.ValuePanel, func() {
				g.ShowValue.Set(!g.ShowValue.Peek())
			})
			tb.Rows.OnShortcut(0, ui.KeyTab, func() {
				g.keysBack = true
				g.mode.Set(viewGrid)
			})
			tb.Rows.OnShortcut(0, ui.KeyF2, func() {
				if data, r := curDataPeek(), g.recRow.Peek(); data >= 0 && g.edits != nil && g.readOnly == "" && r >= 0 && r < len(fields) {
					g.startEdit(a, src, data, fields[r])
				}
			})
			if g.keysBack {
				g.keysBack = false
				c.Post(func() {
					if tb.Valid() {
						tb.Rows.Focus()
					}
				})
			}
		})
	})
}

// textView shows the rows as aligned plain text, as psql prints them.
func (g *Grid) textView(a Host, src *Source) {
	c := ui.Current()
	text := func() string {
		g.rowsVer.Get()
		editVer := g.editVer.Get()
		settingsVer := a.TrackSettings()
		order := g.ViewOrder(src)
		key := textCacheKey{orderGen: g.orderGen, rows: len(order), editVer: editVer, settingsVer: settingsVer}
		if key != g.textKey {
			g.textKey, g.text = key, g.plainText(a, src, order, 5000)
		}
		return g.text
	}
	sv := ui.ScrollView().KeepScrollbars(true).ScrollbarStyle(widgets.GridScrollbarStyle()).Style(style.Overflow(style.ScrollBoth), style.Grow(1), style.Background(widgets.EditorBgColor())).Focusable()
	keymap.ScopeElement(sv, keymap.Grid)
	keymap.InterceptPending(sv)
	keymap.OnElement(sv, keymap.ValuePanel, func() {
		g.ShowValue.Set(!g.ShowValue.Peek())
	})
	sv.Children(func() {
		ui.Text(text).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.NoWrap(true)).Selectable()
	})
	if g.keysBack {
		g.keysBack = false
		c.Post(func() {
			if sv.Valid() {
				sv.Focus()
			}
		})
	}
}

// plainText writes up to limit rows as an aligned text table.
func (g *Grid) plainText(a Host, src *Source, order []int, limit int) string {
	var cols []int
	for i := range src.Cols {
		if !g.hidden[i] {
			cols = append(cols, i)
		}
	}
	return g.plainTextColumns(a, src, order, cols, limit)
}

// plainTextColumns writes up to limit rows of some columns as an aligned
// text table.
func (g *Grid) plainTextColumns(a Host, src *Source, order, cols []int, limit int) string {
	a.TrackSettings()
	rows := order[:min(len(order), limit)]
	cells := make([][]string, len(rows))
	widths := lists.Map(cols, func(col int) int { return utf8.RuneCountInString(src.Cols[col].Name) })
	for i, r := range rows {
		cells[i] = make([]string, len(cols))
		for j, col := range cols {
			v, _ := g.value(src, r, col)
			if v == unset {
				v = nil
			}
			var s string
			if v != nil && g.isMasked(col) {
				s = MaskedText
			} else {
				s = cellText(g.formatCell(a, src, col, v), 60)
			}
			cells[i][j] = s
			widths[j] = max(widths[j], utf8.RuneCountInString(s))
		}
	}
	var b strings.Builder
	line := func(vals []string) {
		for j, v := range vals {
			if j > 0 {
				b.WriteString(" | ")
			}
			pad := widths[j] - utf8.RuneCountInString(v)
			if g.numericColumn(src, cols[j]) {
				b.WriteString(strings.Repeat(" ", pad) + v)
			} else {
				b.WriteString(v + strings.Repeat(" ", pad))
			}
		}
		b.WriteString("\n")
	}
	names := lists.Map(cols, func(col int) string { return src.Cols[col].Name })
	line(names)
	for j := range cols {
		if j > 0 {
			b.WriteString("-+-")
		}
		b.WriteString(strings.Repeat("-", widths[j]))
	}
	b.WriteString("\n")
	for _, row := range cells {
		line(row)
	}
	if len(order) > limit {
		b.WriteString("… " + strconv.Itoa(len(order)-limit) + " more rows\n")
	}
	return b.String()
}
