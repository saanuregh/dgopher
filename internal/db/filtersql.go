package db

import "strings"

// ConditionSQL writes a condition on a column already written as SQL, as
// a joined table's, alias.column: op is "=", "<>", ">", ">=", "<", "<=",
// "null", "notnull", "contains", "notcontains", "prefix", "suffix", "in",
// "notin" or "between", and values are what it compares with.
func ConditionSQL(e Engine, col, op string, values []any) string {
	lit := func(v any) string { return Literal(e, v) }
	switch op {
	case "null":
		return col + " IS NULL"
	case "notnull":
		return col + " IS NOT NULL"
	case "in", "notin":
		var vals []string
		null := false
		for _, v := range values {
			if v == nil {
				null = true
				continue
			}
			vals = append(vals, lit(v))
		}
		list := " (" + strings.Join(vals, ", ") + ")"
		if op == "notin" {
			// A row with NULL stays unless NULL is one of the values left out.
			switch {
			case null && len(vals) == 0:
				return col + " IS NOT NULL"
			case null:
				return col + " NOT IN" + list
			}
			return "(" + col + " NOT IN" + list + " OR " + col + " IS NULL)"
		}
		switch {
		case null && len(vals) == 0:
			return col + " IS NULL"
		case null:
			return "(" + col + " IN" + list + " OR " + col + " IS NULL)"
		}
		return col + " IN" + list
	case "contains":
		return LikeSQL(e, col, "%", values[0], "%", false)
	case "notcontains":
		return LikeSQL(e, col, "%", values[0], "%", true)
	case "prefix":
		return LikeSQL(e, col, "", values[0], "%", false)
	case "suffix":
		return LikeSQL(e, col, "%", values[0], "", false)
	case "between":
		return col + " BETWEEN " + lit(values[0]) + " AND " + lit(values[1])
	}
	return col + " " + op + " " + lit(values[0])
}

// LikeSQL matches a column's text, ignoring case where the engine can,
// against a value with wildcards before and after it: the value's own %
// and _ are text, escaped with a backslash, the escape of PostgreSQL,
// MySQL and ClickHouse, and named for SQLite and DuckDB, which have none.
func LikeSQL(e Engine, col, before string, value any, after string, not bool) string {
	r, ok := SQL(e)
	if !ok {
		// Unreached: every caller quotes col with the engine's Dialect,
		// which only an engine with SQL rules has.
		return ""
	}
	escaped := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(Display(value))
	return r.LikeFilterSQL(col, Literal(e, before+escaped+after), not)
}

// WhereClause is "" for no filter, or " WHERE " and the trimmed filter.
func WhereClause(w string) string {
	if w = strings.TrimSpace(w); w == "" {
		return ""
	}
	return " WHERE " + w
}
