package query

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"
)

// The purposes of the change guard's own reads on the editor's session.
const (
	purposeGuardEngine      = "to tell whether the changed table keeps transactions, before the change's rows are counted"
	purposeGuardKeptChanges = "to tell whether the rollback of a change past the limit left rows changed"
)

// recordGuardRead audits a read the change guard sent on the editor's
// session, as its BEGIN, COMMIT and ROLLBACK are.
func (q *Tab) recordGuardRead(cfg *db.Config, database, purpose, sql, params string, took time.Duration, err error) {
	q.a.Record(cfg, audit.Event{Kind: audit.KindStatement, Database: database, Statement: sql, Params: params, Purpose: purpose,
		Rows: -1, DurationMS: took.Milliseconds(), Err: err})
}

// errDeclined is a change the user chose not to commit, which stops a
// script whatever it does on an error.
var errDeclined = errors.New("not committed")

// changeGuard holds a statement's changes in a transaction of its own
// until they are counted: more rows than the limit ask before they
// commit.
type changeGuard struct {
	q        *Tab
	sess     *db.Session
	s        safety.Statement
	limit    int
	database string
}

// guarded reports whether a statement's changes are counted before they
// commit: a change of rows already there (changesRows) run in
// auto-commit on staging or production, with a limit set, of an engine
// whose changes a transaction holds on a connection of its own, as
// DuckDB's and an in-memory SQLite's,
// which every session shares, are not. EXPLAIN ANALYZE, and MariaDB's
// ANALYZE of a statement, report no rows, and RETURNING and a WITH that
// changes rows read theirs: none is.
// Nor is a change under MySQL's autocommit off, which begins a
// transaction that holds it until the user commits or rolls back: the
// guard's COMMIT would commit it unasked.
func guarded(cfg db.Config, limit int, s safety.Statement, sess *db.Session, dialect sqltext.Dialect) bool {
	if !guardApplies(cfg, limit, s, dialect) || uncountedReason(cfg, limit, s, dialect) != "" || sess.Tx() != db.TxNone ||
		sess.DB().Single() || sess.AutocommitOff() {
		return false
	}
	for _, t := range sqltext.Tokenize(s.SQL, dialect) {
		if t.Kind != sqltext.Whitespace && t.Kind != sqltext.Comment {
			return !strings.EqualFold(t.Text, "EXPLAIN") && !strings.EqualFold(t.Text, "ANALYZE")
		}
	}
	return true
}

// guardApplies reports whether the change limit counts what a statement
// changes on the connection, but for the session's state.
func guardApplies(cfg db.Config, limit int, s safety.Statement, dialect sqltext.Dialect) bool {
	return limitCounts(cfg, limit) && changesRows(s, dialect)
}

// limitCounts reports whether the change limit counts changes on the
// connection.
func limitCounts(cfg db.Config, limit int) bool {
	return limit > 0 && (cfg.Env == db.Staging || cfg.Env == db.Production) && cfg.Engine.Transactions()
}

// warnUncounted makes a batch whose rows the change limit cannot count
// ask first where the limit would count them (uncountedReason).
func (q *Tab) warnUncounted(v *safety.Verdict, stmts []safety.Statement) {
	cfg := q.Conn.Config
	limit := q.a.Settings().ChangeLimit
	for _, s := range stmts {
		if why := uncountedReason(cfg, limit, s, q.Editor.Dialect); why != "" {
			v.Confirm = true
			v.Reasons = append(v.Reasons, why)
		}
	}
}

// uncountedReason says why the change limit cannot count the rows of a
// statement it would count, "" when it can or would not: a T-SQL batch
// that makes several changes, whose one count does not tell them apart,
// and one that changes rows and begins or ends its own transaction, which
// the count's would end inside it, the rows committed.
func uncountedReason(cfg db.Config, limit int, s safety.Statement, dialect sqltext.Dialect) string {
	switch {
	case limitCounts(cfg, limit) && safety.MakesSeveralChanges(cfg.Engine, s):
		return fmt.Sprintf("This batch makes several changes: their rows cannot be counted against the %d a change makes "+
			"without asking (Settings) before they run.", limit)
	case guardApplies(cfg, limit, s, dialect) && safety.ControlsOwnTransaction(cfg.Engine, s):
		return fmt.Sprintf("The batch begins or ends its own transaction, so the rows it changes are committed "+
			"before they are counted against the %d a change makes without asking (Settings).", limit)
	}
	return ""
}

