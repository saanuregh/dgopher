package db

import (
	"strconv"
	"strings"

	"dgopher/internal/lists"
)

// likeOperator is LIKE, or ILIKE ignoring case, with NOT for not.
func likeOperator(ignoreCase, not bool) string {
	op := "LIKE"
	if ignoreCase {
		op = "ILIKE"
	}
	if not {
		op = "NOT " + op
	}
	return " " + op + " "
}

// likeTextFilterSQL is the LIKE filter of standard SQL, with the
// backslash named as its escape.
func likeTextFilterSQL(column, pattern string, not bool) string {
	return "CAST(" + column + " AS TEXT)" + likeOperator(false, not) + pattern + ` ESCAPE '\'`
}

// jsonPathSQL reads a JSON column at a JSON path, $.a[0].b, with -> and
// ->>; backslashEscapes doubles the backslashes of the path's string.
func jsonPathSQL(column string, path []any, leaf, backslashEscapes bool) string {
	var b strings.Builder
	b.WriteString("$")
	for _, p := range path {
		switch x := p.(type) {
		case int:
			b.WriteString("[" + strconv.Itoa(x) + "]")
		case string:
			if plainJSONKey(x) {
				b.WriteString("." + x)
			} else {
				b.WriteString(`."` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(x) + `"`)
			}
		}
	}
	op := "->"
	if leaf {
		op = "->>"
	}
	text := b.String()
	if backslashEscapes {
		text = strings.ReplaceAll(text, `\`, `\\`)
	}
	return column + op + standardLiteral(text)
}

// plainJSONKey reports whether a key goes in a JSON path unquoted.
func plainJSONKey(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// Upsert is an insert of a row that updates the row of its key: Table,
// Columns, Keys and UpdatedColumns come quoted, and Values are the row's,
// written as SQL, one a column.
type Upsert struct {
	Table                string
	Columns, Values      []string
	Keys, UpdatedColumns []string
}

// InsertSQL is the row's plain insert.
func (u Upsert) InsertSQL() string {
	return "INSERT INTO " + u.Table + " (" + strings.Join(u.Columns, ", ") + ")\nVALUES (" + strings.Join(u.Values, ", ") + ")"
}

// upsertOnConflictSQL is the upsert of ON CONFLICT … EXCLUDED.
func upsertOnConflictSQL(u Upsert) string {
	conflict := u.InsertSQL() + "\nON CONFLICT (" + strings.Join(u.Keys, ", ") + ")"
	if len(u.UpdatedColumns) == 0 {
		return conflict + " DO NOTHING"
	}
	sets := lists.Map(u.UpdatedColumns, func(c string) string { return c + " = EXCLUDED." + c })
	return conflict + " DO UPDATE SET " + strings.Join(sets, ", ")
}

// LimitSQL limits a SELECT the app writes, starting "SELECT " or "SELECT
// DISTINCT ", to n rows, sep before a clause added at its end: LIMIT for
// an engine without SQL rules.
func LimitSQL(e Engine, query, sep string, n int) string {
	top, tail := limitAtEnd(n)
	if r, ok := SQL(e); ok {
		top, tail = r.RowLimit(n)
	}
	if top != "" {
		at := len("SELECT ")
		if strings.HasPrefix(query, "SELECT DISTINCT ") {
			at = len("SELECT DISTINCT ")
		}
		query = query[:at] + top + query[at:]
	}
	if tail != "" {
		query += sep + tail
	}
	return query
}

// TableSelectSQL is how a table's grid reads its rows: with *, unless a
// column is read as text (ShownColumnSQL), which then names each.
func TableSelectSQL(d Dialect, schema, table string, cols []Column) string {
	r := rulesOfDialect(d)
	list := make([]string, len(cols))
	shown := false
	for i, c := range cols {
		list[i] = d.Quote(c.Name)
		if expr := r.ShownColumnSQL(list[i], c.Type); expr != "" {
			list[i], shown = expr+" AS "+list[i], true
		}
	}
	if !shown {
		return "SELECT * FROM " + QualifiedName(d, schema, table)
	}
	return "SELECT " + strings.Join(list, ", ") + " FROM " + QualifiedName(d, schema, table)
}

// limitAtEnd limits rows with LIMIT, as most engines do.
func limitAtEnd(n int) (top, tail string) { return "", "LIMIT " + strconv.Itoa(n) }
