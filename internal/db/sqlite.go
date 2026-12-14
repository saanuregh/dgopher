package db

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"strings"

	"dgopher/internal/sqltext"

	"modernc.org/sqlite"
)

func init() {
	sqlite.StrictPragmas(true)
}

type sqliteDialect struct{}

func (sqliteDialect) Engine() Engine           { return SQLite }
func (sqliteDialect) Quote(s string) string    { return quoteDouble(s) }
func (sqliteDialect) Placeholder(int) string   { return "?" }
func (sqliteDialect) Editable() (bool, string) { return true, "" }

func (sqliteDialect) Databases(context.Context, Querier) ([]string, error) { return nil, nil }

func (sqliteDialect) CurrentSchema(context.Context, Querier) (string, error) { return "main", nil }

func (sqliteDialect) Schemas(ctx context.Context, q Querier) ([]string, error) {
	return queryStrings(ctx, q, `SELECT name FROM pragma_database_list ORDER BY seq`)
}

func (d sqliteDialect) Objects(ctx context.Context, q Querier, schema string) ([]Object, error) {
	return scanAll(ctx, q, `SELECT name, type FROM `+d.Quote(schema)+`.sqlite_master
WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`, nil, func(scan func(...any) error) (Object, error) {
		o := Object{Schema: schema, Rows: -1, Bytes: -1, Kind: KindTable}
		var typ string
		if err := scan(&o.Name, &typ); err != nil {
			return o, err
		}
		if typ == "view" {
			o.Kind = KindView
		}
		return o, nil
	})
}

func (d sqliteDialect) Columns(ctx context.Context, q Querier, schema, table string) ([]Column, error) {
	cols, err := d.columns(ctx, q, schema, table)
	return cols[table], err
}

func (d sqliteDialect) SchemaColumns(ctx context.Context, q Querier, schema string) (map[string][]Column, error) {
	return d.columns(ctx, q, schema, "")
}

// columns reads the columns of a table of a schema, or of every table and
// view of it for "", by their table.
func (d sqliteDialect) columns(ctx context.Context, q Querier, schema, table string) (map[string][]Column, error) {
	// One table is read by its name as SQLite finds it, in any case, as
	// sqlite_master too.
	query, args := `SELECT ?, name, type, "notnull", dflt_value, pk FROM pragma_table_info(?, ?) ORDER BY cid`, []any{table, table, schema}
	if table == "" {
		query, args = `SELECT m.name, p.name, p.type, p."notnull", p.dflt_value, p.pk
FROM `+d.Quote(schema)+`.sqlite_master m JOIN pragma_table_info(m.name, ?) p
WHERE m.type IN ('table', 'view') AND m.name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY m.name, p.cid`, []any{schema}
	}
	out := map[string][]Column{}
	pks := map[string]int{}
	err := scanRows(ctx, q, query, args, func(scan func(...any) error) error {
		var t string
		var c Column
		var notNull, pk int64
		var def sql.NullString
		if err := scan(&t, &c.Name, &c.Type, &notNull, &def, &pk); err != nil {
			return err
		}
		c.Nullable = notNull == 0
		c.Default, c.HasDefault = def.String, def.Valid
		c.PrimaryKey = pk > 0
		if c.PrimaryKey {
			pks[t]++
		}
		out[t] = append(out[t], c)
		return nil
	})
	for t, cols := range out {
		for i := range cols {
			// The one INTEGER PRIMARY KEY is the rowid, numbered on its own.
			if pks[t] == 1 && cols[i].PrimaryKey && strings.EqualFold(cols[i].Type, "INTEGER") {
				cols[i].AutoIncrement = true
			}
		}
	}
	return out, err
}

func (d sqliteDialect) Indexes(ctx context.Context, q Querier, schema, table string) ([]Index, error) {
	var out []Index
	type row struct {
		name   string
		unique bool
		origin string
	}
	list, err := scanAll(ctx, q, `SELECT name, "unique", origin FROM pragma_index_list(?, ?) ORDER BY name`, []any{table, schema},
		func(scan func(...any) error) (row, error) {
			var r row
			var unique int64
			if err := scan(&r.name, &unique, &r.origin); err != nil {
				return r, err
			}
			r.unique = unique != 0
			return r, nil
		})
	if err != nil {
		return nil, err
	}
	for _, r := range list {
		cols, err := queryStrings(ctx, q, `SELECT COALESCE(name, '<expression>') FROM pragma_index_info(?, ?) ORDER BY seqno`, r.name, schema)
		if err != nil {
			return nil, err
		}
		def, _ := queryString(ctx, q, `SELECT COALESCE(sql, '') FROM `+d.Quote(schema)+`.sqlite_master WHERE type = 'index' AND name = ?`, r.name)
		out = append(out, Index{Name: r.name, Columns: cols, Unique: r.unique, Primary: r.origin == "pk", Definition: def})
	}
	return out, nil
}

