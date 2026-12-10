package app

import (
	"cmp"
	"errors"
	"path/filepath"
	"strings"

	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// renameForm asks for a query file's new name.
// renameForm asks a new name for something: a query file, a table, a
// column.
type renameForm struct {
	open  bool
	title string
	name  string
	err   string
	// action is the button's, "" for Rename: the form names what is new
	// too.
	action string
	// rename renames it to name, or says why not, which keeps the form
	// open.
	rename func(name string) error
}

func (a *App) askRename(p *project.Project, path string) {
	a.renaming = &renameForm{open: true, title: "Rename " + filepath.Base(path), name: filepath.Base(path),
		rename: func(name string) error { return a.renameQueryFile(p, path, name) }}
}

// renameQueryFile renames a query file and the editors open on it.
func (a *App) renameQueryFile(p *project.Project, path, name string) error {
	name = strings.TrimSpace(name)
	if !strings.EqualFold(filepath.Ext(name), ".sql") {
		name += ".sql"
	}
	if name == ".sql" || strings.ContainsAny(name, `/\:*?"<>|`) {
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

func (a *App) renameView(c *ui.Context) {
	f := a.renaming
	widgets.Modal(c, &f.open, widgets.DialogSmall, func() {
		ui.Column(c).Gap(10).Children(func() {
			widgets.DialogTitle(c, f.title)
			submit := ui.TextInput(c, &f.name).AutoFocus().Label("Name").Font(widgets.MonoFont).Submitted()
			if f.err != "" {
				ui.Text(c, f.err).FontSize(widgets.TextSmall).TextColor(c.Theme().Danger)
			}
			if widgets.DialogFooter(c, &f.open, cmp.Or(f.action, "Rename"), submit) {
				if err := f.rename(f.name); err != nil {
					f.err = err.Error()
				} else {
					f.open = false
				}
			}
		})
	})
	if !f.open {
		a.renaming = nil
	}
}
