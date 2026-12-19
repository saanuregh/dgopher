package dataview

import (
	"fmt"
	"image/color"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/export"
	"dgopher/internal/settings"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// A column is numeric by its type, else by its values: its NULLs then
// line up with its numbers.
func TestNullTakesColumnAlignment(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	src := Source{
		Cols: []db.ColumnInfo{{Name: "id"}, {Name: "n"}, {Name: "s"}, {Name: "typed", Type: "INTEGER"}, {Name: "empty"}},
		Rows: [][]any{
			{int64(1), nil, "text", nil, nil},
			{int64(22), int64(7), nil, nil, nil},
		},
	}
	g := NewGrid()
	want := []bool{true, true, false, true, false}
	for col, w := range want {
		if got := g.numericColumn(&src, col); got != w {
			t.Errorf("column %s numeric = %v, want %v", src.Cols[col].Name, got, w)
		}
	}
}

func editableGrid(t testing.TB) (*Grid, *Source) {
	t.Helper()
	ui.TakeTurn(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "id", Type: "INTEGER"}, {Name: "name", Type: "TEXT"}, {Name: "note", Type: "TEXT"}},
		Rows: [][]any{{int64(1), "a", nil}, {int64(2), "b", "x"}},
	}
	g := NewGrid()
	g.edits = newPendingEdits()
	g.ViewOrder(src)
	return g, src
}

// Pasted cells become pending edits from the chosen cell, past the end as
// new rows.
func TestPasteMakesPendingEdits(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.SetSelRow(src, 1)
	g.setCursorCol(1)
	rows, err := parseClipboard("bee\tnote b\ncee\tNULL\n", pasteOptions{NullText: "NULL"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := g.paste(src, rows, pasteOptions{NullText: "NULL"})
	if err != nil || n != 4 {
		t.Fatalf("pasted %d: %v", n, err)
	}
	if v := g.edits.updates[1][1]; v != db.Typed("bee") {
		t.Fatalf("row 2 name %#v", v)
	}
	if len(g.edits.inserted) != 1 || g.edits.inserted[0][1] != db.Typed("cee") || g.edits.inserted[0][2] != nil || g.edits.inserted[0][0] != unset {
		t.Fatalf("inserted %#v", g.edits.inserted)
	}
	// A read-only grid refuses.
	g.readOnly = "no key"
	if _, err := g.paste(src, rows, pasteOptions{}); err == nil {
		t.Fatal("pasted into read-only rows")
	}
}

// Advanced paste with a header matches columns by name, as new rows.
func TestPasteAddsRows(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	text := "note;id\n\"semi;colon\";7\n"
	rows, err := parseClipboard(text, pasteOptions{Delimiter: ';', Header: true})
	if err != nil {
		t.Fatal(err)
	}
	n, err := g.paste(src, rows, pasteOptions{Header: true, Insert: true})
	if err != nil || n != 2 || len(g.edits.inserted) != 1 {
		t.Fatalf("pasted %d rows %d: %v", n, len(g.edits.inserted), err)
	}
	r := g.edits.inserted[0]
	if r[0] != db.Typed("7") || r[2] != db.Typed("semi;colon") || r[1] != unset {
		t.Fatalf("row %#v", r)
	}
}

func TestAdvancedCopyOptions(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.selection.Add(0)
	g.selection.Add(1)
	chooseWholeRows(t, g, src)
	got := g.copyAdvanced(src, settings.CopyOptions{Delimiter: ';', Header: true, RowNumbers: true, QuoteAll: true, NullText: "<null>"})
	want := "\"#\";\"id\";\"name\";\"note\"\n\"1\";\"1\";\"a\";\"<null>\"\n\"2\";\"2\";\"b\";\"x\"\n"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestDuplicateAndRevert(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.keyCols = map[int]bool{0: true}
	g.duplicateRow(src, 1, g.keyCols)
	if len(g.edits.inserted) != 1 || g.edits.inserted[0][0] != unset || g.edits.inserted[0][1] != "b" {
		t.Fatalf("duplicate %#v", g.edits.inserted)
	}
	g.setValue(src, 0, 1, db.Typed("changed"))
	g.checkpoint()
	g.setCellDefault(src, 0, 2)
	if g.edits.updates[0][2] != db.Default {
		t.Fatal("set to default")
	}
	g.revertCell(src, 0, 1)
	if _, ok := g.edits.updates[0][1]; ok {
		t.Fatal("revert cell")
	}
	g.edits.deleted[1] = true
	g.forgetRow(src, 0)
	g.forgetRow(src, 1)
	g.forgetRow(src, 2) // the duplicate
	if g.edits.count() != 0 {
		t.Fatalf("left %d changes", g.edits.count())
	}
}

func TestSelectionStats(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.setCursorCol(0)
	g.selection.Add(0)
	g.selection.Add(1)
	if got := g.SelectionStats(src); got != "2 rows × 1 column · Count 2 · Sum 3 · Avg 1.5 · Min 1 · Max 2" {
		t.Fatalf("numbers: %q", got)
	}
	g.setCursorCol(2) // one NULL, one text
	if got := g.SelectionStats(src); got != "2 rows × 1 column · 1 NULL" {
		t.Fatalf("text: %q", got)
	}
	g.selection.Clear()
	if got := g.SelectionStats(src); got != "" {
		t.Fatalf("one row: %q", got)
	}
}

// Filters on results act on the rows read; orders sort by several columns.
func TestResultFilterClientSide(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "n"}, {Name: "s"}},
		Rows: [][]any{{int64(3), "Apple"}, {int64(1), nil}, {int64(2), "banana"}, {int64(2), "apricot"}},
	}
	g := NewGrid()
	view := func() []int { g.invalidateOrder(); return append([]int(nil), g.ViewOrder(src)...) }
	g.addCond(rowCond{col: 0, op: ">", vals: []any{int64(1)}})
	if got := view(); !slices.Equal(got, []int{0, 2, 3}) {
		t.Fatalf("> 1: %v", got)
	}
	g.addCond(rowCond{col: 1, op: "contains", vals: []any{"AP"}})
	if got := view(); !slices.Equal(got, []int{0, 3}) {
		t.Fatalf("contains: %v", got)
	}
	g.clearConds(1)
	g.addCond(rowCond{col: 1, op: "null"})
	g.clearConds(0)
	if got := view(); !slices.Equal(got, []int{1}) {
		t.Fatalf("is null: %v", got)
	}
	g.clearConds(-1)
	g.addCond(rowCond{col: 1, op: "in", vals: []any{"Apple", "banana"}})
	if got := view(); !slices.Equal(got, []int{0, 2}) {
		t.Fatalf("in: %v", got)
	}
	g.clearConds(-1)
	g.sortSig.Set([]ui.SortOrder{{Column: colID(0)}, {Column: colID(1), Descending: true}})
	if got := view(); !slices.Equal(got, []int{1, 2, 3, 0}) {
		t.Fatalf("multi sort: %v", got)
	}
}

