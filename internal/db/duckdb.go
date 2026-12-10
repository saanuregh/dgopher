package db

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"strings"

	"dgopher/internal/sqltext"
)

type duckdbEngine struct{ duckdbDialect }

var _ SQLRules = duckdbEngine{}

func (duckdbEngine) Label() string                   { return "DuckDB" }
func (duckdbEngine) Base() Engine                    { return DuckDB }
func (duckdbEngine) ColorHex() string                { return "#c49a00" }
func (duckdbEngine) Mark() string                    { return "DK" }
func (duckdbEngine) DefaultPort() int                { return 0 }
func (duckdbEngine) DefaultUser() string             { return "" }
func (duckdbEngine) Kind() EngineKind                { return KindSQL }
func (duckdbEngine) Transactions() bool              { return true }
func (duckdbEngine) Savepoints() bool                { return false }
func (duckdbEngine) TransactionalDDL() bool          { return true }
func (duckdbEngine) DatabaseField() (string, string) { return "Database", "" }
func (duckdbEngine) urlSchemes() []string            { return []string{"duckdb"} }

func (duckdbEngine) containerImage() containerImage { return containerImage{} }

func (duckdbEngine) urlTLSParameters() map[string]map[string]TLSMode {
	return nil
}

func (duckdbEngine) CloudIdentities() []Identity      { return nil }
func (duckdbEngine) ClearTextPassword() bool          { return false }
func (duckdbEngine) OffersCancelChoice() bool         { return false }
func (duckdbEngine) WarpgatePort() int                { return 0 }
func (duckdbEngine) ServerEnforcesReadOnly() bool     { return true }
func (duckdbEngine) ServerReadOnlySince() string      { return "" }
func (duckdbEngine) DatabasesNeedOwnConnection() bool { return false }
func (duckdbEngine) DefaultSchemaName() string        { return "main" }
func (duckdbEngine) FileExtensions() []string         { return []string{"duckdb", "ddb", "db"} }
func (duckdbEngine) ActivityPages() []ActivityPage    { return nil }
func (duckdbEngine) dialect() Dialect                 { return duckdbDialect{} }

func (duckdbEngine) open(_ context.Context, cfg Config, _ endpoint, tc *tls.Config, w wire) (openedPool, error) {
	connector, err := openDuckDB(cfg, w)
	if err != nil {
		return openedPool{}, err
	}
	return openedPool{sql: sql.OpenDB(connector), apart: connector, single: true, tls: tc}, nil
}

func (duckdbEngine) tlsState(context.Context, *sql.DB, Config, *tls.Config) string { return "" }
func (duckdbEngine) pingStatement() string                                         { return "-- ping" }
func (duckdbEngine) beginStatements(driver.TxOptions) []string                     { return []string{"BEGIN TRANSACTION"} }

func (duckdbEngine) endStatement(commit bool) string {
	if commit {
		return "COMMIT TRANSACTION"
	}
	return "ROLLBACK"
}

func (duckdbEngine) pingsOnReset() bool          { return false }
func (duckdbEngine) execUnprepared() bool        { return false }
func (duckdbEngine) bytesAreBinary() bool        { return false }
func (duckdbEngine) cancelQuerySQL(int64) string { return "" }
func (duckdbEngine) connectionIDSQL() string     { return "" }
func (duckdbEngine) pingAfterError() bool        { return false }
func (duckdbEngine) takesServerParameters() bool { return false }
func (duckdbEngine) copyFromStdin() bool         { return false }

func (duckdbEngine) CreateFile(ctx context.Context, path string) error {
	// An empty file is not a DuckDB database: DuckDB writes its header as
	// it opens a path that does not exist. A path openDuckDB refuses is
	// refused here too.
	if err := duckDBPathRefusal(path); err != nil {
		return err
	}
	sqldb, err := sql.Open("duckdb", path)
	if err != nil {
		return err
	}
	return errors.Join(sqldb.PingContext(ctx), sqldb.Close())
}

func (duckdbEngine) versionQuery() string            { return "SELECT version()" }
func (duckdbEngine) LexDialect() sqltext.Dialect     { return sqltext.Postgres }
func (duckdbEngine) BeginStatement() string          { return "BEGIN" }
func (duckdbEngine) ReadOnlyBeginSQL() string        { return "" }
func (duckdbEngine) followsTransactionByVerbs() bool { return true }

