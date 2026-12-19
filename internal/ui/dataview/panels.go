package dataview

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/chart"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// gridGroupPanel holds the Grouping panel's columns, cached groups, and
// server-side grouping callback.
type gridGroupPanel struct {
	// The Grouping panel's columns and its cached groups (client or server);
	// groupOnServer counts them on the server, for a table.
	groupCols     []int
	groupRows     []groupRow
	groupKey      groupCacheKey
	groupKeyCols  []int
	groupServer   bool
	groupErr      string
	groupOnServer func(cols []int, then func([]groupRow, error))
	groupVer      *ui.Signal[uint64]
}

// gridRefsPanel holds the References panel's state and lookup callback.
type gridRefsPanel struct {
	// referencesOf reads the rows of other tables that refer to a row,
	// for a table; refsRow is the row they were read for.
	referencesOf func(row int, then func([]refRows, error))
	refsRow      int
	refsShown    []refRows
	refsErr      string
	refsLoading  bool
	refsVer      *ui.Signal[uint64]
}

// The panels beside a grid, as DBeaver's: F7 shows them.
var panelNames = []string{"Value", "Calc", "Profile", "Metadata", "Grouping", "References"}

// groupRow is a group of rows: its values, and how many rows it holds.
type groupRow struct {
	vals  []any
	count int64
}

type groupCacheKey struct {
	chart.SourceKey
	server bool
}

// refRows are rows of a table that refer to the chosen row.
type refRows struct {
	title string
	where string
	cols  []string
	rows  [][]any
	open  func()
}

// currentDataRow returns the chosen row's data index (-1 for none),
// subscribing to selection and row order.
func (g *Grid) currentDataRow(src *Source) int {
	sel := g.SelRow()
	order := g.ViewOrder(src)
	if sel < 0 || sel >= len(order) {
		return -1
	}
	return order[sel]
}

func (g *Grid) currentDataRowPeek(src *Source) int {
	sel := g.selRowPeek()
	order := g.ViewOrder(src)
	if sel < 0 || sel >= len(order) {
		return -1
	}
	return order[sel]
}

// panelsView shows the panel chosen at the grid's right; maximized, it
// takes the grid's place.
func (g *Grid) panelsView(a Host, src *Source) {
	// The edge comes before the panel it sizes, between it and the grid.
	ui.Show(func() bool { return !g.panelMax.Get() }, func() {
		g.panelEdge(a)
	})

	col := ui.Column().Style(s.Dynamic(func() s.Attr {
		if g.panelMax.Get() {
			return s.Of(s.Grow(1), s.MinWidth(0))
		}
		return s.Width(cmp.Or(a.Layout().GridPanelWidth.Get(), panelWidth))
	}))
	col.Children(func() {
		ui.Row().Style(s.Padding(widgets.PadBarY, widgets.PadBarX), s.Gap(widgets.Space(widgets.SpaceXS)), s.NoShrink(true), s.Align(s.Center), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			panelName := ui.NewSignal(panelNames[g.panel.Peek()])
			ui.Watch(g.panel.Get, func(i, _ int) {
				if i >= 0 && i < len(panelNames) {
					panelName.Set(panelNames[i])
				}
			})
			ui.Select(panelName, panelNames).Label("Panel").Style(s.Grow(1)).OnChange(func() {
				if i := slices.Index(panelNames, panelName.Peek()); i >= 0 {
					g.panel.Set(i)
				}
			})
			ui.DynamicOn(g.panelMax.Get, func(maxed bool) {
				label := "Maximize the panel"
				if maxed {
					label = "Restore the panel"
				}
				widgets.IconButton(widgets.IconColumns, label).OnClick(func() {
					g.panelMax.Set(!g.panelMax.Peek())
				})
			})
			widgets.IconButton(widgets.IconX, "Close the panels").
				Tooltip(keymap.HintFn("Close the panels", keymap.ValuePanel)).
				OnClick(func() {
					g.ShowValue.Set(false)
				})
		})
		ui.DynamicOn(g.panel.Get, func(panel int) {
			switch panel {
			case 0:
				g.valuePanel(a, src)
			case 1:
				g.calcPanel(src)
			case 2:
				g.profilePanel(a, src)
			case 3:
				g.metadataPanel(src)
			case 4:
				g.groupingPanel(a, src)
			case 5:
				g.referencesPanel(a, src)
			}
		})
	})
}

// The panel's width: as it starts, and the least and the most a drag
// gives it, the most leaving the grid this much.
const (
	panelWidth    = 360
	panelMinWidth = 260
	gridMinWidth  = 240
)

