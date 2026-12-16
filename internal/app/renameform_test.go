package app

import (
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"strings"
	"testing"
)

// A table and a column are renamed from the navigator, through the
// policy: at once in development, once agreed on production.
func TestRenameInDatabase(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, db.Development)
	if _, err := cn.DB().SQL.Exec(`CREATE TABLE orders (id INTEGER PRIMARY KEY, total REAL)`); err != nil {
		t.Fatal(err)
	}
	obj := db.Object{Schema: "main", Name: "orders", Kind: db.KindTable}
	a.askRenameInDatabase(cn, "", "orders", func(name string) (string, error) {
		return db.RenameObjectSQL(cn.DB().Dialect, obj, name)
	})
	if err := a.dialogSlots.renaming.Peek().rename(" "); err == nil {
		t.Fatal("an empty name was taken")
	}
	if err := a.dialogSlots.renaming.Peek().rename("sales"); err != nil {
		t.Fatal(err)
	}
	var n int
	testutil.WaitFor(t, tt, "the table renamed", func() bool {
		return cn.DB().SQL.QueryRow(`SELECT count(*) FROM sales`).Scan(&n) == nil
	})

	cn.Config.Env = db.Production
	a.askRenameInDatabase(cn, "", "total", func(name string) (string, error) {
		return db.RenameColumnSQL(cn.DB().Dialect, "main", "sales", "total", name), nil
	})
	if err := a.dialogSlots.renaming.Peek().rename("amount"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the confirmation", func() bool { return a.confirm.Peek() != nil })
	if !strings.Contains(a.confirm.Peek().Preview, `RENAME COLUMN "total" TO "amount"`) {
		t.Fatalf("confirmation: %q", a.confirm.Peek().Preview)
	}
	a.confirm.Peek().OnConfirm()
	a.confirm.Clear()
	testutil.WaitFor(t, tt, "the column renamed", func() bool {
		return cn.DB().SQL.QueryRow(`SELECT count(amount) FROM sales`).Scan(&n) == nil
	})
}
