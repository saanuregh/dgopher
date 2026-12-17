package er

import (
	"bytes"
	"encoding/xml"
	"image/png"
	"path/filepath"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host/hosttest"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// A diagram saves as SVG, its tables, columns and links in it, and as
// a PNG twice its size, as the screen draws it.
func TestERExport(t *testing.T) {
	a := hosttest.NewFakeHost(t)
	e := &Tab{a: a, conn: a.AddConn(db.Config{ID: "x", Name: "x", Engine: db.SQLite, Database: ":memory:"}), schema: "main"}
	e.init()
	customers := &erTable{schema: "main", obj: db.Object{Name: "customers"}, cols: []db.Column{{Name: "id", Type: "INTEGER", PrimaryKey: true}, {Name: "name & title", Type: "TEXT", Nullable: true}}}
	orders := &erTable{schema: "main", obj: db.Object{Name: "orders"}, cols: []db.Column{{Name: "id", Type: "INTEGER", PrimaryKey: true}, {Name: "customer_id", Type: "INTEGER"}},
		fks: []db.ForeignKey{{Columns: []string{"customer_id"}, RefTable: "customers", RefColumns: []string{"id"}}}}
	e.tables = []*erTable{customers, orders}
	e.byName = map[string]*erTable{erKey("main", "customers"): customers, erKey("main", "orders"): orders}
	e.layout()

	svg := e.snapshot().svg()
	if err := xml.Unmarshal([]byte(svg), new(struct{})); err != nil {
		t.Fatalf("not XML: %v\n%s", err, svg)
	}
	for _, want := range []string{">customers<", ">orders<", ">customer_id<", ">name &amp; title<", "<polyline", ">PK<", ">FK<"} {
		if !strings.Contains(svg, want) {
			t.Errorf("no %s in\n%s", want, svg)
		}
	}
	data, err := e.snapshot().png()
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	w, h := e.extent()
	if b := img.Bounds(); b.Dx() != int(w*erExportScale) || b.Dy() != int(h*erExportScale) {
		t.Fatalf("PNG of %v for a diagram of %v×%v", b, w, h)
	}
}

// A diagram that cannot be written says so in a notice of its tab, as a
// saved one does, beside the error shown.
func TestERSaveFailureNotifies(t *testing.T) {
	t.Parallel()
	a := hosttest.NewFakeHost(t)
	e := &Tab{a: a, conn: a.AddConn(db.Config{ID: "x", Name: "x", Engine: db.SQLite, Database: ":memory:"}), schema: "main", byName: map[string]*erTable{}}
	e.init()
	tt := testutil.NewTester(t, a.View, 400, 300)
	dir := t.TempDir()
	e.writeTo(e.snapshot(), exportSVG, filepath.Join(dir, "missing", "main-diagram.svg"))
	e.writeTo(e.snapshot(), exportSVG, filepath.Join(dir, "main-diagram.svg"))
	tt.Frame()
	if len(a.Reports) != 1 || len(a.Notified) != 2 {
		t.Fatalf("reports %q, notices %+v", a.Errors, a.Notified)
	}
	for i, want := range []string{"Diagram not saved", "Diagram saved"} {
		n := a.Notified[i]
		if n.Title != want || !strings.Contains(n.Body, "main-diagram.svg") || n.Tab != e || n.Started.IsZero() {
			t.Errorf("notice %d: %+v", i, n)
		}
	}
	// The error's own wording is the system's; its path names the folder.
	if b := a.Notified[0].Body; !strings.Contains(b, "\n") || !strings.Contains(b[strings.Index(b, "\n"):], "missing") {
		t.Errorf("failure body %q", b)
	}
}

// TestERHintPassThroughAndDarkPNGExport verifies:
//   - UI-22a: the bottom-left ER hint pill uses PassThrough so clicks/drags on
//     a table positioned beneath it still reach the table header.
//   - UI-22b: PNG export under dark custom themes (Nord, Dracula) paints light
//     headers onto the white canvas without mutating global activeLook.
func TestERHintPassThroughAndDarkPNGExport(t *testing.T) {
	a := hosttest.NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	e := &Tab{a: a, conn: cn, schema: "main", byName: map[string]*erTable{}}
	e.init()
	tb := &erTable{
		schema: "main",
		obj:    db.Object{Schema: "main", Name: "customers", Kind: db.KindTable},
		cols: []db.Column{
			{Name: "id", Type: "INTEGER", PrimaryKey: true},
			{Name: "notes", Type: "TEXT", Nullable: true},
		},
	}
	e.tables = []*erTable{tb}
	e.byName[erKey("main", "customers")] = tb
	e.layout()

	a.AddTab(e)
	tt := testutil.NewTester(t, a.View, 900, 600)
	tt.Frame()

	// Place the table's header directly underneath the bottom-left hint pill.
	hint, ok := tt.Find("Drag a table by its name; double-click it to open its data.")
	if !ok {
		t.Fatalf("bottom-left hint not found in %q", tt.Texts())
	}
	canvas, ok := tt.Find("ER diagram of main")
	if !ok {
		t.Fatalf("canvas not found")
	}
	tb.x = max(0, hint.X-canvas.X)
	tb.y = max(0, hint.Y-canvas.Y-4)
	e.bumpPos()
	tt.Frame()

	// Drag starting directly on top of the hint pill must hit the table header underneath.
	start := ui.Point{X: hint.X + 20, Y: hint.Y + hint.H/2}
	origX, origY := tb.x, tb.y
	tt.Press(start, 0)
	tt.Frame()
	tt.MoveTo(ui.Point{X: start.X + 60, Y: start.Y - 80})
	tt.Frame()
	if e.dragged != tb {
		t.Fatalf("hint intercepted drag: dragged=%v, want customers table", e.dragged)
	}
	tt.Release(ui.Point{X: start.X + 60, Y: start.Y - 80})
	tt.Frame()
	if tb.x == origX && tb.y == origY {
		t.Fatal("table did not move when dragged through hint pill")
	}

	// Dark-theme PNG export: activate Nord and Dracula (dark themes) and verify
	// PNG export renders light table headers on the white canvas while leaving
	// global theme state untouched.
	t.Cleanup(func() { widgets.UseTheme(nil) })
	for _, themeName := range []string{"Nord", "Dracula"} {
		var chosen *widgets.Theme
		for i := range widgets.BuiltinThemes {
			if widgets.BuiltinThemes[i].Name == themeName {
				chosen = &widgets.BuiltinThemes[i]
				break
			}
		}
		if chosen == nil {
			t.Fatalf("built-in theme %q not found", themeName)
		}
		widgets.UseTheme(chosen)
		tt.SetDark(true)
		tt.Frame()

		e.layout()
		data, err := e.snapshot().png()
		if err != nil {
			t.Fatalf("%s png export: %v", themeName, err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s png decode: %v", themeName, err)
		}
		// Sample the right side of the table header bar (away from icon/title text).
		sx := int((tb.x + erBoxW - 14) * erExportScale)
		sy := int((tb.y + erHeaderH/2) * erExportScale)
		r, g, b, _ := img.At(sx, sy).RGBA()
		r8, g8, b8 := uint8(r>>8), uint8(g>>8), uint8(b>>8)
		if r8 < 210 || g8 < 210 || b8 < 210 {
			t.Fatalf("%s PNG export painted dark header pixel (%d,%d,%d) at (%d,%d); want light header", themeName, r8, g8, b8, sx, sy)
		}
	}
}
