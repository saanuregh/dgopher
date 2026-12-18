package app

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/project"
	"dgopher/internal/ui/dashboard"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ConnByID finds a connection by its ID in the app.
func (a *App) ConnByID(id string) *connection.Conn { return a.connByID(id) }

// openDashboard opens a dashboard's file in a tab, or brings its tab
// forward, read again.
func (a *App) openDashboard(p *project.Project, path string) {
	if t, ok := a.findTab(func(t widgets.Tab) bool { d, ok := t.(*dashboard.Tab); return ok && d.Path == path }); ok {
		t.(*dashboard.Tab).Reload()
		return
	}
	d, err := dashboard.Open(a, p, path)
	if err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not open the dashboard", err))
		return
	}
	a.filesChanged(p, dashboardsSection)
	a.AddTab(d)
}

// dashboardNames are a project's dashboards, by their names, with their
// paths.
func (a *App) dashboardNames(p *project.Project) (names, paths []string) {
	return a.fileNamesAndPaths(p, dashboardsSection)
}

// newDashboardChoice is the choice of a dashboard not made yet.
const newDashboardChoice = "A new dashboard…"

// addToDashboard adds an editor's statement to a dashboard of its
// connection's project, as a panel.
type addToDashboard struct {
	open     *ui.Signal[bool]
	conn     *connection.Conn
	database string
	sql      string
	target   *ui.Signal[string] // a dashboard's name, or newDashboardChoice
	choices  []string           // the project's dashboards, then newDashboardChoice
	paths    []string           // the dashboards' files, by choice
	newName  *ui.Signal[string]
	title    *ui.Signal[string]
	viewIdx  *ui.Signal[int] // an index of dashboard.Views
	err      *ui.Signal[string]
	dismiss  widgets.DismissGuard
}

func (a *App) openAddToDashboard(q *query.Tab) {
	sql, err := q.StatementToRun()
	if err != nil {
		a.ShowReport(widgets.ErrorReportOf("Nothing to add", err))
		return
	}
	first := strings.TrimSpace(strings.SplitN(strings.TrimSpace(sql), "\n", 2)[0])
	x := &addToDashboard{
		open:     ui.NewSignal(true),
		conn:     q.Conn,
		database: q.Database,
		sql:      sql,
		newName:  ui.NewSignal(""),
		title:    ui.NewSignal(widgets.OneLine(first, 40)),
		viewIdx:  ui.NewSignal(0),
		err:      ui.NewSignal(""),
	}
	// A dashboard in a folder says which, after its name.
	p := q.Conn.Project
	names, paths := a.dashboardNames(p)
	for i, name := range names {
		if folder := dashboardsSection.parent(p, paths[i]); folder != "" {
			name += " · " + folder
		}
		x.choices = append(x.choices, name)
	}
	x.choices, x.paths = append(x.choices, newDashboardChoice), paths
	x.target = ui.NewSignal(x.choices[0])
	a.dialogSlots.addingPanel.Set(x)
}

// addPanel adds the panel, making the dashboard when it is new, and opens
// it.
func (a *App) addPanel(x *addToDashboard) {
	x.err.Set("")
	p := x.conn.Project
	names, _ := a.dashboardNames(p)
	if err := dashboard.CheckRead(x.conn, x.sql); err != nil {
		x.err.Set("This statement cannot be a panel: " + err.Error() + ".")
		return
	}
	var path string
	var d *dashboard.Dashboard
	var was []byte
	if i := slices.Index(x.choices, x.target.Peek()); i >= 0 && i < len(x.paths) {
		path = x.paths[i]
		var err error
		if d, was, err = dashboard.LoadFile(path); err != nil {
			x.err.Set(err.Error())
			return
		}
	} else {
		name := strings.TrimSpace(x.newName.Peek())
		if name == "" {
			x.err.Set("Name the new dashboard.")
			return
		}
		path = dashboard.File(p, "", name)
		if _, err := os.Stat(path); err == nil || slices.Contains(names, name) {
			x.err.Set("A dashboard of that name exists: choose it, or another name.")
			return
		}
		d = &dashboard.Dashboard{Name: name}
	}
	title := cmp.Or(strings.TrimSpace(x.title.Peek()), "Panel")
	d.Panels = append(d.Panels, dashboard.Panel{Title: title, Connection: strings.TrimPrefix(x.conn.Config.ID, p.Prefix),
		Database: x.database, SQL: x.sql, View: dashboard.Views[x.viewIdx.Peek()], Width: 2})
	if _, err := d.Save(path, was); err != nil {
		x.err.Set("Could not save the dashboard: " + err.Error())
		return
	}
	a.filesChanged(p, dashboardsSection)
	x.dismiss.AllowClose()
	x.open.Set(false)
	a.openDashboard(p, path)
}

