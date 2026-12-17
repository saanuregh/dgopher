package designer

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/host/hosttest"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

var _ Host = (*hosttest.FakeHost)(nil)

type designerTab struct {
	cn *connection.Conn
	d  *Designer
}

func (t *designerTab) Title() string                { return t.d.name.Get() }
func (t *designerTab) Connection() *connection.Conn { return t.cn }
func (t *designerTab) CloseReason() string          { return "" }
func (t *designerTab) Close()                       { t.d.Cancel() }
func (t *designerTab) View()                        { t.d.View() }

// designHost is a host with a SQLite file holding a table of two rows.
func designHost(t *testing.T) (*hosttest.FakeHost, *ui.Tester, *connection.Conn) {
	t.Helper()
	a := hosttest.NewFakeHost(t)
	file := filepath.Join(t.TempDir(), "x.sqlite")
	os.WriteFile(file, nil, 0o600)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		a.View()
	}, 1300, 800)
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
// reviewed; its rows are kept and applied hears the new design.
func TestEditStructure(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	obj := db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}
	design, err := db.ReadTableDesign(context.Background(), cn.DB(), obj)
	if err != nil {
		t.Fatal(err)
	}
	var applied *db.TableDesign
	d := New(a, cn, "", &design, design, func(made db.TableDesign) { applied = &made })
	a.AddTab(&designerTab{cn: cn, d: d})
	tt.Frame()
	cols := d.cols.Peek()
	cols[1].name.Set("name")
	cols[2].typ.Set("REAL")
	if err := tt.Click("Add Column"); err != nil {
		t.Fatal(err)
	}
	d.cols.Peek()[3].name.Set("stock")
	tt.Frame()
	testutil.Snapshot(t, tt, "table-form")
	if _, err := d.change(); err != nil {
		t.Fatal(err)
	}
	if !d.Changed() {
		t.Fatal("form did not report changes")
	}
	if err := tt.Click("Review SQL…"); err != nil {
		t.Fatal(err)
	}
	if a.Confirm == nil || !strings.Contains(a.Confirm.Preview, `RENAME COLUMN "label" TO "name"`) || !strings.Contains(a.Confirm.Preview, "is made again") {
		t.Fatalf("the review: %+v", a.Confirm)
	}
	a.Confirm.OnConfirm()
	a.Confirm = nil
	testutil.WaitFor(t, tt, "applied", func() bool { return applied != nil })
	var name string
	var price float64
	if err := cn.DB().SQL.QueryRow(`SELECT name, price FROM items WHERE stock IS NULL ORDER BY id LIMIT 1`).Scan(&name, &price); err != nil || name != "pen" || price != 1.5 {
		t.Fatalf("rows: %q %v %v", name, price, err)
	}
	if len(a.Errors) != 0 {
		t.Fatal(a.Errors)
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
	d.name.Set("people")
	if err := tt.Click("Add Column"); err != nil {
		t.Fatal(err)
	}
	c1 := d.cols.Peek()[1]
	c1.name.Set("email")
	c1.nullable.Set(false)
	d.section.Set(designIndexes)
	tt.Frame()
	if err := tt.Click("Add Index"); err != nil {
		t.Fatal(err)
	}
	ix0 := d.indexes.Peek()[0]
	ix0.columns.Set([]string{"email"})
	ix0.unique.Set(true)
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
	testutil.WaitFor(t, tt, "the table's tab", func() bool {
		tb, ok := a.Tabs[0].(*hosttest.FakeTableTab)
		return ok && tb.Object.Name == "people" && tb.Page == host.TablePageStructure
	})
	if _, err := cn.DB().SQL.Exec(`INSERT INTO people (email) VALUES ('a@b'), ('a@b')`); err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("the unique index: %v", err)
	}
}

