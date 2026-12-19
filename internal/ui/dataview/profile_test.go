package dataview

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
)

func TestProfileRows(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	src := &Source{Cols: []db.ColumnInfo{{Name: "n", Type: "int"}, {Name: "s", Type: "text"}, {Name: "t", Type: "timestamp"}}}
	for i := range 100 {
		var s any = "b"
		if i%4 == 0 {
			s = "a"
		}
		if i%10 == 0 {
			s = nil
		}
		src.Rows = append(src.Rows, []any{int64(i), s, day.Add(time.Duration(i) * time.Hour)})
	}
	ps := profileRowsCol(src, func(_ int, v any) string { return db.Display(v) })
	n, s, tm := ps[0], ps[1], ps[2]
	if n.min != "0" || n.max != "99" || n.avg != "49.5" || n.median != "49.5" || n.distinct != 100 || len(n.bins) != profileBins || n.bins[0] != 5 {
		t.Errorf("numbers %+v", n)
	}
	if s.nulls != 10 || s.distinct != 2 || len(s.top) != 2 || s.top[0] != (topValue{"b", 70}) || s.bins != nil {
		t.Errorf("text %+v", s)
	}
	if tm.min != db.Display(day) || len(tm.bins) != profileBins {
		t.Errorf("times %+v", tm)
	}
}

