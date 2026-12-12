package app

import (
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSnippets(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(a.view, 1000, 700)
	q := query.New(a, cn, "", "q", "SELECT 1;\nSELECT count(*) FROM t;")
	a.AddTab(q)
	testutil.SetCaret(tt, q.Editor, 15)
	a.AskSnippet(q)
	if a.dialogSlots.snippetForm == nil || a.dialogSlots.snippetForm.sql != "SELECT count(*) FROM t" {
		t.Fatalf("snippet form %+v", a.dialogSlots.snippetForm)
	}
	a.dialogSlots.snippetForm.name = "count t"
	tt.Frame()
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	p := a.projects[0]
	if len(p.Snippets) != 1 {
		t.Fatalf("snippets %+v", p.Snippets)
	}
	if raw, _ := os.ReadFile(filepath.Join(p.Dir, project.File)); !strings.Contains(string(raw), `"name": "count t"`) {
		t.Fatalf("the snippet is not in %s:\n%s", project.File, raw)
	}
	// It is in the palette, and inserts at the caret.
	a.openPalette(false)
	a.dialogSlots.palette.query = "count t"
	tt.Frame()
	if len(a.dialogSlots.palette.shown) == 0 || a.dialogSlots.palette.shown[0].group != "Snippet" {
		t.Fatalf("palette %+v", a.dialogSlots.palette.shown)
	}
	testutil.SetCaret(tt, q.Editor, 0)
	a.insertSnippet(p.Snippets[0])
	tt.Frame()
	if !strings.HasPrefix(q.Editor.Text(), "SELECT count(*) FROM tSELECT 1;") {
		t.Fatalf("text %q", q.Editor.Text())
	}
}
