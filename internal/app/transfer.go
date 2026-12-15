package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// What a copy does with a table the target has (db.CopyMode), as the
// dialog's choice numbers it.
const (
	copyCreate  = int(db.CopyCreate)
	copyAppend  = int(db.CopyAppend)
	copyReplace = int(db.CopyReplace)
)

// copyDialog copies tables of a schema, with their rows, into a schema
// of another database, of the same engine or another.
type copyDialog struct {
	open               bool
	from               *connection.Conn
	fromDB, fromSchema string
	tables             []copyTable

	target targetPicker
	mode   int

	running bool
	cancel  context.CancelFunc
	err     string
	done    bool
	dismiss widgets.DismissGuard
}

// inputs are what the user chose in the dialog (DismissGuard): the tables
// left out, the target and what to do with tables there.
func (x *copyDialog) inputs(a *App) any {
	var left []string
	for _, t := range x.tables {
		if !t.chosen {
			left = append(left, t.name)
		}
	}
	return struct {
		left   []string
		target [3]string
		mode   int
	}{left, x.target.chosen(a), x.mode}
}

type copyTable struct {
	name   string
	chosen bool
	status string // what was copied, or why not
}

// openCopy copies tables of a schema: those named, or all of them.
func (a *App) openCopy(cn *connection.Conn, database, schema string, tables []string) {
	x := &copyDialog{open: true, from: cn, fromDB: database, fromSchema: schema}
	for _, t := range tables {
		x.tables = append(x.tables, copyTable{name: t, chosen: true})
	}
	a.dialogSlots.copying = x
	if len(tables) > 0 {
		return
	}
	poolOf := cn.PoolFor(database)
	a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var objs []db.Object
		if err == nil {
			objs, err = d.Dialect.Objects(ctx, d.Catalog(), schema)
		}
		return func() {
			if err != nil {
				x.err = err.Error()
				return
			}
			for _, o := range objs {
				if o.Kind == db.KindTable {
					x.tables = append(x.tables, copyTable{name: o.Name, chosen: true})
				}
			}
		}
	})
}

// copyStatements are a sample of what a copy runs on its target, for the
// safety policy to weigh.
func copyStatements(to *connection.Conn, schema string, mode int, tables []string) []string {
	d := db.DialectOf(to.Config.Engine)
	var out []string
	for _, t := range tables {
		name := db.QualifiedName(d, schema, t)
		out = append(out, "CREATE TABLE "+name+" (c int)", "INSERT INTO "+name+" VALUES (1)")
		if mode == copyReplace {
			out = append(out, db.EmptyTable(d, to.Config.Engine, schema, t))
		}
	}
	return out
}

// startCopy copies the chosen tables, once the target's policy agrees.
func (a *App) startCopy(x *copyDialog) {
	to := x.target.conn(a)
	var tables []string
	for _, t := range x.tables {
		if t.chosen {
			tables = append(tables, t.name)
		}
	}
	switch {
	case to == nil:
		x.err = "Choose the database to copy into."
		return
	case len(tables) == 0:
		x.err = "Choose a table to copy."
		return
	case to.Config.ReadOnly:
		x.err = to.Config.Name + " is read-only."
		return
	case to == x.from && x.target.database == x.fromDB && x.target.schema == x.fromSchema:
		x.err = "The tables would be copied onto themselves: choose another schema."
		return
	case to == x.from && singleConnection(to):
		x.err = "This database keeps one connection, which cannot read and write at once: copy in an editor with CREATE TABLE … AS SELECT."
		return
	}
	cfg := to.Config
	var drops []string
	if db.SchemaChangesCommit(cfg.Engine) {
		d := db.DialectOf(cfg.Engine)
		for _, t := range tables {
			drops = append(drops, db.DropCreatedTable(d, x.target.schema, t))
		}
	}
	v := safety.ReviewSQL(&cfg, safety.Analyze(&cfg, copyStatements(to, x.target.schema, x.mode, tables)))
	if v.Blocked == "" {
		v.Blocked = dropBlocked(&cfg, drops)
	}
	if v.Blocked != "" {
		a.RecordBlocked(to, v.Blocked, "copy of "+strings.Join(tables, ", "))
		x.err = v.Blocked
		return
	}
	run := func() { a.runCopy(x, to, tables) }
	if v.Confirm {
		preview := fmt.Sprintf("Copy %s from %s into %s.", strings.Join(tables, ", "), x.from.Config.Name, cfg.Name)
		for _, drop := range drops {
			preview += "\n\n" + dropNotice(drop)
		}
		a.AskConfirm(to, v, "Copy "+widgets.Count(len(tables), "table")+" into "+cfg.Name+"?", "Copy", preview, run)
		return
	}
	run()
}