// In a table, a filter from the menu is SQL in the filter bar.
func TestFilterMenuBuildsWhere(t *testing.T) {
	t.Parallel()
	cases := []struct {
		engine db.Engine
		cond   rowCond
		want   string
	}{
		{db.Postgres, rowCond{col: 0, op: "=", vals: []any{"O'Hara"}}, `"name" = 'O''Hara'`},
		{db.Postgres, rowCond{col: 0, op: "<>", vals: []any{int64(3)}}, `"name" <> 3`},
		{db.Postgres, rowCond{col: 0, op: "null"}, `"name" IS NULL`},
		{db.Postgres, rowCond{col: 0, op: "notnull"}, `"name" IS NOT NULL`},
		{db.Postgres, rowCond{col: 0, op: "in", vals: []any{int64(1), int64(2)}}, `"name" IN (1, 2)`},
		{db.Postgres, rowCond{col: 0, op: "contains", vals: []any{"ab"}}, `CAST("name" AS TEXT) ILIKE '%ab%'`},
		{db.Postgres, rowCond{col: 0, op: "contains", vals: []any{`50%_\x`}}, `CAST("name" AS TEXT) ILIKE E'%50\\%\\_\\\\x%'`},
		{db.SQLite, rowCond{col: 0, op: "contains", vals: []any{"5%"}}, `CAST("name" AS TEXT) LIKE '%5\%%' ESCAPE '\'`},
		{db.MySQL, rowCond{col: 0, op: "contains", vals: []any{"5%"}}, "CAST(`name` AS CHAR) LIKE '%5\\\\%%'"},
		{db.MySQL, rowCond{col: 0, op: "contains", vals: []any{"ab"}}, "CAST(`name` AS CHAR) LIKE '%ab%'"},
		{db.ClickHouse, rowCond{col: 0, op: "contains", vals: []any{"ab"}}, "toString(`name`) ILIKE '%ab%'"},
	}
	for _, tc := range cases {
		if got := condSQL(db.DialectOf(tc.engine), tc.engine, "name", tc.cond); got != tc.want {
			t.Errorf("%s %s: %s, want %s", tc.engine, tc.cond.op, got, tc.want)
		}
	}
}

func TestHeaderMenuHidesAndPins(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "id"}, {Name: "empty"}, {Name: "name"}},
		Rows: [][]any{{int64(1), nil, "a"}, {int64(2), nil, "b"}},
	}
	g := NewGrid()
	tt := testutil.NewTester(t, func() { g.View(a, src) }, 800, 300)
	tt.Frame()
	if err := tt.RightClick("name"); err != nil {
		t.Fatal(err)
	}
	items := strings.Join(tt.Menu(), "|")
	for _, want := range []string{"Copy Column Name", "Pin Column", "Fit Width to Values", "Hide Column", "Hide Columns with No Data"} {
		if !strings.Contains(items, want) {
			t.Fatalf("menu %s lacks %s", items, want)
		}
	}
	if err := tt.ChooseMenuItem("Hide Columns with No Data"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !g.hidden[1] || tt.HasText("empty") {
		t.Fatal("the empty column still shows")
	}
	if err := tt.RightClick("name"); err != nil {
		t.Fatal(err)
	}
	tt.ChooseMenuItem("Pin Column")
	tt.Frame()
	if !g.pinned[2] {
		t.Fatal("not pinned")
	}
	// The keys move in the order shown, the pinned name first, past the
	// hidden column: Left from id goes to name.
	if err := tt.Click("1"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyLeft)
	if g.selColPeek() != 2 {
		t.Fatalf("moved to %d", g.selColPeek())
	}
}

// "Then by This" moves the column to the end of the order, once, and
// leaves the order it replaced as it was.
func TestOrderThenByThis(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "id"}, {Name: "kind"}, {Name: "name"}},
		Rows: [][]any{{int64(1), "x", "a"}, {int64(2), "y", "b"}},
	}
	g := NewGrid()
	before := []ui.SortOrder{{Column: colID(0)}, {Column: colID(2)}, {Column: colID(1), Descending: true}}
	g.sortSig.Set(before)
	tt := testutil.NewTester(t, func() { g.View(a, src) }, 800, 300)
	tt.Frame()
	choose := func(item string) {
		t.Helper()
		if err := tt.RightClick("name"); err != nil {
			t.Fatal(err)
		}
		if err := tt.ChooseMenuItem("Order", item); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	choose("Then by This, Descending")
	want := []ui.SortOrder{{Column: colID(0)}, {Column: colID(1), Descending: true}, {Column: colID(2), Descending: true}}
	if !slices.Equal(g.sortSig.Peek(), want) {
		t.Fatalf("order %+v", g.sortSig.Peek())
	}
	if !slices.Equal(before, []ui.SortOrder{{Column: colID(0)}, {Column: colID(2)}, {Column: colID(1), Descending: true}}) {
		t.Fatalf("the earlier order changed: %+v", before)
	}
	choose("Then by This, Ascending")
	want = []ui.SortOrder{{Column: colID(0)}, {Column: colID(1), Descending: true}, {Column: colID(2)}}
	if !slices.Equal(g.sortSig.Peek(), want) {
		t.Fatalf("order %+v", g.sortSig.Peek())
	}
	g.sortSig.Set([]ui.SortOrder{{Column: colID(0)}})
	choose("Then by This, Ascending")
	if !slices.Equal(g.sortSig.Peek(), []ui.SortOrder{{Column: colID(0)}, {Column: colID(2)}}) {
		t.Fatalf("order %+v", g.sortSig.Peek())
	}
	if got := withoutSort(nil, colID(2)); got != nil {
		t.Fatalf("from no keys: %#v", got)
	}
}

