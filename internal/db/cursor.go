package db

import (
	"database/sql"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/duckdb/duckdb-go/v2"
)

// MaxRows is how many rows of a result the app keeps, so that a careless
// SELECT * of a huge table cannot exhaust memory.
const MaxRows = 200_000

// ColumnInfo describes a column of a result.
type ColumnInfo struct {
	Name string
	Type string // the database's name for its type, as VARCHAR
}

// Cursor reads the rows of a query a page at a time.
type Cursor struct {
	Columns []ColumnInfo

	mu             sync.Mutex
	rows           *sql.Rows
	buffered       [][]any // rows read ahead, served before rows
	binary         []bool
	bytesAreBinary bool
	done           bool
	// truncated is set when reading ahead stopped at its limit with rows
	// left.
	truncated bool
	watch     *cancelWatch
	err       error
	// finished is set once the cursor let its connection go, read
	// without the lock, which a page being read holds.
	finished atomic.Bool
	// pool is the pool whose use a page read counts as (DB.LastUsed).
	pool *DB
	// batch: more results may follow the cursor's in its statement, as
	// those of a T-SQL batch, whose errors are the cursor's too.
	batch bool
}

// newCursor reads rows. bytesAreBinary is set for a driver whose []byte
// values are binary whatever their column declares, as SQLite's, which
// keeps each value's own type.
func newCursor(rows *sql.Rows, watch *cancelWatch, bytesAreBinary bool) (*Cursor, error) {
	c := &Cursor{rows: rows, watch: watch, bytesAreBinary: bytesAreBinary}
	if err := c.readColumns(); err != nil {
		rows.Close()
		watch.stop()
		return nil, watch.cancelled(err)
	}
	if len(c.Columns) == 0 {
		c.finish()
	}
	return c, nil
}

// readColumns reads the columns of the rows' current result.
func (c *Cursor) readColumns() error {
	types, err := c.rows.ColumnTypes()
	if err != nil {
		return err
	}
	c.Columns, c.binary = nil, make([]bool, len(types))
	for i, t := range types {
		name := strings.ToUpper(t.DatabaseTypeName())
		c.Columns = append(c.Columns, ColumnInfo{Name: t.Name(), Type: name})
		c.binary[i] = c.bytesAreBinary || isBinaryType(name)
	}
	return nil
}

// ReadAll reads the cursor's rows ahead, up to n, then each result that
// follows them in the statement, as a T-SQL batch's, up to n rows each,
// as cursors of their own: the statement ran to its end, and the
// connection is free. The first error of any is the cursor's; rows past
// n are read and dropped (Truncated).
func (c *Cursor) ReadAll(n int) ([]*Cursor, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		return nil, c.err
	}
	var following []*Cursor
	rows, err := c.readResult(n)
	c.buffered = rows
	for err == nil && c.rows.NextResultSet() {
		next := &Cursor{rows: c.rows, watch: c.watch, bytesAreBinary: c.bytesAreBinary, done: true, pool: c.pool}
		next.finished.Store(true)
		if err = next.readColumns(); err != nil {
			break
		}
		next.buffered, err = next.readResult(n)
		next.truncated, next.err = len(next.buffered) > n, err
		next.buffered = next.buffered[:min(n, len(next.buffered))]
		following = append(following, next)
	}
	if err == nil {
		err = c.rows.Err()
	}
	c.truncated = len(c.buffered) > n
	c.buffered = c.buffered[:min(n, len(c.buffered))]
	c.err = err
	c.finish()
	c.err = c.watch.cancelled(c.err)
	if c.err == nil {
		c.err = c.watch.ranPastCancel()
	}
	return following, c.err
}

// readResult reads up to n+1 rows of the current result, then reads the
// rest of it, dropping them, to come to the next.
func (c *Cursor) readResult(n int) ([][]any, error) {
	var out [][]any
	for c.rows.Next() {
		if len(out) > n {
			continue
		}
		vals, err := c.scan()
		if err != nil {
			return out, err
		}
		out = append(out, vals)
	}
	return out, c.rows.Err()
}

// skipFollowing reads and drops the results that follow the cursor's in
// its statement, for the first error of any.
func (c *Cursor) skipFollowing() error {
	for c.rows.NextResultSet() {
		for c.rows.Next() {
		}
		if err := c.rows.Err(); err != nil {
			return err
		}
	}
	return c.rows.Err()
}

