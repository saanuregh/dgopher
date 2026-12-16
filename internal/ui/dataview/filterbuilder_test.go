package dataview

import (
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
)

// The filter builder writes the conditions chosen as the rows' filter.
func TestFilterBuilder(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	cn.DB().SQL.Exec(`INSERT INTO items (label, price) VALUES ('100%_pure', '9'), (NULL, '2')`)
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}, PageData)
	tb := a.Tabs[0].(*TableTab)
	v := tb.view
	testutil.WaitFor(t, tt, "the rows", func() bool { return len(v.src.Rows) == 4 })
	if err := tt.Click("Build a filter from conditions"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	b := v.builder.Peek()
	setBuilderRow(b, 0, FilterCond{Column: "price", Op: "is between", Value: "2", To: "9"})
	if err := tt.Click("Condition"); err != nil {
		t.Fatal(err)
	}
	setBuilderRow(b, 1, FilterCond{Column: "label", Op: "contains", Value: "%_"})
	tt.Frame()
	testutil.Snapshot(t, tt, "filter-builder")
	tt.SetDark(true)
	tt.Frame()
	testutil.Snapshot(t, tt, "filter-builder-dark")
	tt.SetDark(false)
	tt.Frame()
	if err := tt.Click("Apply"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the filtered rows", func() bool { return v.where != "" && len(v.src.Rows) == 1 })
	if !strings.Contains(v.whereIn.Peek(), `"price" BETWEEN 2 AND 9 AND CAST("label" AS TEXT) LIKE '%\%\_%' ESCAPE '\'`) {
		t.Fatalf("filter %q", v.whereIn.Peek())
	}
	b.any = 1
	b.join.Set("or")
	replaceBuilderRows(b, []FilterCond{{Column: "label", Op: "is NULL"}, {Column: "label", Op: "is one of", Value: "pen, ink"}})
	where, err := b.where(v)
	if err != nil || where != `("label" IS NULL) OR ("label" IN ('pen', 'ink'))` {
		t.Fatalf("%q %v", where, err)
	}
	replaceBuilderRows(b, []FilterCond{{Column: "label", Op: "="}})
	if _, err := b.where(v); err == nil {
		t.Fatal("a condition without its value")
	}
}

func setBuilderRow(b *filterBuilder, i int, bc FilterCond) {
	r := b.rows[i]
	r.col.Set(bc.Column)
	r.op.Set(bc.Op)
	r.value.Set(bc.Value)
	r.to.Set(bc.To)
	r.sql, r.shown = bc.sql, bc.shown
	b.syncConds(false)
	b.bump()
}

func replaceBuilderRows(b *filterBuilder, conds []FilterCond) {
	for len(b.rows) > 0 {
		b.removeAt(len(b.rows) - 1)
	}
	for _, bc := range conds {
		b.appendCond(bc)
	}
	b.syncConds(false)
}

// Opened, the builder shows the filter of the rows: the conditions it
// applied, a filter typed as its SQL, and the Filter menu's conditions,
// sent again as they were while unchanged.
func TestFilterBuilderShowsTheFilter(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}, PageData)
	v := a.Tabs[0].(*TableTab).view
	testutil.WaitFor(t, tt, "the rows", func() bool { return len(v.src.Rows) == 2 })
	toggle := func() {
		t.Helper()
		if err := tt.Click("Build a filter from conditions"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}

	// The builder's own conditions come back as they were.
	toggle()
	setBuilderRow(v.builder.Peek(), 0, FilterCond{Column: "label", Op: "is one of", Value: "pen, ink"})
	if err := tt.Click("Apply"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the filter applied", func() bool { return v.where != "" && !v.loading })
	toggle()
	toggle()
	if got := v.builder.Peek().syncConds(false); len(got) != 1 || got[0].Column != "label" || got[0].Op != "is one of" || got[0].Value != "pen, ink" {
		t.Fatalf("builder's conditions not shown: %+v", got)
	}

	// A filter typed shows as its SQL, applied as typed.
	toggle()
	v.whereIn.Set("price > 2")
	v.setFilter(func() { v.where, v.typedWhere, v.menuFilters = v.whereIn.Peek(), v.whereIn.Peek(), nil })
	testutil.WaitFor(t, tt, "the typed filter", func() bool { return v.where == "price > 2" && !v.loading })
	toggle()
	if got := v.builder.Peek().syncConds(false); len(got) != 1 || got[0].Column != "" || got[0].sql != "price > 2" {
		t.Fatalf("typed filter not shown: %+v", got)
	}
	if where, err := v.builder.Peek().where(v); err != nil || where != "price > 2" {
		t.Fatalf("typed filter written %q %v", where, err)
	}

	// A condition of the Filter menu, added while the builder shows, shows
	// in it; unchanged, its SQL is sent as the menu wrote it.
	v.addFilter(rowCond{col: 1, op: "=", vals: []any{"pen"}})
	testutil.WaitFor(t, tt, "the menu's filter", func() bool { return len(v.menuFilters) == 1 && !v.loading })
	tt.Frame()
	got := v.builder.Peek().syncConds(false)
	if len(got) != 2 || got[1].Column != "label" || got[1].Op != "=" || got[1].Value != "pen" || !got[1].applied() {
		t.Fatalf("menu's filter not shown: %+v", got)
	}
	want := "(price > 2) AND (" + v.menuFilters[0].sql + ")"
	if where, err := v.builder.Peek().where(v); err != nil || where != want {
		t.Fatalf("menu's filter written %q %v, want %q", where, err, want)
	}
	// Changed, it is written from what it shows.
	v.builder.Peek().rows[1].value.Set("ink")
	if where, _ := v.builder.Peek().where(v); !strings.Contains(where, `"label" = 'ink'`) {
		t.Fatalf("changed condition written %q", where)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "filter-builder-prefilled")
}

// The clear-filter button is there once a filter is set, and goes once it
// is cleared.
func TestFilterClearAppears(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}, PageData)
	v := a.Tabs[0].(*TableTab).view
	testutil.WaitFor(t, tt, "the rows", func() bool { return len(v.src.Rows) == 2 })
	const clear = "Clear the filter"
	if _, ok := tt.Find(clear); ok {
		t.Fatal("Clear the filter shown with no filter")
	}
	v.whereIn.Set("price > 2")
	v.setFilter(func() { v.where, v.typedWhere, v.menuFilters = v.whereIn.Peek(), v.whereIn.Peek(), nil })
	testutil.WaitFor(t, tt, "the filtered rows", func() bool { return !v.loading && len(v.src.Rows) == 1 })
	testutil.WaitFor(t, tt, "the button", func() bool { _, ok := tt.Find(clear); return ok })
	v.clearFilters(-1)
	testutil.WaitFor(t, tt, "the button gone", func() bool { _, ok := tt.Find(clear); return !ok })
}

