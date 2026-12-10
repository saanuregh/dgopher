package dataview

import (
	"math"
	"strconv"

	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// xyPlot is one paint of a chart on x and y axes: its points, the area
// they are drawn in and the scales that place them there.
type xyPlot struct {
	c          *ui.Context
	p          *ui.Painter
	kind       int
	names      []string
	pts        []chartPoint
	continuous bool
	// below is, for a stacked area, the side of zero each series stacks on.
	below    []bool
	plot     ui.Rect
	lo, hi   float64
	xlo, xhi float64
	band     float32
	hover    int // the point nearest the pointer, -1 for none
}

func drawXY(c *ui.Context, p *ui.Painter, r ui.Rect, kind int, names []string, pts []chartPoint, continuous, timeAxis bool, px, py float32, over bool) {
	g := &xyPlot{c: c, p: p, kind: kind, names: names, pts: pts, continuous: continuous, hover: -1}
	g.below = stackSides(kind, names, pts)
	lo, hi, ok := g.yRange()
	if !ok {
		return
	}
	if kind != chartLine && kind != chartScatter {
		lo, hi = min(lo, 0), max(hi, 0)
	}
	ticks := niceTicks(lo, hi, 5)
	g.lo, g.hi = min(lo, ticks[0]), max(hi, ticks[len(ticks)-1])
	left, bottom := float32(56), float32(28)
	g.plot = ui.Rect{X: r.X + left, Y: r.Y + 8, W: r.W - left - 8, H: r.H - bottom - 8}
	if g.plot.W < 40 || g.plot.H < 40 {
		return
	}
	g.drawAxes(r, ticks, timeAxis)
	if over && px >= left && px <= r.W-8 {
		best := float32(math.MaxFloat32)
		for i := range pts {
			if d := float32(math.Abs(float64(g.xOf(i) - (r.X + px)))); d < best {
				best, g.hover = d, i
			}
		}
	}
	switch kind {
	case chartStackedBar:
		g.drawStackedBars()
	case chartArea, chartStackedArea:
		g.drawAreas()
	case chartBar:
		g.drawBars()
	case chartLine, chartScatter:
		g.drawLines()
	}
	if g.hover < 0 {
		return
	}
	g.drawTooltip(r, py)
}

// stackSides is, for a stacked area, whether each series stacks below
// zero. A stacked area keeps each series on one side of zero, as its
// values mostly are, so that it stays one area; a stacked bar stacks each
// value on its own side.
func stackSides(kind int, names []string, pts []chartPoint) []bool {
	below := make([]bool, len(names))
	if kind == chartStackedArea {
		for j := range names {
			sum := 0.0
			for _, pt := range pts {
				if pt.ok[j] {
					sum += pt.ys[j]
				}
			}
			below[j] = sum < 0
		}
	}
	return below
}

// side reports whether the value of series j at point i stacks below zero.
func (g *xyPlot) side(i, j int) bool {
	if g.kind == chartStackedArea {
		return g.below[j]
	}
	return g.pts[i].ys[j] < 0
}

// yRange is the range of the values; of the sums for stacks, positive
// values above zero, negative below. It is not ok without a value.
func (g *xyPlot) yRange() (lo, hi float64, ok bool) {
	lo, hi = math.Inf(1), math.Inf(-1)
	for i, pt := range g.pts {
		up, down := 0.0, 0.0
		for j := range g.names {
			switch {
			case !pt.ok[j]:
			case stacked(g.kind) && !g.side(i, j):
				up += pt.ys[j]
				lo, hi = min(lo, up), max(hi, up)
			case stacked(g.kind):
				down += pt.ys[j]
				lo, hi = min(lo, down), max(hi, down)
			default:
				lo, hi = min(lo, pt.ys[j]), max(hi, pt.ys[j])
			}
		}
	}
	return lo, hi, !math.IsInf(lo, 1)
}

func (g *xyPlot) yOf(v float64) float32 {
	return g.plot.Y + g.plot.H - float32((v-g.lo)/(g.hi-g.lo))*g.plot.H
}

// xOf is the x position of point i: a band per row for bars and
// categories, else a continuous scale.
func (g *xyPlot) xOf(i int) float32 {
	if g.continuous {
		return g.plot.X + float32((g.pts[i].x-g.xlo)/(g.xhi-g.xlo))*g.plot.W
	}
	return g.plot.X + g.band*(float32(i)+0.5)
}

// base is where series j starts in a stack at point i: the sum of those
// before it on its side.
func (g *xyPlot) base(i, j int) float64 {
	if !stacked(g.kind) {
		return 0
	}
	sum := 0.0
	for k := range j {
		if g.pts[i].ok[k] && g.side(i, k) == g.side(i, j) {
			sum += g.pts[i].ys[k]
		}
	}
	return sum
}

// drawAxes draws the y ticks' grid lines and labels, sets the x scale and
// draws the x labels, as many as fit, and the zero line.
func (g *xyPlot) drawAxes(r ui.Rect, ticks []float64, timeAxis bool) {
	p, pts, plot := g.p, g.pts, g.plot
	pal := widgets.PaletteOf(g.c)
	muted := pal.Muted
	for _, tv := range ticks {
		y := g.yOf(tv)
		p.Line(plot.X, y, plot.X+plot.W, y, 1, pal.GridLine)
		p.Text(r.X+4, y-7, fmtNumber(tv), 11, muted)
	}
	g.xlo, g.xhi = 0.0, float64(len(pts)-1)
	if g.continuous {
		g.xlo, g.xhi = pts[0].x, pts[len(pts)-1].x
		if g.xhi == g.xlo {
			g.xhi = g.xlo + 1
		}
	}
	g.band = plot.W / float32(len(pts))
	xlo, xhi := g.xlo, g.xhi
	axisLabel := func(i int) string {
		if timeAxis && g.continuous {
			return fmtAxisTime(pts[i].x, xhi-xlo)
		}
		return widgets.Cut(pts[i].label, 12)
	}
	// The widest of at most some 64 labels, spread along the axis: a long
	// series is not measured whole on every paint.
	widest := float32(0)
	for i := 0; i < len(pts); i += max(1, len(pts)/64) {
		lw, _ := p.MeasureText(0, ui.Span{Text: axisLabel(i), Size: 11})
		widest = max(widest, lw)
	}
	labelEvery := max(1, int(math.Ceil(float64(len(pts))*float64(widest+16)/float64(plot.W))))
	if g.continuous && !timeAxis {
		for _, tv := range niceTicks(xlo, xhi, 6) {
			if tv < xlo || tv > xhi {
				continue
			}
			x := plot.X + float32((tv-xlo)/(xhi-xlo))*plot.W
			p.Text(x-12, plot.Y+plot.H+8, fmtNumber(tv), 11, muted)
		}
	} else {
		for i := 0; i < len(pts); i += labelEvery {
			label := axisLabel(i)
			lw, _ := p.MeasureText(0, ui.Span{Text: label, Size: 11})
			p.Text(g.xOf(i)-lw/2, plot.Y+plot.H+8, label, 11, muted)
		}
	}
	p.Line(plot.X, g.yOf(0), plot.X+plot.W, g.yOf(0), 1, muted.Alpha(0.6))
}

// pointColor is series j's colour at point i, faded beside the point
// hovered.
func (g *xyPlot) pointColor(i, j int) ui.Color {
	col := seriesColor(g.c, j)
	if g.hover >= 0 && g.hover != i {
		col = col.Alpha(0.55)
	}
	return col
}

func (g *xyPlot) drawStackedBars() {
	w := max(1, min(g.band*0.7, 64))
	for i := range g.pts {
		for j := range g.names {
			if !g.pts[i].ok[j] || g.pts[i].ys[j] == 0 {
				continue
			}
			b := g.base(i, j)
			y0, y1 := g.yOf(b), g.yOf(b+g.pts[i].ys[j])
			top, h := min(y0, y1), float32(math.Abs(float64(y1-y0)))
			col := g.pointColor(i, j)
			// A line of the surface between the parts of a stack.
			g.p.Fill(ui.Rect{X: g.xOf(i) - w/2, Y: top, W: w, H: max(1, h-1)}, col, 0)
		}
	}
}

// drawAreas draws each series' area from its base to its values; a NULL
// is zero in a stack, a gap otherwise.
func (g *xyPlot) drawAreas() {
	p, pts := g.p, g.pts
	for j := range g.names {
		col := seriesColor(g.c, j)
		value := func(i int) (float64, bool) {
			if !pts[i].ok[j] {
				return 0, stacked(g.kind)
			}
			return pts[i].ys[j], true
		}
		var run []int
		flush := func() {
			if len(run) == 0 {
				return
			}
			top, area := new(ui.Path), new(ui.Path)
			for k, i := range run {
				v, _ := value(i)
				x, y := g.xOf(i), g.yOf(g.base(i, j)+v)
				if k == 0 {
					top.MoveTo(x, y)
					area.MoveTo(x, y)
				} else {
					top.LineTo(x, y)
					area.LineTo(x, y)
				}
			}
			for k := len(run) - 1; k >= 0; k-- {
				area.LineTo(g.xOf(run[k]), g.yOf(g.base(run[k], j)))
			}
			if stacked(g.kind) {
				p.FillPath(area.Close(), col.Alpha(0.7))
			} else {
				// Fading toward the axis: the line is the value, the fill
				// only its weight.
				p.FillPathGradient(area.Close(), ui.LinearGradient{From: col.Alpha(0.32), To: col.Alpha(0.02), Angle: 180})
			}
			p.StrokePath(top, 2, col)
			run = run[:0]
		}
		for i := range pts {
			if _, ok := value(i); !ok {
				flush()
				continue
			}
			run = append(run, i)
		}
		flush()
	}
}

func (g *xyPlot) drawBars() {
	pts := g.pts
	n := float32(len(g.names))
	w := max(1, min(g.band*0.7/n, 40)) // bars, not slabs, on a wide panel
	gap := float32(2)
	if w < 6 {
		gap = 0
	}
	for i := range pts {
		for j := range g.names {
			if !pts[i].ok[j] {
				continue
			}
			x := g.xOf(i) - w*n/2 + float32(j)*w
			y0, y1 := g.yOf(0), g.yOf(pts[i].ys[j])
			top, h := min(y0, y1), float32(math.Abs(float64(y1-y0)))
			col := g.pointColor(i, j)
			bar := ui.Rect{X: x + gap/2, Y: top, W: max(1, w-gap), H: max(1, h)}
			// Rounded where it ends, square on the axis it stands on.
			rr := min(4, bar.W/2, bar.H)
			ext := bar
			ext.H += rr
			if pts[i].ys[j] < 0 {
				ext.Y -= rr
			}
			g.p.Clip(bar, 0, func() { g.p.Fill(ext, col, rr) })
		}
	}
}

// drawLines draws a line chart's lines and dots, or a scatter's dots.
func (g *xyPlot) drawLines() {
	p, pts := g.p, g.pts
	background := g.c.Theme().Background
	for j := range g.names {
		col := seriesColor(g.c, j)
		if g.kind == chartLine {
			// One path per run of values; a NULL breaks the line.
			var path *ui.Path
			for i := range pts {
				if !pts[i].ok[j] {
					if path != nil {
						p.StrokePath(path, 2, col)
					}
					path = nil
					continue
				}
				x, y := g.xOf(i), g.yOf(pts[i].ys[j])
				if path == nil {
					path = new(ui.Path).MoveTo(x, y)
				} else {
					path.LineTo(x, y)
				}
			}
			if path != nil {
				p.StrokePath(path, 2, col)
			}
		}
		for i := range pts {
			if !pts[i].ok[j] {
				continue
			}
			x, y := g.xOf(i), g.yOf(pts[i].ys[j])
			if g.kind == chartScatter || len(pts) <= 60 {
				d := float32(8)
				if g.kind == chartLine {
					d = 6
				}
				p.Fill(ui.Rect{X: x - d/2 - 1, Y: y - d/2 - 1, W: d + 2, H: d + 2}, background, (d+2)/2)
				p.Fill(ui.Rect{X: x - d/2, Y: y - d/2, W: d, H: d}, col, d/2)
			}
		}
	}
}

// drawTooltip draws the crosshair at the point hovered and the tooltip of
// its values.
func (g *xyPlot) drawTooltip(r ui.Rect, py float32) {
	p, plot := g.p, g.plot
	th := g.c.Theme()
	muted := widgets.PaletteOf(g.c).Muted
	hx := g.xOf(g.hover)
	p.Line(hx, plot.Y, hx, plot.Y+plot.H, 1, muted.Alpha(0.7))
	lines := []string{g.pts[g.hover].label}
	for j, name := range g.names {
		v := "NULL"
		if g.pts[g.hover].ok[j] {
			v = strconv.FormatFloat(g.pts[g.hover].ys[j], 'f', -1, 64)
		} else if stacked(g.kind) {
			v = "NULL, stacked as 0"
		}
		lines = append(lines, name+": "+v)
	}
	tw := float32(0)
	for _, l := range lines {
		tw = max(tw, float32(len([]rune(l)))*6.6)
	}
	tw += 28
	th2 := float32(len(lines))*17 + 12
	tx := hx + 12
	if tx+tw > r.X+r.W {
		tx = hx - 12 - tw
	}
	ty := r.Y + py - th2/2
	ty = max(r.Y, min(ty, r.Y+r.H-th2))
	p.Shadow(ui.Rect{X: tx, Y: ty, W: tw, H: th2}, 6, 0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.18))
	p.Fill(ui.Rect{X: tx, Y: ty, W: tw, H: th2}, th.Background, 6)
	p.Stroke(ui.Rect{X: tx, Y: ty, W: tw, H: th2}, th.Border, 6, 1)
	for i, l := range lines {
		y := ty + 6 + float32(i)*17
		x := tx + 10
		if i > 0 {
			p.Fill(ui.Rect{X: x, Y: y + 4, W: 8, H: 8}, seriesColor(g.c, i-1), 2)
			x += 14
		}
		p.Text(x, y, l, 12, th.Text)
	}
}
