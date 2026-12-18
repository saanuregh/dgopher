package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/modelview"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// openModel opens a data model's file in a tab, or brings its tab
// forward, read again.
func (a *App) openModel(p *project.Project, path string) {
	if t, ok := a.findTab(func(t widgets.Tab) bool { m, ok := t.(*modelview.Tab); return ok && m.Path == path }); ok {
		t.(*modelview.Tab).Reload()
		return
	}
	m, err := modelview.Open(a, p, path)
	if err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not open the data model", err))
		return
	}
	a.filesChanged(p, modelsSection)
	a.AddTab(m)
}

// modelNames are a project's data models, by their names, with their
// paths.
func (a *App) modelNames(p *project.Project) (names, paths []string) {
	return a.fileNamesAndPaths(p, modelsSection)
}

// newModelForm asks the name and engine of a data model to design from
// nothing.
type newModelForm struct {
	open    *ui.Signal[bool]
	project *project.Project
	folder  string // of the project's models, "" for their top
	name    *ui.Signal[string]
	engine  *ui.Signal[string] // its label
	err     *ui.Signal[string]
	dismiss widgets.DismissGuard
}

// askNewModel asks the name and engine of a data model to make in a
// folder of the project's models, "" for their top.
func (a *App) askNewModel(p *project.Project, folder string) {
	a.dialogSlots.newModel.Set(&newModelForm{
		open:    ui.NewSignal(true),
		project: p,
		folder:  folder,
		name:    ui.NewSignal(""),
		engine:  ui.NewSignal(db.Postgres.Label()),
		err:     ui.NewSignal(""),
	})
}

func (f *newModelForm) view(a *App) *ui.Signal[bool] {
	var labels []string
	var engines []db.Engine
	for _, e := range db.Engines() {
		if datamodel.Engine(e) {
			labels, engines = append(labels, e.Label()), append(engines, e)
		}
	}
	widgets.Modal(f.open, widgets.DialogSmall, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("New Data Model")
			ui.Form(func() {
				ui.Field("Name", func() {
					ui.TextInput(f.name).AutoFocus().Label("Model name")
				})
				ui.Field("Engine", func() {
					ui.Select(f.engine, labels).Label("Engine")
				}).Description("Its tables are typed as this engine types them; its DDL can be written for any.")
			})
			ui.Show(func() bool { return f.err.Get() != "" }, func() {
				widgets.FormError(f.err)
			})
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Spacer()
				ui.Button("Cancel").OnClick(func() {
					f.dismiss.AllowClose()
					f.open.Set(false)
				})
				widgets.OnConfirm(ui.PrimaryButton("Create"), func() {
					name := strings.TrimSpace(f.name.Peek())
					path := datamodel.File(f.project, f.folder, name)
					names, _ := a.modelNames(f.project)
					m := &datamodel.Model{Name: name, Engine: engines[max(slices.Index(labels, f.engine.Peek()), 0)], Tables: []db.TableDesign{}}
					switch _, statErr := os.Stat(path); {
					case name == "":
						f.err.Set("Name the model.")
					case statErr == nil || slices.Contains(names, name):
						f.err.Set("A model of that name exists.")
					default:
						if _, err := m.Save(path, nil); err != nil {
							f.err.Set(err.Error())
						} else {
							a.filesChanged(f.project, modelsSection)
							f.dismiss.AllowClose()
							f.open.Set(false)
							a.openModel(f.project, path)
						}
					}
				})
			})
		})
	})
	f.dismiss.Keep(f.open, func() any { return [2]string{f.name.Peek(), f.engine.Peek()} }, nil)
	return f.open
}

func (*newModelForm) onClose(*App) {}

// modelPaths are the files of a project's open data models, as the
// workspace keeps them.
func (a *App) modelPaths(p *project.Project) []string {
	var out []string
	for _, t := range a.everyTab() {
		if m, ok := t.(*modelview.Tab); ok && m.Project == p {
			out = append(out, filepath.ToSlash(p.StoredPath(m.Path)))
		}
	}
	return out
}

// saveModelForm asks a name for a data model of a schema's tables, and
// builds it.
type saveModelForm struct {
	open     *ui.Signal[bool]
	conn     *connection.Conn
	database string
	schema   string
	name     *ui.Signal[string]
	building *ui.Signal[bool]
	read     *ui.Signal[int] // the tables read so far
	err      *ui.Signal[string]
	cancel   context.CancelFunc
	dismiss  widgets.DismissGuard
}

