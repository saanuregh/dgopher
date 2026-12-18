package dashboard

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/settings"
	"dgopher/internal/ui/chart"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// chartView charts a panel's result; its chart's settings, changed while
// the dashboard is edited, are kept.
func (t *Tab) chartView(s *panelState, src *chart.Source) {
	if len(src.Rows) == 0 {
		ui.Text("No rows.").Style(widgets.FontSize(widgets.TextBody), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceMD)))
		return
	}
	ui.Show(t.editing, func() {
		chart.Controls(&s.chart, src)
		ui.WatchFunc(func() chart.Settings {
			return s.chart.Settings(src)
		}, func(now, _ chart.Settings) {
			if !chartSettingsEqual(s.shown, now) {
				if p := t.panelOf(s); p != nil {
					saved := now
					p.Chart, s.shown = &saved, now
					t.save()
				}
			}
		}, chartSettingsEqual)
	})
	chart.Plot(&s.chart, src)
}

func chartSettingsEqual(a, b chart.Settings) bool {
	return a.Kind == b.Kind && a.X == b.X && slices.Equal(a.Series, b.Series)
}

// tableView lists a panel's rows.
func tableView(src *chart.Source) {
	// Read rather than edited: numbers on the right, grouped, so their
	// sizes compare down a column, as a report's.
	cols := make([]ui.TableColumn, len(src.Cols))
	numeric := make([]bool, len(src.Cols))
	for i, col := range src.Cols {
		cols[i] = ui.TableColumn{Title: col.Name}
		for _, r := range src.Rows {
			if r[i] != nil {
				numeric[i] = db.IsNumeric(r[i])
				break
			}
		}
		if numeric[i] {
			cols[i].Align, cols[i].Width = style.End, 110 // by its label, not across the panel
		}
	}
	rows := make([]int, len(src.Rows))
	for i := range rows {
		rows[i] = i
	}
	c := ui.Current()
	nullColor := func() style.Color { return widgets.PaletteFor(c).Null }
	tb := ui.Table(rows, func(i int) int { return i }, cols, func(row, col int) {
		v := src.Rows[row][col]
		switch {
		case v == nil:
			ui.Text("NULL").Style(widgets.FontSize(widgets.TextBody), style.Italic(true), style.TextColor(nullColor), style.SingleLine(true))
		case numeric[col] && db.IsNumeric(v):
			text := db.Display(v)
			if groupable(src.Cols[col].Name) {
				text = settings.ReadableNumber(text)
			}
			ui.Text(text).Style(widgets.FontSize(widgets.TextBody), style.FontFeatures("tnum"), style.SingleLine(true))
		default:
			ui.Text(widgets.OneLine(db.Display(v), 200)).Style(widgets.FontSize(widgets.TextBody), style.SingleLine(true))
		}
	})
	tb.Style(style.Grow(1), widgets.FontSize(widgets.TextSmall)).Label("Panel rows")
	keymap.InterceptPending(tb.Rows.Element)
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
func valueView(s *panelState) {
	ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
		hasValue := func() bool {
			src := s.src.Get()
			return src != nil && len(src.Rows) > 0 && len(src.Cols) > 0
		}
		ui.Show(hasValue, func() {
			// A refresh rolls the digits that changed, which says what moved.
			ui.Text(func() string {
				src := s.src.Get()
				if src == nil || len(src.Rows) == 0 || len(src.Cols) == 0 {
					return ""
				}
				return formatSingleValue(src)
			}).Style(
				widgets.FontSize(widgets.TextDisplay),
				style.FontWeight(600),
				style.LetterSpacing(-0.5),
				style.FontFeatures("tnum"),
				style.SingleLine(true),
			).ContentTransition(ui.ContentTransition{Numeric: true})
			ui.Text(func() string {
				src := s.src.Get()
				if src == nil || len(src.Cols) == 0 {
					return ""
				}
				return src.Cols[0].Name
			}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		}, func() {
			ui.Text("No rows.").Style(style.TextColor(widgets.MutedColor()))
		})
	})
}

func formatSingleValue(src *chart.Source) string {
	v := src.Rows[0][0]
	text := "NULL"
	if v != nil {
		text = db.Display(v)
		if f, err := strconv.ParseFloat(text, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			text = strconv.FormatFloat(f, 'f', -1, 64)
			if groupable(src.Cols[0].Name) {
				text = settings.ReadableNumber(text)
			}
		}
	}
	return widgets.OneLine(text, 40)
}