// changesRows reports whether a statement changes rows already there:
// an UPDATE, a DELETE, a MERGE, a REPLACE or an upsert.
func changesRows(s safety.Statement, dialect sqltext.Dialect) bool {
	switch strings.ToUpper(s.Analysis.Verb) {
	case "UPDATE", "DELETE", "MERGE", "REPLACE":
		return true
	case "INSERT":
		return sqltext.Upserts(s.SQL, dialect)
	}
	return false
}

// beginGuard opens the guard's transaction, nil when the statement's table
// keeps none, as a MySQL MyISAM table: its changes cannot wait. known is
// what the run has learned of MySQL tables (mysqlTransactional).
func (q *Tab) beginGuard(ctx context.Context, sess *db.Session, s safety.Statement, table sqltext.TableRef, limit int, database string, known map[[2]string]bool) (*changeGuard, error) {
	cfg := q.Conn.Config
	if r, ok := db.SQL(cfg.Engine); ok && r.RollbackMayKeepChanges() && table.Name != "" {
		record := func(sql, params string, took time.Duration, err error) {
			q.recordGuardRead(&cfg, database, purposeGuardEngine, sql, params, took, err)
		}
		switch keeps, err := mysqlTransactional(ctx, sess, table, known, record); {
		case err != nil:
			return nil, err
		case !keeps:
			return nil, nil
		}
	}
	err := sess.Begin(ctx)
	q.a.Record(&cfg, audit.Event{Kind: audit.KindStatement, Database: database, Statement: beginStatement(cfg.Engine),
		Purpose: "to count the rows the change makes before it commits", Rows: -1, Err: err})
	if err != nil {
		return nil, err
	}
	return &changeGuard{q: q, sess: sess, s: s, limit: limit, database: database}, nil
}

// mysqlTransactionalSQL reads whether the engine of the table named by
// its two parameters, schema (empty for the session's) and name, keeps
// transactions.
const mysqlTransactionalSQL = `SELECT e.TRANSACTIONS FROM information_schema.TABLES t
JOIN information_schema.ENGINES e ON e.ENGINE = t.ENGINE
WHERE t.TABLE_SCHEMA = COALESCE(NULLIF(?, ''), DATABASE()) AND t.TABLE_NAME = ?`

// mysqlTransactional reports whether a MySQL table's engine keeps
// transactions; true when it cannot be told. Its error is the session's
// refusal after its connection was made again (db.ErrSessionReset), which
// the statement it was asked for must not run past. known keeps the
// answers the server gave, by schema and name, and answers from them;
// record audits the read sent, with its error.
func mysqlTransactional(ctx context.Context, sess *db.Session, table sqltext.TableRef, known map[[2]string]bool,
	record func(sql, params string, took time.Duration, err error)) (bool, error) {
	key := [2]string{table.Schema, table.Name}
	if keeps, ok := known[key]; ok {
		return keeps, nil
	}
	start := time.Now()
	params := fmt.Sprintf("schema %q, table %q", table.Schema, table.Name)
	cursor, err := sess.Query(ctx, mysqlTransactionalSQL, table.Schema, table.Name)
	if errors.Is(err, db.ErrSessionReset) {
		// Refused before it was sent: nothing to audit.
		return false, err
	}
	if err != nil {
		record(mysqlTransactionalSQL, params, time.Since(start), err)
		return true, nil
	}
	defer cursor.Close()
	rows, err := cursor.Fetch(1)
	record(mysqlTransactionalSQL, params, time.Since(start), err)
	if err != nil || len(rows) == 0 {
		return true, nil
	}
	keeps := !strings.EqualFold(db.Display(rows[0][0]), "NO")
	known[key] = keeps
	return keeps, nil
}

