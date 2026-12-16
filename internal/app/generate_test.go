package app

import (
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"strings"
	"testing"
)

// The generate dialog writes the script of the objects chosen into an
// editor, in an order that runs.
func TestGenerateScript(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, "")
	for _, q := range []string{`CREATE TABLE lines (order_id INTEGER REFERENCES orders (id))`,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY)`, `CREATE TABLE scratch (x)`} {
		if _, err := cn.DB().SQL.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	a.openGenerate(cn, "", "main", generateScript)
	g := a.dialogSlots.generating.Peek()
	testutil.WaitFor(t, tt, "the objects", func() bool { return !g.loading.Peek() && tt.HasText("scratch") })
	testutil.Snapshot(t, tt, "generate-script")
	g.filter.Set("scr")
	tt.Frame()
	if err := tt.Click("None"); err != nil {
		t.Fatal(err)
	}
	g.filter.Set("")
	if err := tt.Click("Open in Editor"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the script", func() bool { _, ok := a.ActiveTab().(*query.Tab); return ok })
	text := a.ActiveTab().(*query.Tab).Editor.Text()
	if strings.Contains(text, "scratch") || strings.Index(text, "CREATE TABLE orders") > strings.Index(text, "CREATE TABLE lines") {
		t.Fatalf("script:\n%s", text)
	}
	if a.dialogSlots.generating.Peek() != nil {
		t.Fatal("the dialog stays open")
	}
}
