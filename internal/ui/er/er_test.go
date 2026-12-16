package er

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/pins"
	"dgopher/internal/ui/host/hosttest"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

var _ Host = (*hosttest.FakeHost)(nil)

// erSchema draws n tables of a few to many columns, each referring to
// some of those before it, the first to itself and the last two to each
// other, in a cycle.
func erSchema(t *testing.T, n int, seed uint64) (*hosttest.FakeHost, *ui.Tester, *Tab) {
	t.Helper()
	a := hosttest.NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	r := rand.New(rand.NewPCG(seed, seed))
	e := &Tab{a: a, conn: cn, schema: "main", byName: map[string]*erTable{}}
	e.init()
	for i := range n {
		tb := &erTable{schema: "main", obj: db.Object{Schema: "main", Name: fmt.Sprintf("t%d", i), Kind: db.KindTable}}
		for c := range r.IntN(20) {
			tb.cols = append(tb.cols, db.Column{Name: fmt.Sprintf("c%d", c), Type: "int"})
		}
		for j := range i {
			if r.IntN(4) == 0 {
				tb.fks = append(tb.fks, db.ForeignKey{Columns: []string{"c0"}, RefTable: fmt.Sprintf("t%d", j), RefColumns: []string{"c0"}})
			}
		}
		e.tables = append(e.tables, tb)
		e.byName[erKey("main", tb.obj.Name)] = tb
	}
	e.tables[0].fks = append(e.tables[0].fks, db.ForeignKey{Columns: []string{"c0"}, RefTable: "t0"})
	e.tables[n-2].fks = append(e.tables[n-2].fks, db.ForeignKey{Columns: []string{"c0"}, RefTable: fmt.Sprintf("t%d", n-1)})
	e.tables[n-1].fks = append(e.tables[n-1].fks, db.ForeignKey{Columns: []string{"c0"}, RefTable: fmt.Sprintf("t%d", n-2)})
	e.layout()
	a.AddTab(e)
	tt := testutil.NewTester(t, a.View, 1400, 900)
	tt.Frame()
	return a, tt, e
}

// boxes are the tables' boxes, by name, in the canvas. Those the window
// shows in full are checked to be drawn as large as the layout takes
// them to be, which the rest are then taken to be too.
func boxes(t *testing.T, tt *ui.Tester, e *Tab) map[string]ui.Rect {
	t.Helper()
	canvas, _ := tt.Find("Table " + e.tables[0].obj.Name)
	canvas.X, canvas.Y = canvas.X-e.tables[0].x+e.scroll.X(), canvas.Y-e.tables[0].y+e.scroll.Y()
	out := map[string]ui.Rect{}
	checked := 0
	for _, tb := range e.tables {
		r := ui.Rect{X: tb.x, Y: tb.y, W: erBoxW, H: tb.height()}
		if drawn, ok := tt.Find("Table " + tb.obj.Name); ok && drawn.Y+r.H < 850 && drawn.X+r.W < 1350 {
			checked++
			if drawn.H != r.H || drawn.X-canvas.X != r.X || drawn.Y-canvas.Y != r.Y {
				t.Fatalf("%s is drawn at %v, laid out at %v", tb.obj.Name, drawn, r)
			}
		}
		out[tb.obj.Name] = r
	}
	if checked == 0 {
		t.Fatal("no table is drawn in full")
	}
	return out
}

func noOverlap(t *testing.T, boxes map[string]ui.Rect) {
	t.Helper()
	for a, ra := range boxes {
		for b, rb := range boxes {
			if a < b && ra.X < rb.X+rb.W && rb.X < ra.X+ra.W && ra.Y < rb.Y+rb.H && rb.Y < ra.Y+ra.H {
				t.Fatalf("%s %v overlaps %s %v", a, ra, b, rb)
			}
		}
	}
}

func TestERLayoutNeverOverlaps(t *testing.T) {
	t.Parallel()
	for _, n := range []int{2, 7, 30, 64} {
		for seed := range uint64(5) {
			_, tt, e := erSchema(t, n, seed)
			noOverlap(t, boxes(t, tt, e))
		}
	}
}

