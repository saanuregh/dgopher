package dataview

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// designHost is a host with a SQLite file holding a table of two rows.
func designHost(t *testing.T) (*FakeHost, *ui.Tester, *connection.Conn) {
	t.Helper()
	a := NewFakeHost(t)
	file := filepath.Join(t.TempDir(), "x.sqlite")
	os.WriteFile(file, nil, 0o600)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(a.View, 1300, 800)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	for _, q := range []string{`CREATE TABLE items (id INTEGER PRIMARY KEY, label TEXT, price TEXT)`,
		`INSERT INTO items (label, price) VALUES ('pen', '1.5'), ('ink', '3')`} {
		if _, err := cn.DB().SQL.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return a, tt, cn
}

// The structure of a table changes in its form, once its SQL is
// reviewed; the table's tab then shows it as it now is, its rows kept.
func TestEditStructure(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}, PageStructure)
	tb := a.Tabs[0].(*TableTab)
	testutil.WaitFor(t, tt, "the structure", func() bool { return tb.columns != nil })
	if err := tt.Click("Edit Structure"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the form", func() bool { return tb.design != nil })
	d := tb.design
	d.now.Columns[1].Name = "name"
	d.now.Columns[2].Type = "REAL"
	if err := tt.Click("Add Column"); err != nil {
		t.Fatal(err)
	}
	d.now.Columns[3].Name = "stock"
	tt.Frame()
	testutil.Snapshot(t, tt, "table-form")
	if _, err := d.change(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tb.CloseReason(), "not been applied") {
		t.Fatalf("closing with changes: %q", tb.CloseReason())
	}
	if err := tt.Click("Review SQL…"); err != nil {
		t.Fatal(err)
	}
	if a.Confirm == nil || !strings.Contains(a.Confirm.Preview, `RENAME COLUMN "label" TO "name"`) || !strings.Contains(a.Confirm.Preview, "is made again") {
		t.Fatalf("the review: %+v", a.Confirm)
	}
	a.Confirm.OnConfirm()
	a.Confirm = nil
	testutil.WaitFor(t, tt, "the table again", func() bool { next, ok := a.Tabs[0].(*TableTab); return ok && next != tb && next.columns != nil })
	var name string
	var price float64
	if err := cn.DB().SQL.QueryRow(`SELECT name, price FROM items WHERE stock IS NULL ORDER BY id LIMIT 1`).Scan(&name, &price); err != nil || name != "pen" || price != 1.5 {
		t.Fatalf("rows: %q %v %v", name, price, err)
	}
	if len(a.Errors) != 0 {
		t.Fatal(a.Errors)
	}
}

// A read-only connection's table offers no form.
func TestEditStructureReadOnly(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	cn.Config.ReadOnly = true
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}, PageStructure)
	tb := a.Tabs[0].(*TableTab)
	testutil.WaitFor(t, tt, "the structure", func() bool { return tb.columns != nil && tt.HasText("The connection is read-only.") })
	tb.editStructure()
	tt.Frame()
	if tb.design != nil || tb.readingDesign {
		t.Fatal("a read-only table is edited")
	}
}

// A new table is designed in a tab of its own, which becomes the
// table's once it is made.
func TestNewTable(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	OpenNewTable(a, cn, "", "main")
	nt := a.Tabs[0].(*TableDesignTab)
	tt.Frame()
	if nt.CloseReason() != "" {
		t.Fatalf("an untouched design: %q", nt.CloseReason())
	}
	d := nt.design
	d.now.Name = "people"
	if err := tt.Click("Add Column"); err != nil {
		t.Fatal(err)
	}
	d.now.Columns[1].Name, d.now.Columns[1].Nullable = "email", false
	d.section = designIndexes
	tt.Frame()
	if err := tt.Click("Add Index"); err != nil {
		t.Fatal(err)
	}
	d.now.Indexes[0].Columns, d.now.Indexes[0].Unique = []string{"email"}, true
	tt.Frame()
	testutil.Snapshot(t, tt, "new-table")
	if nt.Title() != "people (new)" || nt.CloseReason() == "" {
		t.Fatalf("title %q, close reason %q", nt.Title(), nt.CloseReason())
	}
	if err := tt.Click("Review SQL…"); err != nil {
		t.Fatal(err)
	}
	if a.Confirm == nil || !strings.Contains(a.Confirm.Preview, `CREATE UNIQUE INDEX "main"."people_idx" ON "people" ("email")`) {
		t.Fatalf("the review: %+v", a.Confirm)
	}
	a.Confirm.OnConfirm()
	a.Confirm = nil
	testutil.WaitFor(t, tt, "the table's tab", func() bool { tb, ok := a.Tabs[0].(*TableTab); return ok && tb.Object.Name == "people" })
	if _, err := cn.DB().SQL.Exec(`INSERT INTO people (email) VALUES ('a@b'), ('a@b')`); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("the unique index: %v", err)
	}
}

