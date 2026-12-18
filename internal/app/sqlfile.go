package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/redact"
	"dgopher/internal/safety"
	"dgopher/internal/sqlfile"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// sqlFileRun runs a file of SQL, as a database's dump, without an editor:
// it reads the file through once to say what it holds and ask what the
// safety policy asks, then again to run it, as it streams.
type sqlFileRun struct {
	open     *ui.Signal[bool]
	conn     *connection.Conn
	database string
	path     string
	// restore is what a restore writes into, "" for a plain run.
	restore string

	// What the first reading found.
	reading *ui.Signal[bool]
	fileSurvey
	// dangerousLines are fileSurvey's, cut once rather than every frame.
	dangerousLines []string

	stopOnError *ui.Signal[bool]
	oneTx       *ui.Signal[bool]

	running  *ui.Signal[bool]
	progress atomic.Int64 // bytes of the file read
	done     atomic.Int64 // statements run
	failures []string
	finished *ui.Signal[bool]
	cancel   context.CancelFunc
	err      *ui.Signal[string]
	ver      *ui.Signal[uint64] // bumped on survey/failure updates
	tick     *ui.Signal[uint64] // bumped every 200ms while reading/running
	dismiss  widgets.DismissGuard
}

func (x *sqlFileRun) bump() { x.ver.Set(x.ver.Peek() + 1) }

// openSQLFileRun asks for a file of SQL to run on a connection's database.
func (a *App) openSQLFileRun(cn *connection.Conn, database string) {
	widgets.ChoosePath(host.FileDialog(a), mygo.OpenDialogOptions{Title: "Run SQL File on " + cn.Config.Name,
		Filters: []mygo.FileFilter{{Name: "SQL files", Extensions: []string{"sql"}}, {Name: "All files", Extensions: []string{"*"}}}},
		func(path string) { a.Connect(cn, func() { a.startSQLFileRun(cn, database, path, "") }) })
}

// startSQLFileRun reads a file of SQL through, then shows what it holds
// and asks to run it; restore, when set, is what a restore writes into,
// and the run is asked for as that restore is.
func (a *App) startSQLFileRun(cn *connection.Conn, database, path, restore string) {
	x := &sqlFileRun{
		open:        ui.NewSignal(true),
		conn:        cn,
		database:    database,
		path:        path,
		restore:     restore,
		reading:     ui.NewSignal(true),
		stopOnError: ui.NewSignal(true),
		oneTx:       ui.NewSignal(false),
		running:     ui.NewSignal(false),
		finished:    ui.NewSignal(false),
		err:         ui.NewSignal(""),
		ver:         ui.NewSignal[uint64](0),
		tick:        ui.NewSignal[uint64](0),
		fileSurvey:  fileSurvey{FileSurvey: safety.FileSurvey{Verbs: map[string]int{}}},
	}
	a.dialogSlots.sqlFile.Set(x)
	ctx, cancel := context.WithCancel(context.Background())
	x.cancel = cancel
	cfg := cn.Config
	signer := a.StorageSigner(cn)
	host.BackgroundResetOnPanic(a, func() {
		x.reading.Set(false)
		x.cancel = nil
	}, func() func() {
		defer cancel()
		sum, err := surveySQLFile(ctx, &cfg, signer, path, &x.progress)
		return func() {
			untouched := !x.dismiss.Edited([2]bool{x.stopOnError.Peek(), x.oneTx.Peek()})
			defer func() {
				if untouched {
					x.dismiss.Used() // what reading the file sets is the dialog's
				}
			}()
			x.cancel = nil
			if err != nil {
				x.err.Set(err.Error())
				x.reading.Set(false)
				return
			}
			x.fileSurvey = sum
			x.dangerousLines = sum.cutDangerousLines()
			// All or nothing where it can be: safer, and on SQLite, which
			// syncs each statement it commits, far faster.
			x.oneTx.Set(cfg.Engine.TransactionalDDL() && !x.TxControl)
			x.bump()
			x.reading.Set(false)
		}
	})
}

// fileSurvey is what a file of SQL holds, as the safety policy reads it,
// with the size and time of the file read, which a run checks.
type fileSurvey struct {
	size    int64
	modTime time.Time
	safety.FileSurvey
}