func (a *App) openSaveModel(cn *connection.Conn, database, schema string) {
	a.dialogSlots.savingModel.Set(&saveModelForm{
		open:     ui.NewSignal(true),
		conn:     cn,
		database: database,
		schema:   schema,
		name:     ui.NewSignal(schema),
		building: ui.NewSignal(false),
		read:     ui.NewSignal(0),
		err:      ui.NewSignal(""),
	})
}

// buildModel reads the schema's tables, and saves them as a new model of
// the connection's project, which it opens.
func (a *App) buildModel(f *saveModelForm) {
	f.err.Set("")
	p := f.conn.Project
	name := strings.TrimSpace(f.name.Peek())
	if name == "" {
		f.err.Set("Name the model.")
		return
	}
	path := datamodel.File(p, "", name)
	names, _ := a.modelNames(p)
	if _, err := os.Stat(path); err == nil || slices.Contains(names, name) {
		f.err.Set("A model of that name exists: choose another name, or open it and update it from the database.")
		return
	}
	cn, schema := f.conn, f.schema
	pool := cn.PoolFor(f.database)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	f.cancel = cancel
	f.read.Set(0)
	f.building.Set(true)
	f.dismiss.Used()
	host.BackgroundResetOnPanic(a, func() {
		f.building.Set(false)
		f.cancel = nil
	}, func() func() {
		defer cancel()
		var tables []db.TableDesign
		var notes []string
		d, err := pool(ctx)
		if err == nil {
			tables, notes, err = datamodel.Build(ctx, d, schema, nil, func(n int) { a.Post(func() { f.read.Set(n) }) })
		}
		return func() {
			f.building.Set(false)
			f.cancel = nil
			if a.dialogSlots.savingModel.Peek() != f || !f.open.Peek() {
				return // cancelled
			}
			if err != nil {
				f.err.Set("Could not read " + schema + ": " + err.Error())
				return
			}
			m := &datamodel.Model{Name: name, Engine: cn.Config.Engine, Tables: tables,
				Source: &datamodel.Source{Connection: strings.TrimPrefix(cn.Config.ID, p.Prefix), Database: f.database, Schema: schema}}
			if _, err := m.Save(path, nil); err != nil {
				f.err.Set("Could not save the model: " + err.Error())
				return
			}
			a.filesChanged(p, modelsSection)
			f.dismiss.AllowClose()
			f.open.Set(false)
			a.openModel(p, path)
			if len(notes) > 0 {
				a.Toast(strings.Join(notes, " "), "", nil)
			}
		}
	})
}

func (f *saveModelForm) view(a *App) *ui.Signal[bool] {
	widgets.Modal(f.open, widgets.DialogSmall, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Save as Data Model")
			ui.Text("The tables of "+f.schema+", with their columns, keys, indexes and checks, in a file of the project's "+datamodel.Folder+
				" folder, for its team.").Style(widgets.FontSize(widgets.TextBody), s.TextColor(widgets.MutedColor()))
			ui.Form(func() {
				ui.Field("Name", func() {
					ui.TextInput(f.name).AutoFocus().Label("Model name")
				})
			})
			ui.Show(func() bool { return f.err.Get() != "" }, func() {
				widgets.FormError(f.err).Selectable()
			})
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
				ui.Show(f.building, func() {
					ui.Text(func() string {
						return widgets.Count(f.read.Get(), "table") + " read…"
					}).Style(widgets.FontSize(widgets.TextBody), s.TextColor(widgets.MutedColor()))
				})
				ui.Spacer()
				ui.Button("Cancel").OnClick(func() {
					f.dismiss.AllowClose()
					f.open.Set(false)
				})
				widgets.OnConfirmUnless(ui.PrimaryButton("Save"), func() string {
					return widgets.When(f.building.Get(), "The model is being built")
				}, func() {
					a.buildModel(f)
				})
			})
		})
	})
	f.dismiss.Keep(f.open, func() any { return f.name.Peek() }, f.building.Peek)
	return f.open
}

func (f *saveModelForm) onClose(*App) {
	if f.cancel != nil {
		f.cancel()
	}
}
