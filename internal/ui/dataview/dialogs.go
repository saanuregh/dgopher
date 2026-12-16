package dataview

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
func mountSlot[T any](slot *dialogSlot[T], openOf func(*T) *ui.Signal[bool], view func(*T), onClose func(*T)) {
	ui.DynamicOn(slot.get, func(v *T) {
		if v == nil {
			return
		}
		view(v)
		open := openOf(v)
		ui.Watch(open.Get, func(on, _ bool) {
			if !on && !open.Peek() && slot.peek() == v {
				if onClose != nil {
					onClose(v)
				}
				slot.set(nil)
			}
		})
	})
}

// DialogsView mounts the data view's open dialogs, but for the export
// dialog, which the app mounts under its own.
func DialogsView(a Host) {
	d := a.Dialogs()
	mountSlot(&d.clip, func(f *clipForm) *ui.Signal[bool] { return f.open }, func(f *clipForm) { clipView(a, f) }, nil)
	mountSlot(&d.sqlShown, func(s *sqlDialog) *ui.Signal[bool] { return s.open }, func(s *sqlDialog) { sqlDialogView(a, s) }, nil)
	mountSlot(&d.valueEdit, func(e *valueEditor) *ui.Signal[bool] { return e.open }, func(e *valueEditor) { valueEditorView(a, e) }, nil)
	mountSlot(&d.goTo, func(f *goToForm) *ui.Signal[bool] { return f.open }, func(f *goToForm) { goToView(a, f) }, nil)
	mountSlot(&d.filterPrompt, func(f *filterPrompt) *ui.Signal[bool] { return f.open }, func(f *filterPrompt) { filterPromptView(a, f) }, nil)
	mountSlot(&d.distinct, func(f *distinctForm) *ui.Signal[bool] { return f.open }, func(f *distinctForm) { distinctView(a, f) }, nil)
	mountSlot(&d.keyForm, func(f *keyForm) *ui.Signal[bool] { return f.open }, func(f *keyForm) { keyFormView(a, f) }, nil)
	mountSlot(&d.refPicker, func(p *refPicker) *ui.Signal[bool] { return p.open }, func(p *refPicker) { refPickerView(a, p) }, nil)
}

// ExportOpen reports whether the export dialog is open.
func ExportOpen(a Host) bool { return a.Dialogs().export.get() != nil }

// Dialogs are the data view's dialogs, one of each at a time.
type Dialogs struct {
	export       dialogSlot[exportState]
	clip         dialogSlot[clipForm]
	sqlShown     dialogSlot[sqlDialog]
	valueEdit    dialogSlot[valueEditor]
	goTo         dialogSlot[goToForm]
	filterPrompt dialogSlot[filterPrompt]
	distinct     dialogSlot[distinctForm]
	keyForm      dialogSlot[keyForm]
	refPicker    dialogSlot[refPicker]
	// pinned are the rows kept to compare another result with.
	pinned *rowSnapshot
}
