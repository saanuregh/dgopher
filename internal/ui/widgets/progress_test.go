package widgets_test

import (
	"testing"
	"time"

	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Work shows only once it has gone on a moment: what ends sooner would
// only flash.
func TestLasted(t *testing.T) {
	since := ui.NewSignal(time.Time{})
	var shown *ui.Signal[bool]
	var now func() time.Time
	tt := testutil.NewTester(t, func() {
		now = ui.Current().Now
		shown = widgets.Lasted(since)
	}, 200, 100)
	tt.Frame()
	since.Set(now())
	tt.Frame()
	if shown.Peek() {
		t.Fatal("shown at once")
	}
	tt.Advance(widgets.ShowAfter)
	tt.Frame()
	if !shown.Peek() {
		t.Fatal("not shown once it lasted")
	}
}

// A morphing button takes the room the plain one does, for the same
// label: what follows it stays where it was.
func TestMorphButtonsMatchPlain(t *testing.T) {
	at := func(button func() ui.Element) ui.Rect {
		tt := testutil.NewTester(t, func() {
			ui.Row().Style(s.Padding(10)).Children(func() {
				button()
				ui.Text("after")
			})
		}, 300, 100)
		tt.Frame()
		next, _ := tt.Find("after")
		return next
	}
	for _, c := range []struct {
		name         string
		plain, morph func() ui.Element
	}{
		{"button", func() ui.Element { return ui.Button("Close") }, func() ui.Element { return widgets.MorphButton("Close") }},
		{"primary", func() ui.Element { return ui.PrimaryButton("Close") }, func() ui.Element { return widgets.MorphPrimaryButton("Close") }},
	} {
		if plain, morph := at(c.plain), at(c.morph); plain != morph {
			t.Errorf("%s: what follows at %v, after the plain one at %v", c.name, morph, plain)
		}
	}
}

// A dialog's first button stops its job while it runs, else closes the
// dialog, in one place: Cancel while running or before the job, Close once
// done.
func TestDismissButton(t *testing.T) {
	running, done := ui.NewSignal(false), ui.NewSignal(false)
	stopped, closed := 0, 0
	tt := testutil.NewTester(t, func() {
		ui.Row().Style(s.Padding(10)).Children(func() {
			widgets.DismissButton(running, done, func() { stopped++ }, func() { closed++ })
		})
	}, 300, 100)
	tt.Frame()
	if err := tt.Click("Cancel"); err != nil || closed != 1 || stopped != 0 {
		t.Fatalf("before the job: %v, closed %d, stopped %d", err, closed, stopped)
	}
	running.Set(true)
	tt.Frame()
	if err := tt.Click("Cancel"); err != nil || stopped != 1 || closed != 1 {
		t.Fatalf("while it runs: %v, closed %d, stopped %d", err, closed, stopped)
	}
	running.Set(false)
	done.Set(true)
	tt.Frame()
	if err := tt.Click("Close"); err != nil || closed != 2 || stopped != 1 {
		t.Fatalf("after it: %v, closed %d, stopped %d", err, closed, stopped)
	}
	// Running with nothing to stop it, Cancel does nothing.
	tt2 := testutil.NewTester(t, func() { widgets.DismissButton(true, true, nil, func() { closed++ }) }, 300, 100)
	tt2.Frame()
	if err := tt2.Click("Cancel"); err != nil || closed != 2 {
		t.Fatalf("with no stop: %v, closed %d", err, closed)
	}
}

func TestDelayedSpinnerAndLastedBool(t *testing.T) {
	mounted := ui.NewSignal(true)
	active := ui.NewSignal(false)
	var shown *ui.Signal[bool]

	tt := testutil.NewTester(t, func() {
		ui.Row().Style(s.Gap(10)).Children(func() {
			ui.Show(mounted.Get, func() {
				shown = widgets.LastedBool(active)
				widgets.DelayedSpinner(active, "Fetching rows", widgets.IconSmall)
			})
			ui.Text("after")
		})
	}, 300, 100)

	tt.Frame()
	afterHidden, ok := tt.Find("after")
	if !ok {
		t.Fatal("after text not found")
	}
	if shown.Peek() {
		t.Fatal("LastedBool true while inactive")
	}
	if _, found := tt.AccessByRole(ui.RoleProgress, "Fetching rows"); found {
		t.Fatal("DelayedSpinner mounted while inactive")
	}

	// Activate and advance less than ShowAfter: still hidden, no phantom gap.
	active.Set(true)
	tt.Frame()
	tt.Advance(widgets.ShowAfter - 50*time.Millisecond)
	tt.Frame()
	if shown.Peek() {
		t.Fatal("LastedBool true before ShowAfter")
	}
	if _, found := tt.AccessByRole(ui.RoleProgress, "Fetching rows"); found {
		t.Fatal("DelayedSpinner visible before ShowAfter")
	}
	if afterStillHidden, _ := tt.Find("after"); afterStillHidden.X != afterHidden.X {
		t.Fatalf("hidden DelayedSpinner shifted sibling: X=%v, want %v", afterStillHidden.X, afterHidden.X)
	}

	// Reset before ShowAfter cancels timer: advancing past original deadline stays false.
	active.Set(false)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if shown.Peek() {
		t.Fatal("LastedBool fired after active cleared before ShowAfter")
	}

	// Activate and hold for full ShowAfter -> visible with requested IconSmall size.
	active.Set(true)
	tt.Frame()
	tt.Advance(widgets.ShowAfter)
	tt.Frame()
	if !shown.Peek() {
		t.Fatal("LastedBool false after ShowAfter")
	}
	sp, found := tt.AccessByRole(ui.RoleProgress, "Fetching rows")
	if !found {
		t.Fatal("DelayedSpinner not visible after ShowAfter")
	}
	if sp.Bounds.W != widgets.IconSmall || sp.Bounds.H != widgets.IconSmall {
		t.Fatalf("Spinner bounds = (%v, %v), want (%v, %v)", sp.Bounds.W, sp.Bounds.H, widgets.IconSmall, widgets.IconSmall)
	}

	// Resets immediately when active turns false.
	active.Set(false)
	tt.Frame()
	if shown.Peek() {
		t.Fatal("LastedBool did not reset immediately on false")
	}
	if _, found := tt.AccessByRole(ui.RoleProgress, "Fetching rows"); found {
		t.Fatal("DelayedSpinner remained mounted after active turned false")
	}

	// Timer cleanup on unmount: start a pending timer, unmount before ShowAfter,
	// verify pending timers return to zero.
	active.Set(true)
	tt.Frame()
	if tt.Timers() == 0 {
		t.Fatal("expected pending timer while active before ShowAfter")
	}
	mounted.Set(false)
	tt.Frame()
	if got := tt.Timers(); got != 0 {
		t.Fatalf("unmounted LastedBool/DelayedSpinner leaked %d timers", got)
	}

	// Spinner with empty label falls back to "Loading" and allows Style override.
	tt2 := testutil.NewTester(t, func() {
		widgets.Spinner("", widgets.IconLarge).Style(s.TextColor(s.Palette.Accent))
	}, 100, 100)
	tt2.Frame()
	def, found := tt2.AccessByRole(ui.RoleProgress, "Loading")
	if !found {
		t.Fatal("Spinner with empty label did not default to Loading")
	}
	if def.Bounds.W != widgets.IconLarge || def.Bounds.H != widgets.IconLarge {
		t.Fatalf("Spinner(IconLarge) bounds = (%v, %v), want (%v, %v)", def.Bounds.W, def.Bounds.H, widgets.IconLarge, widgets.IconLarge)
	}
}
