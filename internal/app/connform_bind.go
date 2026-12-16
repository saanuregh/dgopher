package app

import "github.com/egoist/mygo/ui"

// fieldBinder links plain Go fields to reactive UI signals: edits in a
// control write back to the field and run onSet, while sync pushes
// programmatic changes back into every mounted control's signal.
type fieldBinder struct {
	next  int
	syncs map[int]func()
	onSet func()
}

func (b *fieldBinder) sync() {
	for _, fn := range b.syncs {
		fn()
	}
}

func (b *fieldBinder) addSync(fn func()) {
	if b == nil {
		return
	}
	if b.syncs == nil {
		b.syncs = map[int]func(){}
	}
	id := b.next
	b.next++
	b.syncs[id] = fn
	ui.OnCleanup(func() { delete(b.syncs, id) })
}

func bindEdit[T comparable](b *fieldBinder, ptr *T, onChange func(before, now T)) *ui.Signal[T] {
	sig := ui.NewSignal(*ptr)
	ui.Watch(sig.Get, func(v, _ T) {
		before := *ptr
		if before == v {
			return
		}
		*ptr = v
		if onChange != nil {
			onChange(before, v)
		}
		if b != nil && b.onSet != nil {
			b.onSet()
		}
	})
	b.addSync(func() {
		if v := *ptr; sig.Peek() != v {
			sig.Set(v)
		}
	})
	return sig
}

func bindValue[T comparable](b *fieldBinder, ptr *T, onChange func()) *ui.Signal[T] {
	var edit func(T, T)
	if onChange != nil {
		edit = func(T, T) { onChange() }
	}
	return bindEdit(b, ptr, edit)
}

// bindStringEdit is bindValue for a string whose onChange needs the value
// before the edit as well as the new value, as URL paste detection does.
func bindStringEdit(b *fieldBinder, ptr *string, onChange func(before, now string)) *ui.Signal[string] {
	return bindEdit(b, ptr, onChange)
}

func (f *connForm) verSig() *ui.Signal[uint64] {
	if f.ver == nil {
		f.ver = ui.NewSignal[uint64](0)
	}
	return f.ver
}

func (f *connForm) focusVerSig() *ui.Signal[uint64] {
	if f.focusVer == nil {
		f.focusVer = ui.NewSignal[uint64](0)
	}
	return f.focusVer
}

func (f *connForm) bump() {
	if f.ver != nil {
		f.ver.Set(f.ver.Peek() + 1)
	}
}

func (f *connForm) bumpFocus() {
	if f.focusVer != nil {
		f.focusVer.Set(f.focusVer.Peek() + 1)
	}
}

func (f *connForm) sync() {
	f.bind.sync()
	f.onFieldChange()
}

func (f *connForm) onFieldChange() {
	f.followInputs()
	f.updateErrShown()
	f.bump()
}

func (f *connForm) markFieldError(field formField) {
	if field == fieldNone {
		return
	}
	if f.shownFields == nil {
		f.shownFields = map[formField]int{}
	}
	f.shownFields[field]++
	f.updateErrShown()
	ui.OnCleanup(func() {
		if f.shownFields[field] <= 1 {
			delete(f.shownFields, field)
		} else {
			f.shownFields[field]--
		}
		f.updateErrShown()
	})
}

func (f *connForm) updateErrShown() {
	f.errShown = f.err != "" && f.errField != fieldNone && f.shownFields[f.errField] > 0
}

func (f *connForm) fieldErrorFn(field formField) func() string {
	f.markFieldError(field)
	return func() string {
		_ = f.verSig().Get()
		return f.fieldError(field)
	}
}

func (f *connForm) showErrorFn(field formField, live func() string) func() string {
	f.markFieldError(field)
	return func() string {
		_ = f.verSig().Get()
		msg := ""
		if live != nil {
			msg = live()
		}
		return f.showError(field, msg)
	}
}
