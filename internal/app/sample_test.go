package app

import (
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSampleDatabase(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1280, 800)
	testutil.Snapshot(t, tt, "welcome")
	if err := tt.Click("Try the sample"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.current.tabs().Len() == 1 })
	q := a.current.tabs().At(0).(*query.Tab)
	testutil.SetCaret(tt, q.Editor, 80)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the sample query's 8 rows", func() bool { return resultRows(tt, q, 8) })

	tt.Frame()
	testutil.Snapshot(t, tt, "sample")
}
