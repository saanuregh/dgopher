package query

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
)

// purposeManualCommit is why a manual-commit editor begins a transaction.
const purposeManualCommit = "for manual commit: a transaction begins before the editor's first change"

// runPlan is a run of reviewed statements: what execute read on the main
// thread as the run began, for the run's goroutine, then what that
// goroutine keeps as it goes. The goroutine touches the tab only through
// Post.
type runPlan struct {
	stmts  []safety.Statement
	writes bool
	// explain, for Explain's run of one statement, holds the steps run
	// around it, nil for another run; prev, for Preview Changes, the
	// count read before its rows, nil for another.
	explain *db.ExplainRun
	prev    *writePreview
	run     *runState
	// The context lives as long as the cursors of the results it reads:
	// the next run, or closing the tab, ends it.
	ctx    context.Context
	cancel context.CancelFunc
	// oldCancel and oldStartedAt are the run's before, which a run
	// cancelled at its first question leaves as they were.
	oldCancel    context.CancelFunc
	oldStartedAt time.Time
	newTab       bool
	ask          *inRunAsk
	// closers end the rows still read on the session, before the run.
	closers         []func()
	timeout         time.Duration
	continueOnError bool
	changeLimit     int
	manual          bool
	pageSize        int
	cfg             db.Config
	pool            *db.DB
	database        string
	dialect         sqltext.Dialect
	// A USE may move the session to another database; once moved, every
	// run reads where it is.
	readsDatabase   bool
	purpose         string
	again           func(from int)
	extensionsAsked bool

	// adopt stores a newly opened session in the tab's SessionTxState,
	// captured on the main thread before spawning the run's goroutine.
	adopt func(*db.Session) bool

	// Kept by the run's goroutine.
	sess *db.Session
	// replaced is whether the run replaced the results: at once, or, for a
	// run that asks inside itself, once its first question is answered,
	// so that Cancel leaves the editor as it was. Until then only the rows
	// still read on the session end, as the plan's read and the count
	// need it.
	replaced bool
	// afterRun is what an answer asked to do once the run ends.
	afterRun func()
	// sessionReset is set when a statement hits db.ErrSessionReset;
	// resetSchema is where the connection made again finds names.
	sessionReset bool
	resetSchema  string
	tx           manualCommit
	// transactional keeps, by schema and name, whether a MySQL table
	// keeps transactions (tableKeepsTransactions), until a statement that
	// is no change of rows could alter its engine or the database.
	transactional map[[2]string]bool
}

// ranStatement is a statement that ran: its result, how its rows are
// read, and what the main thread shows and logs of it.
type ranStatement struct {
	s    safety.Statement
	res  *result
	read readRows
	// stopCursor ends the reads of the cursor the result keeps; nil for none.
	stopCursor      context.CancelFunc
	logged          connection.TxStatement
	txOwn, txInside db.TxState
	messages        []string
}

// execute runs reviewed statements. explain, for Explain's run of one
// statement, holds the steps run around it, nil for another run; prev,
// for Preview Changes, the count read before its rows, nil for another.
func (q *Tab) execute(stmts []safety.Statement, writes bool, explain *db.ExplainRun, prev *writePreview) {
	if q.closed {
		return
	}
	if q.Conn.Status != connection.StatusConnected {
		// It closed while a confirmation or the parameters waited. The
		// question in the run goes with it, not to a run after a failed
		// connect.
		ask := q.askInRun
		q.askInRun = nil
		q.a.Connect(q.Conn, func() {
			if q.closed {
				return
			}
			q.askInRun = ask
			q.execute(stmts, writes, explain, prev)
		})
		return
	}
	again, extensionsAsked := q.extensionRerun(stmts, explain, prev)
	if q.sessionLost {
		q.sessionLost, q.askInRun = false, nil
		q.noteDetail("The connection was closed and opened again: run again to use it.",
			"The new session has none of what the old one had set: USE, search_path, role, variables and temporary tables.", "", true)
		return
	}
	p := q.startRun(stmts, writes, explain, prev)
	p.again, p.extensionsAsked = again, extensionsAsked
	go q.runStatements(p)
}