// A table dropped on another settles beside it, near the drop.
func TestERDropSettles(t *testing.T) {
	t.Parallel()
	_, tt, e := erSchema(t, 12, 1)
	before := boxes(t, tt, e)
	from, _ := tt.Find("Table t5")
	onto, _ := tt.Find("Table t0")
	tt.Press(ui.Point{X: from.X + 20, Y: from.Y + 10}, 0)
	tt.Frame()
	tt.MoveTo(ui.Point{X: from.X + 30, Y: from.Y + 20})
	tt.Frame()
	tt.MoveTo(ui.Point{X: onto.X + 20, Y: onto.Y + 15})
	tt.Frame()
	if e.dragged == nil {
		t.Fatal("the drag did not start")
	}
	tt.Release(ui.Point{X: onto.X + 20, Y: onto.Y + 15})
	tt.Frame()
	tt.Frame()
	after := boxes(t, tt, e)
	noOverlap(t, after)
	moved, target := after["t5"], before["t0"]
	if moved == before["t5"] {
		t.Fatal("t5 did not move")
	}
	if dx, dy := moved.X-target.X, moved.Y-target.Y; dx*dx+dy*dy > 600*600 {
		t.Fatalf("t5 settled at %v, far from the drop on t0 %v", moved, target)
	}
	testutil.Snapshot(t, tt, "er-drop")
}

// linkSchema shows orders, whose customer_id points at customers.
func linkSchema(t *testing.T) (*hosttest.FakeHost, *ui.Tester, *Tab) {
	t.Helper()
	a := hosttest.NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	e := &Tab{a: a, conn: cn, schema: "main", byName: map[string]*erTable{}}
	e.init()
	customers := &erTable{schema: "main", obj: db.Object{Schema: "main", Name: "customers", Kind: db.KindTable},
		cols: []db.Column{{Name: "id", Type: "int", PrimaryKey: true}, {Name: "name", Type: "text"}}}
	orders := &erTable{schema: "main", obj: db.Object{Schema: "main", Name: "orders", Kind: db.KindTable},
		cols: []db.Column{{Name: "id", Type: "int", PrimaryKey: true}, {Name: "customer_id", Type: "int"}},
		fks:  []db.ForeignKey{{Name: "orders_customer_fk", Columns: []string{"customer_id"}, RefTable: "customers", RefColumns: []string{"id"}, OnDelete: "CASCADE"}}}
	for _, tb := range []*erTable{customers, orders} {
		e.tables = append(e.tables, tb)
		e.byName[erKey("main", tb.obj.Name)] = tb
	}
	e.layout()
	a.AddTab(e)
	tt := testutil.NewTester(t, a.View, 1400, 900)
	tt.Frame()
	return a, tt, e
}

// The pointer near a line is on it, within a few DIPs; far, on none.
func TestERLinkHit(t *testing.T) {
	t.Parallel()
	_, _, e := linkSchema(t)
	conns := e.connectors(ui.Rect{})
	if len(conns) != 1 {
		t.Fatalf("%d connectors", len(conns))
	}
	a, b := conns[0].pts[0], conns[0].pts[1]
	mid := ui.Point{X: (a.X + b.X) / 2, Y: (a.Y + b.Y) / 2}
	if i := linkAt(conns, mid.X, mid.Y+3); i != 0 {
		t.Fatalf("near the line: %d", i)
	}
	if i := linkAt(conns, mid.X, mid.Y+30); i != -1 {
		t.Fatalf("far from the line: %d", i)
	}
}

// Resting on a line shows its foreign key's card.
func TestERLinkCard(t *testing.T) {
	t.Parallel()
	_, tt, e := linkSchema(t)
	canvas, ok := tt.Find("ER diagram of main")
	if !ok {
		t.Fatalf("no canvas: %q", tt.Texts())
	}
	conns := e.connectors(ui.Rect{})
	a, b := conns[0].pts[0], conns[0].pts[1]
	tt.MoveTo(ui.Point{X: canvas.X + (a.X+b.X)/2, Y: canvas.Y + (a.Y+b.Y)/2})
	tt.Frame()
	tt.Advance(widgets.DefaultHoverDelay)
	tt.Frame()
	tt.Frame()
	for _, s := range []string{"orders_customer_fk", "orders.customer_id", "customers.id", "CASCADE"} {
		if !tt.HasText(s) {
			t.Errorf("no %q in %q", s, tt.Texts())
		}
	}
}

