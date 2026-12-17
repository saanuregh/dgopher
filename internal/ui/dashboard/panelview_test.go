package dashboard

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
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

func TestDashboardMorphEditAndLoaders(t *testing.T) {
	h := newTestHost(t)
	dir := t.TempDir()
	prodFile := filepath.Join(dir, "prod.sqlite")
	devFile := filepath.Join(dir, "dev.sqlite")
	os.WriteFile(prodFile, nil, 0o600)
	os.WriteFile(devFile, nil, 0o600)

	prodConn := h.AddConn(db.Config{ID: "prod", Name: "Prod DB", Engine: db.SQLite, Env: db.Production, Database: prodFile})
	devConn := h.AddConn(db.Config{ID: "dev", Name: "Dev DB", Engine: db.SQLite, Env: db.Development, Database: devFile})

	// 1. Empty dashboard uses widgets.EmptyState.
	emptyDash := &Dashboard{Name: "Empty", Panels: []Panel{}}
	emptyPath := File(h.Project, "", emptyDash.Name)
	if _, err := emptyDash.Save(emptyPath, nil); err != nil {
		t.Fatal(err)
	}
	emptyTab, err := Open(h, h.Project, emptyPath)
	if err != nil {
		t.Fatal(err)
	}
	tt := testutil.NewTester(t, h.View, 1100, 700)
	h.AddTab(emptyTab)
	tt.Frame()
	if !tt.HasText("No panels yet") {
		t.Fatalf("empty dashboard missing EmptyState title: %q", tt.Texts())
	}

	// 2. Single-connection Production dashboard shows PROD badge in toolbar,
	//    at-rest muted timing without hover, and morphs Edit <-> Done in place.
	singleDash := &Dashboard{Name: "ProdOps", Panels: []Panel{
		{Title: "Count", Connection: "prod", SQL: "SELECT 1 AS n WHERE coalesce(:p, '') != 'never'", View: ViewValue, Width: 1},
	}}
	singlePath := File(h.Project, "", singleDash.Name)
	if _, err := singleDash.Save(singlePath, nil); err != nil {
		t.Fatal(err)
	}
	tab, err := Open(h, h.Project, singlePath)
	if err != nil {
		t.Fatal(err)
	}
	h.ReplaceTab(emptyTab, tab)
	testutil.WaitFor(t, tt, "prod panel run", func() bool {
		return prodConn.Status == connection.StatusConnected && tab.panels[0].src.Peek() != nil && !tab.panels[0].running.Peek()
	})
	tt.Frame()

	if !tt.HasText("PROD") {
		t.Fatalf("single-connection Production dashboard missing PROD badge: %q", tt.Texts())
	}
	// Panel timing is rendered at rest without hovering, with "Read at" tooltip.
	foundTiming := false
	for _, n := range tt.AccessAll() {
		if strings.Contains(n.Name, "1 row ·") {
			foundTiming = true
			if !strings.HasPrefix(n.Description, "Read at ") {
				t.Fatalf("timing tooltip = %q, want Read at ...", n.Description)
			}
		}
	}
	if !foundTiming {
		t.Fatalf("panel timing missing at rest: %q", tt.Texts())
	}

	// Edit <-> Done MorphToolButton preserves focus across toggle without remounting.
	if err := tt.Click("Edit"); err != nil {
		t.Fatalf("click Edit: %v", err)
	}
	tt.Frame()
	if !tab.editing.Peek() {
		t.Fatal("Edit click did not enter edit mode")
	}
	if !tt.Focused("Done") {
		t.Fatalf("MorphToolButton lost focus when morphing Edit -> Done")
	}
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if tab.editing.Peek() {
		t.Fatal("Space on focused Done button did not exit edit mode")
	}
	if !tt.Focused("Edit") {
		t.Fatalf("MorphToolButton lost focus when morphing Done -> Edit")
	}

	// Typing in paramsBar does not remount the parameter input.
	if err := tt.Click("Parameter :p"); err != nil {
		t.Fatalf("click param input: %v", err)
	}
	tt.Type("1")
	tt.Frame()
	if !tt.Focused("Parameter :p") || tab.fields[0].value.Peek() != "1" {
		t.Fatalf("paramsBar input lost focus or value on typing: focused=%v val=%q", tt.Focused("Parameter :p"), tab.fields[0].value.Peek())
	}

	// Blank loading panel shows DelayedSpinner only after widgets.ShowAfter (300ms).
	p0 := tab.panels[0]
	p0.src.Set(nil)
	p0.running.Set(true)
	tt.Frame()
	if _, ok := tt.AccessNamed("Running panel"); ok {
		t.Fatal("DelayedSpinner appeared before 300ms delay")
	}
	tt.Advance(widgets.ShowAfter + 50*time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessNamed("Running panel"); !ok {
		t.Fatalf("DelayedSpinner did not appear after ShowAfter: %q", tt.Texts())
	}
	p0.running.Set(false)
	tt.Frame()

	// 3. Multi-connection dashboard shows compact EnvBadge on Staging/Production panel subtitles only.
	multiDash := &Dashboard{Name: "Multi", Panels: []Panel{
		{Title: "Prod Metric", Connection: "prod", SQL: "SELECT 1 AS n", View: ViewValue, Width: 1},
		{Title: "Dev Metric", Connection: "dev", SQL: "SELECT 2 AS n", View: ViewValue, Width: 1},
	}}
	multiPath := File(h.Project, "", multiDash.Name)
	if _, err := multiDash.Save(multiPath, nil); err != nil {
		t.Fatal(err)
	}
	multiTab, err := Open(h, h.Project, multiPath)
	if err != nil {
		t.Fatal(err)
	}
	h.ReplaceTab(tab, multiTab)
	testutil.WaitFor(t, tt, "multi panels run", func() bool {
		return devConn.Status == connection.StatusConnected && multiTab.panels[0].src.Peek() != nil && multiTab.panels[1].src.Peek() != nil
	})
	tt.Frame()
	if !tt.HasText("PROD") {
		t.Fatalf("multi-connection dashboard missing PROD badge on Production panel: %q", tt.Texts())
	}
	if tt.HasText("DEV") {
		t.Fatalf("multi-connection dashboard should not show DEV badge: %q", tt.Texts())
	}
}
