package query

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/safety"
	"dgopher/internal/sqltext"
)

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

// readRows is what a statement read for rows left: its cursor and first
// page, and the results after the first.
type readRows struct {
	cursor *db.Cursor
	first  [][]any
	done   bool
	// rows counts the first page as read, before a plan's results join it.
	rows int64
	// planRead: the plan's rows are all read, its cursor done with the
	// session.
	planRead bool
	// following are the results after the first of a statement that
	// returns several, as a T-SQL batch.
	following []followingResult
}

// queryRows runs a statement read with a cursor, or Explain's, and reads
// its first page, and every result of an engine that reads them all.
func (q *Tab) queryRows(sctx context.Context, p *runPlan, s safety.Statement, res *result) (readRows, error) {
	var read readRows
	res.rowsMode = true
	var err, batchErr error
	explain := p.explain
	query := func(ctx context.Context) error {
		sql, args := s.SQL, s.Args
		if explain != nil && explain.Read != "" {
			// The statement makes the plan, which Read's rows hold.
			if explain.RunsWhole {
				c, err := p.sess.Query(ctx, sql, args...)
				if err != nil {
					return err
				}
				if _, err := c.ReadAll(0); err != nil {
					return err
				}
			} else if _, err := p.sess.Exec(ctx, sql, args...); err != nil {
				return err
			}
			sql, args = explain.Read, nil
		}
		var err error
		sent := time.Now()
		read.cursor, err = p.sess.Query(ctx, sql, args...)
		if explain != nil && explain.Read != "" {
			q.recordExplainStep(&p.cfg, p.database, sql, time.Since(sent), err)
		}
		// Every result now, the statement run to its end: a batch's
		// later statements wait for the rows before them, and an
		// explain's Discard and After steps for its end.
		if err == nil && (db.ReadsAllResults(p.cfg.Engine) || explain != nil && len(explain.After)+len(explain.Discard) > 0) {
			var more []*db.Cursor
			more, batchErr = read.cursor.ReadAll(db.MaxRows)
			for _, c := range more {
				f := followingResult{cursor: c}
				f.first, f.err = c.Fetch(p.pageSize)
				f.done = c.Done()
				read.following = append(read.following, f)
			}
			if len(read.following) > 0 {
				res.tableWhy = batchResultReason
			}
		}
		return err
	}
	if explain != nil {
		stepsErr := p.sess.RunExplain(sctx, *explain, func(sql string, took time.Duration, err error) {
			q.recordExplainStep(&p.cfg, p.database, sql, took, err)
		}, func(ctx context.Context) error { err = query(ctx); return err })
		switch {
		case read.cursor == nil:
			err = stepsErr
		case err == nil:
			// An After step failed: the plan shows, with why.
			batchErr = errors.Join(batchErr, stepsErr)
		}
	} else {
		err = query(sctx)
	}
	if err == nil {
		read.first, err = read.cursor.Fetch(p.pageSize)
		read.done = read.cursor.Done()
		read.rows = int64(len(read.first))
		if len(read.cursor.Columns) == 0 {
			res.rowsMode = false
			res.affected = -1
		}
		// MariaDB's Explain Analyze reads as the SELECT it runs.
		if explain != nil || strings.EqualFold(res.verb, "EXPLAIN") {
			read.first, read.following = readPlan(p.cfg.Engine, res, read.cursor, read.first, read.following)
			read.planRead = read.done
		}
	}
	if err == nil {
		err = batchErr
	}
	return read, err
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