func (duckdbEngine) identify(context.Context, *sql.DB) (Engine, string, error) {
	return DuckDB, "", nil
}

// Any error aborts DuckDB's transaction, a parse error too.
func (duckdbEngine) afterFailedStatement(v txByVerbs, _ error, _ bool, _ func() bool) txByVerbs {
	if v.tx == TxOpen {
		v.tx = TxFailed
	}
	return v
}

func (duckdbEngine) autocommitMayBeOff() bool                                    { return false }
func (duckdbEngine) ExecutableComments() bool                                    { return false }
func (duckdbEngine) commitsImplicitlyWords([]string, func() []string) bool       { return false }
func (duckdbEngine) setsAutocommitWords([]string, func() []string) (on, ok bool) { return false, false }
func (duckdbEngine) beginIsCompound([]string) bool                               { return false }
func (duckdbEngine) savepointBeginsTransaction() bool                            { return false }

func (duckdbEngine) OutsideTransaction(sql string) bool {
	words := nameWords(sql, sqltext.Postgres)
	return len(words) > 0 && words[0] == "VACUUM"
}

func (duckdbEngine) TableTransactionsSQL() string      { return "" }
func (duckdbEngine) TableKeepsTransactions([]any) bool { return true }
func (duckdbEngine) RollbackWarningsSQL() string       { return "" }
func (duckdbEngine) RollbackKeptChanges([][]any) bool  { return false }
func (duckdbEngine) RowCountWord() string              { return "changed" }
func (duckdbEngine) implicitTransactionsSQL() string   { return "" }
func (duckdbEngine) transactionStateSQL() string       { return "" }
func (duckdbEngine) driverCommitsStatements() bool     { return false }
func (duckdbEngine) ownRowCountSQL() string            { return "" }

func (duckdbEngine) driverTxState(ctx context.Context, conn *sql.Conn, lastTxID *int64) (TxState, bool) {
	if !isDuckDBConn(conn) {
		return TxNone, false
	}
	return duckTxState(ctx, conn, lastTxID)
}

func (duckdbEngine) Explain(statement string, analyze bool) (ExplainRun, bool) {
	if analyze {
		return explainWithPrefix("EXPLAIN (ANALYZE, FORMAT JSON) ", statement), true
	}
	return explainWithPrefix("EXPLAIN (FORMAT JSON) ", statement), true
}

func (duckdbEngine) parsePlan(_ []string, rows [][]any) (*Plan, bool) {
	return parseDuckDBPlan(planText(rows))
}

func (d duckdbEngine) scanCheck(statement string) (ExplainRun, bool) {
	return d.Explain(statement, false)
}

// scansOf takes a table's scan. Its estimated cardinality is what the
// filters pushed into it keep, fewer than it reads: the rows of a table
// named with its schema are read from the catalog instead (-1 until
// then).
func (duckdbEngine) scansOf(names [][]string, rows [][][]any) []Scan {
	return planScans(DuckDB, names, rows, func(n *PlanNode) (Scan, bool) {
		op := strings.TrimSpace(n.Op)
		if op != "SEQ_SCAN" && op != "TABLE_SCAN" || n.Target == "" {
			return Scan{}, false
		}
		// A Target is the table, or catalog.schema.table.
		parts := strings.Split(n.Target, ".")
		s := Scan{Table: parts[len(parts)-1], Step: op, Rows: n.Rows}
		if len(parts) > 1 {
			s.Schema, s.Rows = parts[len(parts)-2], -1
		}
		return s, true
	})
}

// tableRowsSQL reads duckdb_tables()'s estimated_size, the rows a table
// holds.
func (d duckdbEngine) tableRowsSQL(scans []Scan) (string, []any) {
	tables := unknownRowScans(scans)
	if len(tables) == 0 {
		return "", nil
	}
	var match []string
	var args []any
	for _, t := range tables {
		match = append(match, "(schema_name = "+d.Placeholder(len(args)+1)+" AND table_name = "+d.Placeholder(len(args)+2)+")")
		args = append(args, t[0], t[1])
	}
	return "SELECT schema_name, table_name, estimated_size FROM duckdb_tables() WHERE " + strings.Join(match, " OR "), args
}

// indexParentsSQL is "": DuckDB's tables have no parts.
func (duckdbEngine) indexParentsSQL([][2]string) (string, []any) { return "", nil }

