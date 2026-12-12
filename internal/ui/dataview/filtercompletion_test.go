package dataview

import (
	"slices"
	"testing"
	"unicode/utf8"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

func TestFilterSuggestions(t *testing.T) {
	t.Parallel()
	pg := db.DialectOf(db.Postgres)
	cols := []db.ColumnInfo{{Name: "customer_id"}, {Name: "created_at"}, {Name: "status"}, {Name: "café"}, {Name: "price$usd"}}
	history := []string{"status = 'new'"}
	cases := []struct {
		text  string
		caret int
		want  []string
	}{
		{"", 0, history},
		{"total > 0 AND c", 15, []string{"customer_id", "created_at", "café"}},
		{"st = 1 AND cus = 2", 2, []string{"status"}}, // the name at the caret, not the last
		{"caf", 3, []string{"café"}},
		{"x > 0 AND price$u", 17, []string{"price$usd"}}, // '$' is in a PostgreSQL name
		{`"cus`, 4, []string{"customer_id"}},
		{"status ", 7, nil}, // after a space
		{"status", 6, nil},  // a whole name
	}
	for _, c := range cases {
		if got := filterSuggestions(pg, c.text, c.caret, cols, history); !slices.Equal(got, c.want) {
			t.Errorf("%q at %d: %v, want %v", c.text, c.caret, got, c.want)
		}
	}
}

// A column name replaces the name typed before the caret, quoted where
// the engine needs it, in its own quotes; a recent filter replaces all of
// the text as it was typed.
func TestCompleteFilter(t *testing.T) {
	t.Parallel()
	pg, my := db.DialectOf(db.Postgres), db.DialectOf(db.MySQL)
	cols := []db.ColumnInfo{{Name: "status"}, {Name: "Order Date"}, {Name: "order"}, {Name: "label"}}
	cases := []struct {
		d      db.Dialect
		text   string
		caret  int // -1 for the end
		choice string
		want   string
	}{
		{pg, "x = 1 AND st", -1, "status", "x = 1 AND status"},
		{pg, "é > 0 AND st", -1, "status", "é > 0 AND status"},
		{pg, "st = 1 AND x = 2", 2, "status", "status = 1 AND x = 2"},
		{pg, "laid = 1", 2, "label", "labelid = 1"}, // the rest of the word stays
		{pg, "x = 1 AND Or", -1, "Order Date", `x = 1 AND "Order Date"`},
		{my, "x = 1 AND Or", -1, "Order Date", "x = 1 AND `Order Date`"},
		{pg, "or", -1, "order", `"order"`}, // reserved
		{pg, `"Or`, -1, "Order Date", `"Order Date"`},
		{my, "`Or", -1, "Order Date", "`Order Date`"},
		{pg, " ", -1, "Status = 'new'", "Status = 'new'"},
		// Typed in the frame of Enter, the recent filters still showed.
		{pg, "x", -1, "Status = 'new'", "Status = 'new'"},
	}
	for _, c := range cases {
		caret := c.caret
		if caret < 0 {
			caret = utf8.RuneCountInString(c.text)
		}
		start, end, insert := completeFilter(c.d, c.text, caret, c.choice, cols)
		runes := []rune(c.text)
		if got := string(runes[:start]) + insert + string(runes[end:]); got != c.want {
			t.Errorf("%q at %d + %q: %q, want %q", c.text, caret, c.choice, got, c.want)
		}
	}
}

// focusFilter clicks into the filter box.
func focusFilter(t *testing.T, tt *ui.Tester) {
	t.Helper()
	box, ok := tt.Access("Filter")
	if !ok {
		t.Fatal("no filter box")
	}
	tt.ClickAt(box.Bounds.X+box.Bounds.W/2, box.Bounds.Y+box.Bounds.H/2)
	tt.Frame()
}

// openFilterTable opens a table of an id and one other column, its
// columns read.
func openFilterTable(t *testing.T, column string) (*ui.Tester, *Viewer) {
	t.Helper()
	a, _, tb, _ := openSQLite(t, 0, db.Object{Schema: "main", Name: "n", Kind: db.KindTable, Rows: -1}, func(d *db.DB) {
		d.SQL.Exec(`CREATE TABLE n (id INTEGER PRIMARY KEY, "` + column + `" TEXT)`)
	})
	tt := testutil.NewTester(func(c *ui.Context) { a.View(c) }, 1200, 700)
	v := tb.view
	testutil.WaitFor(t, tt, "the columns", func() bool { return !v.loading && len(v.src.Cols) == 2 })
	return tt, v
}

// typeAndComplete presses the keys before, types prefix, takes the
// completion it offers with Enter, then types after.
func typeAndComplete(tt *ui.Tester, before []ui.Key, prefix, after string) {
	for _, k := range before {
		tt.Key(0, k)
	}
	tt.Frame()
	tt.Type(prefix)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Type(after)
	tt.Frame()
}

// A column completed with Enter leaves the caret after its name, so that
// what is typed next goes after it (#70).
func TestFilterCompletionPutsTheCaretAfterTheName(t *testing.T) {
	t.Parallel()
	tt, v := openFilterTable(t, "label")
	focusFilter(t, tt)
	typeAndComplete(tt, nil, "total > 0 AND la", " = 'x'")
	if want := "total > 0 AND label = 'x'"; v.whereIn != want {
		t.Fatalf("the filter reads %q, want %q", v.whereIn, want)
	}
}

// A name typed in front of a condition completes there, and the condition
// after it stays.
func TestFilterCompletesTheNameAtTheCaret(t *testing.T) {
	t.Parallel()
	tt, v := openFilterTable(t, "label")
	focusFilter(t, tt)
	tt.Type(" = 'x' AND id > 0")
	typeAndComplete(tt, []ui.Key{ui.KeyHome}, "la", "!")
	if want := "label! = 'x' AND id > 0"; v.whereIn != want {
		t.Fatalf("the filter reads %q, want %q", v.whereIn, want)
	}
}

// A column whose name needs quotes completes quoted, the caret after the
// closing quote.
func TestFilterCompletionQuotesTheName(t *testing.T) {
	t.Parallel()
	tt, v := openFilterTable(t, "Order Date")
	focusFilter(t, tt)
	typeAndComplete(tt, nil, "Ord", " IS NULL")
	if want := `"Order Date" IS NULL`; v.whereIn != want {
		t.Fatalf("the filter reads %q, want %q", v.whereIn, want)
	}
}