// startRun marks the tab running and reads, on the main thread, what the
// run's goroutine needs.
func (q *Tab) startRun(stmts []safety.Statement, writes bool, explain *db.ExplainRun, prev *writePreview) *runPlan {
	p := &runPlan{stmts: stmts, writes: writes, explain: explain, prev: prev, oldCancel: q.cancel, oldStartedAt: q.StartedAt}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	q.Running, q.cancel, q.StartedAt = true, p.cancel, time.Now()
	p.run = &runState{}
	q.ongoing, q.stopping = p.run, false
	p.newTab = q.newTab
	q.newTab = false
	p.ask = q.askInRun
	q.askInRun = nil
	p.cfg = q.Conn.Config
	p.sess, p.adopt, p.pool, p.database = q.Session(), q.Adopter(q.a, true), q.Conn.DB(), q.Database
	p.replaced = p.ask == nil
	if p.replaced {
		p.closers = q.replaceResults(stmts, p.newTab)
	} else {
		p.ask.cfg = p.cfg
		p.ask.sess, p.ask.database, p.ask.schema = p.sess, q.Database, q.schema
		p.ask.dialect, p.ask.scanLimit = q.Editor.Dialect, q.a.Settings().ScanLimit
		p.closers = q.cutHeldCursors()
	}
	p.timeout = time.Duration(p.cfg.StatementTimeout) * time.Second
	p.continueOnError = q.a.Settings().ContinueOnError
	p.changeLimit = q.a.Settings().ChangeLimit
	p.manual = p.cfg.ManualCommit()
	p.pageSize = q.a.Settings().PageSize
	p.dialect = q.Editor.Dialect
	p.readsDatabase = q.movedTo != "" || mayMoveDatabase(stmts, p.dialect)
	if q.chartAsk != nil {
		p.purpose = chartPurpose // the chart's run, as Run drops one left over
	}
	return p
}

// runStatements is the run's goroutine: it runs the statements one by
// one, asking before each when the run asks inside itself, then shows
// how the run ended.
func (q *Tab) runStatements(p *runPlan) {
	defer host.RecoverBackground(q.a.Post, q.a.ShowReport, q.runStopped)
	for _, close := range p.closers {
		close()
	}
	if p.replaced {
		connection.CloseThenCancel(nil, p.oldCancel)
	}
	if !q.openRunSession(p) {
		return
	}
	if p.ask != nil {
		p.ask.sess = p.sess
	}
	p.tx = newManualCommit(p)
	p.transactional = map[[2]string]bool{}
	for i, s := range p.stmts {
		if p.ask != nil {
			answer := q.askBefore(p, i, s)
			if answer == answerSkip {
				continue
			}
			if answer == answerCancel {
				break
			}
		}
		if err := p.tx.beforeStatement(q, p, i, s); err != nil {
			break
		}
		if stop := q.runStatement(p, i, s); stop {
			break
		}
	}
	q.finishRun(p)
}

// openRunSession opens the editor's session for a run that has none; it
// reports false, the run ended and said why, when it cannot.
func (q *Tab) openRunSession(p *runPlan) bool {
	if p.sess != nil {
		return true
	}
	sess, err := connection.OpenSession(p.ctx, p.pool, p.database)
	if err != nil {
		q.a.Post(func() {
			q.Running, q.ongoing, q.lastRunFailed = false, nil, true
			if !p.replaced {
				p.cancel()
				q.cancel = p.oldCancel // the results kept read on
			}
			if q.closed {
				return
			}
			q.note(err.Error(), "", true)
			q.notifyRunEnd(len(p.stmts), err.Error(), true)
			q.runEnded()
		})
		return false
	}
	if !p.adopt(sess) {
		q.a.Post(func() {
			p.cancel()
			q.Running, q.ongoing = false, nil
			if !p.replaced {
				q.cancel = p.oldCancel
			}
			if !q.closed {
				q.runEnded()
			}
		})
		return false
	}
	p.sess = sess
	return true
}

