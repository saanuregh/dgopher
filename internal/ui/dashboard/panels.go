package dashboard

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/settings"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// chartView charts a panel's result; its chart's settings, changed while
// the dashboard is edited, are kept.
func (t *Tab) chartView(c *ui.Context, p *Panel, s *panelState) {
	if !s.applied {
		if p.Chart != nil {
			s.chart.Use(*p.Chart, s.src)
		}
		s.applied, s.shown = true, s.chart.Settings(s.src)
	}
	if len(s.src.Rows) == 0 {
		ui.Text(c, "No rows.").FontSize(widgets.TextBody).TextColor(widgets.PaletteOf(c).Muted).Padding(10)
		return
	}
	if !t.editing {
		dataview.ChartPlot(c, &s.chart, s.src)
		return
	}
	dataview.ChartControls(c, &s.chart, s.src)
	dataview.ChartPlot(c, &s.chart, s.src)
	if now := s.chart.Settings(s.src); !chartSettingsEqual(s.shown, now) {
		p.Chart, s.shown = &now, now
		t.save()
	}
}

func chartSettingsEqual(a, b dataview.ChartSettings) bool {
	return a.Kind == b.Kind && a.X == b.X && slices.Equal(a.Series, b.Series)
}

// tableView lists a panel's rows.
func tableView(c *ui.Context, s *panelState) {
	// Read rather than edited: numbers on the right, grouped, so their
	// sizes compare down a column, as a report's.
	cols := make([]ui.TableColumn, len(s.src.Cols))
	numeric := make([]bool, len(s.src.Cols))
	for i, col := range s.src.Cols {
		cols[i] = ui.TableColumn{Title: col.Name}
		for _, r := range s.src.Rows {
			if r[i] != nil {
				numeric[i] = db.IsNumeric(r[i])
				break
			}
		}
		if numeric[i] {
			cols[i].Align, cols[i].Width = ui.End, 110 // by its label, not across the panel
		}
	}
	pal := widgets.PaletteOf(c)
	ui.Table(c, &s.list, cols, len(s.src.Rows), func(row, col int) {
		v := s.src.Rows[row][col]
		switch {
		case v == nil:
			ui.Text(c, "NULL").FontSize(widgets.TextBody).Italic().TextColor(pal.Null).SingleLine()
		case numeric[col] && db.IsNumeric(v):
			text := db.Display(v)
			if groupable(s.src.Cols[col].Name) {
				text = settings.ReadableNumber(text)
			}
			ui.Text(c, text).FontSize(widgets.TextBody).FontFeatures("tnum").SingleLine()
		default:
			ui.Text(c, widgets.OneLine(db.Display(v), 200)).FontSize(widgets.TextBody).SingleLine()
		}
	}).Grow(1).Label("Panel rows").FontSize(widgets.TextSmall)
}

// groupable reports whether a column's numbers read better grouped by
// thousands: not those that name rather than count, as IDs, years and
// codes, which "2,024" would only garble.
func groupable(column string) bool {
	words := strings.FieldsFunc(strings.ToLower(column), func(r rune) bool { return r == '_' || r == ' ' || r == '-' })
	if len(words) == 0 {
		return true
	}
	switch words[len(words)-1] {
	case "id", "year", "zip", "code", "phone", "no":
		return false
	}
	return true
}

// valueView shows a panel's first value, large, under its column's name.
func valueView(c *ui.Context, s *panelState) {
	pal := widgets.PaletteOf(c)
	ui.Column(c).Grow(1).Center().Gap(4).Children(func() {
		if len(s.src.Rows) == 0 || len(s.src.Cols) == 0 {
			ui.Text(c, "No rows.").TextColor(pal.Muted)
			return
		}
		v := s.src.Rows[0][0]
		text := "NULL"
		if v != nil {
			text = db.Display(v)
			if f, err := strconv.ParseFloat(text, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
				text = strconv.FormatFloat(f, 'f', -1, 64)
				if groupable(s.src.Cols[0].Name) {
					text = settings.ReadableNumber(text)
				}
			}
		}
		// A refresh rolls the digits that changed, which says what moved.
		ui.Text(c, widgets.OneLine(text, 40)).FontSize(widgets.TextDisplay).FontWeight(600).LetterSpacing(-0.5).FontFeatures("tnum").SingleLine().
			ContentTransition(ui.ContentTransition{Numeric: true})
		ui.Text(c, s.src.Cols[0].Name).FontSize(widgets.TextSmall).TextColor(pal.Muted)
	})
}
