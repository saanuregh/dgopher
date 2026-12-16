package app

import (
	"testing"

	"dgopher/internal/sqltext"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/editor"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestEditorSnapshot(t *testing.T) {
	t.Parallel()
	e := editor.New("-- top customers\nSELECT c.id, c.name, count(*) AS orders\nFROM customers c\nJOIN orders o ON o.customer_id = c.id\nWHERE c.email LIKE '%@example.com' AND o.total > 100.5\nGROUP BY 1, 2\nORDER BY orders DESC\nLIMIT 50;", sqltext.Generic)
	tt := testutil.NewTester(t, func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { e.View(13) })
	}, 700, 300)
	testutil.Snapshot(t, tt, "editor")
	if !tt.HasText("SQL editor") && len(tt.Texts()) == 0 {
		t.Fatal("nothing built")
	}
}
