package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// rowCompareDialog compares the rows of a table with another's, of the
// same database or another, of any engine, and makes the other's as the
// first's: the source's rows are the ones kept.
type rowCompareDialog struct {
	open                          *ui.Signal[bool]
	from                          *connection.Conn
	fromDB, fromSchema, fromTable string

	target targetPicker
	table  *ui.Signal[string]

	running  *ui.Signal[bool]
	cancel   context.CancelFunc
	progress *ui.Signal[string] // what the comparison or the sync is doing
	err      *ui.Signal[string]

	result    *db.RowComparison
	resultVer *ui.Signal[uint64]
	// to, toDB, toSchema and toTable are the table result compared with.
	to                      *connection.Conn
	toDB, toSchema, toTable string
	masked                  []bool // by the result's columns

	add, update, remove *ui.Signal[bool]
	applied             *ui.Signal[string] // what the last sync did
	dismiss             widgets.DismissGuard
}

func (x *rowCompareDialog) keepAlive() bool { return x.running.Get() }

// inputs are what the user chose in the dialog (DismissGuard): the table
// compared with, when not the source's name, and what a sync does.
func (x *rowCompareDialog) inputs(a *App) any {
	table := x.table.Peek()
	if table == x.fromTable {
		table = ""
	}
	return struct {
		target              [3]string
		table               string
		add, update, remove bool
	}{x.target.chosen(a), table, x.add.Peek(), x.update.Peek(), x.remove.Peek()}
}

func (a *App) openRowCompare(cn *connection.Conn, database string, obj db.Object) {
	x := &rowCompareDialog{
		open:       ui.NewSignal(true),
		from:       cn,
		fromDB:     database,
		fromSchema: obj.Schema,
		fromTable:  obj.Name,
		table:      ui.NewSignal(""),
		running:    ui.NewSignal(false),
		progress:   ui.NewSignal(""),
		err:        ui.NewSignal(""),
		resultVer:  ui.NewSignal[uint64](0),
		add:        ui.NewSignal(true),
		update:     ui.NewSignal(true),
		remove:     ui.NewSignal(false),
		applied:    ui.NewSignal(""),
	}
	x.target.ensure()
	a.dialogSlots.rowCompare.Set(x)
}