// askBefore asks, for a run that asks inside itself, whether to run
// statement i, and replaces the results once the first answer is not
// Cancel.
func (q *Tab) askBefore(p *runPlan, i int, s safety.Statement) askAnswer {
	answer, after := q.askStep(p.ctx, p.ask, s, i, len(p.stmts), p.sess.Tx() != db.TxNone && !p.tx.fresh)
	p.afterRun = after
	if !p.replaced && answer != answerCancel {
		swapped := make(chan []func(), 1)
		q.a.Post(func() {
			if q.closed {
				swapped <- nil
				return
			}
			swapped <- q.replaceResults(p.stmts, p.newTab)
		})
		for _, close := range <-swapped {
			close()
		}
		connection.CloseThenCancel(nil, p.oldCancel)
		p.replaced = true
	}
	switch answer {
	case answerSkip:
		q.postOpen(func() { q.note("Skipped: "+widgets.OneLine(s.SQL, 120), s.SQL, false) })
	case answerCancel:
		if len(p.stmts) > 1 {
			q.a.Post(func() {
				if !q.closed {
					q.note(fmt.Sprintf("Stopped before statement %d of %d.", i+1, len(p.stmts)), "", true)
				}
			})
		}
	}
	return answer
}

// runStatement runs statement i of the run, audits it and shows its
// result; it reports whether the run stops after it.
func (q *Tab) runStatement(p *runPlan, i int, s safety.Statement) (stop bool) {
	if !changesRows(s, p.dialect) {
		clear(p.transactional)
	}
	owned := p.manual && p.sess.OwnsTx()
	res := &result{sql: s.SQL, verb: s.Analysis.Verb, stmt: s, start: s.Start, skip: s.Skip}
	res.table, res.tableWhy = sqltext.SingleTable(s.SQL, p.dialect)
	start := time.Now()
	// The timeout bounds the statement and its first page, not the
	// cursor's later pages: a deadline on the context would end them as
	// the user scrolls, so a timer cancels it instead.
	sctx, scancel := context.WithCancel(p.ctx)
	var timedOut atomic.Bool
	var timer *time.Timer
	if p.timeout > 0 {
		timer = time.AfterFunc(p.timeout, func() { timedOut.Store(true); scancel() })
	}
	var read readRows
	var guard *changeGuard
	var rows int64
	var err error
	if p.prev != nil {
		err = q.countPreview(sctx, p.sess, p.cfg, p.database, p.prev, p.purpose)
		p.prev.dress(res)
	}
	if err == nil {
		if wantsRows(s, p.dialect) && res.tableWhy == "" && res.table.Schema == "" {
			// Where the session finds the table now, before the statement:
			// its own SET search_path or USE may have moved.
			if p.sess.Tx() == db.TxFailed {
				res.schemaErr = errors.New("the transaction failed")
			} else {
				res.schema, res.schemaErr = p.sess.CurrentSchema(sctx)
			}
		}
		// A statement that begins or ends a transaction goes where it is
		// checked, whatever its text holds (RETURNING in a comment).
		// Explain's is read for its plan, whatever it is: under SQL Server's
		// SHOWPLAN_XML an UPDATE returns its plan, not run.
		if p.explain != nil || wantsRows(s, p.dialect) && !safety.ControlsTransaction(p.cfg.Engine, s) {
			read, err = q.queryRows(sctx, p, s, res)
			rows = read.rows
		} else {
			guard, err = q.execChange(sctx, p, s, res)
			rows = res.affected
		}
	}
	if timer != nil {
		timer.Stop()
	}
	if errors.Is(err, db.ErrNotOwner) {
		// Not sent: it is refused, as before the run, not audited.
		scancel()
		rest := make([]string, len(p.stmts)-i)
		for j, left := range p.stmts[i:] {
			rest[j] = left.SQL
		}
		q.postOpen(func() { q.refuseInsideRun(s, i, len(p.stmts), strings.Join(rest, ";\n")) })
		return true
	}
	stopCursor := context.CancelFunc(scancel) // with the cursor
	if !res.rowsMode || err != nil {
		scancel()
		stopCursor = nil
	}
	if err != nil && timedOut.Load() {
		err = fmt.Errorf("stopped after the connection's statement timeout of %s: %w", p.timeout, err)
	}
	res.elapsed = time.Since(start)
	logged, err := q.recordStatement(p, s, res, read, guard, rows, start, err)
	txOwn, txInside := host.SessionTx(p.sess)
	if err != nil {
		q.describeRunError(p, res, err, i, &timedOut)
	}
	q.postStatementResult(p.run, ranStatement{s: s, res: res, read: read, stopCursor: stopCursor, logged: logged,
		txOwn: txOwn, txInside: txInside, messages: p.sess.TakeMessages()})
	p.tx.afterStatement(q, p, s, owned, err)
	// The rest of a script would run on a new connection, without what
	// this one had set or the transaction it had open.
	lost := errors.Is(err, db.ErrSessionReset) || errors.Is(err, db.ErrTxLost)
	if lost && p.continueOnError && i < len(p.stmts)-1 {
		q.postOpen(func() {
			q.noteDetail(fmt.Sprintf("Stopped after statement %d of %d: the connection was lost.", i+1, len(p.stmts)),
				"Errors are skipped, but the rest would run on a new connection, without what the lost one had set or its open transaction.", "", true)
		})
	}
	return err != nil && (!p.continueOnError || lost || errors.Is(err, errDeclined))
}