func (d duckdbEngine) PreviewNewName(col string) string { return d.Quote(col + " → new") }

func (duckdbEngine) advisePlanStep(*PlanNode, func(n *PlanNode, format string, args ...any) *Advice) {
}

func (duckdbEngine) UseSchemaSQL(schema string) string {
	return "USE " + duckdbDialect{}.Quote(schema)
}

func (duckdbEngine) EditorSchemaPreamble(string) string { return "" }
func (duckdbEngine) NameFolding() NameFolding           { return NamesIgnoreCase }

func (duckdbEngine) Search(ctx context.Context, d *DB, text string, definitions bool) ([]SearchHit, bool, error) {
	text = strings.ToLower(text)
	return searchWith(ctx, d, text, duckdbSearch, []any{text, definitions})
}

func (duckdbEngine) EnumValues(_ context.Context, _ *DB, typ string) ([]string, error) {
	return enumListValues(typ, false), nil
}

func (duckdbEngine) ParameterAsText() bool { return false }

// DuckDB reads a backslash in a string as itself, having no
// standard_conforming_strings to turn off, and takes no escape string,
// E'…', after FROM.
func (duckdbEngine) textLiteral(s string) string {
	return textLiteral(s, "chr(0)", standardLiteral)
}

func (duckdbEngine) bytesLiteral(b []byte) string {
	const digits = "0123456789ABCDEF"
	var s strings.Builder
	s.Grow(len("'") + 4*len(b) + len("'::BLOB"))
	s.WriteByte('\'')
	for _, c := range b {
		s.WriteString(`\x`)
		s.WriteByte(digits[c>>4])
		s.WriteByte(digits[c&0xf])
	}
	s.WriteString("'::BLOB")
	return s.String()
}

func (duckdbEngine) BooleansAreNumbers() bool { return false }
func (duckdbEngine) offsetTimesAsUTC() bool   { return false }

func (duckdbEngine) keyParameter(placeholder, _ string) string { return placeholder }

func (duckdbEngine) castParameter(placeholder, columnType string) string {
	return "CAST(" + placeholder + " AS " + columnType + ")"
}

func (duckdbEngine) insertDefaultRowSQL(table string) string {
	return "INSERT INTO " + table + " DEFAULT VALUES"
}

func (duckdbEngine) maxParameters() int               { return 65535 }
func (duckdbEngine) ProfilesInOneQuery() bool         { return true }
func (duckdbEngine) CountSQL(column, _ string) string { return "count(" + column + ")" }
func (duckdbEngine) NullSQL() string                  { return "NULL" }
func (duckdbEngine) Comparable(string) bool           { return true }
func (duckdbEngine) StableOrderByKey() bool           { return true }
func (duckdbEngine) UpdateSetsDefault() bool          { return true }
func (duckdbEngine) InterruptAbortsTransaction() bool { return true }
func (duckdbEngine) FileReadingFunctions() []string   { return duckdbFileReaders }
func (duckdbEngine) FileNamesInStrings() bool         { return true }

func (duckdbEngine) LikeFilterSQL(column, pattern string, not bool) string {
	return "CAST(" + column + " AS VARCHAR)" + likeOperator(true, not) + pattern + ` ESCAPE '\'`
}

func (duckdbEngine) JSONPathSQL(column string, path []any, leaf bool) string {
	return jsonPathSQL(column, path, leaf, false)
}

func (duckdbEngine) UpsertSQL(u Upsert) string { return upsertOnConflictSQL(u) }

func (duckdbEngine) rowLimit(n int) (string, string)      { return limitAtEnd(n) }
func (duckdbEngine) ShownColumnSQL(string, string) string { return "" }

func (duckdbEngine) CommonTypes() []string {
	return []string{"INTEGER", "BIGINT", "SMALLINT", "DECIMAL(12,2)", "DOUBLE", "BOOLEAN", "VARCHAR", "DATE", "TIMESTAMP",
		"TIMESTAMPTZ", "TIME", "INTERVAL", "UUID", "JSON", "BLOB"}
}

func (duckdbEngine) FirstColumn() ColumnDesign {
	return ColumnDesign{Name: "id", PrimaryKey: true, Type: "BIGINT"}
}

func (duckdbEngine) columnTypeFor(duckType string) string { return columnTypesFor(duckType).duckdb }
func (duckdbEngine) CanonicalType(typ string) string      { return commonCanonical(strings.TrimSpace(typ)) }

