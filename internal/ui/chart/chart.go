package chart

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// The categorical palette of the dataviz reference (validated for color
// vision deficiencies on adjacent pairs, in light and dark), in its fixed
// order: series take slots in order, never cycled.
var (
	seriesLight = []string{"#2a78d6", "#eb6834", "#1baf7a", "#eda100", "#e87ba4", "#008300", "#4a3aa7", "#e34948"}
	seriesDark  = []string{"#3987e5", "#d95926", "#199e70", "#c98500", "#d55181", "#008300", "#9085e9", "#e66767"}
)

func seriesColor(c *ui.Context, i int) ui.Color {
	if c.Theme().Dark {
		return ui.Hex(seriesDark[i])
	}
	return ui.Hex(seriesLight[i])
}

const (
	chartBar = iota
	chartStackedBar
	chartLine
	chartArea
	chartStackedArea
	chartScatter
	chartPie
	chartHistogram
)

var chartKinds = []string{"Bar", "Stacked Bar", "Line", "Area", "Stacked Area", "Scatter", "Pie", "Histogram"}

// Kinds are the kinds a chart draws, by the names Settings takes.
func Kinds() []string { return slices.Clone(chartKinds) }

// stacked reports whether a kind draws its series on top of each other.
func stacked(kind int) bool { return kind == chartStackedBar || kind == chartStackedArea }

// banded reports whether a kind draws a band for each row, whatever the
// x column holds.
func banded(kind int) bool {
	return kind == chartBar || kind == chartStackedBar || kind == chartPie || kind == chartHistogram
}

type chartPointsKey struct {
	SourceKey
	colsOf string
	x      string
	kind   int
}

type pieSlice struct {
	label string
	v     float64
	share float64
}

// Chart is how a result is charted.
type Chart struct {
	kind   int
	x      string // the column along the x axis
	ys     []bool // the columns drawn as series
	colsOf string // the columns the choice was made for
	hover  int    // the point under the pointer, -1 for none

	numericKey    SourceKey
	numericCols   []bool
	ptsKey        chartPointsKey
	ptsSeries     []int
	pts           []chartPoint
	ptsContinuous bool
	ptsTimeAxis   bool
	pieValid      bool
	pieSlices     []pieSlice
	pieTotal      float64
	histValid     bool
	histBins      []chartPoint
}

func (s *Chart) sameCols(cols []db.ColumnInfo) bool {
	rest := s.colsOf
	for _, c := range cols {
		if !strings.HasPrefix(rest, c.Name) {
			return false
		}
		rest = rest[len(c.Name):]
		if len(rest) == 0 || rest[0] != '\x00' {
			return false
		}
		rest = rest[1:]
	}
	return len(rest) == 0
}

func (s *Chart) numericColumns(src *Source) []bool {
	key := src.CacheKey()
	if s.numericKey == key {
		return s.numericCols
	}
	out := make([]bool, len(src.Cols))
	for i := range src.Cols {
		out[i] = src.ColumnIsNumeric(i, true)
	}
	s.numericKey = key
	s.numericCols = out
	return out
}

func columnsKey(cols []db.ColumnInfo) string {
	var b strings.Builder
	for _, c := range cols {
		b.WriteString(c.Name + "\x00")
	}
	return b.String()
}

func isTimeType(t string) bool {
	t = strings.ToUpper(t)
	return strings.Contains(t, "DATE") || strings.Contains(t, "TIME")
}

// detect picks the axes: a time column, else the first column of text,
// along x; the numbers as series.
func (s *Chart) detect(src *Source) {
	s.colsOf = columnsKey(src.Cols)
	s.ys = make([]bool, len(src.Cols))
	s.x, s.hover = "", -1
	s.ptsKey = chartPointsKey{}
	s.pieValid, s.histValid = false, false
	numeric := s.numericColumns(src)
	if i := slices.IndexFunc(src.Cols, func(c db.ColumnInfo) bool { return isTimeType(c.Type) }); i >= 0 {
		s.x = src.Cols[i].Name
	}
	if s.x == "" {
		for i, c := range src.Cols {
			if !numeric[i] {
				s.x = c.Name
				break
			}
		}
	}
	if s.x == "" && len(src.Cols) > 0 {
		s.x = src.Cols[0].Name
	}
	n := 0
	for i, c := range src.Cols {
		if c.Name != s.x && numeric[i] && n < 4 {
			s.ys[i] = true
			n++
		}
	}
	s.kind = chartBar
	if x := s.xIndex(src); x >= 0 && isTimeType(src.Cols[x].Type) {
		s.kind = chartLine
	}
}

