package chart

import (
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"dgopher/internal/db"

	"github.com/egoist/mygo/ui"
)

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

// Chart is how a result is charted. Its reactive signals initialize lazily on
// first use; call Refresh after mutating a Source's columns or rows.
type Chart struct {
	kind   *ui.Signal[int]
	x      *ui.Signal[string] // the column along the x axis
	ys     []*ui.Signal[bool] // the columns drawn as series
	rev    *ui.Signal[uint64] // bumped on structural or source changes
	colsOf string             // the columns the choice was made for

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
	keyHover      int // keyboard-selected point or slice index (-1 for none)
}

func (s *Chart) init() {
	if s.kind == nil {
		s.kind = ui.NewSignal(0)
		s.x = ui.NewSignal("")
		s.rev = ui.NewSignal[uint64](0)
		s.keyHover = -1
	}
}

func (s *Chart) bump() {
	s.rev.Set(s.rev.Peek() + 1)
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

func (s *Chart) detectValues(src *Source) (colsOf string, kind int, x string, ys []bool) {
	colsOf = columnsKey(src.Cols)
	ys = make([]bool, len(src.Cols))
	numeric := s.numericColumns(src)
	if i := slices.IndexFunc(src.Cols, func(c db.ColumnInfo) bool { return isTimeType(c.Type) }); i >= 0 {
		x = src.Cols[i].Name
	}
	if x == "" {
		for i, c := range src.Cols {
			if !numeric[i] {
				x = c.Name
				break
			}
		}
	}
	if x == "" && len(src.Cols) > 0 {
		x = src.Cols[0].Name
	}
	n := 0
	for i, c := range src.Cols {
		if c.Name != x && numeric[i] && n < 4 {
			ys[i] = true
			n++
		}
	}
	kind = chartBar
	if xi := slices.IndexFunc(src.Cols, func(c db.ColumnInfo) bool { return c.Name == x }); xi >= 0 && isTimeType(src.Cols[xi].Type) {
		kind = chartLine
	}
	return colsOf, kind, x, ys
}

func (s *Chart) applyDetected(colsOf string, kind int, x string, ys []bool) {
	s.colsOf = colsOf
	s.ptsKey = chartPointsKey{}
	s.pieValid, s.histValid = false, false
	// Replace s.ys before writing s.kind or s.x so a synchronous reactive
	// flush triggered by Set never sees stale series indices against new cols.
	s.ys = make([]*ui.Signal[bool], len(ys))
	for i, on := range ys {
		s.ys[i] = ui.NewSignal(on)
	}
	if s.kind == nil {
		s.kind = ui.NewSignal(kind)
		s.x = ui.NewSignal(x)
		s.rev = ui.NewSignal[uint64](0)
	} else {
		s.kind.Set(kind)
		s.x.Set(x)
	}
	s.bump()
}

// detect picks the axes: a time column, else the first column of text,
// along x; the numbers as series.
func (s *Chart) detect(src *Source) {
	colsOf, kind, x, ys := s.detectValues(src)
	s.applyDetected(colsOf, kind, x, ys)
}

// ensureCols initializes signals lazily during view construction without
// writing to existing signals in an owned scope.
func (s *Chart) ensureCols(src *Source) {
	if s.kind != nil && s.sameCols(src.Cols) {
		return
	}
	colsOf, kind, x, ys := s.detectValues(src)
	s.colsOf = colsOf
	s.ptsKey = chartPointsKey{}
	s.pieValid, s.histValid = false, false
	s.kind = ui.NewSignal(kind)
	s.x = ui.NewSignal(x)
	s.rev = ui.NewSignal[uint64](0)
	s.keyHover = -1
	s.ys = make([]*ui.Signal[bool], len(ys))
	for i, on := range ys {
		s.ys[i] = ui.NewSignal(on)
	}
}

// Refresh notifies mounted chart views that src's rows or columns changed,
// re-detecting axes and series when src's columns differ.
func (s *Chart) Refresh(src *Source) {
	if src != nil && !s.sameCols(src.Cols) {
		s.detect(src)
		return
	}
	s.init()
	s.bump()
}

func (s *Chart) xIndex(src *Source) int {
	x := ""
	if s.x != nil {
		x = s.x.Get()
	}
	return slices.IndexFunc(src.Cols, func(c db.ColumnInfo) bool { return c.Name == x })
}

func (s *Chart) seriesLimitFor(kind int) int {
	switch kind {
	case chartScatter:
		return 3 // the slots that stay apart whatever pair sits together
	case chartPie, chartHistogram:
		return 1
	default:
		return 8
	}
}

// seriesLimit returns the maximum number of series drawn by the current chart kind.
func (s *Chart) seriesLimit() int {
	kind := 0
	if s.kind != nil {
		kind = s.kind.Get()
	}
	return s.seriesLimitFor(kind)
}

func (s *Chart) seriesLimitPeek() int {
	kind := 0
	if s.kind != nil {
		kind = s.kind.Peek()
	}
	return s.seriesLimitFor(kind)
}

func (s *Chart) selectedSeriesCount(src *Source) int {
	xName := ""
	if s.x != nil {
		xName = s.x.Get()
	}
	n := 0
	for i, on := range s.ys {
		if src != nil && i < len(src.Cols) && src.Cols[i].Name == xName {
			continue
		}
		if on.Get() {
			n++
		}
	}
	return n
}

func (s *Chart) selectedSeriesCountPeek(src *Source) int {
	xName := ""
	if s.x != nil {
		xName = s.x.Peek()
	}
	n := 0
	for i, on := range s.ys {
		if src != nil && i < len(src.Cols) && src.Cols[i].Name == xName {
			continue
		}
		if on.Peek() {
			n++
		}
	}
	return n
}

// series lists the columns charted, in order, up to the kind's limit.
func (s *Chart) series() []int {
	limit := s.seriesLimit()
	var out []int
	for i, on := range s.ys {
		if on.Get() && len(out) < limit {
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
	kind, x := 0, ""
	if s.kind != nil {
		kind = s.kind.Get()
	}
	if s.x != nil {
		x = s.x.Get()
	}
	key := chartPointsKey{
		SourceKey: src.CacheKey(),
		colsOf:    s.colsOf,
		x:         x,
		kind:      kind,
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
	continuous = !banded(kind) && (timeAxis || (xi < len(numeric) && numeric[xi]))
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

// Settings is how a chart is drawn, as a dashboard keeps it: its
// kind and columns by name, which a result of other rows charts alike.
type Settings struct {
	Kind   string   `json:"kind"`
	X      string   `json:"x,omitempty"`
	Series []string `json:"series,omitempty"`
}

// Settings is how the chart draws a result now. Reads are reactive so ui.Watch
// can follow changes made through Controls.
func (s *Chart) Settings(src *Source) Settings {
	if s.kind == nil && src != nil {
		s.ensureCols(src)
	} else {
		s.init()
	}
	_ = s.rev.Get()
	out := Settings{Kind: chartKinds[s.kind.Get()], X: s.x.Get()}
	for _, i := range s.series() {
		if src != nil && i < len(src.Cols) {
			out.Series = append(out.Series, src.Cols[i].Name)
		}
	}
	return out
}

// Use draws a result as settings say, as far as its columns allow: the
// chart otherwise chooses as it does for any result.
func (s *Chart) Use(settings Settings, src *Source) {
	colsOf, kind, x, ys := s.detectValues(src)
	if k := slices.Index(chartKinds, settings.Kind); k >= 0 {
		kind = k
	}
	if slices.ContainsFunc(src.Cols, func(c db.ColumnInfo) bool { return c.Name == settings.X }) {
		x = settings.X
	}
	if len(settings.Series) > 0 {
		for i, c := range src.Cols {
			ys[i] = slices.Contains(settings.Series, c.Name) && c.Name != x
		}
	}
	s.applyDetected(colsOf, kind, x, ys)
}
