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
	"dgopher/internal/lists"
	"dgopher/internal/safety"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/widgets"
)

// purposeManualCommit is why a manual-commit editor begins a transaction.
const purposeManualCommit = "for manual commit: a transaction begins before the editor's first change"

// purposeExplain is why Explain sends a statement of its own around the
// one explained.
const purposeExplain = "for Explain: a step that gets the statement's plan on the editor's session"

// followingResult is a result after the first of one statement, read
// whole, with its first page.
type followingResult struct {
	cursor *db.Cursor
	first  [][]any
	done   bool
	// err is the error reading its first page, which the result shows.
	err    error
	plan   *db.Plan
	advice []db.Advice
}

// batchResultReason is why the rows of a statement returning several
// results are not edited.
const batchResultReason = "The statement returned several results, which its rows are one of: they are not edited."

// wantsRows reports whether a statement, in dialect d, is read with a
// cursor rather than executed for a count of rows.
func wantsRows(s safety.Statement, d sqltext.Dialect) bool {
	if s.Analysis.Class == sqltext.Read {
		return true
	}
	// A T-SQL batch that sets the session up, as USE or SET does, and
	// reads.
	if s.Analysis.Class == sqltext.Session {
		for _, part := range sqltext.BatchStatements(s.SQL, d) {
			if part != s.SQL && sqltext.Classify(part, d).Class == sqltext.Read {
				return true
			}
		}
	}
	switch s.Analysis.Verb {
	case "PRAGMA", "CALL", "EXEC", "EXECUTE", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "WITH",
		"SUMMARIZE", "PIVOT", "UNPIVOT", "FETCH":
		return true
	case "SELECT", "TABLE", "VALUES", "FROM":
		// A query writing INTO a table or file returns no rows.
		for _, t := range sqltext.Tokenize(s.SQL, d) {
			if t.Kind == sqltext.Keyword && strings.EqualFold(t.Text, "INTO") {
				return false
			}
		}
		return true
	}
	return strings.Contains(strings.ToUpper(s.SQL), "RETURNING")
}

