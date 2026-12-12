package keymap

import (
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

// sequenceWait is how long the second of two keys is waited for.
const sequenceWait = 1500 * time.Millisecond

// frameState is what a window's keys did in its frame: the first of two
// keys pressed and waiting for the second, the keystrokes of two keys
// completed, and the contexts that asked for keys.
type frameState struct {
	waiting bool
	pending Chord
	since   time.Time
	fired   map[Keystroke]bool
	// asked are the contexts whose actions asked for their keys in this
	// frame, askedLast those of the last: an action's keys anywhere give
	// way to the same keys of a context that had them in the last frame.
	asked, askedLast map[Scope]bool
	services         ui.Services
}

// frames keeps each window's key-sequence state by window, and by the
// window's ui.Services so parallel headless test windows do not share
// mutable dispatch state.
var (
	framesMu   sync.Mutex
	frames     = map[any]*frameState{}
	byServices = map[ui.Services]*frameState{}
)

// frameOf returns the frame state for c's window, creating one on first
// use so callers that read keys without calling Dispatch stay isolated.
func frameOf(c *ui.Context) *frameState {
	svc := c.Services()
	framesMu.Lock()
	defer framesMu.Unlock()
	fs := byServices[svc]
	if fs == nil {
		fs = &frameState{services: svc}
		byServices[svc] = fs
	}
	return fs
}

// Forget lets a window closed go.
func Forget(window any) {
	framesMu.Lock()
	defer framesMu.Unlock()
	if fs := frames[window]; fs != nil {
		if byServices[fs.services] == fs {
			delete(byServices, fs.services)
		}
		delete(frames, window)
	}
}

// Dispatch takes the keys of two in a row in a window's frame, once
// before any action asks for its keys: the first key of each, then, once
// one was pressed, the keys that can follow it, until one is, Esc, or a
// while passes. What it keeps is the window's.
func Dispatch(c *ui.Context, window any) {
	svc := c.Services()
	framesMu.Lock()
	fs := frames[window]
	if fs == nil {
		fs = &frameState{}
		frames[window] = fs
	}
	fs.services = svc
	byServices[svc] = fs
	framesMu.Unlock()
	fs.askedLast, fs.asked = fs.asked, map[Scope]bool{}
	fs.fired = nil
	t := cur()
	now := c.Now()
	if fs.waiting {
		left := sequenceWait - now.Sub(fs.since)
		if left <= 0 {
			fs.waiting = false
		} else {
			for _, k := range t.sequences {
				if k.First == fs.pending && c.Shortcut(k.Then.Mods, k.Then.Key) && fs.waiting {
					fs.fired = map[Keystroke]bool{k: true}
					fs.waiting = false
				}
			}
			if fs.waiting && c.Shortcut(0, ui.KeyEscape) {
				fs.waiting = false
			}
			if fs.waiting {
				c.After(left)
			}
		}
		if !fs.waiting {
			c.Invalidate() // the status bar's pending key goes
		}
		return
	}
	for _, ch := range t.firsts {
		if c.Shortcut(ch.Mods, ch.Key) && !fs.waiting {
			fs.waiting, fs.pending, fs.since = true, ch, now
			c.After(sequenceWait)
			c.Invalidate()
		}
	}
}

// Pending is the first of two keys pressed in window, waiting for the
// second, as the platform shows it; "" when none waits.
func Pending(window any) string {
	framesMu.Lock()
	fs := frames[window]
	framesMu.Unlock()
	if fs == nil || !fs.waiting {
		return ""
	}
	return fs.pending.Label()
}

// shadowed reports whether a binding does not work now: one anywhere
// gives way to the same key of a context that asked for keys in the last
// frame, which holds the focus, as the narrower context wins in Zed; and
// an action of the window's bound in a narrower context works only while
// that context has the focus.
func shadowed(fs *frameState, id string, b Binding) bool {
	if cmd, _ := Lookup(id); b.Scope != cmd.Scope && cmd.Scope == Global {
		return !fs.askedLast[b.Scope]
	}
	if b.Scope != Global {
		return false
	}
	t := cur()
	for s := range fs.askedLast {
		if e, ok := t.bound[s][b.Keys]; s != Global && ok && e.id != id {
			return true
		}
	}
	return false
}

// pressedBinding reports whether a binding's keys were pressed: its one
// key, as c.Shortcut does, or its two, as Dispatch took them.
func pressedBinding(c *ui.Context, fs *frameState, b Binding) bool {
	if b.Keys.Sequence() {
		if fs.fired[b.Keys] {
			delete(fs.fired, b.Keys)
			return true
		}
		return false
	}
	return c.Shortcut(b.Keys.First.Mods, b.Keys.First.Key)
}

// ask notes that a context asked for an action's keys in this frame.
func ask(fs *frameState, id string) {
	if cmd, ok := Lookup(id); ok && fs.asked != nil {
		fs.asked[cmd.Scope] = true
	}
}

// Pressed reports whether a key of the action was pressed, as c.Shortcut
// does for one.
func Pressed(c *ui.Context, id string) bool {
	_, ok := PressedArg(c, id)
	return ok
}

// PressedArg reports whether a key of the action was pressed, and the
// argument its binding gives, 0 for none.
func PressedArg(c *ui.Context, id string) (int, bool) {
	b, ok := PressedWith(c, id)
	return b.Arg, ok
}

// PressedWith reports whether a key of the action was pressed, and the
// binding whose key it was.
func PressedWith(c *ui.Context, id string) (Binding, bool) {
	fs := frameOf(c)
	ask(fs, id)
	for _, b := range Bindings(id) {
		if !shadowed(fs, id, b) && pressedBinding(c, fs, b) {
			return b, true
		}
	}
	return Binding{}, false
}

// LaterPressed reports whether a key of the action but its first was
// pressed: the menu bar takes the first.
func LaterPressed(c *ui.Context, id string) bool {
	fs := frameOf(c)
	ask(fs, id)
	primary, hasPrimary := Primary(id)
	for _, b := range Bindings(id) {
		if hasPrimary && !b.Keys.Sequence() && b.Arg == 0 && b.Keys.First == primary {
			continue
		}
		if !shadowed(fs, id, b) && pressedBinding(c, fs, b) {
			return true
		}
	}
	return false
}

// ListPressed reports whether a key of the action was pressed in a list,
// as its Shortcut does for one; the action's keys of two, as Dispatch
// took them.
func ListPressed(c *ui.Context, l *ui.ListState, id string) bool {
	fs := frameOf(c)
	ask(fs, id)
	for _, b := range Bindings(id) {
		if b.Keys.Sequence() {
			if pressedBinding(c, fs, b) {
				return true
			}
			continue
		}
		// A list's key takes its press before Dispatch sees it: while a
		// first key waits, the list leaves the keys that can follow it.
		if follows(fs, b.Keys.First) {
			continue
		}
		if l.Shortcut(c, b.Keys.First.Mods, b.Keys.First.Key) {
			return true
		}
	}
	return false
}

// follows reports whether a key can follow the first of two waiting.
func follows(fs *frameState, ch Chord) bool {
	if !fs.waiting {
		return false
	}
	for _, k := range cur().sequences {
		if k.First == fs.pending && k.Then == ch {
			return true
		}
	}
	return false
}

// Fired reports whether the action's keys of two were pressed, as
// Dispatch took them, for a widget that reads one key by itself.
func Fired(c *ui.Context, id string) bool {
	fs := frameOf(c)
	for _, b := range Bindings(id) {
		if b.Keys.Sequence() && fs.fired[b.Keys] {
			delete(fs.fired, b.Keys)
			return true
		}
	}
	return false
}
