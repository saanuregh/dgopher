package dataview

import (
	"bytes"
	"cmp"
	"encoding/json"
	"math/big"
	"slices"
	"strconv"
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
	if fa, ok := toFloat(a); ok {
		if fb, ok := toFloat(b); ok {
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

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case int64:
		return float64(x), true
	case int32:
		return float64(x), true
	case int:
		return float64(x), true
	case uint64:
		return float64(x), true
	case uint32:
		return float64(x), true
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case *big.Int:
		f, _ := new(big.Float).SetInt(x).Float64()
		return f, true
	case string:
		if f, err := strconv.ParseFloat(x, 64); err == nil {
			return f, true
		}
	}
	return 0, false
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
	trimmed := strings.TrimSpace(s)
	if len(trimmed) > 1 && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid([]byte(trimmed)) {
		var b bytes.Buffer
		if json.Indent(&b, []byte(trimmed), "", "  ") == nil {
			return b.String()
		}
	}
	return s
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
		for i, c := range src.Cols {
			if c.Type != "" {
				g.numeric[i] = db.IsNumericType(c.Type)
				continue
			}
			for _, row := range src.Rows[:min(len(src.Rows), 1000)] {
				if i < len(row) && row[i] != nil {
					g.numeric[i] = db.IsNumeric(row[i])
					break
				}
			}
		}
		g.numericFrom, g.numericRows = &src.Cols[0], len(src.Rows)
	}
	return col < len(g.numeric) && g.numeric[col]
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
