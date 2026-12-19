package dataview

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/ui/host"
)

// lendSession lends the session to an export, on the terms Count takes
// it: once no result reads rows there and nothing else runs on it. The
// export holds it, as a count does, until it calls done.
func (v *Viewer) lendSession() (sess *db.Session, done func(), why string) {
	why = cmp.Or(v.source.CursorOpen(), v.sessionBusy())
	return host.LendSession(v.a, v.source.Session(), why, &v.sessionReads, func(own, inside db.TxState) {
		if v.sessionReads == 0 {
			v.readCancel = nil
		}
		v.bump()
		if !v.released {
			v.source.TxChanged(own, inside)
		}
	})
}

// distinctValues reads a column's most frequent values, under the
// rows' filter, on the server.
func (v *Viewer) distinctValues(col int, then func([]distinctValue, error)) {
	if err := v.checkFilter(v.where); err != nil {
		then(nil, err)
		return
	}
	name := v.dialect().Quote(v.src.Cols[col].Name)
	q := "SELECT " + name + ", count(*) AS n FROM " + v.from() + db.WhereClause(v.where)
	q = db.LimitSQL(v.dialect().Engine(), q+" GROUP BY "+name+" ORDER BY n DESC", " ", maxDistinct)
	v.queryRows(q, v.source.Args, maxDistinct, func(_ []string, rows [][]any, err error) {
		vals := make([]distinctValue, 0, len(rows))
		for _, r := range rows {
			var n int64
			fmt.Sscan(db.Display(r[1]), &n)
			vals = append(vals, distinctValue{v: r[0], count: n})
		}
		then(vals, err)
	})
}

// queryRows runs a read on the rows' connection, off the main thread,
// audited, and hands its rows to then on the main thread.
// It returns what stops the read, nil for one on the session, which
// stopping could abort the session's transaction.
func (v *Viewer) queryRows(q string, args []any, limit int, then func(cols []string, rows [][]any, err error)) (stop context.CancelFunc) {
	if v.source.CountOnSession {
		v.queryOnSession(q, args, limit, then)
		return nil
	}
	return v.queryOnPool(q, args, limit, then)
}

// queryOnPool runs queryRows' statement on a connection of the pool,
// never the editor's session, whose transaction it would join.
func (v *Viewer) queryOnPool(q string, args []any, limit int, then func(cols []string, rows [][]any, err error)) (stop context.CancelFunc) {
	poolOf := v.source.Conn.PoolFor(v.source.Database)
	cfg, database := v.source.Conn.Config, v.source.Database
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	host.BackgroundResetOnPanic(v.a, func() {
		if !v.released {
			then(nil, nil, errors.New("stopped on an internal error"))
		}
	}, func() func() {
		defer cancel()
		start := time.Now()
		var cols []string
		var out [][]any
		d, err := poolOf(ctx)
		if err == nil {
			var rows *sql.Rows
			if rows, err = d.SQL.QueryContext(ctx, q, args...); err == nil {
				if cols, err = rows.Columns(); err != nil {
					err = fmt.Errorf("reading the result's columns: %w", err)
				}
				for err == nil && rows.Next() && len(out) < limit {
					vals := make([]any, len(cols))
					ptrs := make([]any, len(cols))
					for i := range vals {
						ptrs[i] = &vals[i]
					}
					if err = rows.Scan(ptrs...); err != nil {
						break
					}
					for i, val := range vals {
						if b, ok := val.([]byte); ok && utf8.Valid(b) {
							vals[i] = string(b)
						}
					}
					out = append(out, vals)
				}
				if err == nil {
					err = rows.Err()
				}
				rows.Close()
			}
		}
		v.a.RecordRun(cfg, audit.KindStatement, database, q, int64(len(out)), time.Since(start), err)
		return func() {
			if v.released {
				return
			}
			then(cols, out, err)
		}
	})
	return cancel
}