// runCopy copies the tables one after the other, each in a transaction
// of its own where the target has them.
func (a *App) runCopy(x *copyDialog, to *connection.Conn, tables []string) {
	ctx, cancel := context.WithCancel(context.Background())
	x.running, x.cancel, x.err, x.done = true, cancel, "", false
	x.dismiss.Used()
	for i := range x.tables {
		x.tables[i].status = ""
	}
	from, fromDB, fromSchema, toDB, toSchema, mode := x.from, x.fromDB, x.fromSchema, x.target.database, x.target.schema, x.mode
	fromCfg, toCfg, toBase := from.Config, to.Config, to.DB()
	fromPool, toPool := from.PoolFor(fromDB), to.PoolFor(toDB)
	status := func(table, s string) {
		a.Post(func() {
			if i := slices.IndexFunc(x.tables, func(t copyTable) bool { return t.name == table }); i >= 0 {
				x.tables[i].status = s
			}
		})
	}
	started := time.Now()
	loss := "stopping it keeps the tables copied so far, and rolls back the one it is copying."
	if !toCfg.Engine.Transactions() {
		loss = "stopping it keeps what was copied so far."
	}
	job := fmt.Sprintf("Copying %s from %s into %s: %s", widgets.Count(len(tables), "table"), fromCfg.Name, toCfg.Name, loss)
	// The source's pool closing stops it too.
	finishFrom := func() {}
	if from != to {
		finishFrom = a.StartJob(from, job, cancel)
	}
	stopped := func() { x.running, x.cancel, x.err = false, nil, "The copy stopped on an internal error." }
	host.RunJob(a, to, job, cancel, stopped, func() func() {
		defer finishFrom()
		defer cancel()
		var err error
		for _, table := range tables {
			var n int64
			n, err = a.copyTableSnap(ctx, fromCfg, fromPool, fromDB, fromSchema, toCfg, toBase, toPool, toDB, toSchema, table, mode, func(done int64) {
				status(table, widgets.Count(done, "row")+"…")
			})
			ev := audit.Event{Kind: audit.KindImport, Database: toDB, Rows: n, Statement: "INSERT INTO " + table,
				Detail: fmt.Sprintf("copied from %s, %s.%s", fromCfg.Name, fromSchema, table), Err: err}
			if err != nil {
				status(table, "failed")
			} else {
				status(table, widgets.Count(n, "row")+" copied")
			}
			a.Record(&toCfg, ev)
			if err != nil {
				break
			}
		}
		return func() {
			x.running, x.cancel = false, nil
			to.ForgetCatalog()
			if err != nil {
				x.err = err.Error()
				a.Notify(host.Notice{Started: started, Title: "Copy failed", Body: to.Config.Name})
				return
			}
			x.done = true
			a.Notify(host.Notice{Started: started, Title: "Copy finished", Body: widgets.Count(len(tables), "table") + " into " + to.Config.Name})
		}
	})
}

