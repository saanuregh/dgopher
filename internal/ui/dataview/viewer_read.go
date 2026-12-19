package dataview

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
)

// RequestReload reads the rows again, once the user says what becomes of
// the pending changes, if any.
func (v *Viewer) RequestReload() {
	if v.applying {
		// The edits are being written: read the rows once they are.
		v.reloadAgain = true
		return
	}
	v.CheckPending(v.refresh, nil)
}

// refresh reads the rows again; a statement that writes runs again only
// through its owner, which asks first.
func (v *Viewer) refresh() {
	if !v.source.Reads && v.source.Rerun != nil {
		v.source.Rerun()
		return
	}
	v.reload()
}

// FetchAll reads every row left, a page at a time; with changes pending,
// once they are applied or discarded and the rows read again.
func (v *Viewer) FetchAll() {
	if v.grid.edits.count() == 0 {
		v.fetchingAll = true
		v.fetchStarted.Set(v.a.Now())
		v.bump()
		v.fetchMore()
		return
	}
	v.CheckPending(func() {
		v.allAfterRead = true
		v.reload()
	}, nil)
}

// stopFetchAll ends Fetch All once the page on its way is read: the rows
// stay, and the cursor reads on when asked. Its context is the rows'
// own, which ending would end the query, and on PostgreSQL the
// transaction it runs in.
func (v *Viewer) stopFetchAll() {
	v.fetchingAll, v.allAfterRead = false, false
	v.fetchStarted.Set(time.Time{})
	v.bump()
}

// countStopRefusal says why a count cannot be stopped, "" when it can: on
// DuckDB's one connection, ending its statement aborts the transaction
// open there.
func (v *Viewer) countStopRefusal() string {
	if r, ok := db.SQL(v.source.Conn.Config.Engine); !ok || !r.InterruptAbortsTransaction() || v.source.Conn.DB() == nil {
		return ""
	}
	if state, _ := v.source.Conn.DB().SharedTx(); state != db.TxNone {
		return "Stopping the count would abort the transaction open on " + v.source.Conn.Config.Name + "."
	}
	return ""
}

func (v *Viewer) qualified() string {
	return db.QualifiedName(v.dialect(), v.source.Table.Schema, v.source.Table.Name)
}

// from is what a query of the rows reads from: the table, or the
// statement as a subquery. A line ends the statement, which may end in a
// comment.
func (v *Viewer) from() string {
	if !v.source.Wrap {
		return v.qualified()
	}
	stmt := strings.TrimSpace(v.source.Statement)
	for strings.HasSuffix(stmt, ";") {
		stmt = strings.TrimSpace(strings.TrimSuffix(stmt, ";"))
	}
	return "(\n" + stmt + "\n) q"
}

// selectSQL is the query of the rows: a table's rows under the filter and
// order, a query's as run, or wrapped when filtered or sorted.
func (v *Viewer) selectSQL() string {
	var order []string
	for _, k := range v.restoredSort() {
		o := v.dialect().Quote(k.Column)
		if k.Desc {
			o += " DESC"
		}
		order = append(order, o)
	}
	for _, k := range sortKeys(v.grid.sortSig.Peek(), len(v.src.Cols)) {
		idx, _ := strconv.Atoi(k.Column)
		if v.sharedName(idx) {
			continue // the server could not tell which column
		}
		o := v.dialect().Quote(v.src.Cols[idx].Name)
		if k.Descending {
			o += " DESC"
		}
		order = append(order, o)
	}
	w := strings.TrimSpace(v.where)
	if v.source.Wrap && (w == "" && len(order) == 0 || !v.source.Reads) {
		return v.source.Statement
	}
	q := v.source.Statement
	if v.source.Wrap {
		q = "SELECT * FROM " + v.from()
	}
	q += db.WhereClause(w)
	r, isSQL := db.SQL(v.source.Conn.Config.Engine)
	if len(order) > 0 {
		q += " ORDER BY " + strings.Join(order, ", ")
	} else if key, _, err := v.keyColumns(); err == nil && !v.source.Wrap && (!isSQL || r.StableOrderByKey()) {
		// A stable order, so that pages and edits find the same rows.
		q += " ORDER BY " + db.QuoteNames(v.dialect(), key)
	}
	return q
}