// Every row is profiled on the server: by SUMMARIZE on DuckDB, by one
// statement of counts and bounds elsewhere, which leaves out what the
// server cannot compare.
func TestProfileOnServer(t *testing.T) {
	t.Parallel()
	for _, engine := range []db.Engine{db.DuckDB, db.SQLite} {
		t.Run(string(engine), func(t *testing.T) {
			a := NewFakeHost(t)
			cn := a.AddConn(db.Config{ID: "x", Name: "x", Engine: engine, Database: ":memory:"})
			tt := testutil.NewTester(t, a.View, 1100, 760)
			a.Connect(cn, nil)
			testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
			ctx := context.Background()
			for _, q := range []string{"CREATE TABLE p (id INTEGER PRIMARY KEY, price DOUBLE, note TEXT)",
				"INSERT INTO p SELECT i, i * 1.5, CASE WHEN i % 2 = 0 THEN 'even' END FROM (WITH RECURSIVE r(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM r WHERE i < 1000) SELECT i FROM r)"} {
				if _, err := cn.DB().SQL.ExecContext(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			// Enable GroupNumbers to verify server profiling skips thousands
			// grouping on integer primary-key/identifier column "id" (1000)
			// while still formatting non-key numeric columns consistently.
			a.Settings().ViewFormat.GroupNumbers = true
			a.SaveSettings()
			a.OpenTable(cn, "", db.Object{Schema: "main", Name: "p", Kind: db.KindTable, Rows: -1}, PageData)
			tb := a.Tabs[0].(*TableTab)
			testutil.WaitFor(t, tt, "rows", func() bool { return len(tb.view.src.Rows) > 0 })
			g := tb.view.grid
			g.ShowValue.Set(true)
			g.panel.Set(slices.Index(panelNames, "Profile"))
			tt.Frame()
			if err := tt.Click("Profile Every Row"); err != nil {
				t.Fatal(err)
			}
			testutil.WaitFor(t, tt, "the profile", func() bool { return g.profileServer != nil || g.profileErr != "" })
			if g.profileErr != "" {
				t.Fatal(g.profileErr)
			}
			byName := map[string]columnProfile{}
			for _, p := range g.profileServer {
				byName[p.name] = p
			}
			id, note := byName["id"], byName["note"]
			if id.count != 1000 || id.min != "1" || id.max != "1000" || note.nulls != 500 {
				t.Fatalf("profiles %+v (want id.max ungrouped \"1000\")", g.profileServer)
			}
			testutil.Snapshot(t, tt, fmt.Sprint("profile-", engine))
		})
	}
}

func TestProfileHistogramExtremeDatesAndFloats(t *testing.T) {
	t.Parallel()
	dateMin := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
	dateMid := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	dateMax := time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC)
	src := &Source{
		Cols: []db.ColumnInfo{
			{Name: "ts", Type: "timestamp"},
			{Name: "spread", Type: "double"},
			{Name: "huge", Type: "double"},
		},
		Rows: [][]any{
			{dateMax, 1e308, 1e308},
			{dateMin, -1e308, 1e308},
			{dateMid, 0.0, nil},
		},
	}
	ps := profileRowsCol(src, func(_ int, v any) string { return db.Display(v) })

	ts, spread, huge := ps[0], ps[1], ps[2]
	if len(ts.bins) != profileBins || ts.bins[0] != 1 || ts.bins[profileBins-1] != 1 {
		t.Fatalf("extreme dates bins = %v, want first=1 and last=1", ts.bins)
	}
	var tsTotal int64
	for _, n := range ts.bins {
		tsTotal += n
	}
	if tsTotal != 3 {
		t.Fatalf("extreme dates total = %d, want 3", tsTotal)
	}

	if len(spread.bins) != profileBins || spread.bins[0] != 1 || spread.bins[profileBins-1] != 1 {
		t.Fatalf("extreme floats bins = %v, want first=1 and last=1", spread.bins)
	}
	var spreadTotal int64
	for _, n := range spread.bins {
		spreadTotal += n
	}
	if spreadTotal != 3 {
		t.Fatalf("extreme floats total = %d, want 3", spreadTotal)
	}

	if strings.Contains(strings.ToLower(huge.avg), "inf") || strings.Contains(strings.ToLower(huge.median), "inf") {
		t.Fatalf("huge floats overflowed stats: avg=%q median=%q", huge.avg, huge.median)
	}

	if empty := histogram(nil); len(empty) != profileBins {
		t.Fatalf("empty histogram len = %d, want %d", len(empty), profileBins)
	}
	mixed := histogram([]float64{math.NaN(), math.Inf(-1), -1e308, 1e308, math.Inf(1)})
	if len(mixed) != profileBins || mixed[0] != 1 || mixed[profileBins-1] != 1 {
		t.Fatalf("mixed non-finite histogram = %v, want first=1 and last=1", mixed)
	}
	var mixedTotal int64
	for _, n := range mixed {
		mixedTotal += n
	}
	if mixedTotal != 2 {
		t.Fatalf("mixed non-finite total = %d, want 2", mixedTotal)
	}
}

func TestProfileCacheInvalidatesOnEdit(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "amount", Type: "INTEGER"}},
		Rows: [][]any{{int64(10)}, {int64(20)}},
	}
	g := NewGrid()
	g.edits = newPendingEdits()
	g.ShowValue.Set(true)
	g.panel.Set(slices.Index(panelNames, "Profile"))
	tt := testutil.NewTester(t, func() { g.View(a, src) }, 900, 400)
	tt.Frame()

	if !testutil.HasTextContaining(tt, "10 … 20") {
		t.Fatalf("initial profile missing bounds 10 … 20: %q", tt.Texts())
	}

	// Editing a cell invalidates the profile cache immediately.
	g.setValue(src, 0, 0, db.Typed("1000"))
	tt.Frame()
	if !testutil.HasTextContaining(tt, "20 … 1,000") && !testutil.HasTextContaining(tt, "20 … 1000") {
		t.Fatalf("profile cache did not refresh after edit: %q", tt.Texts())
	}

	// Changing ViewFormat invalidates the profile cache via TrackSettings().
	a.Settings().ViewFormat.GroupNumbers = true
	a.SaveSettings()
	tt.Frame()
	if !testutil.HasTextContaining(tt, "20 … 1,000") && !testutil.HasTextContaining(tt, "20 … 1.000") {
		t.Fatalf("profile cache did not refresh after ViewFormat change: %q", tt.Texts())
	}
}
