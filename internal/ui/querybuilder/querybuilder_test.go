package querybuilder

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host/hosttest"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

type qbHost struct {
	*hosttest.FakeHost
	builder *ui.Signal[*Dialog]
}

func newQBHost(t *testing.T) *qbHost {
	h := &qbHost{
		FakeHost: hosttest.NewFakeHost(t),
		builder:  ui.NewSignal[*Dialog](nil),
	}
	h.Overlay = func() {
		ui.DynamicOn(h.builder.Get, func(d *Dialog) {
			if d == nil {
				return
			}
			d.View(h)
			open := d.OpenSignal()
			ui.Watch(open.Get, func(on, _ bool) {
				if !on && !open.Peek() && h.builder.Peek() == d {
					h.builder.Set(nil)
				}
			})
		})
	}
	return h
}

// A query built of a table, a table it refers to joined by its key, a
// column summed, a condition, an order and a limit runs as written.
func TestQueryBuilder(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "shop.sqlite")
	os.WriteFile(file, nil, 0o600)
	a := newQBHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.View, 1300, 900)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	for _, q := range []string{
		`CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT)`,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER REFERENCES customers (id), total REAL)`,
		`CREATE TABLE items (id INTEGER PRIMARY KEY, order_id INTEGER REFERENCES orders (id))`,
		`INSERT INTO customers VALUES (1, 'Ada'), (2, 'Linus')`,
		`INSERT INTO orders VALUES (1, 1, 10), (2, 1, 20), (3, 2, 3)`,
	} {
		if _, err := cn.DB().SQL.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	b := Open(a, cn, "", db.Object{Schema: "main", Name: "orders", Kind: db.KindTable})
	a.builder.Set(b)
	testutil.WaitFor(t, tt, "the table", func() bool { return !b.tables[0].loading && len(b.schemaTables) > 0 })
	cands := b.candidates()
	i := slices.IndexFunc(cands, func(c qbCandidate) bool { return c.name == "customers" && c.on != nil })
	if i < 0 || !slices.ContainsFunc(cands, func(c qbCandidate) bool { return c.name == "items" && c.on != nil }) {
		t.Fatalf("candidates %+v", cands)
	}
	b.addTable(a, cands[i].schema, cands[i].name, cands[i].on)
	testutil.WaitFor(t, tt, "the join", func() bool { return !b.tables[1].loading })
	b.setChosen("customers.name", true)
	b.setChosen("orders.total", true)
	b.columns[1].agg.Set("sum")
	b.addCond(dataview.FilterCond{Column: "orders.total", Op: ">", Value: "5"})
	b.addSort("sum_total", 1)
	b.limit.Set("10")
	sql, err := b.sql()
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT "customers"."name",
       SUM("orders"."total") AS "sum_total"
FROM "main"."orders" "orders"
JOIN "main"."customers" "customers" ON "customers"."id" = "orders"."customer_id"
WHERE "orders"."total" > 5
GROUP BY "customers"."name"
ORDER BY "sum_total" DESC
LIMIT 10`
	if sql != want {
		t.Fatalf("built\n%s\nwant\n%s", sql, want)
	}
	var name string
	var total float64
	if err := cn.DB().SQL.QueryRow(sql).Scan(&name, &total); err != nil || name != "Ada" || total != 30 {
		t.Fatalf("ran as %q %v: %v", name, total, err)
	}
	tt.Frame()
	if btn, ok := tt.Find("Open in Editor"); !ok {
		t.Fatalf("missing Open in Editor button: %q", tt.Texts())
	} else if bottom := btn.Y + btn.H; bottom > 900-2*widgets.DialogPad {
		t.Fatalf("Query Builder action bar overflows Modal bottom padding: btn bottom=%v > %v", bottom, 900-2*widgets.DialogPad)
	}
	testutil.Snapshot(t, tt, "query-builder")

	// The joined table goes with its column and its condition.
	b.addCond(dataview.FilterCond{Column: "customers.name", Op: "=", Value: "Ada"})
	b.removeTable(b.tables[1])
	if len(b.tables) != 1 || len(b.columns) != 1 || len(b.conds) != 1 {
		t.Fatalf("after removing customers: %d tables, columns %+v, conditions %+v", len(b.tables), b.columns, b.conds)
	}
	if sql, err := b.sql(); err != nil || strings.Contains(sql, "customers") {
		t.Fatalf("without customers: %s %v", sql, err)
	}

	// A sort by a column taken out of the result goes with it.
	b.addSort("orders.id", 0)
	b.setChosen("orders.id", true)
	tt.Frame()
	if len(b.sorts) != 2 {
		t.Fatalf("sorts %+v", b.sorts)
	}
	b.setChosen("orders.id", false)
	b.pruneSorts(b.sortChoices())
	if len(b.sorts) != 1 || b.sorts[0].label.Peek() != "sum_total" {
		t.Fatalf("sorts after taking orders.id out: %+v", b.sorts)
	}

	// Columns of one name are named apart, with their tables' aliases.
	b.addTable(a, "main", "orders", nil)
	testutil.WaitFor(t, tt, "orders again", func() bool { return !b.tables[1].loading })
	b.columns = nil
	b.colKeys = widgets.RowKeys{}
	bumpVer(b.colsVer)
	b.conds, b.condKeys = nil, widgets.RowKeys{}
	bumpVer(b.condsVer)
	b.setChosen("orders.id", true)
	b.setChosen("orders2.id", true)
	b.setChosen("orders.total", true)
	b.setChosen("orders2.total", true)
	b.columns[2].agg.Set("sum")
	b.columns[3].agg.Set("sum")
	b.pruneSorts(b.sortChoices())
	if len(b.sorts) != 0 {
		t.Fatalf("sorts by sum_total, renamed: %+v", b.sorts)
	}
	if got := b.sortChoices(); !slices.Equal(got, []string{"orders_id", "orders2_id", "orders_sum_total", "orders2_sum_total"}) {
		t.Fatalf("named %q", got)
	}
	b.addSort("orders2_sum_total", 0)
	sql, err = b.sql()
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := cn.DB().SQL.Query(sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	} else {
		rows.Close()
	}

	// Without the connection nothing is written, and nothing breaks.
	pool := cn.Store
	cn.Store = nil
	if got := b.sortChoices(); got != nil {
		t.Fatalf("disconnected, sorted by %q", got)
	}
	if _, err := b.sql(); err == nil {
		t.Fatal("built a query disconnected")
	}
	cn.Store = pool
}

