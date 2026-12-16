package chart

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// Ticks come back, a bounded number of them, for any finite range: equal
// bounds, ranges too narrow for float64 to step through, and huge ones.
func TestNiceTicksBoundedForAnyFiniteRange(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		lo, hi float64
	}{
		{0, 0},
		{1e17, 1e17},
		{1e17, 1e17 + 16},
		{-1e300, 1e300},
		{5e-324, 1e-323},
		{-math.MaxFloat64, math.MaxFloat64},
		{math.MaxFloat64, math.MaxFloat64},
		{-math.MaxFloat64, -math.MaxFloat64},
		{0, 100},
	} {
		done := make(chan []float64, 1)
		go func() { done <- niceTicks(c.lo, c.hi, 5) }()
		select {
		case ticks := <-done:
			if len(ticks) < 2 || len(ticks) > maxTicks {
				t.Errorf("[%g, %g]: %d ticks %v", c.lo, c.hi, len(ticks), ticks)
			}
			for _, tv := range ticks {
				if math.IsNaN(tv) || math.IsInf(tv, 0) {
					t.Errorf("[%g, %g]: non-finite tick %v in %v", c.lo, c.hi, tv, ticks)
				}
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("[%g, %g]: niceTicks did not return", c.lo, c.hi)
		}
	}
}

// A chart skips NaN and ±Inf values, which have no place on an axis, and
// draws the rest.
func TestChartIgnoresNonFiniteValues(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	src := &Source{Cols: []db.ColumnInfo{{Name: "x", Type: "FLOAT8"}, {Name: "y", Type: "FLOAT8"}}}
	for i, v := range []float64{math.NaN(), math.Inf(1), 3, math.Inf(-1), 5} {
		src.Rows = append(src.Rows, []any{float64(i), v})
	}
	src.Rows = append(src.Rows, []any{math.NaN(), 7.0})
	for kind, name := range chartKinds {
		t.Run(name, func(t *testing.T) {
			s := Chart{}
			s.detect(src)
			s.kind.Set(kind)
			tt := testutil.NewTester(t, func() {
				View(&s, src)
			}, 600, 300)
			tt.Frame()
		})
	}
	s := Chart{}
	s.detect(src)
	pts, _, _ := s.points(src, s.series())
	for _, p := range pts {
		if math.IsNaN(p.x) || math.IsInf(p.x, 0) {
			t.Errorf("a point at x %v", p.x)
		}
		for j, y := range p.ys {
			if p.ok[j] && (math.IsNaN(y) || math.IsInf(y, 0)) {
				t.Errorf("a value %v kept", y)
			}
		}
	}
}

func hasNonFiniteText(s string) bool {
	low := strings.ToLower(s)
	return strings.Contains(low, "nan") || strings.Contains(low, "inf")
}

