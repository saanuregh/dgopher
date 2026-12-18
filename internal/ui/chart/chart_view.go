package chart

import (
	"fmt"
	"math"
	"slices"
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
	kindLabel := ui.NewSignal(chartKinds[s.kind.Peek()])
	ui.Watch(s.kind.Get, func(k, _ int) {
		if k >= 0 && k < len(chartKinds) && kindLabel.Peek() != chartKinds[k] {
			kindLabel.Set(chartKinds[k])
		}
	})
	ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(widgets.Space(widgets.SpaceMD)), style.Wrap(true), style.NoShrink(true), style.Align(style.Center), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Select(kindLabel, chartKinds).Label("Chart type").OnChange(func() {
			if idx := slices.Index(chartKinds, kindLabel.Peek()); idx >= 0 {
				s.kind.Set(idx)
			}
		})
		ui.Text("X").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		ui.Select(s.x, func() []string {
			return lists.Map(src.Cols, func(col db.ColumnInfo) string { return col.Name })
		}).Label("X axis").OnChange(func() {
			chosen := s.x.Peek()
			for i, col := range src.Cols {
				if col.Name == chosen && i < len(s.ys) && s.ys[i].Peek() {
					s.ys[i].Set(false)
				}
			}
		})
		ui.Text("Series").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		ui.DynamicOn(func() controlsKey {
			return controlsKey{rev: s.rev.Get(), x: s.x.Get()}
		}, func(k controlsKey) {
			numeric := s.numericColumns(src)
			for i, col := range src.Cols {
				if col.Name == k.x || !numeric[i] || i >= len(s.ys) {
					continue
				}
				idx := i
				sig := s.ys[idx]
				cb := ui.Checkbox(sig, col.Name)
				why := func() string {
					if idx >= len(s.ys) || s.ys[idx] != sig {
						return ""
					}
					limit := s.seriesLimit()
					if !sig.Get() && s.selectedSeriesCount(src) >= limit {
						kind := s.kind.Get()
						return fmt.Sprintf("%s charts show at most %d series", chartKinds[kind], limit)
					}
					return ""
				}
				widgets.Unavailable(cb, why)
				cb.OnChange(func() {
					if idx < len(s.ys) && s.ys[idx] == sig && sig.Peek() && s.selectedSeriesCountPeek(src) > s.seriesLimitPeek() {
						sig.Set(false)
					}
				})
			}
		})
		ui.Show(func() bool {
			_ = s.rev.Get()
			return s.selectedSeriesCount(src) > s.seriesLimit()
		}, func() {
			ui.Text(func() string {
				_ = s.rev.Get()
				return fmt.Sprintf("Showing first %d of %d selected series", s.seriesLimit(), s.selectedSeriesCount(src))
			}).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.NoShrink(true))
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
				widgets.EmptyState(widgets.IconChart, "No series selected", "Choose a numeric column as a series.", nil)
				return
			}
			pts, continuous, timeAxis := s.points(src, series)
			if len(pts) == 0 {
				widgets.EmptyState(widgets.IconChart, "No rows to chart", "", nil)
				return
			}
			if len(series) > 1 && kind != chartPie {
				ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceLG, 0)), style.Gap(widgets.Space(widgets.SpaceLG)), style.Wrap(true)).Children(func() {
					for j, col := range series {
						ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
							ui.Box().Style(style.Width(10), style.Height(10), style.Radius(widgets.RadiusMicro), style.Background(seriesColorAttr(c, j)))
							ui.Text(src.Cols[col].Name).Style(widgets.FontSize(widgets.TextSmall))
						})
					}
				})
			}
			if len(src.Rows) > maxChartPoints {
				ui.Textf("Charting the first %d rows.", maxChartPoints).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceLG)))
			}
			names := lists.Map(series, func(col int) string { return src.Cols[col].Name })
			drawKind := kind
			switch drawKind {
			case chartPie:
				pieView(c, s, src, series[0], pts)
				return
			case chartHistogram:
				if pts = s.histData(pts); len(pts) == 0 {
					widgets.EmptyState(widgets.IconChart, "No values to count", "", nil)
					return
				}
				names, drawKind, continuous, timeAxis = []string{"rows of " + names[0]}, chartBar, false, false
			}
			plot := ui.Box().Focusable().Style(style.Grow(1), style.Margin(8, 12, 12, 8)).Role(ui.RoleImage).Label(chartDescription(chartKinds[kind], names, xCol, len(pts)))
			wireChartCanvas(c, s, plot, len(pts), func(p *ui.Painter, r ui.Rect, px, py float32, over bool) {
				drawXY(p, r, drawKind, names, pts, continuous, timeAxis, px, py, over, s.keyHover)
			})
		})
	})
}

