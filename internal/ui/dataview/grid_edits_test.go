package dataview

import (
	"context"
	"math"
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// openCellEditor starts editing a cell of a table's rows and types text
// into it, leaving the editor open.
func openCellEditor(t *testing.T, tt *ui.Tester, v *Viewer, row, col int, text string) {
	t.Helper()
	v.grid.startEdit(v.a, &v.src, row, col)
	tt.Frame()
	tt.Frame()
	tt.Type(text)
	tt.Frame()
	if e := v.grid.editing.Peek(); e == nil || !strings.HasSuffix(e.value.Peek(), text) {
		t.Fatalf("editor %+v", e)
	}
}

// ⌘S with a cell editor open applies what was typed in it, rather than
// dropping it.
func TestApplyKeyCommitsOpenCellEditor(t *testing.T) {
	t.Parallel()
	a, tt, tb, file := openNumbers(t, 3, 100)
	v := tb.view
	openCellEditor(t, tt, v, 0, 1, "typed")
	tt.Key(ui.Cmd, ui.KeyS)
	testutil.WaitFor(t, tt, "the review", func() bool { return a.Confirm != nil })
	a.Confirm.OnConfirm()
	a.Confirm = nil
	testutil.WaitFor(t, tt, "the apply", func() bool { return !v.applying && !v.loading && v.grid.edits.count() == 0 })
	if got := labelOf(t, file, 1); got != "row 1typed" {
		t.Fatalf("label %q", got)
	}
}

// Reading the rows again, or closing, with a cell editor open counts what
// was typed as a pending change, and asks.
func TestOpenCellEditorCountsAsPending(t *testing.T) {
	t.Parallel()
	a, tt, tb, _ := openNumbers(t, 3, 100)
	v := tb.view
	openCellEditor(t, tt, v, 0, 1, "typed")
	if tb.CloseReason() == "" {
		t.Error("closing would drop the typed value unasked")
	}
	tb.RequestReload()
	if a.Pending == nil || a.Pending.N != 1 {
		t.Fatalf("refresh asked %+v", a.Pending)
	}
	a.Pending.Cancel()
	a.Pending = nil
	tt.Frame()
	if v.grid.edits.updates[0][1] != db.Typed("row 1typed") {
		t.Fatalf("Cancel lost the typed value: %+v", v.grid.edits.updates)
	}
}

// Copying from the row above or below never puts an added row's default,
// or a pending DEFAULT, into a read row.
func TestCopyFromNeighbourKeepsDefaultsOutOfReadRows(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.addRow(src)
	g.setEditing(nil)
	g.SetSelRow(src, 1)
	g.setCursorCol(2) // the last read row, above the added one
	g.copyFromNeighbour(src, 1)
	if v, ok := g.edits.updates[1][2]; ok {
		t.Errorf("an added row's default copied: %#v", v)
	}
	g.setCellDefault(src, 0, 2)
	g.SetSelRow(src, 1)
	g.copyFromNeighbour(src, -1)
	if v, ok := g.edits.updates[1][2]; ok {
		t.Errorf("DEFAULT copied into a read row: %#v", v)
	}
	// Into the added row, a DEFAULT is its default.
	g.setCellDefault(src, 1, 2)
	g.SetSelRow(src, 2)
	g.copyFromNeighbour(src, -1)
	if v := g.edits.inserted[0][2]; v != unset {
		t.Errorf("added row holds %#v", v)
	}
}

// Delete on a selection marks every row of it for deletion when some are
// not marked, and restores them all when all are.
func TestDeleteMarksMixedSelection(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.edits.deleted[0] = true
	g.selection.Add(0)
	g.selection.Add(1)
	g.deleteSelected(src)
	if !g.edits.deleted[0] || !g.edits.deleted[1] {
		t.Fatalf("mixed: %v", g.edits.deleted)
	}
	g.deleteSelected(src)
	if len(g.edits.deleted) != 0 {
		t.Fatalf("all marked: %v", g.edits.deleted)
	}
}

// A row deleted and added again with the same key applies: deletes go
// first, then updates, then inserts.
func TestApplyDeletesBeforeInserts(t *testing.T) {
	t.Parallel()
	a, tt, tb, file := openNumbers(t, 3, 100)
	v := tb.view
	v.grid.edits.deleted[0] = true
	v.grid.addRow(&v.src)
	v.grid.setEditing(nil)
	v.grid.edits.inserted[0][0] = db.Typed("1")
	v.grid.edits.inserted[0][1] = db.Typed("again")
	v.Review(nil)
	testutil.WaitFor(t, tt, "the review", func() bool { return a.Confirm != nil || len(a.Reports) > 0 || len(a.Errors) > 0 })
	if a.Confirm == nil {
		t.Fatalf("no review: %+v %+v", a.Reports, a.Errors)
	}
	a.Confirm.OnConfirm()
	a.Confirm = nil
	testutil.WaitFor(t, tt, "the apply", func() bool { return !v.applying && !v.loading })
	if v.grid.edits.count() != 0 {
		t.Fatalf("not applied: %v", a.Reports)
	}
	if got := labelOf(t, file, 1); got != "again" {
		t.Fatalf("label %q", got)
	}
}

// Enter on a NULL cell's editor, untouched, sets it to the empty text;
// leaving the editor untouched keeps NULL.
func TestEnterOnNullCellSetsEmptyText(t *testing.T) {
	t.Parallel()
	g, src := editableGrid(t)
	g.startEdit(nil, src, 0, 2)
	g.commitEdit(src, false)
	if _, ok := g.edits.updates[0][2]; ok {
		t.Fatal("leaving the editor changed NULL")
	}
	g.startEdit(nil, src, 0, 2)
	g.commitEdit(src, true)
	if v := g.edits.updates[0][2]; v != db.Typed("") {
		t.Fatalf("Enter set %#v", v)
	}
	// A column of another type keeps NULL: '' is not a value of it.
	src.Cols[0].Type, src.Rows[0][0] = "INTEGER", nil
	g.startEdit(nil, src, 0, 0)
	g.commitEdit(src, true)
	if v, ok := g.edits.updates[0][0]; ok {
		t.Fatalf("Enter on an INTEGER NULL set %#v", v)
	}
}

func TestHoldsText(t *testing.T) {
	t.Parallel()
	for typ, want := range map[string]bool{
		"TEXT": true, "VARCHAR": true, "varchar(20)": true, "NVARCHAR": true, "VARCHAR2": true, "bpchar": true,
		"CHAR": true, "LONGTEXT": true, "CLOB": true, "String": true, "Nullable(String)": true, "citext": true, "": true,
		"INTEGER": false, "int8": false, "NUMERIC": false, "DATE": false, "timestamp": false, "BOOLEAN": false, "uuid": false, "jsonb": false,
	} {
		if got := holdsText(typ); got != want {
			t.Errorf("holdsText(%q) = %v, want %v", typ, got, want)
		}
	}
}

// Scrolled to the end of the rows read with changes pending, the status
// says why no more rows come.
func TestScrollWithPendingChangesSaysWhy(t *testing.T) {
	t.Parallel()
	_, tt, tb, _ := openNumbers(t, 120, 100)
	v := tb.view
	v.grid.setValue(&v.src, 0, 1, db.Typed("edited"))
	v.grid.ScrollToEnd()
	for range 5 {
		tt.Frame()
	}
	if !testutil.HasTextContaining(tt, pendingHoldsRows) || len(v.src.Rows) != 100 {
		t.Fatalf("%d rows; texts %q", len(v.src.Rows), tt.Texts())
	}
}

func TestDataViewEdgeGuardsAndSerializedSessionFKCounts(t *testing.T) {
	t.Parallel()

	t.Run("addRow_zero_cols", func(t *testing.T) {
		g, src := editableGrid(t)
		src.Cols, src.Rows = nil, nil
		g.addRow(src)
		if len(g.edits.inserted) != 0 || g.editing.Peek() != nil {
			t.Fatalf("inserted=%d editing=%+v", len(g.edits.inserted), g.editing.Peek())
		}
	})

	t.Run("addRow_first_editable_col", func(t *testing.T) {
		g, src := editableGrid(t)
		g.readOnlyCols = map[int]string{0: "generated"}
		g.masked = []bool{false, true, false}
		g.addRow(src)
		ed := g.editing.Peek()
		if ed == nil || ed.col != 2 || g.selColPeek() != 2 {
			t.Fatalf("expected edit on col 2, got ed=%+v selCol=%d", ed, g.selColPeek())
		}

		// When no column is editable, the row is added without opening an inline edit.
		g.readOnlyCols[2] = "generated"
		g.addRow(src)
		if g.editing.Peek() != nil {
			t.Fatalf("opened inline edit when no column is editable: %+v", g.editing.Peek())
		}
	})

	t.Run("valueEditor_stale_gen", func(t *testing.T) {
		a := NewFakeHost(t)
		g, src := editableGrid(t)
		tt := testutil.NewTester(t, func() { DialogsView(a) }, 800, 600)

		openValueEditor(a, g, src, 1, 1)
		e := a.dialogs.valueEdit.get()
		tt.Frame()
		e.text.Set("stale-write")
		g.reset() // simulates reload/new result while modal is open
		if err := tt.Click("Save"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if len(g.edits.updates) != 0 || a.dialogs.valueEdit.get() != nil {
			t.Fatalf("stale Save wrote updates=%+v open=%v", g.edits.updates, a.dialogs.valueEdit.get() != nil)
		}

		openValueEditor(a, g, src, 1, 1)
		tt.Frame()
		g.reset()
		if err := tt.Click("Set to NULL"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if len(g.edits.updates) != 0 || a.dialogs.valueEdit.get() != nil {
			t.Fatalf("stale Set to NULL wrote updates=%+v open=%v", g.edits.updates, a.dialogs.valueEdit.get() != nil)
		}
	})

	t.Run("NewTableTabWith_disconnected", func(t *testing.T) {
		a := NewFakeHost(t)
		cn := a.AddConn(db.Config{ID: "disc", Name: "disc", Engine: db.SQLite, Database: ":memory:"})
		if cn.DB() != nil {
			t.Fatal("expected disconnected conn")
		}
		tb := NewTableTabWith(a, cn, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}, PageData, TableState{})
		if tb.view.source.Statement != `SELECT * FROM "main"."items"` {
			t.Fatalf("statement %q", tb.view.source.Statement)
		}
	})

	t.Run("referencingRows_CountOnSession_multiple_FKs", func(t *testing.T) {
		a := NewFakeHost(t)
		cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
		tt := testutil.NewTester(t, a.View, 1000, 700)
		a.Connect(cn, nil)
		testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
		for _, q := range []string{
			`CREATE TABLE parent (id INTEGER PRIMARY KEY, name TEXT)`,
			`CREATE TABLE child_a (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parent(id))`,
			`CREATE TABLE child_b (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parent(id))`,
			`INSERT INTO parent VALUES (1, 'p1')`,
			`INSERT INTO child_a VALUES (10, 1), (11, 1)`,
			`INSERT INTO child_b VALUES (20, 1)`,
		} {
			if _, err := cn.DB().SQL.Exec(q); err != nil {
				t.Fatal(q, err)
			}
		}
		sess, err := connection.OpenSession(context.Background(), cn.DB(), "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sess.Close() })
		parentObj := db.Object{Schema: "main", Name: "parent", Kind: db.KindTable, Rows: -1}
		v := NewViewer(a, ViewerSource{
			Conn:           cn,
			Statement:      `SELECT * FROM "main"."parent"`,
			Reads:          true,
			Table:          &parentObj,
			CountOnSession: true,
			Session:        func() *db.Session { return sess },
			CursorOpen:     func() string { return "" },
			TxChanged:      func(db.TxState, db.TxState) {},
		})
		v.src = Source{
			Cols: []db.ColumnInfo{{Name: "id", Type: "INTEGER"}, {Name: "name", Type: "TEXT"}},
			Rows: [][]any{{int64(1), "p1"}},
		}
		var refs []refRows
		var rerr error
		done := false
		v.referencingRows(0, func(r []refRows, err error) { refs, rerr, done = r, err, true })
		testutil.WaitFor(t, tt, "serialized FK counts", func() bool { return done })
		if rerr != nil {
			t.Fatalf("referencingRows on session failed: %v", rerr)
		}
		if len(refs) != 2 || refs[0].title != "main.child_a" || len(refs[0].rows) != 2 || refs[1].title != "main.child_b" || len(refs[1].rows) != 1 {
			t.Fatalf("refs=%+v", refs)
		}
	})
}

func TestGridInlineEditZeroJump(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "id", Type: "INTEGER"}, {Name: "name", Type: "TEXT"}},
		Rows: [][]any{{int64(42), "alpha"}, {int64(99), "beta"}},
	}
	g := NewGrid()
	g.edits = newPendingEdits()
	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		g.View(a, src)
	}, 700, 300)
	tt.Frame()

	dispText, ok := tt.Find("alpha")
	if !ok {
		t.Fatal("display cell 'alpha' not found")
	}
	if err := tt.Click("alpha"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Start inline edit on text cell: editor box stays aligned with the cell row (no vertical jump).
	tt.Key(0, ui.KeyF2)
	tt.Frame()
	inNode, ok := tt.AccessNamed("Cell value")
	if !ok {
		t.Fatal("inline cell editor not mounted")
	}
	if diff := math.Abs(float64((inNode.Bounds.Y + inNode.Bounds.H/2) - (dispText.Y + dispText.H/2))); diff > 3 {
		t.Fatalf("inline editor vertically jumped: input=%+v display=%+v (center diff=%.2f)", inNode.Bounds, dispText, diff)
	}
	if img := tt.Image(); img == nil {
		t.Fatal("render during text inline edit failed")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Numeric column inline edit also renders cleanly and commits.
	if err := tt.Click("42"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyF2)
	tt.Frame()
	if _, ok := tt.AccessNamed("Cell value"); !ok {
		t.Fatal("numeric inline cell editor not mounted")
	}
	if img := tt.Image(); img == nil {
		t.Fatal("render during numeric inline edit failed")
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("77")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := g.edits.updates[0][0]; got != db.Typed("77") {
		t.Fatalf("numeric edit committed %#v, want Typed(\"77\")", got)
	}

	// Live GridFontSize change updates row height and text size reactively via TrackSettings.
	row0Before, _ := tt.Find("77")
	row1Before, _ := tt.Find("99")
	dyBefore := row1Before.Y - row0Before.Y
	a.Settings().GridFont = 18
	a.SaveSettings()
	tt.Frame()
	tt.Frame()
	row0After, _ := tt.Find("77")
	row1After, _ := tt.Find("99")
	dyAfter := row1After.Y - row0After.Y
	wantRowH := widgets.RowHeight(18)
	if dyAfter <= dyBefore || math.Abs(float64(dyAfter-wantRowH)) > 1.5 {
		t.Fatalf("GridFontSize change did not update RowHeight reactively: dyBefore=%.1f dyAfter=%.1f want=%.1f", dyBefore, dyAfter, wantRowH)
	}
}

func TestGridModifiedBarAndCellsStyle(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "id", Type: "INTEGER"}, {Name: "name", Type: "TEXT"}, {Name: "note", Type: "TEXT"}},
		Rows: [][]any{{int64(1), "aa", "n1"}, {int64(2), "bb", "n2"}, {int64(3), "cc", "n3"}},
	}
	g := NewGrid()
	g.edits = newPendingEdits()
	var pal *widgets.Palette
	tt := testutil.NewTester(t, func() {
		pal = ui.Untrack(widgets.PaletteOf)
		g.View(a, src)
	}, 700, 300)
	tt.Frame()

	// Select cell (0, 1) and mark row 0 col 1 modified, row 1 deleted, plus an inserted row.
	if err := tt.Click("aa"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	g.setValue(src, 0, 1, db.Typed("aa-mod"))
	g.edits.deleted[1] = true
	g.addRow(src)
	g.setEditing(nil)
	tt.Frame()

	img := tt.Image()
	if img == nil {
		t.Fatal("grid render returned nil image")
	}
	// Verify the unclipped 2px modified accent bar appears at the modified cell's left edge.
	modRect, ok := tt.Find("aa-mod")
	if !ok {
		t.Fatal("modified cell text not found")
	}
	barCol := widgets.ModifiedBarColor(pal)
	foundBar := false
	y := int(modRect.Y + modRect.H/2)
	for x := max(0, int(modRect.X)-20); x < int(modRect.X)+2 && x < img.Bounds().Max.X; x++ {
		px := img.RGBAAt(x, y)
		if px.R == barCol.R && px.G == barCol.G && px.B == barCol.B {
			foundBar = true
			break
		}
	}
	if !foundBar {
		t.Fatalf("modified cell left accent bar (%v) not found near %+v", barCol, modRect)
	}

	// Verify CompareTab paints both col 0 and diff cells full-bleed cleanly.
	snapA := &rowSnapshot{title: "A", cols: []string{"id", "val"}, rows: [][]any{{int64(1), "old"}, {int64(2), "onlyA"}}}
	snapB := &rowSnapshot{title: "B", cols: []string{"id", "val"}, rows: [][]any{{int64(1), "new"}, {int64(3), "onlyB"}}}
	ct := newCompareTab(snapA, snapB)
	ctt := testutil.NewTester(t, func() { ct.View() }, 600, 260)
	ctt.Frame()
	if cImg := ctt.Image(); cImg == nil {
		t.Fatal("CompareTab render returned nil image")
	}
}

