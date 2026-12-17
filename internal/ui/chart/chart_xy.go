package chart

import (
	"math"
	"strconv"
	"time"

	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// clampAdd adds two finite values and saturates at ±MaxFloat64 instead of
// overflowing to ±Inf.
func clampAdd(a, b float64) float64 {
	s := a + b
	if math.IsInf(s, 1) {
		return math.MaxFloat64
	}
	if math.IsInf(s, -1) {
		return -math.MaxFloat64
	}
	return s
}

// frac is v's position along [lo, hi], halved first so wide finite ranges
// stay finite and degenerate ranges return 0.5 instead of NaN.
func frac(v, lo, hi float64) float64 {
	span := hi/2 - lo/2
	if span == 0 || math.IsNaN(span) || math.IsInf(span, 0) {
		return 0.5
	}
	f := (v/2 - lo/2) / span
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0.5
	}
	return f
}

// maxTicks bounds the ticks of an axis, whatever its range.
const maxTicks = 64

// niceTicks returns about n round values covering [lo, hi]: at least two,
// at most maxTicks, for any finite range.
func niceTicks(lo, hi float64, n int) []float64 {
	if math.IsNaN(lo) || math.IsNaN(hi) || math.IsInf(lo, 0) || math.IsInf(hi, 0) {
		return []float64{0, 1}
	}
	if lo > hi {
		lo, hi = hi, lo
	}
	if hi == lo {
		if next := lo + 1; !math.IsInf(next, 0) {
			hi = next
		}
	}
	n = min(max(n, 1), maxTicks-3)
	// Halving first keeps the width of the widest ranges finite; the floor
	// keeps a step that float64 can still add to the bounds.
	raw := (hi/2 - lo/2) / float64(n) * 2
	raw = max(raw, max(math.Abs(lo), math.Abs(hi))*1e-12, 1e-300)
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	step := mag
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if raw <= m*mag {
			step = m * mag
			break
		}
	}
	if hi-lo < step {
		if next := lo + step; !math.IsInf(next, 0) {
			hi = next
		}
	}
	// From a tick at or under lo to one at or over hi, so that the axis
	// holds the highest value under a line of its own. Each tick is its
	// index times the step, so that no sum stalls on a large value.
	var out []float64
	first, last := math.Floor(lo/step), math.Ceil(hi/step-0.001)
	for k := first; k <= last && len(out) < maxTicks; k++ {
		v := k * step
		if math.IsInf(v, 0) {
			if k > 0 {
				break
			}
			continue
		}
		out = append(out, v)
	}
	if len(out) < 2 {
		return []float64{lo, hi}
	}
	return out
}

func fmtNumber(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return ""
	}
	short := func(x float64) string {
		return strconv.FormatFloat(math.Round(x*10)/10, 'f', -1, 64)
	}
	a := math.Abs(v)
	switch {
	case a >= 1e9:
		return short(v/1e9) + "B"
	case a >= 1e6:
		return short(v/1e6) + "M"
	case a >= 1e4:
		return short(v/1e3) + "k"
	}
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

func fmtAxisTime(ms float64, span float64) string {
	t := time.UnixMilli(int64(ms))
	switch {
	case span > 2*365*24*3600e3:
		return t.Format("2006")
	case span > 60*24*3600e3:
		return t.Format("Jan 2006")
	case span > 2*24*3600e3:
		return t.Format("Jan 2")
	}
	return t.Format("15:04")
}