func (sqliteDialect) ForeignKeys(ctx context.Context, q Querier, schema, table string) ([]ForeignKey, error) {
	var out []ForeignKey
	byID := map[int64]int{}
	err := scanRows(ctx, q, `SELECT id, "table", "from", COALESCE("to", ''), on_delete, on_update FROM pragma_foreign_key_list(?, ?) ORDER BY id, seq`,
		[]any{table, schema}, func(scan func(...any) error) error {
			var id int64
			var ref, from, to, onDelete, onUpdate string
			if err := scan(&id, &ref, &from, &to, &onDelete, &onUpdate); err != nil {
				return err
			}
			i, ok := byID[id]
			if !ok {
				i = len(out)
				byID[id] = i
				out = append(out, ForeignKey{RefSchema: schema, RefTable: ref, OnDelete: action(onDelete), OnUpdate: action(onUpdate)})
			}
			out[i].Columns = append(out[i].Columns, from)
			out[i].RefColumns = append(out[i].RefColumns, to)
			return nil
		})
	for i := range out {
		fk := &out[i]
		fk.Name = "fk_" + strings.Join(fk.Columns, "_")
		fk.Definition = "FOREIGN KEY (" + strings.Join(fk.Columns, ", ") + ") REFERENCES " + fk.RefTable + " (" + strings.Join(fk.RefColumns, ", ") + ")" +
			actionsSQL(fk.OnDelete, fk.OnUpdate)
	}
	return out, err
}

// DDL writes a table's or view's statement and its indexes'; its
// triggers are items of their own, as on the other engines.
func (d sqliteDialect) DDL(ctx context.Context, q Querier, schema string, obj Object) (string, error) {
	defs, err := queryStrings(ctx, q, `SELECT sql FROM `+d.Quote(schema)+`.sqlite_master
WHERE tbl_name = ? AND type <> 'trigger' AND sql IS NOT NULL ORDER BY type <> 'table' AND type <> 'view', name`, obj.Name)
	if err != nil {
		return "", err
	}
	return strings.Join(defs, ";\n\n") + ";\n", nil
}

func (d sqliteDialect) ReferencedBy(ctx context.Context, q Querier, schema, table string) ([]Reference, error) {
	var out []Reference
	type key struct {
		table string
		id    int64
	}
	byKey := map[key]int{}
	err := scanRows(ctx, q, `SELECT m.name, f.id, f."from", COALESCE(f."to", '')
FROM `+d.Quote(schema)+`.sqlite_master m, pragma_foreign_key_list(m.name, ?) f
WHERE m.type = 'table' AND lower(f."table") = lower(?)
ORDER BY m.name, f.id, f.seq`, []any{schema, table}, func(scan func(...any) error) error {
		var name, from, to string
		var id int64
		if err := scan(&name, &id, &from, &to); err != nil {
			return err
		}
		k := key{name, id}
		i, ok := byKey[k]
		if !ok {
			i = len(out)
			byKey[k] = i
			out = append(out, Reference{Schema: schema, Table: name})
		}
		out[i].Columns = append(out[i].Columns, from)
		out[i].RefColumns = append(out[i].RefColumns, to)
		return nil
	})
	for i := range out {
		out[i].Name = "fk_" + strings.Join(out[i].Columns, "_")
	}
	return out, err
}

// Items lists the schema's triggers, SQLite's only objects besides tables,
// views and indexes.
func (d sqliteDialect) Items(ctx context.Context, q Querier, schema string) ([]Item, error) {
	return scanItems(ctx, q, schema, `SELECT 'trigger', name, tbl_name, '', '' FROM `+d.Quote(schema)+`.sqlite_master
WHERE type = 'trigger' ORDER BY name`)
}

