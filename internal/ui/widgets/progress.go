package widgets

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ShowAfter is how long work runs before it shows: what ends sooner would
// only flash.
const ShowAfter = 300 * time.Millisecond

// MinShown is how long a sign of work, once shown, stays: less would
// read as a flicker.
const MinShown = 400 * time.Millisecond

// TimeValue is a timestamp or a reactive source of one.
type TimeValue interface {
	time.Time | func() time.Time | *ui.Signal[time.Time] | *ui.Memo[time.Time]
}

// Lasted returns a reactive signal that turns true once work begun at since
// (non-zero) has run for ShowAfter, and resets to false when since is zero.
// It uses the window clock (c.Now / c.After) and cancels its timer on cleanup.
func Lasted[V TimeValue](since V) *ui.Signal[bool] {
	c := ui.Current()
	if at, ok := any(since).(time.Time); ok {
		if at.IsZero() {
			return ui.NewSignal(false)
		}
		left := ShowAfter - c.Now().Sub(at)
		if left <= 0 {
			return ui.NewSignal(true)
		}
		shown := ui.NewSignal(false)
		cancel := c.After(left, func() { shown.Set(true) })
		ui.OnCleanup(cancel)
		return shown
	}
	shown := ui.NewSignal(false)
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stop)
	apply := func(at, _ time.Time) {
		stop()
		if at.IsZero() {
			shown.Set(false)
			return
		}
		left := ShowAfter - c.Now().Sub(at)
		if left <= 0 {
			shown.Set(true)
			return
		}
		shown.Set(false)
		cancel = c.After(left, func() {
			cancel = nil
			shown.Set(true)
		})
	}
	switch x := any(since).(type) {
	case func() time.Time:
		ui.Watch(x, apply)
	case *ui.Signal[time.Time]:
		ui.Watch(x.Get, apply)
	case *ui.Memo[time.Time]:
		ui.Watch(x.Get, apply)
	}
	return shown
}

// LastedBool returns a reactive signal that turns true once active has stayed
// true for ShowAfter, and resets immediately to false when active turns false.
// It uses the window clock (c.After) and cancels any pending timer on cleanup.
func LastedBool[V BoolValue](active V) *ui.Signal[bool] {
	c := ui.Current()
	if on, ok := any(active).(bool); ok {
		if !on {
			return ui.NewSignal(false)
		}
		shown := ui.NewSignal(false)
		cancel := c.After(ShowAfter, func() { shown.Set(true) })
		ui.OnCleanup(cancel)
		return shown
	}
	shown := ui.NewSignal(false)
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stop)
	apply := func(on, _ bool) {
		stop()
		shown.Set(false)
		if !on {
			return
		}
		cancel = c.After(ShowAfter, func() {
			cancel = nil
			shown.Set(true)
		})
	}
	ui.Watch(readBool(active), apply)
	return shown
}

// Spinner is an indeterminate activity indicator with a required accessible
// label (defaulting to "Loading" when empty). When size is given and positive,
// it sets Width and Height while keeping NoShrink and TextMuted in BaseStyle
// so callers can override color via Style.
func Spinner(label string, size ...float32) ui.Element {
	if label == "" {
		label = "Loading"
	}
	el := ui.Spinner().Label(label)
	if len(size) > 0 && size[0] > 0 {
		sz := size[0]
		el.BaseStyle(s.Width(sz), s.Height(sz), s.NoShrink(true), s.TextColor(s.Palette.TextMuted))
	}
	return el
}

// DelayedSpinner mounts Spinner(label, size...) only once active has stayed
// true for ShowAfter, so hidden spinners add zero flex gap.
func DelayedSpinner[V BoolValue](active V, label string, size ...float32) {
	shown := LastedBool(active)
	ui.Show(shown, func() {
		Spinner(label, size...)
	})
}

// ActivityBar is the app's one sign of work going on: a thin bar, moving,
// along the top of what holds it.
func ActivityBar() {
	ui.ProgressBar(-1).Style(s.Height(2), s.Radius(0)).Label("Working")
}

// Skeleton stands where rows being read will show, once the read has
// lasted ShowAfter since since: faint bars in the shape of a table, a
// light passing over them, so the wait shows where its result will be.
// The light only paints, from the clock; under reduced motion the bars
// keep still.
func Skeleton[V TimeValue](since V) {
	shown := Lasted(since)
	ui.Show(shown, func() {
		ui.Box().Style(s.Grow(1), s.Width(s.Fill)).Label("Reading the rows").Draw(func(p *ui.Painter, r ui.Rect) {
			txt := p.Theme().Text
			base, lit := txt.Alpha(0.05), txt.Alpha(0.11)
			// Where the light is along the width, from before the left edge
			// to past the right one.
			at := float32(-1e9)
			if !p.Preferences().ReduceMotion {
				p.AnimationFrameRate(pulseFrameRate)
				phase := float32(p.Now().UnixMilli()%skeletonSweep) / skeletonSweep
				at = r.X - 0.3*r.W + phase*1.6*r.W
			}
			const rowH, barH = 28, 10
			y := r.Y + 10
			for i := 0; y+rowH <= r.Y+r.H; i++ {
				x := r.X + 12
				for j, part := range skeletonCols {
					w := part * (r.W - 24)
					fill := skeletonFill[(i+j)%len(skeletonFill)]
					if i == 0 {
						fill = 0.45 // a column's name
					}
					bar := ui.Rect{X: x, Y: y + (rowH-barH)/2, W: max((w-16)*fill, 4), H: barH}
					d := (bar.X + bar.W/2 - at) / (0.22 * r.W)
					light := max(0, 1-d*d)
					col := base.Mix(lit, light)
					if i == 0 {
						col = col.Mix(lit, 0.5) // the header, a step stronger
					}
					p.Fill(bar, col, barH/2)
					x += w
				}
				y += rowH
			}
		})
	}, func() {
		ui.Box().Style(s.Grow(1))
	})
}

// skeletonSweep is how long, in milliseconds, the light takes to cross.
const skeletonSweep = 1400

// skeletonCols are the widths of the columns, as parts of the width;
// skeletonFill, how much of its cell a bar fills, varied from cell to cell
// as values are.
var (
	skeletonCols = []float32{0.14, 0.30, 0.24, 0.32}
	skeletonFill = []float32{0.9, 0.55, 0.75, 0.4, 0.65, 0.85, 0.5}
)
