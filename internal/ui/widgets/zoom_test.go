package widgets_test

import (
	"testing"

	"dgopher/internal/sqltext"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A pinch's small scales add up to steps, out larger and in smaller, and
// what is left of a step is kept for the next pinch.
func TestZoomStepsOfAPinch(t *testing.T) {
	var z widgets.ZoomSteps
	steps := 0
	for range 10 {
		steps += z.Pinch(ui.Pinch{Scale: 1.02})
	}
	// 1.02 five times is past 1.1: a step each five.
	if steps != 2 {
		t.Errorf("ten pinches of 1.02 made %d steps, want 2", steps)
	}
	if got := z.Pinch(ui.Pinch{Scale: 0.5}); got != -1 {
		t.Errorf("a pinch in by half made the step %d, want -1", got)
	}
}

// Scrolling with ⌘ held zooms, up larger: a notch a step, precise scrolling
// by pixels a step each 50 DIPs; without ⌘, or with another modifier too,
// it scrolls.
func TestWheelZoom(t *testing.T) {
	scroll := func(dy float32, mods ui.Modifiers, precise bool) ui.ScrollEvent {
		return ui.ScrollEvent{DY: dy, Mods: mods, Precise: precise}
	}
	type result struct {
		step int
		ok   bool
	}
	for _, tc := range []struct {
		name string
		evs  []ui.ScrollEvent
		want []result
	}{
		{"notches", []ui.ScrollEvent{scroll(-50, ui.Cmd, false), scroll(50, ui.Cmd, false)}, []result{{1, true}, {-1, true}}},
		{"precise notches", []ui.ScrollEvent{scroll(-75, ui.Cmd, true), scroll(-75, ui.Cmd, true), scroll(75, ui.Cmd, true)}, []result{{1, true}, {1, true}, {-1, true}}},
		{"a touchpad", []ui.ScrollEvent{scroll(-20, ui.Cmd, true), scroll(-20, ui.Cmd, true), scroll(-20, ui.Cmd, true)}, []result{{0, true}, {0, true}, {1, true}}},
		{"no ⌘", []ui.ScrollEvent{scroll(-50, 0, false)}, []result{{0, false}}},
		{"⌘⇧", []ui.ScrollEvent{scroll(-50, ui.Cmd|ui.Shift, false)}, []result{{0, false}}},
	} {
		var w widgets.WheelZoom
		for i, ev := range tc.evs {
			if step, ok := w.Step(ev); (result{step, ok}) != tc.want[i] {
				t.Errorf("%s, event %d: %d, %v; want %v", tc.name, i, step, ok, tc.want[i])
			}
		}
	}
}

func TestWindowZoomRegistryAndEditorScroll(t *testing.T) {
	var (
		ctx         *ui.Context
		outerScroll int
		outerPinch  int
		innerScroll int
		innerOn     = ui.NewSignal(false)
		dialogOpen  = ui.NewSignal(false)
		codeText    = ui.NewSignal("line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8\n")
		sqlEd       = editor.New("SELECT 1;\nSELECT 2;\nSELECT 3;\nSELECT 4;\nSELECT 5;\nSELECT 6;\n", sqltext.Generic)
		codeArea    = &editor.CodeArea{Label: "Code area"}
		edEl        ui.Element
		areaEl      ui.Element
	)

	tt := testutil.NewTester(t, func() {
		ctx = ui.Current()
		widgets.RegisterWindowZoom(
			func(ev ui.ScrollEvent) bool {
				if ev.Mods == ui.Cmd {
					outerScroll++
					return true
				}
				return false
			},
			func(ui.Pinch) { outerPinch++ },
		)
		root := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill))
		widgets.AttachWindowZoom(root)
		root.Children(func() {
			edEl = sqlEd.View(13).Style(s.Height(120), s.Width(s.Fill))
			areaEl = codeArea.View(codeText).Style(s.Height(120), s.Width(s.Fill))
			ui.Show(innerOn.Get, func() {
				widgets.RegisterWindowZoom(
					func(ev ui.ScrollEvent) bool {
						if ev.Mods == ui.Cmd {
							innerScroll++
							return true
						}
						return false
					},
					func(ui.Pinch) {},
				)
			})
			widgets.Dialog(dialogOpen, widgets.DialogSmall, func(panel ui.Element) {
				ui.Column().Style(s.Padding(widgets.DialogPad)).Children(func() {
					ui.Text("Modal zoom test")
				})
			})
		})
	}, 500, 400)
	tt.Frame()

	// Cmd+Scroll over SQL Editor forwards to registered window zoom; plain scroll does not.
	edBounds := edEl.Bounds()
	edCenter := ui.Point{X: edBounds.X + edBounds.W/2, Y: edBounds.Y + edBounds.H/2}
	tt.SendScroll(edCenter, ui.ScrollEvent{DY: -50, Mods: ui.Cmd, Precise: true})
	tt.SendScroll(edCenter, ui.ScrollEvent{DY: 50, Mods: 0, Precise: true})
	if outerScroll != 1 {
		t.Fatalf("after Editor Cmd+Scroll + plain scroll: outerScroll=%d, want 1", outerScroll)
	}

	// Cmd+Scroll over CodeArea forwards to registered window zoom; plain scroll does not.
	areaBounds := areaEl.Bounds()
	areaCenter := ui.Point{X: areaBounds.X + areaBounds.W/2, Y: areaBounds.Y + areaBounds.H/2}
	tt.SendScroll(areaCenter, ui.ScrollEvent{DY: -50, Mods: ui.Cmd, Precise: true})
	tt.SendScroll(areaCenter, ui.ScrollEvent{DY: 50, Mods: 0, Precise: true})
	if outerScroll != 2 {
		t.Fatalf("after CodeArea Cmd+Scroll + plain scroll: outerScroll=%d, want 2", outerScroll)
	}

	// Nested registration takes precedence while mounted, and outer resumes on cleanup.
	innerOn.Set(true)
	tt.Frame()
	tt.SendScroll(edCenter, ui.ScrollEvent{DY: -50, Mods: ui.Cmd, Precise: true})
	if innerScroll != 1 || outerScroll != 2 {
		t.Fatalf("nested mount: innerScroll=%d outerScroll=%d, want 1, 2", innerScroll, outerScroll)
	}
	innerOn.Set(false)
	tt.Frame()
	tt.SendScroll(edCenter, ui.ScrollEvent{DY: -50, Mods: ui.Cmd, Precise: true})
	if innerScroll != 1 || outerScroll != 3 {
		t.Fatalf("after nested unmount: innerScroll=%d outerScroll=%d, want 1, 3", innerScroll, outerScroll)
	}

	// Dialog backdrop forwards both Cmd+Scroll and Pinch over modals.
	dialogOpen.Set(true)
	tt.Frame()
	tt.SendScroll(ui.Point{X: 250, Y: 200}, ui.ScrollEvent{DY: -50, Mods: ui.Cmd, Precise: true})
	tt.Pinch(ui.Point{X: 250, Y: 200}, 1.2)
	if outerScroll != 4 || outerPinch != 1 {
		t.Fatalf("over Dialog: outerScroll=%d outerPinch=%d, want 4, 1", outerScroll, outerPinch)
	}

	// Closing the window cleans up the registry so HandleZoomScroll returns false.
	tt.Close()
	if widgets.HandleZoomScroll(ctx, ui.ScrollEvent{DY: -50, Mods: ui.Cmd, Precise: true}) {
		t.Fatal("HandleZoomScroll returned true after window cleanup")
	}
}