// Inline cell editing must actually paint the cell's text pixels inside the
// focused input in both light and dark themes (calling Element.Draw on a
// TextInputBase replaces MyGo's textEdit.draw and blanks the cell).
func TestCellEditorRendersTextPixels(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := NewFakeHost(t)
			src := &Source{
				Cols: []db.ColumnInfo{{Name: "id", Type: "INTEGER"}, {Name: "symbol", Type: "TEXT"}},
				Rows: [][]any{{int64(422), "NIFTY26AUG22"}, {int64(424), "NIFTY26AUG24"}},
			}
			g := NewGrid()
			g.edits = newPendingEdits()
			tt := testutil.NewTester(t, func() {
				g.View(a, src)
			}, 700, 260)
			tt.SetDark(tc.dark)
			tt.Frame()

			g.startEdit(a, src, 0, 1)
			tt.Frame()
			tt.Frame()

			r, ok := tt.Find("Cell value")
			if !ok {
				t.Fatalf("Cell value editor not found: %q", tt.Texts())
			}
			testutil.Snapshot(t, tt, "cell-edit-"+tc.name)
			img := tt.Image()
			if img == nil {
				t.Fatal("grid render returned nil image")
			}
			x0, y0 := max(0, int(r.X)+4), max(0, int(r.Y)+4)
			x1, y1 := min(img.Bounds().Max.X, int(r.X+r.W)-4), min(img.Bounds().Max.Y, int(r.Y+r.H)-4)
			if x1 <= x0 || y1 <= y0 {
				t.Fatalf("cell editor interior rect empty: %+v", r)
			}
			bg := img.RGBAAt(x1-1, y1-1)
			diff := func(a, b uint8) int {
				if a > b {
					return int(a - b)
				}
				return int(b - a)
			}
			fg := 0
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					px := img.RGBAAt(x, y)
					if diff(px.R, bg.R) >= 40 || diff(px.G, bg.G) >= 40 || diff(px.B, bg.B) >= 40 {
						fg++
					}
				}
			}
			if fg < 20 {
				t.Fatalf("%s theme: edited cell painted only %d foreground pixels inside %+v (bg=%v) — text disappeared", tc.name, fg, r, bg)
			}
		})
	}
}
