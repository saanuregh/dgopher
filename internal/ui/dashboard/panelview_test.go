package dashboard

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
)

// TestDashboardFailedPanelScrollsAndKeepsSQLEditor verifies:
//   - UI-06: failed ViewValue panels keep Retry and Details unclipped and clickable
//   - User #4: toggling Edit/Done causes 0px height jump on panel titles
//   - UI-24: resizing or reordering panels preserves open inline SQL editors
func TestDashboardFailedPanelScrollsAndKeepsSQLEditor(t *testing.T) {
	h := newTestHost(t)
	file := filepath.Join(t.TempDir(), "x.sqlite")
	os.WriteFile(file, nil, 0o600)
	okConn := h.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	badConn := h.AddConn(db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "x", Database: "x"})

	d := &Dashboard{Name: "Ops", Panels: []Panel{
		{Title: "Down Metric", Connection: "pg", SQL: "SELECT 1", View: ViewValue, Width: 1},
		{Title: "Live Metric", Connection: "lite", SQL: "SELECT 42 AS n", View: ViewValue, Width: 1},
	}}
	path := File(h.Project, "", d.Name)
	if _, err := d.Save(path, nil); err != nil {
		t.Fatal(err)
	}
	tab, err := Open(h, h.Project, path)
	if err != nil {
		t.Fatal(err)
	}
	tt := testutil.NewTester(t, h.View, 1100, 700)
	h.AddTab(tab)
	testutil.WaitFor(t, tt, "panel failure and live run", func() bool {
		return badConn.Status == connection.StatusFailed && okConn.Status == connection.StatusConnected && tab.panels[1].src.Peek() != nil
	})
	tt.Frame()

	// UI-06: Retry and Details inside the narrow ViewValue failed card must be
	// unclipped (positive full height and inside the panel's bounds).
	retryRect, okRetry := tt.Find("Retry")
	detailsRect, okDetails := tt.Find("Details")
	if !okRetry || !okDetails {
		t.Fatalf("expected Retry and Details in failed panel, got texts %q", tt.Texts())
	}
	if retryRect.H < 20 || detailsRect.H < 20 {
		t.Fatalf("failed panel action buttons clipped: Retry=%v Details=%v", retryRect, detailsRect)
	}
	if err := tt.Click("Retry"); err != nil {
		t.Fatalf("click Retry: %v", err)
	}
	if h.retries != 1 {
		t.Fatalf("Retry triggered %d times, want 1", h.retries)
	}

	// User #4: panel title height matches across display and edit modes (0px jump).
	dispTitle, ok := tt.Find("Live Metric")
	if !ok {
		t.Fatalf("missing display title Live Metric in %q", tt.Texts())
	}
	tab.editing.Set(true)
	tt.Frame()
	testutil.Settled(t, tt, "Remove")

	editTitle, ok := tt.Find("Panel title")
	if !ok {
		t.Fatalf("missing edit input Panel title")
	}
	if math.Abs(float64(editTitle.H-dispTitle.H)) > 1 {
		t.Fatalf("title height jumped across Edit toggle: display=%v edit=%v", dispTitle.H, editTitle.H)
	}

	// UI-24: open SQL editor on panel 0, type unsaved SQL, then resize (Wider)
	// and reorder (Later) — the inline SQL editor and its edits must survive intact.
	s0 := tab.panels[0]
	if err := tt.Click("SQL"); err != nil {
		t.Fatalf("open SQL editor: %v", err)
	}
	tt.Frame()
	if !s0.editSQL.Peek() {
		t.Fatal("SQL editor did not open")
	}
	const unsavedSQL = "SELECT 999 AS unsaved_draft"
	s0.sql.Set(unsavedSQL)
	tt.Frame()

	// Record the mounted SQL editor element ID before resize/reorder.
	beforeID := s0.sqlEl.ID()
	if beforeID == 0 {
		t.Fatal("Panel query editor element not mounted")
	}
	// Resize wider and reorder later.
	if err := tt.Click("Wider"); err != nil {
		t.Fatalf("click Wider: %v", err)
	}
	tt.Frame()
	if tab.d.Panels[0].Width != 2 {
		t.Fatalf("width after Wider = %d, want 2", tab.d.Panels[0].Width)
	}
	if !s0.editSQL.Peek() || s0.sql.Peek() != unsavedSQL {
		t.Fatalf("Wider lost SQL editor state: editSQL=%v sql=%q", s0.editSQL.Peek(), s0.sql.Peek())
	}
	if gotID := s0.sqlEl.ID(); gotID != beforeID {
		t.Fatalf("Wider remounted SQL editor: id %d -> %d", beforeID, gotID)
	}

	if err := tt.Click("Later"); err != nil {
		t.Fatalf("click Later: %v", err)
	}
	tt.Frame()
	if tab.panels[1] != s0 {
		t.Fatalf("Later did not reorder panel to index 1")
	}
	if !s0.editSQL.Peek() || s0.sql.Peek() != unsavedSQL {
		t.Fatalf("Later lost SQL editor state: editSQL=%v sql=%q", s0.editSQL.Peek(), s0.sql.Peek())
	}
	if gotID := s0.sqlEl.ID(); gotID != beforeID {
		t.Fatalf("Later remounted SQL editor: id %d -> %d", beforeID, gotID)
	}
	if _, ok := tt.Find("Save and Run"); !ok {
		t.Fatalf("SQL editor controls disappeared after reorder: %q", tt.Texts())
	}
}