// surveySQLFile reads the file at path through (safety.SurveyFile).
func surveySQLFile(ctx context.Context, cfg *db.Config, signer func(string) (string, db.Environment, bool), path string, progress *atomic.Int64) (fileSurvey, error) {
	sum := fileSurvey{FileSurvey: safety.FileSurvey{Verbs: map[string]int{}}}
	f, err := os.Open(path)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return sum, err
	}
	sum.size, sum.modTime = info.Size(), info.ModTime()
	sum.FileSurvey, err = safety.SurveyFile(ctx, cfg, signer, f, progress)
	return sum, err
}

// cutDangerousLines are the survey's destructive statements as the dialog
// names them, each on a line.
func (s *fileSurvey) cutDangerousLines() []string {
	return lists.Map(s.Dangerous, func(d safety.FileStatement) string {
		return fmt.Sprintf("line %d: %s", d.Line, widgets.OneLine(d.SQL, 100))
	})
}

func (x *sqlFileRun) view(a *App) *ui.Signal[bool] {
	c := ui.Current()
	var stopTick func()
	stop := func() {
		if stopTick != nil {
			stopTick()
			stopTick = nil
		}
	}
	var scheduleTick func()
	scheduleTick = func() {
		stop()
		if !x.reading.Peek() && !x.running.Peek() {
			return
		}
		stopTick = c.After(200*time.Millisecond, func() {
			stopTick = nil
			x.tick.Set(x.tick.Peek() + 1)
			scheduleTick()
		})
	}
	ui.Watch(func() bool { return x.reading.Get() || x.running.Get() }, func(active, _ bool) {
		if active {
			scheduleTick()
		} else {
			stop()
		}
	})
	ui.Watch(x.oneTx.Get, func(on, prev bool) {
		if on && !prev {
			x.stopOnError.Set(true)
		}
	})
	ui.OnCleanup(stop)

	widgets.EnvModal(x.open, &x.conn.Config, widgets.DialogMedium, func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Run " + filepath.Base(x.path) + " on " + x.conn.Config.Name)
			ui.Text(x.path).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true)).TruncateStart()
			ui.Show(x.reading, func() {
				ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
					ui.Text(func() string {
						_ = x.tick.Get()
						return "Reading the file: " + widgets.HumanBytes(x.progress.Load())
					}).Style(style.TextColor(widgets.MutedColor()))
				})
			}, func() {
				ui.DynamicOn(x.ver.Get, func(uint64) {
					if x.Statements > 0 {
						x.sqlFileSummary()
					}
				})
			})
			ui.Show(func() bool { return x.running.Get() || x.finished.Get() }, func() {
				ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
					ui.Text(func() string {
						_ = x.tick.Get()
						_ = x.running.Get()
						_ = x.finished.Get()
						pct := 0.0
						if x.size > 0 {
							pct = float64(x.progress.Load()) / float64(x.size) * 100
						}
						return fmt.Sprintf("%d of %d statements run (%.0f%% of the file)", x.done.Load(), x.Statements, pct)
					}).Style(style.TextColor(widgets.MutedColor()))
				})
			})
			ui.DynamicOn(x.ver.Get, func(uint64) {
				for _, f := range x.failures {
					widgets.FormError(f).Selectable()
				}
			})
			ui.Show(func() bool { return x.err.Get() != "" }, func() {
				widgets.FormError(x.err).Selectable()
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Spacer()
				busy := func() bool { return x.running.Get() || x.reading.Get() }
				widgets.DismissButton(busy, x.finished, func() {
					if x.cancel != nil {
						x.cancel()
					}
				}, func() {
					x.dismiss.AllowClose()
					x.open.Set(false)
				})
				ui.Show(func() bool { return !x.finished.Get() }, func() {
					why := func() string {
						_ = x.ver.Get()
						return cmp.Or(
							widgets.When(x.reading.Get(), "The file is being read"),
							widgets.When(x.running.Get(), "The file is running"),
							widgets.When(x.err.Get() != "", "The file could not be read"),
							widgets.When(x.Statements == 0, "The file has no statement"),
						)
					}
					ui.Show(func() bool {
						_ = x.ver.Get()
						return len(x.Dangerous) > 0
					}, func() {
						run := widgets.Appear(widgets.DangerButton("Run", "").Key("run"))
						widgets.OnClick(run, why, func() { a.confirmSQLFile(x) })
					}, func() {
						run := widgets.Appear(ui.PrimaryButton("Run").Key("run"))
						widgets.OnClick(run, why, func() { a.confirmSQLFile(x) })
					})
				})
			})
		})
	})
	x.dismiss.Keep(x.open, func() any { return [2]bool{x.stopOnError.Peek(), x.oneTx.Peek()} }, x.running.Peek)
	return x.open
}

