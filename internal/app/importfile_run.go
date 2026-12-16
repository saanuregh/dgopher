package app

import (
	"context"
	"fmt"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/fileimport"
	"dgopher/internal/safety"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
)

// confirmImport puts the import through the safety policy: an INSERT,
// after a CREATE TABLE for a new table.
func (a *App) confirmImport(x *importState) {
	_, _, create, err := x.plan()
	if err == nil && x.obj != nil {
		_, err = x.pool()
	}
	if err != nil {
		x.err.Set(err.Error())
		return
	}
	pool, _ := x.pool()
	insert := "INSERT INTO " + db.QualifiedName(pool.Dialect, x.schema, x.targetName()) + " …"
	stmts := []string{insert}
	preview := insert
	var drops []string
	if create != "" {
		stmts = []string{create, insert}
		preview = create + ";\n\n" + insert
		if db.SchemaChangesCommit(x.conn.Config.Engine) {
			drop := db.DropCreatedTable(pool.Dialect, x.schema, x.targetName())
			preview += "\n\n" + dropNotice(drop)
			drops = []string{drop}
		}
	}
	v := safety.ReviewSQL(&x.conn.Config, safety.Analyze(&x.conn.Config, stmts))
	if v.Blocked == "" {
		v.Blocked = dropBlocked(&x.conn.Config, drops)
	}
	if v.Blocked != "" {
		a.RecordBlocked(x.conn, v.Blocked, preview)
		x.err.Set(v.Blocked)
		return
	}
	if v.Confirm {
		a.AskConfirm(x.conn, v, "Import "+fileimport.Name(x.path)+" into "+x.targetName()+"?", "Import", preview, func() { a.runImport(x) })
		return
	}
	a.runImport(x)
}

// runImport imports the file off the main thread, all or nothing where
// the database allows.
func (a *App) runImport(x *importState) {
	cols, idx, create, err := x.plan()
	var pool *db.DB
	if err == nil {
		pool, err = x.pool()
	}
	if err != nil {
		x.err.Set(err.Error())
		return
	}
	cn := x.conn
	target := &db.EditTarget{Dialect: pool.Dialect, Schema: x.schema, Table: x.targetName(), Columns: cols}
	ctx, cancel := context.WithCancel(context.Background())
	x.running.Set(true)
	x.cancel = cancel
	x.done.Set(0)
	x.err.Set("")
	x.dismiss.Used()
	f, cfg, database, path := x.file, cn.Config, x.database, x.path
	started := time.Now()
	job := fmt.Sprintf("Importing %s into %s on %s: %s", fileimport.Name(path), target.Table, cfg.Name, writeStopLoss(cfg.Engine, create != ""))
	stopped := func() {
		x.running.Set(false)
		x.err.Set("The import stopped on an internal error.")
	}
	host.RunJob(a, cn, job, cancel, stopped, func() func() {
		defer cancel()
		fileCols := f.Columns
		plan := db.WritePlan{Engine: cfg.Engine, Target: target, Columns: cols, Create: create, Verb: "imported",
			Progress: func(done int64) { a.Post(func() { x.done.Set(done) }) }}
		n, err := writeRows(ctx, a, pool, cfg, database, plan, func(ctx context.Context, batch int, emit func([][]any) error) error {
			_, err := f.Read(ctx, batch, func(rows [][]any) error {
				values := make([][]any, len(rows))
				for r, row := range rows {
					vals := make([]any, len(cols))
					for i, j := range idx {
						vals[i] = db.InsertValue(cfg.Engine, row[j], fileCols[j].Type)
					}
					values[r] = vals
				}
				return emit(values)
			})
			return err
		})
		ev := audit.Event{Kind: audit.KindImport, Database: database, Rows: n,
			Statement: "INSERT INTO " + target.Table, Detail: "imported from " + importSource(path), Err: err}
		a.Record(&cfg, ev)
		return func() {
			x.running.Set(false)
			if err != nil {
				x.err.Set(widgets.ErrorText(err))
				a.Notify(host.Notice{Started: started, Title: "Import failed", Body: target.Table + " · " + host.NoticeError(err.Error())})
				return
			}
			x.dismiss.AllowClose()
			x.open.Set(false)
			if create != "" {
				// The navigator reads the schema again, the new table in it.
				cn.ForgetCatalog()
			}
			a.Toast(fmt.Sprintf("Imported %d rows into %s", n, target.Table), "", nil)
			a.Notify(host.Notice{Started: started, Title: "Import finished", Body: fmt.Sprintf("%s into %s", widgets.Count(n, "row"), target.Table)})
			a.reloadTableTabs(cn, x.schema, target.Table)
		}
	})
}

// reloadTableTabs reads again the rows of a table's open tabs, after
// rows were written into it.
func (a *App) reloadTableTabs(cn *connection.Conn, schema, table string) {
	for _, t := range a.everyTab() {
		if tt, ok := t.(*dataview.TableTab); ok && tt.Conn == cn && tt.Object.Name == table && tt.Object.Schema == schema {
			tt.RequestReload()
		}
	}
}
