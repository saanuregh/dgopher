package app

import (
	"context"
	"sync/atomic"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"

	"github.com/egoist/mygo/ui"
)

// twoLiteApp adds two SQLite connections and chooses the second in the
// navigator.
func twoLiteApp(t *testing.T, a *App, tt *ui.Tester) (first, second string) {
	t.Helper()
	one := addConn(a, db.Config{ID: "one", Name: "one", Engine: db.SQLite, Database: writeSQL(t, "one.sqlite", "")})
	two := addConn(a, db.Config{ID: "two", Name: "two", Engine: db.SQLite, Database: writeSQL(t, "two.sqlite", "")})
	node := navNode{kind: nodeConn, conn: two.Config.ID}
	testutil.WaitFor(t, tt, "the connection row", func() bool {
		for i := range a.nav.tree.Rows() {
			if a.nav.tree.Item(i) == node {
				a.nav.tree.selectIndex(i)
				return true
			}
		}
		return false
	})
	return one.Config.ID, two.Config.ID
}

func pickerConns(a *App) []string {
	var ids []string
	p := a.dialogSlots.palette.Peek()
	if p == nil {
		return nil
	}
	for _, it := range p.shown {
		if it.conn != nil {
			ids = append(ids, it.conn.Config.ID)
		}
	}
	return ids
}

// Alt+Enter on Open URL asks which connection takes the import, the one
// chosen in the navigator first, then imports into the one picked.
func TestImportURLPicksConnection(t *testing.T) {
	duckhome.Isolate(t)
	fakeInstall(t)
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	one, two := twoLiteApp(t, a, tt)
	typeURL(t, a, tt, "s3://lake/orders.parquet")
	tt.Key(ui.Alt, ui.KeyEnter)
	tt.Frame()
	if got := pickerConns(a); len(got) != 2 || got[0] != two || got[1] != one {
		t.Fatalf("picker rows %q, want [%s %s]", got, two, one)
	}
	if a.dialogSlots.palette.Peek().index.Peek() != 0 {
		t.Fatalf("chosen row %d", a.dialogSlots.palette.Peek().index.Peek())
	}
	testutil.Snapshot(t, tt, "importurl-picker")
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the import dialog", func() bool { return a.dialogSlots.importing.Peek() != nil })
	if imp := a.dialogSlots.importing.Peek(); imp.conn.Config.ID != one || imp.path != "s3://lake/orders.parquet" {
		t.Fatalf("import into %q of %q", imp.conn.Config.ID, imp.path)
	}
}

// A bucket file's Import into a Connection… asks which connection too.
func TestImportURLPickerFromNavigator(t *testing.T) {
	installedAre(t, "httpfs", "aws")
	fakeLister(t, func(_ context.Context, prefix string, _ *atomic.Int64) (bucketPage, error) {
		return groupObjects(prefix, []string{prefix + "orders.parquet"}), nil
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeCredential())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	_, two := twoLiteApp(t, a, tt)
	tt.Frame()
	a.nav.expand(credNode(a, "lake"))
	testutil.WaitFor(t, tt, "the listing", func() bool { return tt.HasText("orders.parquet") })
	if err := tt.RightClick("orders.parquet"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Import into a Connection…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := pickerConns(a); len(got) != 2 || got[0] != two {
		t.Fatalf("picker rows %q", got)
	}
	if a.dialogSlots.importing.Peek() != nil {
		t.Fatal("imported before a connection was picked")
	}
}

// Esc closes the picker and imports nothing.
func TestImportURLPickerEscCancels(t *testing.T) {
	duckhome.Isolate(t)
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	twoLiteApp(t, a, tt)
	typeURL(t, a, tt, "s3://lake/orders.parquet")
	tt.Key(ui.Alt, ui.KeyEnter)
	tt.Frame()
	if len(pickerConns(a)) != 2 {
		t.Fatalf("no picker: %+v", a.dialogSlots.palette.Peek())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Frame()
	if a.dialogSlots.palette.Peek() != nil || a.dialogSlots.importing.Peek() != nil {
		t.Fatalf("palette %+v, importing %+v", a.dialogSlots.palette.Peek(), a.dialogSlots.importing.Peek())
	}
}
