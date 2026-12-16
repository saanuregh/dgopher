package query

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
)

// Busy reports a statement running, or a result or an export reading or
// applying on the session.
func (q *Tab) Busy() bool {
	q.trackRun()
	q.trackResults()
	return q.Running || q.exports > 0 || q.resultsBusy()
}

// busyWhy says why what needs the editor's session waits, "" while it
// does not: a button's reason while the editor is Busy.
func (q *Tab) busyWhy() string {
	q.trackRun()
	q.trackResults()
	switch {
	case q.Running:
		return "A statement is running"
	case q.exports > 0:
		return "An export is reading the editor's rows"
	case q.resultsBusy():
		return "A result is reading or writing its rows"
	}
	return ""
}

func (q *Tab) FinishTx(commit bool, then func(error)) {
	q.Finish(q.Session(), q.Busy, q.Name+" is still running a statement", func() { q.endTx(commit, false) }, then)
}

// endOpenTx commits or rolls back the open transaction, when one is open
// that can: a failed one only rolls back, none ends while busy, and
// another session's is refused.
func (q *Tab) endOpenTx(commit bool) {
	if q.RefuseEndInside(q.a, commit) {
		return
	}
	if q.Tx == db.TxNone || q.Busy() || commit && q.Tx != db.TxOpen {
		return
	}
	q.endTx(commit, true)
}

// setTx keeps the session's transaction as last read (host.SessionTx).
func (q *Tab) setTx(own, inside db.TxState) { q.KeepTx(own, inside, q.a.Now()) }

// runStopped ends a run that stopped on an internal error before its end
// read what the run left: the transaction is read again, so that one the
// run opened still shows, and closing and quitting still ask.
func (q *Tab) runStopped() {
	q.Running, q.ongoing, q.stale = false, nil, nil
	q.bumpRun()
	q.bumpResults()
	if q.closed {
		return
	}
	q.readTxAgain()
	if q.nb != nil {
		q.nb.queue = nil // what follows a run that broke does not run
		if !q.nb.allStartedAt.IsZero() {
			q.nb.allFailed = true
		}
	}
	q.notifyRunEnd(1, "", true)
	q.runEnded()
}

// endTxStopped ends a Commit or Roll Back that stopped on an internal
// error: what waited for it (FinishTx) is told it failed, and the
// transaction, which may still be open, is read again.
func (q *Tab) endTxStopped() {
	q.Running = false
	q.bumpRun()
	q.TellFinishTx(host.ErrTxEndStopped)
	if q.closed {
		return
	}
	q.readTxAgain()
}

// readTxAgain reads the session's transaction off the main thread, then
// keeps it, as a run's end does. A tab busy by then is left alone, as
// RefreshTx leaves it: its work reads it as it ends.
func (q *Tab) readTxAgain() {
	sess := q.Session()
	if sess == nil {
		return
	}
	q.ReadTxAgain(q.a, sess, func() bool { return !q.closed && q.Session() == sess && !q.Busy() }, func(sess *db.Session) func() {
		autocommitOff := sess.AutocommitOff()
		return func() { q.SetAutocommitOff(autocommitOff) }
	})
}

// RefreshTx reads the session's transaction again on a connection every
// session shares (host.SessionTxState.RefreshShared).
func (q *Tab) RefreshTx() bool { return q.RefreshShared(q.a, q.Session(), q.Busy) }

// insideOthersTx reports whether the tab's statements run inside a
// transaction another session began on a connection every session shares,
// as the connection's last statement left it: a tab that has run nothing
// since, or has no session yet, runs inside it too.
func (q *Tab) insideOthersTx() bool {
	if sess := q.Session(); sess != nil {
		_, inside, ok := host.SharedSessionTx(sess)
		return ok && inside != db.TxNone
	}
	if q.Conn.DB() == nil {
		return false
	}
	state, _ := q.Conn.DB().SharedTx()
	return state != db.TxNone
}

