// Package tablist keeps a group's tabs: their order, the pinned ones and
// the one in front. Only its methods change them, so that every change
// keeps the rules List states.
package tablist

import (
	"iter"
	"slices"

	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// List is a group's tabs. The pinned ones come first, in the order
// pinned, and a tab moves within its kind, pinned or not; the tab in
// front stays in front as others move, and a pin goes with its tab.
// Reads are reactive through MyGo signals; a zero List initializes its
// signals lazily on first use.
type List struct {
	tabs      *ui.Signal[[]widgets.Tab]
	active    *ui.Signal[widgets.Tab]
	activeIdx *ui.Signal[int]
	pinned    map[widgets.Tab]bool
	pinVer    *ui.Signal[uint64]
}

// New returns an empty List with initialized reactive signals.
func New() *List {
	l := &List{}
	l.init()
	return l
}

func (l *List) init() {
	if l.tabs == nil {
		l.tabs = ui.NewSignalFunc[[]widgets.Tab](nil, slices.Equal)
		l.active = ui.NewSignal[widgets.Tab](nil)
		l.activeIdx = ui.NewSignal(0)
		l.pinVer = ui.NewSignal[uint64](0)
	}
}

func (l *List) setActive(tabs []widgets.Tab, i int) {
	idx := max(0, min(i, len(tabs)-1))
	var front widgets.Tab
	if idx >= 0 && idx < len(tabs) {
		front = tabs[idx]
	}
	l.activeIdx.Set(idx)
	l.active.Set(front)
}

func (l *List) bumpPin() {
	l.pinVer.Set(l.pinVer.Peek() + 1)
}

func (l *List) peekPinnedCount(tabs []widgets.Tab) int {
	n := 0
	for _, t := range tabs {
		if l.pinned[t] {
			n++
		}
	}
	return n
}

func (l *List) Len() int {
	l.init()
	return len(l.tabs.Get())
}

func (l *List) At(i int) widgets.Tab {
	l.init()
	return l.tabs.Get()[i]
}

// Index is a tab's place, -1 for one not in the list.
func (l *List) Index(t widgets.Tab) int {
	l.init()
	return slices.Index(l.tabs.Get(), t)
}

func (l *List) Contains(t widgets.Tab) bool {
	l.init()
	return slices.Contains(l.tabs.Get(), t)
}

// All yields the tabs with their places as they were when it was called:
// a change while it runs moves nothing it yields.
func (l *List) All() iter.Seq2[int, widgets.Tab] {
	l.init()
	return slices.All(slices.Clone(l.tabs.Get()))
}

// Tabs returns the tabs, a copy.
func (l *List) Tabs() []widgets.Tab {
	l.init()
	return slices.Clone(l.tabs.Get())
}

// Active is the tab in front, nil for none.
func (l *List) Active() widgets.Tab {
	l.init()
	return l.active.Get()
}

// ActiveIndex is the place of the tab in front.
func (l *List) ActiveIndex() int {
	l.init()
	return l.activeIdx.Get()
}

// Select brings a tab in front, and reports whether the list holds it.
func (l *List) Select(t widgets.Tab) bool {
	l.init()
	tabs := l.tabs.Peek()
	i := slices.Index(tabs, t)
	if i >= 0 {
		l.setActive(tabs, i)
	}
	return i >= 0
}

// SelectAt brings the tab at i in front, i held within the list.
func (l *List) SelectAt(i int) {
	l.init()
	l.setActive(l.tabs.Peek(), i)
}

// Next brings the next tab in front, the first after the last.
func (l *List) Next() {
	l.init()
	tabs := l.tabs.Peek()
	if len(tabs) > 0 {
		l.setActive(tabs, (l.activeIdx.Peek()+1)%len(tabs))
	}
}

// Previous brings the tab before in front, the last before the first.
func (l *List) Previous() {
	l.init()
	tabs := l.tabs.Peek()
	if len(tabs) > 0 {
		l.setActive(tabs, (l.activeIdx.Peek()+len(tabs)-1)%len(tabs))
	}
}

// Add puts a tab last, in front.
func (l *List) Add(t widgets.Tab) {
	l.init()
	cur := l.tabs.Peek()
	next := make([]widgets.Tab, len(cur)+1)
	copy(next, cur)
	next[len(cur)] = t
	l.tabs.Set(next)
	l.setActive(next, len(next)-1)
}

// Append puts a tab last, behind the one in front: in front only of a list
// that was empty.
func (l *List) Append(t widgets.Tab) {
	l.init()
	cur := l.tabs.Peek()
	next := make([]widgets.Tab, len(cur)+1)
	copy(next, cur)
	next[len(cur)] = t
	l.tabs.Set(next)
	l.setActive(next, l.activeIdx.Peek())
}

// Insert puts a tab at i, pinned or not, in front; i is held within its
// group.
func (l *List) Insert(t widgets.Tab, i int, pinned bool) {
	l.init()
	cur := l.tabs.Peek()
	n := l.peekPinnedCount(cur)
	lo, hi := n, len(cur)
	if pinned {
		lo, hi = 0, n
		l.pin(t)
	}
	i = max(lo, min(i, hi))
	next := slices.Insert(slices.Clone(cur), i, t)
	l.tabs.Set(next)
	l.setActive(next, i)
	if pinned {
		l.bumpPin()
	}
}

// Remove takes a tab out, and reports the place it had. The tab after it
// comes in front when it was, else the one before when it was last.
func (l *List) Remove(t widgets.Tab) (int, bool) {
	l.init()
	cur := l.tabs.Peek()
	i := slices.Index(cur, t)
	if i < 0 {
		return 0, false
	}
	next := slices.Delete(slices.Clone(cur), i, i+1)
	wasPinned := l.pinned[t]
	delete(l.pinned, t)
	idx := l.activeIdx.Peek()
	if idx >= len(next) || idx > i {
		idx--
	}
	l.setActive(next, idx)
	l.tabs.Set(next)
	if wasPinned {
		l.bumpPin()
	}
	return i, true
}

// Replace puts next in the place of old, pinned and in front as old was,
// and reports whether the list held old.
func (l *List) Replace(old, next widgets.Tab) bool {
	l.init()
	cur := l.tabs.Peek()
	i := slices.Index(cur, old)
	if i < 0 {
		return false
	}
	updated := slices.Clone(cur)
	updated[i] = next
	wasPinned := l.pinned[old]
	if wasPinned {
		delete(l.pinned, old)
		l.pin(next)
	}
	l.tabs.Set(updated)
	if l.activeIdx.Peek() == i {
		l.active.Set(next)
	}
	if wasPinned {
		l.bumpPin()
	}
	return true
}

// TakeAll empties the list, and returns its tabs in order.
func (l *List) TakeAll() []widgets.Tab {
	l.init()
	tabs := l.tabs.Peek()
	hadPins := len(l.pinned) > 0
	clear(l.pinned)
	l.setActive(nil, 0)
	l.tabs.Set(nil)
	if hadPins {
		l.bumpPin()
	}
	return tabs
}

// Pinned reports whether a tab is pinned.
func (l *List) Pinned(t widgets.Tab) bool {
	l.init()
	l.pinVer.Get()
	return l.pinned[t]
}

// PinnedCount is how many tabs are pinned: the first ones.
func (l *List) PinnedCount() int {
	l.init()
	l.pinVer.Get()
	return l.peekPinnedCount(l.tabs.Get())
}

// Move puts a tab at i, held within its group, pinned or not.
func (l *List) Move(t widgets.Tab, i int) {
	l.init()
	cur := l.tabs.Peek()
	at := slices.Index(cur, t)
	if at < 0 {
		return
	}
	front := l.active.Peek()
	n := l.peekPinnedCount(cur)
	lo, hi := n, len(cur)-1
	if l.pinned[t] {
		lo, hi = 0, n-1
	}
	next := slices.Insert(slices.Delete(slices.Clone(cur), at, at+1), max(lo, min(i, hi)), t)
	l.tabs.Set(next)
	l.activeIdx.Set(max(0, slices.Index(next, front)))
}

// SetPinned pins a tab, after the others pinned, or unpins it, first of
// the rest.
func (l *List) SetPinned(t widgets.Tab, on bool) {
	l.init()
	cur := l.tabs.Peek()
	if l.pinned[t] == on || !slices.Contains(cur, t) {
		return
	}
	n := l.peekPinnedCount(cur)
	if on {
		l.pin(t)
		l.Move(t, n)
		l.bumpPin()
		return
	}
	delete(l.pinned, t)
	l.Move(t, n-1)
	l.bumpPin()
}

func (l *List) pin(t widgets.Tab) {
	if l.pinned == nil {
		l.pinned = map[widgets.Tab]bool{}
	}
	l.pinned[t] = true
}