// panelEdge is the line between the grid and its panel, dragged to make
// the panel wider or narrower, every grid's alike. A long value, a JSON
// document or a column's profile needs more than the width it starts with,
// a narrow window less.
func (g *Grid) panelEdge(a Host) {
	l := a.Layout()
	edge := ui.Box().Key("panel-edge").Style(s.Width(5), s.Cursor(s.CursorResizeEW)).Label("Panel width").Tooltip("Drag to resize the panel")
	var hovered, dragging bool
	var startWinX, startW, avail float32
	edge.OnHover(func(in bool) {
		hovered = in
		edge.Repaint()
	})
	edge.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			dragging = true
			startWinX = ev.Window.X
			startW = cmp.Or(l.GridPanelWidth.Peek(), panelWidth)
			// The grid's width as last drawn, and the panel's, are what there
			// is to share.
			avail = g.viewW + startW
			edge.Repaint()
		case ui.PointerMove:
			if !dragging {
				return
			}
			dx := ev.Window.X - startWinX
			most := max(panelMinWidth, avail-gridMinWidth)
			l.GridPanelWidth.Set(min(max(startW-dx, panelMinWidth), most))
		case ui.PointerRelease, ui.PointerCancel:
			if !dragging {
				return
			}
			dragging = false
			edge.Repaint()
		}
	})
	edge.Draw(func(p *ui.Painter, r ui.Rect) {
		line := p.Theme().Border
		if hovered || dragging {
			line = p.Theme().Accent
		}
		p.Fill(ui.Rect{X: r.X + 2, Y: r.Y, W: 1, H: r.H}, line, 0)
	})
}

func (g *Grid) metadataPanel(src *Source) {
	ui.ScrollView().Style(s.Grow(1)).Children(func() {
		ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), s.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
			ui.DynamicOn(g.schemaVer.Get, func(_ uint64) {
				for i, col := range src.Cols {
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
						ui.Text(fmt.Sprint(i+1)).Style(widgets.FontSize(widgets.TextSmall), s.FontFeatures("tnum"), s.TextColor(widgets.MutedColor()), s.Width(24))
						ui.Text(col.Name).Style(s.FontWeight(s.Bold), s.SingleLine(true), s.Shrink(1))
						ui.Text(col.Type).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
						if g.keyCols[i] {
							ui.Icon(widgets.IconKey).Style(s.FontSize(widgets.IconSmall), s.TextColor(s.Palette.Warning))
						}
					})
				}
			})
		})
	})
}

// groups counts the rows read by the values of columns.
func (g *Grid) groups(src *Source, cols []int) []groupRow {
	at := map[string]int{}
	var out []groupRow
	for _, r := range src.Rows {
		key := make([]string, len(cols))
		vals := make([]any, len(cols))
		for i, c := range cols {
			key[i], vals[i] = fmt.Sprintf("%T:%s", r[c], db.Display(r[c])), r[c]
		}
		k := strings.Join(key, "\x00")
		if i, ok := at[k]; ok {
			out[i].count++
			continue
		}
		at[k] = len(out)
		out = append(out, groupRow{vals: vals, count: 1})
	}
	slices.SortStableFunc(out, func(x, y groupRow) int { return int(y.count - x.count) })
	return out[:min(len(out), 1000)]
}

// cachedGroups returns the cached group rows for src and g.groupCols,
// recomputing client-side groups only when the source, row count, columns,
// or server-grouping mode changes.
func (g *Grid) cachedGroups(src *Source) []groupRow {
	key := groupCacheKey{SourceKey: src.CacheKey(), server: g.groupServer}
	if g.groupRows != nil && slices.Equal(g.groupKeyCols, g.groupCols) {
		if g.groupServer {
			if g.groupKey.SameSchema(key.SourceKey) {
				return g.groupRows
			}
		} else if g.groupKey == key {
			return g.groupRows
		}
	}
	rows := g.groups(src, g.groupCols)
	if rows == nil {
		rows = []groupRow{}
	}
	g.groupRows = rows
	g.groupServer = false
	key.server = false
	g.groupKey = key
	g.groupKeyCols = slices.Clone(g.groupCols)
	return g.groupRows
}

