package db

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/lists"
)

// TableStatements writes SQL for rows of a table, with their values as
// literals, for the user to copy or run.
type TableStatements struct {
	Dialect       Dialect
	Engine        Engine
	Schema, Table string
	// Key names the table's unique key; without one a row is matched on
	// every column.
	Key []string
}

const noKeyNote = "-- No unique key: the row is matched on every column.\n"

func (s TableStatements) name() string { return QualifiedName(s.Dialect, s.Schema, s.Table) }

func (s TableStatements) lit(v any) string { return Literal(s.Engine, v) }

// match is the condition that finds a row: by its key, else by every
// column, NULLs compared with IS NULL.
func (s TableStatements) match(cols []ColumnInfo, row []any) string {
	var parts []string
	for i, c := range cols {
		if s.Key != nil && !slices.Contains(s.Key, c.Name) {
			continue
		}
		v := row[i]
		if v == nil {
			parts = append(parts, s.Dialect.Quote(c.Name)+" IS NULL")
			continue
		}
		parts = append(parts, s.Dialect.Quote(c.Name)+" = "+s.lit(v))
	}
	return strings.Join(parts, " AND ")
}

// Rows writes a "select", "insert", "update" or "delete" of rows, whose
// columns are cols.
func (s TableStatements) Rows(kind string, cols []ColumnInfo, rows [][]any) string {
	if len(s.Key) == 0 || slices.ContainsFunc(s.Key, func(k string) bool {
		return !slices.ContainsFunc(cols, func(c ColumnInfo) bool { return c.Name == k })
	}) {
		s.Key = nil
	}
	var out []string
	note := ""
	if s.Key == nil && kind != "insert" {
		note = noKeyNote
	}
	quoted := lists.Map(cols, func(c ColumnInfo) string { return s.Dialect.Quote(c.Name) })
	switch kind {
	case "select":
		if len(s.Key) == 1 {
			col := slices.IndexFunc(cols, func(c ColumnInfo) bool { return c.Name == s.Key[0] })
			var vals []string
			hasNull := false
			for _, r := range rows {
				if r[col] == nil {
					hasNull = true
					continue
				}
				vals = append(vals, s.lit(r[col]))
			}
			key := s.Dialect.Quote(s.Key[0])
			switch {
			case len(vals) > 0 && hasNull:
				return "SELECT * FROM " + s.name() + " WHERE " + key + " IN (" + strings.Join(vals, ", ") + ") OR " + key + " IS NULL;"
			case hasNull:
				return "SELECT * FROM " + s.name() + " WHERE " + key + " IS NULL;"
			default:
				return "SELECT * FROM " + s.name() + " WHERE " + key + " IN (" + strings.Join(vals, ", ") + ");"
			}
		}
		conds := lists.Map(rows, func(r []any) string { return "(" + s.match(cols, r) + ")" })
		return note + "SELECT * FROM " + s.name() + " WHERE " + strings.Join(conds, "\n   OR ") + ";"
	case "insert":
		for _, r := range rows {
			vals := make([]string, len(cols))
			for i := range cols {
				vals[i] = s.lit(r[i])
			}
			out = append(out, "INSERT INTO "+s.name()+" ("+strings.Join(quoted, ", ")+") VALUES ("+strings.Join(vals, ", ")+");")
		}
	case "update":
		for _, r := range rows {
			var sets []string
			for i, c := range cols {
				if s.Key != nil && slices.Contains(s.Key, c.Name) {
					continue
				}
				sets = append(sets, quoted[i]+" = "+s.lit(r[i]))
			}
			out = append(out, "UPDATE "+s.name()+" SET "+strings.Join(sets, ", ")+" WHERE "+s.match(cols, r)+";")
		}
	case "delete":
		for _, r := range rows {
			out = append(out, "DELETE FROM "+s.name()+" WHERE "+s.match(cols, r)+";")
		}
	}
	return note + strings.Join(out, "\n")
}

// Template writes a statement for the table, its values as :name
// parameters for the parameters dialog to ask: "select", "insert",
// "update", "delete", "upsert", or "join" with the tables its foreign
// keys point at.
func (s TableStatements) Template(kind string, cols []ColumnInfo, fks []ForeignKey) string {
	quoted := make([]string, len(cols))
	params := make([]string, len(cols))
	for i, c := range cols {
		quoted[i], params[i] = s.Dialect.Quote(c.Name), ":"+paramName(c.Name)
	}
	keyMatch := func() string {
		parts := lists.Map(s.Key, func(k string) string { return s.Dialect.Quote(k) + " = :" + paramName(k) })
		return strings.Join(parts, " AND ")
	}
	var sets, updated []string
	for i, c := range cols {
		if slices.Contains(s.Key, c.Name) {
			continue
		}
		sets = append(sets, quoted[i]+" = "+params[i])
		updated = append(updated, quoted[i])
	}
	insert := "INSERT INTO " + s.name() + " (" + strings.Join(quoted, ", ") + ")\nVALUES (" + strings.Join(params, ", ") + ")"
	switch kind {
	case "select":
		return "SELECT " + strings.Join(quoted, ", ") + "\nFROM " + s.name() + ";"
	case "insert":
		return insert + ";"
	case "update":
		if len(sets) == 0 {
			return "-- Every column is in the key: there is nothing to update."
		}
		if s.Key == nil {
			return noKeyNote + "UPDATE " + s.name() + "\nSET " + strings.Join(sets, ", ") + "\nWHERE ;"
		}
		return "UPDATE " + s.name() + "\nSET " + strings.Join(sets, ", ") + "\nWHERE " + keyMatch() + ";"
	case "delete":
		if s.Key == nil {
			return noKeyNote + "DELETE FROM " + s.name() + "\nWHERE ;"
		}
		return "DELETE FROM " + s.name() + "\nWHERE " + keyMatch() + ";"
	case "upsert":
		if s.Key == nil {
			return "-- No unique key: the database cannot tell an existing row from a new one.\n" + insert + ";"
		}
		keys := lists.Map(s.Key, func(k string) string { return s.Dialect.Quote(k) })
		r, ok := SQL(s.Engine)
		if !ok {
			// Unreached: s.Dialect, which quoted the keys, is the engine's.
			return insert + ";"
		}
		return r.UpsertSQL(Upsert{Table: s.name(), Columns: quoted, Values: params, Keys: keys, UpdatedColumns: updated}) + ";"
	case "join":
		var b strings.Builder
		b.WriteString("SELECT *\nFROM " + s.name() + " t")
		used := map[string]int{"t": 1}
		for _, fk := range fks {
			schema := cmp.Or(fk.RefSchema, s.Schema)
			// Quoted, as a table may be named as a keyword; numbered when a
			// table is joined twice.
			name := fk.RefTable
			if used[name]++; used[name] > 1 {
				name = fmt.Sprintf("%s_%d", name, used[name])
			}
			alias := s.Dialect.Quote(name)
			var on []string
			for i, col := range fk.Columns {
				if i < len(fk.RefColumns) {
					on = append(on, alias+"."+s.Dialect.Quote(fk.RefColumns[i])+" = t."+s.Dialect.Quote(col))
				}
			}
			b.WriteString("\nJOIN " + QualifiedName(s.Dialect, schema, fk.RefTable) + " " + alias + " ON " + strings.Join(on, " AND "))
		}
		return b.String() + ";"
	}
	return ""
}

// paramName is a column's name as a :name parameter can write it.
func paramName(column string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '_'
	}, column)
}