// execChange executes a statement for a count of rows, held by the change
// guard when it may change more rows than the limit.
func (q *Tab) execChange(sctx context.Context, p *runPlan, s safety.Statement, res *result) (*changeGuard, error) {
	var guard *changeGuard
	var err error
	if guarded(p.cfg, p.changeLimit, s, p.sess, p.dialect) {
		changed, _ := sqltext.ChangedTable(s.SQL, p.dialect)
		guard, err = q.beginGuard(sctx, p.cfg, p.sess, s, changed, p.changeLimit, p.database, p.transactional)
	}
	switch {
	case err != nil:
	case safety.ControlsTransaction(p.cfg.Engine, s):
		// Refused, should another session have begun a transaction on a
		// connection every session shares since the run was reviewed
		// (db.ErrNotOwner).
		res.affected, err = p.sess.ExecTransactionControl(sctx, s.SQL)
	default:
		res.affected, err = p.sess.Exec(sctx, s.SQL, s.Args...)
	}
	return guard, err
}

// recordStatement audits a statement that ran, reads the parents of the
// tables its plan advises indexes on, and ends the change guard's
// transaction; it returns the statement as the transaction's log keeps
// it, and its error once the guard ended.
func (q *Tab) recordStatement(p *runPlan, s safety.Statement, res *result, read readRows, guard *changeGuard, rows int64, start time.Time, err error) (connection.TxStatement, error) {
	q.a.RecordTyped(p.cfg, audit.TypedRun{Kind: audit.KindStatement, Database: p.database, Sent: s.SQL, Typed: s.Typed, Params: s.Shown,
		Rows: rows, Took: res.elapsed, Err: err, History: true, Purpose: p.purpose})
	if read.planRead && err == nil {
		// After the statement's time and timeout: the app's own read.
		q.indexesOnParents(p.ctx, p.sess, &p.cfg, p.database, res, read.following)
	}
	if guard != nil {
		err = guard.finish(p.ctx, rows, err)
	}
	logged := connection.TxStatement{At: start, SQL: cmp.Or(s.Typed, s.SQL), Rows: rows, Writes: !res.rowsMode,
		Control: safety.ControlsTransaction(p.cfg.Engine, s), Took: res.elapsed}
	if err != nil {
		logged.Err = err.Error()
	}
	return logged, err
}

