package modelview

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/datamodel"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// What a model is compared with.
const (
	withDatabase = iota
	withModel
)

// compareForm asks what a model is compared with: a schema of one of the
// project's connections of its engine, or another of its models.
type compareForm struct {
	h         Host
	open      *ui.Signal[bool]
	with      *ui.Signal[int]
	conns     []*connection.Conn
	conn      *ui.Signal[string] // the name of the connection chosen
	database  *ui.Signal[string]
	schema    *ui.Signal[string]
	models    []*datamodel.Model // the project's other models of the engine
	model     *ui.Signal[string] // the name of the model chosen
	modelsErr string             // why some of the project's models could not be read
	running   *ui.Signal[bool]
	err       *ui.Signal[string]
	dismiss   widgets.DismissGuard
}

// inputs are what the user chose in the form (widgets.DismissGuard).
func (f *compareForm) inputs() any {
	return struct {
		with                          int
		conn, database, schema, model string
	}{f.with.Peek(), f.conn.Peek(), f.database.Peek(), f.schema.Peek(), f.model.Peek()}
}

func newCompareForm(t *Tab) *compareForm {
	conns := t.conns(t.m.Engine)
	var conn, database, schema string
	if src := t.source(); src != nil && src.Config.Engine.Base() == t.m.Engine.Base() {
		conn, database, schema = src.Config.Name, t.m.Source.Database, t.m.Source.Schema
	} else if len(conns) > 0 {
		conn = conns[0].Config.Name
	}
	files, err := datamodel.List(t.Project)
	var problems []string
	if err != nil {
		problems = append(problems, "Could not list models: "+err.Error())
	}
	var models []*datamodel.Model
	for _, path := range files {
		if path == t.Path {
			continue
		}
		m, err := datamodel.Load(path)
		if err != nil {
			problems = append(problems, "Could not read "+filepath.Base(path)+": "+err.Error())
			continue
		}
		if m.Engine.Base() == t.m.Engine.Base() {
			models = append(models, m)
		}
	}
	model := ""
	if len(models) > 0 {
		model = models[0].Name
	}
	with := withDatabase
	if len(conns) == 0 && len(models) > 0 {
		with = withModel
	}
	return &compareForm{
		h:         t.h,
		open:      ui.NewSignal(true),
		with:      ui.NewSignal(with),
		conns:     conns,
		conn:      ui.NewSignal(conn),
		database:  ui.NewSignal(database),
		schema:    ui.NewSignal(schema),
		models:    models,
		model:     ui.NewSignal(model),
		modelsErr: strings.Join(problems, "\n"),
		running:   ui.NewSignal(false),
		err:       ui.NewSignal(""),
	}
}

// whyNotCompare says why Compare cannot run yet, "" when it can.
func (f *compareForm) whyNotCompare() string {
	switch {
	case f.running.Get():
		return "Reading the schema…"
	case f.with.Get() == withDatabase && f.chosenConn() == nil:
		return "Choose a connection to compare with"
	case f.with.Get() == withModel && len(f.models) == 0:
		return "The project has no other model of this engine"
	}
	return ""
}

func (f *compareForm) chosenConn() *connection.Conn {
	name := f.conn.Get()
	for _, cn := range f.conns {
		if f.h != nil {
			f.h.TrackConn(cn)
		}
		if cn.Config.Name == name {
			return cn
		}
	}
	return nil
}

func (t *Tab) compareView(f *compareForm) {
	closeForm := func() {
		f.dismiss.AllowClose()
		f.open.Set(false)
	}
	targetCfg := func() *db.Config {
		if f.with.Get() != withDatabase {
			return nil
		}
		cn := f.chosenConn()
		if cn == nil {
			return nil
		}
		return &cn.Config
	}
	widgets.EnvModal(f.open, targetCfg, widgets.DialogSmall, func() {
		muted := widgets.MutedColor()
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Compare " + t.m.Name)
			ui.Segmented(f.with, "A Database", "Another Model").Label("Compare with").AutoFocus()
			ui.Form(func() {
				ui.Show(func() bool { return f.with.Get() == withDatabase }, func() {
					ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
						if len(f.conns) == 0 {
							ui.Text("The project has no " + t.m.Engine.Label() + " connection.").Style(style.TextColor(muted))
							return
						}
						names := func() []string {
							return lists.Map(f.conns, func(cn *connection.Conn) string {
								t.h.TrackConn(cn)
								return cn.Config.Name
							})
						}
						ui.Field("Connection", func() {
							ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
								ui.Select(f.conn, names).Label("Connection").Style(style.Grow(1), style.Shrink(1))
								widgets.EnvBadgeForSafety(targetCfg)
							})
						})
						if t.m.Engine.DatabasesNeedOwnConnection() {
							ui.Field("Database", func() {
								ui.TextInput(f.database).Placeholder("the connection's").Style(style.Font(widgets.MonoFont)).Label("Database")
							})
						}
						ui.Field("Schema", func() {
							ui.TextInput(f.schema).Placeholder(func() string {
								cn := f.chosenConn()
								return defaultSchema(t.m.Engine, cn)
							}).Style(style.Font(widgets.MonoFont)).Label("Schema")
						})
					})
				})
				ui.Show(func() bool { return f.with.Get() == withModel }, func() {
					ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
						if f.modelsErr != "" {
							widgets.FormError(f.modelsErr).Selectable()
						}
						if len(f.models) == 0 {
							ui.Text("The project has no other " + t.m.Engine.Label() + " model.").Style(style.TextColor(muted))
							return
						}
						names := lists.Map(f.models, func(m *datamodel.Model) string { return m.Name })
						ui.Field("Model", func() {
							ui.Select(f.model, names).Label("Model")
						})
					})
				})
			})
			ui.Show(func() bool { return f.err.Get() != "" }, func() {
				widgets.FormError(f.err).Selectable()
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
				widgets.DelayedSpinner(f.running, "Reading the schema", 14)
				ui.Show(f.running, func() {
					ui.Text("Reading the schema…").Style(style.TextColor(muted))
				})
				ui.Spacer()
				ui.Button("Cancel").OnClick(closeForm)
				widgets.OnConfirmUnless(ui.PrimaryButton("Compare"), f.whyNotCompare, func() {
					t.runCompare(f)
				})
			})
		})
	})
	f.dismiss.Keep(f.open, f.inputs, f.running.Peek)
	ui.Watch(f.open.Get, func(open, _ bool) {
		if !open && t.comparing.Peek() == f {
			t.comparing.Set(nil)
		}
	})
}