func TestFitWidths(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	src := &Source{Cols: []db.ColumnInfo{{Name: "a"}}, Rows: [][]any{{strings.Repeat("x", 80)}}}
	g := NewGrid()
	w13 := g.fitWidthFor(nil, a, src, 0)
	if w13 < 500 || w13 > 900 {
		t.Fatalf("fit width at 13 DIP = %v, want in [500, 900]", w13)
	}
	a.Settings().GridFont = 18
	if w18 := g.fitWidthFor(nil, a, src, 0); w18 <= w13 || w18 > 900 {
		t.Fatalf("fit width at 18 DIP = %v, want > %v and <= 900", w18, w13)
	}
	a.Settings().GridFont = 13
	g.viewW = 560
	g.fitToScreenFor(nil, nil, src)
	if w := g.colLayout.Peek().Widths[colID(0)]; w != 500 {
		t.Fatalf("screen %v", w)
	}
}

func TestTextViewAligned(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	g, src := editableGrid(t)
	order := g.ViewOrder(src)
	got := g.plainText(a, src, order, 10)
	want := "id | name | note\n---+------+-----\n 1 | a    | NULL\n 2 | b    | x   \n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if !strings.HasSuffix(g.plainText(a, src, order, 1), "… 1 more rows\n") {
		t.Fatal("no note of the rows left out")
	}
}

