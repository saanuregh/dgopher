package query

import "github.com/egoist/mygo/ui"

// dialogSlot holds an optional open dialog pointer backed by a lazy signal so
// Dialogs works from its zero value before a window mounts.
type dialogSlot[T any] struct {
	cur *T
	sig *ui.Signal[*T]
}

func (s *dialogSlot[T]) ensure() *ui.Signal[*T] {
	if s.sig == nil {
		s.sig = ui.NewSignal(s.cur)
	}
	return s.sig
}

func (s *dialogSlot[T]) get() *T {
	return s.ensure().Get()
}

func (s *dialogSlot[T]) peek() *T {
	if s.sig != nil {
		return s.sig.Peek()
	}
	return s.cur
}

func (s *dialogSlot[T]) set(v *T) {
	s.cur = v
	if s.sig != nil {
		s.sig.Set(v)
	}
}

// mountSlot mounts a dialog slot reactively and clears it once its open signal
// settles false (after any DismissGuard registered inside view has run).
func mountSlot[T any](slot *dialogSlot[T], openOf func(*T) *ui.Signal[bool], view func(*T)) {
	ui.DynamicOn(slot.get, func(v *T) {
		if v == nil {
			return
		}
		view(v)
		open := openOf(v)
		ui.Watch(open.Get, func(on, _ bool) {
			if !on && !open.Peek() && slot.peek() == v {
				slot.set(nil)
			}
		})
	})
}

// Dialogs are the query tab's dialogs, one of each at a time.
type Dialogs struct {
	params  dialogSlot[paramForm]
	outline dialogSlot[outlineDialog]
	usages  dialogSlot[usagesDialog]
	rename  dialogSlot[renameForm]
}