// refuseEndingOthersTx refuses a run, saying so, when one of its
// statements would end a transaction another session began on a
// connection every session shares: only the tab that began it ends it, as
// this tab's Commit and Roll Back say. A BEGIN is refused too: it cannot
// begin a transaction inside that one, and its failure would abort it on
// DuckDB. It reports whether it refused.
func (q *Tab) refuseEndingOthersTx(stmts []safety.Statement) bool {
	i := slices.IndexFunc(stmts, func(s safety.Statement) bool {
		return safety.ControlsTransaction(q.Conn.Config.Engine, s)
	})
	if i < 0 || !q.insideOthersTx() {
		return false
	}
	msg := q.insideTxText(stmts[i])
	sqls := lists.Map(stmts, func(s safety.Statement) string { return s.SQL })
	q.a.RecordBlocked(q.Conn, msg, strings.Join(sqls, ";\n"))
	q.note(msg, stmts[i].SQL, true)
	q.a.ShowError("Not run", msg)
	return true
}

// refuseInsideRun stops a run before s, its statement i of n, which would
// end or begin a transaction that another session began meanwhile on a
// connection every session shares, as refuseEndingOthersTx refuses it
// before a run; notRun is the text of the statements left.
func (q *Tab) refuseInsideRun(s safety.Statement, i, n int, notRun string) {
	msg := q.insideTxText(s)
	q.a.RecordBlocked(q.Conn, msg, notRun)
	q.note(fmt.Sprintf("Stopped before statement %d of %d: %s", i+1, n, msg), s.SQL, true)
	q.a.ShowError("Not run", msg)
}

// insideTxText says why s, which ends or begins a transaction, does not
// run inside the one another session began.
func (q *Tab) insideTxText(s safety.Statement) string {
	owner, named := q.TxOwner()
	if !named {
		owner = "" // a name kept from an earlier transaction
	}
	if safety.BeginsTransaction(s) {
		return host.InsideTxBeginText(owner, s.Analysis.Verb)
	}
	return host.InsideTxEndText(owner, s.Analysis.Verb)
}

// warnImplicitCommits makes statements that commit a transaction without
// being asked, as MySQL's DDL, or take effect at once inside it, as
// YugabyteDB's, ask first: the transaction open, or, with none open, the
// one whose BEGIN the run sends before its writes under manual commit, or
// one a typed BEGIN or START TRANSACTION of the run begins under
// auto-commit.
func (q *Tab) warnImplicitCommits(v *safety.Verdict, stmts []safety.Statement) {
	cfg := &q.Conn.Config
	switch {
	case q.InTx():
		v.EndsTransaction(cfg, stmts, true)
	default:
		v.EndsRunTransaction(cfg, stmts, cfg.ManualCommit(), q.AutocommitOff)
	}
}

// endTx commits or rolls back the session's transaction; tell has its end
// told by a notice, which what the app ends itself (FinishTx) does not.
func (q *Tab) endTx(commit, tell bool) {
	sess := q.Session()
	if sess == nil || q.Busy() {
		return
	}
	q.Running = true
	q.bumpRun()
	cfg, database := q.Conn.Config, q.Database
	began := time.Now()
	go func() {
		defer host.RecoverBackground(q.a.Post, q.a.ShowReport, q.endTxStopped)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		word, stmt := "Committed", "COMMIT"
		start := time.Now()
		if commit {
			err = sess.Commit(ctx)
		} else {
			word, stmt = "Rolled back", "ROLLBACK"
			err = sess.Rollback(ctx)
		}
		// A stale tab's COMMIT or ROLLBACK the connection refused was never
		// sent: it is said, not audited.
		title, notEnded, refused := host.NotEnded(err, commit)
		if !refused {
			q.a.RecordRun(cfg, audit.KindStatement, database, stmt, -1, time.Since(start), err)
		}
		own, inside := host.SessionTx(sess)
		q.a.Post(func() {
			q.Running = false
			q.bumpRun()
			q.setTx(own, inside)
			q.TellFinishTx(err)
			if q.closed {
				return
			}
			var closers []func()
			for _, r := range q.allResults() {
				if r.view != nil {
					closers = append(closers, r.view.CutShort())
				}
			}
			q.closeLater(closers)
			if tell {
				switch {
				case err == nil:
					q.notify(began, word, "")
				case commit:
					q.notify(began, "Commit failed", err.Error())
				default:
					q.notify(began, "Rollback failed", err.Error())
				}
			}
			switch {
			case refused:
				q.note(title+": "+notEnded, "", true)
				return
			case err != nil:
				q.note(widgets.ErrorText(err), "", true)
				return
			}
			q.note(word+".", "", false)
			refreshAfterDDL(q.Conn, nil)
		})
	}()
}