func (g *Grid) groupingPanel(a Host, src *Source) {
	ui.Column().Style(s.Grow(1)).Children(func() {
		ui.Row().Style(s.Padding(widgets.PadBarY, widgets.PadBarX), s.Gap(widgets.Space(widgets.SpaceSM)), s.Wrap(true), s.NoShrink(true), s.Align(s.Center), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Text("Group by").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
			ui.DynamicOn(g.schemaVer.Get, func(_ uint64) {
				for i, col := range src.Cols {
					colIdx := i
					widgets.Pill(col.Name, func() bool {
						g.groupVer.Get()
						return slices.Contains(g.groupCols, colIdx)
					}).OnClick(func() {
						if slices.Contains(g.groupCols, colIdx) {
							g.groupCols = slices.DeleteFunc(g.groupCols, func(x int) bool { return x == colIdx })
						} else {
							g.groupCols = append(g.groupCols, colIdx)
						}
						g.groupRows, g.groupServer, g.groupErr = nil, false, ""
						g.groupVer.Set(g.groupVer.Peek() + 1)
					})
				}
			})
		})
		ui.Dynamic(func() {
			g.groupVer.Get()
			g.rowsVer.Get()
			g.editVer.Get()
			if len(g.groupCols) == 0 {
				widgets.EmptyState(widgets.IconTable, "No grouping columns", "Choose the columns to group the rows by.", nil)
				return
			}
			ui.Row().Style(s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM)), s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				label := "Counted in the rows read"
				if g.groupServer {
					label = "Counted on the server, over the whole table"
				}
				ui.Text(label).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Grow(1))
				if g.groupOnServer != nil {
					ui.Button("Group on the Server").OnClick(func() {
						cols := slices.Clone(g.groupCols)
						g.groupOnServer(cols, func(rows []groupRow, err error) {
							if !slices.Equal(g.groupCols, cols) {
								return
							}
							if rows == nil && err == nil {
								rows = []groupRow{}
							}
							g.groupRows, g.groupServer, g.groupErr = rows, err == nil, ""
							g.groupKey = groupCacheKey{SourceKey: src.CacheKey(), server: g.groupServer}
							g.groupKeyCols = cols
							if err != nil {
								g.groupErr = err.Error()
							}
							g.groupVer.Set(g.groupVer.Peek() + 1)
						})
					})
				}
			})
			rows := g.cachedGroups(src)
			if g.groupErr != "" {
				widgets.FormError(g.groupErr).Style(s.Padding(widgets.Pad(widgets.SpaceSM))).Selectable()
			}
			idxs := make([]int, len(rows))
			for i := range idxs {
				idxs[i] = i
			}
			ui.List(idxs, func(i int) int { return i }, func(i int, _ ui.ListRow) {
				gr := rows[i]
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						a.TrackSettings()
						parts := make([]string, len(gr.vals))
						for j, v := range gr.vals {
							if v != nil && j < len(g.groupCols) && g.isMasked(g.groupCols[j]) {
								parts[j] = MaskedText
							} else if j < len(g.groupCols) {
								parts[j] = cellText(g.formatCell(a, src, g.groupCols[j], v), 40)
							} else {
								parts[j] = cellText(a.Settings().ViewFormat.Format(v), 40)
							}
						}
						return strings.Join(parts, " · ")
					}).Style(s.SingleLine(true), s.Grow(1), s.Shrink(1))
					ui.Text(fmt.Sprint(gr.count)).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
				})
			}).Style(s.Grow(1)).Label("Groups")
		})
	})
}

func (g *Grid) referencesPanel(a Host, src *Source) {
	c := ui.Current()
	loadFor := func(row int) {
		if g.referencesOf == nil || row < 0 || g.refsRow == row {
			return
		}
		g.refsRow, g.refsShown, g.refsErr, g.refsLoading = row, nil, "", true
		g.refsVer.Set(g.refsVer.Peek() + 1)
		g.referencesOf(row, func(refs []refRows, err error) {
			if g.refsRow != row {
				return
			}
			g.refsShown, g.refsLoading = refs, false
			if err != nil {
				g.refsErr = err.Error()
			}
			g.refsVer.Set(g.refsVer.Peek() + 1)
		})
	}
	ui.Watch(func() int { return g.currentDataRow(src) }, func(row, _ int) {
		loadFor(row)
	})
	if row := g.currentDataRowPeek(src); g.referencesOf != nil && row >= 0 && g.refsRow != row {
		c.Post(func() { loadFor(g.currentDataRowPeek(src)) })
	}

	ui.Dynamic(func() {
		if g.referencesOf == nil {
			widgets.EmptyState(widgets.IconTable, "No table open", "Open a table to see the rows of other tables that refer to its rows.", nil)
			return
		}
		row := g.currentDataRow(src)
		if row < 0 {
			widgets.EmptyState(widgets.IconTable, "No row chosen", "Choose a row.", nil)
			return
		}
		g.refsVer.Get()
		if g.refsLoading || g.refsRow != row {
			return
		}
		if g.refsErr != "" {
			widgets.FormError(g.refsErr).Style(s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD))).Selectable()
			return
		}
		if len(g.refsShown) == 0 {
			widgets.EmptyState(widgets.IconTable, "No references", "No table refers to this row.", nil)
			return
		}
		ui.ScrollView().Style(s.Grow(1)).Children(func() {
			ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
				for _, r := range g.refsShown {
					ref := r
					ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
						ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
							widgets.SectionHeading(fmt.Sprintf("%s (%d rows)", ref.title, len(ref.rows)), widgets.HeadingSection).Style(s.Grow(1), s.Shrink(1))
							ui.Link("Open", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(func() {
								ref.open()
							})
						})
						sub := Source{Rows: ref.rows}
						for _, name := range ref.cols {
							sub.Cols = append(sub.Cols, db.ColumnInfo{Name: name})
						}
						mini := NewGrid()
						text := mini.plainText(a, &sub, mini.ViewOrder(&sub), 50)
						ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX)).Children(func() {
							ui.Text(text).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.NoWrap(true)).Selectable()
						})
					})
				}
			})
		})
	})
}