// defaultSchema is the schema a connection's tables are in unless named.
func defaultSchema(e db.Engine, cn *connection.Conn) string {
	switch {
	case cn != nil && cn.DefaultSchema != "":
		return cn.DefaultSchema
	case e.DefaultSchemaName() != "":
		return e.DefaultSchemaName()
	case cn != nil:
		return cn.Config.Database
	}
	return ""
}

func (t *Tab) runCompare(f *compareForm) {
	f.err.Set("")
	if f.with.Peek() == withModel {
		modelName := f.model.Peek()
		i := slices.IndexFunc(f.models, func(m *datamodel.Model) bool { return m.Name == modelName })
		if i < 0 {
			return
		}
		other := f.models[i]
		diffs, err := datamodel.Compare(t.m, other)
		if err != nil {
			f.err.Set(err.Error())
			return
		}
		schema := ""
		if len(other.Tables) > 0 {
			schema = other.Tables[0].Schema
		}
		t.result.Set(newComparison("the model "+other.Name, other, diffs, nil, "", schema))
		f.dismiss.AllowClose()
		f.open.Set(false)
		return
	}
	cn := ui.Untrack(f.chosenConn)
	if cn == nil {
		return
	}
	database := strings.TrimSpace(f.database.Peek())
	schema := strings.TrimSpace(f.schema.Peek())
	f.running.Set(true)
	started := time.Now()
	t.readSchema(cn, database, schema, func(r *comparison, err error) {
		f.running.Set(false)
		if t.closed || t.comparing.Peek() != f || !f.open.Peek() {
			return // cancelled
		}
		title, errText := "Compare finished", ""
		if err != nil {
			title, errText = "Compare failed", err.Error()
		}
		t.notify(started, title, cn.Config.Name, errText)
		if err != nil {
			f.err.Set(err.Error())
			return
		}
		t.result.Set(r)
		f.dismiss.AllowClose()
		f.open.Set(false)
	})
}

// readSchema reads a schema of a connection as a model, and compares the
// tab's with it; done hears of it on the main thread.
func (t *Tab) readSchema(cn *connection.Conn, database, schema string, done func(*comparison, error)) {
	t.h.Connect(cn, func() {
		if t.closed {
			return
		}
		if cn.Status != connection.StatusConnected {
			done(nil, fmt.Errorf("could not connect to %s: %s", cn.Config.Name, cn.Err))
			return
		}
		if schema == "" {
			schema = defaultSchema(t.m.Engine, cn)
		}
		pool := cn.PoolFor(database)
		m, rev := t.m, t.rev.Peek()
		ctx, cancel := t.workContext(5 * time.Minute)
		host.BackgroundResetOnPanic(t.h, func() {
			if t.closed {
				return
			}
			done(nil, errors.New("stopped on an internal error"))
		}, func() func() {
			defer cancel()
			var tables []db.TableDesign
			d, err := pool(ctx)
			if err == nil {
				tables, _, err = datamodel.Build(ctx, d, schema, nil, nil)
			}
			other := &datamodel.Model{Name: cn.Config.Name, Engine: cn.Config.Engine, Tables: tables}
			var diffs []datamodel.TableDiff
			if err == nil {
				diffs, err = datamodel.Compare(m, other)
			}
			return func() {
				if t.closed {
					return
				}
				if err == nil && t.rev.Peek() != rev {
					err = errors.New("the model changed while the schema was read: compare again")
				}
				if err != nil {
					done(nil, err)
					return
				}
				done(newComparison(cn.Config.Name+", "+schema, other, diffs, cn, database, schema), nil)
			}
		})
	})
}
