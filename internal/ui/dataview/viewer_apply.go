package dataview

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
)

// applyStep, set by tests, runs in the apply before each statement
// ("statement", its index) and before the commit ("finish").
var applyStep func(stage string, i int)

// stopApply stops the apply before its next change. A statement sent
// runs to its end: cut short inside the user's transaction, SQLite would
// roll back the whole transaction, and MySQL might drop the connection.
func (v *Viewer) stopApply() { v.applyStopped.Store(true) }

// reworded is an error told in the grid's words, keeping it as the source.
type reworded struct {
	text string
	err  error
}

func (e reworded) Error() string { return e.text }
func (e reworded) Unwrap() error { return e.err }

// apply runs the statements in one transaction, and shows and audits them
// as shown has them. On a connection in manual commit, the transaction
// stays open for the user to commit.
func (v *Viewer) apply(stmts, shown []db.Statement) {
	if v.released {
		return
	}
	if why := v.sessionBusy(); why != "" {
		v.a.ShowError("The changes were not applied", why)
		return
	}
	v.applying = true
	manual := v.source.Conn.Config.ManualCommit()
	sess, pool, database, cfg := v.source.Session(), v.source.Conn.DB(), v.source.Database, v.source.Conn.Config
	var adopt func(*db.Session) bool
	if sess == nil && v.source.AdoptSession != nil {
		adopt = v.source.AdoptSession()
	}
	engine := cfg.Engine.Label()
	owner := ""
	if v.source.TxOwner != nil {
		if name, inside := v.source.TxOwner(); inside {
			owner = name // not one kept from an earlier transaction
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	v.applyCancel = cancel
	v.applyStopped.Store(false)
	v.applyStarted.Set(v.a.Now())
	v.bump()
	job := fmt.Sprintf("Applying %s to %s on %s: stopping it rolls them back, and nothing of it stays.", widgets.Count(len(stmts), "change"), v.TableName(), cfg.Name)
	finishJob := v.a.StartJob(v.source.Conn, job, v.stopApply)
	go func() {
		defer host.RecoverBackground(v.a.Post, v.a.ShowReport, func() {
			v.applying = false
			v.applyStarted.Set(time.Time{})
			v.bump()
		})
		defer finishJob()
		defer cancel()
		var err error
		if sess == nil {
			if sess, err = connection.OpenSession(ctx, pool, database); err != nil {
				v.a.Post(func() {
					v.applying = false
					v.applyStarted.Set(time.Time{})
					v.bump()
					if v.released {
						return
					}
					v.a.ShowReport(v.applyFailure("Could not apply the changes", err))
				})
				return
			}
			if adopt != nil && !adopt(sess) {
				v.a.Post(func() {
					v.applying = false
					v.applyStarted.Set(time.Time{})
					v.bump()
				})
				return
			}
		}
		var logged []connection.TxStatement
		res, err := db.ApplyBatch(ctx, sess, stmts, db.ApplyOptions{
			UserSession:  true,
			ManualCommit: manual,
			Stop: func(i int) bool {
				if applyStep != nil {
					stage := "statement"
					if i == len(stmts) {
						stage = "finish"
					}
					applyStep(stage, i)
				}
				return v.applyStopped.Load()
			},
			Ran: func(i int, n int64, start time.Time, took time.Duration, err error) {
				v.a.RecordRun(cfg, audit.KindEdit, database, shown[i].Preview(), n, took, err)
				// A preview, its values inlined for reading: not to be run as it is.
				ran := connection.TxStatement{At: start, SQL: shown[i].Preview(), Rows: n, Writes: true, Took: took, Partial: true}
				if err != nil {
					ran.Err = err.Error()
				}
				logged = append(logged, ran)
			},
			WrongRows: func(i int, n int64) error {
				return fmt.Errorf("%s\nchanged %d rows instead of %d: nothing was applied", shown[i].Preview(), n, stmts[i].Want)
			},
		})
		if errors.Is(err, db.ErrNoSavepoints) {
			_, inside := host.SessionTx(sess)
			err = reworded{noSavepointsText(engine, owner, inside != db.TxNone), err}
		}
		outcome := audit.Event{Kind: audit.KindEdit, Database: database, Detail: fmt.Sprintf("%d grid changes ", len(stmts))}
		switch {
		case res.RollbackFailed:
			outcome.Detail += "failed, and so did their rollback"
			outcome.Err = err
		case errors.Is(err, db.ErrApplyStopped):
			outcome.Detail += "stopped, rolled back"
		case err != nil:
			outcome.Detail += "rolled back"
			outcome.Err = err
		case res.Committed:
			outcome.Detail += "committed"
		default:
			outcome.Detail += "applied in an open transaction, not committed yet"
		}
		v.a.Record(&cfg, outcome)
		own, inside := host.SessionTx(sess)
		if err != nil && !res.RollbackFailed {
			logged = nil // rolled back, to the savepoint or with the batch's own transaction
		}
		v.a.Post(func() {
			v.applying = false
			v.applyStarted.Set(time.Time{})
			if v.released {
				return
			}
			if v.source.Logged != nil && len(logged) > 0 {
				v.source.Logged(logged, cmp.Or(own, inside))
			}
			v.source.TxChanged(own, inside)
			// A lost connection took what the session had set with it, as
			// a refusal says (noteReset); the owner reads its schema
			// without taking the refusal.
			if res.SessionReset && v.source.SessionReset != nil {
				v.source.SessionReset()
			}
			then := v.afterApply
			v.afterApply = nil
			if err != nil {
				v.bump()
				if errors.Is(err, db.ErrApplyStopped) && !res.RollbackFailed {
					v.a.Toast(fmt.Sprintf("Stopped: none of the %s were applied (rolled back).", widgets.Count(len(stmts), "change")), "", nil)
				} else {
					v.a.ShowReport(v.applyFailure("The changes were not applied", err))
				}
				if v.reloadAgain {
					v.reloadAgain = false
					v.RequestReload()
				}
				return
			}
			v.grid.edits.clear()
			v.grid.bumpRows()
			v.grid.bumpEdit()
			v.bump()
			if then == nil {
				then = v.reload
			}
			then()
		})
	}()
}

// applyFailure reports a failed apply, offering to review and apply the
// changes, still pending, again.
func (v *Viewer) applyFailure(title string, err error) widgets.ErrorReport {
	r := widgets.ErrorReportOf(title, err)
	r.Actions = []widgets.ErrorAction{{Label: "Retry", Run: v.reviewChanges}}
	return r
}
