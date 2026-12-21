package query

import (
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// Where the caret is in a string literal naming a cloud folder: the
// folder, and where the path's segment being typed starts.
func TestURLCompletionPathAt(t *testing.T) {
	t.Parallel()
	d := db.LexDialect(db.DuckDB)
	for _, c := range []struct {
		text   string // | marks the caret
		folder string // "" for none
		seg    string
	}{
		{"SELECT * FROM 's3://lake/2026/o|", "s3://lake/2026/", "o"},
		{"SELECT * FROM 's3://lake/2026/o|rders.parquet'", "s3://lake/2026/", "o"},
		{"SELECT * FROM 's3://lake/|'", "s3://lake/", ""},
		{"SELECT * FROM 'gcs://b/x/orders-1|'", "gcs://b/x/", "orders-1"},
		{"SELECT * FROM 'az://c/d|'", "az://c/", "d"},
		{"SELECT * FROM 's3://lake/a.csv'|", "", ""},
		{"SELECT * FROM 's3://la|'", "", ""},
		{"SELECT * FROM 'https://h/x/|'", "", ""},
		{"SELECT * FROM 'http://h/x/|'", "", ""},
		{"SELECT * FROM '/tmp/x/|'", "", ""},
		{"SELECT * FROM s3://lake/x/|", "", ""},
		{`SELECT * FROM "s3://lake/x/|"`, "", ""},
		{"SELECT 'it''s s3://lake/x/|'", "", ""},
		{"-- 's3://lake/x/|", "", ""},
		{"SELECT 1|", "", ""},
	} {
		caret := strings.Index(c.text, "|")
		text := strings.Replace(c.text, "|", "", 1)
		folder, at, ok := bucketPathAt(text, caret, d)
		if ok != (c.folder != "") || folder != c.folder || ok && text[at:caret] != c.seg {
			t.Errorf("%s: folder %q ok %v segment %q, want %q %q", c.text, folder, ok, text[min(at, caret):caret], c.folder, c.seg)
		}
	}
}

// In a notebook, focusing a cell whose caret follows a cloud folder's "/"
// completes nothing: only typing does.
func TestURLCompletionNotOnCellFocus(t *testing.T) {
	t.Parallel()
	text := "-- %%\nSELECT * FROM 's3://lake/2026/\n\n-- %%\nSELECT 2;\n"
	a, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1100, 900, text)
	a.paths = map[string][]BucketPath{"s3://lake/2026/": {{Name: "orders-11.parquet", Size: 10}}}
	q.ToggleNotebook()
	tt.Frame()
	first, second := q.nb.cells[0], q.nb.cells[1]
	q.nb.focusCell(second)
	testutil.WaitFor(t, tt, "the second cell's focus", func() bool { return second.ed.HasFocus() })
	for _, k := range []string{" ", "-", "-", " ", "x"} {
		tt.Type(k)
		tt.Frame()
	}
	// A click past the end of the first cell's line puts its caret there
	// and focuses it in one frame. It lands left of the cell's actions,
	// which show at its top right once the pointer is on it.
	r, ok := tt.Find("SQL editor")
	if !ok {
		t.Fatal("no cell editor")
	}
	asks := a.pathAsks
	tt.ClickAt(ui.Point{X: float32(r.X + r.W/2), Y: float32(r.Y) + 8})
	testutil.WaitFor(t, tt, "the first cell's focus", func() bool { return first.ed.HasFocus() && q.Editor == first.ed })
	if first.ed.Caret() != len(first.ed.Text()) {
		t.Fatalf("caret %d of %q", first.ed.Caret(), first.ed.Text())
	}
	for range 5 {
		tt.Frame()
	}
	if first.ed.State.CompletionsOpen() || a.pathAsks != asks {
		t.Fatalf("focusing the cell completed its path: open %v, %d asks", first.ed.State.CompletionsOpen(), a.pathAsks-asks)
	}
	// Typing a "/" does.
	a.paths["s3://lake/2026/x/"] = []BucketPath{{Name: "y.csv", Size: 1}}
	tt.Type("x/")
	testutil.WaitFor(t, tt, "the completion", func() bool { return first.ed.State.CompletionsOpen() })
}
