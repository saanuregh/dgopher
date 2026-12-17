package keymap

import (
	"slices"

	"github.com/egoist/mygo/ui"
)

type handlerReg struct {
	id    string
	el    ui.Element
	later bool
	when  func() bool
	fn    func(Binding)
}

func (h *handlerReg) matches(b Binding) bool {
	if h.later {
		if primary, ok := Primary(h.id); ok && !b.Keys.Sequence() && b.Arg == 0 && b.Keys.First == primary {
			return false
		}
	}
	if h.when != nil && !h.when() {
		return false
	}
	return true
}

func (w *Window) removeHandler(h *handlerReg) {
	if i := slices.Index(w.handlers, h); i >= 0 {
		w.handlers = slices.Delete(w.handlers, i, i+1)
	}
}

func (w *Window) attachElementKey(el ui.Element) {
	if !el.Valid() {
		return
	}
	st := w.ensureHandlerHook(el)
	st.handlers++
	ui.OnCleanup(func() {
		if st.handlers > 0 {
			st.handlers--
		}
		if !el.Valid() {
			delete(w.elState, el)
		}
	})
}

func registerHandler(h *handlerReg) {
	w := ensureWindowForMount()
	w.handlers = append(w.handlers, h)
	ui.OnCleanup(func() {
		w.removeHandler(h)
	})
	if h.el.Valid() {
		w.attachElementKey(h.el)
		return
	}
	cmd, _ := Lookup(h.id)
	if !w.attached || cmd.Scope != Global {
		dialogOnly := cmd.Scope == Dialog
		ui.DynamicOn(Version, func(uint64) {
			t := cur()
			var primary Chord
			var hasPrimary bool
			if h.later {
				primary, hasPrimary = Primary(h.id)
			}
			var seen []Chord
			for _, b := range t.byCommand[h.id] {
				if b.Keys.Sequence() {
					continue
				}
				if h.later && hasPrimary && b.Arg == 0 && b.Keys.First == primary {
					continue
				}
				ch := b.Keys.First
				if t.firstSet[ch] || slices.Contains(seen, ch) {
					continue
				}
				seen = append(seen, ch)
				ui.Shortcut(ch.Mods, ch.Key, func() {
					w.dispatchChord(ch, dialogOnly)
				})
			}
		})
	}
}

// On registers fn to run when any key bound to id is pressed in the current
// window, and unregisters it automatically via ui.OnCleanup.
func On(id string, fn func()) {
	registerHandler(&handlerReg{id: id, fn: func(Binding) { fn() }})
}

// OnArg registers fn to run with the binding's integer argument when any key
// bound to id is pressed in the current window.
func OnArg(id string, fn func(int)) {
	registerHandler(&handlerReg{id: id, fn: func(b Binding) { fn(b.Arg) }})
}

// OnWhen registers fn to run when a key bound to id is pressed and when
// returns true.
func OnWhen(id string, when func() bool, fn func()) {
	registerHandler(&handlerReg{id: id, when: when, fn: func(Binding) { fn() }})
}

// OnLater registers fn for all bindings of id except its primary single-chord
// non-argument binding (which the native macOS menu bar handles).
func OnLater(id string, fn func()) {
	registerHandler(&handlerReg{id: id, later: true, fn: func(Binding) { fn() }})
}

// OnWhenWith registers fn to run with the matched Binding when a key bound to
// id is pressed and when returns true.
func OnWhenWith(id string, when func() bool, fn func(Binding)) {
	registerHandler(&handlerReg{id: id, when: when, fn: fn})
}

// OnElement registers fn to run when any key bound to id is pressed while
// focus is on or within el, auto-unregistered via ui.OnCleanup.
func OnElement(el ui.Element, id string, fn func()) {
	registerHandler(&handlerReg{id: id, el: el, fn: func(Binding) { fn() }})
}

// OnElementWhen registers fn to run when any key bound to id is pressed while
// focus is on or within el and when returns true.
func OnElementWhen(el ui.Element, id string, when func() bool, fn func()) {
	registerHandler(&handlerReg{id: id, el: el, when: when, fn: func(Binding) { fn() }})
}

func (w *Window) handleElementKeyOnly(el ui.Element, k ui.KeyEvent) bool {
	if k.Key == ui.KeyUnknown {
		return false
	}
	ch := Chord{Mods: k.Mods, Key: k.Key}
	t := cur()
	if t.firstSet[ch] {
		return false
	}
	ks := Keystroke{First: ch}
	for i := len(w.handlers) - 1; i >= 0; i-- {
		h := w.handlers[i]
		if h.el != el {
			continue
		}
		for _, b := range t.byCommand[h.id] {
			if b.Keys.Sequence() || b.Keys != ks {
				continue
			}
			if h.matches(b) {
				h.fn(b)
				return true
			}
		}
	}
	return false
}

func (w *Window) runCommand(id string, b Binding) bool {
	for i := len(w.handlers) - 1; i >= 0; i-- {
		h := w.handlers[i]
		if h.id != id || !h.el.Valid() || !h.el.FocusWithin() {
			continue
		}
		if h.matches(b) {
			h.fn(b)
			return true
		}
	}
	return w.runNonElementCommand(id, b)
}

func (w *Window) runNonElementCommand(id string, b Binding) bool {
	for i := len(w.handlers) - 1; i >= 0; i-- {
		h := w.handlers[i]
		if h.id != id || h.el.Valid() {
			continue
		}
		if h.matches(b) {
			h.fn(b)
			return true
		}
	}
	return false
}

// mountModalSafeShortcuts registers OverlayShortcuts on a Dialog scope element
// for every ModalSafe command's single-chord bindings so zoom and similar
// commands remain reachable over modal overlays while still letting focused
// OnKey handlers (such as ShortcutRecorder) run first.
func (w *Window) mountModalSafeShortcuts(el ui.Element) {
	ui.DynamicOn(Version, func(uint64) {
		t := cur()
		var seen []Chord
		for _, cmd := range Commands {
			if !cmd.ModalSafe {
				continue
			}
			for _, b := range t.byCommand[cmd.ID] {
				if b.Keys.Sequence() || (b.Scope != Global && b.Scope != Dialog) {
					continue
				}
				ch := b.Keys.First
				if t.firstSet[ch] || slices.Contains(seen, ch) {
					continue
				}
				seen = append(seen, ch)
				id, binding := cmd.ID, b
				el.OverlayShortcut(ch.Mods, ch.Key, func() {
					w.runCommand(id, binding)
				})
			}
		}
	})
}