func TestRecordViewEditsAndMoves(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	g, src := editableGrid(t)
	g.SetSelRow(src, 0)
	g.mode.Set(viewRecord)
	tt := testutil.NewTester(t, func() { g.View(a, src) }, 700, 400)
	tt.Frame()
	if !tt.HasText("Row 1 of 2") || !tt.HasText("name") || !tt.HasText("a") {
		t.Fatalf("record: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "record-view")
	if err := tt.Click("Next row"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Row 2 of 2") || !tt.HasText("b") {
		t.Fatalf("next: %q", tt.Texts())
	}
	g.startEdit(a, src, 1, 1)
	g.editing.Peek().value.Set("bee")
	g.commitEdit(src, true)
	if g.edits.updates[1][1] != db.Typed("bee") {
		t.Fatal("an edit in the record is not pending")
	}
	g.mode.Set(viewText)
	tt.Frame()
	testutil.Snapshot(t, tt, "text-view")
}

func TestUndoRedoPendingEdits(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.checkpoint()
	g.setValue(src, 0, 1, db.Typed("one"))
	g.addRow(src) // checkpoints itself
	g.setEditing(nil)
	if g.edits.count() != 2 {
		t.Fatalf("count %d", g.edits.count())
	}
	g.undo()
	if g.edits.count() != 1 || len(g.edits.inserted) != 0 {
		t.Fatalf("after undo: %d", g.edits.count())
	}
	g.undo()
	if g.edits.count() != 0 {
		t.Fatal("second undo")
	}
	g.redo()
	g.redo()
	if g.edits.count() != 2 || g.edits.updates[0][1] != db.Typed("one") {
		t.Fatalf("after redo: %d", g.edits.count())
	}
	// A new change after an undo drops what could be redone.
	g.undo()
	g.checkpoint()
	g.setValue(src, 1, 1, db.Typed("two"))
	g.redo()
	if len(g.edits.inserted) != 0 {
		t.Fatal("redo after a new change")
	}
	// Read again, the rows are others: nothing from before can come back.
	g.reset()
	g.edits.clear()
	g.undo()
	if g.edits.count() != 0 {
		t.Fatal("undo after the rows were read again")
	}
}

func TestCopyFromRowAbove(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.SetSelRow(src, 1)
	g.setCursorCol(1)
	g.copyFromNeighbour(src, -1)
	if g.edits.updates[1][1] != "a" {
		t.Fatalf("copied %#v", g.edits.updates[1][1])
	}
}

func TestGridShortcuts(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	g, src := editableGrid(t)
	view := func() {
		g.View(a, src)
		DialogsView(a)
	}
	tt := testutil.NewTester(t, view, 800, 300)
	tt.Frame()
	if err := tt.Click("a"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyDown)
	tt.Frame()
	if g.SelRow() != 1 {
		t.Fatalf("⌘↓: row %d", g.SelRow())
	}
	tt.Key(ui.Cmd|ui.Alt, ui.KeyS)
	tt.Frame()
	if !slices.Equal(g.sortSig.Peek(), []ui.SortOrder{{Column: colID(g.selColPeek())}}) {
		t.Fatalf("⌘⌥S: %+v", g.sortSig.Peek())
	}
	tt.Key(ui.Cmd, ui.KeyD) // the value of the row above
	tt.Frame()
	if g.edits.count() != 1 {
		t.Fatalf("⌘D: %d changes", g.edits.count())
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Frame()
	if g.edits.count() != 0 {
		t.Fatal("⌘Z")
	}
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Frame()
	if a.dialogs.valueEdit.get() == nil {
		t.Fatal("⇧↵: no value editor")
	}
	testutil.Snapshot(t, tt, "value-editor")
	a.dialogs.valueEdit.set(nil)
	g.goTo(src, "1", false)
	g.goTo(src, "na", true)
	if g.SelRow() != 0 || g.selColPeek() != 1 {
		t.Fatalf("go to: row %d col %d", g.SelRow(), g.selColPeek())
	}
}

func TestFilterVariants(t *testing.T) {
	// A NULL among the values chosen is IS NULL, in SQL and on the client.
	c := rowCond{col: 0, op: "in", vals: []any{"a", nil}}
	if got := condSQL(db.DialectOf(db.Postgres), db.Postgres, "x", c); got != `("x" IN ('a') OR "x" IS NULL)` {
		t.Fatalf("sql %s", got)
	}
	if !c.matches([]any{nil}) || !c.matches([]any{"a"}) || c.matches([]any{"b"}) {
		t.Fatal("client")
	}
	if got := condSQL(db.DialectOf(db.Postgres), db.Postgres, "x", rowCond{col: 0, op: "in", vals: []any{nil}}); got != `"x" IS NULL` {
		t.Fatalf("only NULL: %s", got)
	}
	// A typed value is a number when it reads as one.
	if typedFilterValue("42") != int64(42) || typedFilterValue("abc") != "abc" || typedFilterValue("007") != "007" {
		t.Fatal("typed values")
	}
}

func TestFilterHistory(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	p := a.Project
	for i := range 25 {
		rememberFilter(p, "conn/s.t", fmt.Sprintf("x = %d", i))
	}
	rememberFilter(p, "conn/s.t", "x = 3")
	h := filterHistory(p, "conn/s.t")
	if len(h) != 20 || h[0] != "x = 3" || slices.Contains(h[1:], "x = 3") {
		t.Fatalf("history %v", h)
	}
	if len(filterHistory(p, "conn/s.other")) != 0 {
		t.Fatal("history of another table")
	}
}

func TestCalcPanel(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	src := &Source{Cols: []db.ColumnInfo{{Name: "n"}}, Rows: [][]any{{int64(4)}, {int64(1)}, {nil}, {int64(4)}, {int64(6)}}}
	g := NewGrid()
	for i := range src.Rows {
		g.selection.Add(i)
	}
	s := g.calc(src)[0]
	if s.count != 4 || s.nulls != 1 || s.distinct != 3 || s.sum != 15 || s.min != 1 || s.max != 6 || s.median != 4 || s.mode != "4" || s.modeCount != 2 {
		t.Fatalf("%+v", s)
	}
}

func TestGroupingPanel(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	src := &Source{Cols: []db.ColumnInfo{{Name: "a"}, {Name: "b"}}, Rows: [][]any{{"x", int64(1)}, {"y", int64(1)}, {"x", int64(1)}, {"x", int64(2)}}}
	g := NewGrid()
	got := g.groups(src, []int{0, 1})
	if len(got) != 3 || got[0].count != 2 || got[0].vals[0] != "x" || got[0].vals[1] != int64(1) {
		t.Fatalf("%+v", got)
	}
}

func TestValuePanelViewers(t *testing.T) {
	t.Parallel()
	if viewerFor(`{"a":1}`, []byte(`{"a":1}`)) != "JSON" || viewerFor("<a><b/></a>", []byte("<a><b/></a>")) != "XML" ||
		viewerFor([]byte{0, 1, 2}, []byte{0, 1, 2}) != "Hex" || viewerFor("plain", []byte("plain")) != "Text" {
		t.Fatal("viewers")
	}
	if got := prettyXML("<a><b>1</b></a>"); got != "<a>\n  <b>1</b>\n</a>" {
		t.Fatalf("xml %q", got)
	}
	a := NewFakeHost(t)
	g, src := editableGrid(t)
	src.Rows[0][2] = `{"k":[1,2]}`
	g.SetSelRow(src, 0)
	g.ShowValue.Set(true)
	g.setCursorCol(2)
	tt := testutil.NewTester(t, func() { g.View(a, src) }, 900, 360)
	tt.Frame()
	if !tt.HasText("JSON") || g.valueArea.Language != editor.LanguageJSON {
		t.Fatalf("viewer texts %q, area language %v", tt.Texts(), g.valueArea.Language)
	}
	testutil.Snapshot(t, tt, "value-panel")
}

func TestColorByValue(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.colorRules = []colorRule{{Column: "name", Value: "b", Color: "#fde68a"}}
	if c, ok := g.rowColor(src, 1); !ok || c != "#fde68a" {
		t.Fatalf("row 2: %v %v", c, ok)
	}
	if _, ok := g.rowColor(src, 0); ok {
		t.Fatal("row 1 colored")
	}
}

func TestCopyAsFormats(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.selection.Add(0)
	chooseWholeRows(t, g, src)
	if got := g.copySelection(src, export.TSV, true); got != "id\tname\tnote\n1\ta\tNULL" {
		t.Fatalf("tsv %q", got)
	}
	a := NewFakeHost(t)
	if got := g.copyText(a, src, "text"); !strings.HasPrefix(got, "id | name | note\n") {
		t.Fatalf("text %q", got)
	}
}

func TestPasteSkipsHiddenColumns(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.hidden = map[int]bool{1: true}
	g.SetSelRow(src, 0)
	g.setCursorCol(0)
	rows, _ := parseClipboard("10\tnoted", pasteOptions{})
	if _, err := g.paste(src, rows, pasteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := g.edits.updates[0][1]; ok || g.edits.updates[0][2] != db.Typed("noted") {
		t.Fatalf("pasted %#v", g.edits.updates[0])
	}
}

func TestDeleteAddedRows(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	for i := range 3 {
		g.addRow(src)
		g.edits.inserted[i][1] = db.Typed(fmt.Sprint("new", i))
	}
	g.setEditing(nil)
	g.selection.Clear()
	g.selection.Add(2) // the first added row
	g.selection.Add(3) // the second
	g.deleteSelected(src)
	if len(g.edits.inserted) != 1 || g.edits.inserted[0][1] != db.Typed("new2") {
		t.Fatalf("left %#v", g.edits.inserted)
	}
}

// Enter starts editing the chosen cell, as F2 does, in the grid and in
// the record view.
func TestEnterEditsCell(t *testing.T) {
	t.Parallel()
	for _, key := range []ui.Key{ui.KeyF2, ui.KeyEnter} {
		for _, mode := range []int{viewGrid, viewRecord} {
			a := NewFakeHost(t)
			g, src := editableGrid(t)
			g.SetSelRow(src, 0)
			g.mode.Set(mode)
			tt := testutil.NewTester(t, func() { g.View(a, src) }, 700, 400)
			tt.Frame()
			at, ok := tt.Find("a")
			if !ok {
				t.Fatalf("mode %d: no cell a in %q", mode, tt.Texts())
			}
			tt.ClickAt(ui.Point{X: at.X + 2, Y: at.Y + at.H/2})
			tt.Key(0, key)
			tt.Frame()
			if g.editing.Peek() == nil {
				t.Errorf("key %v, mode %d: no edit started", key, mode)
			}
		}
	}
}

// Copy as SQL quotes the raw schema and table once.
func TestCopyAsSQLNotDoubleQuoted(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.selection.Add(0)
	cn := &connection.Conn{Config: db.Config{Engine: db.MySQL}, Store: &db.DB{Dialect: db.DialectOf(db.MySQL)}}
	g.SQLOpts = SQLOptionsFor(cn, "s", "t")
	got := g.copySelection(src, export.SQL, false)
	if !strings.HasPrefix(got, "INSERT INTO `s`.`t` (`id`") {
		t.Fatalf("got %q", got)
	}
}

// NOT IN excludes the values chosen, and NULL only when it is one of
// them: excluding values keeps the rows that have none.
func TestFilterNotIn(t *testing.T) {
	t.Parallel()
	sqlCases := []struct {
		vals []any
		want string
	}{
		{[]any{int64(1), "a'b"}, `("name" NOT IN (1, 'a''b') OR "name" IS NULL)`},
		{[]any{int64(1), nil}, `"name" NOT IN (1)`},
		{[]any{nil}, `"name" IS NOT NULL`},
	}
	for _, tc := range sqlCases {
		if got := condSQL(db.DialectOf(db.Postgres), db.Postgres, "name", rowCond{op: "notin", vals: tc.vals}); got != tc.want {
			t.Errorf("NOT IN %v: %s, want %s", tc.vals, got, tc.want)
		}
	}
	rows := [][]any{{int64(1)}, {int64(2)}, {nil}}
	match := func(vals ...any) (out []bool) {
		for _, r := range rows {
			out = append(out, rowCond{op: "notin", vals: vals}.matches(r))
		}
		return out
	}
	if got := match(int64(1)); !slices.Equal(got, []bool{false, true, true}) {
		t.Errorf("NOT IN (1) matches %v", got)
	}
	if got := match(int64(1), nil); !slices.Equal(got, []bool{false, true, false}) {
		t.Errorf("NOT IN (1, NULL) matches %v", got)
	}
}

// The values of the rows chosen, for IN and NOT IN: each once, NULL too,
// and quickly for many rows.
func TestChosenValues(t *testing.T) {
	g, src := editableGrid(t)
	src.Rows = [][]any{{int64(1), "a", nil}, {int64(2), "a", nil}, {int64(3), "b", "x"}}
	got := g.chosenValues(src, []int{0, 1, 2}, 1)
	if !slices.Equal(got, []any{"a", "b"}) {
		t.Fatalf("names: %v", got)
	}
	if got := g.chosenValues(src, []int{0, 1, 2}, 2); len(got) != 2 || got[0] != nil || got[1] != "x" {
		t.Fatalf("notes: %v", got)
	}
	rows := make([]int, 50000)
	src.Rows = make([][]any, len(rows))
	for i := range rows {
		rows[i] = i
		src.Rows[i] = []any{int64(i), fmt.Sprint("v", i), nil}
	}
	start := time.Now()
	if got := g.chosenValues(src, rows, 1); len(got) != len(rows) {
		t.Fatalf("%d values", len(got))
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("50,000 distinct values took %v", d)
	}
}

// Grouping caches client-side results across frames, invalidates on row,
// column, or source changes, and virtualizes its row list via ui.List.
func TestGroupingCacheAndVirtualizedList(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "grp", Type: "TEXT"}, {Name: "sub", Type: "TEXT"}},
	}
	for i := range 300 {
		src.Rows = append(src.Rows, []any{fmt.Sprintf("grp-%03d", i), fmt.Sprintf("sub-%02d", i%5)})
	}
	g := NewGrid()
	g.ShowValue.Set(true)
	g.panel.Set(4) // Grouping
	g.groupCols = []int{0}
	cur := ui.NewSignal(src)
	tt := testutil.NewTester(t, func() {
		ui.Dynamic(func() { g.View(a, cur.Get()) })
	}, 900, 420)
	tt.Frame()
	if len(g.groupRows) != 300 {
		t.Fatalf("initial groups = %d, want 300", len(g.groupRows))
	}
	// Virtualized ui.List renders visible rows only, not all 300 rows.
	if !tt.HasText("grp-000") {
		t.Fatalf("expected first group row to be visible")
	}
	if tt.HasText("grp-299") {
		t.Fatalf("expected last group row to be virtualized off-screen")
	}

	// Second frame with unchanged inputs must reuse the cached slice.
	firstPtr := &g.groupRows[0]
	tt.Frame()
	if &g.groupRows[0] != firstPtr {
		t.Fatalf("grouping cache missed on unchanged frame")
	}

	// Appending a row invalidates the cache.
	src.Rows = append(src.Rows, []any{"grp-000", "sub-00"})
	g.Refresh(src)
	tt.Frame()
	if &g.groupRows[0] == firstPtr || g.groupRows[0].count != 2 {
		t.Fatalf("grouping cache did not invalidate on new row: top=%+v", g.groupRows[0])
	}

	// Changing groupCols invalidates the cache.
	g.groupCols = []int{1}
	g.groupVer.Set(g.groupVer.Peek() + 1)
	tt.Frame()
	if len(g.groupRows) != 5 {
		t.Fatalf("groups by sub = %d, want 5", len(g.groupRows))
	}

	// Switching src pointer invalidates the cache.
	cur.Set(&Source{
		Cols: []db.ColumnInfo{{Name: "grp", Type: "TEXT"}, {Name: "sub", Type: "TEXT"}},
		Rows: [][]any{{"only", "one"}},
	})
	tt.Frame()
	if len(g.groupRows) != 1 || g.groupRows[0].vals[0] != "one" {
		t.Fatalf("groups after switching src = %+v", g.groupRows)
	}
}

// ViewOrder and columnWidths hit their caches without recomputing and
// invalidate on data, sort, filter, edit, or column changes.
func TestViewOrderAndColumnWidthsCache(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "n", Type: "INT"}, {Name: "s", Type: "TEXT"}},
		Rows: [][]any{{int64(2), "beta"}, {int64(1), "alpha"}},
	}
	g := NewGrid()
	order1 := g.ViewOrder(src)
	gen1 := g.orderGen
	if !slices.Equal(order1, []int{0, 1}) {
		t.Fatalf("initial order = %v", order1)
	}
	// Cache hit.
	g.ViewOrder(src)
	if g.orderGen != gen1 {
		t.Fatalf("ViewOrder cache missed on unchanged call")
	}
	// Sort invalidates.
	g.sortSig.Set([]ui.SortOrder{{Column: "0"}})
	order2 := g.ViewOrder(src)
	if g.orderGen == gen1 || !slices.Equal(order2, []int{1, 0}) {
		t.Fatalf("ViewOrder did not invalidate on sort: gen=%d order=%v", g.orderGen, order2)
	}
	gen2 := g.orderGen
	g.ViewOrder(src)
	if g.orderGen != gen2 {
		t.Fatalf("ViewOrder cache missed with active sort")
	}
	// Filter invalidates.
	g.Filter.Set("alpha")
	order3 := g.ViewOrder(src)
	if g.orderGen == gen2 || !slices.Equal(order3, []int{1}) {
		t.Fatalf("ViewOrder did not invalidate on filter: order=%v", order3)
	}
	// Condition invalidates.
	g.Filter.Set("")
	g.addCond(rowCond{col: 0, op: "=", vals: []any{int64(2)}})
	order4 := g.ViewOrder(src)
	if !slices.Equal(order4, []int{0}) {
		t.Fatalf("ViewOrder did not invalidate on cond: order=%v", order4)
	}
	// New row invalidates.
	g.clearConds(-1)
	src.Rows = append(src.Rows, []any{int64(0), "zero"})
	order5 := g.ViewOrder(src)
	if !slices.Equal(order5, []int{2, 1, 0}) {
		t.Fatalf("ViewOrder did not invalidate on new row: order=%v", order5)
	}

	// columnWidths cache hit and invalidation.
	w1 := g.columnWidths(src)
	wPtr := &w1[0]
	w2 := g.columnWidths(src)
	if &w2[0] != wPtr {
		t.Fatalf("columnWidths cache missed on unchanged cols")
	}
	src.Cols = append(src.Cols, db.ColumnInfo{Name: "very_long_column_name", Type: "TEXT"})
	for i := range src.Rows {
		src.Rows[i] = append(src.Rows[i], "val")
	}
	w3 := g.columnWidths(src)
	if &w3[0] == wPtr || len(w3) != 3 {
		t.Fatalf("columnWidths did not invalidate on new col: len=%d", len(w3))
	}
}