// xyPlot is one paint of a chart on x and y axes: its points, the area
// they are drawn in and the scales that place them there.
type xyPlot struct {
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

func drawXY(p *ui.Painter, r ui.Rect, kind int, names []string, pts []chartPoint, continuous, timeAxis bool, px, py float32, over bool, keyHover int) {
	g := &xyPlot{p: p, kind: kind, names: names, pts: pts, continuous: continuous, hover: -1}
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
	tickSize := widgets.FontIn(p.Theme(), widgets.TextMeta)
	widestY := float32(0)
	yLayouts := make([]*ui.TextLayout, len(ticks))
	for i, tv := range ticks {
		l := p.ShapeText(fmtNumber(tv), style.FontSize(tickSize), 0)
		yLayouts[i] = l
		widestY = max(widestY, l.Width)
	}
	left := max(float32(48), widestY+12)
	bottom := max(float32(28), tickSize+16)
	g.plot = ui.Rect{X: r.X + left, Y: r.Y + 8, W: r.W - left - 8, H: r.H - bottom - 8}
	if g.plot.W < 40 || g.plot.H < 40 {
		return
	}
	g.drawAxes(ticks, yLayouts, tickSize, timeAxis)
	if over && px >= left && px <= r.W-8 {
		best := float32(math.MaxFloat32)
		for i := range pts {
			if d := float32(math.Abs(float64(g.xOf(i) - (r.X + px)))); d < best {
				best, g.hover = d, i
			}
		}
	} else if keyHover >= 0 && keyHover < len(pts) {
		g.hover = keyHover
		py = g.plot.Y + g.plot.H/2 - r.Y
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
					sum = clampAdd(sum, pt.ys[j])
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
				up = clampAdd(up, pt.ys[j])
				lo, hi = min(lo, up), max(hi, up)
			case stacked(g.kind):
				down = clampAdd(down, pt.ys[j])
				lo, hi = min(lo, down), max(hi, down)
			default:
				lo, hi = min(lo, pt.ys[j]), max(hi, pt.ys[j])
			}
		}
	}
	ok = !math.IsInf(lo, 0) && !math.IsInf(hi, 0) && !math.IsNaN(lo) && !math.IsNaN(hi)
	return lo, hi, ok
}

func (g *xyPlot) yOf(v float64) float32 {
	return g.plot.Y + g.plot.H - float32(frac(v, g.lo, g.hi))*g.plot.H
}

// xOf is the x position of point i: a band per row for bars and
// categories, else a continuous scale.
func (g *xyPlot) xOf(i int) float32 {
	if g.continuous {
		return g.plot.X + float32(frac(g.pts[i].x, g.xlo, g.xhi))*g.plot.W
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
			sum = clampAdd(sum, g.pts[i].ys[k])
		}
	}
	return sum
}

// drawAxes draws the y ticks' grid lines and labels, sets the x scale and
// draws the x labels, as many as fit, and the zero line.
func (g *xyPlot) drawAxes(ticks []float64, yLayouts []*ui.TextLayout, tickSize float32, timeAxis bool) {
	p, pts, plot := g.p, g.pts, g.plot
	pal := widgets.PaletteIn(p)
	muted := pal.Muted
	for i, tv := range ticks {
		y := g.yOf(tv)
		p.Line(plot.X, y, plot.X+plot.W, y, 1, pal.GridLine)
		if l := yLayouts[i]; l != nil {
			p.Text(l, plot.X-l.Width-8, y-l.Height/2, muted)
		}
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
		lw := p.ShapeText(axisLabel(i), style.FontSize(tickSize), 0).Width
		widest = max(widest, lw)
	}
	labelEvery := max(1, int(math.Ceil(float64(len(pts))*float64(widest+16)/float64(plot.W))))
	if g.continuous && !timeAxis {
		for _, tv := range niceTicks(xlo, xhi, 6) {
			if tv < xlo || tv > xhi {
				continue
			}
			x := plot.X + float32(frac(tv, xlo, xhi))*plot.W
			l := p.ShapeText(fmtNumber(tv), style.FontSize(tickSize), 0)
			p.Text(l, x-l.Width/2, plot.Y+plot.H+8, muted)
		}
	} else {
		for i := 0; i < len(pts); i += labelEvery {
			label := axisLabel(i)
			l := p.ShapeText(label, style.FontSize(tickSize), 0)
			p.Text(l, g.xOf(i)-l.Width/2, plot.Y+plot.H+8, muted)
		}
	}
	p.Line(plot.X, g.yOf(0), plot.X+plot.W, g.yOf(0), 1, muted.Alpha(0.6))
}

