package db

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ColumnProfile is what the server tells of a column's values
// (ProfileSQL).
type ColumnProfile struct {
	Name, Type   string
	Count, Nulls int64 // values, NULL included; NULLs
	Distinct     int64 // -1 when not known; approximate
	// Min, Max, Avg and Median are formatted; "" when not known, Avg for
	// a column that is not of numbers.
	Min, Max, Avg, Median string
}

// ProfileSQL is the statement profiling every column of the rows of from
// on the server, whose rows ReadProfiles reads: DuckDB summarizes them
// itself; the others count, and find the bounds of what they can
// compare.
func ProfileSQL(d Dialect, cols []ColumnInfo, from, where string) string {
	r, ok := SQL(d.Engine())
	if ok && r.ProfilesInOneQuery() {
		return "SUMMARIZE SELECT * FROM " + from + WhereClause(where)
	}
	parts := []string{"count(*)"}
	for _, c := range cols {
		col := d.Quote(c.Name)
		count, null := "count("+col+")", "NULL"
		if ok {
			count, null = r.CountSQL(col, c.Type), r.NullSQL()
		}
		if !ok || r.Comparable(c.Type) {
			parts = append(parts, count, "count(DISTINCT "+col+")", "min("+col+")", "max("+col+")")
		} else {
			parts = append(parts, count, null, null, null)
		}
		if IsNumericType(c.Type) {
			parts = append(parts, "avg("+col+")")
		} else {
			parts = append(parts, null)
		}
	}
	return "SELECT " + strings.Join(parts, ", ") + " FROM " + from + WhereClause(where)
}

// ReadProfiles reads the rows of ProfileSQL, given their columns' names,
// its values formatted by format(colName, value).
func ReadProfiles(e Engine, cols []ColumnInfo, names []string, rows [][]any, format func(colName string, v any) string) ([]ColumnProfile, error) {
	text := func(colName string, v any) string {
		if v == nil {
			return ""
		}
		return format(colName, v)
	}
	num := func(v any) int64 {
		n, _ := strconv.ParseInt(Display(v), 10, 64)
		return n
	}
	if r, ok := SQL(e); ok && r.ProfilesInOneQuery() {
		// One row a column: column_name, column_type, min, max,
		// approx_unique, avg, std, q25, q50, q75, count, null_percentage.
		at := map[string]int{}
		for i, n := range names {
			at[n] = i
		}
		out := make([]ColumnProfile, 0, len(rows))
		for _, r := range rows {
			name := Display(r[at["column_name"]])
			p := ColumnProfile{Name: name, Type: Display(r[at["column_type"]]),
				Min: text(name, r[at["min"]]), Max: text(name, r[at["max"]]), Avg: text(name, r[at["avg"]]), Median: text(name, r[at["q50"]]),
				Count: num(r[at["count"]]), Distinct: num(r[at["approx_unique"]])}
			pct, _ := strconv.ParseFloat(Display(r[at["null_percentage"]]), 64)
			p.Nulls = int64(math.Round(pct / 100 * float64(p.Count)))
			out = append(out, p)
		}
		return out, nil
	}
	if len(rows) != 1 || len(rows[0]) != 1+5*len(cols) {
		return nil, fmt.Errorf("the profile came back as %d rows", len(rows))
	}
	r := rows[0]
	total := num(r[0])
	out := make([]ColumnProfile, len(cols))
	for i, c := range cols {
		v := r[1+5*i:]
		p := ColumnProfile{Name: c.Name, Type: c.Type, Count: total, Nulls: total - num(v[0]), Distinct: -1,
			Min: text(c.Name, v[2]), Max: text(c.Name, v[3]), Avg: text(c.Name, v[4])}
		if v[1] != nil {
			p.Distinct = num(v[1])
		}
		out[i] = p
	}
	return out, nil
}