// reload reads the first page of rows anew.
func (v *Viewer) reload() {
	if v.released {
		return
	}
	if v.loading {
		v.reloadAgain = true
		return
	}
	if err := v.checkFilter(v.where); err != nil {
		v.err, v.errHint = "Filter: "+err.Error(), ""
		v.allAfterRead = false
		v.bump()
		v.runAfterRead()
		return
	}
	if why := v.sessionBusy(); why != "" {
		v.a.ShowError("The rows were not read again", why)
		v.allAfterRead = false
		v.bump()
		v.runAfterRead()
		return
	}
	v.loading, v.err, v.errHint = true, "", ""
	v.loadStarted.Set(v.a.Now())
	v.fetchingAll = false
	v.fetchStarted.Set(time.Time{})
	v.sortRead = slices.Clone(v.grid.sortSig.Peek())
	v.bump()
	query := v.selectSQL()
	args := v.source.Args
	pageSize := v.a.Settings().PageSize
	closeOld := v.closer()
	ctx, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	sess, pool, database, cfg := v.source.Session(), v.source.Conn.DB(), v.source.Database, v.source.Conn.Config
	var adopt func(*db.Session) bool
	if sess == nil && v.source.AdoptSession != nil {
		adopt = v.source.AdoptSession()
	}
	go func() {
		defer host.RecoverBackground(v.a.Post, v.a.ShowReport, func() {
			v.loading = false
			v.loadStarted.Set(time.Time{})
			v.bump()
		})
		closeOld()
		start := time.Now()
		var err error
		if sess == nil {
			if sess, err = connection.OpenSession(ctx, pool, database); err == nil {
				if adopt != nil && !adopt(sess) {
					cancel()
					v.a.Post(func() {
						v.loading = false
						v.loadStarted.Set(time.Time{})
						v.bump()
					})
					return
				}
			}
		}
		var c *db.Cursor
		var rows [][]any
		if err == nil {
			c, err = sess.Query(ctx, query, args...)
		}
		if err == nil {
			rows, err = c.Fetch(pageSize)
		}
		elapsed := time.Since(start)
		v.a.RecordRun(cfg, audit.KindStatement, database, query, int64(len(rows)), elapsed, err)
		var own, inside db.TxState
		if sess != nil {
			own, inside = host.SessionTx(sess)
		}
		v.a.Post(func() {
			v.loading = false
			v.loadStarted.Set(time.Time{})
			if v.released {
				if c != nil {
					go func() {
						defer host.RecoverBackground(v.a.Post, v.a.ShowReport, nil)
						connection.CloseThenCancel([]*db.Cursor{c}, cancel)
					}()
				} else {
					cancel()
				}
				return
			}
			v.elapsed = elapsed
			v.source.TxChanged(own, inside)
			v.noteReset(err)
			if v.reloadAgain {
				v.reloadAgain = false
				defer v.reload()
			} else {
				defer v.runAfterRead()
			}
			if err != nil {
				v.err, v.errHint = err.Error(), db.ClassifyConnectError(err).Hint()
				v.allAfterRead = false
				v.bump()
				return
			}
			// The same rows read again: their order, column layout, and hidden
			// and pinned columns stay.
			sortBefore := slices.Clone(v.grid.sortSig.Peek())
			colLayout := v.grid.snapshotUserLayout()
			hidden, pinned := v.grid.hidden, v.grid.pinned
			kept := v.keepSelection()
			v.grid.reset()
			v.sortRead = sortBefore
			v.grid.sortSig.Set(sortBefore)
			v.grid.colLayout.Set(colLayout)
			v.grid.hidden, v.grid.pinned = hidden, pinned
			v.grid.edits.clear()
			v.cursor, v.src.Cols, v.src.Rows, v.done, v.truncated = c, c.Columns, rows, c.Done(), false
			v.bindColumns()
			v.grid.normalizeLayoutOrder(len(v.src.Cols))
			v.grid.bumpSchema()
			v.restoreSelection(kept)
			v.applyRestored()
			if s := v.chartAsked; s != nil && len(v.src.Cols) > 0 {
				v.chart.Use(*s, &v.src)
				v.chartAsked = nil
			}
			v.grid.Refresh(&v.src)
			v.chart.Refresh(&v.src)
			v.bump()
			if v.allAfterRead {
				v.allAfterRead = false
				v.fetchingAll = true
				v.fetchStarted.Set(v.a.Now())
				v.bump()
				v.fetchMore()
			}
		})
	}()
}

// noteReset tells the owner when err is a statement's refusal to run on
// the session's connection made again.
func (v *Viewer) noteReset(err error) {
	if errors.Is(err, db.ErrSessionReset) && v.source.SessionReset != nil {
		v.source.SessionReset()
	}
}

// runAfterRead runs what waited for the rows to be read again.
func (v *Viewer) runAfterRead() {
	if then := v.afterRead; then != nil {
		v.afterRead = nil
		then()
	}
}

