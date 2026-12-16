package dataview

import (
	"slices"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

func TestDateText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text     string
		withTime bool
		want     string // after moving a day on and to 09:30
	}{
		{"2026-10-09", false, "2026-10-10"},
		{"2026-10-09 23:15:42.123+02", true, "2026-10-10 09:30:42.123+02"},
		{"2026-10-09T08:00:00Z", true, "2026-10-10T09:30:00Z"},
	} {
		d, when, ok := parseDateText(c.text, c.withTime)
		if !ok {
			t.Fatalf("%q unread", c.text)
		}
		when = time.Date(when.Year(), when.Month(), when.Day()+1, 9, 30, 0, 0, time.Local)
		if got := d.text(when); got != c.want {
			t.Errorf("%q: %q", c.text, got)
		}
	}
	if _, _, ok := parseDateText("yesterday", false); ok {
		t.Fatal("a word read as a date")
	}
}

// Paging the date form's calendar to another month only shows it: the
// date saved changes when a day is chosen.
func TestValueEditorCalendarBrowses(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	cn.DB().SQL.Exec(`CREATE TABLE things (id INTEGER PRIMARY KEY, due DATE)`)
	cn.DB().SQL.Exec(`INSERT INTO things (due) VALUES ('2026-01-31')`)
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "things", Kind: db.KindTable, Rows: -1}, PageData)
	v := a.Tabs[0].(*TableTab).view
	testutil.WaitFor(t, tt, "the rows", func() bool { return len(v.src.Rows) == 1 && v.columns != nil })

	openValueEditor(a, v.grid, &v.src, 0, 1)
	e := a.Dialogs().valueEdit.get()
	tt.Frame()
	if err := tt.Click("Next month"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if e.text.Peek() != "2026-01-31" {
		t.Fatalf("paging to the next month set %q", e.text.Peek())
	}
	if err := tt.Click("February 15, 2026"); err != nil {
		t.Fatalf("no day of the month paged to: %v", err)
	}
	tt.Frame()
	if e.text.Peek() != "2026-02-15" {
		t.Fatalf("choosing February 15 set %q", e.text.Peek())
	}
}

// The value editor offers the form a column's type suits, which writes
// the text saved.
func TestValueEditorForms(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	cn.DB().SQL.Exec(`CREATE TABLE things (id INTEGER PRIMARY KEY, due DATE, done BOOLEAN, meta TEXT)`)
	cn.DB().SQL.Exec(`INSERT INTO things (due, done, meta) VALUES ('2026-01-31', 0, '{"tags": ["a", "b"], "n": 1}')`)
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "things", Kind: db.KindTable, Rows: -1}, PageData)
	v := a.Tabs[0].(*TableTab).view
	testutil.WaitFor(t, tt, "the rows", func() bool { return len(v.src.Rows) == 1 && v.columns != nil })
	col := func(name string) int {
		return slices.IndexFunc(v.src.Cols, func(c db.ColumnInfo) bool { return c.Name == name })
	}

	openValueEditor(a, v.grid, &v.src, 0, col("due"))
	e := a.Dialogs().valueEdit.get()
	if e.form.Peek() != formCalendar {
		t.Fatalf("due: %q %v", e.form.Peek(), e.forms.Peek())
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "value-calendar")
	e.when.Set(e.when.Peek().AddDate(0, 0, 1))
	tt.Frame()
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if got := v.grid.edits.updates[0][col("due")]; got != db.Typed("2026-02-01") {
		t.Fatalf("due saved as %v", got)
	}

	openValueEditor(a, v.grid, &v.src, 0, col("done"))
	e = a.Dialogs().valueEdit.get()
	if e.form.Peek() != formSwitch || e.truth.Peek() != 1 {
		t.Fatalf("done: %q %d", e.form.Peek(), e.truth.Peek())
	}
	e.truth.Set(0)
	tt.Frame()
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if got := v.grid.edits.updates[0][col("done")]; got != db.Typed("1") {
		t.Fatalf("done saved as %v", got)
	}

	openValueEditor(a, v.grid, &v.src, 0, col("meta"))
	e = a.Dialogs().valueEdit.get()
	tt.Advance(time.Second)
	tt.Frame()
	testutil.Snapshot(t, tt, "value-tree")
	if e.form.Peek() != formTree || !tt.HasText(`"tags"`) || !tt.HasText(`"a"`) {
		t.Fatalf("meta: %q %q", e.form.Peek(), tt.Texts())
	}
	e.open.Set(false)
	tt.Frame()
}

func TestJSONTreeReadsAgainWhenTextChanges(t *testing.T) {
	t.Parallel()
	ui.TakeTurn(t)
	var tree jsonTree
	tree.read(`{"b":1,"a":{"c":[1]}}`, 1)
	if tree.node == nil || tree.node.children[0].key != "b" {
		t.Fatalf("read %+v, %v", tree.node, tree.err)
	}
	if a := tree.node.children[1]; !tree.folded.PeekHas(a.id) || tree.folded.PeekHas(tree.node.id) {
		t.Fatalf("folded %v: the top open, the next level folded", tree.folded.PeekKeys())
	}
	tree.folded.Add(tree.node.id)
	tree.read(`{"b":1,"a":{"c":[1]}}`, 1)
	if !tree.folded.PeekHas(tree.node.id) {
		t.Fatal("the same text forgot its folds")
	}
	tree.read(`{"c":3}`, 1)
	if len(tree.node.children) != 1 || tree.node.children[0].key != "c" {
		t.Fatalf("after the text changed: %+v", tree.node)
	}
	tree.read(`{`, 1)
	if tree.node != nil || tree.err == nil {
		t.Fatal("broken JSON read")
	}
}

// Escape closes the value editor while its text has the keys; typed in,
// the value saves.
func TestValueEditorTextKeys(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	g, src := editableGrid(t)
	tt := testutil.NewTester(t, func() {
		DialogsView(a)
	}, 800, 600)
	openValueEditor(a, g, src, 1, 1)
	e := a.dialogs.valueEdit.get()
	tt.Frame()
	tt.Frame()
	if !e.area.Focused() {
		t.Fatal("the text has not the keys")
	}
	// Escape closes the dialog at once, with text selected too.
	tt.Command("selectAll")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	if a.dialogs.valueEdit.get() != nil {
		t.Fatal("Escape left the value editor open")
	}

	openValueEditor(a, g, src, 1, 1)
	e = a.dialogs.valueEdit.get()
	tt.Frame()
	tt.Frame()
	tt.Type("z")
	tt.Frame()
	if e.text.Peek() != "zb" {
		t.Fatalf("typed: %q", e.text.Peek())
	}
	// Tab goes on to the dialog's buttons, as in a text field.
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if e.text.Peek() != "zb" || e.area.Focused() {
		t.Fatalf("Tab: %q, the text still has the keys: %v", e.text.Peek(), e.area.Focused())
	}
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := g.edits.updates[1][1]; got != db.Typed("zb") {
		t.Fatalf("saved %#v", got)
	}
}

// An editable value starts as the database gives it, never in the grid's
// display format, which would be written back as the value.
func TestValueEditorStartsWithRawValue(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	g, src := editableGrid(t)
	src.Rows[0][0] = int64(1234567)
	openValueEditor(a, g, src, 0, 0)
	if got := a.dialogs.valueEdit.get().text.Peek(); got != "1234567" {
		t.Fatalf("editable value editor text %q, want 1234567", got)
	}
}