// A table whose name holds a dot is found by its columns, and goes alone.
func TestQueryBuilderDottedName(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "dots.sqlite")
	os.WriteFile(file, nil, 0o600)
	a := newQBHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.View, 1300, 900)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	for _, q := range []string{`CREATE TABLE "a.b" (id INTEGER PRIMARY KEY, n INTEGER)`, `CREATE TABLE a (id INTEGER PRIMARY KEY)`} {
		if _, err := cn.DB().SQL.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	b := Open(a, cn, "", db.Object{Schema: "main", Name: "a", Kind: db.KindTable})
	a.builder.Set(b)
	testutil.WaitFor(t, tt, "the table", func() bool { return !b.tables[0].loading })
	b.addTable(a, "main", "a.b", nil)
	testutil.WaitFor(t, tt, "the dotted table", func() bool { return !b.tables[1].loading })
	b.setChosen("a.id", true)
	b.setChosen("a.b.n", true)
	sql, err := b.sql()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sql, `"a.b"."n"`) {
		t.Fatalf("built\n%s", sql)
	}
	if _, err := cn.DB().SQL.Exec(sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	b.removeTable(b.tables[1])
	if len(b.columns) != 1 || b.columns[0].label != "a.id" {
		t.Fatalf("after removing a.b, columns %+v", b.columns)
	}
}

