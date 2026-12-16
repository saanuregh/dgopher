package app

import (
	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/query"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestDarkMode(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	tt.SetDark(true)
	a.openSample()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	q := a.focusedWindow().tabs().At(0).(*query.Tab)
	testutil.SetCaret(tt, q.Editor, 80)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "sample query", func() bool { return resultRows(tt, q, -1) })

	testutil.Snapshot(t, tt, "dark-query")
	cn := q.Conn
	testutil.WaitFor(t, tt, "objects", func() bool { return cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] != nil })
	for _, o := range cn.Objects[connection.SchemaKey{Database: "", Schema: "main"}] {
		if o.Name == "orders" {
			a.OpenTable(cn, "", o, dataview.PageData)
		}
	}
	testutil.WaitFor(t, tt, "rows", func() bool { return testutil.HasTextContaining(tt, "rows loaded") })
	// A pending change and a chosen cell, as the user makes them: the
	// first row's ordered_at, down to the third row's status, edited.
	h, ok := tt.Find("ordered_at")
	if !ok {
		t.Fatal("no ordered_at column")
	}
	tt.ClickAt(ui.Point{X: h.X + 10, Y: h.Y + h.H + 12})
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyRight)
	tt.Key(0, ui.KeyF2)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("shipped")
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyLeft)
	tt.Frame()
	if !testutil.HasTextContaining(tt, "1 pending change") {
		t.Fatalf("no pending change: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "dark-table")
}

// The dialogs keep their open flag in a local while they build: closing
// one must still reach the App.
func TestSettingsCloseWithEscape(t *testing.T) {
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.dialogSlots.settings.Set(&settingsDialog{open: ui.NewSignal(true), page: ui.NewSignal(0)})
	tt.Frame()
	if !tt.HasText("Settings") {
		t.Fatal("settings not shown")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.dialogSlots.settings.Peek() != nil {
		t.Fatal("Escape left the settings open")
	}
}

// Audit retention changes apply to open projects only when Settings closes,
// and custom positive JSON values are preserved.
func TestSettingsAuditRetentionAppliedOnClose(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	oldTime := time.Now().UTC().Add(-60 * 24 * time.Hour)
	for i := range 3 {
		if _, err := p.Audit.Record(audit.Event{Kind: audit.KindStatement, Time: oldTime, Statement: "SELECT " + string(rune('1'+i))}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Audit.Record(audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'fresh'"}); err != nil {
		t.Fatal(err)
	}

	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.dialogSlots.settings.Set(&settingsDialog{open: ui.NewSignal(true), page: ui.NewSignal(slices.Index(settingsPages, "Safety"))})
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	if !tt.HasText("Audit retention") || !tt.HasText("Keep forever") {
		t.Fatalf("Safety page missing audit retention control: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "settings-safety-light")
	tt.SetDark(true)
	tt.Frame()
	testutil.Snapshot(t, tt, "settings-safety-dark")
	tt.SetDark(false)
	tt.Frame()

	// Open the dropdown and pick "30 days".
	if err := tt.Click("Keep forever"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("30 days"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// While Settings is still open, the choice is pending: neither saved nor applied.
	if a.settings.AuditRetentionDays != 0 {
		t.Fatalf("AuditRetentionDays = %d before Settings closed, want 0", a.settings.AuditRetentionDays)
	}
	if events, err := p.Audit.Read(0, false); err != nil || len(events) != 4 {
		t.Fatalf("entries pruned before Settings closed: len=%d err=%v", len(events), err)
	}

	// Close Settings with Done: retention saves, applies, and prunes the 3 old entries.
	if err := tt.Click("Done"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settings.AuditRetentionDays != 30 {
		t.Fatalf("AuditRetentionDays = %d after Settings closed, want 30", a.settings.AuditRetentionDays)
	}
	testutil.WaitFor(t, tt, "pruned entries after Settings close", func() bool {
		events, err := p.Audit.Read(0, false)
		return err == nil && slices.ContainsFunc(events, func(e audit.Event) bool { return e.Kind == audit.KindPruned })
	})
	v, err := p.Audit.Verify()
	if err != nil || !v.Intact() || v.Full() || v.PrunedThrough != 3 {
		t.Fatalf("verify after Settings retention close = %+v, err = %v", v, err)
	}

	// Custom positive value (e.g. hand-edited settings.json) is shown and kept;
	// reopening also remembers the Safety page.
	a.settings.AuditRetentionDays = 14
	a.openSettings()
	tt.Frame()
	if !tt.HasText("14 days") {
		t.Fatalf("custom retention value not shown: %q", tt.Texts())
	}
	if a.settings.AuditRetentionDays != 14 {
		t.Fatalf("custom retention overwritten: %d", a.settings.AuditRetentionDays)
	}
}
