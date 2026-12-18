package chart

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// A chart lays out text or time along x and the numbers as series: bars
// for categories, lines over time.
func TestChartDetect(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	bars := &Source{
		Cols: []db.ColumnInfo{{Name: "country", Type: "TEXT"}, {Name: "customers", Type: "INT8"}, {Name: "revenue", Type: "NUMERIC"}},
		Rows: [][]any{{"BR", int64(2), "120.50"}, {"DE", int64(3), "99.10"}},
	}
	var s Chart
	s.detect(bars)
	if s.kind.Peek() != chartBar || s.x.Peek() != "country" || len(s.series()) != 2 {
		t.Errorf("categories: kind %d, x %q, series %v", s.kind.Peek(), s.x.Peek(), s.series())
	}
	lines := &Source{
		Cols: []db.ColumnInfo{{Name: "day", Type: "TIMESTAMP"}, {Name: "orders", Type: "INT8"}, {Name: "avg_total", Type: "NUMERIC"}},
		Rows: [][]any{{time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), int64(5), "10.5"}},
	}
	s = Chart{}
	s.detect(lines)
	if s.kind.Peek() != chartLine || s.x.Peek() != "day" || len(s.series()) != 2 {
		t.Errorf("over time: kind %d, x %q, series %v", s.kind.Peek(), s.x.Peek(), s.series())
	}
}

// A histogram counts each value once, in bins of round bounds.
func TestHistogramBins(t *testing.T) {
	t.Parallel()
	var pts []chartPoint
	for i := range 100 {
		pts = append(pts, chartPoint{ys: []float64{float64(i)}, ok: []bool{true}})
	}
	pts = append(pts, chartPoint{ys: []float64{0}, ok: []bool{false}})
	bins := histogramBins(pts)
	total := 0.0
	for _, b := range bins {
		total += b.ys[0]
	}
	if total != 100 || len(bins) < 5 || bins[0].label != "0 – 10" || bins[0].ys[0] != 10 || bins[len(bins)-1].ys[0] == 0 {
		t.Fatalf("%d bins of %v values: %+v", len(bins), total, bins)
	}
	if one := histogramBins([]chartPoint{{ys: []float64{7}, ok: []bool{true}}}); len(one) == 0 || one[0].ys[0] != 1 {
		t.Fatalf("a single value: %+v", one)
	}
}

// Every kind of chart draws rows of positive and negative values, and
// NULLs, without failing.
func TestChartKinds(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "day", Type: "DATE"}, {Name: "gain", Type: "INT8"}, {Name: "loss", Type: "INT8"}},
	}
	for i := range 30 {
		var loss any = int64(-i % 7)
		if i%5 == 0 {
			loss = nil
		}
		src.Rows = append(src.Rows, []any{time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC), int64(i * i % 17), loss})
	}
	for kind, name := range chartKinds {
		t.Run(name, func(t *testing.T) {
			s := Chart{}
			s.detect(src)
			s.kind.Set(kind)
			tt := testutil.NewTester(t, func() {
				View(&s, src)
			}, 800, 420)
			tt.Frame()
			before := len(tt.Remakes())
			tt.MoveTo(ui.Point{X: 400, Y: 200}) // the tooltip too
			tt.Frame()
			if after := len(tt.Remakes()); after != before {
				t.Errorf("pointer hover caused %d remakes, want 0", after-before)
			}
			if kind == chartPie {
				tb, okT := tt.Find("Series")
				var pieY, pieH float64
				var okP bool
				for _, n := range tt.Access().Nodes {
					if n.Role == ui.RoleImage && strings.HasPrefix(n.Label, "Pie chart of ") {
						pieY, pieH, okP = n.Bounds.Y, n.Bounds.H, true
						break
					}
				}
				if !okT || !okP {
					t.Fatalf("missing pie layout nodes: toolbar=%v pie=%v", okT, okP)
				}
				if pieY < float64(tb.Y+tb.H) {
					t.Fatalf("pie canvas overlaps toolbar: pie.Y=%v < toolbar bottom=%v", pieY, tb.Y+tb.H)
				}
				if pieY+pieH > 420 {
					t.Fatalf("pie canvas overflows viewport bottom: pie bottom=%v > 420", pieY+pieH)
				}
			}
			testutil.Snapshot(t, tt, "chart-"+strings.ReplaceAll(strings.ToLower(name), " ", "-"))
		})
	}
}