func (x *sqlFileRun) keepAlive() bool { return x.running.Peek() }

func (x *sqlFileRun) onClose(*App) {
	if x.cancel != nil {
		x.cancel()
	}
}

// sqlFileSummary says what the file holds, and how it will run.
func (x *sqlFileRun) sqlFileSummary() {
	verbs := make([]string, 0, len(x.Verbs))
	for v := range x.Verbs {
		verbs = append(verbs, v)
	}
	sort.Slice(verbs, func(i, j int) bool {
		return x.Verbs[verbs[i]] > x.Verbs[verbs[j]] || x.Verbs[verbs[i]] == x.Verbs[verbs[j]] && verbs[i] < verbs[j]
	})
	parts := lists.Map(verbs, func(v string) string { return fmt.Sprintf("%d %s", x.Verbs[v], v) })
	ui.Textf("%s in %s: %s.", widgets.Count(x.Statements, "statement"), widgets.HumanBytes(x.size), strings.Join(parts, ", ")).Style(widgets.FontSize(widgets.TextBody))
	if len(x.Dangerous) > 0 {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceXXS)), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.Radius(widgets.RadiusMedium), style.Background(widgets.TintNotice(style.Palette.Danger))).Children(func() {
			ui.Text("It destroys data:").Style(style.FontWeight(style.Bold), widgets.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Danger))
			for _, d := range x.dangerousLines {
				ui.Text(d).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), style.SingleLine(true))
			}
			if x.More > 0 {
				ui.Textf("and %d more", x.More).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			}
		})
	}
	ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
		stopCb := ui.Checkbox(x.stopOnError, "Stop at the first error").Disabled(func() bool {
			return x.running.Get() || x.finished.Get()
		}).OnChange(func() {
			if x.oneTx.Peek() {
				x.stopOnError.Set(true)
			}
		})
		widgets.Unavailable(stopCb, func() string {
			return widgets.When(x.oneTx.Get() && !x.running.Get() && !x.finished.Get(), "Running in one transaction always stops at the first error")
		})
		why := ""
		switch {
		case !x.conn.Config.Engine.TransactionalDDL():
			why = x.conn.Config.Engine.Label() + " cannot hold schema changes in a transaction."
		case x.TxControl:
			why = "The file begins and ends transactions of its own."
		}
		oneTxCb := ui.Checkbox(x.oneTx, "In one transaction: all or nothing").Disabled(func() bool {
			return x.running.Get() || x.finished.Get()
		}).OnChange(func() {
			if why != "" {
				x.oneTx.Set(false)
			}
		})
		widgets.Unavailable(oneTxCb, func() string {
			return widgets.When(why != "" && !x.running.Get() && !x.finished.Get(), why)
		})
		if why != "" {
			ui.Text(why).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		}
	})
}

// confirmSQLFile asks what the safety policy asked of the file's
// statements, once for them all, then runs it. On production, where the
// policy asks only of what writes, a file that writes asks for the
// connection's name: it then runs without asking again, however many
// writes it holds. The verdict each statement is checked against as it
// runs stays the survey's.
func (a *App) confirmSQLFile(x *sqlFileRun) {
	v := x.Verdict
	title, action := "Run "+filepath.Base(x.path)+"?", "Run"
	if x.restore != "" {
		rv := restoreVerdict(x.conn, x.restore)
		v.Confirm, v.Reasons = true, append(rv.Reasons, v.Reasons...)
		title, action = "Restore into "+x.restore+"?", "Restore"
	}
	if !v.Confirm {
		a.runSQLFile(x)
		return
	}
	if x.conn.Config.Env == db.Production {
		// The connection's name, which a production bucket's lists with it.
		v.TypeName, v.TypeWhat = true, ""
	}
	preview := fmt.Sprintf("%s of %s", widgets.Count(x.Statements, "statement"), filepath.Base(x.path))
	if len(x.Dangerous) > 0 {
		preview += ", among them:\n" + strings.Join(x.dangerousLines, "\n")
	}
	a.AskConfirm(x.conn, v, title, action, preview, func() { a.runSQLFile(x) })
}