// The table form on a model's table saves to the model, not a database;
// an index the engine wrote is kept as written, not changed.
func TestModelTableForm(t *testing.T) {
	t.Parallel()
	h := NewFakeHost(t)
	var saved []db.TableDesign
	start := db.TableDesign{Schema: "public", Name: "orders", Columns: []db.ColumnDesign{{Name: "id", Type: "bigint", PrimaryKey: true}},
		Indexes: []db.IndexDesign{{Name: "orders_lower", Columns: []string{"lower(code)"}, Definition: "CREATE INDEX orders_lower ON public.orders USING btree (lower(code))"}}}
	f := NewModelTableForm(h, db.Postgres, start, func() []string { return []string{"orders"} }, func(string) []string { return []string{"id"} },
		func(d db.TableDesign) error { saved = append(saved, d); return nil })
	if !f.d.now.Indexes[0].Read || f.Changed() {
		t.Fatalf("the form starts %+v", f.d.now)
	}
	f.d.now.Columns = append(f.d.now.Columns, db.ColumnDesign{Name: "code", Type: "text", Nullable: true})
	f.d.apply()
	if len(saved) != 1 || len(saved[0].Columns) != 2 || saved[0].Indexes[0].Definition == "" || f.Changed() {
		t.Fatalf("saved %+v", saved)
	}
}

// A referential action and its label in the form map to each other; an
// unknown one shows as the default.
func TestReferentialActions(t *testing.T) {
	t.Parallel()
	if want := []string{"Default", "Restrict", "Cascade", "Set null", "Set default"}; !slices.Equal(actionLabels, want) {
		t.Fatalf("labels %q", actionLabels)
	}
	for _, c := range []struct{ label, action string }{
		{"Default", ""}, {"Restrict", "RESTRICT"}, {"Cascade", "CASCADE"}, {"Set null", "SET NULL"}, {"Set default", "SET DEFAULT"},
	} {
		if got := actionOf(c.label); got != c.action {
			t.Errorf("actionOf(%q) = %q, want %q", c.label, got, c.action)
		}
		if got := actionLabel(c.action); got != c.label {
			t.Errorf("actionLabel(%q) = %q, want %q", c.action, got, c.label)
		}
	}
	for _, label := range []string{"", "restrict", "No action"} {
		if got := actionOf(label); got != "" {
			t.Errorf("actionOf(%q) = %q", label, got)
		}
	}
	for _, action := range []string{"NO ACTION", "cascade", "unknown"} {
		if got := actionLabel(action); got != "Default" {
			t.Errorf("actionLabel(%q) = %q", action, got)
		}
	}
}

// The columns of a table's design are a grid: rows as dense as the data
// grid's, and cells that take the window's width, where a form of boxes
// took a row and a half each and left half the window empty.
func TestDesignColumnsAreAGrid(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}, PageStructure)
	tb := a.Tabs[0].(*TableTab)
	testutil.WaitFor(t, tt, "the structure", func() bool { return tb.columns != nil })
	if err := tt.Click("Edit Structure"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the form", func() bool { return tb.design != nil })
	tt.Frame()
	var names, defaults []ui.Rect
	for _, n := range tt.AccessAll() {
		switch {
		case n.Name == "Column name":
			names = append(names, n.Bounds)
		case strings.HasPrefix(n.Name, "Default of "):
			defaults = append(defaults, n.Bounds)
		}
	}
	if len(names) < 3 || len(defaults) != len(names) {
		t.Fatalf("%d names and %d defaults show", len(names), len(defaults))
	}
	row := RowHeight(a.Settings().GridFontSize()) + 2
	if pitch := names[1].Y - names[0].Y; pitch > row {
		t.Errorf("a column takes %v px, more than a grid's row and its line (%v)", pitch, row)
	}
	// SQLite keeps no comments: the default's is the last cell of text.
	if last := defaults[0]; last.X+last.W < 1300*0.8 {
		t.Errorf("the default's cell ends at %v of a 1300 px window: the grid leaves the rest empty", last.X+last.W)
	}
	// A cell is typed in as a grid's is.
	if err := tt.Click("Default of id"); err != nil {
		t.Fatal(err)
	}
	tt.Type("7")
	tt.Frame()
	if got := tb.design.now.Columns[0].Default; got != "7" {
		t.Errorf("typing in the default's cell left %q", got)
	}
}
