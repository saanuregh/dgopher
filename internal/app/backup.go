package app

import (
	"cmp"
	"context"
	"path/filepath"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// backupDialog backs up a database of a connection, or restores one.
type backupDialog struct {
	open     *ui.Signal[bool]
	conn     *connection.Conn
	database string // PostgreSQL's database, MySQL's schema; "" for the connection's
	restore  bool

	format  *ui.Signal[int] // an index of the engine's BackupFormats
	content *ui.Signal[int] // a db.BackupContent
	path    *ui.Signal[string]
	clean   *ui.Signal[bool] // a restore drops what it makes first

	running  *ui.Signal[bool]
	cancel   context.CancelFunc
	lines    []string // the tool's progress, the latest last
	linesVer *ui.Signal[uint64]
	err      *ui.Signal[string]
	done     *ui.Signal[bool]
	dismiss  widgets.DismissGuard
}

func (b *backupDialog) keepAlive() bool { return b.running.Get() }

// inputs are what the user chose in the dialog (DismissGuard).
func (b *backupDialog) inputs() any {
	return struct {
		format, content int
		path            string
		clean           bool
	}{b.format.Peek(), b.content.Peek(), b.path.Peek(), b.clean.Peek()}
}

// backupSupported says whether a connection's databases are backed up by
// the app.
func backupSupported(e db.Engine) bool {
	formats, _ := backupRules(e)
	return len(formats) > 0
}

// backupRules are the forms an engine's databases are backed up in, and
// what the dialog asks of them: none for an engine without SQL rules.
func backupRules(e db.Engine) ([]db.BackupFormat, db.BackupChoices) {
	if r, ok := db.SQL(e); ok {
		return r.BackupFormats(), r.BackupChoices()
	}
	return nil, db.BackupChoices{}
}

func (a *App) openBackup(cn *connection.Conn, database string, restore bool) {
	if restore && cn.Config.ReadOnly {
		a.ShowError("Not restored", cn.Config.Name+" is read-only.")
		return
	}
	a.dialogSlots.backup.Set(&backupDialog{
		open:     ui.NewSignal(true),
		conn:     cn,
		database: database,
		restore:  restore,
		format:   ui.NewSignal(0),
		content:  ui.NewSignal(0),
		path:     ui.NewSignal(""),
		clean:    ui.NewSignal(false),
		running:  ui.NewSignal(false),
		linesVer: ui.NewSignal[uint64](0),
		err:      ui.NewSignal(""),
		done:     ui.NewSignal(false),
	})
}

// what names the database the dialog works on.
func (b *backupDialog) what() string {
	name := cmp.Or(b.database, b.conn.Config.Database)
	if b.conn.Config.Engine.IsFile() || name == "" {
		return b.conn.Config.Name
	}
	return name + " of " + b.conn.Config.Name
}

// choosePath asks where the backup goes, or which one to restore.
func (a *App) choosePath(b *backupDialog) {
	e := b.conn.Config.Engine
	formats, choices := backupRules(e)
	folder := choices.Folder
	format := formats[b.format.Peek()]
	name := strings.NewReplacer("/", "_", " ", "_").Replace(b.what()) + "-" + time.Now().Format("20060102-1504")
	switch format {
	case db.BackupArchive:
		name += ".dump"
	case db.BackupSQL:
		name += ".sql"
	case db.BackupCopy:
		name += filepath.Ext(b.conn.Config.Database)
	case db.BackupBacpac:
		name += ".bacpac"
	}
	chosen := func(path string) {
		b.path.Set(path)
		b.err.Set("")
	}
	if b.restore || folder {
		widgets.ChoosePath(host.FileDialog(a), mygo.OpenDialogOptions{Title: "Choose the Backup", Directory: folder, CreateDirectories: folder && !b.restore}, func(path string) {
			if folder && !b.restore {
				path = filepath.Join(path, name) // EXPORT DATABASE makes the folder
			}
			chosen(path)
		})
		return
	}
	widgets.ChooseSavePath(host.FileDialog(a), mygo.SaveDialogOptions{Title: "Back Up " + b.what(), DefaultPath: name}, chosen)
}

// restoreVerdict is what every restore into what asks, as it writes:
// always asked, the connection's name typed on production.
func restoreVerdict(cn *connection.Conn, what string) safety.Verdict {
	return safety.Verdict{Confirm: true, Reasons: []string{"Restoring writes the backup's tables and rows into " + what + "."},
		TypeName: cn.Config.Env == db.Production}
}

// agreedDuringJob asks, from a job, about a planned run's Warning, and
// waits for the answer: false when declined or stopped.
func (a *App) agreedDuringJob(ctx context.Context, cn *connection.Conn, tool db.ToolRun, title, action string) bool {
	answer := make(chan bool, 1)
	var req *widgets.ConfirmRequest // main thread only
	a.Post(func() {
		if ctx.Err() != nil {
			return
		}
		r := a.AskConfirm(cn, safety.Verdict{Confirm: true, Reasons: []string{tool.Warning}}, title, action, tool.Shown(), func() { answer <- true })
		r.OnCancel = func() { answer <- false }
		req = r
	})
	select {
	case ok := <-answer:
		return ok
	case <-ctx.Done():
		a.Post(func() { a.dismissConfirm(req) })
		return false
	}
}

// openTxRestoreError reports why restoring into cn cannot start while an
// open transaction would be rolled back by the sessions the restore ends,
// or "" when none blocks it.
func (a *App) openTxRestoreError(cn *connection.Conn, choices db.BackupChoices) string {
	if !choices.RestoreEndsSessions {
		return ""
	}
	if txs := a.openTxTabs(cn); len(txs) > 0 {
		return "A transaction is open in " + txs[0].Title() + ", which the restore would roll back with the other sessions it ends: commit it or roll it back, then restore."
	}
	return ""
}

// startBackup backs up as the dialog says, or restores, once agreed.
func (a *App) startBackup(b *backupDialog) {
	cn := b.conn
	cfg := cn.Config
	formats, choices := backupRules(cfg.Engine)
	path := b.path.Peek()
	if b.restore && !choices.Folder && !choices.RestoresByPlan && !db.IsArchive(path) {
		// A SQL file restores as any SQL file runs, asked once, as any
		// restore is, once read through.
		b.dismiss.AllowClose()
		b.open.Set(false)
		a.startSQLFileRun(cn, b.database, path, b.what())
		return
	}
	job := backupJob{
		cn: cn, cfg: cfg, choices: choices,
		poolOf: cn.PoolFor(b.database),
		base:   cn.DB(),
		opts:   db.BackupOptions{Format: formats[b.format.Peek()], Content: db.BackupContent(b.content.Peek()), Database: b.database, Path: path},
	}
	if !b.restore {
		a.runBackup(b, job, nil)
		return
	}
	// A transaction the restore would end is never rolled back unasked.
	if err := a.openTxRestoreError(cn, choices); err != "" {
		b.err.Set(err)
		return
	}
	// A restore writes: always asked, the connection's name typed on
	// production, and refused where the policy refuses writes.
	v := restoreVerdict(cn, b.what())
	if b.clean.Peek() {
		v.Reasons = append(v.Reasons, "Drop objects first: what the backup holds is dropped from "+b.what()+" before it is made again.")
	}
	title := "Restore into " + b.what() + "?"
	if !choices.Folder {
		a.AskConfirm(cn, v, title, "Restore", path, func() { a.runBackup(b, job, nil) })
		return
	}
	a.planFolderRestore(b, job, v, title)
}

// backupJob is what a backup or a restore runs with, read on the main
// thread.
type backupJob struct {
	cn      *connection.Conn
	cfg     db.Config
	choices db.BackupChoices
	poolOf  func(ctx context.Context) (*db.DB, error)
	base    *db.DB
	opts    db.BackupOptions
}

// runBackup runs the backup or the restore b asks for. planned is a
// restore planned before it was asked, as DuckDB's is.
func (a *App) runBackup(b *backupDialog, setup backupJob, planned *db.ToolRun) {
	cn, cfg, choices, poolOf, base, opts := setup.cn, setup.cfg, setup.choices, setup.poolOf, setup.base, setup.opts
	if b.restore {
		if err := a.openTxRestoreError(cn, choices); err != "" {
			b.err.Set(err)
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.running.Set(true)
	b.cancel = cancel
	b.err.Set("")
	b.lines = nil
	b.linesVer.Set(b.linesVer.Peek() + 1)
	b.done.Set(false)
	b.dismiss.Used()
	started := time.Now()
	restore, path, clean, database, what := b.restore, b.path.Peek(), b.clean.Peek(), b.database, b.what()
	job := "Backing up " + b.what() + ": stopping it leaves the backup unfinished."
	switch {
	case restore && choices.RestoreKeepsPart:
		job = "Restoring " + filepath.Base(path) + " into " + b.what() + ": stopping it, or an error, keeps what was restored so far."
	case restore:
		job = "Restoring " + filepath.Base(path) + " into " + b.what() + ": stopping it rolls it back, and nothing of the backup stays."
	}
	stopped := func() {
		b.running.Set(false)
		b.cancel = nil
		b.err.Set("It stopped on an internal error.")
	}
	// Stopped, the run's After steps still run, which a disconnect or a
	// quit waits for.
	finish := a.startJobWaiting(cn, job, cancel, db.AfterStepsWait)
	host.BackgroundResetOnPanic(a, stopped, func() func() {
		defer finish()
		defer cancel()
		var tool db.ToolRun
		var err error
		switch {
		case planned != nil:
			tool = *planned
		case restore:
			tool, err = db.PlanRestore(ctx, base, database, path, clean)
		default:
			tool, err = db.PlanBackup(ctx, base, opts)
		}
		if err == nil && tool.Warning != "" {
			warnTitle, warnAction := "Back up "+what+"?", "Back Up"
			if restore {
				warnTitle, warnAction = "Restore into "+what+"?", "Restore"
			}
			if !a.agreedDuringJob(ctx, cn, tool, warnTitle, warnAction) {
				return func() {
					b.running.Set(false)
					b.cancel = nil
				}
			}
		}
		if err == nil {
			err = db.RunPlanned(ctx, tool, poolOf, func(line string) { a.Post(func() { b.addLine(line) }) })
		}
		kind, detail := audit.KindBackup, opts.Format.Label()+" to "+path
		if restore {
			kind, detail = audit.KindRestore, "from "+path
		}
		ev := audit.Event{Kind: kind, Database: database, Statement: tool.Shown(), Detail: detail, DurationMS: time.Since(started).Milliseconds(), Err: err}
		a.Record(&cfg, ev)
		return func() {
			b.running.Set(false)
			b.cancel = nil
			if err != nil {
				msg := err.Error()
				if restore && choices.RestoreKeepsPart {
					msg += "\n\nWhat was restored before the error stays in " + b.what() + "."
				}
				b.err.Set(msg)
				title := "Backup failed"
				if restore {
					title = "Restore failed"
				}
				a.Notify(host.Notice{Started: started, Title: title, Body: b.what()})
				return
			}
			b.done.Set(true)
			if restore {
				cn.ForgetCatalog()
				a.Notify(host.Notice{Started: started, Title: "Restored", Body: b.what()})
				a.Toast("Restored "+b.what(), "", nil)
				return
			}
			a.Notify(host.Notice{Started: started, Title: "Backed up", Body: b.what()})
			a.Toast("Backed up "+b.what()+" to "+filepath.Base(path), "", nil)
		}
	})
}

// planFolderRestore plans DuckDB's restore first, for the statements it
// runs on the connection to be reviewed as they will run, then asks.
func (a *App) planFolderRestore(b *backupDialog, setup backupJob, v safety.Verdict, title string) {
	cn, cfg, poolOf := setup.cn, setup.cfg, setup.poolOf
	ctx, cancel := context.WithCancel(context.Background())
	b.running.Set(true)
	b.cancel = cancel
	b.err.Set("")
	b.lines = nil
	b.linesVer.Set(b.linesVer.Peek() + 1)
	b.done.Set(false)
	b.dismiss.Used()
	path := b.path.Peek()
	host.BackgroundResetOnPanic(a, func() {
		b.running.Set(false)
		b.cancel = nil
	}, func() func() {
		defer cancel()
		d, err := poolOf(ctx)
		var tool db.ToolRun
		if err == nil {
			tool, err = db.PlanRestore(ctx, d, "", path, false)
		}
		return func() {
			b.running.Set(false)
			b.cancel = nil
			if a.dialogSlots.backup.Peek() != b || !b.open.Peek() {
				return // closed meanwhile
			}
			if err != nil {
				b.err.Set(err.Error())
				return
			}
			v2 := safety.ReviewSQL(&cfg, safety.Analyze(&cfg, tool.Statements))
			if v2.Blocked != "" {
				a.RecordBlocked(cn, v2.Blocked, tool.Shown())
				b.err.Set(v2.Blocked)
				return
			}
			v.Reasons = append(v2.Reasons, v.Reasons...)
			a.AskConfirm(cn, v, title, "Restore", path, func() { a.runBackup(b, setup, &tool) })
		}
	})
}

func (b *backupDialog) addLine(line string) {
	b.lines = append(b.lines, line)
	if len(b.lines) > 200 {
		b.lines = b.lines[len(b.lines)-200:]
	}
	b.linesVer.Set(b.linesVer.Peek() + 1)
}

func (b *backupDialog) view(a *App) *ui.Signal[bool] {
	e := b.conn.Config.Engine
	formats, choices := backupRules(e)
	note := ""
	if r, ok := db.SQL(e); ok {
		note = r.BackupNote(b.restore)
	}
	if d := b.conn.DB(); !b.restore && d != nil && db.MysqldumpChecksCAOnly(d) {
		note += " Through the tunnel or proxy, verify-full checks the server's certificate against the CA file only, not the server's name, which mysqldump cannot be told."
	}
	widgets.EnvModal(b.open, &b.conn.Config, widgets.DialogMedium, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			title := "Back Up " + b.what()
			if b.restore {
				title = "Restore into " + b.what()
			}
			widgets.DialogTitle(title)
			ui.Form(func() {
				if !b.restore {
					if len(formats) > 1 {
						labels := lists.Map(formats, db.BackupFormat.Label)
						ui.Field("Format", func() {
							ui.Segmented(b.format, labels...).Label("Format").Disabled(b.running)
						})
					}
					if choices.Content {
						ui.Field("Keep", func() {
							ui.Segmented(b.content, "Schema and Data", "Schema Only", "Data Only").Label("Keep").Disabled(b.running)
						})
					}
				} else if choices.Clean {
					ui.Field("", func() {
						ui.Checkbox(b.clean, "Drop what the backup makes before making it").Disabled(b.running)
					}).Description("A pg_dump archive restores in one transaction with pg_restore; a SQL file runs as Run SQL File runs it.")
				}
				isOnServer := func() bool {
					fmtIdx := b.format.Get()
					return b.restore && choices.RestoreOnServer || !b.restore && fmtIdx < len(formats) && formats[fmtIdx].OnServer()
				}
				ui.DynamicOn(func() string {
					switch {
					case choices.Folder:
						return "Folder"
					case isOnServer():
						return "File on the server"
					}
					return "File"
				}, func(label string) {
					ui.Field(label, func() {
						ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
							ui.TextInput(b.path).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), s.Grow(1)).Label(label).Disabled(b.running).AutoFocus()
							ui.Show(func() bool { return !isOnServer() }, func() {
								widgets.OnClick(ui.Button("Choose…"), func() string {
									return widgets.When(b.running.Get(), "The work is running")
								}, func() { a.choosePath(b) })
							})
						})
					}).Description(note)
				})
			})
			ui.Show(func() bool {
				b.linesVer.Get()
				return len(b.lines) > 0
			}, func() {
				ui.ScrollView().Style(s.MaxHeight(160), s.Radius(widgets.RadiusMedium), s.Background(widgets.EditorBgColor())).Children(func() {
					ui.Text(func() string {
						b.linesVer.Get()
						return strings.Join(b.lines, "\n")
					}).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD))).Selectable()
				})
			})
			ui.DynamicOn(b.err.Get, func(msg string) {
				if msg != "" {
					widgets.FormError(msg).Selectable()
				}
			})
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Spacer()
				widgets.DismissButton(b.running, b.done, func() {
					if b.cancel != nil {
						b.cancel()
					}
				}, func() { b.open.Set(false) })
				action := "Back Up"
				if b.restore {
					action = "Restore…"
				}
				ui.Show(func() bool { return !b.done.Get() }, func() {
					widgets.OnClick(widgets.Appear(ui.PrimaryButton(action).Key("start")), func() string {
						return cmp.Or(
							widgets.When(b.running.Get(), "The work is running"),
							widgets.When(strings.TrimSpace(b.path.Get()) == "", "Choose a file first"),
						)
					}, func() { a.startBackup(b) })
				})
			})
		})
	})
	b.dismiss.Keep(b.open, b.inputs, b.running.Peek)
	return b.open
}

func (b *backupDialog) onClose(*App) {
	if b.cancel != nil {
		b.cancel()
	}
}

// backupTarget is the database a navigator node backs up: a PostgreSQL
// database's, or a MySQL schema, which is a database.
func backupTarget(cn *connection.Conn, n navNode) (string, bool) {
	scope := db.BackupScopeNone
	if r, ok := db.SQL(cn.Config.Engine); ok {
		scope = r.BackupScope()
	}
	switch {
	case scope == db.BackupScopeDatabase && n.kind == nodeDatabase:
		return n.database, true
	case scope == db.BackupScopeSchema && n.kind == nodeSchema:
		return n.schema, true
	}
	return "", false
}