func (x *addToDashboard) view(a *App) *ui.Signal[bool] {
	widgets.Modal(x.open, widgets.DialogMedium, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Add to Dashboard")
			ui.Form(func() {
				ui.Field("Dashboard", func() {
					ui.Select(x.target, x.choices).Label("Dashboard")
				})
				ui.Show(func() bool { return x.target.Get() == newDashboardChoice }, func() {
					ui.Field("Name", func() {
						ui.TextInput(x.newName).Placeholder("Sales").AutoFocus().Label("New dashboard's name")
					}).Description("Kept in the project's " + dashboard.Folder + " folder, for its team.")
				})
				ui.Field("Panel", func() {
					ui.TextInput(x.title).Label("Panel title")
				})
				ui.Field("Shown as", func() {
					ui.Segmented(x.viewIdx, "Chart", "Table", "Value").Label("Shown as")
				}).Description("A panel runs reads only, and on PostgreSQL and MySQL in a read-only transaction.")
			})
			ui.Text(widgets.OneLine(x.sql, 200)).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
			ui.Show(func() bool { return x.err.Get() != "" }, func() {
				widgets.FormError(x.err)
			})
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Spacer()
				ui.Button("Cancel").OnClick(func() {
					x.dismiss.AllowClose()
					x.open.Set(false)
				})
				widgets.OnConfirm(ui.PrimaryButton("Add"), func() {
					a.addPanel(x)
				})
			})
		})
	})
	x.dismiss.Keep(x.open, func() any {
		return struct {
			target, newName, title string
			view                   int
		}{x.target.Peek(), x.newName.Peek(), x.title.Peek(), x.viewIdx.Peek()}
	}, nil)
	return x.open
}

func (*addToDashboard) onClose(*App) {}

// newDashboard asks a dashboard's name, makes it empty in a folder of the
// project's dashboards, "" for their top, and opens it. Names are unique
// across the folders, as Add to Dashboard picks one by its name.
func (a *App) newDashboard(p *project.Project, folder string) {
	a.openRename("New Dashboard", "", "Create", func(name string) error {
		name = strings.TrimSpace(name)
		if name == "" {
			return errors.New("Name the dashboard.")
		}
		path := dashboard.File(p, folder, name)
		names, _ := a.dashboardNames(p)
		if _, err := os.Stat(path); err == nil || slices.Contains(names, name) {
			return errors.New("A dashboard of that name exists.")
		}
		if _, err := (&dashboard.Dashboard{Name: name, Panels: []dashboard.Panel{}}).Save(path, nil); err != nil {
			return err
		}
		a.filesChanged(p, dashboardsSection)
		a.openDashboard(p, path)
		return nil
	})
}

// dashboardPaths are the files of a project's open dashboards, as the
// workspace keeps them.
func (a *App) dashboardPaths(p *project.Project) []string {
	var out []string
	for _, t := range a.everyTab() {
		if d, ok := t.(*dashboard.Tab); ok && d.Project == p {
			out = append(out, filepath.ToSlash(p.StoredPath(d.Path)))
		}
	}
	return out
}