// queryOnSession runs queryRows' statement on the session, once no result
// reads rows there and nothing else runs on it.
func (v *Viewer) queryOnSession(q string, args []any, limit int, then func(cols []string, rows [][]any, err error)) {
	why := cmp.Or(v.source.CursorOpen(), v.sessionBusy())
	sess := v.source.Session()
	if why == "" && sess == nil {
		why = "The editor's connection is not open."
	}
	if why != "" {
		then(nil, nil, errors.New(why))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	v.sessionReads++
	v.readCancel = cancel
	v.bump()
	cfg, database := v.source.Conn.Config, v.source.Database
	go func() {
		defer host.RecoverBackground(v.a.Post, v.a.ShowReport, func() {
			v.sessionReads--
			if v.sessionReads == 0 {
				v.readCancel = nil
			}
			v.bump()
			if !v.released {
				then(nil, nil, errors.New("stopped on an internal error"))
			}
		})
		start := time.Now()
		var cols []string
		var out [][]any
		c, err := sess.Query(ctx, q, args...)
		if err == nil {
			for _, col := range c.Columns {
				cols = append(cols, col.Name)
			}
			out, err = c.Fetch(limit)
			c.Close() // before its context ends: on MySQL that kills what the connection runs
		}
		cancel()
		v.a.RecordRun(cfg, audit.KindStatement, database, q, int64(len(out)), time.Since(start), err)
		own, inside := host.SessionTx(sess)
		v.a.Post(func() {
			v.sessionReads--
			if v.sessionReads == 0 {
				v.readCancel = nil
			}
			v.bump()
			if v.released {
				return
			}
			v.source.TxChanged(own, inside)
			v.noteReset(err)
			then(cols, out, err)
		})
	}()
}

// profileOnServer profiles every column over every row, under the
// filter, on the server: DuckDB summarizes them, the others count.
func (v *Viewer) profileOnServer(then func([]columnProfile, error)) {
	if err := v.checkFilter(v.where); err != nil {
		then(nil, err)
		return
	}
	e := v.dialect().Engine()
	cols := slices.Clone(v.src.Cols)
	if r, ok := db.SQL(e); ok {
		for i := range cols {
			// A column the table's rows read as text is profiled as the
			// table's type, which the profile reads.
			if typ := v.columnInfo(i).Type; r.ShownColumnSQL("c", typ) != "" {
				cols[i].Type = typ
			}
		}
	}
	q := db.ProfileSQL(v.dialect(), cols, v.from(), strings.TrimSpace(v.where))
	vf := v.a.Settings().ViewFormat
	keyByName := make(map[string]bool, len(cols))
	for i, c := range cols {
		if v.grid.isKeyCol(i) {
			keyByName[c.Name] = true
		}
	}
	format := func(colName string, x any) string {
		return cellText(vf.FormatColumn(x, colName, keyByName[colName]), 40)
	}
	v.queryRows(q, v.source.Args, 10_000, func(names []string, rows [][]any, err error) {
		if err != nil {
			then(nil, err)
			return
		}
		then(serverProfiles(e, cols, names, rows, format))
	})
}

// groupOnServer counts the rows, under their filter, by the values of
// columns.
func (v *Viewer) groupOnServer(cols []int, then func([]groupRow, error)) {
	if err := v.checkFilter(v.where); err != nil {
		then(nil, err)
		return
	}
	names := lists.Map(cols, func(c int) string { return v.dialect().Quote(v.src.Cols[c].Name) })
	list := strings.Join(names, ", ")
	q := "SELECT " + list + ", count(*) AS n FROM " + v.from() + db.WhereClause(v.where)
	q = db.LimitSQL(v.dialect().Engine(), q+" GROUP BY "+list+" ORDER BY n DESC", " ", 1000)
	v.queryRows(q, v.source.Args, 1000, func(_ []string, rows [][]any, err error) {
		var out []groupRow
		for _, r := range rows {
			var n int64
			fmt.Sscan(db.Display(r[len(r)-1]), &n)
			out = append(out, groupRow{vals: r[:len(r)-1], count: n})
		}
		then(out, err)
	})
}
