package modelview

import (
	"testing"

	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host/hosttest"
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