func (s *Chart) xIndex(src *Source) int {
	return slices.IndexFunc(src.Cols, func(c db.ColumnInfo) bool { return c.Name == s.x })
}

// series lists the columns charted, in order, up to the kind's limit.
func (s *Chart) series() []int {
	limit := 8
	switch s.kind {
	case chartScatter:
		limit = 3 // the slots that stay apart whatever pair sits together
	case chartPie, chartHistogram:
		limit = 1
	}
	var out []int
	for i, on := range s.ys {
		if on && len(out) < limit {
			out = append(out, i)
		}
	}
	return out
}

// chartPoint is a row as the chart reads it.
type chartPoint struct {
	label string
	x     float64 // time or number, for continuous axes
	ys    []float64
	ok    []bool
}

const maxChartPoints = 5000

func (s *Chart) points(src *Source, series []int) (pts []chartPoint, continuous, timeAxis bool) {
	key := chartPointsKey{
		SourceKey: src.CacheKey(),
		colsOf:    s.colsOf,
		x:         s.x,
		kind:      s.kind,
	}
	if s.ptsKey == key && slices.Equal(s.ptsSeries, series) {
		return s.pts, s.ptsContinuous, s.ptsTimeAxis
	}
	s.ptsKey = key
	s.ptsSeries = slices.Clone(series)
	s.pieValid, s.histValid = false, false

	xi := s.xIndex(src)
	if xi < 0 {
		s.pts, s.ptsContinuous, s.ptsTimeAxis = nil, false, false
		return nil, false, false
	}
	numeric := s.numericColumns(src)
	timeAxis = isTimeType(src.Cols[xi].Type)
	continuous = !banded(s.kind) && (timeAxis || (xi < len(numeric) && numeric[xi]))
	for _, row := range src.Rows {
		if len(pts) == maxChartPoints {
			break
		}
		p := chartPoint{label: CellText(db.Display(row[xi]), 40), ys: make([]float64, len(series)), ok: make([]bool, len(series))}
		if continuous {
			switch v := row[xi].(type) {
			case time.Time:
				p.x = float64(v.UnixMilli())
			default:
				f, ok := chartFloat(v)
				if !ok && timeAxis {
					if tm, err := time.Parse("2006-01-02 15:04:05", db.Display(v)); err == nil {
						f, ok = float64(tm.UnixMilli()), true
					} else if tm, err := time.Parse("2006-01-02", db.Display(v)); err == nil {
						f, ok = float64(tm.UnixMilli()), true
					}
				}
				if !ok {
					continue
				}
				p.x = f
			}
		}
		for j, col := range series {
			p.ys[j], p.ok[j] = chartFloat(row[col])
		}
		pts = append(pts, p)
	}
	if continuous {
		sort.SliceStable(pts, func(i, j int) bool { return pts[i].x < pts[j].x })
	}
	s.pts, s.ptsContinuous, s.ptsTimeAxis = pts, continuous, timeAxis
	return pts, continuous, timeAxis
}

// chartFloat is a value's place on an axis: none for NaN and ±Inf, which
// have none.
func chartFloat(v any) (float64, bool) {
	f, ok := db.Float(v)
	return f, ok && !math.IsNaN(f) && !math.IsInf(f, 0)
}

// View builds a chart of a result, with its controls.
func View(c *ui.Context, s *Chart, src *Source) {
	ui.Column(c).Grow(1).Children(func() {
		Controls(c, s, src)
		Plot(c, s, src)
	})
}