// Extreme finite ranges (±1e308, high-ULP equal values [1e17, 1e17], and
// overflowing pie/stack sums) produce no NaN or Inf in bins, coordinates, or
// rendered text.
func TestChartExtremeFiniteRanges(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)

	// fmtNumber never formats NaN or ±Inf as "NaN" / "+InfB".
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got := fmtNumber(v); hasNonFiniteText(got) {
			t.Errorf("fmtNumber(%v) = %q, contains non-finite text", v, got)
		}
	}

	// histogramBins on extreme finite ranges keeps finite bin labels and counts all points.
	for _, vals := range [][]float64{
		{-1e308, 1e308},
		{0, 1e308},
		{1e17, 1e17},
		{-math.MaxFloat64, math.MaxFloat64},
	} {
		var pts []chartPoint
		for _, v := range vals {
			pts = append(pts, chartPoint{ys: []float64{v}, ok: []bool{true}})
		}
		bins := histogramBins(pts)
		if len(bins) == 0 {
			t.Fatalf("histogramBins(%v): no bins", vals)
		}
		total := 0.0
		for _, b := range bins {
			if hasNonFiniteText(b.label) {
				t.Errorf("histogramBins(%v): non-finite bin label %q", vals, b.label)
			}
			total += b.ys[0]
		}
		if total != float64(len(vals)) {
			t.Errorf("histogramBins(%v): counted %v, want %d", vals, total, len(vals))
		}
	}

	// xyPlot yRange, base, xOf, yOf stay finite on stacked overflows, wide ranges,
	// and high-ULP equal ranges.
	for _, kind := range []int{chartStackedBar, chartStackedArea} {
		g := &xyPlot{
			kind:  kind,
			names: []string{"a", "b"},
			pts: []chartPoint{
				{label: "p0", ys: []float64{1e308, 1e308}, ok: []bool{true, true}},
				{label: "p1", ys: []float64{-1e308, -1e308}, ok: []bool{true, true}},
			},
			plot: ui.Rect{X: 56, Y: 8, W: 400, H: 200},
		}
		g.below = stackSides(kind, g.names, g.pts)
		lo, hi, ok := g.yRange()
		if !ok || math.IsNaN(lo) || math.IsInf(lo, 0) || math.IsNaN(hi) || math.IsInf(hi, 0) {
			t.Fatalf("kind %d yRange = (%v, %v, %v), want finite ok", kind, lo, hi, ok)
		}
		g.lo, g.hi = lo, hi
		for _, v := range []float64{-1e308, 0, 1e308} {
			if y := g.yOf(v); math.IsNaN(float64(y)) || math.IsInf(float64(y), 0) {
				t.Errorf("kind %d yOf(%v) = %v", kind, v, y)
			}
		}
	}
	eqPlot := &xyPlot{
		continuous: true,
		pts:        []chartPoint{{x: 1e17, ys: []float64{1e17}, ok: []bool{true}}},
		plot:       ui.Rect{X: 56, Y: 8, W: 400, H: 200},
		lo:         1e17,
		hi:         1e17,
		xlo:        1e17,
		xhi:        1e17,
	}
	if x := eqPlot.xOf(0); math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
		t.Errorf("equal [1e17, 1e17] xOf(0) = %v", x)
	}
	if y := eqPlot.yOf(1e17); math.IsNaN(float64(y)) || math.IsInf(float64(y), 0) {
		t.Errorf("equal [1e17, 1e17] yOf(1e17) = %v", y)
	}

	// pieData computes finite shares in (0, 1] even when total and "Other" overflow.
	var piePts []chartPoint
	for i := range 10 {
		piePts = append(piePts, chartPoint{label: fmt.Sprintf("s%d", i), ys: []float64{1e308}, ok: []bool{true}})
	}
	var pieChart Chart
	pieSlices, _ := pieChart.pieData(piePts)
	if len(pieSlices) != 8 {
		t.Fatalf("pieData len = %d, want 8", len(pieSlices))
	}
	shareSum := 0.0
	for _, sl := range pieSlices {
		if math.IsNaN(sl.share) || math.IsInf(sl.share, 0) || sl.share <= 0 || sl.share > 1 {
			t.Errorf("pieSlice %q invalid share %v", sl.label, sl.share)
		}
		shareSum += sl.share
	}
	if math.Abs(shareSum-1) > 1e-9 {
		t.Errorf("pieData share sum = %v, want 1", shareSum)
	}

	// Render all chart kinds on overflowing pie/stacked values, wide signed ranges,
	// and high-ULP equal ranges; no rendered UI text may contain NaN or Inf.
	pieOverflow := &Source{
		Cols: []db.ColumnInfo{{Name: "k", Type: "TEXT"}, {Name: "a", Type: "FLOAT8"}, {Name: "b", Type: "FLOAT8"}},
	}
	for i := range 10 {
		pieOverflow.Rows = append(pieOverflow.Rows, []any{fmt.Sprintf("s%d", i), 1e308, 1e308})
	}
	wideSigned := &Source{
		Cols: []db.ColumnInfo{{Name: "x", Type: "FLOAT8"}, {Name: "a", Type: "FLOAT8"}, {Name: "b", Type: "FLOAT8"}},
		Rows: [][]any{{-1e308, -1e308, -1e308}, {1e308, 1e308, 1e308}},
	}
	highULP := &Source{
		Cols: []db.ColumnInfo{{Name: "x", Type: "FLOAT8"}, {Name: "y", Type: "FLOAT8"}},
		Rows: [][]any{{1e17, 1e17}, {1e17, 1e17}},
	}
	for si, src := range []*Source{pieOverflow, wideSigned, highULP} {
		for kind, name := range chartKinds {
			t.Run(fmt.Sprintf("%d/%s", si, name), func(t *testing.T) {
				s := Chart{}
				s.detect(src)
				s.kind.Set(kind)
				tt := testutil.NewTester(t, func() {
					View(&s, src)
				}, 700, 360)
				tt.Frame()
				for _, txt := range tt.Texts() {
					if hasNonFiniteText(txt) {
						t.Errorf("%s rendered non-finite text %q", name, txt)
					}
				}
				if src == pieOverflow && kind == chartPie {
					if !tt.HasText("10.0%") || !tt.HasText("30.0%") {
						t.Errorf("pie overflow expected 10.0%% and 30.0%% shares, got texts: %q", tt.Texts())
					}
				}
			})
		}
	}
}
