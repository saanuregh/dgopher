package query

import (
	"slices"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/editor"

	"github.com/egoist/mygo/ui"
)

// fakeCatalog is a schema of two tables, and their columns.
type fakeCatalog struct{}

func (fakeCatalog) objects(schema string) ([]db.Object, bool) {
	if schema != "public" {
		return nil, false
	}
	return []db.Object{{Name: "orders"}, {Name: "customers"}, {Name: "Order Lines"}}, true
}

func (fakeCatalog) columns(schema, table string) ([]db.Column, bool) {
	if table != "orders" {
		return nil, false
	}
	return []db.Column{{Name: "id"}, {Name: "total"}, {Name: "customer_id"}}, true
}

func (fakeCatalog) schemas() []string        { return []string{"public"} }
func (fakeCatalog) defaultSchema() string    { return "public" }
func (fakeCatalog) quote(name string) string { return `"` + name + `"` }

func messages(text string, cat catalog) []string {
	var out []string
	for _, p := range checkText(text, sqltext.Postgres, sqltext.SplitOptions{}, cat) {
		out = append(out, text[p.Start:p.End]+": "+p.Message+" fix="+p.Fix)
	}
	return out
}

func TestCheckText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text string
		want []string
	}{
		{"SELECT o.totl FROM ordrs o", []string{"ordrs: No table or view ordrs in public. Did you mean orders? fix=orders"}},
		{"SELECT o.totl, o.id FROM orders o JOIN customers c ON c.id = o.customer_id", []string{"totl: No column totl in orders. Did you mean total? fix=total"}},
		{"WITH recent AS (SELECT * FROM orders) SELECT * FROM recent, order_lines", []string{"order_lines: No table or view order_lines in public. Did you mean Order Lines? fix=\"Order Lines\""}},
		{"SELECT count(* FROM orders", []string{"(: This parenthesis is not closed. fix="}},
		{"SELECT 'open", []string{"': This string is not closed: ' ends it. fix="}},
		{"SELECT 'it''s' FROM orders /* note", []string{"/: This comment is not closed: */ ends it. fix="}},
		{"SELECT * FROM generate_series(1, 3) g, other.t, xyz", []string{"xyz: No table or view xyz in public. fix="}},
		{"CREATE TABLE brand_new (id int)", nil},
		{"SELECT $$ unfinished", []string{"$: This string is not closed: $$ ends it. fix="}},
		{"INSERT INTO ordrs (id) VALUES (1)", []string{"ordrs: No table or view ordrs in public. Did you mean orders? fix=orders"}},
		{"SELECT * INTO new_orders FROM orders", nil},
		{"SELECT 'é日🎉' AS 名前 FROM ordrs", []string{"ordrs: No table or view ordrs in public. Did you mean orders? fix=orders"}},
		{"SELECT 'é' FROM orders WHERE (日 = 1", []string{"(: This parenthesis is not closed. fix="}},
		{"SELECT 'é日 open", []string{"': This string is not closed: ' ends it. fix="}},
	} {
		if got := messages(c.text, fakeCatalog{}); strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s:\n got %q\nwant %q", c.text, got, c.want)
		}
	}
	if got := messages("SELECT * FROM nowhere", nil); len(got) != 0 {
		t.Fatalf("without a catalog: %q", got)
	}
}

