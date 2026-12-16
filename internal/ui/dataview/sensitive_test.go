package dataview

import (
	"slices"
	"testing"

	"dgopher/internal/db"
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