func (duckdbEngine) modifyColumnSQL(d Dialect, t TableDesign, was, now ColumnDesign) ([]string, error) {
	return alterColumnSQL(d, t, was, now, true)
}

func (duckdbEngine) RenameObjectSQL(obj Object, name string) (string, error) {
	return alterRenameSQL(duckdbDialect{}, obj, name), nil
}

func (duckdbEngine) RenameColumnSQL(d Dialect, schema, table, column, name string) string {
	return renameColumnSQL(d, schema, table, column, name)
}

func (duckdbEngine) addColumnSQL(d Dialect, schema, table, definition string) string {
	return addColumnSQL(d, schema, table, definition)
}

func (duckdbEngine) dropColumnSQL(d Dialect, schema, table string, c ColumnDesign) []string {
	return dropColumnSQL(d, schema, table, c)
}

func (duckdbEngine) columnCommentSQL(d Dialect, schema, table, column, _, comment string) string {
	return columnCommentSQL(d, schema, table, column, comment)
}

func (duckdbEngine) ScriptPreamble(bool) string { return "" }

func (duckdbEngine) TypeKindOf(typ string) (TypeKind, string, string) {
	return commonTypeKind(typ, false, false)
}

func (duckdbEngine) TypeOfKind(kind TypeKind, size, scale string) string {
	return typesOfKind(kind, size, scale).duckdb
}

func (duckdbEngine) nullableWrapper() bool                                   { return false }
func (duckdbEngine) createTableSuffix(Dialect, TableDesign, []string) string { return "" }
func (duckdbEngine) inlineIntegerKey() bool                                  { return false }
func (duckdbEngine) primaryKeyClause() bool                                  { return true }
func (duckdbEngine) RebuildsToAlter() bool                                   { return false }

func (duckdbEngine) dropConstraintSQL(d Dialect, kind ConstraintKind, schema, table, name string) string {
	return dropConstraintSQL(d, kind, schema, table, name)
}

func (duckdbEngine) uniqueAsConstraint() bool       { return false }
func (duckdbEngine) replacesPrimaryKeyAtOnce() bool { return false }

func (duckdbEngine) tableCommentSQL(d Dialect, schema, table, comment string) string {
	return commentOnTableSQL(d, schema, table, comment)
}

func (duckdbEngine) columnCommentInline() bool           { return false }
func (duckdbEngine) HasComments() bool                   { return true }
func (duckdbEngine) keepsColumnExtra() bool              { return false }
func (duckdbEngine) notNullLast() bool                   { return false }
func (duckdbEngine) autoIncrementSQL() string            { return "" }
func (duckdbEngine) HasAutoNumbering() bool              { return false }
func (duckdbEngine) HasForeignKeys() bool                { return true }
func (duckdbEngine) HasForeignKeyActions() bool          { return false }
func (duckdbEngine) ForeignKeyNamesUniqueInSchema() bool { return false }
func (duckdbEngine) HasSecondaryIndexes() bool           { return true }
func (duckdbEngine) KeepsKeyNames() bool                 { return false }
func (duckdbEngine) NamesConstraintsItself() bool        { return false }
func (duckdbEngine) namesTablesWithinSchema() bool       { return false }
func (duckdbEngine) IgnoresVarcharLength() bool          { return true }

func (duckdbEngine) KeysOfMadeTable() string {
	return "DuckDB cannot change the keys or checks of a table it made: make the table again"
}

func (duckdbEngine) FixedKeysNote() string {
	return "DuckDB cannot change the keys or checks of a table it made."
}

func (duckdbEngine) readDesignExtras(ctx context.Context, d *DB, t *TableDesign) error {
	return readDuckDBChecks(ctx, d, t)
}

func (duckdbEngine) NormalizeModelTable(*TableDesign) {}
func (duckdbEngine) TruncateToEmpty() bool            { return false }
func (duckdbEngine) ManagesAccounts() bool            { return false }

func (duckdbEngine) ListAccounts(context.Context, Querier) ([]Account, error) {
	return nil, noAccountsError(DuckDB)
}

func (duckdbEngine) AccountPrivileges(context.Context, Querier, Account) ([]Privilege, error) {
	return nil, noAccountsError(DuckDB)
}

func (duckdbEngine) accountName(a Account) string { return duckdbDialect{}.Quote(a.Name) }

