package app

import (
	"slices"

	"github.com/egoist/mygo/ui"
)

// The window's zoom is the whole window's, as a browser's or VS Code's:
// everything in it larger or smaller, laid out again at that size, by its
// keys, a pinch, or the wheel with ⌘ held. The text of the editors and
// the grids alone has its sizes in the settings.

// zoomSteps are the zooms the keys step through, as a browser's.
var zoomSteps = []float32{0.5, 0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3}

// zoom is the windows' zoom, 1 when it was never set.
func (a *App) zoom() float32 {
	if z := a.layout.Zoom.Get(); z > 0 {
		return z
	}
	return 1
}

// stepZoom sets the zoom a step larger or smaller, or back to 1 for no
// step, and keeps it in the layout for the next run.
func (a *App) stepZoom(step int) {
	next := float32(1)
	if step != 0 {
		cur := a.layout.Zoom.Peek()
		if cur <= 0 {
			cur = 1
		}
		// The step next to the zoom now, which a layout written by hand
		// may have between two.
		at, _ := slices.BinarySearch(zoomSteps, cur)
		if step < 0 || at < len(zoomSteps) && zoomSteps[at] != cur {
			at--
		}
		if step > 0 {
			at++
		}
		next = zoomSteps[min(max(at, 0), len(zoomSteps)-1)]
	}
	a.layout.Zoom.Set(next)
}

// ZoomPinch zooms the window from a pinch gesture.
func (a *App) ZoomPinch(ev ui.Pinch) {
	if step := a.zoomSteps.Pinch(ev); step != 0 {
		a.stepZoom(step)
	}
}

// ZoomScroll zooms the window from scrolling with ⌘ held, and reports whether
// ev was a zoom gesture.
func (a *App) ZoomScroll(ev ui.ScrollEvent) bool {
	step, took := a.zoomSteps.Scroll(ev)
	if step != 0 {
		a.stepZoom(step)
	}
	return took
}
