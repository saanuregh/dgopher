package chart

import (
	"fmt"
	"math"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The categorical palette of the dataviz reference (validated for color
// vision deficiencies on adjacent pairs, in light and dark), in its fixed
// order: series take slots in order, never cycled.
var (
	seriesLight = []string{"#2a78d6", "#eb6834", "#1baf7a", "#eda100", "#e87ba4", "#008300", "#4a3aa7", "#e34948"}
	seriesDark  = []string{"#3987e5", "#d95926", "#199e70", "#c98500", "#d55181", "#008300", "#9085e9", "#e66767"}
)

func seriesColorFor(dark bool, i int) style.Color {
	if dark {
		return style.Hex(seriesDark[i])
	}
	return style.Hex(seriesLight[i])
}

func seriesColorAttr(c *ui.Context, i int) func() style.Color {
	return func() style.Color {
		return seriesColorFor(c.Theme().Dark, i)
	}
}

// View builds a chart of a result, with its controls.
func View(s *Chart, src *Source) {
	ui.Column().Style(style.Grow(1)).Children(func() {
		Controls(s, src)
		Plot(s, src)
	})
}

type controlsKey struct {
	rev uint64
	x   string
}

// Controls draws the choice of a chart's kind, its x column and its
// series.
func Controls(s *Chart, src *Source) {
	s.ensureCols(src)
	ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(10), style.Wrap(true), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Segmented(s.kind, chartKinds...).Label("Chart type")
		ui.Text("X").Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		ui.Select(s.x, func() []string {
			return lists.Map(src.Cols, func(col db.ColumnInfo) string { return col.Name })
		}).Label("X axis")
		ui.Text("Series").Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		ui.DynamicOn(func() controlsKey {
			return controlsKey{rev: s.rev.Get(), x: s.x.Get()}
		}, func(k controlsKey) {
			numeric := s.numericColumns(src)
			for i, col := range src.Cols {
				if col.Name == k.x || !numeric[i] || i >= len(s.ys) {
					continue
				}
				ui.Checkbox(s.ys[i], col.Name)
			}
		})
	})
}

// Plot draws a chart of a result, with its legend and tooltip, as
// its settings say.
func Plot(s *Chart, src *Source) {
	s.ensureCols(src)
	c := ui.Current()
	ui.Column().Style(style.Grow(1)).Children(func() {
		ui.Dynamic(func() {
			_ = s.rev.Get()
			kind := s.kind.Get()
			xCol := s.x.Get()
			series := s.series()
			if len(series) == 0 {
				ui.Text("Choose a numeric column as a series.").Style(style.TextColor(widgets.MutedColor()), style.Padding(16))
				return
			}
			pts, continuous, timeAxis := s.points(src, series)
			if len(pts) == 0 {
				ui.Text("No rows to chart.").Style(style.TextColor(widgets.MutedColor()), style.Padding(16))
				return
			}
			if len(series) > 1 && kind != chartPie {
				ui.Row().Style(style.Padding(6, 16, 0, 16), style.Gap(14)).Children(func() {
					for j, col := range series {
						ui.Row().Style(style.Gap(6)).Children(func() {
							ui.Box().Style(style.Width(10), style.Height(10), style.Radius(2), style.Background(seriesColorAttr(c, j)))
							ui.Text(src.Cols[col].Name).Style(style.FontSize(widgets.TextSmall))
						})
					}
				})
			}
			if len(src.Rows) > maxChartPoints {
				ui.Textf("Charting the first %d rows.", maxChartPoints).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(4, 16))
			}
			names := lists.Map(series, func(col int) string { return src.Cols[col].Name })
			drawKind := kind
			switch drawKind {
			case chartPie:
				pieView(c, s, src, series[0], pts)
				return
			case chartHistogram:
				if pts = s.histData(pts); len(pts) == 0 {
					ui.Text("No values to count.").Style(style.TextColor(widgets.MutedColor()), style.Padding(16))
					return
				}
				names, drawKind, continuous, timeAxis = []string{"rows of " + names[0]}, chartBar, false, false
			}
			var px, py float32
			var over bool
			plot := ui.Box().Style(style.Grow(1), style.Margin(8, 12, 12, 8)).Role(ui.RoleImage).Label(chartDescription(chartKinds[kind], names, xCol, len(pts)))
			plot.OnPointerMove(func(x, y float32) {
				px, py, over = x, y, true
				plot.Repaint()
			}).OnHover(func(in bool) {
				if !in && over {
					over = false
					plot.Repaint()
				}
			}).Draw(func(p *ui.Painter, r ui.Rect) {
				drawXY(p, r, drawKind, names, pts, continuous, timeAxis, px, py, over)
			})
			ui.Effect(func() {
				_ = widgets.PaletteFor(c)
				plot.Repaint()
			})
		})
	})
}

