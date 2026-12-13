package dataview

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"dgopher/internal/keymap"
	"dgopher/internal/lists"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// gridPresent holds the grid's presentation mode (grid, record, or text)
// and per-presentation view state.
type gridPresent struct {
	// mode is the presentation: viewGrid, viewRecord or viewText; recList
	// and recRow are the record's list and its chosen field, text the
	// text view's, for textKey.
	mode    int
	recList ui.ListState
	recRow  int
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
func (v *Viewer) presentationButtons(c *ui.Context) {
	// One control of four choices, on a track as a segmented control's:
	// apart, they read as four unrelated tools.
	ui.Row(c.Key("presentation")).Gap(1).Padding(1).Radius(widgets.RadiusMedium).Background(c.Theme().Surface).AlignItems(ui.Center).Label("Show the rows as").Children(func() {
		for _, p := range []struct {
			mode       int
			icon       *ui.SVG
			label, tip string
		}{
			{viewGrid, widgets.IconTable, "Grid", "Grid: the rows as a table"},
			{viewRecord, widgets.IconFile, "Record", "Record: the chosen row as fields (Tab)"},
			{viewText, widgets.IconCode, "Text", keymap.Hint("Text: the rows as plain text", keymap.NextPresentation)},
		} {
			if widgets.ToggleIconButton(c, p.icon, p.label, !v.showChart && v.grid.mode == p.mode).Tooltip(p.tip).Clicked() {
				v.grid.mode, v.showChart = p.mode, false
			}
		}
		if widgets.ToggleIconButton(c, widgets.IconChart, "Chart", v.showChart).Tooltip(keymap.Hint("Chart: the rows drawn", keymap.ToggleChart)).Clicked() {
			v.showChart = !v.showChart
		}
	})
}

// tableView draws the spreadsheet grid presentation and its side panels.
func (g *Grid) tableView(c *ui.Context, a Host, src *Source, order []int, cols []ui.TableColumn, visible []int) ui.Element {
	pal := widgets.PaletteOf(c)
	theme := c.Theme()
	// Rows as dense as a spreadsheet's: the theme's spacing sizes them.
	// Chosen cells tinted, as a spreadsheet's, their values in their own
	// colors: NULL stays NULL-colored, a number a number's.
	dense := widgets.ChosenCells(*theme, theme.Background, pal.CellSelected)
	dense.Spacing = 2.5
	c.SetTheme(&dense)
	// The menu covers the whole cell, its padding too: a row number's
	// is for whole rows.
	g.List.CellMenu = func(m *ui.Menu, r, col int) {
		switch {
		case r >= len(order):
		case col == 0:
			g.cellMenu(m, a, src, order[r], wholeRow)
		default:
			g.cellMenu(m, a, src, order[r], visible[col-1])
		}
	}
	table := ui.Table(c, &g.List, cols, len(order), func(r, col int) {
		if r >= len(order) {
			return
		}
		data := order[r]
		if col == 0 {
			g.rowNumberCell(c, pal, theme, src, r, data)
			return
		}
		g.cell(c, a, src, data, visible[col-1])
	}).Grow(1).Label("Results").Draw(func(_ *ui.Painter, r ui.Rect) { g.viewW = r.W }).
		FontSize(widgets.TextSmall) // the header's, a step under the cells', which set their own
	c.SetTheme(theme)
	if len(order) == 0 && !g.reading {
		g.emptyView(c)
	}
	if g.keysBack && g.List.Focus(c) {
		g.keysBack = false
	}
	if table.Changed() {
		g.selGen++
	}
	// The table moves the chosen cell's column with clicks and keys.
	if col, ok := colIndex(g.List.Cells.Cursor, len(src.Cols)); ok {
		g.selCol = col
	}
	if g.ShowValue {
		g.panelsView(c, a, src, order)
	}
	return table
}

func (g *Grid) rowNumberCell(c *ui.Context, pal *widgets.Palette, theme *ui.Theme, src *Source, r, data int) {
	numColor := pal.Muted
	if g.List.CellSelected(r, 0) {
		numColor = theme.Text
	}
	num := ui.Text(c, strconv.Itoa(r+1)).FontSize(widgets.TextMeta).FontFeatures("tnum").TextColor(numColor).SingleLine()
	if g.edits != nil {
		switch {
		case data >= len(src.Rows):
			num.Background(pal.Inserted)
		case g.edits.deleted[data]:
			num.Background(pal.Deleted)
		}
	}
}

// recordView shows the chosen row as a list of its fields, editable as the
// grid is.
func (g *Grid) recordView(c *ui.Context, a Host, src *Source, order []int) {
	pal := widgets.PaletteOf(c)
	if g.SelRow < 0 && len(order) > 0 {
		g.SelRow = 0
	}
	if g.SelRow < 0 || g.SelRow >= len(order) {
		ui.Text(c, "No row to show.").TextColor(pal.Muted).Padding(12)
		return
	}
	data := order[g.SelRow]
	var fields []int
	for i := range src.Cols {
		if !g.hidden[i] {
			fields = append(fields, i)
		}
	}
	ui.Column(c).Grow(1).Children(func() {
		widgets.Bar(c, "Record", func() {
			if widgets.Clicked(widgets.IconButton(c, widgets.IconPrev, "Previous row"), widgets.When(g.SelRow == 0, "This is the first row")) {
				g.SelRow--
			}
			ui.Text(c, "Row "+strconv.Itoa(g.SelRow+1)+" of "+strconv.Itoa(len(order))).FontSize(widgets.TextSmall).TextColor(pal.Muted)
			if widgets.Clicked(widgets.IconButton(c, widgets.IconNext, "Next row"), widgets.When(g.SelRow >= len(order)-1, "This is the last row")) {
				g.SelRow++
			}
		})
		g.recList.Selected = &g.recRow
		cols := []ui.TableColumn{{Title: "Field", ID: "field", Width: 200}, {Title: "Value", ID: "value"}}
		g.recList.CellMenu = func(m *ui.Menu, r, col int) {
			if col == 1 && r < len(fields) {
				g.cellMenu(m, a, src, data, fields[r])
			}
		}
		list := ui.Table(c, &g.recList, cols, len(fields), func(r, col int) {
			field := fields[r]
			if col == 0 {
				ui.Text(c, src.Cols[field].Name).FontSize(widgets.TextBody).Bold().SingleLine()
				return
			}
			g.cell(c, a, src, data, field)
		}).Grow(1).Label("Record")
		if g.keysBack && g.recList.Focus(c) {
			g.keysBack = false
		}
		if g.recRow >= 0 && g.recRow < len(fields) && fields[g.recRow] != g.selCol {
			g.setCursorCol(fields[g.recRow])
		}
		if list.Valid() && g.recList.Shortcut(c, 0, ui.KeyTab) {
			g.mode, g.keysBack = viewGrid, true
		}
		if g.edits != nil && g.readOnly == "" && (g.recList.Shortcut(c, 0, ui.KeyF2) || list.Submitted()) && g.recRow >= 0 {
			g.startEdit(src, data, fields[g.recRow])
		}
	})
}

// textView shows the rows as aligned plain text, as psql prints them.
func (g *Grid) textView(c *ui.Context, a Host, src *Source, order []int) {
	pal := widgets.PaletteOf(c)
	key := textCacheKey{orderGen: g.orderGen, rows: len(order)}
	if key != g.textKey {
		g.textKey, g.text = key, g.plainText(a, src, order, 5000)
	}
	ui.ScrollBoth(c).Grow(1).Background(pal.EditorBg).Children(func() {
		ui.Text(c, g.text).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Padding(10, 12).Selectable().NoWrap()
	})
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
			s := cellText(a.Settings().ViewFormat.Format(v), 60)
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
