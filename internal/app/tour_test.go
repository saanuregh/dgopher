package app

import (
	"strings"
	"testing"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// The start page offers the tour, which goes from stop to stop, shows the
// sidebar at its stop, ends with Esc or Done, and is not offered after.
func TestTour(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	tt.Frame()
	if err := tt.Click("Take the Tour"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the first stop", func() bool { return tt.HasText("Welcome to DGopher") })

	// The tour overlay is modal: global shortcuts like Cmd+T must not leak behind it,
	// while Cmd+Scroll still zooms the window.
	tabsBefore := a.focusedWindow().tabs().Len()
	tt.Key(ui.Cmd, ui.KeyT)
	tt.Frame()
	if a.focusedWindow().tabs().Len() != tabsBefore || a.dialogSlots.palette.Peek() != nil {
		t.Fatalf("Cmd+T leaked behind tour modal: tabs=%d palette=%v", a.focusedWindow().tabs().Len(), a.dialogSlots.palette.Peek() != nil)
	}
	tt.SendScroll(ui.Point{X: 20, Y: 20}, ui.ScrollEvent{DY: -1, Mods: ui.Cmd})
	tt.Frame()
	if a.layout.Zoom.Peek() != 1.1 {
		t.Fatalf("Cmd+Scroll over tour backdrop did not zoom: got %v, want 1.1", a.layout.Zoom.Peek())
	}
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	if a.layout.Zoom.Peek() != 1 {
		t.Fatalf("Cmd+0 over tour modal did not reset zoom: got %v, want 1", a.layout.Zoom.Peek())
	}

	if err := tt.Click("Next"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if r, ok := a.tour.partRect(tourSidebar); !tt.HasText("Projects and connections") || !ok || r.W == 0 {
		t.Fatalf("the sidebar's stop: %q, parts %+v", tt.Texts(), a.tour.parts)
	}
	testutil.Snapshot(t, tt, "tour-sidebar")
	// Keys show as they are set on this system, never as macOS's alone.
	if open := keymap.Hint("Open Table", keymap.OpenTable); !strings.Contains(tourStops()[1].text, open) {
		t.Fatalf("the sidebar's stop names Open Table's key otherwise than %q: %q", open, tourStops()[1].text)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.tour.active.Peek() || !a.settings.TourDone || tt.HasText("Take the Tour") {
		t.Fatalf("Esc left the tour %v, done %v", a.tour.active.Peek(), a.settings.TourDone)
	}

	a.startTour()
	for range len(tourStops()) - 1 {
		tt.Frame()
		if err := tt.Click("Next"); err != nil {
			t.Fatal(err)
		}
	}
	tt.Frame()
	if err := tt.Click("Done"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.tour.active.Peek() {
		t.Fatal("Done left the tour on")
	}
}

// Every button of a stop is inside its card, at each stop: one with a
// button of its own, as Open the Palette, has four to fit.
func TestTourButtonsStayInTheCard(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1280, 800)
	a.startTour()
	for i, stop := range tourStops() {
		a.tour.stop.Set(i)
		tt.Frame()
		tt.Advance(time.Second) // what comes in, come
		tt.Frame()
		card, ok := tt.AccessNamed(stop.title)
		if !ok {
			t.Fatalf("stop %d shows no card named %q", i+1, stop.title)
		}
		for _, button := range []string{"End Tour", stop.action, "Back", "Next", "Done"} {
			r, ok := tt.Find(button)
			if button == "" || !ok {
				continue
			}
			if right, edge := r.X+r.W, card.Bounds.X+card.Bounds.W; right > edge || r.X < card.Bounds.X {
				t.Errorf("stop %d, %q: the button %q is at %v, past its card at %v", i+1, stop.title, button, r, card.Bounds)
			}
		}
	}
}