func TestColumnWidthsMeasuredAndLiveSync(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	uuid := "550e8400-e29b-41d4-a716-446655440000"
	src := &Source{
		Cols: []db.ColumnInfo{
			{Name: "cycle_id", Type: "INTEGER"},
			{Name: "node_id", Type: "TEXT"},
			{Name: "broker_order_id", Type: "TEXT"},
			{Name: "request_uuid", Type: "TEXT"},
		},
		Rows: [][]any{
			{int64(10000001), "QSwGXL4a", "212117894827104", uuid},
		},
	}
	g := NewGrid()
	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		g.View(a, src)
	}, 1200, 260)
	tt.Frame()

	for _, tc := range []struct {
		col   int
		head  string
		value string
	}{
		{0, "cycle_id", "10000001"},
		{1, "node_id", "QSwGXL4a"},
		{2, "broker_order_id", "212117894827104"},
	} {
		hRect, okH := tt.Find(tc.head)
		vRect, okV := tt.Find(tc.value)
		if !okH || !okV {
			t.Fatalf("missing header %q (%v) or value %q (%v); texts=%q", tc.head, okH, tc.value, okV, tt.Texts())
		}
		if vRect.X+vRect.W > hRect.X+hRect.W-1 {
			t.Errorf("column %q truncated value %q: value right=%v > header right=%v (colW=%v)", tc.head, tc.value, vRect.X+vRect.W, hRect.X+hRect.W, hRect.W)
		}
	}
	uuidHead, ok := tt.Find("request_uuid")
	if !ok {
		t.Fatalf("request_uuid header not found: %q", tt.Texts())
	}
	if uuidHead.W > 240.5 || uuidHead.W < 239 {
		t.Fatalf("36-char UUID column width = %v, want clamped at 240 DIPs", uuidHead.W)
	}

	tbBefore := g.table
	nodeBefore, _ := tt.Find("node_id")
	// User resizes broker_order_id to 180 DIPs; auto-sync must preserve it.
	g.setWidth(2, 180)
	tt.Frame()

	// ViewFormat change updates widths live without remounting ui.Table.
	a.Settings().ViewFormat.GroupNumbers = true
	a.SaveSettings()
	tt.Frame()
	tt.Frame()
	if g.table != tbBefore {
		t.Fatal("ViewFormat change remounted ui.Table instead of updating widths live")
	}
	if g.userResized[colID(1)] {
		t.Fatal("auto-synced column node_id was falsely marked userResized")
	}

	// Refresh snapshot keeps only user-resized widths, not auto-synced widths.
	saved := g.snapshotUserLayout()
	if _, ok := saved.Widths[colID(2)]; !ok {
		t.Fatalf("snapshotUserLayout dropped user-resized broker_order_id: %+v", saved.Widths)
	}
	if _, ok := saved.Widths[colID(1)]; ok {
		t.Fatalf("snapshotUserLayout kept auto-synced node_id as user-resized: %+v", saved.Widths)
	}

	// GridFontSize bump remounts cleanly with scaled header spacing (avoiding
	// restyleTree padding drift), growing auto-sized columns while preserving
	// the user-resized broker_order_id width and unclipped right-edge dividers.
	a.Settings().GridFont = 18
	a.SaveSettings()
	tt.Frame()
	tt.Frame()

	nodeAfter, _ := tt.Find("node_id")
	if nodeAfter.W <= nodeBefore.W {
		t.Fatalf("node_id width did not grow on GridFontSize 13->18: before=%v after=%v", nodeBefore.W, nodeAfter.W)
	}
	brokerAfter, _ := tt.Find("broker_order_id")
	if math.Abs(float64(brokerAfter.W-180)) > 1 {
		t.Fatalf("user-resized broker_order_id width changed on font bump: got %v, want 180", brokerAfter.W)
	}
	uuidAfter, _ := tt.Find("request_uuid")
	if uuidAfter.W > 240.5 {
		t.Fatalf("request_uuid exceeded 240 DIP cap after font bump: got %v", uuidAfter.W)
	}
	// Verify vertical right-edge GridLine stays unclipped at GridFontSize=18.
	img := tt.Image()
	rowY := int(math.Round(float64(nodeAfter.Y + nodeAfter.H + 10)))
	divX := int(math.Round(float64(nodeAfter.X + nodeAfter.W - 1)))
	if img.At(divX, rowY) == img.At(divX-3, rowY) {
		t.Fatalf("vertical GridLine clipped after GridFontSize 13->18 at x=%d y=%d: got %v == bg %v", divX, rowY, img.At(divX, rowY), img.At(divX-3, rowY))
	}

	// Explicit setWidth matching the current auto-width (e.g. Fit Width to Values
	// when content already fits under the 240-DIP cap) must survive remounts.
	autoNodeW := g.lastAutoWidths[colID(1)]
	g.setWidth(1, autoNodeW)
	g.bumpSchema()
	tt.Frame()
	tt.Frame()
	if got := g.colLayout.Peek().Widths[colID(1)]; math.Abs(float64(got-autoNodeW)) > 0.5 {
		t.Fatalf("explicit setWidth equal to auto-width wiped across remount: got %v, want %v", got, autoNodeW)
	}

	// Batched Refresh (snapshot -> reset -> restore in same batch, then remount)
	// must keep user-resized widths instead of pruning them in seedAutoWidths.
	refreshed := g.snapshotUserLayout()
	g.reset()
	g.colLayout.Set(refreshed)
	tt.Frame()
	tt.Frame()
	if got := g.colLayout.Peek().Widths[colID(2)]; math.Abs(float64(got-180)) > 0.5 {
		t.Fatalf("user-resized width wiped after Refresh remount: got %v, want 180", got)
	}
}