// The table form on a model's table saves to the model, not a database;
// an index the engine wrote is kept as written, not changed.
func TestModelTableForm(t *testing.T) {
	t.Parallel()
	h := hosttest.NewFakeHost(t)
	var saved []db.TableDesign
	start := db.TableDesign{Schema: "public", Name: "orders", Columns: []db.ColumnDesign{{Name: "id", Type: "bigint", PrimaryKey: true}},
		Indexes: []db.IndexDesign{{Name: "orders_lower", Columns: []string{"lower(code)"}, Definition: "CREATE INDEX orders_lower ON public.orders USING btree (lower(code))"}}}
	f := NewModelTableForm(h, db.Postgres, start, func() []string { return []string{"orders"} }, func(string) []string { return []string{"id"} },
		func(d db.TableDesign) error { saved = append(saved, d); return nil })
	if !f.d.indexes.Peek()[0].base.Read || f.Changed() {
		t.Fatalf("the form starts %+v", f.d.design())
	}
	appendRow(f.d.cols, f.d.newColumnRow(db.ColumnDesign{Name: "code", Type: "text", Nullable: true}))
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
	obj := db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}
	design, err := db.ReadTableDesign(context.Background(), cn.DB(), obj)
	if err != nil {
		t.Fatal(err)
	}
	d := New(a, cn, "", &design, design, func(db.TableDesign) {})
	a.AddTab(&designerTab{cn: cn, d: d})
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
	row := widgets.RowHeight(a.Settings().GridFontSize()) + 2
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
	if got := d.cols.Peek()[0].def.Peek(); got != "7" {
		t.Errorf("typing in the default's cell left %q", got)
	}
}

// Dropping and restoring a column, adding foreign keys and checks, and
// discarding changes update the form reactively without diagnostics.
func TestReactiveSectionsAndRestore(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	obj := db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}
	design, err := db.ReadTableDesign(context.Background(), cn.DB(), obj)
	if err != nil {
		t.Fatal(err)
	}
	d := New(a, cn, "", &design, design, func(db.TableDesign) {})
	a.AddTab(&designerTab{cn: cn, d: d})
	tt.Frame()

	// Drop a column and restore it from the dropped bar.
	if err := tt.Click("Drop price"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Restore price") {
		t.Fatalf("expected Restore price link, texts: %q", tt.Texts())
	}
	if err := tt.Click("Restore price"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("Restore price") {
		t.Fatalf("Restore price still shown after restore")
	}

	// Switch to Foreign Keys and Checks sections and add one of each.
	if err := tt.Click("Foreign Keys"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Add Foreign Key"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := len(d.fks.Peek()); got != 1 {
		t.Fatalf("expected 1 foreign key, got %d", got)
	}
	if err := tt.Click("Checks"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Add Check"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := len(d.chks.Peek()); got != 1 {
		t.Fatalf("expected 1 check, got %d", got)
	}

	// Discard Changes resets the form.
	if !d.Changed() {
		t.Fatal("expected form to report changes before discard")
	}
	if err := tt.Click("Discard Changes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if d.Changed() || len(d.fks.Peek()) != 0 || len(d.chks.Peek()) != 0 {
		t.Fatalf("discard did not reset form: changed=%v fks=%d chks=%d", d.Changed(), len(d.fks.Peek()), len(d.chks.Peek()))
	}
}