// startCompare compares the source's rows with the table chosen.
func (a *App) startCompare(x *rowCompareDialog) {
	to := x.target.connPeek(a)
	toDB, toSchema, toTable := x.target.database.Peek(), x.target.schema.Peek(), x.table.Peek()
	switch {
	case to == nil || toSchema == "" || toTable == "":
		x.err.Set("Choose the table to compare with.")
		return
	case to.DB() == nil:
		x.err.Set(to.Config.Name + " is not connected.")
		return
	case to == x.from && toDB == x.fromDB && toSchema == x.fromSchema && toTable == x.fromTable:
		x.err.Set("Choose another table: this one is the source.")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	x.running.Set(true)
	x.cancel = cancel
	x.progress.Set("Reading the rows…")
	x.err.Set("")
	x.result = nil
	x.resultVer.Set(x.resultVer.Peek() + 1)
	x.applied.Set("")
	x.dismiss.Used()
	from := x.from
	fromCfg, toCfg := from.Config, to.Config
	fromPool, toPool := from.PoolFor(x.fromDB), to.PoolFor(toDB)
	source := db.CompareTable{Schema: x.fromSchema, Table: x.fromTable}
	target := db.CompareTable{Schema: toSchema, Table: toTable}
	show := a.Settings().ShowSensitive
	begun := time.Now()
	host.BackgroundResetOnPanic(a, func() {
		x.running.Set(false)
		x.cancel = nil
	}, func() func() {
		defer cancel()
		var r *db.RowComparison
		var err error
		var compared bool
		var took time.Duration
		if source.DB, err = fromPool(ctx); err == nil {
			if target.DB, err = toPool(ctx); err == nil {
				started := time.Now()
				r, err = db.CompareRows(ctx, source, target, func(n int64) {
					a.Post(func() { x.progress.Set(widgets.HumanCount(n) + " rows read…") })
				})
				compared = true
				took = time.Since(started)
			}
		}
		canceled := ctx.Err() != nil
		if canceled {
			err = errors.New("cancelled")
		}
		if compared {
			sourceRows, targetRows := int64(-1), int64(-1)
			if r != nil {
				sourceRows, targetRows = r.Same+r.Changed+r.OnlyInSource, r.Same+r.Changed+r.OnlyInTarget
			}
			sourceName, targetName := source.Schema+"."+source.Table, target.Schema+"."+target.Table
			a.recordCompareRead(&fromCfg, x.fromDB, sourceName, targetName+" of "+toCfg.Name, sourceRows, took, err)
			a.recordCompareRead(&toCfg, toDB, targetName, sourceName+" of "+fromCfg.Name, targetRows, took, err)
		}
		return func() {
			x.running.Set(false)
			x.cancel = nil
			what := x.fromTable + " and " + toTable + " of " + toCfg.Name
			if err != nil {
				x.err.Set(err.Error())
				if !canceled {
					a.Notify(host.Notice{Started: begun, Title: "Compare failed", Body: what + "\n" + host.NoticeError(err.Error())})
				}
				return
			}
			a.Notify(host.Notice{Started: begun, Title: "Compare finished", Body: what})
			x.result, x.to, x.toDB, x.toSchema, x.toTable = r, to, toDB, toSchema, toTable
			from := dataview.MaskedColumns(x.from, x.fromSchema, x.fromTable, r.Columns, show)
			into := dataview.MaskedColumns(to, toSchema, toTable, r.Columns, show)
			x.masked = make([]bool, len(r.Columns))
			for i := range x.masked {
				x.masked[i] = from[i] || into[i]
			}
			x.resultVer.Set(x.resultVer.Peek() + 1)
		}
	})
}

// recordCompareRead audits one side's read of a table's rows for a
// comparison: the reads are the user's data, and happen as the comparison
// asks for them, so the entry says what they were for.
func (a *App) recordCompareRead(cfg *db.Config, database, table, other string, rows int64, took time.Duration, err error) {
	a.Record(cfg, audit.Event{Kind: audit.KindStatement, Database: database, Rows: rows, DurationMS: took.Milliseconds(), Err: err,
		Detail: "read the rows of " + table + " to compare them with " + other})
}

// syncStatements are the statements making the target's rows as the
// source's, as the dialog says, and the same with the values the grid
// hides masked, to show and audit; hides says whether any was.
func (x *rowCompareDialog) syncStatements() (stmts, shown []db.Statement, hides bool, err error) {
	r := x.result
	changes := r.Changes(x.add.Peek(), x.update.Peek(), x.remove.Peek())
	if stmts, err = r.Target.Statements(changes); err != nil {
		return nil, nil, false, err
	}
	masked := map[string]bool{}
	var keyMasked []bool
	for i, name := range r.TargetColumns {
		masked[name] = x.masked[i]
	}
	for _, c := range r.Key {
		keyMasked = append(keyMasked, x.masked[c])
	}
	mask := func(v any) any {
		if v == nil {
			return nil
		}
		hides = true
		return dataview.MaskedText
	}
	for i, ch := range changes {
		values := make(map[string]any, len(ch.Values))
		for name, v := range ch.Values {
			if masked[name] {
				v = mask(v)
			}
			values[name] = v
		}
		key := slices.Clone(ch.Key)
		for j := range key {
			if keyMasked[j] {
				key[j] = mask(key[j])
			}
		}
		changes[i] = db.Change{Kind: ch.Kind, Key: key, Values: values}
	}
	shown, err = r.Target.Statements(changes)
	return stmts, shown, hides, err
}

// syncBlocked says why the target's rows cannot be changed from here, ""
// when they can.
func (x *rowCompareDialog) syncBlocked() string {
	if x.to.Config.ReadOnly {
		return x.to.Config.Name + " is read-only."
	}
	if x.to.DB() == nil {
		return x.to.Config.Name + " is not connected."
	}
	if ok, why := x.to.DB().Dialect.Editable(); !ok {
		return why
	}
	return ""
}

// openSyncSQL opens the sync's statements in an editor of the target.
func (a *App) openSyncSQL(x *rowCompareDialog) {
	stmts, _, hides, err := x.syncStatements()
	switch {
	case err != nil:
		x.err.Set(err.Error())
		return
	case hides:
		// The editor's file is the project's.
		x.err.Set("The changes hold values the grid hides, which an editor's file would keep: apply them from here.")
		return
	}
	var b strings.Builder
	for _, st := range stmts {
		b.WriteString(st.Script(x.to.Config.Engine))
		b.WriteByte('\n')
	}
	a.NewQueryTab(x.to, x.toDB, b.String())
	x.dismiss.AllowClose()
	x.open.Set(false)
}

// startSync makes the target's rows as the source's, in one transaction,
// once the target's policy agrees and the user does.
func (a *App) startSync(x *rowCompareDialog) {
	stmts, shown, _, err := x.syncStatements()
	if err != nil {
		x.err.Set(err.Error())
		return
	}
	if len(stmts) == 0 {
		x.err.Set("Choose what to change.")
		return
	}
	to, cfg := x.to, x.to.Config
	// One statement of each kind: the others are alike but for their values.
	var sample []string
	var previews []string
	for i, st := range stmts {
		verb, _, _ := strings.Cut(st.SQL, " ")
		if !slices.ContainsFunc(sample, func(s string) bool { return strings.HasPrefix(s, verb+" ") }) {
			sample = append(sample, st.SQL)
		}
		if i < 200 {
			previews = append(previews, shown[i].Preview())
		}
	}
	if len(stmts) > len(previews) {
		previews = append(previews, fmt.Sprintf("… and %d more", len(stmts)-len(previews)))
	}
	preview := strings.Join(previews, "\n")
	v := safety.ReviewSQL(&cfg, safety.Analyze(&cfg, sample))
	if v.Blocked != "" {
		a.RecordBlocked(to, v.Blocked, preview)
		x.err.Set(v.Blocked)
		return
	}
	v.Reasons = append([]string{widgets.OneRowEach}, v.Reasons...)
	if cfg.ManualCommit() {
		v.Reasons = append(v.Reasons, "They commit once applied, though the connection commits by hand.")
	}
	if !x.result.Complete() {
		v.Reasons = append(v.Reasons, fmt.Sprintf("Only the first %s differences are changed: compare again for the rest.", widgets.HumanCount(db.DifferenceLimit)))
	}
	v.ManyRows(&cfg, db.ExistingRowChanges(stmts), a.settings.ChangeLimit)
	title := fmt.Sprintf("Apply %s change%s to %s?", widgets.HumanCount(int64(len(stmts))), widgets.Plural(len(stmts)), x.toTable)
	a.AskConfirm(to, v, title, "Apply", preview, func() { a.runSync(x, stmts, shown) })
}

// runSync applies the statements, auditing each as shown.
func (a *App) runSync(x *rowCompareDialog, stmts, shown []db.Statement) {
	ctx, cancel := context.WithCancel(context.Background())
	x.running.Set(true)
	x.cancel = cancel
	x.err.Set("")
	x.dismiss.Used()
	x.progress.Set(fmt.Sprintf("Applying %s change%s…", widgets.HumanCount(int64(len(stmts))), widgets.Plural(len(stmts))))
	pool, cfg, database := x.to.PoolFor(x.toDB), x.to.Config, x.toDB
	to, toSchema, toTable := x.to, x.toSchema, x.toTable
	detail := fmt.Sprintf("%s making %s's rows as %s's of %s ", widgets.Count(len(stmts), "change"), x.toTable, x.fromTable, x.from.Config.Name)
	started := time.Now()
	job := fmt.Sprintf("Applying %s to %s on %s: stopping it rolls them back, and nothing of it stays.", widgets.Count(len(stmts), "change"), toTable, cfg.Name)
	stopped := func() {
		x.running.Set(false)
		x.cancel = nil
		x.err.Set("The sync stopped on an internal error.")
	}
	host.RunJob(a, to, job, cancel, stopped, func() func() {
		defer cancel()
		d, err := pool(ctx)
		var sess *db.Session
		if err == nil {
			sess, err = d.Session(ctx)
		}
		if err == nil {
			_, err = db.ApplyBatch(ctx, sess, stmts, db.ApplyOptions{Ran: func(i int, n int64, _ time.Time, took time.Duration, err error) {
				a.RecordRun(cfg, audit.KindEdit, database, shown[i].Preview(), n, took, err)
			}})
			sess.Close()
		}
		if err != nil && ctx.Err() != nil {
			err = errors.New("cancelled: the changes were rolled back")
		}
		ev := audit.Event{Kind: audit.KindEdit, Database: database, Rows: int64(len(stmts)), DurationMS: time.Since(started).Milliseconds(), Detail: detail, Err: err}
		if err != nil {
			ev.Detail += "rolled back"
		} else {
			ev.Detail += "committed"
		}
		a.Record(&cfg, ev)
		return func() {
			x.running.Set(false)
			x.cancel = nil
			if err != nil {
				x.err.Set(err.Error())
				a.Notify(host.Notice{Started: started, Title: "Sync failed", Body: x.toTable})
				return
			}
			done := fmt.Sprintf("Applied %s change%s to %s.", widgets.HumanCount(int64(len(stmts))), widgets.Plural(len(stmts)), x.toTable)
			a.Notify(host.Notice{Started: started, Title: "Rows synced", Body: done})
			a.reloadTableTabs(to, toSchema, toTable)
			if a.dialogSlots.rowCompare.Peek() != x {
				return // closed meanwhile
			}
			// The tables as they are now.
			a.startCompare(x)
			x.applied.Set(done)
		}
	})
}

func (x *rowCompareDialog) view(a *App) *ui.Signal[bool] {
	type targetKey struct {
		to     *connection.Conn
		db     string
		schema string
		table  string
	}
	ui.Watch(func() targetKey {
		return targetKey{x.target.conn(a), x.target.database.Get(), x.target.schema.Get(), x.table.Get()}
	}, func(k, _ targetKey) {
		if x.result != nil && (k.to != x.to || k.db != x.toDB || k.schema != x.toSchema || k.table != x.toTable) {
			x.result = nil // of another table than the one chosen now
			x.resultVer.Set(x.resultVer.Peek() + 1)
		}
	})
	widgets.EnvModal(x.open, x.target.config(a), widgets.DialogLarge, func() {
		ui.Column().Style(widgets.FlexFill, style.MaxHeight(widgets.ModalMaxHeight(0)), style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Compare the Rows of "+x.fromSchema+"."+x.fromTable+" · "+x.from.Config.Name).Style(style.SingleLine(true), style.NoShrink(true))
			ui.ScrollView().Style(style.Shrink(1), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
					ui.Form(func() {
						x.target.fields(a, "With", x.running.Get)
						type schemaTarget struct {
							to     *connection.Conn
							db     string
							schema string
						}
						ui.DynamicOn(func() schemaTarget {
							return schemaTarget{x.target.conn(a), x.target.database.Get(), x.target.schema.Get()}
						}, func(st schemaTarget) {
							if st.to == nil || st.schema == "" {
								return
							}
							tableNames := func(objs []db.Object) []string {
								var out []string
								for _, o := range objs {
									if o.Kind == db.KindTable {
										out = append(out, o.Name)
									}
								}
								return out
							}
							tables := func() []string {
								a.TrackConn(st.to)
								return tableNames(st.to.Objects[connection.SchemaKey{Database: st.db, Schema: st.schema}])
							}
							ui.Watch(func() uint64 { return a.TrackConn(st.to) }, func(_, _ uint64) {
								objs, ok := st.to.Objects[connection.SchemaKey{Database: st.db, Schema: st.schema}]
								if st.to.Status == connection.StatusConnected {
									objs, ok = connection.ObjectsOf(a, st.to, st.db, st.schema)
								}
								list := tableNames(objs)
								cur := x.table.Peek()
								if cur != "" && ok && !slices.Contains(list, cur) {
									x.table.Set("")
									cur = ""
								}
								if cur == "" && slices.Contains(list, x.fromTable) {
									x.table.Set(x.fromTable)
								}
							})
							ui.Field("Table", func() {
								ui.Select(x.table, tables).Label("Table").Disabled(x.running)
							}).Description("Rows match by its primary key, over the columns both tables have. Values compare as values: 1.50 and 1.5 are alike, as are a time and the same time in UTC.")
						})
					})
					ui.DynamicOn(x.resultVer.Get, func(uint64) {
						if x.result != nil {
							x.rowCompareResult()
						}
					})
					ui.DynamicOn(func() [2]string { return [2]string{x.err.Get(), x.applied.Get()} }, func(msg [2]string) {
						if msg[0] != "" {
							widgets.FormError(msg[0]).Selectable()
						} else if msg[1] != "" {
							ui.Text(msg[1]).Style(style.TextColor(widgets.MutedColor()))
						}
					})
				})
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Show(x.running, func() {
					ui.Text(x.progress).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				})
				ui.Spacer()
				widgets.DismissButton(x.running, true, func() {
					if x.cancel != nil {
						x.cancel()
					}
				}, func() { x.open.Set(false) })
				ui.DynamicOn(x.resultVer.Get, func(uint64) {
					if x.result == nil {
						compare := widgets.Appear(ui.PrimaryButton("Compare").Key("compare"))
						widgets.OnConfirmUnless(compare, func() string {
							return widgets.When(x.running.Get(), "The comparison is running")
						}, func() { a.startCompare(x) })
						return
					}
					widgets.OnClick(ui.Button("Compare Again").Key("again"), func() string {
						return widgets.When(x.running.Get(), "The comparison is running")
					}, func() { a.startCompare(x) })
					whySync := func() string {
						a.TrackConn(x.to)
						return cmp.Or(widgets.When(x.running.Get(), "The comparison is running"), x.syncBlocked())
					}
					widgets.OnClick(ui.Button("Open as SQL").Key("sql"), whySync, func() { a.openSyncSQL(x) })
					widgets.OnClick(ui.PrimaryButton("Apply to "+x.toTable+"…").Key("apply"), whySync, func() { a.startSync(x) })
				})
			})
		})
	})
	x.dismiss.Keep(x.open, func() any { return x.inputs(a) }, x.running.Peek)
	return x.open
}

