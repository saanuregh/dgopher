package app

import (
	"cmp"
	"errors"
	"path/filepath"
	"strings"

	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renameForm asks for a query file's new name.
// renameForm asks a new name for something: a query file, a table, a
// column.
type renameForm struct {
	open  *ui.Signal[bool]
	title string
	name  *ui.Signal[string]
	err   *ui.Signal[string]
	// action is the button's, "" for Rename: the form names what is new
	// too.
	action string
	// rename renames it to name, or says why not, which keeps the form
	// open.
	rename func(name string) error
}

func (a *App) openRename(title, name, action string, rename func(string) error) {
	a.dialogSlots.renaming.Set(&renameForm{
		open:   ui.NewSignal(true),
		title:  title,
		name:   ui.NewSignal(name),
		err:    ui.NewSignal(""),
		action: action,
		rename: rename,
	})
}

func (a *App) askRename(p *project.Project, path string) {
	a.openRename("Rename "+filepath.Base(path), filepath.Base(path), "",
		func(name string) error { return a.renameQueryFile(p, path, name) })
}

// renameQueryFile renames a query file and the editors open on it.
func (a *App) renameQueryFile(p *project.Project, path, name string) error {
	name = strings.TrimSpace(name)
	if !strings.EqualFold(filepath.Ext(name), ".sql") {
		name += ".sql"
	}
	if _, err := project.CleanFileName(name); name == ".sql" || err != nil {
		return errors.New(`A name may not be empty, nor hold / \ : * ? " < > or |.`)
	}
	to := filepath.Join(filepath.Dir(path), name)
	if to == path {
		return nil
	}
	if taken(to, path) {
		return errors.New(name + " exists already.")
	}
	if err := a.movePath(p, path, to); err != nil {
		return err
	}
	a.ScanQueries(p, true)
	return nil
}

func (f *renameForm) view(a *App) *ui.Signal[bool] {
	submit := func() {
		if err := f.rename(f.name.Peek()); err != nil {
			f.err.Set(err.Error())
		} else {
			f.open.Set(false)
		}
	}
	widgets.Modal(f.open, widgets.DialogSmall, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle(f.title)
			ui.TextInput(f.name).OnSubmit(submit).AutoFocus().Label("Name").Style(s.Font(widgets.MonoFont))
			ui.DynamicOn(f.err.Get, func(msg string) {
				if msg != "" {
					widgets.FormError(msg)
				}
			})
			widgets.DialogFooter(f.open, cmp.Or(f.action, "Rename"), submit)
		})
	})
	return f.open
}

func (*renameForm) onClose(*App) {}
