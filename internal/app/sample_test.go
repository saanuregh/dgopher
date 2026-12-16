package app

import (
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"testing"
)

func TestSampleDatabase(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	testutil.Snapshot(t, tt, "welcome")
	if err := tt.Click("Try the sample"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.focusedWindow().tabs().Len() == 1 })
	q := a.focusedWindow().tabs().At(0).(*query.Tab)
	testutil.SetCaret(tt, q.Editor, 80)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the sample query's 8 rows", func() bool { return resultRows(tt, q, 8) })

	tt.Frame()
	testutil.Snapshot(t, tt, "sample")
}