// Adopt shows the first page of rows its owner already read from a
// cursor, which later pages come from; stop ends the cursor's context.
func (v *Viewer) Adopt(c *db.Cursor, rows [][]any, done bool, elapsed time.Duration, stop context.CancelFunc) {
	v.cursor, v.cancel = c, stop
	v.src.Cols, v.src.Rows, v.done, v.elapsed = c.Columns, rows, done, elapsed
	v.sortRead = slices.Clone(v.grid.sortSig.Peek())
	v.bindColumns()
	if s := v.chartAsked; s != nil && len(v.src.Cols) > 0 {
		v.chart.Use(*s, &v.src)
		v.chartAsked = nil
	}
	v.grid.Refresh(&v.src)
	v.chart.Refresh(&v.src)
	v.bump()
}

// CutShort ends the rows where they are: a later statement of the session
// closes, or closed, their cursor. The function it returns closes the
// cursor, off the main thread, before its context ends: on MySQL, the end
// of a context kills what its connection runs.
func (v *Viewer) CutShort() (closeCursor func()) {
	if !v.done {
		v.done, v.truncated = true, true
		v.bump()
	}
	return v.closer()
}

// Release stops the Viewer's work for an owner done with it: an apply on
// its way, and the cursor's reads, which the function it returns ends off
// the main thread.
func (v *Viewer) Release() (closeCursor func()) {
	v.released = true
	if v.applyCancel != nil {
		v.applyCancel()
	}
	if v.countStop != nil {
		v.countStop()
		v.countStop = nil
	}
	closeCursor = v.closer()
	v.cursor = nil
	return closeCursor
}

// closer closes the cursor, then ends its context.
func (v *Viewer) closer() func() {
	var cursors []*db.Cursor
	if v.cursor != nil {
		cursors = append(cursors, v.cursor)
	}
	cancel, readCancel := v.cancel, v.readCancel
	return func() {
		if readCancel != nil {
			readCancel()
		}
		connection.CloseThenCancel(cursors, cancel)
	}
}

func (v *Viewer) fetchMore() {
	// New rows are numbered after the rows read: no page may come between
	// while they or an edit are pending.
	if v.released || v.done || v.loading || v.cursor == nil || len(v.src.Rows) >= db.MaxRows || v.grid.edits.count() > 0 || v.grid.editing.Peek() != nil {
		if v.fetchingAll {
			v.fetchingAll = false
			v.fetchStarted.Set(time.Time{})
			v.bump()
		}
		return
	}
	v.loading = true
	v.bump()
	c := v.cursor
	n := min(v.a.Settings().PageSize, db.MaxRows-len(v.src.Rows))
	go func() {
		defer host.RecoverBackground(v.a.Post, v.a.ShowReport, func() {
			v.loading = false
			v.bump()
		})
		rows, err := c.Fetch(n)
		done := c.Done()
		v.a.Post(func() {
			v.loading = false
			if v.released || c != v.cursor {
				return
			}
			v.src.Rows = append(v.src.Rows, rows...)
			v.done = done || len(v.src.Rows) >= db.MaxRows
			v.truncated = !done && v.done
			switch {
			case errors.Is(err, db.ErrClosedEarly):
				v.done, v.truncated, v.fetchingAll = true, true, false
				v.fetchStarted.Set(time.Time{})
			case err != nil:
				v.err, v.errHint = err.Error(), db.ClassifyConnectError(err).Hint()
				v.fetchingAll = false
				v.fetchStarted.Set(time.Time{})
			}
			if v.done {
				v.fetchingAll = false
				v.fetchStarted.Set(time.Time{})
			}
			v.grid.Refresh(&v.src)
			v.chart.Refresh(&v.src)
			v.bump()
			if v.fetchingAll {
				v.fetchMore()
			}
		})
	}()
}

func (v *Viewer) countRows() {
	if err := v.checkFilter(v.where); err != nil {
		v.err, v.errHint = "Filter: "+err.Error(), ""
		v.bump()
		return
	}
	query := "SELECT COUNT(*) FROM " + v.from() + db.WhereClause(v.where)
	v.counting = true
	v.countStarted.Set(v.a.Now())
	v.bump()
	v.countStop = v.queryRows(query, v.source.Args, 1, func(_ []string, rows [][]any, err error) {
		v.counting, v.countStop = false, nil
		v.countStarted.Set(time.Time{})
		if errors.Is(err, context.Canceled) {
			v.bump()
			return // stopped: Count is offered again
		}
		if err == nil && (len(rows) != 1 || len(rows[0]) != 1) {
			err = errors.New("the count returned no value")
		}
		if err != nil {
			v.bump()
			r := widgets.ErrorReportOf("Could not count the rows", err)
			r.Actions = []widgets.ErrorAction{{Label: "Retry", Run: v.countRows}}
			v.a.ShowReport(r)
			return
		}
		v.count = 0
		fmt.Sscan(db.Display(rows[0][0]), &v.count)
		v.bump()
	})
}