func TestDesignerInputsDisabledWhileApplying(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	obj := db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}
	design, err := db.ReadTableDesign(context.Background(), cn.DB(), obj)
	if err != nil {
		t.Fatal(err)
	}
	// Use Postgres engine on the Designer so Table comment is rendered too.
	d := New(a, cn, "", &design, design, func(db.TableDesign) {})
	d.engine = db.Postgres
	a.AddTab(&designerTab{cn: cn, d: d})
	tt.Frame()

	// Focus a column input before applying starts.
	if err := tt.Click("Default of id"); err != nil {
		t.Fatal(err)
	}
	tt.Type("1")
	tt.Frame()
	if got := d.cols.Peek()[0].def.Peek(); got != "1" {
		t.Fatalf("setup typing failed: %q", got)
	}

	canceled := false
	d.cancel = func() { canceled = true }
	d.applying.Set(true)
	tt.Frame()

	// Typing into the previously focused field must have no effect.
	tt.Type("999")
	tt.Frame()
	if got := d.cols.Peek()[0].def.Peek(); got != "1" {
		t.Fatalf("previously focused input accepted text while applying: %q", got)
	}

	// Clicking and typing into Table name, Table comment, and column fields must not edit them.
	origName := d.name.Peek()
	_ = tt.Click("Table name")
	tt.Type("renamed")
	tt.Frame()
	if d.name.Peek() != origName {
		t.Fatalf("Table name edited while applying: %q -> %q", origName, d.name.Peek())
	}

	_ = tt.Click("Table comment")
	tt.Type("note")
	tt.Frame()
	if d.comment.Peek() != "" {
		t.Fatalf("Table comment edited while applying: %q", d.comment.Peek())
	}

	colsBefore := len(d.cols.Peek())
	_ = tt.Click("Add Column")
	tt.Frame()
	if len(d.cols.Peek()) != colsBefore {
		t.Fatalf("Add Column clicked while applying: cols %d -> %d", colsBefore, len(d.cols.Peek()))
	}
	_ = tt.Click("Drop price")
	tt.Frame()
	if len(d.cols.Peek()) != colsBefore {
		t.Fatalf("Drop column clicked while applying: cols %d -> %d", colsBefore, len(d.cols.Peek()))
	}

	// Footer Cancel remains clickable while applying.
	if err := tt.Click("Cancel"); err != nil {
		t.Fatalf("Cancel not clickable while applying: %v", err)
	}
	if !canceled {
		t.Fatal("Cancel did not invoke d.cancel")
	}

	// Re-enables once applying finishes.
	d.applying.Set(false)
	tt.Frame()
	if err := tt.Click("Add Column"); err != nil {
		t.Fatalf("Add Column after applying finished: %v", err)
	}
	tt.Frame()
	if len(d.cols.Peek()) != colsBefore+1 {
		t.Fatalf("Add Column did not work after applying finished: %d", len(d.cols.Peek()))
	}
}

// Changing GridFont in settings reactively updates the Table Designer column
// row height and cell editor heights without remounting.
func TestDesignerGridFontReactive(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	obj := db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}
	design, err := db.ReadTableDesign(context.Background(), cn.DB(), obj)
	if err != nil {
		t.Fatal(err)
	}
	d := New(a, cn, "", &design, design, nil)
	a.AddTab(&designerTab{cn: cn, d: d})
	tt.Frame()

	nameBefore, ok := tt.AccessNamed("Column name")
	if !ok {
		t.Fatal("Column name input not found")
	}
	typeBefore, ok := tt.AccessNamed("Type of id")
	if !ok {
		t.Fatal("Type of id autocomplete not found")
	}
	wantSmall := widgets.RowHeight(a.Settings().GridFontSize())
	if nameBefore.Bounds.H != wantSmall || typeBefore.Bounds.H != wantSmall {
		t.Fatalf("initial heights name=%v type=%v, want %v", nameBefore.Bounds.H, typeBefore.Bounds.H, wantSmall)
	}

	a.Settings().GridFont = 22
	a.NotifySettingsChanged()
	tt.Frame()

	nameAfter, ok := tt.AccessNamed("Column name")
	if !ok {
		t.Fatal("Column name input missing after font change")
	}
	typeAfter, ok := tt.AccessNamed("Type of id")
	if !ok {
		t.Fatal("Type of id autocomplete missing after font change")
	}
	wantLarge := widgets.RowHeight(22)
	if wantLarge <= wantSmall {
		t.Fatalf("expected RowHeight(22)=%v > RowHeight(default)=%v", wantLarge, wantSmall)
	}
	if nameAfter.Bounds.H != wantLarge || typeAfter.Bounds.H != wantLarge {
		t.Fatalf("updated heights name=%v type=%v, want %v", nameAfter.Bounds.H, typeAfter.Bounds.H, wantLarge)
	}
}