// runSQLFile runs the file's statements as it reads them again, on a
// session of its own. Each is reviewed again: what the survey did not
// find, as the file changed since, stops it.
func (a *App) runSQLFile(x *sqlFileRun) {
	if x.running.Peek() || x.finished.Peek() || a.dialogSlots.sqlFile.Peek() != x {
		return // asked again, or closed while the run was being confirmed
	}
	if info, err := os.Stat(x.path); err != nil || info.Size() != x.size || !info.ModTime().Equal(x.modTime) {
		x.err.Set("The file changed since it was read: open it again to run it.")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	x.cancel = cancel
	x.failures = nil
	x.err.Set("")
	x.running.Set(true)
	x.bump()
	x.dismiss.Used()
	x.done.Store(0)
	x.progress.Store(0)
	cn := x.conn
	run := &sqlFileJob{
		x: x, cfg: cn.Config, database: x.database,
		approved: x.Verdict, stopOnError: x.stopOnError.Peek(), oneTx: x.oneTx.Peek(),
		signer: a.StorageSigner(cn),
		path:   x.path, hash: x.Hash,
		pool:   cn.DB(),
		loaded: map[string]int64{},
	}
	cfg, path := run.cfg, run.path
	started := time.Now()
	job := fmt.Sprintf("Running %s on %s: stopping it keeps what ran so far, and rolls back a transaction the file left open.", filepath.Base(path), cfg.Name)
	if run.oneTx {
		job = fmt.Sprintf("Running %s on %s in one transaction: stopping it rolls it back, and nothing of the file stays.", filepath.Base(path), cfg.Name)
	}
	stopped := func() {
		x.cancel = nil
		x.err.Set("The file stopped on an internal error.")
		x.running.Set(false)
		x.finished.Set(true)
	}
	host.RunJob(a, cn, job, cancel, stopped, func() func() {
		defer cancel()
		err := a.executeSQLFile(ctx, run)
		if err != nil && run.oneTx {
			err = fmt.Errorf("%w: the transaction was rolled back, and nothing of the file stays", err)
		}
		failures := run.failures
		ev := audit.Event{Kind: audit.KindScript, Database: run.database, Statement: path, Rows: run.loaded["INSERT"] + run.loaded["COPY"],
			Detail: fmt.Sprintf("ran the file %s (sha256 %s): %d statements, %d failed", path, run.hash, x.done.Load(), len(failures)), Err: err}
		a.Record(&cfg, ev)
		return func() {
			x.cancel = nil
			x.failures = failures
			title := "SQL file finished"
			if err != nil {
				x.err.Set(widgets.ErrorText(err))
				title = "SQL file failed"
			} else if len(failures) > 0 {
				title = fmt.Sprintf("SQL file finished with %d errors", len(failures))
			}
			x.bump()
			x.running.Set(false)
			x.finished.Set(true)
			cn.ForgetCatalog()
			a.Notify(host.Notice{Started: started, Title: title, Body: filepath.Base(path) + " on " + cfg.Name})
		}
	})
}

// sqlFileJob is a run of a SQL file, off the main thread: what it was
// agreed to, and what it found as it went.
type sqlFileJob struct {
	x                  *sqlFileRun
	cfg                db.Config
	database           string
	approved           safety.Verdict
	stopOnError, oneTx bool
	signer             func(url string) (string, db.Environment, bool)
	path, hash         string
	pool               *db.DB

	failures []string
	// loaded counts the rows each loading verb wrote.
	loaded map[string]int64
}

// executeSQLFile runs the file's statements in turn on a session of its
// own.
func (a *App) executeSQLFile(ctx context.Context, run *sqlFileJob) (err error) {
	x, cfg, database, path := run.x, run.cfg, run.database, run.path
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sess, err := connection.OpenSession(ctx, run.pool, database)
	if err != nil {
		return err
	}
	defer sess.Close()
	if sess.Tx() != db.TxNone {
		return errors.New("a transaction is open on this database: commit or roll it back first")
	}
	// The statement that began the transaction the file holds open,
	// by its line, 0 for none.
	var begun int
	var opener string
	// However the file ends, a transaction it leaves open is rolled
	// back here, said and audited, not by closing the session.
	defer func() {
		if sess.OwnsTx() {
			err = a.rollBackFile(sess, cfg, database, path, begun, opener, err)
		}
	}()
	if run.oneTx {
		if err := sess.Begin(ctx); err != nil {
			return err
		}
	}
	r := sqlfile.NewReader(f, db.LexDialect(cfg.Engine))
	for {
		st, err := r.Next()
		x.progress.Store(r.Read())
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		an := safety.Analyze(&cfg, []string{st.SQL})
		w := safety.ReviewSQL(&cfg, an)
		w.Add(safety.ReviewStorageWrites(&cfg, an, run.signer))
		if !run.approved.Covers(w) {
			return fmt.Errorf("line %d asks for what was not agreed to: the file changed since it was read", st.Line)
		}
		start := time.Now()
		var n int64
		if st.Copy {
			n, err = sess.CopyFrom(ctx, st.SQL, r.Data())
		} else {
			n, err = sess.Exec(ctx, st.SQL)
		}
		verb := an[0].Analysis.Verb
		if !run.oneTx {
			switch open := sess.OwnsTx(); {
			case !open:
				begun = 0
			case begun == 0:
				begun, opener = st.Line, verb
			}
		}
		// The rows a dump loads are counted below; what else ran is
		// recorded as from an editor.
		loads := verb == "INSERT" || verb == "COPY"
		if loads && err == nil {
			run.loaded[verb] += max(n, 0)
		}
		if !loads || err != nil {
			a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Database: database, Sent: st.SQL, Rows: n, Took: time.Since(start), Err: err})
		}
		if err != nil {
			run.failures = append(run.failures, fmt.Sprintf("Line %d: %s\n%s", st.Line, redact.Error(err.Error(), st.SQL), widgets.OneLine(redact.Secrets(st.SQL), 160)))
			if ctx.Err() != nil {
				return errors.New("cancelled")
			}
			if run.stopOnError {
				return errors.New("stopped at the first error")
			}
			if errors.Is(err, db.ErrSessionReset) || errors.Is(err, db.ErrTxLost) {
				return errors.New("stopped where the connection was lost: the rest of the file would run on a new connection, without what the file had set on the lost one or the transaction it had open")
			}
			continue
		}
		x.done.Add(1)
		if err := ctx.Err(); err != nil {
			return errors.New("cancelled")
		}
	}
	if run.oneTx {
		return sess.Commit(ctx)
	}
	return nil
}