// The kinds a chart picks hold for the column types and values Postgres
// returns, not only for the made-up ones above.
func TestChartDetectPostgres(t *testing.T) {
	testutil.Integration(t)
	testutil.SeedPostgres(t)
	ctx := context.Background()
	d, err := db.Open(ctx, testutil.PGConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, c := range []struct {
		sql  string
		kind int
	}{
		{"SELECT country, count(*) AS customers, sum(o.total) / 100 AS revenue_hundreds FROM shop.customers c JOIN shop.orders o ON o.customer_id = c.id GROUP BY 1 ORDER BY 1", chartBar},
		{"SELECT date_trunc('day', placed_at) AS day, count(*) AS orders, avg(total) AS avg_total FROM shop.orders GROUP BY 1 ORDER BY 1", chartLine},
	} {
		cur, err := s.Query(ctx, c.sql)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := cur.Fetch(100)
		cur.Close()
		if err != nil {
			t.Fatal(err)
		}
		var ch Chart
		ch.detect(&Source{Cols: cur.Columns, Rows: rows})
		if ch.kind.Peek() != c.kind || len(ch.series()) != 2 {
			t.Errorf("%s: kind %d, series %v, x %q", c.sql, ch.kind.Peek(), ch.series(), ch.x.Peek())
		}
	}
}

// Chart caches numeric column detection, chart points, pie slices, and
// histogram bins across frames, invalidating when rows, axes, series, or
// chart kind change.
func TestChartCaches(t *testing.T) {
	t.Parallel()
	src := &Source{
		Cols: []db.ColumnInfo{
			{Name: "day", Type: "DATE"},
			{Name: "a", Type: "INT8"},
			{Name: "b", Type: "INT8"},
			{Name: "tag", Type: "TEXT"},
		},
		Rows: [][]any{
			{time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), int64(20), int64(5), "x"},
			{time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), int64(10), int64(15), "y"},
			{time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC), int64(30), int64(25), "z"},
		},
	}
	var s Chart
	tt := testutil.NewTester(t, func() { View(&s, src) }, 800, 420)
	tt.Frame()

	numPtr := &s.numericCols[0]
	ptsPtr := &s.pts[0]
	tt.Frame()
	if &s.numericCols[0] != numPtr {
		t.Fatalf("numericColumns cache missed on unchanged frame")
	}
	if &s.pts[0] != ptsPtr {
		t.Fatalf("points cache missed on unchanged frame")
	}

	// Adding a row invalidates both numericColumns and points.
	src.Rows = append(src.Rows, []any{time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC), int64(40), int64(35), "w"})
	s.Refresh(src)
	tt.Frame()
	if &s.numericCols[0] == numPtr {
		t.Fatalf("numericColumns cache did not invalidate on new row")
	}
	if &s.pts[0] == ptsPtr || len(s.pts) != 4 {
		t.Fatalf("points cache did not invalidate on new row: len=%d", len(s.pts))
	}

	// Changing x invalidates points.
	ptsPtr = &s.pts[0]
	s.x.Set("tag")
	tt.Frame()
	if &s.pts[0] == ptsPtr || s.pts[0].label != "x" {
		t.Fatalf("points cache did not invalidate on x change")
	}

	// Changing ys invalidates points.
	ptsPtr = &s.pts[0]
	s.ys[2].Set(false)
	tt.Frame()
	if &s.pts[0] == ptsPtr || len(s.pts[0].ys) != 1 {
		t.Fatalf("points cache did not invalidate on ys change")
	}

	// Changing kind to Pie invalidates points and caches sorted pie slices.
	ptsPtr = &s.pts[0]
	s.kind.Set(chartPie)
	tt.Frame()
	if &s.pts[0] == ptsPtr || !s.pieValid || len(s.pieSlices) != 4 {
		t.Fatalf("pie cache not populated: valid=%v len=%d", s.pieValid, len(s.pieSlices))
	}
	if s.pieSlices[0].v != 40 || s.pieSlices[3].v != 10 {
		t.Fatalf("pie slices not sorted descending: %+v", s.pieSlices)
	}
	piePtr := &s.pieSlices[0]
	tt.Frame()
	if &s.pieSlices[0] != piePtr {
		t.Fatalf("pie slices cache missed on unchanged frame")
	}

	// Changing kind to Histogram caches histogram bins.
	s.kind.Set(chartHistogram)
	tt.Frame()
	if !s.histValid || len(s.histBins) == 0 {
		t.Fatalf("histogram cache not populated")
	}
	histPtr := &s.histBins[0]
	tt.Frame()
	if &s.histBins[0] != histPtr {
		t.Fatalf("histogram cache missed on unchanged frame")
	}
}

