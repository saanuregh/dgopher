package dataview

import (
	"os"
	"slices"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/export"
	"dgopher/internal/settings"
	"dgopher/internal/testutil"
)

func TestLooksSensitive(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		"password": true, "password_hash": true, "apiKey": true, "APIKey": true, "access_token": true, "card_number": true,
		"pin": true, "user_pin": true, "ssn": true, "passenger": false, "shipping": false, "tokens_used": false, "spinner": false, "name": false,
	} {
		if got := looksSensitive(name); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A sensitive column's values show masked, and a column hidden for the
// team is kept in the project's file; showing it takes it out.
func TestHiddenValues(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	cn.DB().SQL.Exec(`ALTER TABLE items ADD COLUMN api_token TEXT`)
	cn.DB().SQL.Exec(`UPDATE items SET api_token = 'tok-secret-1'`)
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}, PageData)
	v := a.Tabs[0].(*TableTab).view
	testutil.WaitFor(t, tt, "the rows", func() bool { return len(v.src.Rows) == 2 })
	if testutil.HasTextContaining(tt, "tok-secret") || !tt.HasText(MaskedText) {
		t.Fatalf("the token shows: %q", tt.Texts())
	}
	label := slices.IndexFunc(v.src.Cols, func(c db.ColumnInfo) bool { return c.Name == "label" })
	v.setHiddenValues("label", true)
	tt.Frame()
	if !v.grid.isMasked(label) || !slices.Contains(cn.Project.HiddenValues[v.historyKey()], "label") || tt.HasText("pen") {
		t.Fatalf("label is not hidden: %v", cn.Project.HiddenValues)
	}
	v.setHiddenValues("label", false)
	v.chooseMask("api_token", false)
	tt.Frame()
	if v.grid.isMasked(label) || len(cn.Project.HiddenValues) != 0 || !tt.HasText("tok-secret-1") {
		t.Fatalf("shown again: %v %q", cn.Project.HiddenValues, tt.Texts())
	}
	a.Settings().ShowSensitive = true
	v.maskChosen = nil
	v.maskColumns()
	v.grid.bumpEdit()
	tt.Frame()
	if !tt.HasText("tok-secret-1") {
		t.Fatal("the setting does not show sensitive values")
	}
}

// maskColumns reuses its cached []bool across unchanged frames and
// invalidates when ShowSensitive, maskChosen, project HiddenValues, or
// src.Cols change.
func TestMaskColumnsCache(t *testing.T) {
	t.Parallel()
	a, tt, cn := designHost(t)
	cn.DB().SQL.Exec(`ALTER TABLE items ADD COLUMN api_token TEXT`)
	a.OpenTable(cn, "", db.Object{Schema: "main", Name: "items", Kind: db.KindTable, Rows: -1}, PageData)
	v := a.Tabs[0].(*TableTab).view
	testutil.WaitFor(t, tt, "the rows", func() bool { return len(v.src.Rows) == 2 })

	tok := slices.IndexFunc(v.src.Cols, func(c db.ColumnInfo) bool { return c.Name == "api_token" })
	if !v.grid.isMasked(tok) {
		t.Fatalf("expected api_token to be masked")
	}
	ptr := &v.grid.masked[0]
	tt.Frame()
	if &v.grid.masked[0] != ptr {
		t.Fatalf("maskColumns cache missed on unchanged frame")
	}

	// Toggling ShowSensitive invalidates the cache.
	a.Settings().ShowSensitive = true
	v.maskColumns()
	tt.Frame()
	if &v.grid.masked[0] == ptr || v.grid.isMasked(tok) {
		t.Fatalf("maskColumns did not invalidate on ShowSensitive toggle")
	}
	ptr = &v.grid.masked[0]
	tt.Frame()
	if &v.grid.masked[0] != ptr {
		t.Fatalf("maskColumns cache missed after ShowSensitive toggle")
	}

	// Per-column choice invalidates the cache.
	v.chooseMask("api_token", true)
	tt.Frame()
	if &v.grid.masked[0] == ptr || !v.grid.isMasked(tok) {
		t.Fatalf("maskColumns did not invalidate on chooseMask")
	}

	// Changing src.Cols invalidates the cache.
	ptr = &v.grid.masked[0]
	v.src.Cols = append(slices.Clone(v.src.Cols), db.ColumnInfo{Name: "password", Type: "TEXT"})
	for i := range v.src.Rows {
		v.src.Rows[i] = append(v.src.Rows[i], "secret")
	}
	a.Settings().ShowSensitive = false
	v.maskColumns()
	if &v.grid.masked[0] == ptr || len(v.grid.masked) != len(v.src.Cols) || !v.grid.isMasked(len(v.src.Cols)-1) {
		t.Fatalf("maskColumns did not invalidate on src.Cols change: %v", v.grid.masked)
	}
}