// The builder closes at Escape as it opened, once its table is read, and
// asks once a column is chosen.
func TestQueryBuilderKeepsEdits(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "b.sqlite")
	os.WriteFile(file, nil, 0o600)
	a := newQBHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.View, 1000, 800)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	if _, err := cn.DB().SQL.Exec(`CREATE TABLE orders (id INTEGER PRIMARY KEY, total REAL)`); err != nil {
		t.Fatal(err)
	}
	open := func() *Dialog {
		b := Open(a, cn, "", db.Object{Schema: "main", Name: "orders", Kind: db.KindTable})
		a.builder.Set(b)
		testutil.WaitFor(t, tt, "the table", func() bool { return !b.tables[0].loading })
		return b
	}
	open()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.builder.Peek() != nil {
		t.Fatalf("an untouched builder asks: %q", tt.Texts())
	}
	b := open()
	b.tables[0].chosen[1].Set(true)
	b.setChosen("orders.total", true)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.builder.Peek() != b || !tt.HasText("Discard your changes?") {
		t.Fatalf("an edited builder closed: %q", tt.Texts())
	}
	// Copy SQL and Open in Editor work from the UI, and Open in Editor closes without asking.
	if err := tt.Click("Keep Editing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Copy SQL"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !strings.Contains(a.Clipboard, `SELECT "orders"."total"`) {
		t.Fatalf("copied %q", a.Clipboard)
	}
	if err := tt.Click("Open in Editor"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.Queries) != 1 || !strings.Contains(a.Queries[0], `SELECT "orders"."total"`) {
		t.Fatalf("opened queries %q", a.Queries)
	}
	if a.builder.Peek() != nil {
		t.Fatalf("Open in Editor left builder open: %q", tt.Texts())
	}
}