// wireChartCanvas attaches pointer hover, Left/Right/Escape keyboard
// navigation, and theme-change repaint to a chart canvas element.
func wireChartCanvas(c *ui.Context, s *Chart, el ui.Element, count int, draw func(p *ui.Painter, r ui.Rect, px, py float32, over bool)) {
	var px, py float32
	var over bool
	s.keyHover = -1
	el.OnPointerMove(func(x, y float32) {
		px, py, over = x, y, true
		s.keyHover = -1
		el.Repaint()
	}).OnHover(func(in bool) {
		if !in && over {
			over = false
			el.Repaint()
		}
	}).OnShortcut(0, ui.KeyRight, func() {
		if count == 0 {
			return
		}
		over = false
		if s.keyHover < 0 {
			s.keyHover = 0
		} else if s.keyHover < count-1 {
			s.keyHover++
		}
		el.Repaint()
	}).OnShortcut(0, ui.KeyLeft, func() {
		if count == 0 {
			return
		}
		over = false
		if s.keyHover < 0 {
			s.keyHover = count - 1
		} else if s.keyHover > 0 {
			s.keyHover--
		}
		el.Repaint()
	}).OnShortcut(0, ui.KeyEscape, func() {
		if s.keyHover >= 0 || over {
			s.keyHover, over = -1, false
			el.Repaint()
		}
	}).Draw(func(p *ui.Painter, r ui.Rect) {
		draw(p, r, px, py, over)
	})
	ui.Effect(func() {
		_ = widgets.PaletteFor(c)
		el.Repaint()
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
	pieSlices, total := s.pieData(pts)
	if len(pieSlices) == 0 {
		widgets.EmptyState(widgets.IconChart, "No positive values", "A pie needs positive values.", nil)
		return
	}
	ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Align(style.Stretch), style.Padding(widgets.Pad(widgets.SpaceLG)), style.Gap(widgets.Space(widgets.SpaceXXL))).Children(func() {
		var parts []string
		for _, sl := range pieSlices {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", sl.label, 100*sl.share))
		}
		desc := "Pie chart of " + src.Cols[col].Name + ": " + strings.Join(parts, ", ")
		pie := ui.Box().Focusable().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.MaxWidth(420), style.Overflow(style.Clip)).Role(ui.RoleImage).Label(desc)
		wireChartCanvas(c, s, pie, len(pieSlices), func(p *ui.Painter, r ui.Rect, px, py float32, over bool) {
			th := p.Theme()
			size := min(r.W, r.H)
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			radius := size / 2
			hover := -1
			if over {
				dx, dy := (r.X+px)-cx, (r.Y+py)-cy
				dist := float32(math.Hypot(float64(dx), float64(dy)))
				if dist >= radius*0.55 && dist <= radius {
					ang := math.Mod(math.Atan2(float64(dy), float64(dx))+math.Pi/2+2*math.Pi, 2*math.Pi)
					acc := 0.0
					for i, sl := range pieSlices {
						acc += sl.share * 2 * math.Pi
						if ang <= acc || i == len(pieSlices)-1 {
							hover = i
							break
						}
					}
				}
			} else if s.keyHover >= 0 && s.keyHover < len(pieSlices) {
				hover = s.keyHover
			}
			start := -math.Pi / 2
			var hoverMid float64
			for i, sl := range pieSlices {
				sweep := sl.share * 2 * math.Pi
				if i == hover {
					hoverMid = start + sweep/2
				}
				steps := max(2, int(sweep*24))
				wedge := new(ui.Path).MoveTo(cx, cy)
				for k := 0; k <= steps; k++ {
					a := start + sweep*float64(k)/float64(steps)
					wedge.LineTo(cx+radius*float32(math.Cos(a)), cy+radius*float32(math.Sin(a)))
				}
				col := seriesColorFor(th.Dark, i)
				if hover >= 0 && hover != i {
					col = col.Alpha(0.55)
				}
				p.FillPath(wedge.Close(), col)
				start += sweep
			}
			// A gap of the surface between the slices.
			start = -math.Pi / 2
			for _, sl := range pieSlices {
				edge := new(ui.Path).MoveTo(cx, cy).LineTo(cx+radius*float32(math.Cos(start)), cy+radius*float32(math.Sin(start)))
				p.StrokePath(edge, 2, th.Background)
				start += sl.share * 2 * math.Pi
			}
			p.Fill(ui.Rect{X: cx - radius*0.55, Y: cy - radius*0.55, W: radius * 1.1, H: radius * 1.1}, th.Background, radius*0.55)
			if center := fmtNumber(total); center != "" {
				l := p.ShapeText(center, style.FontSize(widgets.FontIn(th, widgets.TextTitle)), 0)
				p.Text(l, cx-l.Width/2, cy-l.Height/2, th.Text)
			}
			if hover >= 0 {
				sl := pieSlices[hover]
				val := fmt.Sprintf("%.1f%%", sl.share*100)
				if num := fmtNumber(sl.v); num != "" {
					val = num + " · " + val
				}
				ax, ay := r.X+px, py
				if !over {
					ax = cx + radius*0.78*float32(math.Cos(hoverMid))
					ay = (cy + radius*0.78*float32(math.Sin(hoverMid))) - r.Y
				}
				drawTooltipCard(p, r, ax, ay, []string{sl.label, val}, []style.Color{seriesColorFor(th.Dark, hover)})
			}
		})
		ui.Column().Style(style.Justify(style.Center), style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.Text(src.Cols[col].Name).Style(style.FontWeight(style.Bold))
			for i, sl := range pieSlices {
				ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
					ui.Box().Style(style.Width(10), style.Height(10), style.Radius(widgets.RadiusMicro), style.Background(seriesColorAttr(c, i)))
					ui.Text(sl.label).Style(style.SingleLine(true), style.MaxWidth(200))
					val := fmt.Sprintf("%.1f%%", sl.share*100)
					if num := fmtNumber(sl.v); num != "" {
						val = num + " · " + val
					}
					ui.Text(val).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				})
			}
		})
	})
}
