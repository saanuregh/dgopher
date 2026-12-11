package dataview

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/export"
)

func rowMatches(row []any, filter string) bool {
	for _, v := range row {
		if strings.Contains(strings.ToLower(db.Display(v)), filter) {
			return true
		}
	}
	return false
}

// compareValues orders values for sorting: NULLs first, numbers by value,
// the rest by their text.
func compareValues(a, b any) int {
	if a == nil || b == nil {
		switch {
		case a == nil && b == nil:
			return 0
		case a == nil:
			return -1
		}
		return 1
	}
	if fa, ok := db.Float(a); ok {
		if fb, ok := db.Float(b); ok {
			return cmp.Compare(fa, fb)
		}
	}
	if ta, ok := a.(time.Time); ok {
		if tb, ok := b.(time.Time); ok {
			return ta.Compare(tb)
		}
	}
	return strings.Compare(db.Display(a), db.Display(b))
}

// value returns a cell's value as shown: pending changes included.
func (g *Grid) value(src *Source, row, col int) (any, bool) {
	if row >= len(src.Rows) {
		if g.edits == nil {
			return nil, false
		}
		return g.edits.inserted[row-len(src.Rows)][col], true
	}
	if g.edits != nil {
		if v, ok := g.edits.updates[row][col]; ok {
			return v, true
		}
	}
	return src.Rows[row][col], false
}

// plainValue is a cell's value as shown, for copying out: unset and
// DEFAULT as nil, typed text as a string.
func (g *Grid) plainValue(src *Source, row, col int) any {
	v, _ := g.value(src, row, col)
	if v == unset || v == db.Default {
		return nil
	}
	if typed, ok := v.(db.Typed); ok {
		return string(typed)
	}
	return v
}

// PrettyValue indents JSON, and leaves other text as it is.
func PrettyValue(s string) string {
	if isJSONDocument(s) {
		var b bytes.Buffer
		if json.Indent(&b, []byte(strings.TrimSpace(s)), "", "  ") == nil {
			return b.String()
		}
	}
	return s
}

// isJSONDocument reports whether text, spaces around it aside, is a JSON
// object or array.
func isJSONDocument(s string) bool {
	trimmed := strings.TrimSpace(s)
	return len(trimmed) > 1 && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid([]byte(trimmed))
}

// SQLOptionsFor returns how rows of a connection are written as SQL.
func SQLOptionsFor(cn *connection.Conn, schema, table string) export.Options {
	opt := export.Options{Schema: schema, Table: table, Engine: cn.Config.Engine}
	if cn.DB() != nil {
		opt.Quote = cn.DB().Dialect.Quote
	}
	return opt
}

// numericColumn reports whether a column holds numbers, which the grid
// and the text presentation line up on the right, NULLs included. Its type
// says so; without one, as for an expression in SQLite, its first value
// that is not NULL does.
func (g *Grid) numericColumn(src *Source, col int) bool {
	if len(src.Cols) == 0 {
		return false
	}
	if g.numericFrom != &src.Cols[0] || g.numericRows != len(src.Rows) || len(g.numeric) != len(src.Cols) {
		g.numeric = make([]bool, len(src.Cols))
		for i := range src.Cols {
			g.numeric[i] = columnIsNumeric(src, i, false)
		}
		g.numericFrom, g.numericRows = &src.Cols[0], len(src.Rows)
	}
	return col < len(g.numeric) && g.numeric[col]
}

// columnIsNumeric reports whether a column holds numbers: its type names
// a number. Otherwise, with numericText (the chart), its first values that
// are not NULL all convert with db.Float, numeric text included, whatever
// its type; without (the grid), an untyped column's first value that is
// not NULL is a number, so a text column of digits stays text, left
// aligned.
func columnIsNumeric(src *Source, col int, numericText bool) bool {
	typ := src.Cols[col].Type
	if db.IsNumericType(typ) {
		return true
	}
	if !numericText {
		if typ != "" {
			return false
		}
		for _, row := range src.Rows[:min(len(src.Rows), 1000)] {
			if col < len(row) && row[col] != nil {
				return db.IsNumeric(row[col])
			}
		}
		return false
	}
	seen := 0
	for _, row := range src.Rows[:min(len(src.Rows), 20)] {
		if row[col] == nil {
			continue
		}
		if _, ok := db.Float(row[col]); !ok {
			return false
		}
		seen++
	}
	return seen > 0
}

// isMasked reports whether a column's values are hidden on screen.
func (g *Grid) isMasked(col int) bool { return col >= 0 && col < len(g.masked) && g.masked[col] }

// holdsText reports whether a column of the database's type typ holds
// text, so the empty text is one of its values; an unknown type counts.
func holdsText(typ string) bool {
	typ = strings.ToLower(typ)
	return typ == "" || slices.ContainsFunc([]string{"char", "text", "string", "clob"}, func(w string) bool {
		return strings.Contains(typ, w)
	})
}

// sliceBase returns a pointer to the first element of s, or nil if empty.
func sliceBase[T any](s []T) *T {
	if len(s) == 0 {
		return nil
	}
	return &s[0]
}

// sourceKey identifies a Source's identity, row count, and column slice header
// for per-frame view caches.
type sourceKey struct {
	src      *Source
	rows     int
	colsFrom *db.ColumnInfo
	colsLen  int
}

func (s *Source) cacheKey() sourceKey {
	return sourceKey{
		src:      s,
		rows:     len(s.Rows),
		colsFrom: sliceBase(s.Cols),
		colsLen:  len(s.Cols),
	}
}

type orderCacheKey struct {
	sourceKey
	inserted   int
	filter     string
	serverSort bool
}

type textCacheKey struct {
	orderGen uint64
	rows     int
}
