package widgets_test

import (
	"testing"

	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A chosen row stays a light tint in a window that is not in front, gray
// there rather than the accent's, as macOS's lists show it: not the dark
// gray MyGo fades the accent to by default.
func TestChosenRowInInactiveWindow(t *testing.T) {
	for _, dark := range []bool{false, true} {
		chosen := ui.NewSignal(0)
		tt := testutil.NewTester(t, func() {
			c := ui.Current()
			th := ui.LightTheme()
			if dark {
				th = ui.DarkTheme()
			}
			c.SetTheme(th)
			ui.Box().Style(s.Grow(1), s.Background(s.Palette.Background)).Children(func() {
				widgets.ChosenRows(func() {
					ui.List([]int{0, 1, 2}, func(i int) int { return i }, func(_ int, _ ui.ListRow) {
						ui.Row().Style(s.Padding(8, 16)).Children(func() { ui.Text("row") })
					}).Select(chosen).KeepAccent().Style(s.Grow(1))
				})
			})
		}, 200, 120)
		tt.Frame()
		row, ok := tt.Find("row")
		if !ok {
			t.Fatal("no row")
		}
		at := func() (r, g, b int) {
			p := tt.Image().RGBAAt(int(row.X+row.W+20), int(row.Y+row.H/2))
			return int(p.R), int(p.G), int(p.B)
		}
		ar, ag, ab := at()
		tt.SetWindowActive(false)
		tt.Frame()
		ir, ig, ib := at()
		if max(ir, ig, ib)-min(ir, ig, ib) > 6 {
			t.Errorf("dark %v: the inactive row is not gray: %d %d %d", dark, ir, ig, ib)
		}
		if d := (ar + ag + ab - ir - ig - ib) / 3; d > 40 || d < -40 {
			t.Errorf("dark %v: the inactive row %d %d %d is far from the active tint %d %d %d", dark, ir, ig, ib, ar, ag, ab)
		}
	}
}