// ItemDDL writes a trigger's definition as SQLite keeps it.
func (d sqliteDialect) ItemDDL(ctx context.Context, q Querier, it Item) (string, error) {
	if it.Kind != ItemTrigger {
		return "", errNoDefinition(it)
	}
	def, err := queryString(ctx, q, `SELECT sql FROM `+d.Quote(it.Schema)+`.sqlite_master WHERE type = 'trigger' AND name = ?`, it.Name)
	return def + ";\n", err
}

// ObjectNames is Objects: reading those is not slow.
func (d sqliteDialect) ObjectNames(ctx context.Context, q Querier, schema string) ([]Object, error) {
	return d.Objects(ctx, q, schema)
}

// sqliteFileReaders are SQLite's functions that read the server's
// files or fetch URLs; callers only read them.
var sqliteFileReaders = strings.Fields("readfile fsdir load_extension")

type sqliteEngine struct{ sqliteDialect }

var _ SQLRules = sqliteEngine{}

func (sqliteEngine) Label() string                   { return "SQLite" }
func (sqliteEngine) Base() Engine                    { return SQLite }
func (sqliteEngine) ColorHex() string                { return "#0f80cc" }
func (sqliteEngine) Mark() string                    { return "SL" }
func (sqliteEngine) DefaultPort() int                { return 0 }
func (sqliteEngine) DefaultUser() string             { return "" }
func (sqliteEngine) Kind() EngineKind                { return KindSQL }
func (sqliteEngine) Transactions() bool              { return true }
func (sqliteEngine) Savepoints() bool                { return true }
func (sqliteEngine) TransactionalDDL() bool          { return true }
func (sqliteEngine) DatabaseField() (string, string) { return "Database", "" }
func (sqliteEngine) urlSchemes() []string            { return []string{"sqlite", "sqlite3", "file"} }

func (sqliteEngine) containerImage() containerImage { return containerImage{} }

func (sqliteEngine) urlTLSParameters() map[string]map[string]TLSMode {
	return nil
}

func (sqliteEngine) CloudIdentities() []Identity      { return nil }
func (sqliteEngine) ClearTextPassword() bool          { return false }
func (sqliteEngine) OffersCancelChoice() bool         { return false }
func (sqliteEngine) WarpgatePort() int                { return 0 }
func (sqliteEngine) ServerEnforcesReadOnly() bool     { return true }
func (sqliteEngine) ServerReadOnlySince() string      { return "" }
func (sqliteEngine) DatabasesNeedOwnConnection() bool { return false }
func (sqliteEngine) DefaultSchemaName() string        { return "main" }
func (sqliteEngine) FileExtensions() []string         { return []string{"sqlite", "sqlite3", "db", "db3"} }
func (sqliteEngine) ActivityPages() []ActivityPage    { return nil }
func (sqliteEngine) dialect() Dialect                 { return sqliteDialect{} }

func (sqliteEngine) open(_ context.Context, cfg Config, _ endpoint, tc *tls.Config, w wire) (openedPool, error) {
	sqldb, err := openSQLite(cfg, w)
	return openedPool{sql: sqldb, single: isMemory(cfg.Database), tls: tc}, err
}

func (sqliteEngine) tlsState(context.Context, *sql.DB, Config, *tls.Config) string { return "" }
func (sqliteEngine) pingStatement() string                                         { return "select 1" }
func (sqliteEngine) beginStatements(driver.TxOptions) []string                     { return []string{"begin"} }
func (sqliteEngine) endStatement(commit bool) string                               { return lowerEndStatement(commit) }
func (sqliteEngine) pingsOnReset() bool                                            { return false }
func (sqliteEngine) execUnprepared() bool                                          { return false }
func (sqliteEngine) bytesAreBinary() bool                                          { return true }
func (sqliteEngine) cancelQuerySQL(int64) string                                   { return "" }
func (sqliteEngine) connectionIDSQL() string                                       { return "" }
func (sqliteEngine) pingAfterError() bool                                          { return false }
func (sqliteEngine) takesServerParameters() bool                                   { return false }
func (sqliteEngine) copyFromStdin() bool                                           { return false }

func (sqliteEngine) checkConfig(c *Config) []string {
	path := ExpandPath(c.Database)
	if isMemory(path) {
		return nil
	}
	if err := sqlitePathRefusal(path); err != nil {
		return []string{err.Error()}
	}
	return nil
}

