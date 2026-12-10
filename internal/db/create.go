package db

import (
	"strings"

	"dgopher/internal/lists"
)

// NewColumn is a column of a table to create.
type NewColumn struct {
	Name, Type string
}

// CreateTableSQL writes the statement creating a table of columns. On
// ClickHouse every column may hold NULL, as a file's may, and the table
// is a MergeTree, kept in the order the rows came.
func CreateTableSQL(d Dialect, schema, table string, cols []NewColumn) string {
	r := rulesOfDialect(d)
	defs := make([]string, len(cols))
	for i, c := range cols {
		typ := c.Type
		if r.nullableWrapper() && !strings.HasPrefix(typ, "Nullable(") {
			typ = "Nullable(" + typ + ")"
		}
		defs[i] = "  " + d.Quote(c.Name) + " " + typ
	}
	return "CREATE TABLE " + QualifiedName(d, schema, table) + " (\n" + strings.Join(defs, ",\n") + "\n)" + r.createTableSuffix(d, TableDesign{}, nil)
}

// InsertBatch is how many rows of cols columns a multi-row INSERT holds:
// at most a thousand, within the parameters a statement of the engine may
// have.
func InsertBatch(e Engine, cols int) int {
	params := 65535
	if r, ok := SQL(e); ok {
		params = r.maxParameters()
	}
	return max(1, min(1000, params/max(1, cols)))
}

// InsertRows writes one INSERT of rows into cols, whose values are Typed
// text the statement casts to their columns, or nil for NULL.
func (t *EditTarget) InsertRows(cols []Column, rows [][]any) Statement {
	names := lists.Map(cols, func(c Column) string { return t.Dialect.Quote(c.Name) })
	var args []any
	tuples := make([]string, len(rows))
	vals := make([]string, len(cols))
	for r, row := range rows {
		for i, c := range cols {
			vals[i] = t.value(c, row[i], &args)
		}
		tuples[r] = "(" + strings.Join(vals, ", ") + ")"
	}
	return Statement{SQL: "INSERT INTO " + QualifiedName(t.Dialect, t.Schema, t.Table) + " (" + strings.Join(names, ", ") + ") VALUES " + strings.Join(tuples, ", "),
		Args: args, Want: -1}
}

// RenameObjectSQL writes the statement renaming a table or a view.
func RenameObjectSQL(d Dialect, obj Object, name string) (string, error) {
	return rulesOfDialect(d).RenameObjectSQL(obj, name)
}

// renameTableSQL renames with RENAME TABLE, which renames views too, and
// may move between databases: the new name stays in the same one.
func renameTableSQL(d Dialect, obj Object, name string) string {
	return "RENAME TABLE " + QualifiedName(d, obj.Schema, obj.Name) + " TO " + QualifiedName(d, obj.Schema, name)
}

// alterRenameSQL renames an object with ALTER, as standard SQL does.
func alterRenameSQL(d Dialect, obj Object, name string) string {
	kind := "TABLE"
	switch obj.Kind {
	case KindView:
		kind = "VIEW"
	case KindMaterializedView:
		kind = "MATERIALIZED VIEW"
	case KindForeignTable:
		kind = "FOREIGN TABLE"
	}
	return "ALTER " + kind + " " + QualifiedName(d, obj.Schema, obj.Name) + " RENAME TO " + d.Quote(name)
}

// RenameColumnSQL writes the statement renaming a column of a table.
func RenameColumnSQL(d Dialect, schema, table, column, name string) string {
	return rulesOfDialect(d).RenameColumnSQL(d, schema, table, column, name)
}

// CopyDesign is the design of a table to copy another's rows into, on
// the same engine or another: the same columns, as nullable, the same
// primary key, typed as the target holds their values exactly; on the
// same engine, as they were.
func CopyDesign(from Engine, cols []Column, to Engine, schema, table string) TableDesign {
	t := TableDesign{Schema: schema, Name: table}
	r, ok := SQL(to)
	wrapsNullable := ok && r.nullableWrapper()
	for _, c := range cols {
		typ := c.Type
		switch {
		case from != to:
			typ = ColumnType(to, CanonicalType(from, c.Type))
		case wrapsNullable:
			// The design writes Nullable itself, from Nullable.
			if inner, ok := strings.CutPrefix(typ, "Nullable("); ok {
				typ = strings.TrimSuffix(inner, ")")
			}
		}
		t.Columns = append(t.Columns, ColumnDesign{Name: c.Name, Type: typ, Nullable: c.Nullable && !c.PrimaryKey, PrimaryKey: c.PrimaryKey})
	}
	return t
}
