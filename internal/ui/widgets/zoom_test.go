package widgets_test

import (
	"testing"

	"dgopher/internal/ui/widgets"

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