// copyTable copies a table's rows into the target's schema
// (db.CopyTable). The read is audited on the source's connection; the
// import, on the target's. Callers off the main thread use copyTableSnap
// with snapshots taken on the main thread.
func (a *App) copyTable(ctx context.Context, from *connection.Conn, fromPool func(context.Context) (*db.DB, error), fromDB, fromSchema string,
	to *connection.Conn, toPool func(context.Context) (*db.DB, error), toDB, toSchema, table string, mode int, progress func(int64)) (int64, error) {
	return a.copyTableSnap(ctx, from.Config, fromPool, fromDB, fromSchema, to.Config, to.DB(), toPool, toDB, toSchema, table, mode, progress)
}

func (a *App) copyTableSnap(ctx context.Context, fromCfg db.Config, fromPool func(context.Context) (*db.DB, error), fromDB, fromSchema string,
	toCfg db.Config, toBase *db.DB, toPool func(context.Context) (*db.DB, error), toDB, toSchema, table string, mode int, progress func(int64)) (int64, error) {
	src, err := fromPool(ctx)
	if err != nil {
		return 0, err
	}
	dst, err := toPool(ctx)
	if err != nil {
		return 0, err
	}
	c := db.TableCopy{From: src, FromEngine: fromCfg.Engine, FromSchema: fromSchema, To: dst, ToEngine: toCfg.Engine, ToSchema: toSchema,
		Table: table, Mode: db.CopyMode(mode), Progress: progress}
	return db.CopyTable(ctx, c,
		func(sql string, rows int64, took time.Duration, err error) {
			a.RecordRun(fromCfg, audit.KindStatement, fromDB, sql, rows, took, err)
		},
		func(ctx context.Context, plan db.WritePlan, rows db.RowSource) (int64, error) {
			return writeRows(ctx, a, toBase, toCfg, toDB, plan, rows)
		})
}

func (x *copyDialog) draw(a *App, c *ui.Context) bool {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	var band *db.Config
	if to := x.target.conn(a); to != nil {
		band = &to.Config
	}
	dlg := widgets.EnvModal(c, &x.open, band, widgets.DialogMedium, func() {
		ui.Column(c).Gap(12).Children(func() {
			widgets.DialogTitle(c, "Copy Tables of "+x.fromSchema+" · "+x.from.Config.Name).SingleLine()
			ui.Scroll(c).MaxHeight(200).Border(1, th.Border).Radius(widgets.RadiusMedium).Children(func() {
				ui.Column(c).Padding(4).Children(func() {
					for i := range x.tables {
						t := &x.tables[i]
						ui.Row(c.Key("copy-"+t.name)).Gap(8).Padding(2, 6).Children(func() {
							ui.Checkbox(c, &t.chosen, t.name).Disabled(x.running).Grow(1).Shrink(1)
							ui.Text(c, t.status).FontSize(widgets.TextSmall).TextColor(pal.Muted)
						})
					}
				})
			})
			ui.Form(c, func() {
				x.target.fields(c, a, "Into", x.running)
				ui.Field(c, "If the table exists", func() {
					ui.Segmented(c, &x.mode, "Stop", "Add the Rows", "Replace the Rows").Label("If the table exists").Disabled(x.running)
				}).Description("A table that does not exist is made, its columns typed as the target holds their values. Each table copies in one transaction where the target has them.")
			})
			if x.err != "" {
				ui.Text(c, x.err).TextColor(th.Danger).Selectable()
			}
			ui.Row(c).Gap(8).Children(func() {
				ui.Spacer(c)
				widgets.DismissButton(c, x.running, x.done, x.cancel, func() { x.open = false })
				if !x.done {
					if widgets.Clicked(widgets.Appear(ui.PrimaryButton(c.Key("copy"), "Copy")), widgets.When(x.running, "The copy is running")) {
						a.startCopy(x)
					}
				}
			})
		})
	})
	x.dismiss.Keep(c, dlg, &x.open, x.inputs(a), x.running)
	return x.open
}

func (x *copyDialog) onClose(*App) {
	if x.cancel != nil {
		x.cancel()
	}
}

// singleConnection reports whether a connection's pool is one shared
// connection (DuckDB, in-memory SQLite).
func singleConnection(cn *connection.Conn) bool {
	d := cn.DB()
	return d != nil && d.Single()
}
