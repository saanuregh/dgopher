package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

type duckdbDialect struct{}

func (duckdbDialect) Engine() Engine           { return DuckDB }
func (duckdbDialect) Quote(s string) string    { return quoteDouble(s) }
func (duckdbDialect) Placeholder(int) string   { return "?" }
func (duckdbDialect) Editable() (bool, string) { return true, "" }

func (duckdbDialect) Databases(context.Context, Querier) ([]string, error) { return nil, nil }

func (duckdbDialect) CurrentSchema(ctx context.Context, q Querier) (string, error) {
	return queryString(ctx, q, `SELECT current_schema()`)
}

func (duckdbDialect) Schemas(ctx context.Context, q Querier) ([]string, error) {
	return queryStrings(ctx, q, `SELECT schema_name FROM duckdb_schemas()
WHERE database_name = current_database() AND schema_name NOT IN ('information_schema', 'pg_catalog')
ORDER BY schema_name <> 'main', schema_name`)
}

func (duckdbDialect) Objects(ctx context.Context, q Querier, schema string) ([]Object, error) {
	return scanAll(ctx, q, `SELECT table_name, 'table', estimated_size, COALESCE(comment, '') FROM duckdb_tables()
WHERE database_name = current_database() AND schema_name = ? AND NOT internal
UNION ALL
SELECT view_name, 'view', -1, COALESCE(comment, '') FROM duckdb_views()
WHERE database_name = current_database() AND schema_name = ? AND NOT internal
ORDER BY 1`, []any{schema, schema}, func(scan func(...any) error) (Object, error) {
		o := Object{Schema: schema, Bytes: -1}
		var kind string
		var rows sql.NullInt64
		if err := scan(&o.Name, &kind, &rows, &o.Comment); err != nil {
			return o, err
		}
		o.Rows = -1
		if rows.Valid {
			o.Rows = rows.Int64
		}
		o.Kind = KindTable
		if kind == "view" {
			o.Kind = KindView
		}
		return o, nil
	})
}

// primaryKey returns the columns of a DuckDB table's primary key.
func (duckdbDialect) primaryKey(ctx context.Context, q Querier, schema, table string) (map[string]bool, error) {
	pk := map[string]bool{}
	cols, err := queryStrings(ctx, q, `SELECT array_to_string(constraint_column_names, chr(31)) FROM duckdb_constraints()
WHERE database_name = current_database() AND schema_name = ? AND table_name = ? AND constraint_type = 'PRIMARY KEY'`, schema, table)
	if err != nil {
		return nil, err
	}
	for _, c := range cols {
		for _, name := range splitList(c) {
			pk[name] = true
		}
	}
	return pk, nil
}

func (d duckdbDialect) Columns(ctx context.Context, q Querier, schema, table string) ([]Column, error) {
	cols, err := d.columns(ctx, q, schema, table)
	return cols[table], err
}

func (d duckdbDialect) SchemaColumns(ctx context.Context, q Querier, schema string) (map[string][]Column, error) {
	return d.columns(ctx, q, schema, "")
}

