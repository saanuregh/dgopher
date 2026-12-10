package db

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

type mysqlDialect struct{}

func (mysqlDialect) Engine() Engine           { return MySQL }
func (mysqlDialect) Quote(s string) string    { return quoteBacktick(s) }
func (mysqlDialect) Placeholder(int) string   { return "?" }
func (mysqlDialect) Editable() (bool, string) { return true, "" }

func (mysqlDialect) Databases(context.Context, Querier) ([]string, error) { return nil, nil }

func (mysqlDialect) CurrentSchema(ctx context.Context, q Querier) (string, error) {
	return queryString(ctx, q, `SELECT COALESCE(DATABASE(), '')`)
}

func (mysqlDialect) Schemas(ctx context.Context, q Querier) ([]string, error) {
	return queryStrings(ctx, q, `SELECT SCHEMA_NAME FROM information_schema.SCHEMATA
ORDER BY SCHEMA_NAME IN ('information_schema','mysql','performance_schema','sys'), SCHEMA_NAME`)
}

func (mysqlDialect) Objects(ctx context.Context, q Querier, schema string) ([]Object, error) {
	return mysqlObjects(ctx, q, schema, true, mysqlCatalog)
}

func (mysqlDialect) ObjectNames(ctx context.Context, q Querier, schema string) ([]Object, error) {
	return mysqlObjects(ctx, q, schema, false, mysqlCatalog)
}

// catalogColumns are the expressions by which MySQL, MariaDB and TiDB
// read their catalogs differently.
type catalogColumns struct {
	tables        string // more conditions on information_schema.TABLES
	engine        string // a table's engine, of TABLES
	columnType    string // a column's type, of COLUMNS
	columnDefault string // a column's default, NULL for none, of COLUMNS
	indexPart     string // a part of an index, of STATISTICS
	checkJoin     string // more conditions joining CHECK_CONSTRAINTS cc to TABLE_CONSTRAINTS tc
}

var mysqlCatalog = catalogColumns{engine: "ENGINE", columnType: "COLUMN_TYPE", columnDefault: "COLUMN_DEFAULT",
	indexPart: "COALESCE(COLUMN_NAME, EXPRESSION)"}

// listSeparator ends a GROUP_CONCAT whose list splitList reads: unitSep
// in a string, not 0x1f, which TiDB does not take there.
const listSeparator = "SEPARATOR '" + unitSep + "'"

// mysqlObjects reads a schema's tables and views; their statistics only
// when asked, which MySQL may read anew from every table.
func mysqlObjects(ctx context.Context, q Querier, schema string, sized bool, c catalogColumns) ([]Object, error) {
	stats := "-1, -1, '', ''"
	if sized {
		stats = "COALESCE(TABLE_ROWS, -1), COALESCE(DATA_LENGTH + INDEX_LENGTH, -1), COALESCE(" + c.engine + ", ''), COALESCE(TABLE_COMMENT, '')"
	}
	return scanAll(ctx, q, `SELECT TABLE_NAME, TABLE_TYPE, `+stats+`
FROM information_schema.TABLES WHERE TABLE_SCHEMA = ?`+c.tables+` ORDER BY TABLE_NAME`, []any{schema}, func(scan func(...any) error) (Object, error) {
		o := Object{Schema: schema}
		var typ string
		if err := scan(&o.Name, &typ, &o.Rows, &o.Bytes, &o.Engine, &o.Comment); err != nil {
			return o, err
		}
		o.Kind = KindTable
		if strings.Contains(typ, "VIEW") {
			o.Kind, o.Rows, o.Bytes = KindView, -1, -1
		}
		return o, nil
	})
}

func (mysqlDialect) Columns(ctx context.Context, q Querier, schema, table string) ([]Column, error) {
	cols, err := mysqlColumns(ctx, q, schema, table, mysqlCatalog)
	return cols[table], err
}

func (mysqlDialect) SchemaColumns(ctx context.Context, q Querier, schema string) (map[string][]Column, error) {
	return mysqlColumns(ctx, q, schema, "", mysqlCatalog)
}

// mysqlColumns reads the columns of a table of a schema, or of every
// table of it for "", by their table.
func mysqlColumns(ctx context.Context, q Querier, schema, table string, c catalogColumns) (map[string][]Column, error) {
	which, args := "", []any{schema}
	if table != "" {
		which, args = " AND TABLE_NAME = ?", append(args, table)
	}
	return scanColumns(ctx, q, `SELECT TABLE_NAME, COLUMN_NAME, `+c.columnType+`, IS_NULLABLE = 'YES', COALESCE(`+c.columnDefault+`, ''),
  `+c.columnDefault+` IS NOT NULL, COLUMN_KEY = 'PRI', EXTRA LIKE '%auto_increment%', COALESCE(COLUMN_COMMENT, '')
FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ?`+which+`
ORDER BY TABLE_NAME, ORDINAL_POSITION`, args)
}

