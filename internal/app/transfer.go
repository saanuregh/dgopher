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

	"github.com/egoist/mygo/style"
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
	open               *ui.Signal[bool]
	from               *connection.Conn
	fromDB, fromSchema string
	tables             []copyTable
	tablesVer          *ui.Signal[uint64]

	target targetPicker
	mode   *ui.Signal[int]

	running *ui.Signal[bool]
	cancel  context.CancelFunc
	err     *ui.Signal[string]
	done    *ui.Signal[bool]
	dismiss widgets.DismissGuard
}

func (x *copyDialog) keepAlive() bool { return x.running.Get() }

// inputs are what the user chose in the dialog (DismissGuard): the tables
// left out, the target and what to do with tables there.
func (x *copyDialog) inputs(a *App) any {
	var left []string
	for _, t := range x.tables {
		if !t.chosen.Peek() {
			left = append(left, t.name)
		}
	}
	return struct {
		left   []string
		target [3]string
		mode   int
	}{left, x.target.chosen(a), x.mode.Peek()}
}

type copyTable struct {
	name   string
	chosen *ui.Signal[bool]
	status *ui.Signal[string] // what was copied, or why not
}

// openCopy copies tables of a schema: those named, or all of them.
func (a *App) openCopy(cn *connection.Conn, database, schema string, tables []string) {
	x := &copyDialog{
		open:       ui.NewSignal(true),
		from:       cn,
		fromDB:     database,
		fromSchema: schema,
		tablesVer:  ui.NewSignal[uint64](0),
		mode:       ui.NewSignal(copyCreate),
		running:    ui.NewSignal(false),
		err:        ui.NewSignal(""),
		done:       ui.NewSignal(false),
	}
	x.target.ensure()
	for _, t := range tables {
		x.tables = append(x.tables, copyTable{name: t, chosen: ui.NewSignal(true), status: ui.NewSignal("")})
	}
	a.dialogSlots.copying.Set(x)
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
				x.err.Set(err.Error())
				return
			}
			for _, o := range objs {
				if o.Kind == db.KindTable {
					x.tables = append(x.tables, copyTable{name: o.Name, chosen: ui.NewSignal(true), status: ui.NewSignal("")})
				}
			}
			x.tablesVer.Set(x.tablesVer.Peek() + 1)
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
	to := x.target.connPeek(a)
	var tables []string
	for _, t := range x.tables {
		if t.chosen.Peek() {
			tables = append(tables, t.name)
		}
	}
	toDB, toSchema, mode := x.target.database.Peek(), x.target.schema.Peek(), x.mode.Peek()
	switch {
	case to == nil:
		x.err.Set("Choose the database to copy into.")
		return
	case len(tables) == 0:
		x.err.Set("Choose a table to copy.")
		return
	case to.Config.ReadOnly:
		x.err.Set(to.Config.Name + " is read-only.")
		return
	case to == x.from && toDB == x.fromDB && toSchema == x.fromSchema:
		x.err.Set("The tables would be copied onto themselves: choose another schema.")
		return
	case to == x.from && singleConnection(to):
		x.err.Set("This database keeps one connection, which cannot read and write at once: copy in an editor with CREATE TABLE … AS SELECT.")
		return
	}
	cfg := to.Config
	var drops []string
	if db.SchemaChangesCommit(cfg.Engine) {
		d := db.DialectOf(cfg.Engine)
		for _, t := range tables {
			drops = append(drops, db.DropCreatedTable(d, toSchema, t))
		}
	}
	v := safety.ReviewSQL(&cfg, safety.Analyze(&cfg, copyStatements(to, toSchema, mode, tables)))
	if v.Blocked == "" {
		v.Blocked = dropBlocked(&cfg, drops)
	}
	if v.Blocked != "" {
		a.RecordBlocked(to, v.Blocked, "copy of "+strings.Join(tables, ", "))
		x.err.Set(v.Blocked)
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
	x.running.Set(true)
	x.cancel = cancel
	x.err.Set("")
	x.done.Set(false)
	x.dismiss.Used()
	for i := range x.tables {
		x.tables[i].status.Set("")
	}
	from, fromDB, fromSchema, toDB, toSchema, mode := x.from, x.fromDB, x.fromSchema, x.target.database.Peek(), x.target.schema.Peek(), x.mode.Peek()
	fromCfg, toCfg, toBase := from.Config, to.Config, to.DB()
	fromPool, toPool := from.PoolFor(fromDB), to.PoolFor(toDB)
	status := func(table, s string) {
		a.Post(func() {
			if i := slices.IndexFunc(x.tables, func(t copyTable) bool { return t.name == table }); i >= 0 {
				x.tables[i].status.Set(s)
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
	stopped := func() {
		x.running.Set(false)
		x.cancel = nil
		x.err.Set("The copy stopped on an internal error.")
	}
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
			x.running.Set(false)
			x.cancel = nil
			to.ForgetCatalog()
			if err != nil {
				x.err.Set(err.Error())
				a.Notify(host.Notice{Started: started, Title: "Copy failed", Body: to.Config.Name})
				return
			}
			x.done.Set(true)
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

func (x *copyDialog) view(a *App) *ui.Signal[bool] {
	c := ui.Current()
	widgets.Dialog(x.open, widgets.DialogMedium, func(ui.Element) {
		ui.DynamicOn(func() *connection.Conn { return x.target.conn(a) }, func(to *connection.Conn) {
			if to != nil {
				widgets.EnvBand(&to.Config)
			}
		})
		ui.Column().Style(
			style.Padding(widgets.DialogPad),
			style.Gap(func() float32 { return c.Theme().Space(3) }),
			style.Shrink(1),
		).Children(func() {
			ui.Column().Style(style.Gap(12)).Children(func() {
				widgets.DialogTitle("Copy Tables of " + x.fromSchema + " · " + x.from.Config.Name).Style(style.SingleLine(true))
				ui.ScrollView().Style(style.MaxHeight(200), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(widgets.RadiusMedium)).Children(func() {
					ui.Column().Style(style.Padding(4)).Children(func() {
						ui.For(func() []int {
							x.tablesVer.Get()
							idx := make([]int, len(x.tables))
							for i := range x.tables {
								idx[i] = i
							}
							return idx
						}, func(i int) string { return x.tables[i].name }, func(i int) {
							t := &x.tables[i]
							ui.Row().Key("copy-"+t.name).Style(style.Gap(8), style.Padding(2, 6)).Children(func() {
								ui.Checkbox(t.chosen, t.name).Disabled(x.running).Style(style.Grow(1), style.Shrink(1))
								ui.Text(t.status).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
							})
						})
					})
				})
				ui.Form(func() {
					x.target.fields(a, "Into", x.running.Get)
					ui.Field("If the table exists", func() {
						ui.Segmented(x.mode, "Stop", "Add the Rows", "Replace the Rows").Label("If the table exists").Disabled(x.running)
					}).Description("A table that does not exist is made, its columns typed as the target holds their values. Each table copies in one transaction where the target has them.")
				})
				ui.DynamicOn(x.err.Get, func(msg string) {
					if msg != "" {
						ui.Text(msg).Style(style.TextColor(style.Palette.Danger)).Selectable()
					}
				})
				ui.Row().Style(style.Gap(8)).Children(func() {
					ui.Spacer()
					widgets.DismissButton(x.running, x.done, func() {
						if x.cancel != nil {
							x.cancel()
						}
					}, func() { x.open.Set(false) })
					ui.Show(func() bool { return !x.done.Get() }, func() {
						widgets.OnClick(widgets.Appear(ui.PrimaryButton("Copy").Key("copy")), func() string {
							return widgets.When(x.running.Get(), "The copy is running")
						}, func() { a.startCopy(x) })
					})
				})
			})
		})
	})
	x.dismiss.Keep(x.open, func() any { return x.inputs(a) }, x.running.Peek)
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
