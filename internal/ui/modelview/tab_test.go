package modelview

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/designer"
	"dgopher/internal/ui/host/hosttest"

	"github.com/egoist/mygo/ui"
)

// A model built from a schema shows its tables, writes its DDL, and
// compares with the schema once it changes; the migration, confirmed,
// makes the schema like the model again, and an update makes the model
// like the schema.
func TestModelTab(t *testing.T) {
	h := hosttest.NewFakeHost(t)
	file := filepath.Join(t.TempDir(), "shop.sqlite")
	os.WriteFile(file, nil, 0o600)
	cn := h.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, h.View, 1280, 800)
	h.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	exec := func(stmts ...string) {
		t.Helper()
		for _, q := range stmts {
			if _, err := cn.DB().SQL.Exec(q); err != nil {
				t.Fatal(q, err)
			}
		}
	}
	exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER REFERENCES customers (id), total NUMERIC)`,
		`INSERT INTO customers VALUES (1, 'Ada')`, `INSERT INTO orders VALUES (1, 1, 10)`)
	tables, _, err := datamodel.Build(context.Background(), cn.DB(), "main", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := &datamodel.Model{Name: "Shop", Engine: db.SQLite, Tables: tables, Source: &datamodel.Source{Connection: "lite", Schema: "main"}}
	path := datamodel.File(h.Project, "", m.Name)
	if _, err := m.Save(path, nil); err != nil {
		t.Fatal(err)
	}
	tab, err := Open(h, h.Project, path)
	if err != nil {
		t.Fatal(err)
	}
	h.AddTab(tab)
	tt.Frame()
	testutil.Snapshot(t, tt, "model-tab")

	gen := newGenerateForm(tab)
	tab.generating.Set(gen)
	tt.Frame()
	if !strings.Contains(gen.text, `CREATE TABLE "main"."orders"`) {
		t.Fatalf("the script:\n%s", gen.text)
	}
	gen.engine.Set(db.Postgres.Label())
	tt.Frame()
	if !strings.Contains(gen.text, "PostgreSQL") || !strings.Contains(gen.text, "bigint") {
		t.Fatalf("the script for PostgreSQL:\n%s", gen.text)
	}
	tab.generating.Set(nil)

	// The schema changes: a column is added, and one table dropped.
	exec(`ALTER TABLE customers ADD COLUMN email TEXT`)
	f := newCompareForm(tab)
	if f.conn.Peek() != "lite" || f.schema.Peek() != "main" {
		t.Fatalf("compare with %q %q", f.conn.Peek(), f.schema.Peek())
	}
	tab.comparing.Set(f)
	tab.runCompare(f)
	testutil.WaitFor(t, tt, "the comparison", func() bool { return tab.result.Peek() != nil })
	if d := tab.result.Peek().diffs[0]; d.Name != "customers" || d.State != datamodel.Changed {
		t.Fatalf("diffs %+v", tab.result.Peek().diffs)
	}
	testutil.Snapshot(t, tt, "model-compare")

	tab.result.Peek().drop.Set(true)
	tab.applyMigration()
	if h.Confirm == nil || !strings.Contains(h.Confirm.Preview, "customers") {
		t.Fatalf("not asked: %+v", h.Confirm)
	}
	h.Confirm.Answered = true
	h.Confirm.OnConfirm()
	h.Confirm.Open.Set(false)
	r := tab.result.Peek()
	testutil.WaitFor(t, tt, "the migration", func() bool { return tab.result.Peek() != r && !tab.result.Peek().applying.Peek() })
	for _, d := range tab.result.Peek().diffs {
		if d.State != datamodel.Same {
			t.Fatalf("after the migration: %+v", tab.result.Peek().diffs)
		}
	}
	var name string
	if err := cn.DB().SQL.QueryRow(`SELECT name FROM customers`).Scan(&name); err != nil || name != "Ada" {
		t.Fatalf("the rows of customers: %q %v", name, err)
	}

	// Designed in the model: a table added, changed, and dropped.
	tab.result.Set(nil)
	tab.edit(-1)
	if err := tab.saveTable(db.TableDesign{Schema: "main", Name: "items", Columns: []db.ColumnDesign{designer.FirstColumn(db.SQLite)}}); err != nil {
		t.Fatal(err)
	}
	if err := tab.saveTable(db.TableDesign{Schema: "main", Name: "orders", Columns: []db.ColumnDesign{designer.FirstColumn(db.SQLite)}}); err == nil {
		t.Fatal("two tables of one name")
	}
	tab.edit(tab.table.Peek())
	items := tab.m.Tables[tab.table.Peek()]
	items.Columns = append(items.Columns, db.ColumnDesign{Name: "qty", Type: "INTEGER", Nullable: true})
	if err := tab.saveTable(items); err != nil || tab.form.Peek() != nil {
		t.Fatal(err)
	}
	if saved, _ := datamodel.Load(path); len(saved.Tables) != 3 {
		t.Fatalf("saved %+v", saved.Tables)
	} else if it, _ := saved.Table("main", "items"); len(it.Columns) != 2 {
		t.Fatalf("items %+v", it)
	}
	tab.confirmDrop.Set(true)
	testutil.WaitFor(t, tt, "the question", func() bool { return testutil.HasTextContaining(tt, "from the model?") })
	if err := tt.Click("Drop"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tab.m.Table("main", "items"); ok || tab.confirmDrop.Peek() {
		t.Fatalf("items not dropped: %+v", tab.m.Tables)
	}

	exec(`ALTER TABLE customers ADD COLUMN phone TEXT`)
	tab.update()
	testutil.WaitFor(t, tt, "the update", func() bool { return !tab.updating.Peek() })
	saved, err := datamodel.Load(path)
	if err != nil || tab.err.Peek() != "" {
		t.Fatal(err, tab.err.Peek())
	}
	if c, _ := saved.Table("main", "customers"); len(c.Columns) != 3 || c.Columns[2].Name != "phone" {
		t.Fatalf("customers after the update: %+v", c.Columns)
	}
}

// A MySQL model takes a connection since set to MariaDB as its own: it
// compares with it and updates from it.
func TestModelKeepsFlavorsConnection(t *testing.T) {
	h := hosttest.NewFakeHost(t)
	// Nothing listens on port 1: the update goes as far as connecting.
	cn := h.AddConn(db.Config{ID: "maria", Name: "maria", Engine: db.MariaDB, Host: "127.0.0.1", Port: 1})
	tt := testutil.NewTester(t, h.View, 1280, 800)
	m := &datamodel.Model{Name: "Shop", Engine: db.MySQL, Source: &datamodel.Source{Connection: "maria", Database: "shop", Schema: "shop"}}
	path := datamodel.File(h.Project, "", m.Name)
	if _, err := m.Save(path, nil); err != nil {
		t.Fatal(err)
	}
	tab, err := Open(h, h.Project, path)
	if err != nil {
		t.Fatal(err)
	}
	h.AddTab(tab)
	if f := newCompareForm(tab); len(f.conns) != 1 || f.conn.Peek() != "maria" || f.schema.Peek() != "shop" {
		t.Fatalf("compare with %d connections, %q %q", len(f.conns), f.conn.Peek(), f.schema.Peek())
	}
	tab.update()
	if !tab.updating.Peek() || tab.err.Peek() != "" {
		t.Fatalf("the update says %q", tab.err.Peek())
	}
	testutil.WaitFor(t, tt, "the connection", func() bool { return cn.Status == connection.StatusFailed })
}

// Disabled buttons say why they are disabled.
func TestDisabledReasons(t *testing.T) {
	f := &compareForm{with: ui.NewSignal(withDatabase), conn: ui.NewSignal(""), running: ui.NewSignal(false)}
	if why := f.whyNotCompare(); !strings.Contains(why, "connection") {
		t.Fatalf("Compare: %q", why)
	}
	f.running.Set(true)
	if why := f.whyNotCompare(); why == "" {
		t.Fatal("Compare while running: no reason")
	}
	if why := whyNoMigration(false, false, false); !strings.Contains(why, "differs") {
		t.Fatalf("no difference: %q", why)
	}
	if why := whyNoMigration(true, true, false); why == "" {
		t.Fatal("applying: no reason")
	}
	if why := whyNoMigration(true, false, true); !strings.Contains(why, "read-only") {
		t.Fatalf("read-only: %q", why)
	}
	if why := whyNoMigration(true, false, false); why != "" {
		t.Fatalf("enabled: %q", why)
	}
	if why := whyNotUpdate(true, true); why == "" {
		t.Fatal("updating: no reason")
	}
	if why := whyNotUpdate(false, false); !strings.Contains(why, "connection") {
		t.Fatalf("no source: %q", why)
	}
}

func TestModelTabReloadAndUpdateResetState(t *testing.T) {
	h := hosttest.NewFakeHost(t)
	file := filepath.Join(t.TempDir(), "shop.sqlite")
	os.WriteFile(file, nil, 0o600)
	cn := h.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, h.View, 1280, 800)
	h.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	exec := func(stmts ...string) {
		t.Helper()
		for _, q := range stmts {
			if _, err := cn.DB().SQL.Exec(q); err != nil {
				t.Fatal(q, err)
			}
		}
	}
	exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`,
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, total NUMERIC)`)
	tables, _, err := datamodel.Build(context.Background(), cn.DB(), "main", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := &datamodel.Model{Name: "Shop", Engine: db.SQLite, Tables: tables, Source: &datamodel.Source{Connection: "lite", Schema: "main"}}
	path := datamodel.File(h.Project, "", m.Name)
	if _, err := m.Save(path, nil); err != nil {
		t.Fatal(err)
	}
	tab, err := Open(h, h.Project, path)
	if err != nil {
		t.Fatal(err)
	}
	h.AddTab(tab)
	tt.Frame()

	// Reload against an empty, no-source model must cancel in-flight migration
	// and clear every modal, form, selection, and comparison state.
	cancelled := false
	tab.table.Set(1)
	tab.edit(1)
	tab.confirmUpdate.Set(true)
	tab.confirmDrop.Set(true)
	tab.comparing.Set(newCompareForm(tab))
	tab.generating.Set(newGenerateForm(tab))
	r := newComparison("lite, main", nil, nil, nil, "", "")
	r.cancel = func() { cancelled = true }
	r.applying.Set(true)
	tab.result.Set(r)

	empty := &datamodel.Model{Name: "Shop", Engine: db.SQLite}
	if _, err := empty.Save(path, tab.was); err != nil {
		t.Fatal(err)
	}
	tab.Reload()
	if !cancelled {
		t.Fatal("Reload did not cancel running migration")
	}
	if tab.result.Peek() != nil || tab.form.Peek() != nil || tab.comparing.Peek() != nil || tab.generating.Peek() != nil {
		t.Fatalf("Reload left transient state: result=%v form=%v comparing=%v generating=%v", tab.result.Peek(), tab.form.Peek(), tab.comparing.Peek(), tab.generating.Peek())
	}
	if tab.editing.Peek() != -1 || tab.confirmDrop.Peek() || tab.confirmUpdate.Peek() || tab.table.Peek() != 0 {
		t.Fatalf("Reload left flags/indices: editing=%d confirmDrop=%v confirmUpdate=%v table=%d", tab.editing.Peek(), tab.confirmDrop.Peek(), tab.confirmUpdate.Peek(), tab.table.Peek())
	}
	tt.Frame()

	// Defensive modal and editing-index guards: even if flags/indices are stale, View must not panic.
	tab.confirmUpdate.Set(true)
	tab.confirmDrop.Set(true)
	tab.edit(-1)
	tab.editing.Set(5)
	tt.Frame()
	if tab.confirmUpdate.Peek() || tab.confirmDrop.Peek() {
		t.Fatalf("stale confirm dialogs stayed open: confirmUpdate=%v confirmDrop=%v", tab.confirmUpdate.Peek(), tab.confirmDrop.Peek())
	}
	tab.form.Set(nil)
	tab.editing.Set(-1)

	// Restore the 2-table model with source, shrink the DB to 1 table, and run update()
	// while editing the second table and confirmDrop is open.
	if _, err := m.Save(path, tab.was); err != nil {
		t.Fatal(err)
	}
	tab.Reload()
	if len(tab.m.Tables) != 2 {
		t.Fatalf("expected 2 tables after reload, got %d", len(tab.m.Tables))
	}
	exec(`DROP TABLE orders`)
	tab.table.Set(1)
	tab.edit(1)
	tab.confirmDrop.Set(true)
	tab.comparing.Set(newCompareForm(tab))
	tab.generating.Set(newGenerateForm(tab))

	tab.update()
	testutil.WaitFor(t, tt, "update completes", func() bool { return !tab.updating.Peek() })
	if tab.err.Peek() != "" {
		t.Fatalf("update failed: %s", tab.err.Peek())
	}
	if len(tab.m.Tables) != 1 {
		t.Fatalf("expected 1 table after update, got %d", len(tab.m.Tables))
	}
	if tab.form.Peek() != nil || tab.editing.Peek() != -1 || tab.confirmDrop.Peek() || tab.confirmUpdate.Peek() || tab.comparing.Peek() != nil || tab.generating.Peek() != nil || tab.table.Peek() != 0 {
		t.Fatalf("update did not reset state: form=%v editing=%d confirmDrop=%v confirmUpdate=%v comparing=%v generating=%v table=%d",
			tab.form.Peek(), tab.editing.Peek(), tab.confirmDrop.Peek(), tab.confirmUpdate.Peek(), tab.comparing.Peek(), tab.generating.Peek(), tab.table.Peek())
	}
	tt.Frame()

	// Dropping the last table clamps tab.table immediately and renders cleanly.
	tab.table.Set(0)
	tab.confirmDrop.Set(true)
	testutil.WaitFor(t, tt, "drop prompt", func() bool { return testutil.HasTextContaining(tt, "from the model?") })
	if err := tt.Click("Drop"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(tab.m.Tables) != 0 || tab.table.Peek() != 0 || tab.confirmDrop.Peek() {
		t.Fatalf("after dropping last table: len=%d table=%d confirmDrop=%v", len(tab.m.Tables), tab.table.Peek(), tab.confirmDrop.Peek())
	}
}

func TestModelTabCloseCancelsApply(t *testing.T) {
	h := hosttest.NewFakeHost(t)
	file := filepath.Join(t.TempDir(), "shop.sqlite")
	os.WriteFile(file, nil, 0o600)
	cn := h.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	tt := testutil.NewTester(t, h.View, 1280, 800)
	h.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	if _, err := cn.DB().SQL.Exec(`CREATE TABLE customers (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	tables, _, err := datamodel.Build(context.Background(), cn.DB(), "main", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := &datamodel.Model{Name: "Shop", Engine: db.SQLite, Tables: tables, Source: &datamodel.Source{Connection: "lite", Schema: "main"}}
	path := datamodel.File(h.Project, "", m.Name)
	if _, err := m.Save(path, nil); err != nil {
		t.Fatal(err)
	}

	// CloseReason reports updating and applying, and Close button in comparison bar is disabled while applying.
	tab, err := Open(h, h.Project, path)
	if err != nil {
		t.Fatal(err)
	}
	h.AddTab(tab)
	tab.updating.Set(true)
	if reason := tab.CloseReason(); reason == "" {
		t.Fatal("CloseReason returned empty while updating")
	}
	tab.updating.Set(false)
	if reason := tab.CloseReason(); reason != "" {
		t.Fatalf("CloseReason returned %q when idle", reason)
	}

	if _, err := cn.DB().SQL.Exec(`ALTER TABLE customers ADD COLUMN email TEXT`); err != nil {
		t.Fatal(err)
	}
	f := newCompareForm(tab)
	tab.comparing.Set(f)
	tab.runCompare(f)
	testutil.WaitFor(t, tt, "comparison ready", func() bool { return tab.result.Peek() != nil })
	h.Notified = nil
	h.Reports = nil

	// While applying, CloseReason is non-empty and the comparison bar's Close button cannot drop tab.result.
	r := tab.result.Peek()
	r.drop.Set(true)
	r.applying.Set(true)
	if reason := tab.CloseReason(); reason == "" {
		t.Fatal("CloseReason returned empty while applying")
	}
	tt.Frame()
	if err := tt.Click("Close"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tab.result.Peek() == nil {
		t.Fatal("comparison bar Close button dropped tab.result while applying")
	}
	r.applying.Set(false)

	// Start a real applyMigration, wrap its cancel to verify Close() invokes it, then Close() immediately.
	tab.applyMigration()
	if h.Confirm == nil {
		t.Fatal("expected migration confirmation")
	}
	h.Confirm.Answered = true
	h.Confirm.OnConfirm()
	h.Confirm.Open.Set(false)
	if !r.applying.Peek() || r.cancel == nil {
		t.Fatalf("expected running apply with cancel func, applying=%v cancel=%v", r.applying.Peek(), r.cancel != nil)
	}
	applyCancelled := false
	origCancel := r.cancel
	r.cancel = func() {
		applyCancelled = true
		origCancel()
	}
	tab.Close()
	if !applyCancelled {
		t.Fatal("Close() did not cancel in-flight migration")
	}
	testutil.WaitFor(t, tt, "apply callback finishes", func() bool { return !r.applying.Peek() })
	if len(h.Notified) != 0 || len(h.Reports) != 0 {
		t.Fatalf("Close() leaked post-close callbacks: notified=%+v reports=%+v", h.Notified, h.Reports)
	}

	// Close() cancels an in-flight update()'s context on an already-connected source,
	// and comparison bar Close works when not applying without crashing.
	tab3, err := Open(h, h.Project, path)
	if err != nil {
		t.Fatal(err)
	}
	h.AddTab(tab3)
	tab3.result.Set(newComparison("lite, main", nil, nil, nil, "", ""))
	tt.Frame()
	if err := tt.Click("Close"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tab3.result.Peek() != nil {
		t.Fatal("comparison bar Close did not clear tab3.result when idle")
	}
	tab3.update()
	if !tab3.updating.Peek() || tab3.updateCancel == nil {
		t.Fatalf("expected running update with cancel func, updating=%v cancel=%v", tab3.updating.Peek(), tab3.updateCancel != nil)
	}
	updateCancelled := false
	origUpdateCancel := tab3.updateCancel
	tab3.updateCancel = func() {
		updateCancelled = true
		origUpdateCancel()
	}
	tab3.Close()
	if !updateCancelled || tab3.updating.Peek() {
		t.Fatalf("Close() did not cancel in-flight update: cancelled=%v updating=%v", updateCancelled, tab3.updating.Peek())
	}

	// Closing while connect-backed compare/update is pending suppresses post-close callbacks.
	cn2 := h.AddConn(db.Config{ID: "lite2", Name: "lite2", Engine: db.SQLite, Database: file})
	m2 := &datamodel.Model{Name: "Shop2", Engine: db.SQLite, Tables: tables, Source: &datamodel.Source{Connection: "lite2", Schema: "main"}}
	path2 := datamodel.File(h.Project, "", m2.Name)
	if _, err := m2.Save(path2, nil); err != nil {
		t.Fatal(err)
	}
	tab2, err := Open(h, h.Project, path2)
	if err != nil {
		t.Fatal(err)
	}
	h.AddTab(tab2)
	f2 := newCompareForm(tab2)
	tab2.comparing.Set(f2)
	tab2.runCompare(f2)
	tab2.update()
	tab2.Close()
	testutil.WaitFor(t, tt, "cn2 connects", func() bool { return cn2.Status == connection.StatusConnected })
	tt.Frame()
	if tab2.result.Peek() != nil || len(h.Notified) != 0 || len(h.Toasts) != 0 || len(h.Reports) != 0 {
		t.Fatalf("post-close callbacks ran on tab2: result=%v notified=%+v toasts=%+v reports=%+v",
			tab2.result.Peek(), h.Notified, h.Toasts, h.Reports)
	}
}