func (d mysqlDialect) Indexes(ctx context.Context, q Querier, schema, table string) ([]Index, error) {
	return mysqlIndexes(ctx, q, d, schema, table, mysqlCatalog)
}

// mysqlIndexes reads the indexes of a table, written in d's quotes.
func mysqlIndexes(ctx context.Context, q Querier, d Dialect, schema, table string, c catalogColumns) ([]Index, error) {
	return scanAll(ctx, q, `SELECT INDEX_NAME, MIN(NON_UNIQUE) = 0,
  GROUP_CONCAT(`+c.indexPart+` ORDER BY SEQ_IN_INDEX `+listSeparator+`), MIN(INDEX_TYPE)
FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?
GROUP BY INDEX_NAME ORDER BY INDEX_NAME = 'PRIMARY' DESC, INDEX_NAME`, []any{schema, table}, func(scan func(...any) error) (Index, error) {
		var ix Index
		var cols, typ string
		if err := scan(&ix.Name, &ix.Unique, &cols, &typ); err != nil {
			return ix, err
		}
		ix.Columns = splitList(cols)
		ix.Primary = ix.Name == "PRIMARY"
		kind := "INDEX"
		if ix.Primary {
			kind = "PRIMARY KEY"
		} else if ix.Unique {
			kind = "UNIQUE INDEX " + d.Quote(ix.Name)
		} else {
			kind += " " + d.Quote(ix.Name)
		}
		ix.Definition = fmt.Sprintf("%s (%s) USING %s", kind, QuoteNames(d, ix.Columns), typ)
		return ix, nil
	})
}

func (mysqlDialect) ForeignKeys(ctx context.Context, q Querier, schema, table string) ([]ForeignKey, error) {
	return mysqlForeignKeys(ctx, q, schema, table, action)
}

// mysqlForeignKeys reads a table's foreign keys, actionOf writing each
// action as a design keeps it: "" for the server's default.
func mysqlForeignKeys(ctx context.Context, q Querier, schema, table string, actionOf func(string) string) ([]ForeignKey, error) {
	return scanAll(ctx, q, `SELECT k.CONSTRAINT_NAME, k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME, rc.DELETE_RULE, rc.UPDATE_RULE,
  GROUP_CONCAT(k.COLUMN_NAME ORDER BY k.ORDINAL_POSITION `+listSeparator+`),
  GROUP_CONCAT(k.REFERENCED_COLUMN_NAME ORDER BY k.ORDINAL_POSITION `+listSeparator+`)
FROM information_schema.KEY_COLUMN_USAGE k
JOIN information_schema.REFERENTIAL_CONSTRAINTS rc
  ON rc.CONSTRAINT_SCHEMA = k.CONSTRAINT_SCHEMA AND rc.CONSTRAINT_NAME = k.CONSTRAINT_NAME AND rc.TABLE_NAME = k.TABLE_NAME
WHERE k.TABLE_SCHEMA = ? AND k.TABLE_NAME = ? AND k.REFERENCED_TABLE_NAME IS NOT NULL
GROUP BY k.CONSTRAINT_NAME, k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME, rc.DELETE_RULE, rc.UPDATE_RULE
ORDER BY k.CONSTRAINT_NAME`, []any{schema, table}, func(scan func(...any) error) (ForeignKey, error) {
		var fk ForeignKey
		var cols, refCols, onDelete, onUpdate string
		if err := scan(&fk.Name, &fk.RefSchema, &fk.RefTable, &onDelete, &onUpdate, &cols, &refCols); err != nil {
			return fk, err
		}
		fk.Columns, fk.RefColumns = splitList(cols), splitList(refCols)
		fk.OnDelete, fk.OnUpdate = actionOf(onDelete), actionOf(onUpdate)
		fk.Definition = fmt.Sprintf("FOREIGN KEY (%s) REFERENCES %s.%s (%s)",
			strings.Join(fk.Columns, ", "), fk.RefSchema, fk.RefTable, strings.Join(fk.RefColumns, ", ")) + actionsSQL(fk.OnDelete, fk.OnUpdate)
		return fk, nil
	})
}

func (d mysqlDialect) DDL(ctx context.Context, q Querier, schema string, obj Object) (string, error) {
	if obj.Kind == KindView {
		return showCreate(ctx, q, "SHOW CREATE VIEW "+QualifiedName(d, schema, obj.Name), "Create View")
	}
	return showCreate(ctx, q, "SHOW CREATE TABLE "+QualifiedName(d, schema, obj.Name), "Create Table")
}