// Comma-only values for "is one of" and "is not one of" are rejected instead
// of producing invalid IN () / NOT IN (), while trailing or extra commas in
// non-empty lists still work.
func TestFilterBuilderCommaOnlyIn(t *testing.T) {
	t.Parallel()
	expr := func(col string) (string, bool) { return `"` + col + `"`, true }
	for _, op := range []string{"is one of", "is not one of"} {
		for _, val := range []string{"", ",", " , , "} {
			got, err := CondsSQL(db.SQLite, false, []FilterCond{{Column: "label", Op: op, Value: val}}, expr)
			if err == nil {
				t.Errorf("CondsSQL(%q, %q) = %q, want error", op, val, got)
			} else if err.Error() != "enter a value for label" {
				t.Errorf("CondsSQL(%q, %q) err = %q, want %q", op, val, err.Error(), "enter a value for label")
			}
		}
	}
	if got, err := CondsSQL(db.SQLite, false, []FilterCond{{Column: "label", Op: "is one of", Value: "pen, , ink,"}}, expr); err != nil || got != `"label" IN ('pen', 'ink')` {
		t.Fatalf("non-empty in with extra commas: got %q, err %v", got, err)
	}
	if got, err := CondsSQL(db.SQLite, false, []FilterCond{{Column: "label", Op: "is not one of", Value: "a, , b,"}}, expr); err != nil || got != `("label" NOT IN ('a', 'b') OR "label" IS NULL)` {
		t.Fatalf("non-empty notin with extra commas: got %q, err %v", got, err)
	}
}