// The editor marks a table it does not know, says why at the caret, and
// Alt+Enter mends it.
func TestProblemsInEditor(t *testing.T) {
	t.Parallel()
	_, tt, cn, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1000, 700, "")
	cn.DB().SQL.Exec(`CREATE TABLE invoices (id INTEGER)`)
	q.Editor.SetText("SELECT * FROM invoces")
	q.GoTo(len(q.Editor.Text()))
	testutil.WaitFor(t, tt, "the mark", func() bool { return len(q.Editor.Problems) == 1 })
	if !tt.HasText("No table or view invoces in main. Did you mean invoices?") {
		t.Fatalf("texts %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "problem")
	tt.Key(ui.Alt, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	if q.Editor.Text() != "SELECT * FROM invoices" || len(q.Editor.Problems) != 0 {
		t.Fatalf("fixed %q, problems %+v", q.Editor.Text(), q.Editor.Problems)
	}

	// Past characters of several bytes, the wavy line is under the name.
	q.Editor.SetText("SELECT '日本' AS é FROM invoces")
	q.GoTo(len(q.Editor.Text()))
	testutil.WaitFor(t, tt, "the mark", func() bool { return len(q.Editor.State.Diagnostics()) == 1 })
	d := q.Editor.State.Diagnostics()[0]
	if start := strings.Index(q.Editor.Text(), "invoces"); d.Start != start || d.End != start+len("invoces") {
		t.Fatalf("marked %d-%d: %q", d.Start, d.End, q.Editor.Text()[d.Start:d.End])
	}
	if !tt.HasText("No table or view invoces in main. Did you mean invoices?") {
		t.Fatalf("texts %q", tt.Texts())
	}
	tt.Key(ui.Alt, ui.KeyEnter)
	tt.Frame()
	if q.Editor.Text() != "SELECT '日本' AS é FROM invoices" {
		t.Fatalf("fixed %q", q.Editor.Text())
	}
}

func TestProblemsCursorMatchesFullScan(t *testing.T) {
	t.Parallel()
	fullScan := func(text string, d sqltext.Dialect, o sqltext.SplitOptions, cat catalog) []editor.Problem {
		toks := sqltext.Tokenize(text, d)
		var out []editor.Problem
		add := func(p editor.Problem) {
			if len(out) < problemLimit {
				out = append(out, p)
			}
		}
		for _, tok := range toks {
			if why := unclosed(tok, len(text), d); why != "" {
				add(editor.Problem{Start: tok.Start, End: tok.Start + 1, Message: why})
			}
		}
		for _, st := range sqltext.SplitWith(text, d, o) {
			var stmt []sqltext.Token
			for _, tok := range toks {
				if tok.Start >= st.Start && tok.End <= st.End && tok.Kind != sqltext.Whitespace && tok.Kind != sqltext.Comment {
					stmt = append(stmt, tok)
				}
			}
			for _, p := range parentheses(stmt) {
				add(p)
			}
			if cat != nil && checksNames(stmt, st.Text, d) {
				for _, p := range unknownNames(stmt, d, cat) {
					add(p)
				}
			}
		}
		slices.SortFunc(out, func(a, b editor.Problem) int { return a.Start - b.Start })
		return out
	}

	var many strings.Builder
	for i := range 200 {
		if i%20 == 0 {
			many.WriteString("-- leading comment\nSELECT o.totl FROM ordrs o;\n\n")
		} else {
			many.WriteString("SELECT id FROM orders;\n")
		}
	}
	cases := []struct {
		name string
		text string
		opts sqltext.SplitOptions
	}{
		{"multi_comments", "-- a\nSELECT * FROM ordrs;\n/* mid */ SELECT count(* FROM orders;\n; ; SELECT 'é日' FROM ordrs", sqltext.SplitOptions{}},
		{"blank_line_mode", "SELECT * FROM ordrs\n\nSELECT o.totl FROM orders o\n\nSELECT 'open", sqltext.SplitOptions{Mode: sqltext.BlankLineAndSemicolon}},
		{"200_statements", many.String(), sqltext.SplitOptions{Mode: sqltext.SemicolonOnly}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := checkText(tc.text, sqltext.Postgres, tc.opts, fakeCatalog{})
			want := fullScan(tc.text, sqltext.Postgres, tc.opts, fakeCatalog{})
			if len(got) != len(want) {
				t.Fatalf("got %d problems, want %d:\n got=%+v\nwant=%+v", len(got), len(want), got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("problem[%d]: got %+v, want %+v", i, got[i], want[i])
				}
			}
		})
	}
}
