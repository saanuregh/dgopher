package app

import (
	"iter"
	"slices"

	"dgopher/internal/ui/host"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/tablist"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// window is a window of the app and what it shows: its groups of tabs,
// one of them focused. The main window has the sidebar too; the others
// are tabs moved out of it.
type window struct {
	native *mygo.Window // nil before it is made, as in tests
	ctx    *ui.Context  // mounted UI context; nil before mount or after cleanup
	title  string       // what the system's window was last titled
	// panes are its groups of tabs, as a tree of splits.
	panes *panes.Layout
	// focusWant is where a key asked the keyboard focus to go.
	focusWant *ui.Signal[host.FocusReq]
	focusSeq  uint64
	// maximized follows the system's window, for the restore button the
	// app draws (drawsWindowButtons).
	maximized *ui.Signal[bool]
}

func newWindow() *window {
	return &window{
		panes:     panes.New(),
		focusWant: ui.NewSignal(host.FocusReq{}),
		maximized: ui.NewSignal(false),
	}
}

// tabs are the tabs of the focused group, which keys and commands act
// on.
func (w *window) tabs() *tablist.List { return &w.panes.Focused().Tabs }

// ActiveTab is the tab in front of the focused group, nil for none.
func (w *window) ActiveTab() widgets.Tab { return w.tabs().Active() }

// allTabs are the tabs of every group of the window.
func (w *window) allTabs() []widgets.Tab { return w.panes.Tabs() }

// holds reports whether a group of the window holds a tab.
func (w *window) holds(t widgets.Tab) bool { return w.panes.GroupOf(t) != nil }

// pinned reports whether a tab of the window is pinned in its group.
func (w *window) pinned(t widgets.Tab) bool {
	g := w.panes.GroupOf(t)
	return g != nil && g.Tabs.Pinned(t)
}

// tabCount counts the tabs of every group.
func (w *window) tabCount() int { return len(w.allTabs()) }

// several reports whether the window shows more than one group, each
// then with a tab bar of its own.
func (w *window) several() bool { return w.panes.Len() > 1 }

// requestFocus asks the view holding target in w to take keyboard focus,
// dropping an unconsumed request after one frame turn. Deferring clearFocus
// by two posts lets views mounted during the same flush claim focus via
// their own c.Post before the fallback clears it, still within one Frame.
func (w *window) requestFocus(target host.FocusTarget) {
	w.focusSeq++
	seq := w.focusSeq
	w.focusWant.Set(host.FocusReq{Target: target, Seq: seq})
	if w.ctx != nil {
		w.ctx.Post(func() {
			if w.ctx != nil {
				w.ctx.Post(func() { w.clearFocus(seq) })
			}
		})
	}
}

// clearFocus clears the pending focus request when its sequence still matches.
func (w *window) clearFocus(seq uint64) {
	if cur := w.focusWant.Peek(); cur.Seq == seq {
		w.focusWant.Set(host.FocusReq{})
	}
}

// disableAnimations disables transitions in w for the upcoming change.
func (w *window) disableAnimations() {
	if w.ctx != nil {
		w.ctx.DisableAnimations()
	}
}

// attachContext binds w to c on mount, schedules a c.Post drain of any
// pre-mount queued posts and toasts (never draining inline in the view body),
// and rotates wakeCtx to another mounted window on cleanup.
func (a *App) attachContext(w *window, c *ui.Context) {
	a.queueMu.Lock()
	w.ctx = c
	if a.wakeCtx == nil {
		a.wakeCtx = c
	}
	wake := a.takeWakeLocked()
	a.queueMu.Unlock()
	if wake != nil {
		wake.Post(a.drainMain)
	}
	if len(a.toasts) > 0 {
		c.Post(a.flushToasts)
	}
	ui.OnCleanup(func() {
		a.queueMu.Lock()
		if w.ctx == c {
			w.ctx = nil
		}
		if a.wakeCtx == c {
			a.wakeCtx = nil
			for _, other := range a.windows {
				if other.ctx != nil {
					a.wakeCtx = other.ctx
					break
				}
			}
			a.waking = false
		}
		nextWake := a.takeWakeLocked()
		a.queueMu.Unlock()
		if nextWake != nil {
			nextWake.Post(a.drainMain)
		}
	})
}

// windowView mounts a window.
func (a *App) windowView(w *window) func() {
	return func() {
		c := ui.Current()
		a.attachContext(w, c)
		a.view(w)
	}
}

// focusedWindow is the window the user last used. Safe to call both inside
// reactive bindings and outside views.
func (a *App) focusedWindow() *window {
	if w := a.lastFocused.Get(); w != nil && slices.Contains(a.windows, w) {
		return w
	}
	return a.main
}

// setFocusedWindow updates the focused window when w is open.
func (a *App) setFocusedWindow(w *window) {
	if w != nil && slices.Contains(a.windows, w) && a.lastFocused.Peek() != w {
		a.lastFocused.Set(w)
	}
}

// windowOf returns the window whose system window is native, or the
// focused window when native is nil or not among the app's windows.
func (a *App) windowOf(native *mygo.Window) *window {
	if native != nil {
		for _, w := range a.windows {
			if w.native == native {
				return w
			}
		}
	}
	return a.focusedWindow()
}

// everyTab yields the tabs of every window, with their window.
func (a *App) everyTab() iter.Seq2[*window, widgets.Tab] {
	return func(yield func(*window, widgets.Tab) bool) {
		a.windowsVer.Get()
		for _, w := range slices.Clone(a.windows) {
			for _, t := range w.allTabs() {
				if !yield(w, t) {
					return
				}
			}
		}
	}
}

// raise brings w to the front, when it is still open.
func (w *window) raise() {
	if w == nil || w.native == nil {
		return
	}
	w.native.Show()
	w.native.Focus()
}

// findTab brings forward the first tab of any window match accepts, in
// its window, which comes to the front: it reports the tab, and whether
// there was one.
func (a *App) findTab(match func(widgets.Tab) bool) (widgets.Tab, bool) {
	for w, t := range a.everyTab() {
		if match(t) {
			g := w.panes.GroupOf(t)
			g.Tabs.Select(t)
			w.panes.Focus(g)
			if w != a.focusedWindow() {
				a.setFocusedWindow(w)
				w.raise()
			}
			return t, true
		}
	}
	return nil, false
}

// removeTab takes a tab out of whichever window holds it, and reports the
// window, the group and the place it had there. A group but the last goes
// with its last tab, and a window but the main one with its last tab,
// after the turn: the caller may put another in its place.
func (a *App) removeTab(t widgets.Tab) (*window, *panes.Group, int, bool) {
	for _, w := range a.windows {
		g := w.panes.GroupOf(t)
		if g == nil {
			continue
		}
		i, _ := g.Tabs.Remove(t)
		if g.Tabs.Len() == 0 {
			a.Post(func() { a.dropEmptyGroup(w, g) })
		}
		return w, g, i, true
	}
	return nil, nil, 0, false
}

// dropEmptyGroup takes away a group left without tabs, and a window but
// the main one left without any.
func (a *App) dropEmptyGroup(w *window, g *panes.Group) {
	if g.Tabs.Len() > 0 || !slices.Contains(a.windows, w) {
		return
	}
	if w.panes.Len() > 1 {
		w.panes.Remove(g)
		return
	}
	if w != a.main && w.tabCount() == 0 {
		a.closeWindow(w)
	}
}

// moveToWindow moves a tab to a window, in front there; nil makes a new
// window for it. It returns the destination window, or nil when the tab
// was already gone.
func (a *App) moveToWindow(t widgets.Tab, to *window) *window {
	if !slices.ContainsFunc(a.windows, func(w *window) bool { return w.holds(t) }) {
		return nil // closed since the move was asked
	}
	if to == nil {
		to = a.openWindow()
	}
	from, _, _, ok := a.removeTab(t)
	if !ok {
		return nil
	}
	to.tabs().Add(t)
	if to != from {
		a.setFocusedWindow(to)
		to.raise()
	}
	return to
}

// followMaximized keeps w.maximized in step with its system window, for
// the restore button the app draws.
func (a *App) followMaximized(w *window) {
	if !drawsWindowButtons {
		return
	}
	set := func(on bool) func() {
		return func() { a.Post(func() { w.maximized.Set(on) }) }
	}
	w.native.OnMaximize(set(true))
	w.native.OnUnmaximize(set(false))
	w.maximized.Set(w.native.IsMaximized())
}

// tearOut moves a tab let go at, past the edge of the window from, to a
// new window under the pointer, as in a browser. The only tab of a window
// other than the main one stays, as Move to New Window leaves it.
func (a *App) tearOut(from *window, t widgets.Tab, at ui.Point) {
	if from != a.main && from.tabCount() == 1 {
		return
	}
	to := a.moveToWindow(t, nil)
	if to == nil || to == from || !to.holds(t) || from.native == nil || to.native == nil {
		return // closed since, or no system windows, as in tests
	}
	// The pointer over the new window's tab bar, where it let go. Where
	// the system places windows itself, as Wayland does, it stays put.
	b := from.native.ContentBounds()
	to.native.SetPosition(b.X+int(at.X)-tearOutGrab, b.Y+int(at.Y)-titleBarHeight/2)
}

// tearOutGrab is how far right of a new window's left edge a tab torn out
// of another lands under the pointer.
const tearOutGrab = 120

// outsideWindow reports whether at, in c's window coordinates, is past
// its edge.
func outsideWindow(c *ui.Context, at ui.Point) bool {
	sz := c.Size().Peek()
	return at.X < 0 || at.Y < 0 || at.X >= sz.Width || at.Y >= sz.Height
}

// openWindow makes a window of tabs, empty until a tab moves there.
func (a *App) openWindow() *window {
	w := newWindow()
	a.windows = append(a.windows, w)
	a.windowsVer.Set(a.windowsVer.Peek() + 1)
	if a.system.makeWindow != nil {
		a.system.makeWindow(w)
	}
	return w
}

// closeWindow takes a window away. Its tabs go back to the main window,
// unclosed: nothing in them is lost, as an open transaction.
func (a *App) closeWindow(w *window) {
	if w == a.main || !slices.Contains(a.windows, w) {
		return
	}
	a.windows = slices.DeleteFunc(a.windows, func(o *window) bool { return o == w })
	a.windowsVer.Set(a.windowsVer.Peek() + 1)
	for _, g := range w.panes.Groups() {
		for _, t := range g.Tabs.TakeAll() {
			a.main.tabs().Add(t)
		}
	}
	if a.lastFocused.Peek() == w {
		a.lastFocused.Set(a.main)
	}
	if w.native != nil {
		native := w.native
		w.native = nil
		native.Close()
	}
}
