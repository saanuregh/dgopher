package modelview

import (
	"testing"
	"time"

	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host/hosttest"
	"dgopher/internal/ui/widgets"
)

// TestModelViewUnsavedGuard verifies:
//   - UI-13: closing or switching away from an edited table form prompts first
//     and keeps table selection synchronized if the user cancels.
//   - UI-25: Generate DDL modal fits short viewports without clipping actions,
//     and migration diff view renders cleanly on narrow viewports with horizontal scroll.
func TestModelViewUnsavedGuard(t *testing.T) {
	h := hosttest.NewFakeHost(t)
	h.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	m := &datamodel.Model{
		Name:   "Shop",
		Engine: db.SQLite,
		Tables: []db.TableDesign{
			{
				Schema: "main",
				Name:   "customers",
				Columns: []db.ColumnDesign{
					{Name: "id", Type: "INTEGER", PrimaryKey: true},
					{Name: "name", Type: "TEXT"},
				},
			},
			{
				Schema: "main",
				Name:   "orders",
				Columns: []db.ColumnDesign{
					{Name: "id", Type: "INTEGER", PrimaryKey: true},
					{Name: "total", Type: "NUMERIC"},
				},
			},
		},
	}
	path := datamodel.File(h.Project, "", m.Name)
	if _, err := m.Save(path, nil); err != nil {
		t.Fatal(err)
	}
	tab, err := Open(h, h.Project, path)
	if err != nil {
		t.Fatal(err)
	}
	h.AddTab(tab)
	tt := testutil.NewTester(t, h.View, 1100, 700)
	tt.Frame()

	// Open the table form on customers (index 0) and make an unsaved edit.
	if err := tt.Click("Edit Table"); err != nil {
		t.Fatalf("click Edit Table: %v", err)
	}
	tt.Frame()
	if tab.form.Peek() == nil || tab.editing.Peek() != 0 {
		t.Fatalf("expected editing customers (0), form=%v editing=%d", tab.form.Peek() != nil, tab.editing.Peek())
	}
	if err := tt.Click("Add Column"); err != nil {
		t.Fatalf("click Add Column: %v", err)
	}
	tt.Frame()
	if !tab.form.Peek().Changed() {
		t.Fatal("expected table form to report unsaved changes after Add Column")
	}

	// Clicking Close with unsaved changes must ask before discarding.
	if err := tt.Click("Close"); err != nil {
		t.Fatalf("click Close: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Discard your changes?") || tab.form.Peek() == nil {
		t.Fatalf("Close discarded unsaved form without prompt: texts=%q form=%v", tt.Texts(), tab.form.Peek() != nil)
	}
	if err := tt.Click("Keep Editing"); err != nil {
		t.Fatalf("click Keep Editing: %v", err)
	}
	tt.Frame()
	if tab.form.Peek() == nil || !tab.form.Peek().Changed() {
		t.Fatal("Keep Editing lost the edited table form")
	}

	// Clicking another table in the list must prompt AND keep table selection
	// synced to the table being edited (customers = 0) if the user cancels.
	if err := tt.Click("orders"); err != nil {
		t.Fatalf("click orders in list: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Discard your changes?") {
		t.Fatalf("switching table did not prompt: %q", tt.Texts())
	}
	if tab.table.Peek() != 0 {
		t.Fatalf("table selection desynced to %d while discard prompt is open, want 0", tab.table.Peek())
	}
	if err := tt.Click("Keep Editing"); err != nil {
		t.Fatalf("click Keep Editing after switch: %v", err)
	}
	tt.Frame()
	if tab.table.Peek() != 0 || tab.form.Peek() == nil {
		t.Fatalf("Keep Editing after table switch failed: table=%d form=%v", tab.table.Peek(), tab.form.Peek() != nil)
	}

	// Switching again and choosing Discard closes the form and selects orders (1).
	if err := tt.Click("orders"); err != nil {
		t.Fatalf("click orders again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Discard"); err != nil {
		t.Fatalf("click Discard: %v", err)
	}
	tt.Frame()
	if tab.form.Peek() != nil || tab.table.Peek() != 1 {
		t.Fatalf("Discard after table switch failed: form=%v table=%d, want nil and 1", tab.form.Peek() != nil, tab.table.Peek())
	}

	// UI-25: Generate DDL modal on a short 420px viewport keeps action buttons unclipped.
	ttShort := testutil.NewTester(t, h.View, 900, 420)
	tab.generating.Set(newGenerateForm(tab))
	ttShort.Frame()
	for _, label := range []string{"Cancel", "Copy", "Open in Editor"} {
		r, ok := ttShort.Find(label)
		if !ok {
			t.Fatalf("Generate DDL short viewport missing %q", label)
		}
		if r.Y+r.H > 420 {
			t.Fatalf("Generate DDL %q clipped past 420px viewport: %v", label, r)
		}
	}
	tab.generating.Set(nil)

	// UI-25: Migration diff view on narrow viewport keeps wide diff columns full width
	// inside a horizontally scrollable container.
	tab.result.Set(newComparison("other", m, []datamodel.TableDiff{
		{
			Name:  "customers",
			State: datamodel.Changed,
			Changes: []datamodel.Change{
				{What: "column", Name: "very_long_column_name", A: "varchar(255) not null", B: "text null"},
			},
		},
	}, nil, "", ""))
	ttNarrow := testutil.NewTester(t, h.View, 640, 480)
	ttNarrow.Frame()
	colB, ok := ttNarrow.Find("text null")
	if !ok {
		t.Fatalf("diff right-hand column not found in %q", ttNarrow.Texts())
	}
	if colB.W < 300 {
		t.Fatalf("diff column squashed to width %v on narrow viewport, want full 320 width in horizontal ScrollView", colB.W)
	}
}

func TestModelViewLiveEnvModalAndLocalModal(t *testing.T) {
	h := hosttest.NewFakeHost(t)
	prodConn := h.AddConn(db.Config{ID: "prod", Name: "Prod Shop", Engine: db.SQLite, Env: db.Production, Database: ":memory:"})
	devConn := h.AddConn(db.Config{ID: "dev", Name: "Dev Shop", Engine: db.SQLite, Env: db.Development, Database: ":memory:"})
	m := &datamodel.Model{
		Name:   "Shop",
		Engine: db.SQLite,
		Source: &datamodel.Source{Connection: "prod", Schema: "main"},
		Tables: []db.TableDesign{
			{
				Schema: "main",
				Name:   "customers",
				Columns: []db.ColumnDesign{
					{Name: "id", Type: "INTEGER", PrimaryKey: true},
				},
			},
		},
	}
	path := datamodel.File(h.Project, "", m.Name)
	if _, err := m.Save(path, nil); err != nil {
		t.Fatal(err)
	}
	tab, err := Open(h, h.Project, path)
	if err != nil {
		t.Fatal(err)
	}
	h.AddTab(tab)
	tt := testutil.NewTester(t, h.View, 1100, 700)
	tt.Frame()

	// 1. Live Update modal wraps in EnvModal and displays source connection EnvBand.
	tab.confirmUpdate.Set(true)
	tt.Frame()
	if !tt.HasText("Prod Shop · Production") {
		t.Fatalf("Update modal missing Production EnvBand: %q", tt.Texts())
	}
	tab.confirmUpdate.Set(false)
	tt.Frame()

	// 2. Local .model file Drop modal stays plain Modal (no EnvBand even when source is Production).
	tab.confirmDrop.Set(true)
	tt.Frame()
	if !tt.HasText("Drop customers from the model?") {
		t.Fatalf("Drop modal did not open: %q", tt.Texts())
	}
	if tt.HasText("Prod Shop · Production") {
		t.Fatalf("Local model Drop modal should NOT show EnvBand: %q", tt.Texts())
	}
	tab.confirmDrop.Set(false)
	tt.Frame()

	// 3. Live Compare modal uses EnvModal + compact EnvBadge for Production, hides EnvBand for Another Model.
	f := newCompareForm(tab)
	tab.comparing.Set(f)
	tt.Frame()
	if !tt.HasText("Prod Shop · Production") || !tt.HasText("PROD") {
		t.Fatalf("Compare modal on Production missing EnvBand or PROD badge: %q", tt.Texts())
	}
	f.conn.Set(devConn.Config.Name)
	tt.Frame()
	if !tt.HasText("Dev Shop · Development") || tt.HasText("PROD") || tt.HasText("DEV") {
		t.Fatalf("Compare modal on Development wrong env cues: %q", tt.Texts())
	}
	f.with.Set(withModel)
	tt.Frame()
	if tt.HasText("Dev Shop · Development") || tt.HasText("Prod Shop · Production") {
		t.Fatalf("Compare modal for Another Model should not show EnvBand: %q", tt.Texts())
	}
	tab.comparing.Set(nil)
	tt.Frame()

	// 4. Live Comparison toolbar shows compact EnvBadge for Production target.
	r := newComparison(prodConn.Config.Name+", main", m, []datamodel.TableDiff{
		{Name: "customers", State: datamodel.Changed},
	}, prodConn, "", "main")
	tab.result.Set(r)
	tt.Frame()
	if !tt.HasText("PROD") {
		t.Fatalf("Comparison toolbar on Production missing PROD badge: %q", tt.Texts())
	}
	// DelayedSpinner appears in migration bar after ShowAfter (300ms) while applying.
	r.applying.Set(true)
	tt.Frame()
	if _, ok := tt.AccessNamed("Running migration"); ok {
		t.Fatal("Running migration spinner appeared before ShowAfter")
	}
	tt.Advance(widgets.ShowAfter + 50*time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessNamed("Running migration"); !ok {
		t.Fatalf("Running migration spinner missing after ShowAfter: %q", tt.Texts())
	}
	r.applying.Set(false)
	tab.result.Set(nil)
	tt.Frame()

	// 5. Updating toolbar DelayedSpinner appears after ShowAfter (300ms).
	tab.updating.Set(true)
	tt.Frame()
	if _, ok := tt.AccessNamed("Updating the model"); ok {
		t.Fatal("Updating spinner appeared before ShowAfter")
	}
	tt.Advance(widgets.ShowAfter + 50*time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessNamed("Updating the model"); !ok {
		t.Fatalf("Updating spinner missing after ShowAfter: %q", tt.Texts())
	}
	tab.updating.Set(false)
	tt.Frame()
}
