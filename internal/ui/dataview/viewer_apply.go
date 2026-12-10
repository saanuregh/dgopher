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
	"dgopher/internal/ui/widgets"
)

// applyStep, set by tests, runs in the apply before each statement
// ("statement", its index) and before the commit ("finish").
var applyStep func(stage string, i int)

// stopApply stops the apply before its next change. A statement sent
// runs to its end: cut short inside the user's transaction, SQLite would
// roll back the whole transaction, and MySQL might drop the connection.
func (v *Viewer) stopApply() { v.applyStopped.Store(true) }

// errApplyStopped is an apply stopped by the user.
var errApplyStopped = errors.New("stopped")

// apply runs the statements in one transaction, and shows and audits them
// as shown has them. On a connection in manual commit, the transaction
// stays open for the user to commit.
func (v *Viewer) apply(stmts, shown []db.Statement) {
	if why := v.sessionBusy(); why != "" {
		v.a.ShowError("The changes were not applied", why)
		return
	}
	v.applying = true
	manual := v.source.Conn.Config.ManualCommit()
	sess, pool, database, cfg := v.source.Session(), v.source.Conn.DB(), v.source.Database, v.source.Conn.Config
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
	v.applyStarted = time.Now()
	job := fmt.Sprintf("Applying %s to %s on %s: stopping it rolls them back, and nothing of it stays.", widgets.Count(len(stmts), "change"), v.TableName(), cfg.Name)
	finishJob := v.a.StartJob(v.source.Conn, job, v.stopApply)
	go func() {
		defer RecoverBackground(v.a.Post, v.a.ShowReport, func() { v.applying = false })
		defer finishJob()
		defer cancel()
		var err error
		if sess == nil {
			if sess, err = connection.OpenSession(ctx, pool, database); err != nil {
				v.a.Post(func() { v.applying = false; v.a.ShowReport(v.applyFailure("Could not apply the changes", err)) })
				return
			}
			v.source.AdoptSession(sess)
		}
		// MySQL's autocommit off, set on the session, holds its writes for
		// COMMIT as manual commit does: the edits' transaction stays open.
		manual := manual || sess.AutocommitOff()
		// In a transaction of our own, or, inside the user's, behind a
		// savepoint: a failed batch then leaves nothing behind either way.
		const savepoint = "dgopher_edits"
		ownTx := sess.Tx() == db.TxNone
		began, saved := false, false
		if ownTx {
			if err = sess.Begin(ctx); err == nil {
				began = true
			}
		} else if !cfg.Engine.Savepoints() {
			// Nothing is sent: SAVEPOINT would fail, and a failed change
			// would abort the transaction it ran in.
			_, inside := SessionTx(sess)
			err = errors.New(noSavepointsText(engine, owner, inside != db.TxNone))
		} else if _, err = sess.Exec(ctx, "SAVEPOINT "+savepoint); err == nil {
			saved = true
		} else {
			err = fmt.Errorf("a transaction is open and %s cannot nest the changes in it (%w): commit or roll it back first", engine, err)
		}
		var logged []connection.TxStatement
		for i := 0; err == nil && i < len(stmts); i++ {
			if applyStep != nil {
				applyStep("statement", i)
			}
			if v.applyStopped.Load() {
				err = errApplyStopped
				break
			}
			s := stmts[i]
			var n int64
			start := time.Now()
			n, err = sess.ExecChange(ctx, s.SQL, s.Args...)
			if err == nil && s.Want >= 0 && n >= 0 && n != s.Want {
				err = fmt.Errorf("%s\nchanged %d rows instead of %d: nothing was applied", shown[i].Preview(), n, s.Want)
			}
			took := time.Since(start)
			v.a.RecordRun(cfg, audit.KindEdit, database, shown[i].Preview(), n, took, err)
			// A preview, its values inlined for reading: not to be run as it is.
			ran := connection.TxStatement{At: start, SQL: shown[i].Preview(), Rows: n, Writes: true, Took: took, Partial: true}
			if err != nil {
				ran.Err = err.Error()
			}
			logged = append(logged, ran)
		}
		if applyStep != nil {
			applyStep("finish", len(stmts))
		}
		// Stopped, or the owner closing, after the last change: they roll
		// back, as before it. Past this, the end is not cut short.
		if err == nil && v.applyStopped.Load() {
			err = errApplyStopped
		}
		if err == nil {
			err = ctx.Err()
		}
		// A connection lost with the batch's transaction: the server rolled
		// it back. An undo would go to the connection made again and take
		// its one refusal (db.ErrSessionReset), which the user's next
		// statement must get instead.
		lost := errors.Is(err, db.ErrTxLost)
		// The rollback goes out on a context of its own: an owner that
		// closes stops the batch by ending ctx.
		undo, cancelUndo := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		// A COMMIT or RELEASE once sent is not cut short, by Stop, the owner
		// closing or a time limit: cut, its outcome would be unknown, and
		// no rollback would follow.
		finish := context.WithoutCancel(ctx)
		var undoErr error
		switch {
		case lost:
		case err != nil && began:
			undoErr = sess.Rollback(undo)
		case err != nil && saved:
			if _, undoErr = sess.Exec(undo, "ROLLBACK TO SAVEPOINT "+savepoint); undoErr == nil {
				_, undoErr = sess.Exec(undo, "RELEASE SAVEPOINT "+savepoint)
			}
		case saved:
			_, err = sess.Exec(finish, "RELEASE SAVEPOINT "+savepoint)
		case began && !manual:
			err = sess.Commit(finish)
		}
		cancelUndo()
		resetBy := errors.Join(err, undoErr)
		if errors.Is(undoErr, db.ErrTxLost) || errors.Is(undoErr, db.ErrSessionReset) {
			// The server rolled back as the connection went: the undo,
			// refused on the connection made again, had nothing left.
			undoErr = nil
		}
		if undoErr != nil {
			err = fmt.Errorf("%w\nThe rollback failed too: %v", err, undoErr)
		}
		outcome := audit.Event{Kind: audit.KindEdit, Database: database, Detail: fmt.Sprintf("%d grid changes ", len(stmts))}
		switch {
		case undoErr != nil:
			outcome.Detail += "failed, and so did their rollback"
			outcome.Err = err
		case errors.Is(err, errApplyStopped):
			outcome.Detail += "stopped, rolled back"
		case err != nil:
			outcome.Detail += "rolled back"
			outcome.Err = err
		case began && !manual:
			outcome.Detail += "committed"
		default:
			outcome.Detail += "applied in an open transaction, not committed yet"
		}
		v.a.Record(&cfg, outcome)
		own, inside := SessionTx(sess)
		if err != nil && undoErr == nil {
			logged = nil // rolled back, to the savepoint or with the batch's own transaction
		}
		v.a.Post(func() {
			v.applying = false
			if v.source.Logged != nil && len(logged) > 0 {
				v.source.Logged(logged, cmp.Or(own, inside))
			}
			v.source.TxChanged(own, inside)
			// A lost connection took what the session had set with it, as
			// a refusal says (noteReset); the owner reads its schema
			// without taking the refusal.
			if (lost || errors.Is(resetBy, db.ErrSessionReset)) && v.source.SessionReset != nil {
				v.source.SessionReset()
			}
			then := v.afterApply
			v.afterApply = nil
			if err != nil {
				if errors.Is(err, errApplyStopped) && undoErr == nil {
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