// chartDescription says what a chart shows, for a screen reader, which
// cannot see it: its kind, its series, along what, of how many points.
func chartDescription(kind string, names []string, x string, points int) string {
	s := fmt.Sprintf("%s chart of %s", kind, strings.Join(names, ", "))
	if x != "" {
		s += " by " + x
	}
	return fmt.Sprintf("%s, %d point%s", s, points, widgets.Plural(points))
}

// pieView draws the shares of one series, the largest seven slices and
// the rest as "Other".
func pieView(c *ui.Context, s *Chart, src *Source, col int, pts []chartPoint) {
	slices, total := s.pieData(pts)
	if len(slices) == 0 {
		ui.Text("A pie needs positive values.").Style(style.TextColor(widgets.MutedColor()), style.Padding(16))
		return
	}
	ui.Row().Style(style.Grow(1), style.Padding(16), style.Gap(24)).Children(func() {
		var parts []string
		for _, sl := range slices {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", sl.label, 100*sl.share))
		}
		desc := "Pie chart of " + src.Cols[col].Name + ": " + strings.Join(parts, ", ")
		ui.Box().Style(style.Grow(1), style.AspectRatio(1), style.MaxWidth(420)).Role(ui.RoleImage).Label(desc).Draw(func(p *ui.Painter, r ui.Rect) {
			th := p.Theme()
			size := min(r.W, r.H)
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			radius := size / 2
			start := -math.Pi / 2
			for i, sl := range slices {
				sweep := sl.share * 2 * math.Pi
				steps := max(2, int(sweep*24))
				wedge := new(ui.Path).MoveTo(cx, cy)
				for k := 0; k <= steps; k++ {
					a := start + sweep*float64(k)/float64(steps)
					wedge.LineTo(cx+radius*float32(math.Cos(a)), cy+radius*float32(math.Sin(a)))
				}
				p.FillPath(wedge.Close(), seriesColorFor(th.Dark, i))
				start += sweep
			}
			// A gap of the surface between the slices.
			start = -math.Pi / 2
			for _, sl := range slices {
				edge := new(ui.Path).MoveTo(cx, cy).LineTo(cx+radius*float32(math.Cos(start)), cy+radius*float32(math.Sin(start)))
				p.StrokePath(edge, 2, th.Background)
				start += sl.share * 2 * math.Pi
			}
			p.Fill(ui.Rect{X: cx - radius*0.55, Y: cy - radius*0.55, W: radius * 1.1, H: radius * 1.1}, th.Background, radius*0.55)
			if center := fmtNumber(total); center != "" {
				drawText(p, cx-30, cy-8, center, 14, th.Text)
			}
		})
		ui.Column().Style(style.Gap(8)).Children(func() {
			ui.Text(src.Cols[col].Name).Style(style.FontWeight(style.Bold))
			for i, sl := range slices {
				ui.Row().Style(style.Gap(8)).Children(func() {
					ui.Box().Style(style.Width(10), style.Height(10), style.Radius(2), style.Background(seriesColorAttr(c, i)))
					ui.Text(sl.label).Style(style.FontSize(widgets.TextBody), style.SingleLine(true), style.MaxWidth(200))
					val := fmt.Sprintf("%.1f%%", sl.share*100)
					if num := fmtNumber(sl.v); num != "" {
						val = num + " · " + val
					}
					ui.Text(val).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				})
			}
		})
	})
}