func TestGridHeaderAndRowNumberScaleWithGridFont(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "amount", Type: "INTEGER"}, {Name: "symbol", Type: "TEXT"}},
		Rows: [][]any{{int64(42), "NIFTY"}},
	}
	g := NewGrid()
	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		g.View(a, src)
	}, 700, 260)
	tt.Frame()

	head13, okH := tt.Find("amount")
	rn13, okR := tt.Find("1")
	if !okH || !okR {
		t.Fatalf("missing header (%v) or row number (%v): %q", okH, okR, tt.Texts())
	}

	a.Settings().GridFont = 18
	a.SaveSettings()
	tt.Frame()
	tt.Frame()

	head18, _ := tt.Find("amount")
	rn18, _ := tt.Find("1")
	if head18.H <= head13.H+2 {
		t.Fatalf("header height did not scale with GridFontSize 13->18: h13=%v h18=%v", head13.H, head18.H)
	}
	if rn18.H <= rn13.H+1 {
		t.Fatalf("row number text height did not scale with GridFontSize 13->18: rn13=%v rn18=%v", rn13.H, rn18.H)
	}
}

func TestGridVerticalDividersAndPersistentScrollbar(t *testing.T) {
	t.Parallel()
	colorDist := func(a, b color.RGBA) int {
		d := func(x, y uint8) int {
			if x > y {
				return int(x - y)
			}
			return int(y - x)
		}
		return max(d(a.R, b.R), max(d(a.G, b.G), d(a.B, b.B)))
	}

	// Overflowing grid: 8 wide columns in a 500x240 viewport.
	a := NewFakeHost(t)
	cols := make([]db.ColumnInfo, 8)
	row := make([]any, 8)
	for i := range cols {
		cols[i] = db.ColumnInfo{Name: fmt.Sprintf("column_name_%d", i), Type: "TEXT"}
		row[i] = fmt.Sprintf("value_text_%d", i)
	}
	src := &Source{Cols: cols, Rows: [][]any{row, row, row}}
	g := NewGrid()
	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		g.View(a, src)
	}, 500, 240)
	tt.SetDark(true)
	tt.Frame()

	img := tt.Image()
	if img == nil {
		t.Fatal("overflowing grid rendered nil image")
	}
	h0, okH := tt.Find("column_name_0")
	c0, okC := tt.Find("value_text_0")
	if !okH || !okC {
		t.Fatalf("missing col 0 header (%v) or cell (%v)", okH, okC)
	}
	// Check 1px vertical GridLine right-edge divider on column 0's data cell.
	rowY := int(c0.Y + c0.H/2)
	edgeX := int(math.Round(float64(h0.X+h0.W))) - 1
	bgSample := img.RGBAAt(max(0, edgeX-4), rowY)
	foundRule := false
	for x := max(0, edgeX-1); x <= min(img.Bounds().Max.X-1, edgeX+1); x++ {
		if colorDist(img.RGBAAt(x, rowY), bgSample) >= 8 {
			foundRule = true
			break
		}
	}
	if !foundRule {
		t.Fatalf("vertical column divider not painted near right edge x=%d y=%d (bg=%v, edge=%v)", edgeX, rowY, bgSample, img.RGBAAt(edgeX, rowY))
	}

	// Check persistent horizontal scrollbar thumb at rest along the bottom strip.
	barBg := img.RGBAAt(495, 239)
	thumbPx := 0
	for y := 228; y < 240; y++ {
		for x := 10; x < 480; x++ {
			if colorDist(img.RGBAAt(x, y), barBg) >= 15 {
				thumbPx++
			}
		}
	}
	if thumbPx < 20 {
		t.Fatalf("persistent horizontal scrollbar thumb not visible at rest on overflowing grid (diff pixels=%d)", thumbPx)
	}

	// Non-overflowing grid: 2 narrow columns fit comfortably in 500x240 -> no horizontal scrollbar.
	aFit := NewFakeHost(t)
	srcFit := &Source{
		Cols: []db.ColumnInfo{{Name: "id", Type: "INT"}, {Name: "k", Type: "TEXT"}},
		Rows: [][]any{{int64(1), "ok"}},
	}
	gFit := NewGrid()
	ttFit := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		gFit.View(aFit, srcFit)
	}, 500, 240)
	ttFit.SetDark(true)
	ttFit.Frame()
	fitImg := ttFit.Image()
	fitBg := fitImg.RGBAAt(495, 239)
	fitThumbPx := 0
	for y := 228; y < 240; y++ {
		for x := 10; x < 480; x++ {
			if colorDist(fitImg.RGBAAt(x, y), fitBg) >= 15 {
				fitThumbPx++
			}
		}
	}
	if fitThumbPx > 0 {
		t.Fatalf("unexpected horizontal scrollbar pixels (%d) on non-overflowing grid", fitThumbPx)
	}
}