// rollBackFile rolls back, and audits, the transaction a file of SQL left
// open on its session: one the file began at line begun with the verb
// opener, or, with begun 0, the one transaction the app ran the file in.
// It returns the run's error, err, with what became of a transaction the
// file began, which fails a file that ended without committing it.
func (a *App) rollBackFile(sess *db.Session, cfg db.Config, database, path string, begun int, opener string, err error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	rerr := sess.Rollback(ctx)
	ev := audit.Event{Kind: audit.KindStatement, Database: database, Statement: "ROLLBACK", DurationMS: time.Since(start).Milliseconds(),
		Detail: "Run SQL File: " + path + " did not finish its one transaction", Err: rerr}
	if begun > 0 {
		ev.Detail = fmt.Sprintf("Run SQL File: %s left the transaction begun at line %d open", path, begun)
	}
	a.Record(&cfg, ev)
	if begun == 0 {
		// The caller says the one transaction was rolled back: closing the
		// session ends it, should this ROLLBACK have failed.
		if err == nil {
			err = errors.New("the transaction did not commit")
		}
		return err
	}
	what := "the transaction begun"
	if begin := safety.BeginStatement(opener); begin != "" {
		what = begin
	}
	msg := fmt.Sprintf("%s at line %d was never committed; its changes were rolled back", what, begun)
	if rerr != nil {
		msg = fmt.Sprintf("%s at line %d was never committed, and rolling it back failed (%v): closing the file's session ends it", what, begun, rerr)
	}
	if err == nil {
		return errors.New(msg)
	}
	return fmt.Errorf("%w: %s", err, msg)
}