// execute runs reviewed statements. explain, for Explain's run of one
// statement, holds the steps run around it, nil for another run; prev,
// for Preview Changes, the count read before its rows, nil for another.
func (q *Tab) execute(stmts []safety.Statement, writes bool, explain *db.ExplainRun, prev *writePreview) {
	if q.Conn.Status != connection.StatusConnected {
		// It closed while a confirmation or the parameters waited. The
		// question in the run goes with it, not to a run after a failed
		// connect.
		ask := q.askInRun
		q.askInRun = nil
		q.a.Connect(q.Conn, func() {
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
	// The context lives as long as the cursors of the results it reads:
	// the next run, or closing the tab, ends it.
	oldCancel, oldStartedAt := q.cancel, q.StartedAt
	ctx, cancel := context.WithCancel(context.Background())
	q.Running, q.cancel, q.StartedAt = true, cancel, time.Now()
	run := &runState{}
	q.ongoing, q.stopping = run, false
	newTab := q.newTab
	q.newTab = false
	ask := q.askInRun
	q.askInRun = nil
	// replaced is whether the run replaced the results: at once, or, for a
	// run that asks inside itself, once its first question is answered,
	// so that Cancel leaves the editor as it was. Until then only the rows
	// still read on the session end, as the plan's read and the count
	// need it.
	replaced := ask == nil
	var closers []func()
	if replaced {
		closers = q.replaceResults(stmts, newTab)
	} else {
		ask.sess, ask.database, ask.schema = q.sess, q.Database, q.schema
		ask.dialect, ask.scanLimit = q.Editor.Dialect, q.a.Settings().ScanLimit
		closers = q.cutHeldCursors()
	}
	timeout := time.Duration(q.Conn.Config.StatementTimeout) * time.Second
	continueOnError := q.a.Settings().ContinueOnError
	changeLimit := q.a.Settings().ChangeLimit
	manual := q.Conn.Config.ManualCommit()
	pageSize := q.a.Settings().PageSize
	cfg := q.Conn.Config
	sess, pool, database := q.sess, q.Conn.DB(), q.Database
	dialect := q.Editor.Dialect
	// A USE may move the session to another database; once moved, every
	// run reads where it is.
	readsDatabase := q.movedTo != "" || mayMoveDatabase(stmts, dialect)
	purpose := ""
	if q.chartAsk != nil {
		purpose = chartPurpose // the chart's run, as Run drops one left over
	}
	go func() {
		defer dataview.RecoverBackground(q.a.Post, q.a.ShowReport, q.runStopped)
		for _, close := range closers {
			close()
		}
		if replaced {
			connection.CloseThenCancel(nil, oldCancel)
		}
		var err error
		if sess == nil {
			if sess, err = connection.OpenSession(ctx, pool, database); err != nil {
				q.a.Post(func() {
					q.Running, q.ongoing, q.lastRunFailed = false, nil, true
					if !replaced {
						cancel()
						q.cancel = oldCancel // the results kept read on
					}
					q.note(err.Error(), "", true)
					q.notifyRunEnd(len(stmts), err.Error(), true)
					q.runEnded()
				})
				return
			}
			q.adoptSession(sess)
		}
		if ask != nil {
			ask.sess = sess
		}
		// afterRun is what an answer asked to do once the run ends.
		var afterRun func()
		// resetSchema is where a connection made again finds names, read
		// as a statement is refused on it (db.ErrSessionReset).
		resetSchema := ""
		// Manual commit runs every write in a transaction: the app's BEGIN
		// opens one before the first statement that runs while a write is
		// still to come, and again after a statement commits it, as MySQL's
		// DDL does without being asked. lastWrite is the last write's
		// index, -1 for none; fresh is whether the open transaction is the
		// app's with nothing written in it yet, which a commit keeps
		// nothing of; reopens, whether the note of an implicit commit said
		// that the next write opens one again.
		lastWrite := -1
		// Explain's statement opens none: it is explained, or, analyzed,
		// a read.
		if manual && writes && explain == nil {
			for i, s := range stmts {
				if safety.WritesInTransaction(cfg.Engine, s) {
					lastWrite = i
				}
			}
		}
		fresh, reopens := false, false
		// transactional keeps, by schema and name, whether a MySQL table
		// keeps transactions (mysqlTransactional), until a statement that
		// is no change of rows could alter its engine or the database.
		transactional := map[[2]string]bool{}
		for i, s := range stmts {
			if ask != nil {
				answer, after := q.askStep(ctx, ask, s, i, len(stmts), sess.Tx() != db.TxNone && !fresh)
				afterRun = after
				if !replaced && answer != "cancel" {
					swapped := make(chan []func(), 1)
					q.a.Post(func() { swapped <- q.replaceResults(stmts, newTab) })
					for _, close := range <-swapped {
						close()
					}
					connection.CloseThenCancel(nil, oldCancel)
					replaced = true
				}
				if answer == "skip" {
					q.a.Post(func() { q.note("Skipped: "+widgets.OneLine(s.SQL, 120), s.SQL, false) })
					continue
				}
				if answer == "cancel" {
					if len(stmts) > 1 {
						q.a.Post(func() { q.note(fmt.Sprintf("Stopped before statement %d of %d.", i+1, len(stmts)), "", true) })
					}
					break
				}
			}
			// Not before a statement that would commit it at once, that
			// cannot run in a transaction, or that takes effect at once,
			// which Roll Back would not undo, but for a T-SQL batch that
			// also writes in it.
			if i <= lastWrite && sess.Tx() == db.TxNone && !safety.CommitsImplicitly(cfg.Engine, s) &&
				!safety.OutsideTransaction(cfg.Engine, s.SQL) &&
				(safety.WritesInTransaction(cfg.Engine, s) || !safety.TakesEffectAtOnce(cfg.Engine, s)) {
				err := sess.Begin(ctx)
				q.a.Record(&cfg, audit.Event{Kind: audit.KindStatement, Database: database, Statement: db.BeginStatement(cfg.Engine),
					Purpose: purposeManualCommit, Rows: -1, Err: err})
				if err != nil {
					if errors.Is(err, db.ErrSessionReset) {
						resetSchema, _ = sess.CurrentSchema(ctx)
					}
					msg := "Could not open a transaction: " + err.Error()
					if i > 0 {
						msg = fmt.Sprintf("Stopped before statement %d of %d: could not open a transaction for it: %s", i+1, len(stmts), err)
					}
					q.a.Post(func() { q.note(msg, "", true) })
					break
				}
				if !reopens {
					q.a.Post(func() {
						q.noteDetail("Manual commit: opened a transaction.", "Commit or roll back when done.", "", false)
					})
				}
				fresh, reopens = true, false
			}
			if !changesRows(s, dialect) {
				clear(transactional)
			}
			owned := manual && sess.OwnsTx()
			// The error of a statement before it, skipped as errors are,
			// is not this one's.
			err = nil
			res := &result{sql: s.SQL, verb: s.Analysis.Verb, stmt: s, start: s.Start, skip: s.Skip}
			res.table, res.tableWhy = sqltext.SingleTable(s.SQL, dialect)
			var cursor *db.Cursor
			var first [][]any
			var done bool
			// planRead: the plan's rows are all read, its cursor done with
			// the session.
			var planRead bool
			// following are the results after the first of a statement
			// that returns several, as a T-SQL batch.
			var following []followingResult
			var guard *changeGuard
			start := time.Now()
			var rows int64
			// The timeout bounds the statement and its first page, not the
			// cursor's later pages: a deadline on the context would end
			// them as the user scrolls, so a timer cancels it instead.
			sctx, scancel := context.WithCancel(ctx)
			var timedOut atomic.Bool
			var timer *time.Timer
			if timeout > 0 {
				timer = time.AfterFunc(timeout, func() { timedOut.Store(true); scancel() })
			}
			if prev != nil {
				q.countPreview(sctx, sess, cfg, database, prev, purpose)
				prev.dress(res)
			}
			if wantsRows(s, dialect) && res.tableWhy == "" && res.table.Schema == "" {
				// Where the session finds the table now, before the
				// statement: its own SET search_path or USE may have moved.
				if sess.Tx() == db.TxFailed {
					res.schemaErr = errors.New("the transaction failed")
				} else {
					res.schema, res.schemaErr = sess.CurrentSchema(sctx)
				}
			}
			// A statement that begins or ends a transaction goes where it is
			// checked, whatever its text holds (RETURNING in a comment).
			// Explain's is read for its plan, whatever it is: under SQL
			// Server's SHOWPLAN_XML an UPDATE returns its plan, not run.
			if explain != nil || wantsRows(s, dialect) && !safety.ControlsTransaction(cfg.Engine, s) {
				res.rowsMode = true
				var batchErr error
				query := func(ctx context.Context) error {
					sql, args := s.SQL, s.Args
					if explain != nil && explain.Read != "" {
						// The statement makes the plan, which Read's rows hold.
						if explain.RunsWhole {
							c, err := sess.Query(ctx, sql, args...)
							if err != nil {
								return err
							}
							if _, err := c.ReadAll(0); err != nil {
								return err
							}
						} else if _, err := sess.Exec(ctx, sql, args...); err != nil {
							return err
						}
						sql, args = explain.Read, nil
					}
					var err error
					sent := time.Now()
					cursor, err = sess.Query(ctx, sql, args...)
					if explain != nil && explain.Read != "" {
						q.recordExplainStep(&cfg, database, sql, time.Since(sent), err)
					}
					// Every result now, the statement run to its end: a
					// batch's later statements wait for the rows before
					// them, and an explain's Discard and After steps for
					// its end.
					if err == nil && (db.ReadsAllResults(cfg.Engine) || explain != nil && len(explain.After)+len(explain.Discard) > 0) {
						var more []*db.Cursor
						more, batchErr = cursor.ReadAll(db.MaxRows)
						for _, c := range more {
							f := followingResult{cursor: c}
							f.first, f.err = c.Fetch(pageSize)
							f.done = c.Done()
							following = append(following, f)
						}
						if len(following) > 0 {
							res.tableWhy = batchResultReason
						}
					}
					return err
				}
				if explain != nil {
					stepsErr := sess.RunExplain(sctx, *explain, func(sql string, took time.Duration, err error) {
						q.recordExplainStep(&cfg, database, sql, took, err)
					}, func(ctx context.Context) error { err = query(ctx); return err })
					switch {
					case cursor == nil:
						err = stepsErr
					case err == nil:
						// An After step failed: the plan shows, with why.
						batchErr = errors.Join(batchErr, stepsErr)
					}
				} else {
					err = query(sctx)
				}
				if err == nil {
					first, err = cursor.Fetch(pageSize)
					done = cursor.Done()
					rows = int64(len(first))
					if len(cursor.Columns) == 0 {
						res.rowsMode = false
						res.affected = -1
					}
					// MariaDB's Explain Analyze reads as the SELECT it runs.
					if explain != nil || strings.EqualFold(res.verb, "EXPLAIN") {
						first, following = readPlan(cfg.Engine, res, cursor, first, following)
						planRead = done
					}
				}
				if err == nil {
					err = batchErr
				}
			} else {
				if guarded(cfg, changeLimit, s, sess, dialect) {
					changed, _ := sqltext.ChangedTable(s.SQL, dialect)
					guard, err = q.beginGuard(sctx, sess, s, changed, changeLimit, database, transactional)
				}
				switch {
				case err != nil:
				case safety.ControlsTransaction(cfg.Engine, s):
					// Refused, should another session have begun a
					// transaction on a connection every session shares
					// since the run was reviewed (db.ErrNotOwner).
					res.affected, err = sess.ExecTransactionControl(sctx, s.SQL)
				default:
					res.affected, err = sess.Exec(sctx, s.SQL, s.Args...)
				}
				rows = res.affected
			}
			if timer != nil {
				timer.Stop()
			}
			if errors.Is(err, db.ErrNotOwner) {
				// Not sent: it is refused, as before the run, not audited.
				scancel()
				rest := make([]string, len(stmts)-i)
				for j, left := range stmts[i:] {
					rest[j] = left.SQL
				}
				q.a.Post(func() { q.refuseInsideRun(s, i, len(stmts), strings.Join(rest, ";\n")) })
				break
			}
			stop := context.CancelFunc(scancel) // with the cursor
			if !res.rowsMode || err != nil {
				scancel()
				stop = nil
			}
			if err != nil && timedOut.Load() {
				err = fmt.Errorf("stopped after the connection's statement timeout of %s: %w", timeout, err)
			}
			res.elapsed = time.Since(start)
			q.a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Database: database, Sent: s.SQL, Typed: s.Typed, Params: s.Shown,
				Rows: rows, Took: res.elapsed, Err: err, History: true, Purpose: purpose})
			if planRead && err == nil {
				// After the statement's time and timeout: the app's own read.
				q.indexesOnParents(ctx, sess, &cfg, database, res, following)
			}
			if guard != nil {
				err = guard.finish(ctx, rows, err)
			}
			ran := connection.TxStatement{At: start, SQL: cmp.Or(s.Typed, s.SQL), Rows: rows, Writes: !res.rowsMode,
				Control: safety.ControlsTransaction(cfg.Engine, s), Took: res.elapsed}
			if err != nil {
				ran.Err = err.Error()
			}
			txOwn, txInside := dataview.SessionTx(sess)
			if err != nil {
				res.err = err.Error()
				res.errInfo = db.DescribeError(err)
				res.errHint = runErrorHint(err, timedOut.Load())
				res.missing = missingExtensionOf(err, i)
				res.cloudOff = cloudOffOf(err)
				if timedOut.Load() {
					res.errInfo.Message = fmt.Sprintf("Stopped after the connection's statement timeout of %s. %s", timeout, res.errInfo.Message)
				}
				if errors.Is(err, db.ErrSessionReset) {
					resetSchema, _ = sess.CurrentSchema(ctx)
				}
			}
			messages := sess.TakeMessages()
			q.a.Post(func() {
				// A statement may end the transaction and the next begin
				// another, within the run: each is followed as it ends, so
				// that the next has its own log and opening time.
				q.Log().Add(ran, cmp.Or(txOwn, txInside))
				q.Times().Set(txOwn, q.a.Now())
				for _, m := range messages {
					q.note(m, res.sql, false)
				}
				if res.rowsMode && cursor != nil {
					res.view = q.newView(res, cursor, first, done, stop)
				}
				q.addRunResults(run, res)
				for _, f := range following {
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
					if !done {
						more = "+"
					}
					head = fmt.Sprintf("%d%s rows", len(first), more)
				} else {
					head = affectedLabel(res.affected)
				}
				took := widgets.FormatDuration(res.elapsed)
				q.note(fmt.Sprintf("%s · %s · %s", verbLabel(res.verb), head, took)+with, res.sql, false)
				m := &q.messages[len(q.messages)-1]
				m.head, m.meta = strings.ToUpper(head[:1])+head[1:], verbLabel(res.verb)+" · "+took+with
			})
			if manual {
				// A statement that ran in the session's transaction and left
				// none open, not one that ends transactions, committed it, as
				// MySQL's DDL does: what follows runs in a new one.
				if owned && !fresh && err == nil && s.Analysis.Class != sqltext.Transaction && sess.Tx() == db.TxNone {
					verb := s.Analysis.Verb
					if verb == "" {
						verb = "The statement"
					}
					q.a.Post(func() {
						q.noteDetail(verb+" committed the transaction.", "Roll Back will not undo what ran before it. A new one opens before the next write.", s.SQL, false)
					})
					reopens = true
				}
				if err == nil && safety.WritesInTransaction(cfg.Engine, s) {
					fresh = false
				}
			}
			// The rest of a script would run on a new connection, without
			// what this one had set or the transaction it had open.
			lost := errors.Is(err, db.ErrSessionReset) || errors.Is(err, db.ErrTxLost)
			if lost && continueOnError && i < len(stmts)-1 {
				q.a.Post(func() {
					q.noteDetail(fmt.Sprintf("Stopped after statement %d of %d: the connection was lost.", i+1, len(stmts)),
						"Errors are skipped, but the rest would run on a new connection, without what the lost one had set or its open transaction.", "", true)
				})
			}
			if err != nil && (!continueOnError || lost || errors.Is(err, errDeclined)) {
				break
			}
		}
		if !replaced {
			// Cancelled at its first question: the editor is as it was
			// before the run, the results' cursors read on as they did.
			q.a.Post(func() {
				cancel()
				q.Running, q.ongoing, q.cancel, q.StartedAt, q.stopping = false, nil, oldCancel, oldStartedAt, false
				if afterRun != nil {
					afterRun()
				}
			})
			return
		}
		own, inside := dataview.SessionTx(sess)
		autocommitOff := sess.AutocommitOff()
		sessionDB, tracked := "", false
		if readsDatabase {
			if name, ok, err := sess.SessionDatabase(ctx); ok && err == nil {
				sessionDB, tracked = name, true
			}
		}
		// A SET search_path or a USE may have moved where names are found.
		schema := resetSchema
		if own != db.TxFailed && inside != db.TxFailed && slices.ContainsFunc(stmts, func(s safety.Statement) bool { return s.Analysis.Verb == "SET" || s.Analysis.Verb == "USE" }) {
			if now, err := sess.CurrentSchema(ctx); err == nil {
				schema = now
			}
		}
		q.a.Post(func() {
			q.Running, q.ongoing, q.lastRunFailed = false, nil, run.failed()
			if schema != "" {
				q.schema = schema
			}
			q.setTx(own, inside)
			q.AutocommitOff = autocommitOff
			if tracked {
				q.noteMoved(sessionDB, run.results)
			}
			q.runsShown++
			q.showRunResults(run, explain != nil)
			refreshAfterDDL(q.Conn, stmts)
			q.notifyRun(len(stmts), run.results)
			q.runEnded()
			if afterRun != nil {
				afterRun()
			}
			q.askMissingExtensions(run, extensionsAsked, again)
		})
	}()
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

// recordExplainStep audits a step Explain sent around its statement.
func (q *Tab) recordExplainStep(cfg *db.Config, database, sql string, took time.Duration, err error) {
	q.a.Record(cfg, audit.Event{Kind: audit.KindStatement, Database: database, Statement: sql, Purpose: purposeExplain,
		Rows: -1, DurationMS: took.Milliseconds(), Err: err})
}

// readPlan finds the plan in an explained statement's results, its first
// and those following it, and puts it, with its advice, on the result
// holding it, which then holds the rows of every result of the plan, as
// SQL Server's of each statement of a batch; the others of the plan go.
// It returns the first result's rows and the results following it.
func readPlan(e db.Engine, res *result, cursor *db.Cursor, first [][]any, following []followingResult) ([][]any, []followingResult) {
	columns := func(c *db.Cursor) []string {
		return lists.Map(c.Columns, func(col db.ColumnInfo) string { return col.Name })
	}
	names, rows := [][]string{columns(cursor)}, [][][]any{first}
	for _, f := range following {
		names, rows = append(names, columns(f.cursor)), append(rows, f.first)
	}
	plan, at := db.PlanResults(e, names, rows)
	if plan == nil {
		return first, following
	}
	advice := db.Advise(e, plan)
	var all [][]any
	for _, i := range at {
		all = append(all, rows[i]...)
	}
	if at[0] == 0 {
		res.plan, res.advice, first = plan, advice, all
	} else {
		f := &following[at[0]-1]
		f.plan, f.advice, f.first = plan, advice, all
	}
	kept := following[:0:0]
	for i, f := range following {
		if !slices.Contains(at[1:], i+1) {
			kept = append(kept, f)
		}
	}
	return first, kept
}

// indexesOnParents moves the indexes a statement's plans advise onto the
// tables their tables are part of, read from the catalog on sess. A failed read leaves them where they were:
// the audit log holds why.
func (q *Tab) indexesOnParents(ctx context.Context, sess *db.Session, cfg *db.Config, database string, res *result, following []followingResult) {
	ran := func(sql string, took time.Duration, err error) { q.recordExplainStep(cfg, database, sql, took, err) }
	_ = db.IndexesOnParents(ctx, sess, res.advice, ran)
	for _, f := range following {
		_ = db.IndexesOnParents(ctx, sess, f.advice, ran)
	}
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