func TestGridIdentifierColumnsSkipGrouping(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	a.Settings().ViewFormat.NonRegionalNumbers = true
	src := &Source{
		Cols: []db.ColumnInfo{
			{Name: "cycle_id", Type: "INTEGER"},
			{Name: "scrip_code", Type: "INTEGER"},
			{Name: "underlying", Type: "INTEGER"},
		},
		Rows: [][]any{
			{int64(10000001), int64(221920), int64(25139250)},
		},
	}
	g := NewGrid()
	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		g.View(a, src)
	}, 700, 240)
	tt.Frame()

	// Default ViewFormat{} has GroupNumbers == false: all numbers render ungrouped.
	for _, want := range []string{"10000001", "221920", "25139250"} {
		if !slices.Contains(tt.Texts(), want) {
			t.Fatalf("default ViewFormat missing ungrouped %q in %q", want, tt.Texts())
		}
	}

	// Opt-in GroupNumbers skips identifier columns (cycle_id, scrip_code) while grouping underlying.
	a.Settings().ViewFormat.GroupNumbers = true
	a.SaveSettings()
	tt.Frame()

	for _, want := range []string{"10000001", "221920", "25,139,250"} {
		if !slices.Contains(tt.Texts(), want) {
			t.Fatalf("GroupNumbers=true missing %q in %q", want, tt.Texts())
		}
	}
	if slices.Contains(tt.Texts(), "10,000,001") || slices.Contains(tt.Texts(), "221,920") {
		t.Fatalf("identifier columns were grouped: %q", tt.Texts())
	}
	plain := g.plainText(a, src, g.ViewOrder(src), 10)
	if !strings.Contains(plain, "10000001") || !strings.Contains(plain, "221920") || !strings.Contains(plain, "25,139,250") {
		t.Fatalf("plainText did not format identifier/quantity columns consistently:\n%s", plain)
	}
}

