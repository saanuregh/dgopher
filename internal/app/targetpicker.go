package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"

	"github.com/egoist/mygo/ui"
)

// targetPicker chooses a schema of a database of a SQL connection: where
// tables are copied, or the table compared with is.
type targetPicker struct {
	label    *ui.Signal[string] // the connection, as its select shows it
	database *ui.Signal[string]
	schema   *ui.Signal[string]
	// shown is the connection the database and schema were chosen for.
	shown *connection.Conn
}

func (p *targetPicker) ensure() {
	if p.label == nil {
		p.label = ui.NewSignal("")
	}
	if p.database == nil {
		p.database = ui.NewSignal("")
	}
	if p.schema == nil {
		p.schema = ui.NewSignal("")
	}
}

func targetLabel(cn *connection.Conn) string {
	return cn.Config.Name + " · " + cn.Config.Engine.Label() + " · " + cn.Project.Name
}

// conn is the connection chosen, nil before one is.
func (p *targetPicker) conn(a *App) *connection.Conn {
	p.ensure()
	a.connsVer.Get()
	lbl := p.label.Get()
	for _, cn := range a.conns {
		if targetLabel(cn) == lbl {
			return cn
		}
	}
	return nil
}

// config returns a reactive getter for the chosen connection's config,
// tracking both the picker selection and live edits to that connection.
func (p *targetPicker) config(a *App) func() *db.Config {
	return func() *db.Config {
		cn := p.conn(a)
		if cn == nil {
			return nil
		}
		a.TrackConn(cn)
		return &cn.Config
	}
}

// connPeek reads the chosen connection without subscribing.
func (p *targetPicker) connPeek(a *App) *connection.Conn {
	p.ensure()
	lbl := p.label.Peek()
	for _, cn := range a.conns {
		if targetLabel(cn) == lbl {
			return cn
		}
	}
	return nil
}

// chosen is what the user chose in the picker, without the defaults it
// fills in itself (DismissGuard).
func (p *targetPicker) chosen(a *App) [3]string {
	p.ensure()
	database, schema := p.database.Peek(), p.schema.Peek()
	if cn := p.connPeek(a); cn != nil {
		if database == cn.Config.Database {
			database = ""
		}
		if schema == cn.DefaultSchema {
			schema = ""
		}
	}
	return [3]string{p.label.Peek(), database, schema}
}

// fields draws the connection's, the database's and the schema's fields,
// connecting the connection chosen; another connection starts at its own
// database and its default schema.
func (p *targetPicker) fields(a *App, label string, disabled func() bool) {
	p.ensure()
	labels := func() []string {
		a.connsVer.Get()
		var out []string
		for _, cn := range a.conns {
			if cn.Config.Engine.IsSQL() {
				out = append(out, targetLabel(cn))
			}
		}
		return out
	}
	ui.Watch(func() *connection.Conn { return p.conn(a) }, func(cn, _ *connection.Conn) {
		if cn != p.shown {
			p.shown = cn
			p.database.Set("")
			p.schema.Set("")
			if cn != nil {
				p.database.Set(cn.Config.Database)
				if cn.Status == connection.StatusIdle {
					a.Connect(cn, nil)
				}
			}
		}
	})
	ui.Field(label, func() {
		ui.Select(p.label, labels).Label(label).Disabled(disabled)
	})
	ui.DynamicOn(func() *connection.Conn { return p.conn(a) }, func(cn *connection.Conn) {
		if cn == nil {
			return
		}
		ui.Show(func() bool {
			a.TrackConn(cn)
			return cn.SwitchesDatabase()
		}, func() {
			ui.Field("Database", func() {
				ui.Select(p.database, func() []string {
					a.TrackConn(cn)
					return cn.Databases
				}).Label("Database").Disabled(disabled)
			})
		})
		ui.WatchFunc(func() uint64 {
			p.database.Get()
			return a.TrackConn(cn)
		}, func(_, _ uint64) {
			dbName := p.database.Peek()
			_, ok := cn.Schemas[dbName]
			if !ok && cn.Status == connection.StatusConnected && cn.SchemasError(dbName) == "" {
				connection.LoadSchemas(a, cn, dbName, nil)
			}
			if p.schema.Peek() == "" && ok {
				p.schema.Set(cn.DefaultSchema)
			}
		}, nil)
		ui.Field("Schema", func() {
			ui.Select(p.schema, func() []string {
				a.TrackConn(cn)
				return cn.Schemas[p.database.Get()]
			}).Label("Schema").Disabled(disabled)
		})
	})
}
