package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// addExistingProject asks for a folder to list as a project.
func (a *App) addExistingProject() {
	widgets.ChoosePath(a.Post, mygo.OpenDialogOptions{Title: "Add Existing Folder", Directory: true,
		Message: "A folder, such as a Git repository. Its " + project.File + " is created if it has none."}, func(path string) {
		if _, err := a.addProject(path); err != nil {
			a.ShowReport(widgets.ErrorReportOf("Could not add the project", err))
		}
	})
}

// newProjectForm asks for a new project's name and the folder to make it
// in.
type newProjectForm struct {
	open    bool
	name    string
	parent  string
	err     string
	then    func(*project.Project) // what asked for a project, to go on with it
	dismiss widgets.DismissGuard
}

func defaultProjectsFolder() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "dgopher-projects")
}

func (a *App) openNewProject(then func(*project.Project)) {
	a.newProject = &newProjectForm{open: true, parent: defaultProjectsFolder(), then: then}
}

// createProject makes the folder of a new project and lists it.
func (a *App) createProject(f *newProjectForm) {
	dir, err := newProjectFolder(f.parent, f.name)
	if err != nil {
		f.err = err.Error()
		return
	}
	p, err := a.addProject(dir)
	if err != nil {
		f.err = err.Error()
		return
	}
	f.open = false
	a.Toast("Created "+dir, "", nil)
	if f.then != nil {
		f.then(p)
	}
}

// newProjectFolder makes the folder of a project named name in parent,
// with its queries folder, and returns it; or says why it does not.
func newProjectFolder(parent, name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "" || name == "." || name == "..":
		return "", errors.New("A name is required.")
	case strings.ContainsAny(name, `/\:*?"<>|`):
		return "", errors.New(`A name may not hold / \ : * ? " < > or |.`)
	case strings.TrimSpace(parent) == "":
		return "", errors.New("Choose where to create it.")
	}
	dir := filepath.Join(db.ExpandPath(strings.TrimSpace(parent)), name)
	if _, err := os.Stat(dir); err == nil {
		return "", errors.New(dir + " exists already: use Add Existing Folder to list it.")
	}
	if err := os.MkdirAll(filepath.Join(dir, "queries"), 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func (a *App) newProjectView(c *ui.Context) {
	f := a.newProject
	pal := widgets.PaletteOf(c)
	dlg := widgets.Modal(c, &f.open, widgets.DialogMedium, func() {
		ui.Column(c).Gap(12).Children(func() {
			widgets.DialogTitle(c, "New Project")
			ui.Text(c, "A project is a folder to keep in Git: its "+project.File+" lists connections without passwords, and its queries are .sql files.").FontSize(widgets.TextSmall).TextColor(pal.Muted)
			var submit bool
			ui.Form(c, func() {
				ui.Field(c, "Name", func() {
					submit = ui.TextInput(c, &f.name).AutoFocus().Placeholder("billing").Submitted()
				})
				ui.Field(c, "Create in", func() {
					ui.Row(c).Gap(6).Children(func() {
						ui.TextInput(c, &f.parent).Grow(1).Font(widgets.MonoFont).FontSize(widgets.TextBody)
						if ui.Button(c, "Choose…").Clicked() {
							opts := mygo.OpenDialogOptions{Title: "Create the Project In", Directory: true, CreateDirectories: true}
							widgets.ChoosePath(a.Post, opts, func(path string) { f.parent = path })
						}
					})
				}).Description(filepath.Join(db.ExpandPath(strings.TrimSpace(f.parent)), strings.TrimSpace(f.name)))
			})
			if f.err != "" {
				ui.Text(c, f.err).FontSize(widgets.TextSmall).TextColor(c.Theme().Danger)
			}
			if widgets.DialogFooter(c, &f.open, "Create Project", submit) {
				a.createProject(f)
			}
		})
	})
	f.dismiss.Keep(c, dlg, &f.open, [2]string{f.name, f.parent}, false)
	if !f.open {
		a.newProject = nil
	}
}