func TestWhereKeywordContrast(t *testing.T) {
	t.Parallel()
	_, tt, tb, _ := openNumbers(t, 2, 100)
	v := tb.view
	tt.SetDark(true)
	tt.Frame()

	peakContrast := func(r ui.Rect) (color.RGBA, float64) {
		img := tt.Image()
		bg := img.RGBAAt(max(0, int(r.X)), max(0, int(r.Y)))
		lum := func(c color.RGBA) float64 {
			ch := func(v uint8) float64 {
				f := float64(v) / 255.0
				if f <= 0.03928 {
					return f / 12.92
				}
				return math.Pow((f+0.055)/1.055, 2.4)
			}
			return 0.2126*ch(c.R) + 0.7152*ch(c.G) + 0.0722*ch(c.B)
		}
		ratio := func(a, b color.RGBA) float64 {
			la, lb := lum(a), lum(b)
			if la < lb {
				la, lb = lb, la
			}
			return (la + 0.05) / (lb + 0.05)
		}
		best := bg
		bestRatio := 1.0
		for y := max(0, int(r.Y)); y < min(img.Bounds().Max.Y, int(math.Ceil(float64(r.Y+r.H)))); y++ {
			for x := max(0, int(r.X)); x < min(img.Bounds().Max.X, int(math.Ceil(float64(r.X+r.W)))); x++ {
				px := img.RGBAAt(x, y)
				if cr := ratio(px, bg); cr > bestRatio {
					bestRatio, best = cr, px
				}
			}
		}
		return best, bestRatio
	}

	whereRect, ok := tt.Find("WHERE")
	if !ok {
		t.Fatalf("WHERE label not found: %q", tt.Texts())
	}
	emptyPx, emptyCR := peakContrast(whereRect)
	if emptyCR < 4.5 {
		t.Fatalf("empty WHERE contrast = %.2f (px=%v), want >= 4.5 (WCAG AA TextMuted)", emptyCR, emptyPx)
	}

	v.whereIn.Set("id = 1")
	tt.Frame()
	activePx, activeCR := peakContrast(whereRect)
	if activeCR < 4.5 {
		t.Fatalf("active WHERE contrast = %.2f (px=%v), want >= 4.5 (WCAG AA LabelInk)", activeCR, activePx)
	}
	// Active WHERE uses chromatic keyword ink (LabelInk(Syntax[Keyword], Surface)),
	// never dimmer than empty and never the broken 0.4*0.8 alpha.
	chroma := func(c color.RGBA) int {
		hi := max(c.R, max(c.G, c.B))
		lo := min(c.R, min(c.G, c.B))
		return int(hi - lo)
	}
	if chroma(activePx) <= chroma(emptyPx)+10 {
		t.Fatalf("active WHERE did not switch to chromatic keyword ink: empty=%v active=%v (Syntax[Keyword] check)", emptyPx, activePx)
	}
}
