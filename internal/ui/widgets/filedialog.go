package widgets

import (
	"os"

	"github.com/egoist/mygo"
)

// FileDialog runs the system's file dialogs off the UI goroutine, which
// they would block.
type FileDialog struct {
	// Post runs a function on the UI goroutine.
	Post func(func())
	// Panicked reports a panic of the dialog's goroutine, recovered there,
	// so that it does not end the app. It is called on that goroutine.
	Panicked func(p any)
	// Failed tells, on the UI goroutine, that the dialog did not open.
	Failed func(err error)
}

// Seams for tests: the system's dialogs, and how their goroutine starts.
var (
	openDialog   = mygo.Dialog.Open
	saveDialog   = mygo.Dialog.Save
	inBackground = func(fn func()) { go fn() }
)

func (d FileDialog) run(fn func()) {
	inBackground(func() {
		defer func() {
			if p := recover(); p != nil {
				d.Panicked(p)
			}
		}()
		fn()
	})
}

// Open asks for one path with the open dialog, and calls then with it in
// the dialog's goroutine, off the UI goroutine, when one is chosen.
func (d FileDialog) Open(opts mygo.OpenDialogOptions, then func(path string)) {
	d.run(func() {
		paths, err := openDialog(opts)
		if err != nil {
			d.Post(func() { d.Failed(err) })
			return
		}
		if len(paths) > 0 {
			then(paths[0])
		}
	})
}

// Save asks for a path with the save dialog, and calls then with it in
// the dialog's goroutine, off the UI goroutine, when one is chosen.
func (d FileDialog) Save(opts mygo.SaveDialogOptions, then func(path string)) {
	d.run(func() {
		path, err := saveDialog(opts)
		if err != nil {
			d.Post(func() { d.Failed(err) })
			return
		}
		if path != "" {
			then(path)
		}
	})
}

// SaveFile asks for a path with the save dialog, writes data there with
// mode, off the UI goroutine, and posts done with the path and the
// write's error.
func (d FileDialog) SaveFile(opts mygo.SaveDialogOptions, mode os.FileMode, data []byte, done func(path string, err error)) {
	d.Save(opts, func(path string) {
		err := os.WriteFile(path, data, mode)
		d.Post(func() { done(path, err) })
	})
}

// ChoosePath asks for one path with the open dialog, and posts then with
// it when one is chosen.
func ChoosePath(d FileDialog, opts mygo.OpenDialogOptions, then func(path string)) {
	d.Open(opts, func(path string) { d.Post(func() { then(path) }) })
}

// ChooseSavePath asks for a path with the save dialog, and posts then
// with it when one is chosen.
func ChooseSavePath(d FileDialog, opts mygo.SaveDialogOptions, then func(path string)) {
	d.Save(opts, func(path string) { d.Post(func() { then(path) }) })
}