// describeRunError puts a statement's error on its result.
func (q *Tab) describeRunError(p *runPlan, res *result, err error, i int, timedOut *atomic.Bool) {
	res.err = err.Error()
	res.errInfo = db.DescribeError(err)
	res.errHint = runErrorHint(err, timedOut.Load())
	res.missing = missingExtensionOf(err, i)
	res.cloudOff = cloudOffOf(err)
	if timedOut.Load() {
		res.errInfo.Message = fmt.Sprintf("Stopped after the connection's statement timeout of %s. %s", p.timeout, res.errInfo.Message)
	}
	if errors.Is(err, db.ErrSessionReset) {
		p.sessionReset = true
		p.resetSchema, _ = p.sess.CurrentSchema(p.ctx)
	}
}

// postStatementResult shows, on the main thread, a statement's result,
// its outcome in the Output, and the transaction's log.
func (q *Tab) postStatementResult(run *runState, r ranStatement) {
	s, res := r.s, r.res
	q.a.Post(func() {
		if q.closed {
			var cursors []*db.Cursor
			if r.read.cursor != nil {
				cursors = append(cursors, r.read.cursor)
			}
			for _, f := range r.read.following {
				if f.cursor != nil {
					cursors = append(cursors, f.cursor)
				}
			}
			stop := r.stopCursor
			if len(cursors) > 0 || stop != nil {
				q.closeLater([]func(){func() { connection.CloseThenCancel(cursors, stop) }})
			}
			return
		}
		// A statement may end the transaction and the next begin
		// another, within the run: each is followed as it ends, so
		// that the next has its own log and opening time.
		q.Log().Add(r.logged, cmp.Or(r.txOwn, r.txInside))
		q.Times().Set(r.txOwn, q.a.Now())
		for _, m := range r.messages {
			q.note(m, res.sql, false)
		}
		if res.rowsMode && r.read.cursor != nil {
			res.view = q.newView(res, r.read.cursor, r.read.first, r.read.done, r.stopCursor)
		}
		q.addRunResults(run, res)
		for _, f := range r.read.following {
			more := &result{sql: res.sql, verb: res.verb, stmt: s, start: s.Start, skip: s.Skip, rowsMode: true,
				tableWhy: batchResultReason, elapsed: res.elapsed, plan: f.plan, advice: f.advice}
			if f.err != nil {
				more.err, more.errInfo = f.err.Error(), db.DescribeError(f.err)
			}
			more.view = q.newView(more, f.cursor, f.first, f.done, nil)
			q.addRunResults(run, more)
		}
		// The values it ran with: a run takes those kept without
		// asking.
		with := ""
		if s.Shown != "" {
			with = " · " + widgets.OneLine(s.Shown, 120)
		}
		if res.err != "" {
			q.note(res.err+with, res.sql, true)
			return
		}
		var head string
		if res.rowsMode {
			more := ""
			if !r.read.done {
				more = "+"
			}
			head = fmt.Sprintf("%d%s rows", len(r.read.first), more)
		} else {
			head = affectedLabel(res.affected)
		}
		took := widgets.FormatDuration(res.elapsed)
		q.note(fmt.Sprintf("%s · %s · %s", verbLabel(res.verb), head, took)+with, res.sql, false)
		m := &q.messages[len(q.messages)-1]
		m.head, m.meta = strings.ToUpper(head[:1])+head[1:], verbLabel(res.verb)+" · "+took+with
	})
}