// Controls draws the choice of a chart's kind, its x column and its
// series.
func Controls(c *ui.Context, s *Chart, src *Source) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	if !s.sameCols(src.Cols) {
		s.detect(src)
	}
	numeric := s.numericColumns(src)
	names := lists.Map(src.Cols, func(col db.ColumnInfo) string { return col.Name })
	ui.Row(c).Padding(widgets.PadBarY, widgets.PadBarX).Gap(10).Wrap().BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
		if ui.Segmented(c, &s.kind, chartKinds...).Label("Chart type").Changed() {
			s.hover = -1
		}
		ui.Text(c, "X").FontSize(widgets.TextSmall).TextColor(pal.Muted)
		ui.Select(c, &s.x, names).Label("X axis")
		ui.Text(c, "Series").FontSize(widgets.TextSmall).TextColor(pal.Muted)
		for i, col := range src.Cols {
			if col.Name == s.x || !numeric[i] {
				continue
			}
			ui.Checkbox(c, &s.ys[i], col.Name)
		}
	})
}

// Plot draws a chart of a result, with its legend and tooltip, as
// its settings say.
func Plot(c *ui.Context, s *Chart, src *Source) {
	pal := widgets.PaletteOf(c)
	if !s.sameCols(src.Cols) {
		s.detect(src)
	}
	series := s.series()
	ui.Column(c).Grow(1).Children(func() {
		if len(series) == 0 {
			ui.Text(c, "Choose a numeric column as a series.").TextColor(pal.Muted).Padding(16)
			return
		}
		pts, continuous, timeAxis := s.points(src, series)
		if len(pts) == 0 {
			ui.Text(c, "No rows to chart.").TextColor(pal.Muted).Padding(16)
			return
		}
		if len(series) > 1 && s.kind != chartPie {
			ui.Row(c).Padding(6, 16, 0, 16).Gap(14).Children(func() {
				for j, col := range series {
					ui.Row(c).Gap(6).Children(func() {
						ui.Box(c).Size(10, 10).Radius(2).Background(seriesColor(c, j))
						ui.Text(c, src.Cols[col].Name).FontSize(widgets.TextSmall)
					})
				}
			})
		}
		if len(src.Rows) > maxChartPoints {
			ui.Text(c, fmt.Sprintf("Charting the first %d rows.", maxChartPoints)).FontSize(widgets.TextSmall).TextColor(pal.Muted).Padding(4, 16)
		}
		names := lists.Map(series, func(col int) string { return src.Cols[col].Name })
		kind := s.kind
		switch kind {
		case chartPie:
			pieView(c, s, src, series[0], pts)
			return
		case chartHistogram:
			if pts = s.histData(pts); len(pts) == 0 {
				ui.Text(c, "No values to count.").TextColor(pal.Muted).Padding(16)
				return
			}
			names, kind, continuous, timeAxis = []string{"rows of " + names[0]}, chartBar, false, false
		}
		plot := ui.Box(c).Grow(1).Margin(8, 12, 12, 8).Role(ui.RoleImage).Label(chartDescription(chartKinds[s.kind], names, s.x, len(pts)))
		px, py, over := plot.PointerPosition()
		plot.Draw(func(p *ui.Painter, r ui.Rect) {
			drawXY(c, p, r, kind, names, pts, continuous, timeAxis, px, py, over)
		})
	})
}

func (s *Chart) histData(pts []chartPoint) []chartPoint {
	if s.histValid {
		return s.histBins
	}
	s.histBins = histogramBins(pts)
	s.histValid = true
	return s.histBins
}

