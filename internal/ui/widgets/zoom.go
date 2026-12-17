package widgets

import (
	"slices"
	"sync"

	"github.com/egoist/mygo/ui"
)

type windowZoom struct {
	onScroll func(ui.ScrollEvent) bool
	onPinch  func(ui.Pinch)
}

var (
	windowZoomMu sync.Mutex
	windowZoomBy = map[*ui.Context][]*windowZoom{}
)

// RegisterWindowZoom registers the window's scroll and pinch zoom handlers for
// the current UI context, auto-removed via ui.OnCleanup. Registrations stack
// LIFO so nested mounts do not clear the root registration when they unmount.
func RegisterWindowZoom(onScroll func(ui.ScrollEvent) bool, onPinch func(ui.Pinch)) {
	c := ui.Current()
	if c == nil {
		return
	}
	h := &windowZoom{onScroll: onScroll, onPinch: onPinch}
	windowZoomMu.Lock()
	windowZoomBy[c] = append(windowZoomBy[c], h)
	windowZoomMu.Unlock()
	ui.OnCleanup(func() {
		windowZoomMu.Lock()
		list := windowZoomBy[c]
		if i := slices.Index(list, h); i >= 0 {
			list = slices.Delete(list, i, i+1)
			if len(list) == 0 {
				delete(windowZoomBy, c)
			} else {
				windowZoomBy[c] = list
			}
		}
		windowZoomMu.Unlock()
	})
}

func lookupWindowZoom(c *ui.Context) *windowZoom {
	if c == nil {
		return nil
	}
	windowZoomMu.Lock()
	list := windowZoomBy[c]
	var h *windowZoom
	if len(list) > 0 {
		h = list[len(list)-1]
	}
	windowZoomMu.Unlock()
	return h
}

// HandleZoomScroll forwards ev to c's registered window scroll zoom handler
// and reports whether it consumed the scroll event.
func HandleZoomScroll(c *ui.Context, ev ui.ScrollEvent) bool {
	if h := lookupWindowZoom(c); h != nil && h.onScroll != nil {
		return h.onScroll(ev)
	}
	return false
}

// HandleZoomPinch forwards ev to c's registered window pinch zoom handler.
func HandleZoomPinch(c *ui.Context, ev ui.Pinch) {
	if h := lookupWindowZoom(c); h != nil && h.onPinch != nil {
		h.onPinch(ev)
	}
}

// AttachWindowZoom attaches OnScroll and OnPinch handlers to el delegating to
// the current window context's registered zoom handlers.
func AttachWindowZoom(el ui.Element) {
	c := ui.Current()
	el.OnPinch(func(ev ui.Pinch) { HandleZoomPinch(c, ev) })
	el.OnScroll(func(ev ui.ScrollEvent) bool { return HandleZoomScroll(c, ev) })
}

// ZoomSteps turns what zooms a window by gesture, a touchpad's pinch and
// scrolling with ⌘ (Ctrl elsewhere) held, into steps of zoom. A pinch
// comes as many small scales, which it multiplies until they make a step.
type ZoomSteps struct {
	wheel WheelZoom
	pinch float64
}

// pinchStep is how far a pinch goes for a step of zoom.
const pinchStep = 1.1

// Pinch returns the step ev zooms by, 1 larger, -1 smaller, or 0 while the
// gesture is still accumulating toward a step.
func (z *ZoomSteps) Pinch(ev ui.Pinch) int {
	if z.pinch == 0 {
		z.pinch = 1
	}
	z.pinch *= float64(ev.Scale)
	var step int
	switch {
	case z.pinch >= pinchStep:
		step = 1
	case z.pinch <= 1/pinchStep:
		step = -1
	default:
		return 0
	}
	z.pinch = 1
	return step
}

// Scroll returns the step ev zooms by, 1 larger and -1 smaller, and whether
// ev is a zoom gesture (scrolling with ⌘ held), even by less than a step.
func (z *ZoomSteps) Scroll(ev ui.ScrollEvent) (step int, took bool) {
	return z.wheel.Step(ev)
}

// WheelZoom turns scrolling with ⌘ (Ctrl elsewhere) held into steps of
// zoom, one for a mouse wheel's notch. Precise scrolling in DIPs (such as
// a touchpad's) takes a step each wheelStep DIPs, which it adds up.
type WheelZoom struct{ rest float32 }

// wheelStep is how far precise scrolling in DIPs goes for one zoom step.
const wheelStep = 50

// Step returns the step ev zooms by, 1 larger and -1 smaller, and
// whether ev is scrolling with ⌘ held, which zooms rather than scrolls,
// even by less than a step.
func (w *WheelZoom) Step(ev ui.ScrollEvent) (int, bool) {
	if ev.Mods != ui.Cmd {
		return 0, false
	}
	if ev.Momentum {
		return 0, true // a touchpad's glide after the fingers left
	}
	if !ev.Precise {
		w.rest = -ev.DY // a notch: a step of its own
	} else if w.rest -= ev.DY; w.rest > -wheelStep && w.rest < wheelStep {
		return 0, true
	}
	step := 0
	switch {
	case w.rest > 0:
		step = 1
	case w.rest < 0:
		step = -1
	}
	w.rest = 0
	return step, true
}