func TestDesignerEnvBadgeAndTooltips(t *testing.T) {
	t.Parallel()
	a := hosttest.NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "db1", Name: "orders-db", Engine: db.Postgres, Env: db.Development})
	start := db.TableDesign{
		Schema: "public",
		Name:   "items",
		Columns: []db.ColumnDesign{
			{Was: "id", Name: "id", Type: "bigint", PrimaryKey: true, Nullable: false, AutoIncrement: true},
			{Was: "total", Name: "total", Type: "numeric", Generated: true, Nullable: true},
		},
	}
	was := CloneDesign(start)
	d := New(a, cn, "", &was, start, func(db.TableDesign) {})
	a.AddTab(&designerTab{cn: cn, d: d})
	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		a.View()
	}, 1300, 800)
	tt.Frame()

	// Development does not show compact EnvBadge.
	if tt.HasText("DEV") || tt.HasText("STAGING") || tt.HasText("PROD") {
		t.Fatalf("Development designer showed unexpected env badge: %q", tt.Texts())
	}

	// Changing environment to Staging and Production updates the toolbar reactively via TrackConn.
	cn.Config.Env = db.Staging
	cn.OnChange()
	tt.Frame()
	if !tt.HasText("STAGING") {
		t.Fatalf("Staging designer missing STAGING badge: %q", tt.Texts())
	}
	cn.Config.Env = db.Production
	cn.OnChange()
	tt.Frame()
	if !tt.HasText("PROD") || tt.HasText("STAGING") {
		t.Fatalf("Production designer badge wrong: %q", tt.Texts())
	}

	// Generated column Type is focusable (ReadOnly + Unavailable) with an explanatory tooltip.
	typInfo, ok := tt.AccessNamed("Type of total")
	if !ok {
		t.Fatal("Type of total autocomplete not found")
	}
	if !typInfo.Focusable || !typInfo.Disabled || !strings.Contains(typInfo.Description, "Generated") {
		t.Fatalf("Type of total access = %+v, want focusable+disabled with generated tooltip", typInfo)
	}

	// Domain-constrained checkboxes carry explanatory tooltips.
	var nullTips, autoTips []string
	for _, n := range tt.AccessAll() {
		if n.Role != ui.RoleCheckBox {
			continue
		}
		switch n.Name {
		case "Null":
			nullTips = append(nullTips, n.Description)
		case "Numbers its rows":
			autoTips = append(autoTips, n.Description)
		}
	}
	if len(nullTips) != 2 || !strings.Contains(nullTips[0], "Primary key") || !strings.Contains(nullTips[1], "Generated") {
		t.Fatalf("Null tooltips = %q, want Primary key and Generated reasons", nullTips)
	}
	if len(autoTips) != 2 || !strings.Contains(autoTips[0], "existing column") {
		t.Fatalf("Auto tooltips = %q, want existing column reason", autoTips)
	}

	// DuckDB existing table Primary key checkbox carries engine FixedKeysNote tooltip.
	aDuck := hosttest.NewFakeHost(t)
	cnDuck := aDuck.AddConn(db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"})
	duckWas := CloneDesign(start)
	dDuck := New(aDuck, cnDuck, "", &duckWas, start, func(db.TableDesign) {})
	aDuck.AddTab(&designerTab{cn: cnDuck, d: dDuck})
	ttDuck := testutil.NewTester(t, aDuck.View, 1300, 800)
	ttDuck.Frame()
	pkInfo, ok := ttDuck.AccessNamed("Primary key")
	if !ok {
		t.Fatal("DuckDB Primary key checkbox not found")
	}
	if !pkInfo.Disabled || !strings.Contains(pkInfo.Description, "DuckDB") {
		t.Fatalf("DuckDB existing Primary key access = %+v, want disabled with FixedKeysNote tooltip", pkInfo)
	}
}