// histogramBins counts the values of a series in about the square root of
// their count of bins, at round bounds: a point for each bin.
func histogramBins(pts []chartPoint) []chartPoint {
	var values []float64
	for _, pt := range pts {
		if pt.ok[0] {
			values = append(values, pt.ys[0])
		}
	}
	if len(values) == 0 {
		return nil
	}
	lo, hi := slices.Min(values), slices.Max(values)
	edges := niceTicks(lo, hi, min(max(int(math.Sqrt(float64(len(values)))), 5), 40))
	if edges[len(edges)-1] <= hi {
		step := (edges[1]/2 - edges[0]/2) * 2
		next := edges[len(edges)-1] + step
		if !math.IsInf(next, 0) && !math.IsNaN(next) && next > edges[len(edges)-1] {
			edges = append(edges, next)
		}
	}
	out := make([]chartPoint, len(edges)-1)
	for i := range out {
		out[i] = chartPoint{label: fmtNumber(edges[i]) + " – " + fmtNumber(edges[i+1]), ys: []float64{0}, ok: []bool{true}}
	}
	for _, v := range values {
		// The bin whose lower bound is the last at or below v.
		i := sort.SearchFloat64s(edges, v)
		if i == len(edges) || edges[i] > v {
			i--
		}
		out[min(max(i, 0), len(out)-1)].ys[0]++
	}
	return out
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

func (s *Chart) pieData(pts []chartPoint) ([]pieSlice, float64) {
	if s.pieValid {
		return s.pieSlices, s.pieTotal
	}
	var out []pieSlice
	total := 0.0
	for _, pt := range pts {
		if pt.ok[0] && pt.ys[0] > 0 {
			out = append(out, pieSlice{label: pt.label, v: pt.ys[0]})
			total += pt.ys[0]
		}
	}
	if len(out) > 0 {
		sort.SliceStable(out, func(i, j int) bool { return out[i].v > out[j].v })
		// Scale by the largest value so shares stay finite even if the sum
		// overflows float64.
		maxV := out[0].v
		scaledTotal := 0.0
		for i := range out {
			out[i].share = out[i].v / maxV
			scaledTotal += out[i].share
		}
		if len(out) > 8 {
			other, otherShare := 0.0, 0.0
			for _, sl := range out[7:] {
				other += sl.v
				otherShare += sl.share
			}
			out = append(out[:7], pieSlice{label: "Other", v: other, share: otherShare})
		}
		for i := range out {
			out[i].share /= scaledTotal
		}
	}
	s.pieSlices, s.pieTotal, s.pieValid = out, total, true
	return out, total
}

// pieView draws the shares of one series, the largest seven slices and
// the rest as "Other".
func pieView(c *ui.Context, s *Chart, src *Source, col int, pts []chartPoint) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	slices, total := s.pieData(pts)
	if len(slices) == 0 {
		ui.Text(c, "A pie needs positive values.").TextColor(pal.Muted).Padding(16)
		return
	}
	ui.Row(c).Grow(1).Padding(16).Gap(24).Children(func() {
		var parts []string
		for _, sl := range slices {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", sl.label, 100*sl.share))
		}
		desc := "Pie chart of " + src.Cols[col].Name + ": " + strings.Join(parts, ", ")
		ui.Box(c).Grow(1).AspectRatio(1).MaxWidth(420).Role(ui.RoleImage).Label(desc).Draw(func(p *ui.Painter, r ui.Rect) {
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
				p.FillPath(wedge.Close(), seriesColor(c, i))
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
				p.Text(cx-30, cy-8, center, 14, th.Text)
			}
		})
		ui.Column(c).Gap(8).Children(func() {
			ui.Text(c, src.Cols[col].Name).Bold()
			for i, sl := range slices {
				ui.Row(c).Gap(8).Children(func() {
					ui.Box(c).Size(10, 10).Radius(2).Background(seriesColor(c, i))
					ui.Text(c, sl.label).FontSize(widgets.TextBody).SingleLine().MaxWidth(200)
					val := fmt.Sprintf("%.1f%%", sl.share*100)
					if num := fmtNumber(sl.v); num != "" {
						val = num + " · " + val
					}
					ui.Text(c, val).FontSize(widgets.TextSmall).TextColor(pal.Muted)
				})
			}
		})
	})
}

// Settings is how a chart is drawn, as a dashboard keeps it: its
// kind and columns by name, which a result of other rows charts alike.
type Settings struct {
	Kind   string   `json:"kind"`
	X      string   `json:"x,omitempty"`
	Series []string `json:"series,omitempty"`
}

// Settings is how the chart draws a result now.
func (s *Chart) Settings(src *Source) Settings {
	out := Settings{Kind: chartKinds[s.kind], X: s.x}
	for _, i := range s.series() {
		out.Series = append(out.Series, src.Cols[i].Name)
	}
	return out
}

// Use draws a result as settings say, as far as its columns allow: the
// chart otherwise chooses as it does for any result.
func (s *Chart) Use(settings Settings, src *Source) {
	s.detect(src)
	if k := slices.Index(chartKinds, settings.Kind); k >= 0 {
		s.kind = k
	}
	if slices.ContainsFunc(src.Cols, func(c db.ColumnInfo) bool { return c.Name == settings.X }) {
		s.x = settings.X
	}
	if len(settings.Series) > 0 {
		for i, c := range src.Cols {
			s.ys[i] = slices.Contains(settings.Series, c.Name) && c.Name != s.x
		}
	}
}