func TestMaskedColumnFailClosed(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	src := &Source{
		Cols: []db.ColumnInfo{{Name: "id", Type: "INTEGER"}, {Name: "label", Type: "TEXT"}, {Name: "api_token", Type: "TEXT"}},
		Rows: [][]any{
			{int64(1), "pen", "tok-secret-1"},
			{int64(2), "ink", "tok-secret-2"},
			{int64(3), "pad", nil},
		},
	}
	g := NewGrid()
	g.edits = newPendingEdits()
	g.masked = []bool{false, false, true}
	tt := testutil.NewTester(t, func() { g.View(a, src) }, 900, 320)
	tt.Frame()

	// 1. startEdit refuses masked column with toast and leaves editor closed.
	toastsBefore := len(a.Toasts)
	g.startEdit(a, src, 0, 2)
	if g.editing.Peek() != nil {
		t.Fatal("startEdit opened editor on masked column")
	}
	if len(a.Toasts) == toastsBefore || !strings.Contains(a.Toasts[len(a.Toasts)-1], "api_token") {
		t.Fatalf("startEdit masked toast = %q", a.Toasts)
	}

	// 2. plainTextColumns masks non-NULL values and textView invalidates on unmask & ViewFormat.
	plain := g.plainTextColumns(a, src, []int{0, 1, 2}, []int{0, 1, 2}, 100)
	if strings.Contains(plain, "tok-secret") || !strings.Contains(plain, MaskedText) {
		t.Fatalf("plainTextColumns leaked secret: %q", plain)
	}
	g.mode.Set(viewText)
	tt.Frame()
	if testutil.HasTextContaining(tt, "tok-secret") || !testutil.HasTextContaining(tt, MaskedText) {
		t.Fatalf("textView leaked secret: %q", tt.Texts())
	}
	g.masked[2] = false
	g.bumpEdit()
	tt.Frame()
	if !testutil.HasTextContaining(tt, "tok-secret-1") {
		t.Fatalf("textView cache did not invalidate on unmask: %q", tt.Texts())
	}
	a.Settings().ViewFormat.NullText = "[NULL]"
	a.SaveSettings()
	tt.Frame()
	if !testutil.HasTextContaining(tt, "[NULL]") {
		t.Fatalf("textView cache did not invalidate on ViewFormat change: %q", tt.Texts())
	}
	g.masked[2] = true
	g.bumpEdit()
	g.mode.Set(viewGrid)
	tt.Frame()

	// 3. Single-cell Copy refuses non-NULL masked cell with toast; NULL masked cell copies "".
	a.Clipboard = "sentinel-keep"
	chooseBlock(tt, g, []int{0}, 2, 2)
	toastsBefore = len(a.Toasts)
	g.copyToClipboard(a, src, export.TSV, false)
	if a.Clipboard != "sentinel-keep" {
		t.Fatalf("single-cell masked copy overwrote clipboard with %q", a.Clipboard)
	}
	if len(a.Toasts) == toastsBefore || !strings.Contains(a.Toasts[len(a.Toasts)-1], "api_token") {
		t.Fatalf("single-cell masked copy missing toast: %q", a.Toasts)
	}
	if raw := g.copySelection(src, export.TSV, false); strings.Contains(raw, "tok-secret") {
		t.Fatalf("copySelection single-cell leaked secret: %q", raw)
	}
	chooseBlock(tt, g, []int{2}, 2, 2)
	toastsBefore = len(a.Toasts)
	g.copyToClipboard(a, src, export.TSV, false)
	if a.Clipboard != "" || len(a.Toasts) != toastsBefore {
		t.Fatalf("single-cell NULL copy: clipboard=%q toasts=%d->%d", a.Clipboard, toastsBefore, len(a.Toasts))
	}

	// 4. Multi-cell / CSV / JSON / SQL / Advanced Copy / IN list / VALUES list / Spreadsheet emit MaskedText.
	chooseBlock(tt, g, []int{0, 1}, 1, 2)
	for name, out := range map[string]string{
		"TSV":        g.copySelection(src, export.TSV, false),
		"CSV":        g.copySelection(src, export.CSV, true),
		"JSON":       g.copySelection(src, export.JSON, true),
		"SQL":        g.copySelection(src, export.SQL, false),
		"Advanced":   g.copyAdvanced(src, settings.CopyOptions{Delimiter: ',', Header: true, NullText: "NULL"}),
		"ValuesList": g.copyValuesList(src),
	} {
		if strings.Contains(out, "tok-secret") || !strings.Contains(out, MaskedText) {
			t.Errorf("%s copy leaked or omitted mask: %q", name, out)
		}
	}
	chooseBlock(tt, g, []int{0, 2}, 2, 2)
	if inList, ok := g.copyInList(src); !ok || strings.Contains(inList, "tok-secret") || !strings.Contains(inList, MaskedText) {
		t.Fatalf("copyInList leaked secret: %q ok=%v", inList, ok)
	}
	wasDir := spreadsheetDir
	spreadsheetDir = t.TempDir()
	t.Cleanup(func() { spreadsheetDir = wasDir })
	path, _, err := g.spreadsheetFile(src)
	if err != nil {
		t.Fatal(err)
	}
	csvData, _ := os.ReadFile(path)
	if strings.Contains(string(csvData), "tok-secret") || !strings.Contains(string(csvData), MaskedText) {
		t.Fatalf("spreadsheetFile leaked secret: %q", string(csvData))
	}

	// 5. filterByCell, openDistinct, filterOn, rowMatches, and colorMenu all fail closed.
	toastsBefore = len(a.Toasts)
	g.filterByCell(a, src, 0, 2, false)
	if len(g.conds) != 0 || len(a.Toasts) == toastsBefore {
		t.Fatalf("filterByCell on masked non-NULL did not refuse: conds=%+v toasts=%q", g.conds, a.Toasts)
	}
	g.filterByCell(a, src, 2, 2, false)
	if len(g.conds) != 1 || g.conds[0].op != "null" {
		t.Fatalf("filterByCell on masked NULL should allow IS NULL: conds=%+v", g.conds)
	}
	g.clearConds(-1)

	toastsBefore = len(a.Toasts)
	openDistinct(a, g, src, 2, g.addCond)
	if a.Dialogs().distinct.get() != nil || len(a.Toasts) == toastsBefore {
		t.Fatalf("openDistinct opened on masked column")
	}

	g.addCond(rowCond{col: 2, op: "=", vals: []any{"tok-secret-1"}})
	if tip := g.filterOn(src, 2); strings.Contains(tip, "tok-secret") || !strings.Contains(tip, MaskedText) {
		t.Fatalf("filterOn leaked secret: %q", tip)
	}
	g.clearConds(-1)

	g.Filter.Set("tok-secret-1")
	if ord := g.ViewOrder(src); len(ord) != 0 {
		t.Fatalf("quick filter matched masked column (oracle): order=%v", ord)
	}
	g.Filter.Set("pen")
	if ord := g.ViewOrder(src); len(ord) != 1 || ord[0] != 0 {
		t.Fatalf("quick filter failed on unmasked column: order=%v", ord)
	}
	g.Filter.Set("")

	// Verify context menus omit secret values and color rules for masked column.
	if err := tt.RightClick(MaskedText); err != nil {
		t.Fatal(err)
	}
	menuItems := tt.Menu()
	for _, it := range menuItems {
		if strings.Contains(it, "tok-secret") || strings.Contains(it, "Color Rows Where api_token") {
			t.Fatalf("context menu leaked masked item: %q (menu=%q)", it, menuItems)
		}
	}
}
