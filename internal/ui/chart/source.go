// Package chart draws bar, stacked bar, line, area, stacked area, scatter,
// pie and histogram charts over tabular rows.
package chart

import (
	"strings"

	"dgopher/internal/db"
)

// Source is what a grid or chart shows: the rows read so far.
type Source struct {
	Cols []db.ColumnInfo
	Rows [][]any
}

// SourceKey identifies a Source's identity, row count, and column slice header
// for per-frame view caches.
type SourceKey struct {
	src      *Source
	rows     int
	colsFrom *db.ColumnInfo
	colsLen  int
}

// SameSchema reports whether k and o refer to the same Source and column slice,
// regardless of row count.
func (k SourceKey) SameSchema(o SourceKey) bool {
	return k.src == o.src && k.colsFrom == o.colsFrom && k.colsLen == o.colsLen
}

// CacheKey returns the cache identity for s's current columns and rows.
func (s *Source) CacheKey() SourceKey {
	var colsFrom *db.ColumnInfo
	if len(s.Cols) > 0 {
		colsFrom = &s.Cols[0]
	}
	return SourceKey{
		src:      s,
		rows:     len(s.Rows),
		colsFrom: colsFrom,
		colsLen:  len(s.Cols),
	}
}

// ColumnIsNumeric reports whether a column holds numbers: its type names
// a number. Otherwise, with numericText (the chart), its first values that
// are not NULL all convert with db.Float, numeric text included, whatever
// its type; without (the grid), an untyped column's first value that is
// not NULL is a number, so a text column of digits stays text, left
// aligned.
func (s *Source) ColumnIsNumeric(col int, numericText bool) bool {
	typ := s.Cols[col].Type
	if db.IsNumericType(typ) {
		return true
	}
	if !numericText {
		if typ != "" {
			return false
		}
		for _, row := range s.Rows[:min(len(s.Rows), 1000)] {
			if col < len(row) && row[col] != nil {
				return db.IsNumeric(row[col])
			}
		}
		return false
	}
	seen := 0
	for _, row := range s.Rows[:min(len(s.Rows), 20)] {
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

// CellText is a value's text as a cell shows it: its first line, cut to
// max runes.
func CellText(s string, max int) string {
	// A cell is drawn every frame: a long value is read no further than
	// the runes that can show, and the one past them.
	n := 0
	for i := range s {
		if n > max {
			s = s[:i]
			break
		}
		n++
	}
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i] + " ⏎…"
	}
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "…"
	}
	return s
}