// showCreate runs a SHOW CREATE statement and returns the definition in
// its column of that name.
func showCreate(ctx context.Context, q Querier, stmt, column string) (string, error) {
	rows, err := q.QueryContext(ctx, stmt)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	at := slices.Index(cols, column)
	if at < 0 {
		return "", fmt.Errorf("%s gave no %s", stmt, column)
	}
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", err
		}
		return "", fmt.Errorf("%s gave no definition", stmt)
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return "", err
	}
	if vals[at] == nil {
		return "", fmt.Errorf("%s gave no definition: the user may lack the privilege to read it", stmt)
	}
	return Display(vals[at]) + ";\n", nil
}

// Items lists routines, triggers and events.
func (mysqlDialect) Items(ctx context.Context, q Querier, schema string) ([]Item, error) {
	return mysqlItems(ctx, q, schema)
}

// mysqlSequenceItems selects the sequences of a schema, which MariaDB and
// TiDB keep as tables, as items for mysqlItems.
const mysqlSequenceItems = `SELECT 'sequence', TABLE_NAME, '', '', ''
FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'SEQUENCE'`

// mysqlItems lists routines, triggers and events, and the items more
// selects: each a SELECT of kind, name, table, detail and ID, taking the
// schema once.
func mysqlItems(ctx context.Context, q Querier, schema string, more ...string) ([]Item, error) {
	query := `SELECT LOWER(ROUTINE_TYPE) AS kind, ROUTINE_NAME AS name, '' AS tbl, '' AS detail, '' AS id
FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ?
UNION ALL
SELECT 'trigger', TRIGGER_NAME, EVENT_OBJECT_TABLE, CONCAT(ACTION_TIMING, ' ', EVENT_MANIPULATION), ''
FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ?
UNION ALL
SELECT 'event', EVENT_NAME, '', STATUS, '' FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ?`
	args := []any{schema, schema, schema}
	for _, m := range more {
		query += "\nUNION ALL\n" + m
		args = append(args, schema)
	}
	return scanItems(ctx, q, schema, query+"\nORDER BY kind, name", args...)
}

// ItemDDL writes an item's definition as SHOW CREATE gives it.
func (d mysqlDialect) ItemDDL(ctx context.Context, q Querier, it Item) (string, error) {
	name := QualifiedName(d, it.Schema, it.Name)
	switch it.Kind {
	case ItemFunction:
		return showCreate(ctx, q, "SHOW CREATE FUNCTION "+name, "Create Function")
	case ItemProcedure:
		return showCreate(ctx, q, "SHOW CREATE PROCEDURE "+name, "Create Procedure")
	case ItemTrigger:
		return showCreate(ctx, q, "SHOW CREATE TRIGGER "+name, "SQL Original Statement")
	case ItemEvent:
		return showCreate(ctx, q, "SHOW CREATE EVENT "+name, "Create Event")
	}
	return "", errNoDefinition(it)
}

func (mysqlDialect) ReferencedBy(ctx context.Context, q Querier, schema, table string) ([]Reference, error) {
	return scanAll(ctx, q, `SELECT CONSTRAINT_NAME, TABLE_SCHEMA, TABLE_NAME,
  GROUP_CONCAT(COLUMN_NAME ORDER BY ORDINAL_POSITION `+listSeparator+`),
  GROUP_CONCAT(REFERENCED_COLUMN_NAME ORDER BY ORDINAL_POSITION `+listSeparator+`)
FROM information_schema.KEY_COLUMN_USAGE
WHERE REFERENCED_TABLE_SCHEMA = ? AND REFERENCED_TABLE_NAME = ?
GROUP BY CONSTRAINT_NAME, TABLE_SCHEMA, TABLE_NAME
ORDER BY TABLE_SCHEMA, TABLE_NAME, CONSTRAINT_NAME`, []any{schema, table}, func(scan func(...any) error) (Reference, error) {
		var r Reference
		var cols, refCols string
		if err := scan(&r.Name, &r.Schema, &r.Table, &cols, &refCols); err != nil {
			return r, err
		}
		r.Columns, r.RefColumns = splitList(cols), splitList(refCols)
		return r, nil
	})
}

const (
	mysqlStopQuery  = "KILL QUERY %s"
	mysqlEndSession = "KILL %s"
)

// mysqlFileReaders are MySQL's functions that read the server's
// files or fetch URLs; callers only read them.
var mysqlFileReaders = strings.Fields("load_file")