// Alt+click on a line shows its card at once.
func TestERLinkAltClick(t *testing.T) {
	t.Parallel()
	_, tt, e := linkSchema(t)
	canvas, _ := tt.Find("ER diagram of main")
	conns := e.connectors(ui.Rect{})
	a, b := conns[0].pts[0], conns[0].pts[1]
	p := ui.Point{X: canvas.X + (a.X+b.X)/2, Y: canvas.Y + (a.Y+b.Y)/2}
	tt.Press(p, ui.Alt)
	tt.Release(p)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("orders_customer_fk") {
		t.Fatalf("no card: %q", tt.Texts())
	}
}

func TestERDiagram(t *testing.T) {
	testutil.Integration(t)
	testutil.SeedPostgres(t)
	a := hosttest.NewFakeHost(t)
	cn := a.AddConn(testutil.PGConfig())
	tt := testutil.NewTester(t, a.View, 1360, 760)
	Open(a, cn, "", "shop")
	testutil.WaitFor(t, tt, "diagram", func() bool {
		return len(a.Tabs) == 1 && !a.Tabs[0].(*Tab).loading
	})
	e := a.Tabs[0].(*Tab)
	if e.err != "" || len(e.tables) != 2 {
		t.Fatalf("diagram %q %d", e.err, len(e.tables))
	}
	// orders refers to customers: it stands to its right.
	orders, customers := e.byName[erKey("shop", "orders")], e.byName[erKey("shop", "customers")]
	if orders.x <= customers.x {
		t.Errorf("layout: orders at %v, customers at %v", orders.x, customers.x)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "er-diagram")
}

// The ER diagram's engine rules: which engines allow editing foreign keys.
func TestPinEREditable(t *testing.T) {
	t.Parallel()
	pinEngines := []db.Engine{db.Postgres, db.MySQL, db.ClickHouse, db.SQLite, db.DuckDB, db.Redis, db.MongoDB, "unknown"}
	pins.Values(t, "er editable", map[string]string{
		"postgres":   "",
		"mysql":      "",
		"clickhouse": "ClickHouse has no foreign keys.",
		"sqlite":     "",
		"duckdb":     "",
		"redis":      "",
		"mongodb":    "",
		"unknown":    "",
	}, func(add func(key, got string)) {
		a := hosttest.NewFakeHost(t)
		for _, e := range pinEngines {
			cn := a.AddConn(db.Config{ID: "c-" + string(e), Name: "c", Engine: e, Host: "h"})
			tab := &Tab{conn: cn}
			add(string(e), tab.editable())
		}
	})
}

func TestERConnectorsCached(t *testing.T) {
	t.Parallel()
	_, tt, e := linkSchema(t)
	c1 := e.cachedConnectors()
	if len(c1) != 1 {
		t.Fatalf("expected 1 connector, got %d", len(c1))
	}
	c2 := e.cachedConnectors()
	if len(c2) != 1 || &c1[0] != &c2[0] {
		t.Fatal("cachedConnectors recomputed without schemaVer or posVer change")
	}

	// Hovering over the canvas reuses the cache cleanly without reactivity diagnostics.
	canvas, _ := tt.Find("ER diagram of main")
	a, b := c1[0].pts[0], c1[0].pts[1]
	tt.MoveTo(ui.Point{X: canvas.X + (a.X+b.X)/2, Y: canvas.Y + (a.Y+b.Y)/2})
	tt.Frame()
	if c3 := e.cachedConnectors(); &c3[0] != &c1[0] {
		t.Fatal("pointer hover invalidated cached connectors")
	}

	// Moving a table bumps posVer and recomputes connector geometry.
	orders := e.byName[erKey("main", "orders")]
	e.moveTo(orders, orders.x+100, orders.y+40)
	c4 := e.cachedConnectors()
	if &c4[0] == &c1[0] || c4[0].pts[0] == c1[0].pts[0] {
		t.Fatalf("moveTo did not recompute connectors: before=%v after=%v", c1[0].pts, c4[0].pts)
	}

	// Bumping schemaVer also invalidates the cache.
	e.bumpSchema()
	c5 := e.cachedConnectors()
	if &c5[0] == &c4[0] {
		t.Fatal("bumpSchema did not invalidate cached connectors")
	}
}