// Interacting with Controls updates Settings reactively so ui.Watch callers
// follow user edits, and Use updates mounted views cleanly.
func TestChartControlsAndSettingsWatch(t *testing.T) {
	t.Parallel()
	src := &Source{
		Cols: []db.ColumnInfo{
			{Name: "country", Type: "TEXT"},
			{Name: "a", Type: "INT8"},
			{Name: "b", Type: "INT8"},
		},
		Rows: [][]any{
			{"BR", int64(10), int64(5)},
			{"DE", int64(30), int64(15)},
		},
	}
	var s Chart
	var seen []Settings
	sameSettings := func(a, b Settings) bool {
		return a.Kind == b.Kind && a.X == b.X && slices.Equal(a.Series, b.Series)
	}
	tt := testutil.NewTester(t, func() {
		View(&s, src)
		ui.WatchFunc(func() Settings { return s.Settings(src) }, func(v, _ Settings) {
			seen = append(seen, v)
		}, sameSettings)
	}, 800, 420)
	tt.Frame()
	if len(seen) != 1 || seen[0].Kind != "Bar" || seen[0].X != "country" {
		t.Fatalf("initial settings: %+v", seen)
	}

	if err := tt.Click("Chart type"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Pie"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := seen[len(seen)-1]; got.Kind != "Pie" || !slices.Equal(got.Series, []string{"a"}) {
		t.Fatalf("after clicking Pie: %+v", seen)
	}
	if !tt.HasText("75.0%") {
		t.Fatalf("pie chart did not render expected share; texts: %q", tt.Texts())
	}

	s.Use(Settings{Kind: "Line", X: "country", Series: []string{"b"}}, src)
	tt.Frame()
	if got := seen[len(seen)-1]; got.Kind != "Line" || !slices.Equal(got.Series, []string{"b"}) {
		t.Fatalf("after Use: %+v", seen)
	}

	if err := tt.Click("a"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := seen[len(seen)-1]; !slices.Equal(got.Series, []string{"a", "b"}) {
		t.Fatalf("after toggling series checkbox: %+v", seen)
	}

	// Replacing columns and calling Refresh re-detects axes and notifies views.
	src.Cols = []db.ColumnInfo{{Name: "region", Type: "TEXT"}, {Name: "total", Type: "INT8"}}
	src.Rows = [][]any{{"EU", int64(42)}}
	s.Refresh(src)
	tt.Frame()
	if got := seen[len(seen)-1]; got.Kind != "Bar" || got.X != "region" || !slices.Equal(got.Series, []string{"total"}) {
		t.Fatalf("after Refresh with new schema: %+v", seen)
	}
}

// Chart UI-30 polish: compact Chart type Select, seriesLimit() with Unavailable
// checkboxes and overflow note, focusable XY & Pie keyboard hover nav with zero
// remakes, theme repaint, and shared EmptyState.
func TestChartPolishAndKeyboardNav(t *testing.T) {
	t.Parallel()
	src := &Source{
		Cols: []db.ColumnInfo{
			{Name: "day", Type: "TEXT"},
			{Name: "s1", Type: "INT8"},
			{Name: "s2", Type: "INT8"},
			{Name: "s3", Type: "INT8"},
			{Name: "s4", Type: "INT8"},
			{Name: "s5", Type: "INT8"},
		},
		Rows: [][]any{
			{"Mon", int64(100000), int64(20), int64(30), int64(40), int64(50)},
			{"Tue", int64(250000), int64(35), int64(15), int64(25), int64(10)},
			{"Wed", int64(180000), int64(10), int64(45), int64(30), int64(20)},
		},
	}
	var s Chart
	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		View(&s, src)
	}, 720, 420)
	tt.Frame()

	// detect selects first 4 numeric series (s1..s4), leaving s5 unchecked.
	if s.selectedSeriesCountPeek(src) != 4 || s.ys[5].Peek() {
		t.Fatalf("initial selection: count=%d s5=%v", s.selectedSeriesCountPeek(src), s.ys[5].Peek())
	}

	// Switch to Scatter (seriesLimit == 3) via Chart type Select.
	if err := tt.Click("Chart type"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Scatter"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.seriesLimitPeek() != 3 {
		t.Fatalf("scatter seriesLimit = %d, want 3", s.seriesLimitPeek())
	}
	if !tt.HasText("Showing first 3 of 4 selected series") {
		t.Fatalf("missing series overflow note; texts: %q", tt.Texts())
	}
	// Unchecked s5 checkbox is marked Unavailable (AccessDisabled + Focusable) and cannot be checked.
	s5Node, ok := tt.AccessNamed("s5")
	if !ok || !s5Node.Disabled || !s5Node.Focusable {
		t.Fatalf("s5 at cap: ok=%v disabled=%v focusable=%v", ok, s5Node.Disabled, s5Node.Focusable)
	}
	if err := tt.Click("s5"); err == nil {
		tt.Frame()
	}
	if s.ys[5].Peek() {
		t.Fatal("clicking capped s5 checkbox unexpectedly enabled it")
	}

	// Switch to Bar and test XY plot keyboard Left/Right/Escape hover navigation.
	if err := tt.Click("Chart type"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Bar"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	var plotName string
	for _, n := range tt.Access().Nodes {
		if strings.Contains(n.Label, "Bar chart") {
			plotName = n.Label
			if info, ok := tt.AccessNamed(plotName); !ok || !info.Focusable {
				t.Fatalf("XY plot image is not focusable: ok=%v info=%+v", ok, info)
			}
			break
		}
	}
	if plotName == "" {
		t.Fatal("XY plot RoleImage not found")
	}
	if err := tt.Focus(plotName); err != nil {
		t.Fatal(err)
	}
	remakes := len(tt.Remakes())
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if s.keyHover != 0 {
		t.Fatalf("after first Right: keyHover=%d, want 0", s.keyHover)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if s.keyHover != 1 {
		t.Fatalf("after second Right: keyHover=%d, want 1", s.keyHover)
	}
	if img := tt.Image(); img == nil {
		t.Fatal("XY plot with keyboard tooltip rendered nil image")
	}
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if s.keyHover != 0 {
		t.Fatalf("after Left: keyHover=%d, want 0", s.keyHover)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if s.keyHover != -1 {
		t.Fatalf("after Escape: keyHover=%d, want -1", s.keyHover)
	}
	if after := len(tt.Remakes()); after != remakes {
		t.Errorf("keyboard hover nav caused %d remakes, want 0", after-remakes)
	}

	// Switch to Pie (seriesLimit == 1), check overflow note, dark theme repaint, and keyboard hover.
	if err := tt.Click("Chart type"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Pie"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Showing first 1 of 4 selected series") {
		t.Fatalf("missing Pie overflow note; texts: %q", tt.Texts())
	}
	tt.SetDark(true)
	tt.Frame()
	if img := tt.Image(); img == nil {
		t.Fatal("Pie dark theme render returned nil image")
	}
	var pieName string
	for _, n := range tt.Access().Nodes {
		if strings.Contains(n.Label, "Pie chart") {
			pieName = n.Label
			break
		}
	}
	if pieName == "" {
		t.Fatal("Pie RoleImage not found")
	}
	if err := tt.Focus(pieName); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if s.keyHover != 0 {
		t.Fatalf("Pie Right keyHover=%d, want 0", s.keyHover)
	}
	if img := tt.Image(); img == nil {
		t.Fatal("Pie with keyboard hover tooltip rendered nil image")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if s.keyHover != -1 {
		t.Fatalf("Pie Escape keyHover=%d, want -1", s.keyHover)
	}

	// In Pie mode (limit 1), switching X onto the checked series column clears it
	// so another series checkbox can be selected without locking out the user.
	for _, sig := range s.ys {
		sig.Set(false)
	}
	s.ys[1].Set(true) // s1 checked
	tt.Frame()
	if err := tt.Click("X axis"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("s1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.ys[1].Peek() {
		t.Fatal("switching X to checked column s1 left s.ys[1] checked")
	}
	if err := tt.Click("s2"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !s.ys[2].Peek() {
		t.Fatal("after switching X to s1, selecting s2 in Pie mode was blocked")
	}

	// Unchecking all series shows widgets.EmptyState.
	for _, sig := range s.ys {
		sig.Set(false)
	}
	tt.Frame()
	if !tt.HasText("No series selected") || !tt.HasText("Choose a numeric column as a series.") {
		t.Fatalf("missing EmptyState when no series selected; texts: %q", tt.Texts())
	}
}
