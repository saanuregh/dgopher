package dataview

import (
	"slices"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Choice 3: pinned columns use upstream Frozen (not Fixed, so they stay
// resizable), widths survive Pin/Unpin remounts, dragging across the frozen
// boundary normalizes Order stably into [#, pinned..., unpinned...], and
// reset clears colLayout so a new result set starts clean.
func TestFrozenColumnDragAcrossBoundaryNormalizesOrder(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "id"}, {Name: "kind"}, {Name: "name"}, {Name: "note"}},
		Rows: [][]any{
			{int64(1), "a", strings.Repeat("x", 30), "n1"},
			{int64(2), "b", "short", "n2"},
		},
	}
	g := NewGrid()
	tt := testutil.NewTester(t, func() { g.View(a, src) }, 900, 300)
	tt.Frame()

	// Fit Width to Values stores the width in g.colLayout.Widths.
	if err := tt.RightClick("name"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Fit Width to Values"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	wantW := g.colLayout.Peek().Widths[colID(2)]
	if wantW <= 0 {
		t.Fatalf("Fit Width to Values recorded %v", wantW)
	}

	// Pin "name" (source col 2): it becomes Frozen (not Fixed) and keeps its width.
	if err := tt.RightClick("name"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Pin Column"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	cols, vis := g.tableColumns(src)
	if !cols[0].Fixed || !cols[0].Frozen || !cols[0].RowHeader {
		t.Fatalf("row header descriptor = %+v, want Fixed+Frozen+RowHeader", cols[0])
	}
	if cols[1].ID != colID(2) || !cols[1].Frozen || cols[1].Fixed {
		t.Fatalf("pinned column descriptor = %+v, want ID=%q Frozen=true Fixed=false", cols[1], colID(2))
	}
	if !slices.Equal(vis, []int{2, 0, 1, 3}) {
		t.Fatalf("visible order = %v, want [2 0 1 3]", vis)
	}
	if gotW := g.colLayout.Peek().Widths[colID(2)]; gotW != wantW {
		t.Fatalf("width after Pin = %v, want %v", gotW, wantW)
	}

	// Pin "note" (source col 3) as well so two data columns are pinned.
	if err := tt.RightClick("note"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Pin Column"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Simulate dragging unpinned columns across the frozen boundary:
	// put unpinned "0" before pinned "2" and unpinned "1" between pinned "2" and "3".
	lay := g.colLayout.Peek()
	lay.Order = []string{"#", colID(0), colID(2), colID(1), colID(3)}
	g.colLayout.Set(lay)
	tt.Frame()

	wantOrder := []string{"#", colID(2), colID(3), colID(0), colID(1)}
	if got := g.colLayout.Peek().Order; !slices.Equal(got, wantOrder) {
		t.Fatalf("normalized Order = %v, want %v", got, wantOrder)
	}

	// Unpinning "name" preserves its custom width and keeps remaining pinned
	// column "note" ahead of unpinned columns.
	if err := tt.RightClick("name"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Unpin Column"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if gotW := g.colLayout.Peek().Widths[colID(2)]; gotW != wantW {
		t.Fatalf("width after Unpin = %v, want %v", gotW, wantW)
	}
	wantAfterUnpin := []string{"#", colID(3), colID(2), colID(0), colID(1)}
	if got := g.colLayout.Peek().Order; !slices.Equal(got, wantAfterUnpin) {
		t.Fatalf("Order after Unpin = %v, want %v", got, wantAfterUnpin)
	}

	// reset() clears colLayout so a new result set does not inherit widths or order.
	g.reset()
	if got := g.colLayout.Peek(); len(got.Widths) != 0 || len(got.Order) != 0 {
		t.Fatalf("colLayout after reset = %+v, want empty", got)
	}
}

// Navigating, selecting, filtering, and editing cells in Grid must cause
// zero unexpected ui.Table remakes.
func TestGridNavSelectEditZeroTableRemakes(t *testing.T) {
	t.Parallel()
	tt, g, _ := selectionGrid(t)
	tableBefore := g.table
	if tableBefore == nil {
		t.Fatal("grid table not mounted")
	}
	n := len(tt.Remakes())

	// Click, arrow navigation, Shift row & column selection extension.
	if err := tt.Click("bb"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyRight)
	tt.Key(0, ui.KeyUp)
	tt.Key(0, ui.KeyLeft)
	tt.Key(ui.Shift, ui.KeyDown)
	tt.Key(ui.Shift, ui.KeyRight)
	tt.Key(0, ui.KeyEscape)

	// Inline edit commit (F2 -> type -> Enter).
	tt.Key(0, ui.KeyF2)
	tt.Type("edited")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if g.edits.count() != 1 {
		t.Fatalf("expected 1 pending edit, got %d", g.edits.count())
	}

	// Inline edit cancel (F2 -> type -> Escape).
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyF2)
	tt.Type("dropped")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Quick filter and clear.
	g.Filter.Set("cc")
	tt.Frame()
	g.Filter.Set("")
	tt.Frame()

	if g.table != tableBefore {
		t.Fatalf("ui.Table was remounted during navigation/selection/editing")
	}
	for _, r := range tt.Remakes()[n:] {
		if r.Remade() {
			t.Errorf("%s remade %d nodes (%s)", r.At, r.Made, r.Cause)
		}
	}
}

func TestPinnedColumnIndicationAndUnpin(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "id"}, {Name: "kind"}, {Name: "name"}, {Name: "note"}, {Name: "extra"}},
		Rows: [][]any{
			{int64(1), "a", "alpha", "n1", "e1"},
			{int64(2), "b", "beta", "n2", "e2"},
		},
	}
	g := NewGrid()
	g.edits = newPendingEdits()
	var pal *widgets.Palette
	tt := testutil.NewTester(t, func() {
		pal = ui.Untrack(widgets.PaletteOf)
		g.View(a, src)
	}, 420, 260)
	tt.Frame()

	// With 0 user-pinned columns, # stays structural with no pin button.
	if _, ok := tt.AccessNamed("Unpin #"); ok {
		t.Fatal("row-number column # should not have a pin button")
	}
	if _, ok := tt.AccessNamed("Unpin name"); ok {
		t.Fatal("unpinned column should not have an Unpin button")
	}
	if img := tt.Image(); img == nil {
		t.Fatal("initial render returned nil image")
	}

	// Pin "name" (source col 2) via header menu.
	if err := tt.RightClick("name"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Pin Column"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !g.pinned[2] {
		t.Fatal("expected col 2 to be pinned")
	}
	if _, ok := tt.AccessNamed("Unpin #"); ok {
		t.Fatal("# must not show an Unpin button even when other columns are pinned")
	}
	if _, ok := tt.AccessNamed("Unpin name"); !ok {
		t.Fatal("pinned column header missing Unpin name button")
	}

	// Verify cellFill priority: pending edit > external tint > rowColor > PinnedCell > zero.
	if got := g.cellFill(src, pal, 0, 2, false); got != pal.PinnedCell {
		t.Fatalf("pinned cellFill = %v, want PinnedCell %v", got, pal.PinnedCell)
	}
	if got := g.cellFill(src, pal, 0, 0, false); got.IsSet() {
		t.Fatalf("unpinned cellFill = %v, want zero", got)
	}
	g.colorRules = []colorRule{{Column: "name", Value: "alpha", Color: "#fde68a"}}
	if got := g.cellFill(src, pal, 0, 2, false); got == pal.PinnedCell || !got.IsSet() {
		t.Fatalf("rowColor should beat PinnedCell, got %v", got)
	}
	g.tint = func(row, col int, _ *widgets.Palette) (s.Color, bool) {
		return s.Palette.Danger, true
	}
	if got := g.cellFill(src, pal, 0, 2, false); got != s.Palette.Danger {
		t.Fatalf("external tint should beat rowColor and PinnedCell, got %v", got)
	}
	if got := g.cellFill(src, pal, 0, 2, true); got != pal.Modified {
		t.Fatalf("pending edit should beat tint/rowColor/PinnedCell, got %v", got)
	}
	g.colorRules, g.tint = nil, nil

	// Render with freeze boundary DrawOver active and after horizontal scroll.
	if img := tt.Image(); img == nil {
		t.Fatal("render with pinned column returned nil image")
	}
	tt.Scroll(ui.Point{X: 300, Y: 120}, -120, 0)
	tt.Frame()
	if img := tt.Image(); img == nil {
		t.Fatal("render after horizontal scroll returned nil image")
	}

	// Clicking the header pin button unpins via shared togglePin without sorting.
	if err := tt.Click("Unpin name"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if g.pinned[2] {
		t.Fatal("clicking Unpin name did not unpin col 2")
	}
	if _, ok := tt.AccessNamed("Unpin name"); ok {
		t.Fatal("Unpin name button still present after unpinning")
	}
	if len(g.sortSig.Peek()) != 0 {
		t.Fatalf("clicking Unpin button unexpectedly sorted: %+v", g.sortSig.Peek())
	}
}