func isBinaryType(name string) bool {
	switch {
	case name == "BYTEA", strings.Contains(name, "BLOB"), strings.Contains(name, "BINARY"), name == "GEOMETRY", name == "BIT", name == "RAW",
		name == "GEOGRAPHY", name == "HIERARCHYID", name == "IMAGE", name == "UNIQUEIDENTIFIER":
		return true
	}
	return false
}

// Fetch reads up to n more rows; it returns fewer at the end, after which
// Done reports true.
func (c *Cursor) Fetch(n int) ([][]any, error) {
	if c.pool != nil {
		c.pool.touch()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.buffered) > 0 {
		k := min(n, len(c.buffered))
		out := c.buffered[:k:k]
		c.buffered = c.buffered[k:]
		return out, nil
	}
	if c.done {
		return nil, c.err
	}
	return c.read(n)
}

// buffer reads up to n rows ahead and lets the connection go.
func (c *Cursor) buffer(n int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	rows, err := c.read(n + 1)
	if len(rows) > n {
		rows, c.truncated = rows[:n], true
	}
	c.buffered = rows
	c.finish()
	return err
}

func (c *Cursor) read(n int) ([][]any, error) {
	out := make([][]any, 0, min(n, 1024))
	for len(out) < n {
		if !c.rows.Next() {
			c.err = c.rows.Err()
			if c.err == nil && c.batch {
				c.err = c.skipFollowing()
			}
			c.finish()
			c.err = c.watch.cancelled(c.err)
			if c.err == nil {
				c.err = c.watch.ranPastCancel()
			}
			return out, c.err
		}
		vals, err := c.scan()
		if err != nil {
			c.err = err
			c.finish()
			c.err = c.watch.cancelled(c.err)
			return out, c.err
		}
		out = append(out, vals)
	}
	return out, nil
}

// scan reads the current row's values, as the app shows them.
func (c *Cursor) scan() ([]any, error) {
	vals := make([]any, len(c.Columns))
	ptrs := make([]any, len(vals))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := c.rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	for i, v := range vals {
		vals[i] = oracleValue(c.Columns[i].Type, sqlserverValue(c.Columns[i].Type, duckValue(c.Columns[i].Type, v)))
		v = vals[i]
		// MySQL's text protocol sends every value as bytes: text is
		// text unless the column holds binary data.
		if b, ok := v.([]byte); ok && !c.binary[i] && utf8.Valid(b) {
			vals[i] = string(b)
		} else if ok {
			vals[i] = append([]byte(nil), b...)
		}
	}
	return vals, nil
}

// duckValue turns what DuckDB's driver gives for a UUID (16 bytes) and a
// TIME (a time on 1 January of year 1) into their text.
func duckValue(typ string, v any) any {
	switch x := v.(type) {
	case []byte:
		if typ == "UUID" && len(x) == 16 {
			u := duckdb.UUID(x)
			return u.String()
		}
	case time.Time:
		if typ == "TIME" && x.Year() == 1 && x.YearDay() == 1 {
			// To SQL Server's 100 ns; DuckDB's microseconds read the same.
			return x.Format("15:04:05.9999999")
		}
	}
	return v
}

func (c *Cursor) failed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err != nil
}

// Done reports whether every row has been read.
func (c *Cursor) Done() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.done && len(c.buffered) == 0
}

func (c *Cursor) finish() {
	if c.done {
		return
	}
	c.done = true
	c.rows.Close()
	c.watch.stop()
	c.finished.Store(true)
}

// HoldsConnection reports rows still to read from the server, which keep
// the session's connection: a statement on it would end them. A cursor
// that read its rows ahead holds none.
func (c *Cursor) HoldsConnection() bool { return !c.finished.Load() }

// abandon closes the cursor for a later statement: reading it again
// reports that it was cut short.
func (c *Cursor) abandon() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.done {
		c.err = ErrClosedEarly
	}
	c.finish()
}

// Err returns why the cursor stopped early, nil when it read every row.
func (c *Cursor) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close stops reading the rows.
func (c *Cursor) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finish()
}

// Truncated reports whether the rows stopped at MaxRows with more left,
// as on a database of one connection, which reads its rows ahead.
func (c *Cursor) Truncated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.truncated
}