// Oracle rejects AS on table aliases; QueryBuilder omits AS on table aliases
// while keeping AS on column aliases.
func TestQueryBuilderOracleNoAS(t *testing.T) {
	t.Parallel()
	a := newQBHost(t)
	cn := a.AddConn(db.Config{ID: "ora", Name: "ora", Engine: db.Oracle, Host: "localhost", Database: "FREEPDB1"})
	cn.Store = &db.DB{Config: cn.Config, Dialect: db.DialectOf(db.Oracle)}
	customers := &qbTable{
		schema: "HR", name: "CUSTOMERS", alias: "CUSTOMERS",
		cols: []db.Column{{Name: "ID"}, {Name: "NAME"}},
	}
	customers.addOn(qbOn{column: "ID", other: "ORDERS.CUSTOMER_ID"})
	b := &Dialog{
		conn: cn,
		tables: []*qbTable{
			{
				schema: "HR", name: "ORDERS", alias: "ORDERS",
				cols: []db.Column{{Name: "ID"}, {Name: "CUSTOMER_ID"}, {Name: "TOTAL"}},
			},
			customers,
		},
		columns: []*qbColumn{
			{label: "CUSTOMERS.NAME"},
			{label: "ORDERS.TOTAL", agg: ui.NewSignal("sum")},
		},
	}
	got, err := b.sql()
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT "CUSTOMERS"."NAME",
       SUM("ORDERS"."TOTAL") AS "sum_TOTAL"
FROM "HR"."ORDERS" "ORDERS"
JOIN "HR"."CUSTOMERS" "CUSTOMERS" ON "CUSTOMERS"."ID" = "ORDERS"."CUSTOMER_ID"
GROUP BY "CUSTOMERS"."NAME"`
	if got != want {
		t.Fatalf("built\n%s\nwant\n%s", got, want)
	}
}

// Cancel respects DismissGuard on edited QueryBuilder dialogs, async join
// candidates do not steal focus, and BETWEEN rows stay within narrow dialogs.
func TestQueryBuilderCancelRespectsDismissGuard(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "qb.sqlite")
	os.WriteFile(file, nil, 0o600)
	a := newQBHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	const winW = 760
	tt := testutil.NewTester(t, a.View, winW, 800)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	for _, q := range []string{
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, total REAL)`,
		`CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT)`,
	} {
		if _, err := cn.DB().SQL.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}

	open := func() *Dialog {
		b := Open(a, cn, "", db.Object{Schema: "main", Name: "orders", Kind: db.KindTable})
		a.builder.Set(b)
		testutil.WaitFor(t, tt, "the table", func() bool { return !b.tables[0].loading && len(b.schemaTables) > 0 })
		tt.Frame()
		return b
	}

	// Untouched dialog closes cleanly on Cancel without prompting.
	open()
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.builder.Peek() != nil {
		t.Fatalf("untouched builder stayed open after Cancel: %q", tt.Texts())
	}

	// Edited dialog asks before discarding when Cancel is clicked.
	b := open()
	b.tables[0].chosen[1].Set(true)
	b.setChosen("orders.total", true)
	tt.Frame()
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.builder.Peek() != b || !tt.HasText("Discard your changes?") {
		t.Fatalf("Cancel bypassed DismissGuard on edited builder: builder=%v texts=%q", a.builder.Peek(), tt.Texts())
	}
	if err := tt.Click("Keep Editing"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.builder.Peek() != b {
		t.Fatal("Keep Editing closed the builder")
	}

	// Async candidate arrival does not steal focus from the user's active control.
	lim, ok := tt.AccessByRole(ui.RoleTextField, "Limit")
	if !ok {
		t.Fatal("Limit text field not found")
	}
	tt.ClickAt(ui.Point{X: lim.Bounds.X + lim.Bounds.W/2, Y: lim.Bounds.Y + lim.Bounds.H/2})
	tt.Frame()
	if got, ok := tt.AccessByRole(ui.RoleTextField, "Limit"); !ok || !got.Focused {
		t.Fatalf("Limit did not take focus: ok=%v info=%+v", ok, got)
	}
	savedSchema := b.schemaTables
	b.schemaTables = nil
	bumpVer(b.tablesVer)
	tt.Frame()
	b.schemaTables = savedSchema
	bumpVer(b.tablesVer)
	tt.Frame()
	tt.Frame()
	if got, ok := tt.AccessByRole(ui.RoleTextField, "Limit"); !ok || !got.Focused {
		t.Fatalf("async Table to join Select stole focus from Limit: ok=%v info=%+v", ok, got)
	}

	// BETWEEN condition row wraps cleanly within the narrow dialog width.
	b.addCond(dataview.FilterCond{Column: "orders.total", Op: "is between", Value: "10", To: "50"})
	tt.Frame()
	tt.Frame()
	secondVal, ok := tt.AccessNamed("Second value")
	if !ok {
		t.Fatalf("missing Second value input: %q", tt.Texts())
	}
	if secondVal.Bounds.W == 0 || secondVal.Bounds.X+secondVal.Bounds.W > winW {
		t.Errorf("BETWEEN Second value overflowed %dpx dialog: %+v", winW, secondVal.Bounds)
	}

	// Confirming Discard on Cancel closes the dialog.
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Discard"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.builder.Peek() != nil {
		t.Fatalf("builder did not close after Discard: %q", tt.Texts())
	}
}

// QueryBuilder groups its four sections with ui.Fieldset so assistive
// technology exposes each section as a named RoleGroup.
func TestQueryBuilderFieldsets(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "fs.sqlite")
	os.WriteFile(file, nil, 0o600)
	a := newQBHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, a.View, 1200, 800)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	if _, err := cn.DB().SQL.Exec(`CREATE TABLE orders (id INTEGER PRIMARY KEY, total REAL)`); err != nil {
		t.Fatal(err)
	}
	b := Open(a, cn, "", db.Object{Schema: "main", Name: "orders", Kind: db.KindTable})
	a.builder.Set(b)
	testutil.WaitFor(t, tt, "the table", func() bool { return !b.tables[0].loading })
	tt.Frame()

	for _, legend := range []string{"Tables", "Columns", "Rows where", "Order and limit"} {
		if grp, ok := tt.AccessByRole(ui.RoleGroup, legend); !ok || grp.Bounds.W == 0 {
			t.Errorf("missing ui.Fieldset RoleGroup %q: ok=%v info=%+v", legend, ok, grp)
		}
	}
}
