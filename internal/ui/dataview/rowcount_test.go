package dataview

import (
	"testing"

	"dgopher/internal/db"
)

func TestRowCountPhrase(t *testing.T) {
	t.Parallel()
	read := rowCountFacts{Rows: 500, Reads: true, Count: -1, TableRows: -1, Done: true}
	with := func(change func(*rowCountFacts)) rowCountFacts {
		f := read
		change(&f)
		return f
	}
	tests := []struct {
		name  string
		facts rowCountFacts
		want  string
	}{
		{"all read, no total", read, "500 rows"},
		{"one row", with(func(f *rowCountFacts) { f.Rows = 1 }), "1 row"},
		{"counted", with(func(f *rowCountFacts) { f.Count = 1200 }), "500 of 1200 rows"},
		{"estimate", with(func(f *rowCountFacts) { f.TableRows = 25000 }), "500 of ≈25k rows"},
		{"no estimate while counting", with(func(f *rowCountFacts) { f.TableRows = 2500; f.Counting = true }), "500 rows"},
		{"no estimate when wrapped", with(func(f *rowCountFacts) { f.TableRows = 2500; f.Wrap = true }), "500 rows"},
		{"no estimate under a filter", with(func(f *rowCountFacts) { f.TableRows = 2500; f.Where = "a = 1" }), "500 rows"},
		{"statement that writes has no total", with(func(f *rowCountFacts) { f.Reads = false; f.Count = 9 }), "500 rows"},
		{"more to read", with(func(f *rowCountFacts) { f.Done = false }), "500 rows loaded"},
		{"held back", with(func(f *rowCountFacts) { f.Done = false; f.HeldBack = true }), "500 rows loaded · " + pendingHoldsRows},
		{"closed by the next statement", with(func(f *rowCountFacts) { f.Truncated = true }), "500 rows: the next statement closed this result; run it alone to read every row"},
		{"limit reached", with(func(f *rowCountFacts) { f.Rows = db.MaxRows; f.Truncated = true }), "200000 rows (limit reached: add a LIMIT or export)"},
		{"quick filter", with(func(f *rowCountFacts) { f.Filter = "x"; f.Matching = 7 }), "7 matching · 500 rows"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rowCountPhrase(tt.facts); got != tt.want {
				t.Errorf("rowCountPhrase() = %q, want %q", got, tt.want)
			}
		})
	}
}