func (x *rowCompareDialog) onClose(*App) {
	if x.cancel != nil {
		x.cancel()
	}
}

// rowCompareResult shows what the comparison found: how many rows of
// each kind, the differences, and what a sync changes.
func (x *rowCompareDialog) rowCompareResult() {
	r := x.result
	src, dst := x.fromTable, x.toTable
	if src == dst {
		src, dst = "the source", x.toTable+" of "+x.to.Config.Name
	}
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceLG))).Children(func() {
		for _, s := range []struct {
			n     int64
			label string
		}{{r.Same, "alike"}, {r.Changed, "changed"}, {r.OnlyInSource, "only in " + src}, {r.OnlyInTarget, "only in " + dst}} {
			ui.Text(widgets.HumanCount(s.n) + " " + s.label)
		}
	})
	if len(r.Differences) == 0 {
		ui.Text("The rows are alike.").Style(style.TextColor(widgets.MutedColor()))
		return
	}
	note := "A change shows the target's value, then the source's."
	if !r.Complete() {
		note += fmt.Sprintf(" The first %s differences are kept.", widgets.HumanCount(db.DifferenceLimit))
	}
	ui.Text(note).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
	indices := make([]int, len(r.Differences))
	for i := range indices {
		indices[i] = i
	}
	ui.List(indices, func(i int) int { return i }, func(i int, _ ui.ListRow) {
		d := r.Differences[i]
		kind, color := "Changed", style.Palette.Warning
		switch d.Kind {
		case db.ChangeInsert:
			kind, color = "Only in "+src, style.Palette.Success
		case db.ChangeDelete:
			kind, color = "Only in "+dst, style.Palette.Danger
		}
		ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			ui.Text(kind).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(color), style.Width(150), style.SingleLine(true))
			row := d.Source
			if row == nil {
				row = d.Target
			}
			ui.Text(x.cellsText(row, r.Key)).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.Width(140), style.SingleLine(true))
			detail := ""
			if d.Kind == db.ChangeUpdate {
				var parts []string
				for _, col := range d.Changed {
					parts = append(parts, r.Columns[col]+": "+x.valueText(d.Target[col], col)+" → "+x.valueText(d.Source[col], col))
				}
				detail = strings.Join(parts, "   ")
			} else {
				var rest []int
				for col := range r.Columns {
					if !slices.Contains(r.Key, col) {
						rest = append(rest, col)
					}
				}
				detail = x.cellsText(row, rest)
			}
			ui.Text(detail).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Grow(1), style.Shrink(1))
		})
	}).Style(style.MaxHeight(320), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(widgets.RadiusMedium))
	ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
		ui.Text("Make " + dst + " as " + src + ":")
		syncOpt := func(sig *ui.Signal[bool], label string, count int64, noneWhy string) {
			cb := ui.Checkbox(sig, label).Disabled(x.running).OnChange(func() {
				if count == 0 {
					sig.Set(false)
				}
			})
			widgets.Unavailable(cb, func() string {
				return widgets.When(count == 0 && !x.running.Get(), noneWhy)
			})
		}
		syncOpt(x.add, fmt.Sprintf("Add the %s rows only in %s", widgets.HumanCount(r.OnlyInSource), src), r.OnlyInSource, "No rows only in "+src)
		syncOpt(x.update, fmt.Sprintf("Update the %s changed rows", widgets.HumanCount(r.Changed)), r.Changed, "No changed rows")
		syncOpt(x.remove, fmt.Sprintf("Delete the %s rows only in %s", widgets.HumanCount(r.OnlyInTarget), dst), r.OnlyInTarget, "No rows only in "+dst)
	})
}

// cellsText writes the named columns of a row as name: value.
func (x *rowCompareDialog) cellsText(row []any, cols []int) string {
	parts := make([]string, len(cols))
	for i, col := range cols {
		parts[i] = x.result.Columns[col] + ": " + x.valueText(row[col], col)
	}
	return strings.Join(parts, "   ")
}

func (x *rowCompareDialog) valueText(v any, col int) string {
	switch {
	case v == nil:
		return "NULL"
	case x.masked[col]:
		return dataview.MaskedText
	}
	text := strings.ReplaceAll(db.Display(v), "\n", "↵")
	if len([]rune(text)) > 60 {
		text = string([]rune(text)[:60]) + "…"
	}
	return text
}