// finishRun reads, once the statements ran, the session's transaction and
// where it finds names, and shows on the main thread how the run ended.
func (q *Tab) finishRun(p *runPlan) {
	afterRun := p.afterRun
	if !p.replaced {
		// Cancelled at its first question: the editor is as it was
		// before the run, the results' cursors read on as they did.
		q.a.Post(func() {
			p.cancel()
			q.Running, q.ongoing, q.cancel, q.StartedAt, q.stopping = false, nil, p.oldCancel, p.oldStartedAt, false
			if q.closed {
				return
			}
			if afterRun != nil {
				afterRun()
			}
		})
		return
	}
	own, inside := host.SessionTx(p.sess)
	autocommitOff := p.sess.AutocommitOff()
	sessionDB, tracked := "", false
	if p.readsDatabase {
		if name, ok, err := p.sess.SessionDatabase(p.ctx); ok && err == nil {
			sessionDB, tracked = name, true
		}
	}
	// A SET search_path or a USE may have moved where names are found.
	schema := p.resetSchema
	if own != db.TxFailed && inside != db.TxFailed && slices.ContainsFunc(p.stmts, func(s safety.Statement) bool { return s.Analysis.Verb == "SET" || s.Analysis.Verb == "USE" }) {
		if now, err := p.sess.CurrentSchema(p.ctx); err == nil {
			schema = now
		}
	}
	run := p.run
	q.a.Post(func() {
		q.Running, q.ongoing, q.lastRunFailed = false, nil, run.failed()
		if q.closed {
			return
		}
		if p.sessionReset {
			q.movedTo = ""
		}
		if schema != "" {
			q.schema = schema
		}
		q.setTx(own, inside)
		q.AutocommitOff = autocommitOff
		if tracked {
			q.noteMoved(sessionDB, run.results)
		}
		q.runsShown++
		q.showRunResults(run, p.explain != nil)
		refreshAfterDDL(q.Conn, p.stmts)
		q.notifyRun(len(p.stmts), run.results)
		q.runEnded()
		if afterRun != nil {
			afterRun()
		}
		q.askMissingExtensions(run, p.extensionsAsked, p.again)
	})
}

// mayMoveDatabase reports whether a statement may move the session to
// another database: it has the word USE, anywhere, as a T-SQL batch or a
// procedure's body may, but in a name, a string or a comment.
func mayMoveDatabase(stmts []safety.Statement, d sqltext.Dialect) bool {
	return slices.ContainsFunc(stmts, func(s safety.Statement) bool {
		// Only text holding the letters is lexed; ToUpper folds as EqualFold does.
		if !strings.Contains(strings.ToUpper(s.SQL), "USE") {
			return false
		}
		return slices.ContainsFunc(sqltext.Tokenize(s.SQL, d), func(t sqltext.Token) bool {
			return (t.Kind == sqltext.Keyword || t.Kind == sqltext.Identifier) && strings.EqualFold(t.Text, "USE")
		})
	})
}

// noteMoved follows the database the session works in, read after a run:
// moved away from the editor's, it says so once, and the run's rows,
// read there, are not edited as the editor's database's tables.
func (q *Tab) noteMoved(sessionDB string, results []*result) {
	database := q.currentDatabase()
	if strings.EqualFold(sessionDB, database) {
		q.movedTo = ""
		return
	}
	if !strings.EqualFold(sessionDB, q.movedTo) {
		q.noteDetail(fmt.Sprintf("The session works in %s now: rows read there are not edited.", sessionDB),
			fmt.Sprintf("The editor's database is %s. USE %s, or switch the editor's database, to edit them.", database, database), "", false)
	}
	q.movedTo = sessionDB
	for _, r := range results {
		if r.view != nil {
			r.view.Unbind(q.movedReason())
		}
	}
}

// movedReason says why rows read after a USE moved the session are not
// edited.
func (q *Tab) movedReason() string {
	return "The session works in " + q.movedTo + ", not in the editor's database " + q.currentDatabase() +
		" whose tables the rows would be edited as."
}

// refreshAfterDDL forgets the schema a statement may have changed.
func refreshAfterDDL(cn *connection.Conn, stmts []safety.Statement) {
	for _, s := range stmts {
		if s.Analysis.Class == sqltext.DDL {
			cn.ForgetCatalog()
			return
		}
	}
}