// pointColor is series j's colour at point i, faded beside the point
// hovered.
func (g *xyPlot) pointColor(i, j int) style.Color {
	col := seriesColorFor(g.p.Theme().Dark, j)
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
			y0, y1 := g.yOf(b), g.yOf(clampAdd(b, g.pts[i].ys[j]))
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
	dark := p.Theme().Dark
	for j := range g.names {
		col := seriesColorFor(dark, j)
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
				x, y := g.xOf(i), g.yOf(clampAdd(g.base(i, j), v))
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
	th := p.Theme()
	background := th.Background
	for j := range g.names {
		col := seriesColorFor(th.Dark, j)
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
	th := p.Theme()
	muted := widgets.PaletteIn(p).Muted
	hx := g.xOf(g.hover)
	p.Line(hx, plot.Y, hx, plot.Y+plot.H, 1, muted.Alpha(0.7))
	lines := make([]string, 0, len(g.names)+1)
	lines = append(lines, g.pts[g.hover].label)
	colors := make([]style.Color, len(g.names))
	for j, name := range g.names {
		v := "NULL"
		if g.pts[g.hover].ok[j] {
			v = strconv.FormatFloat(g.pts[g.hover].ys[j], 'f', -1, 64)
		} else if stacked(g.kind) {
			v = "NULL, stacked as 0"
		}
		lines = append(lines, name+": "+v)
		colors[j] = seriesColorFor(th.Dark, j)
	}
	drawTooltipCard(p, r, hx, py, lines, colors)
}

// drawTooltipCard measures lines with ShapeText, clamps the card within r,
// and draws it beside (anchorX, r.Y+py) with optional per-value swatches.
func drawTooltipCard(p *ui.Painter, r ui.Rect, anchorX, py float32, lines []string, colors []style.Color) {
	th := p.Theme()
	tipSize := widgets.FontIn(th, widgets.TextSmall)
	layouts := make([]*ui.TextLayout, len(lines))
	tw := float32(0)
	lineH := float32(0)
	for i, line := range lines {
		l := p.ShapeText(line, style.FontSize(tipSize), 0)
		layouts[i] = l
		extra := float32(0)
		if i > 0 && i-1 < len(colors) && colors[i-1].IsSet() {
			extra = 14
		}
		tw = max(tw, l.Width+extra)
		lineH = max(lineH, l.Height)
	}
	lineStep := max(float32(17), lineH+4)
	tw += 20
	th2 := float32(len(lines))*lineStep + 12
	tx := anchorX + 12
	if tx+tw > r.X+r.W {
		tx = anchorX - 12 - tw
	}
	tx = max(r.X+4, tx)
	ty := r.Y + py - th2/2
	ty = max(r.Y, min(ty, r.Y+r.H-th2))
	p.Shadow(ui.Rect{X: tx, Y: ty, W: tw, H: th2}, widgets.RadiusMedium, 0, 2, 8, 0, th.Resolve(style.Palette.Text).Alpha(0.18))
	p.Fill(ui.Rect{X: tx, Y: ty, W: tw, H: th2}, th.Background, widgets.RadiusMedium)
	p.Border(ui.Rect{X: tx, Y: ty, W: tw, H: th2}, th.Border, 1, widgets.RadiusMedium)
	for i, l := range layouts {
		y := ty + 6 + float32(i)*lineStep
		x := tx + 10
		if i > 0 && i-1 < len(colors) && colors[i-1].IsSet() {
			p.Fill(ui.Rect{X: x, Y: y + (lineStep-8)/2 - 1, W: 8, H: 8}, colors[i-1], widgets.RadiusMicro)
			x += 14
		}
		p.Text(l, x, y, th.Text)
	}
}