func (sqliteEngine) CreateFile(_ context.Context, path string) error {
	if err := sqlitePathRefusal(path); err != nil {
		return err
	}
	// An empty file is an empty SQLite database.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

func (sqliteEngine) versionQuery() string            { return "SELECT sqlite_version()" }
func (sqliteEngine) LexDialect() sqltext.Dialect     { return sqltext.SQLite }
func (sqliteEngine) BeginStatement() string          { return "BEGIN" }
func (sqliteEngine) ReadOnlyBeginSQL() string        { return "" }
func (sqliteEngine) followsTransactionByVerbs() bool { return true }

func (sqliteEngine) identify(context.Context, *sql.DB) (Engine, string, error) {
	return SQLite, "", nil
}

func (sqliteEngine) afterFailedStatement(v txByVerbs, _ error, _ bool, _ func() bool) txByVerbs {
	return v
}

func (sqliteEngine) autocommitMayBeOff() bool                                    { return false }
func (sqliteEngine) ExecutableComments() bool                                    { return false }
func (sqliteEngine) commitsImplicitlyWords([]string, func() []string) bool       { return false }
func (sqliteEngine) setsAutocommitWords([]string, func() []string) (on, ok bool) { return false, false }
func (sqliteEngine) beginIsCompound([]string) bool                               { return false }
func (sqliteEngine) savepointBeginsTransaction() bool                            { return true }

func (sqliteEngine) OutsideTransaction(sql string) bool {
	words := nameWords(sql, sqltext.SQLite)
	return len(words) > 0 && words[0] == "VACUUM"
}

func (sqliteEngine) TableTransactionsSQL() string      { return "" }
func (sqliteEngine) TableKeepsTransactions([]any) bool { return true }
func (sqliteEngine) RollbackWarningsSQL() string       { return "" }
func (sqliteEngine) RollbackKeptChanges([][]any) bool  { return false }
func (sqliteEngine) RowCountWord() string              { return "changed" }
func (sqliteEngine) implicitTransactionsSQL() string   { return "" }
func (sqliteEngine) transactionStateSQL() string       { return "" }
func (sqliteEngine) driverCommitsStatements() bool     { return false }
func (sqliteEngine) ownRowCountSQL() string            { return "" }

func (sqliteEngine) driverTxState(_ context.Context, conn *sql.Conn, _ *int64) (TxState, bool) {
	return rawTxState(conn, func(dc any) (TxState, bool) {
		c, ok := driverStructOf(dc, sqlitePackage, "conn")
		if !ok {
			return TxNone, false
		}
		return sqliteTxState(c)
	})
}

// SQLite and ClickHouse explain without running: analyze cannot.
func (sqliteEngine) Explain(statement string, analyze bool) (ExplainRun, bool) {
	if analyze {
		return explainWithPrefix("", statement), false
	}
	return explainWithPrefix("EXPLAIN QUERY PLAN ", statement), true
}

func (sqliteEngine) parsePlan(cols []string, rows [][]any) (*Plan, bool) {
	return parseSQLitePlan(cols, rows)
}

// scanCheck is false: SQLite's plan estimates no rows.
func (sqliteEngine) scanCheck(string) (ExplainRun, bool)  { return ExplainRun{}, false }
func (sqliteEngine) scansOf([][]string, [][][]any) []Scan { return nil }
func (sqliteEngine) tableRowsSQL([]Scan) (string, []any)  { return "", nil }

// indexParentsSQL is "": the plans advise no index on a part of a table.
func (sqliteEngine) indexParentsSQL([][2]string) (string, []any) { return "", nil }
func (s sqliteEngine) PreviewNewName(col string) string          { return s.Quote(col + " → new") }

func (sqliteEngine) advisePlanStep(n *PlanNode, add func(n *PlanNode, format string, args ...any) *Advice) {
	switch {
	case strings.HasPrefix(n.Op, "SCAN ") && !strings.Contains(n.Op, "USING"):
		add(n, "SCAN reads every row of %s: an index on the columns of the WHERE may let SQLite SEARCH it instead.", n.Target)
	case strings.HasPrefix(n.Op, "USE TEMP B-TREE FOR"):
		add(n, "SQLite builds a temporary index to %s: an index in that order may save it.", strings.ToLower(strings.TrimPrefix(n.Op, "USE TEMP B-TREE FOR ")))
	}
}

func (sqliteEngine) UseSchemaSQL(schema string) string {
	return "" // a session has no schema to change
}

func (sqliteEngine) EditorSchemaPreamble(string) string { return "" }
func (sqliteEngine) NameFolding() NameFolding           { return NamesIgnoreCase }

func (sqliteEngine) Search(ctx context.Context, d *DB, text string, definitions bool) ([]SearchHit, bool, error) {
	text = strings.ToLower(text)
	schemas, err := d.Dialect.Schemas(ctx, d.Catalog())
	if err != nil {
		return nil, false, err
	}
	parts := make([]string, len(schemas))
	var args []any
	for i, s := range schemas {
		parts[i] = strings.ReplaceAll(sqliteSearch, "SCHEMA", d.Dialect.Quote(s))
		args = append(args, s, s, s)
	}
	query := `SELECT * FROM (` + strings.Join(parts, "\nUNION ALL\n") + `)
WHERE instr(lower(name), ?) > 0 OR (? AND instr(lower(def), ?) > 0)`
	args = append(args, text, definitions, text)
	return searchWith(ctx, d, text, query, args)
}

func (sqliteEngine) EnumValues(context.Context, *DB, string) ([]string, error) { return nil, nil }
func (sqliteEngine) ParameterAsText() bool                                     { return false }
func (sqliteEngine) textLiteral(s string) string                               { return textLiteral(s, "char(0)", standardLiteral) }
func (sqliteEngine) bytesLiteral(b []byte) string                              { return hexLiteral(b) }
func (sqliteEngine) BooleansAreNumbers() bool                                  { return true }
func (sqliteEngine) offsetTimesAsUTC() bool                                    { return false }
func (sqliteEngine) keyParameter(placeholder, _ string) string                 { return placeholder }

func (sqliteEngine) castParameter(placeholder, _ string) string { return placeholder }

func (sqliteEngine) insertDefaultRowSQL(table string) string {
	return "INSERT INTO " + table + " DEFAULT VALUES"
}

func (sqliteEngine) maxParameters() int               { return 32766 }
func (sqliteEngine) ProfilesInOneQuery() bool         { return false }
func (sqliteEngine) CountSQL(column, _ string) string { return "count(" + column + ")" }
func (sqliteEngine) NullSQL() string                  { return "NULL" }
func (sqliteEngine) Comparable(string) bool           { return true }
func (sqliteEngine) StableOrderByKey() bool           { return true }
func (sqliteEngine) UpdateSetsDefault() bool          { return false }
func (sqliteEngine) InterruptAbortsTransaction() bool { return false }
func (sqliteEngine) FileReadingFunctions() []string   { return sqliteFileReaders }
func (sqliteEngine) FileNamesInStrings() bool         { return false }

// SQLite has no escape of its own for LIKE: the backslash is named.
func (sqliteEngine) LikeFilterSQL(column, pattern string, not bool) string {
	return likeTextFilterSQL(column, pattern, not)
}

func (sqliteEngine) JSONPathSQL(column string, path []any, leaf bool) string {
	return jsonPathSQL(column, path, leaf, false)
}

func (sqliteEngine) UpsertSQL(u Upsert) string { return upsertOnConflictSQL(u) }

func (sqliteEngine) rowLimit(n int) (string, string)      { return limitAtEnd(n) }
func (sqliteEngine) ShownColumnSQL(string, string) string { return "" }

func (sqliteEngine) CommonTypes() []string {
	return []string{"INTEGER", "REAL", "TEXT", "BLOB", "NUMERIC"}
}

func (sqliteEngine) FirstColumn() ColumnDesign {
	return ColumnDesign{Name: "id", PrimaryKey: true, Type: "INTEGER"} // the rowid, numbered on its own
}

func (sqliteEngine) columnTypeFor(duckType string) string { return columnTypesFor(duckType).sqlite }

func (sqliteEngine) CanonicalType(typ string) string {
	t := strings.TrimSpace(typ)
	if m := sizedDecimal.FindStringSubmatch(t); m != nil {
		return "DECIMAL(" + m[1] + "," + m[2] + ")"
	}
	return sqliteCanonical(typeName(t))
}

func (sqliteEngine) modifyColumnSQL(d Dialect, t TableDesign, was, now ColumnDesign) ([]string, error) {
	return alterColumnSQL(d, t, was, now, true)
}

func (sqliteEngine) RenameObjectSQL(obj Object, name string) (string, error) {
	if obj.Kind != KindTable {
		return "", errors.New("SQLite cannot rename a view: drop it and create it again under the new name")
	}
	return alterRenameSQL(sqliteDialect{}, obj, name), nil
}

func (sqliteEngine) RenameColumnSQL(d Dialect, schema, table, column, name string) string {
	return renameColumnSQL(d, schema, table, column, name)
}

func (sqliteEngine) addColumnSQL(d Dialect, schema, table, definition string) string {
	return addColumnSQL(d, schema, table, definition)
}

func (sqliteEngine) dropColumnSQL(d Dialect, schema, table string, c ColumnDesign) []string {
	return dropColumnSQL(d, schema, table, c)
}

func (sqliteEngine) columnCommentSQL(d Dialect, schema, table, column, _, comment string) string {
	return columnCommentSQL(d, schema, table, column, comment)
}

func (sqliteEngine) ScriptPreamble(bool) string { return "" }

func (sqliteEngine) TypeKindOf(typ string) (TypeKind, string, string) {
	return commonTypeKind(typ, false, true)
}

func (sqliteEngine) TypeOfKind(kind TypeKind, size, scale string) string {
	return typesOfKind(kind, size, scale).sqlite
}

func (sqliteEngine) nullableWrapper() bool                                   { return false }
func (sqliteEngine) createTableSuffix(Dialect, TableDesign, []string) string { return "" }
func (sqliteEngine) inlineIntegerKey() bool                                  { return true }
func (sqliteEngine) primaryKeyClause() bool                                  { return true }
func (sqliteEngine) RebuildsToAlter() bool                                   { return true }

func (sqliteEngine) dropConstraintSQL(d Dialect, kind ConstraintKind, schema, table, name string) string {
	return dropConstraintSQL(d, kind, schema, table, name)
}

func (sqliteEngine) uniqueAsConstraint() bool       { return false }
func (sqliteEngine) replacesPrimaryKeyAtOnce() bool { return false }

func (sqliteEngine) tableCommentSQL(d Dialect, schema, table, comment string) string {
	return commentOnTableSQL(d, schema, table, comment)
}

func (sqliteEngine) columnCommentInline() bool           { return false }
func (sqliteEngine) HasComments() bool                   { return false }
func (sqliteEngine) keepsColumnExtra() bool              { return false }
func (sqliteEngine) notNullLast() bool                   { return false }
func (sqliteEngine) autoIncrementSQL() string            { return "" }
func (sqliteEngine) HasAutoNumbering() bool              { return true }
func (sqliteEngine) HasForeignKeys() bool                { return true }
func (sqliteEngine) HasForeignKeyActions() bool          { return true }
func (sqliteEngine) ForeignKeyNamesUniqueInSchema() bool { return false }
func (sqliteEngine) HasSecondaryIndexes() bool           { return true }
func (sqliteEngine) KeepsKeyNames() bool                 { return false }
func (sqliteEngine) NamesConstraintsItself() bool        { return true }
func (sqliteEngine) namesTablesWithinSchema() bool       { return true }
func (sqliteEngine) IgnoresVarcharLength() bool          { return false }

// KeysOfMadeTable: SQLite makes the table again to change them.
func (sqliteEngine) KeysOfMadeTable() string { return "" }

func (sqliteEngine) FixedKeysNote() string { return "" }

func (sqliteEngine) readDesignExtras(ctx context.Context, d *DB, t *TableDesign) error {
	return readSQLiteDesign(ctx, d, t)
}

func (sqliteEngine) NormalizeModelTable(*TableDesign) {}
func (sqliteEngine) TruncateToEmpty() bool            { return false }
func (sqliteEngine) ManagesAccounts() bool            { return false }

func (sqliteEngine) ListAccounts(context.Context, Querier) ([]Account, error) {
	return nil, noAccountsError(SQLite)
}

func (sqliteEngine) AccountPrivileges(context.Context, Querier, Account) ([]Privilege, error) {
	return nil, noAccountsError(SQLite)
}

func (sqliteEngine) accountName(a Account) string { return sqliteDialect{}.Quote(a.Name) }

func (sqliteEngine) CreateAccountSQL(n NewAccount) (string, error) {
	if n.Role {
		return createRoleSQL(sqliteDialect{}.Quote(n.Name)), nil
	}
	return "", noAccountsError(SQLite)
}

func (sqliteEngine) PasswordSQL(Account, string) (string, error) { return "", noAccountsError(SQLite) }

func (sqliteEngine) DropAccountSQL(a Account) []string {
	return dropUserSQL(sqliteDialect{}.Quote(a.Name), a)
}

func (sqliteEngine) GrantSQL(privileges []string, schema, _ string, _ Account) ([]string, error) {
	if err := grantError(privileges, schema); err != nil {
		return nil, err
	}
	return nil, noAccountsError(SQLite)
}

func (sqliteEngine) GrantRoleSQL(d Dialect, role, a Account) string { return grantRoleSQL(d, role, a) }

func (sqliteEngine) Privileges() []string { return standardPrivileges() }

func (sqliteEngine) AccountForm() AccountFormFields {
	return AccountFormFields{GrantTargetLabel: "Database"}
}

func (sqliteEngine) BackupFormats() []BackupFormat { return []BackupFormat{BackupCopy} }

func (sqliteEngine) PlanBackup(_ context.Context, d *DB, o BackupOptions) (ToolRun, error) {
	if err := backupOptionsError(d.Config.Engine, o); err != nil {
		return ToolRun{}, err
	}
	return ToolRun{Statement: "VACUUM INTO " + Literal(SQLite, o.Path)}, nil
}

func (sqliteEngine) PlanRestore(_ context.Context, d *DB, _, _ string, _ bool) (ToolRun, error) {
	return ToolRun{}, restoreWithRunSQLFileError(d.Config.Engine)
}

func (sqliteEngine) BackupNote(restore bool) string {
	return backupNoteFor(restore,
		"A SQL file runs as Run SQL File runs it; a copy of the database opens as a connection of its own.",
		"VACUUM INTO writes a copy of the database as it is, while it stays in use: open the copy as a connection to read it.")
}

func (sqliteEngine) BackupChoices() BackupChoices    { return BackupChoices{} }
func (sqliteEngine) BackupScope() BackupScope        { return BackupScopeNone }
func (sqliteEngine) backupToolChecksCAOnly(*DB) bool { return false }

func (sqliteEngine) MaintenanceCommands(quotedTable string) []MaintenanceCommand {
	return []MaintenanceCommand{
		{"Analyze", "ANALYZE " + quotedTable},
		{"Reindex", "REINDEX " + quotedTable},
	}
}

func (sqliteEngine) readsAllResults() bool                  { return false }
func (sqliteEngine) sessionDatabaseSQL() string             { return "" }
func (sqliteEngine) ConnectionFields() ConnectionFields     { return ConnectionFields{} }
func (sqliteEngine) sessionStartSQL() []string              { return nil }
func (sqliteEngine) messagesSQL() string                    { return "" }
func (sqliteEngine) transactionStateAndMessagesSQL() string { return "" }
func (sqliteEngine) TakesEffectAtOnce(string) bool          { return false }
func (sqliteEngine) booleanLiteral(b bool) string           { return booleanWord(b) }

// nonFiniteLiteral: SQLite reads a number too large for a double as an
// infinity, and stores NaN as NULL.
func (sqliteEngine) nonFiniteLiteral(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NULL"
	case f > 0:
		return "9e999"
	}
	return "-9e999"
}

// sqlitePathRefusal rejects paths containing '?' or '#' so user input
// cannot smuggle SQLite URI query parameters or strip driver options as a
// URI fragment.
func sqlitePathRefusal(path string) error {
	for _, c := range []string{"?", "#"} {
		if strings.Contains(path, c) {
			return fmt.Errorf("%s: SQLite cannot open a path that contains '%s'", path, c)
		}
	}
	return nil
}

func openSQLite(cfg Config, w wire) (*sql.DB, error) {
	path := ExpandPath(cfg.Database)
	if !isMemory(path) {
		if err := sqlitePathRefusal(path); err != nil {
			return nil, err
		}
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	if cfg.ReadOnly {
		q.Set("mode", "ro")
		q.Set("_query_only", "1")
		q.Add("_pragma", "query_only(1)")
	} else if !isMemory(path) {
		if _, err := os.Stat(path); err != nil {
			// Opening a missing file would create an empty database
			// where the user expected theirs.
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	var dsn string
	if isMemory(path) {
		dsn = ":memory:?" + q.Encode()
	} else {
		dsn = "file:" + (&url.URL{Path: path}).EscapedPath() + "?" + q.Encode()
	}
	connector, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(w.connector(connector)), nil
}
