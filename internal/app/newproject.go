package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// addExistingProject asks for a folder to list as a project.
func (a *App) addExistingProject() {
	widgets.ChoosePath(host.FileDialog(a), mygo.OpenDialogOptions{Title: "Add Existing Folder", Directory: true,
		Message: "A folder, such as a Git repository. Its " + project.File + " is created if it has none."}, func(path string) {
		if _, err := a.addProject(path); err != nil {
			a.ShowReport(widgets.ErrorReportOf("Could not add the project", err))
		}
	})
}

// newProjectForm asks for a new project's name and the folder to make it
// in.
type newProjectForm struct {
	open    *ui.Signal[bool]
	name    *ui.Signal[string]
	parent  *ui.Signal[string]
	err     *ui.Signal[string]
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
	a.dialogSlots.newProject.Set(&newProjectForm{
		open:   ui.NewSignal(true),
		name:   ui.NewSignal(""),
		parent: ui.NewSignal(defaultProjectsFolder()),
		err:    ui.NewSignal(""),
		then:   then,
	})
}

// createProject makes the folder of a new project and lists it.
func (a *App) createProject(f *newProjectForm) {
	dir, err := newProjectFolder(f.parent.Peek(), f.name.Peek())
	if err != nil {
		f.err.Set(err.Error())
		return
	}
	p, err := a.addProject(dir)
	if err != nil {
		f.err.Set(err.Error())
		return
	}
	f.dismiss.AllowClose()
	f.open.Set(false)
	a.Toast("Created "+dir, "", nil)
	if f.then != nil {
		f.then(p)
	}
}

// newProjectFolder makes the folder of a project named name in parent,
// with its queries folder, and returns it; or says why it does not.
func newProjectFolder(parent, name string) (string, error) {
	name, err := project.CleanFileName(name)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(parent) == "" {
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

func (f *newProjectForm) view(a *App) *ui.Signal[bool] {
	submit := func() { a.createProject(f) }
	widgets.Modal(f.open, widgets.DialogMedium, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("New Project")
			ui.Text("A project is a folder to keep in Git: its "+project.File+" lists connections without passwords, and its queries are .sql files.").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
			ui.Form(func() {
				ui.Field("Name", func() {
					ui.TextInput(f.name).Placeholder("billing").OnSubmit(submit).AutoFocus()
				})
				ui.Field("Create in", func() {
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
						ui.TextInput(f.parent).OnSubmit(submit).Style(s.Grow(1), s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody))
						ui.Button("Choose…").OnClick(func() {
							opts := mygo.OpenDialogOptions{Title: "Create the Project In", Directory: true, CreateDirectories: true}
							widgets.ChoosePath(host.FileDialog(a), opts, func(path string) { f.parent.Set(path) })
						})
					})
				}).Description(func() string {
					return filepath.Join(db.ExpandPath(strings.TrimSpace(f.parent.Get())), strings.TrimSpace(f.name.Get()))
				})
			})
			ui.DynamicOn(f.err.Get, func(msg string) {
				if msg != "" {
					widgets.FormError(msg)
				}
			})
			widgets.DialogFooter(f.open, "Create Project", submit)
		})
	})
	f.dismiss.Keep(f.open, func() any { return [2]string{f.name.Peek(), f.parent.Peek()} }, nil)
	return f.open
}

func (*newProjectForm) onClose(*App) {}