// finish ends the guard's transaction once the statement ran, n rows
// changed or err: past the limit, the user is asked, and it commits only
// if they agree. ctx is the run's, which a stop ends; the statement's
// timeout no longer runs.
func (g *changeGuard) finish(ctx context.Context, n int64, err error) error {
	switch {
	case err != nil:
		return errors.Join(err, g.end(ctx, false, n))
	case n > int64(g.limit) && !g.q.askCommit(ctx, g.s, n, g.limit):
		why := fmt.Errorf("%w: it %s %d rows, more than the %d a change makes without asking", errDeclined, changedWord(g.q.Conn.Config.Engine), n, g.limit)
		if ctx.Err() != nil {
			why = fmt.Errorf("%w: the run was stopped while asking", errDeclined)
		}
		if rerr := g.end(ctx, false, n); rerr != nil {
			return rerr
		}
		return fmt.Errorf("%w; rolled back", why)
	}
	return g.end(ctx, true, n)
}

// end commits or rolls back the guard's transaction, even when the run
// was stopped: the session must not stay in a transaction it did not ask
// for. A MySQL table that keeps no transactions, as a trigger's, keeps
// its rows changed, which a rollback says.
func (g *changeGuard) end(ctx context.Context, commit bool, n int64) error {
	cfg := g.q.Conn.Config
	ectx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if commit {
		err := g.sess.Commit(ectx)
		g.q.a.RecordRun(cfg, audit.KindStatement, g.database, "COMMIT", -1, 0, err)
		return err
	}
	err := g.sess.Rollback(ectx)
	g.q.a.RecordRun(cfg, audit.KindStatement, g.database, "ROLLBACK", -1, 0, err)
	if err != nil {
		return fmt.Errorf("could not roll back: %w", err)
	}
	record := func(sql string, took time.Duration, err error) {
		g.q.recordGuardRead(&cfg, g.database, purposeGuardKeptChanges, sql, "", took, err)
	}
	if r, ok := db.SQL(cfg.Engine); ok && r.RollbackMayKeepChanges() && mysqlKeptChanges(ectx, g.sess, record) {
		return fmt.Errorf("could not roll back all of it: a table it changed keeps no transactions, as MyISAM, and keeps its changes of the %d rows", n)
	}
	return nil
}

// mysqlKeptChanges reports whether MySQL warned that a rollback left
// changes to a table without transactions (warning 1196); record audits
// the read sent, with its error.
func mysqlKeptChanges(ctx context.Context, sess *db.Session, record func(sql string, took time.Duration, err error)) bool {
	const sql = "SHOW WARNINGS"
	start := time.Now()
	cursor, err := sess.Query(ctx, sql)
	if err != nil {
		record(sql, time.Since(start), err)
		return false
	}
	defer cursor.Close()
	rows, err := cursor.Fetch(100)
	record(sql, time.Since(start), err)
	return slices.ContainsFunc(rows, func(r []any) bool { return len(r) > 1 && db.Display(r[1]) == "1196" })
}

// changedWord is how an engine counts the rows a change makes: MySQL's
// the rows it matched, changed or not.
func changedWord(e db.Engine) string {
	if r, ok := db.SQL(e); ok {
		return r.RowCountWord()
	}
	return "changed"
}

// beginStatement is what a session's Begin sends.
func beginStatement(e db.Engine) string {
	if r, ok := db.SQL(e); ok {
		return r.BeginStatement()
	}
	return "BEGIN"
}

// askCommit asks whether a change of more rows than the limit commits.
// A run stopped while asking closes the question, which then answers no.
func (q *Tab) askCommit(ctx context.Context, s safety.Statement, n int64, limit int) bool {
	cfg := q.Conn.Config
	answer := make(chan bool, 1)
	asked := make(chan *widgets.ConfirmRequest, 1)
	q.a.Post(func() {
		q.uncommitted = n
		v := safety.Verdict{Confirm: true, Reasons: []string{fmt.Sprintf(
			"It %s %d rows, more than the %d a change makes without asking (Settings). Not committed yet: Cancel rolls it back.",
			changedWord(cfg.Engine), n, limit)}}
		r := q.a.AskConfirm(q.Conn, v, fmt.Sprintf("Commit %d changed rows on %s?", n, cfg.Name), "Commit", s.SQL, func() { answer <- true })
		r.OnCancel = func() { answer <- false }
		asked <- r
	})
	defer q.a.Post(func() { q.uncommitted = 0 })
	select {
	case ok := <-answer:
		return ok
	case <-ctx.Done():
		q.a.Post(func() {
			select {
			case r := <-asked:
				r.Open, r.Answered = false, true
			default:
			}
		})
		return false
	}
}