// columns reads the columns of a table of a schema, or of every table and
// view of it for "", by their table.
func (d duckdbDialect) columns(ctx context.Context, q Querier, schema, table string) (map[string][]Column, error) {
	which, args := "", []any{schema}
	if table != "" {
		which, args = " AND table_name = ?", append(args, table)
	}
	pk := map[[2]string]bool{}
	err := scanRows(ctx, q, `SELECT table_name, array_to_string(constraint_column_names, chr(31)) FROM duckdb_constraints()
WHERE database_name = current_database() AND schema_name = ?`+which+` AND constraint_type = 'PRIMARY KEY'`, args,
		func(scan func(...any) error) error {
			var t, cols string
			if err := scan(&t, &cols); err != nil {
				return err
			}
			for _, c := range splitList(cols) {
				pk[[2]string{t, c}] = true
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	out := map[string][]Column{}
	err = scanRows(ctx, q, `SELECT table_name, column_name, data_type, is_nullable, column_default, COALESCE(comment, '')
FROM duckdb_columns() WHERE database_name = current_database() AND schema_name = ?`+which+`
ORDER BY table_name, column_index`, args, func(scan func(...any) error) error {
		var t string
		var c Column
		var def sql.NullString
		if err := scan(&t, &c.Name, &c.Type, &c.Nullable, &def, &c.Comment); err != nil {
			return err
		}
		c.Default, c.HasDefault = def.String, def.Valid
		c.PrimaryKey = pk[[2]string{t, c.Name}]
		c.AutoIncrement = strings.HasPrefix(c.Default, "nextval(")
		out[t] = append(out[t], c)
		return nil
	})
	return out, err
}

func (d duckdbDialect) Indexes(ctx context.Context, q Querier, schema, table string) ([]Index, error) {
	var out []Index
	pk, err := d.primaryKey(ctx, q, schema, table)
	if err != nil {
		return nil, err
	}
	if len(pk) > 0 {
		cols, _ := d.Columns(ctx, q, schema, table)
		ix := Index{Name: "PRIMARY KEY", Primary: true, Unique: true}
		for _, c := range cols {
			if c.PrimaryKey {
				ix.Columns = append(ix.Columns, c.Name)
			}
		}
		ix.Definition = "PRIMARY KEY (" + strings.Join(ix.Columns, ", ") + ")"
		out = append(out, ix)
	}
	err = scanRows(ctx, q, `SELECT index_name, is_unique, COALESCE(sql, ''), COALESCE(expressions, '') FROM duckdb_indexes()
WHERE database_name = current_database() AND schema_name = ? AND table_name = ? ORDER BY index_name`,
		[]any{schema, table}, func(scan func(...any) error) error {
			var ix Index
			var exprs string
			if err := scan(&ix.Name, &ix.Unique, &ix.Definition, &exprs); err != nil {
				return err
			}
			ix.Columns = []string{strings.Trim(exprs, "[]")}
			out = append(out, ix)
			return nil
		})
	return out, err
}

func (duckdbDialect) ForeignKeys(ctx context.Context, q Querier, schema, table string) ([]ForeignKey, error) {
	// Its constraint_text quotes no names, so the parts are read apart.
	return scanAll(ctx, q, `SELECT constraint_name, constraint_text, array_to_string(constraint_column_names, chr(31)), referenced_table,
  array_to_string(referenced_column_names, chr(31))
FROM duckdb_constraints()
WHERE database_name = current_database() AND schema_name = ? AND table_name = ? AND constraint_type = 'FOREIGN KEY'
ORDER BY constraint_index`,
		[]any{schema, table}, func(scan func(...any) error) (ForeignKey, error) {
			fk := ForeignKey{RefSchema: schema} // DuckDB's keys point within their schema
			var cols, refCols string
			if err := scan(&fk.Name, &fk.Definition, &cols, &fk.RefTable, &refCols); err != nil {
				return fk, err
			}
			fk.Columns, fk.RefColumns = splitList(cols), splitList(refCols)
			return fk, nil
		})
}

func (duckdbDialect) DDL(ctx context.Context, q Querier, schema string, obj Object) (string, error) {
	fn, col := "duckdb_tables()", "table_name"
	if obj.Kind == KindView {
		fn, col = "duckdb_views()", "view_name"
	}
	def, err := queryString(ctx, q, fmt.Sprintf(`SELECT sql FROM %s WHERE database_name = current_database() AND schema_name = ? AND %s = ?`, fn, col), schema, obj.Name)
	if err != nil {
		return "", err
	}
	ixs, _ := queryStrings(ctx, q, `SELECT sql FROM duckdb_indexes() WHERE database_name = current_database() AND schema_name = ? AND table_name = ? AND sql IS NOT NULL`, schema, obj.Name)
	return strings.Join(append([]string{strings.TrimRight(def, ";")}, ixs...), ";\n\n") + ";\n", nil
}

func (duckdbDialect) ReferencedBy(ctx context.Context, q Querier, schema, table string) ([]Reference, error) {
	return scanAll(ctx, q, `SELECT constraint_name, schema_name, table_name, array_to_string(constraint_column_names, chr(31)),
  array_to_string(referenced_column_names, chr(31))
FROM duckdb_constraints()
WHERE database_name = current_database() AND constraint_type = 'FOREIGN KEY' AND schema_name = ? AND referenced_table = ?
ORDER BY table_name`, []any{schema, table}, func(scan func(...any) error) (Reference, error) {
		var r Reference
		var cols, refCols string
		if err := scan(&r.Name, &r.Schema, &r.Table, &cols, &refCols); err != nil {
			return r, err
		}
		r.Columns, r.RefColumns = splitList(cols), splitList(refCols)
		return r, nil
	})
}

// Items lists the schema's macros, sequences and enum types.
func (duckdbDialect) Items(ctx context.Context, q Querier, schema string) ([]Item, error) {
	return scanItems(ctx, q, schema, `SELECT 'function', function_name, '', array_to_string(parameters, ', '), function_type
FROM duckdb_functions() WHERE database_name = current_database() AND schema_name = ? AND NOT internal
  AND function_type IN ('macro', 'table_macro')
UNION ALL
SELECT 'sequence', sequence_name, '', '', '' FROM duckdb_sequences()
WHERE database_name = current_database() AND schema_name = ? AND NOT temporary
UNION ALL
SELECT 'type', type_name, '', lower(logical_type), '' FROM duckdb_types()
WHERE database_name = current_database() AND schema_name = ? AND NOT internal
ORDER BY 1, 2`, schema, schema, schema)
}

// ItemDDL writes an item's definition from DuckDB's catalog: a macro's,
// with its parameters, a sequence's as DuckDB writes it, an enum's labels.
func (d duckdbDialect) ItemDDL(ctx context.Context, q Querier, it Item) (string, error) {
	name := QualifiedName(d, it.Schema, it.Name)
	switch it.Kind {
	case ItemFunction:
		def, err := queryString(ctx, q, `SELECT macro_definition FROM duckdb_functions()
WHERE database_name = current_database() AND schema_name = ? AND function_name = ? AND function_type = ? LIMIT 1`, it.Schema, it.Name, it.ID)
		if err != nil {
			return "", err
		}
		as := "AS "
		if it.ID == "table_macro" {
			as = "AS TABLE "
		}
		return "CREATE MACRO " + name + "(" + it.Detail + ") " + as + def + ";\n", nil
	case ItemSequence:
		def, err := queryString(ctx, q, `SELECT sql FROM duckdb_sequences()
WHERE database_name = current_database() AND schema_name = ? AND sequence_name = ?`, it.Schema, it.Name)
		return def + "\n", err
	case ItemType:
		labels, err := queryString(ctx, q, `SELECT array_to_string(list_transform(labels, lambda x: '''' || replace(x, '''', '''''') || ''''), ', ')
FROM duckdb_types() WHERE database_name = current_database() AND schema_name = ? AND type_name = ?`, it.Schema, it.Name)
		if err != nil {
			return "", err
		}
		if labels == "" {
			return "", errNoDefinition(it)
		}
		return "CREATE TYPE " + name + " AS ENUM (" + labels + ");\n", nil
	}
	return "", errNoDefinition(it)
}

// ObjectNames is Objects: reading those is not slow.
func (d duckdbDialect) ObjectNames(ctx context.Context, q Querier, schema string) ([]Object, error) {
	return d.Objects(ctx, q, schema)
}

// duckdbFileReaders are DuckDB's functions that read the server's
// files or fetch URLs; callers only read them.
var duckdbFileReaders = strings.Fields("read_text read_blob read_csv read_csv_auto read_json read_json_auto read_json_objects read_json_objects_auto " +
	"read_ndjson read_ndjson_auto read_ndjson_objects read_parquet parquet_scan parquet_metadata parquet_schema " +
	"parquet_file_metadata parquet_kv_metadata glob sniff_csv read_xlsx st_read iceberg_scan delta_scan read_avro http_get " +
	"sqlite_scan sqlite_attach postgres_scan postgres_scan_pushdown postgres_query postgres_attach mysql_scan mysql_query")