func (duckdbEngine) CreateAccountSQL(n NewAccount) (string, error) {
	if n.Role {
		return createRoleSQL(duckdbDialect{}.Quote(n.Name)), nil
	}
	return "", noAccountsError(DuckDB)
}

func (duckdbEngine) PasswordSQL(Account, string) (string, error) { return "", noAccountsError(DuckDB) }

func (duckdbEngine) DropAccountSQL(a Account) []string {
	return dropUserSQL(duckdbDialect{}.Quote(a.Name), a)
}

func (duckdbEngine) GrantSQL(privileges []string, schema, _ string, _ Account) ([]string, error) {
	if err := grantError(privileges, schema); err != nil {
		return nil, err
	}
	return nil, noAccountsError(DuckDB)
}

func (duckdbEngine) GrantRoleSQL(d Dialect, role, a Account) string { return grantRoleSQL(d, role, a) }

func (duckdbEngine) Privileges() []string { return standardPrivileges() }

func (duckdbEngine) AccountForm() AccountFormFields {
	return AccountFormFields{GrantTargetLabel: "Database"}
}

func (duckdbEngine) BackupFormats() []BackupFormat { return []BackupFormat{BackupParquet} }

func (duckdbEngine) PlanBackup(_ context.Context, d *DB, o BackupOptions) (ToolRun, error) {
	if err := backupOptionsError(d.Config.Engine, o); err != nil {
		return ToolRun{}, err
	}
	return ToolRun{Statement: "EXPORT DATABASE " + Literal(DuckDB, o.Path) + " (FORMAT parquet)"}, nil
}

func (duckdbEngine) PlanRestore(ctx context.Context, d *DB, _, path string, _ bool) (ToolRun, error) {
	return planDuckDBRestore(ctx, d, path)
}

func (duckdbEngine) BackupNote(restore bool) string {
	return backupNoteFor(restore,
		"IMPORT DATABASE reads the folder in a DuckDB of its own, which reaches no file outside it; what it makes is then copied into the database, which must not have its tables.",
		"EXPORT DATABASE writes the schema and each table's rows, in Parquet, in a new folder.")
}

func (duckdbEngine) BackupChoices() BackupChoices    { return BackupChoices{Folder: true} }
func (duckdbEngine) BackupScope() BackupScope        { return BackupScopeNone }
func (duckdbEngine) backupToolChecksCAOnly(*DB) bool { return false }

func (duckdbEngine) MaintenanceCommands(quotedTable string) []MaintenanceCommand {
	return nil
}

func (duckdbEngine) readsAllResults() bool                  { return false }
func (duckdbEngine) sessionDatabaseSQL() string             { return "" }
func (duckdbEngine) ConnectionFields() ConnectionFields     { return ConnectionFields{} }
func (duckdbEngine) sessionStartSQL() []string              { return nil }
func (duckdbEngine) messagesSQL() string                    { return "" }
func (duckdbEngine) transactionStateAndMessagesSQL() string { return "" }
func (duckdbEngine) TakesEffectAtOnce(string) bool          { return false }
func (duckdbEngine) booleanLiteral(b bool) string           { return booleanWord(b) }
func (duckdbEngine) nonFiniteLiteral(f float64) string {
	return standardLiteral(nonFiniteWord(f)) + "::DOUBLE"
}

// openDuckDB is the connector of the DuckDB database cfg names, whose
// connections record what they send.
func openDuckDB(cfg Config, w wire) (driver.Connector, error) {
	path := ExpandPath(cfg.Database)
	if path != ":memory:" && !cfg.ReadOnly {
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	if err := duckDBPathRefusal(path); err != nil {
		return nil, err
	}
	connector, err := duckDBConnector(path, cfg.ReadOnly, cfg.Cloud)
	if err != nil {
		return nil, err
	}
	return w.connector(connector), nil
}

// duckDBPathRefusal says why DuckDB's driver cannot open path, nil when
// it can. The driver cuts the path at its first ?, so a path holding one
// cannot be named; it reads the rest as a URL, so after a # the options,
// read-only and the lock-down among them, would be lost.
func duckDBPathRefusal(path string) error {
	for _, c := range []string{"?", "#"} {
		if strings.Contains(path, c) {
			return fmt.Errorf("%s: DuckDB cannot open a path that contains '%s'", path, c)
		}
	}
	return nil
}
