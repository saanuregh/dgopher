package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// freeProjectFolder is the folder in parent, written with ~ for the home
// folder, of a first project: main, or the first of main-2, main-3… that
// does not exist.
func freeProjectFolder(parent string) string {
	if parent == "" {
		return ""
	}
	for n := 1; ; n++ {
		name := "main"
		if n > 1 {
			name = fmt.Sprintf("main-%d", n)
		}
		if _, err := os.Stat(filepath.Join(parent, name)); err != nil {
			return homeRelative(filepath.Join(parent, name))
		}
	}
}

// homeRelative writes a path under the home folder from ~, as ExpandPath
// reads it back.
func homeRelative(path string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if rel, err := filepath.Rel(home, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return filepath.Join("~", rel)
	}
	return path
}

// saveInDir is the folder Save in names, in full.
func (f *connForm) saveInDir() string {
	dir, _, _ := saveInTarget(f.saveIn)
	return dir
}

// saveInTarget is the folder a Save in path names, in full, and the
// folder it is made in and its name; all "" for none. A separator at its
// end names the same folder.
func saveInTarget(saveIn string) (dir, parent, name string) {
	in := strings.TrimSpace(saveIn)
	if in == "" {
		return "", "", ""
	}
	dir = filepath.Clean(db.ExpandPath(in))
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return dir, filepath.Dir(dir), filepath.Base(dir)
}

// makeSaveIn makes the project Save in names, as New Project does, and
// keeps the form's connection in it.
func (a *App) makeSaveIn(f *connForm) error {
	_, parent, name := saveInTarget(f.saveIn)
	dir, err := newProjectFolder(parent, name)
	if err != nil {
		return err
	}
	p, err := a.addProject(dir)
	if err != nil {
		return err
	}
	f.project, f.projectSel, f.saveIn = p, a.projectLabel(p), ""
	return nil
}

// adoptAddedProject has a form waiting on Save in keep its connection in
// the project added meanwhile, as by Add Existing Folder.
func (a *App) adoptAddedProject(f *connForm) {
	if f.project != nil || f.saveIn == "" {
		return
	}
	ps := a.usableProjects()
	if len(ps) == 0 {
		return
	}
	f.project = ps[0]
	if p := a.currentProject(); p != nil && p.Err == "" {
		f.project = p
	}
	f.projectSel, f.saveIn = a.projectLabel(f.project), ""
}

// saveInField is where a first connection's project goes: a folder made
// on Save, chosen elsewhere, or one that exists, added instead.
func (a *App) saveInField(c *ui.Context, f *connForm) {
	full := f.saveInDir()
	sheetField(c, "Save in", "The folder of a new project, made when you save: "+full, nil, func() {
		ui.Row(c).Gap(6).Children(func() {
			f.focusIf(fieldSaveIn, ui.TextInput(c, &f.saveIn).Font(widgets.MonoFont).FontSize(widgets.TextBody).Grow(1).Label("Save in").Tooltip(full))
			if ui.Button(c, "Choose…").Tooltip("Choose the folder to make the project in").Clicked() {
				name := filepath.Base(strings.TrimSpace(f.saveIn))
				opts := mygo.OpenDialogOptions{Title: "Create the Project In", Directory: true, CreateDirectories: true}
				widgets.ChoosePath(host.FileDialog(a), opts, func(path string) {
					if a.dialogSlots.connForm == f {
						f.saveIn = homeRelative(filepath.Join(path, name))
					}
				})
			}
			if ui.Button(c, "Add Existing Folder…").Tooltip("List a folder as the project instead, as a Git repository").Clicked() {
				a.addExistingProject()
			}
		})
	}).Error(f.fieldError(fieldSaveIn))
	fieldNote(c, "A new project folder, to keep in Git: connections without passwords, and your .sql files.", full, widgets.PaletteOf(c).Muted)
}
