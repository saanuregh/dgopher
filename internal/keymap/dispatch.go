package keymap

import (
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

// sequenceWait is how long the second of two keys is waited for.
const sequenceWait = 1500 * time.Millisecond

// scopeOrder is the precedence order for live scope resolution: narrowest
// context first, matching Scope.contains (Notebook inside Editor; Dialog,
// Grid, Chat and Navigator over Editor; Global last).
var scopeOrder = [...]Scope{Dialog, Notebook, Grid, Chat, Navigator, Editor}

// keymapVer increments on NotifyReload so mounted windows and reactive
// readers re-sync their shortcuts and bindings. Use updates only the atomic
// table pointer so non-UI tests never touch MyGo's reactive graph.
var keymapVer = ui.NewSignal[uint64](0)

// Version returns the current reactive keymap revision. Views, effects and
// DynamicOn blocks read it to follow hot-reloaded keymaps.
func Version() uint64 { return keymapVer.Get() }

// NotifyReload notifies mounted windows and reactive readers that the active
// keymap changed after Use, SetBindings or Reset. Call on the UI thread.
func NotifyReload() { keymapVer.Set(keymapVer.Peek() + 1) }

type scopeMount struct {
	el    ui.Element
	scope Scope
}

type elKeyState struct {
	handlerHooked   bool
	interceptHooked bool
	intercepts      int
	handlers        int
	scopes          map[Scope]int // key present = listener attached; value = active mount count
}

// Window holds a window's retained keymap dispatch state: pending two-chord
// sequence, timeout timer, mounted scope containers, and registered handlers.
type Window struct {
	ctx         *ui.Context
	root        ui.Element
	attached    bool
	seqMounted  bool
	pending     *ui.Signal[Chord]
	cancelTimer func()
	scopes      []*scopeMount
	handlers    []*handlerReg
	elState     map[ui.Element]*elKeyState
	sweepAt     int
}

var (
	byCtxMu sync.Mutex
	byCtx   = map[*ui.Context]*Window{}
)

func lookupWindow(c *ui.Context) *Window {
	if c == nil {
		return nil
	}
	byCtxMu.Lock()
	w := byCtx[c]
	byCtxMu.Unlock()
	return w
}

func getOrCreateWindow(c *ui.Context) (*Window, bool) {
	byCtxMu.Lock()
	defer byCtxMu.Unlock()
	if w := byCtx[c]; w != nil {
		return w, false
	}
	w := &Window{
		ctx:     c,
		pending: ui.NewSignal(Chord{}),
		elState: map[ui.Element]*elKeyState{},
	}
	byCtx[c] = w
	return w, true
}

func deleteWindow(c *ui.Context, w *Window) {
	byCtxMu.Lock()
	if byCtx[c] == w {
		delete(byCtx, c)
	}
	byCtxMu.Unlock()
}

func ensureWindow() *Window {
	c := ui.Current()
	w, created := getOrCreateWindow(c)
	if created {
		ui.OnCleanup(func() {
			w.stopTimer()
			deleteWindow(c, w)
		})
	}
	return w
}

// AttachWindow binds keymap dispatch to the current window's root element and
// returns its Window controller. It mounts the window's first-chord, global
// single-chord, and pending second-chord shortcuts inside ui.DynamicOn(Version)
// so hot-reloads dispose old shortcuts cleanly, cancels pending chords on
// timeout, Escape, reload or window deactivation, and removes itself
// automatically via ui.OnCleanup when the window closes.
func AttachWindow(root ui.Element) *Window {
	w := ensureWindow()
	w.root = root
	w.attached = true
	w.InterceptPending(root)
	w.mountWindowShortcuts(true)
	return w
}

func ensureWindowForMount() *Window {
	w := ensureWindow()
	if !w.seqMounted {
		w.mountWindowShortcuts(false)
	}
	return w
}

func (w *Window) mountWindowShortcuts(includeGlobal bool) {
	if w.seqMounted {
		return
	}
	w.seqMounted = true
	ui.OnCleanup(func() {
		w.stopTimer()
		w.seqMounted = false
	})

	active := w.ctx.WindowActive()
	ui.Watch(active.Get, func(on, _ bool) {
		if !on {
			w.ClearPending()
		}
	})
	ui.Watch(Version, func(_, prev uint64) {
		if prev != 0 {
			w.ClearPending()
		}
	})

	ui.DynamicOn(Version, func(uint64) {
		t := cur()
		for _, ch := range t.firsts {
			ch := ch
			ui.Shortcut(ch.Mods, ch.Key, func() {
				w.onFirstChord(ch)
			})
		}
		if includeGlobal {
			for _, ch := range t.globalChords() {
				ch := ch
				ui.Shortcut(ch.Mods, ch.Key, func() {
					w.dispatchChord(ch, false)
				})
			}
		}
		ui.Show(w.Waiting, func() {
			first := w.pending.Peek()
			if first.Key == ui.KeyUnknown {
				return
			}
			var seen []Chord
			for _, k := range t.sequences {
				if k.First != first || slices.Contains(seen, k.Then) {
					continue
				}
				seen = append(seen, k.Then)
				then := k.Then
				ui.Shortcut(then.Mods, then.Key, func() {
					w.finishPending(first, then)
				})
			}
			ui.Shortcut(0, ui.KeyEscape, w.ClearPending)
		})
	})
}

func (w *Window) stopTimer() {
	if w.cancelTimer != nil {
		w.cancelTimer()
		w.cancelTimer = nil
	}
}

func (w *Window) waitingPeek() bool {
	return w.pending.Peek().Key != ui.KeyUnknown
}

func (w *Window) onFirstChord(ch Chord) {
	if w.waitingPeek() {
		return
	}
	w.stopTimer()
	w.pending.Set(ch)
	w.cancelTimer = w.ctx.After(sequenceWait, func() {
		w.cancelTimer = nil
		w.pending.Set(Chord{})
	})
}

// Waiting reports whether the window is waiting for the second chord of a
// two-chord sequence. It reads a reactive signal and is safe to pass to
// ui.Show.
func (w *Window) Waiting() bool {
	return w.pending.Get().Key != ui.KeyUnknown
}

// Pending returns the pending first chord formatted for the platform, or ""
// when no two-chord sequence is waiting. It reads a reactive signal.
func (w *Window) Pending() string {
	ch := w.pending.Get()
	if ch.Key == ui.KeyUnknown {
		return ""
	}
	return ch.Label()
}

// ClearPending cancels any pending two-chord key sequence and its timeout.
func (w *Window) ClearPending() {
	w.stopTimer()
	if w.pending.Peek().Key != ui.KeyUnknown {
		w.pending.Set(Chord{})
	}
}

// Waiting reports whether the current window is waiting for the second chord
// of a two-chord sequence. It reads a reactive signal.
func Waiting() bool {
	c := ui.Current()
	w := lookupWindow(c)
	if w == nil {
		return false
	}
	return w.Waiting()
}

// Pending returns the current window's pending first chord formatted for the
// platform, or "" when none waits. It reads a reactive signal for use in views
// and bindings.
func Pending() string {
	c := ui.Current()
	w := lookupWindow(c)
	if w == nil {
		return ""
	}
	return w.Pending()
}

// PendingIn returns ctx's pending first chord formatted for the platform, or
// "" when none waits. It peeks without subscribing and is safe to call from
// tests and outside views.
func PendingIn(ctx *ui.Context) string {
	w := lookupWindow(ctx)
	if w == nil {
		return ""
	}
	ch := w.pending.Peek()
	if ch.Key == ui.KeyUnknown {
		return ""
	}
	return ch.Label()
}

func (w *Window) elementState(el ui.Element) *elKeyState {
	if w.elState == nil {
		w.elState = map[ui.Element]*elKeyState{}
	}
	if w.sweepAt == 0 {
		w.sweepAt = 64
	}
	if len(w.elState) > w.sweepAt {
		for k := range w.elState {
			if !k.Valid() {
				delete(w.elState, k)
			}
		}
		w.sweepAt = max(64, len(w.elState)*2)
	}
	st := w.elState[el]
	if st == nil {
		st = &elKeyState{}
		w.elState[el] = st
	}
	return st
}

func (w *Window) ensureHandlerHook(el ui.Element) *elKeyState {
	st := w.elementState(el)
	if !st.handlerHooked {
		st.handlerHooked = true
		el.OnKey(func(k ui.KeyEvent) bool {
			if st.handlers <= 0 {
				return false
			}
			if w.HandleSecond(k) {
				return true
			}
			return w.handleElementKeyOnly(el, k)
		})
	}
	return st
}

func (w *Window) ensureScopeHook(el ui.Element, scope Scope) *elKeyState {
	st := w.elementState(el)
	if st.scopes == nil {
		st.scopes = map[Scope]int{}
	}
	if _, attached := st.scopes[scope]; !attached {
		st.scopes[scope] = 0
		el.OnKey(func(k ui.KeyEvent) bool {
			if st.scopes[scope] <= 0 {
				return false
			}
			if w.HandleSecond(k) {
				return true
			}
			return w.handleScopeKeyOnly(scope, k)
		})
	}
	return st
}

// InterceptPending attaches a prepended key listener to el so that while a
// two-chord sequence is waiting, Escape cancels it and any matching second
// chord runs before el's own key handler.
func (w *Window) InterceptPending(el ui.Element) {
	if !el.Valid() {
		return
	}
	st := w.elementState(el)
	if !st.interceptHooked {
		st.interceptHooked = true
		el.OnKey(func(k ui.KeyEvent) bool {
			if st.intercepts <= 0 {
				return false
			}
			return w.HandleSecond(k)
		})
	}
	st.intercepts++
	ui.OnCleanup(func() {
		if st.intercepts > 0 {
			st.intercepts--
		}
		if !el.Valid() {
			delete(w.elState, el)
		}
	})
}

// InterceptPending attaches a prepended key listener to el on the current
// window so pending two-chord sequences preempt el's default key handling.
func InterceptPending(el ui.Element) {
	ensureWindowForMount().InterceptPending(el)
}

// HandleSecond processes ev when a two-chord key sequence is waiting for its
// second key: Escape cancels the sequence, and any matching second chord
// completes and dispatches it before the focused widget sees the key. Returns
// false immediately when no sequence is pending or ev does not match.
func (w *Window) HandleSecond(ev ui.KeyEvent) bool {
	if ev.Key == ui.KeyUnknown {
		return false
	}
	return w.handlePendingChord(Chord{Mods: ev.Mods, Key: ev.Key})
}

// HandleSecond processes ev against the current window's pending two-chord
// sequence (for example, from editor.State.OnInput).
func HandleSecond(ev ui.KeyEvent) bool {
	w := lookupWindow(ui.Current())
	if w == nil {
		return false
	}
	return w.HandleSecond(ev)
}

func (w *Window) handlePendingChord(ch Chord) bool {
	first := w.pending.Peek()
	if first.Key == ui.KeyUnknown {
		return false
	}
	if ch.Key == ui.KeyEscape && ch.Mods == 0 {
		w.ClearPending()
		return true
	}
	ks := Keystroke{First: first, Then: ch}
	if !cur().seqSet[ks] {
		return false
	}
	w.ClearPending()
	w.dispatchKeystroke(ks, false)
	return true
}

func (w *Window) finishPending(first, then Chord) {
	if w.pending.Peek() != first {
		return
	}
	w.ClearPending()
	w.dispatchKeystroke(Keystroke{First: first, Then: then}, false)
}

// ScopeElement registers el as a container for scope in this window,
// auto-unregistered via ui.OnCleanup. Its prepended key handler handles
// pending second chords and single-chord bindings of scope while focus is
// inside el.
func (w *Window) ScopeElement(el ui.Element, scope Scope) {
	if !el.Valid() {
		return
	}
	sm := &scopeMount{el: el, scope: scope}
	w.scopes = append(w.scopes, sm)
	st := w.ensureScopeHook(el, scope)
	st.scopes[scope]++
	ui.OnCleanup(func() {
		w.removeScope(sm)
		if st.scopes[scope] > 0 {
			st.scopes[scope]--
		}
		if !el.Valid() {
			delete(w.elState, el)
		}
	})
	if scope == Dialog {
		w.mountModalSafeShortcuts(el)
		if w.waitingPeek() {
			w.ctx.Post(w.ClearPending)
		}
	}
}

// ScopeElement registers el as a container for scope in the current window.
func ScopeElement(el ui.Element, scope Scope) {
	ensureWindowForMount().ScopeElement(el, scope)
}

func (w *Window) removeScope(sm *scopeMount) {
	if i := slices.Index(w.scopes, sm); i >= 0 {
		w.scopes = slices.Delete(w.scopes, i, i+1)
	}
}

func (w *Window) handleScopeKeyOnly(scope Scope, k ui.KeyEvent) bool {
	if k.Key == ui.KeyUnknown {
		return false
	}
	ch := Chord{Mods: k.Mods, Key: k.Key}
	t := cur()
	if t.firstSet[ch] {
		return false
	}
	ks := Keystroke{First: ch}
	e, ok := t.bound[scope][ks]
	if !ok {
		return false
	}
	b := Binding{Keys: ks, Scope: scope, Arg: e.arg}
	return w.runCommand(e.id, b)
}

func (w *Window) dispatchChord(ch Chord, dialogOnly bool) bool {
	if !dialogOnly && w.waitingPeek() {
		return w.handlePendingChord(ch)
	}
	return w.dispatchKeystroke(Keystroke{First: ch}, dialogOnly)
}

func (w *Window) dispatchKeystroke(ks Keystroke, dialogOnly bool) bool {
	t := cur()
	if dialogOnly {
		for _, s := range []Scope{Dialog, Global} {
			if e, ok := t.bound[s][ks]; ok {
				if cmd, _ := Lookup(e.id); cmd.Scope == Dialog {
					b := Binding{Keys: ks, Scope: s, Arg: e.arg}
					if w.runCommand(e.id, b) {
						return true
					}
				}
			}
		}
		return false
	}

	// Pass 1: focused scopes in narrowest-first precedence order.
	focused := w.focusedScopes()
	for _, s := range scopeOrder {
		if !focused[s] {
			continue
		}
		if e, ok := t.bound[s][ks]; ok {
			b := Binding{Keys: ks, Scope: s, Arg: e.arg}
			if w.runCommand(e.id, b) {
				return true
			}
		}
	}

	// Pass 2: Global scope.
	if e, ok := t.bound[Global][ks]; ok {
		b := Binding{Keys: ks, Scope: Global, Arg: e.arg}
		if w.runCommand(e.id, b) {
			return true
		}
	}

	// Pass 3: non-element fallback for non-Global commands whose scope has no
	// focused container (for example, TableTab handling Commit/Rollback, or a
	// tab when focus == 0). A Global command narrowed to a scope never fires
	// without that scope focused, and OnElement handlers require FocusWithin.
	for _, s := range scopeOrder {
		if focused[s] {
			continue
		}
		e, ok := t.bound[s][ks]
		if !ok {
			continue
		}
		if cmd, _ := Lookup(e.id); cmd.Scope == Global {
			continue
		}
		b := Binding{Keys: ks, Scope: s, Arg: e.arg}
		if w.runNonElementCommand(e.id, b) {
			return true
		}
	}
	return false
}

func (w *Window) focusedScopes() map[Scope]bool {
	var focused map[Scope]bool
	mark := func(s Scope) {
		if focused == nil {
			focused = map[Scope]bool{}
		}
		focused[s] = true
		if s == Notebook {
			focused[Editor] = true
		}
	}
	for _, sm := range w.scopes {
		if sm.el.Valid() && sm.el.FocusWithin() {
			mark(sm.scope)
		}
	}
	for _, h := range w.handlers {
		if h.el.Valid() && h.el.FocusWithin() {
			if cmd, ok := Lookup(h.id); ok && cmd.Scope != Global {
				mark(cmd.Scope)
			}
		}
	}
	return focused
}
