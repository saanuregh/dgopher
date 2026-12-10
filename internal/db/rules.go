package db

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"

	"dgopher/internal/sqltext"
)

// connectionRules is how an engine is connected to, opened, pinged and
// driven.
type connectionRules interface {
	// dialect is the Dialect value DialectOf gives.
	dialect() Dialect
	// open makes the pool of a connection, the server's settings and its
	// read-only setting applied; tc is nil for no TLS.
	open(ctx context.Context, cfg Config, ep endpoint, tc *tls.Config, w wire) (openedPool, error)
	// tlsState is whether the pool's connections use TLS, as TLSState
	// says it; tc is the openedPool's.
	tlsState(ctx context.Context, sqldb *sql.DB, cfg Config, tc *tls.Config) string
	// identify reads which engine of the rules' family the server is, and
	// its version (DB.Identify).
	identify(ctx context.Context, q *sql.DB) (Engine, string, error)
	versionQuery() string
	// ConnectionFields are what the connection form asks of the engine
	// beyond host, port, user, password and database.
	ConnectionFields() ConnectionFields
	// CreateFile makes an empty database at path, where there is nothing.
	CreateFile(ctx context.Context, path string) error
	pingStatement() string
	pingsOnReset() bool
	pingAfterError() bool
	beginStatements(opts driver.TxOptions) []string
	endStatement(commit bool) string
	execUnprepared() bool
	bytesAreBinary() bool
	takesServerParameters() bool
	// cancelQuerySQL stops the query of a connection from another, ""
	// where the driver cancels.
	cancelQuerySQL(connectionID int64) string
	// connectionIDSQL reads the id cancelQuerySQL names a session's
	// connection by; "" where cancelQuerySQL is, or names no connection.
	connectionIDSQL() string
}

// sessionRules is what a session sends and reads besides the user's
// statements.
type sessionRules interface {
	// sessionStartSQL are the statements a session sends once its
	// connection opens, as enabling Oracle's DBMS_OUTPUT.
	sessionStartSQL() []string
	// sessionDatabaseSQL reads the database a session works in, where a
	// statement can move it to another, as SQL Server's USE; "" where
	// none can.
	sessionDatabaseSQL() string
	// readsAllResults: a statement may return several results, as a T-SQL
	// batch does, which are all read as it runs, before the next.
	readsAllResults() bool
	// messagesSQL reads what the server printed for the session since it
	// was last read, as Oracle's DBMS_OUTPUT: one text of lines, each
	// ended by a unit separator, then, when lines were left out, a record
	// separator and their count; "" where the driver hands the messages
	// over itself, or there are none.
	messagesSQL() string
	// transactionStateAndMessagesSQL reads, after a statement the user
	// ran, in one row, what transactionStateSQL and messagesSQL read, in
	// that order: one round trip instead of two; "" where they are read
	// apart.
	transactionStateAndMessagesSQL() string
	copyFromStdin() bool
}

// transactionRules is how an engine begins, follows and ends transactions.
type transactionRules interface {
	// BeginStatement is what a session's Begin sends.
	BeginStatement() string
	// ReadOnlyBeginSQL begins a transaction the server keeps from
	// writing, "" where it has none.
	ReadOnlyBeginSQL() string
	// followsTransactionByVerbs: a session knows whether its transaction
	// is open by following the statements it runs, where the driver cannot
	// tell; false where the driver tells, or the engine keeps none.
	followsTransactionByVerbs() bool
	// afterFailedStatement is the transaction after a statement that
	// failed with err (txByVerbs.after); beginsAny: under autocommit off,
	// any statement begins one.
	afterFailedStatement(v txByVerbs, err error, beginsAny bool, rollsBackOnTimeout func() bool) txByVerbs
	// autocommitMayBeOff: a session's autocommit can be turned off, after
	// which any statement may begin a transaction.
	autocommitMayBeOff() bool
	// ExecutableComments: the engine runs what an executable comment holds
	// (/*! … */), as MySQL does.
	ExecutableComments() bool
	// commitsImplicitlyWords is CommitsImplicitly given the statement's
	// leading words, and all of them for the rules that read on.
	commitsImplicitlyWords(words []string, all func() []string) bool
	// setsAutocommitWords is SetsAutocommit given a SET statement's
	// leading words, and all of them.
	setsAutocommitWords(words []string, all func() []string) (on, ok bool)
	beginIsCompound(words []string) bool
	savepointBeginsTransaction() bool
	// OutsideTransaction reports a statement that cannot run in a
	// transaction, which manual commit must then not open for it.
	OutsideTransaction(sql string) bool
	// TakesEffectAtOnce reports a statement that changes something at once
	// even inside a transaction, which Roll Back then does not undo,
	// beyond the schema changes TransactionalDDL leaves out.
	TakesEffectAtOnce(sql string) bool
	// TableTransactionsSQL reads whether a table keeps transactions, given
	// its schema ("" for the session's) and name as two parameters: one
	// row, which TableKeepsTransactions reads. "" where every table keeps
	// them; otherwise a table may keep none, as MySQL's MyISAM tables,
	// whose changes a rollback keeps.
	TableTransactionsSQL() string
	TableKeepsTransactions(row []any) bool
	// RollbackWarningsSQL reads, after a rollback, the server's warnings,
	// whose rows RollbackKeptChanges reads for changes the rollback could
	// not undo; "" where TableTransactionsSQL is.
	RollbackWarningsSQL() string
	RollbackKeptChanges(warnings [][]any) bool
	// RowCountWord is how the engine counts the rows a change makes.
	RowCountWord() string
	// ownRowCountSQL, run in the batch right after a change, reads the
	// rows the change made itself, where the driver's count adds those of
	// the triggers it fired, or is none under SET NOCOUNT ON, as SQL
	// Server's; "" where the driver's count is the change's.
	ownRowCountSQL() string
	// implicitTransactionsSQL reads 1 when the session begins transactions
	// implicitly, in which Begin's then nests, as SQL Server's under
	// IMPLICIT_TRANSACTIONS ON; "" where none does.
	implicitTransactionsSQL() string
	// transactionStateSQL reads, after each statement, whether the server
	// holds a transaction open for the session: a value, or NULL for none;
	// "" where the driver tells (readTxState) or the verbs do.
	transactionStateSQL() string
	// driverTxState reads whether conn is inside a transaction from what
	// its driver keeps (readTxState); ok is false when it cannot tell, as
	// on a connection of another driver. lastTxID is DuckDB's
	// (duckTxState).
	driverTxState(ctx context.Context, conn *sql.Conn, lastTxID *int64) (state TxState, ok bool)
	// driverCommitsStatements: the driver commits each change it runs
	// unless a transaction of its own is open, as go-ora does: the session
	// opens one in the driver while the server holds a transaction, and
	// ends transactions through the driver.
	driverCommitsStatements() bool
	// InterruptAbortsTransaction: stopping a statement aborts the
	// transaction open on its connection.
	InterruptAbortsTransaction() bool
}

// queryRules is how an engine reads the statements a user writes, and
// searches its catalog.
type queryRules interface {
	// NameFolding is how the engine finds an unqualified name.
	NameFolding() NameFolding
	// UseSchemaSQL makes a session find unqualified names in a schema, ""
	// for an engine whose sessions have no schema to change.
	UseSchemaSQL(schema string) string
	// EditorSchemaPreamble is what a new editor on a schema starts with, ""
	// for none.
	EditorSchemaPreamble(schema string) string
	LexDialect() sqltext.Dialect
	// PreviewNewName is the quoted alias of a SET column's new value in
	// Preview Changes.
	PreviewNewName(col string) string
	// FileReadingFunctions are the engine's functions that read the server's
	// files or fetch URLs.
	FileReadingFunctions() []string
	// FileNamesInStrings: the engine reads a file named by a string or a
	// quoted name wherever a table goes, as DuckDB.
	FileNamesInStrings() bool
	Search(ctx context.Context, d *DB, text string, definitions bool) ([]SearchHit, bool, error)
	EnumValues(ctx context.Context, d *DB, typ string) ([]string, error)
}

// planRules is how an engine explains a statement, and reads and advises on
// its plan.
type planRules interface {
	// Explain is how to get a statement's plan, false when the engine
	// cannot, as with analyze where it explains without running.
	Explain(statement string, analyze bool) (ExplainRun, bool)
	// parsePlan reads the rows of an EXPLAIN in the forms Explain asks for,
	// and reports whether they were one.
	parsePlan(cols []string, rows [][]any) (*Plan, bool)
	advisePlanStep(n *PlanNode, add func(n *PlanNode, format string, args ...any) *Advice)
	// scanCheck is the run that tells a statement's scans, without running
	// it, false when the engine estimates none (LargeScans).
	scanCheck(statement string) (ExplainRun, bool)
	// scansOf lists the scans in the results of scanCheck's run, each given
	// by its columns' names and rows, in the plan's order.
	scansOf(names [][]string, rows [][][]any) []Scan
	// tableRowsSQL reads the rows of the tables of the scans whose Rows is
	// -1, as rows of (schema, table, rows); "" when the plan tells them.
	tableRowsSQL(scans []Scan) (string, []any)
	// indexParentsSQL reads the table each (schema, table) is part of,
	// where an index on it covers the part, as a partitioned table of its
	// partition: rows of (schema, table, its schema, its table); "" for an
	// engine whose parts take no index of their own.
	indexParentsSQL(tables [][2]string) (string, []any)
}

// literalRules is how an engine writes values as literals and sends them as
// parameters.
type literalRules interface {
	// ParameterAsText: a parameter typed in goes to the server as text, for
	// the server to read as the type it needs.
	ParameterAsText() bool
	textLiteral(s string) string
	bytesLiteral(b []byte) string
	booleanLiteral(b bool) string
	// nonFiniteLiteral writes NaN or an infinity as the engine reads it,
	// NULL where the engine's numbers hold neither.
	nonFiniteLiteral(f float64) string
	// BooleansAreNumbers: the engine's booleans are 1 and 0.
	BooleansAreNumbers() bool
	offsetTimesAsUTC() bool
	castParameter(placeholder, columnType string) string
	// keyParameter compares a row's key value, as the driver read it,
	// with its column: the placeholder, or it converted to the column's
	// type where the driver sends the value as another the server would
	// compare in, as SQL Server's datetime against a datetimeoffset.
	keyParameter(placeholder, columnType string) string
}

// rowRules is how an engine reads, filters and writes a table's rows.
type rowRules interface {
	// StableOrderByKey: a table's rows are read ordered by its key, for pages
	// and edits to find the same rows.
	StableOrderByKey() bool
	// ShownColumnSQL reads a column, quoted, of a type the driver gives as
	// bytes as text a table's grid shows and edits write back, "" to read
	// it as it is (TableSelectSQL).
	ShownColumnSQL(column, columnType string) string
	// rowLimit limits a SELECT to n rows: top follows its SELECT and
	// DISTINCT, tail ends it (LimitSQL).
	rowLimit(n int) (top, tail string)
	// LikeFilterSQL matches a column's text, ignoring case where the
	// engine can, against pattern, a literal whose % and _ of its own are
	// escaped with a backslash.
	LikeFilterSQL(column, pattern string, not bool) string
	// JSONPathSQL reads a JSON column, quoted, at path, keys and array
	// places; leaf reads a scalar as text rather than a part.
	JSONPathSQL(column string, path []any, leaf bool) string
	// UpdateSetsDefault: an UPDATE may set a column to DEFAULT.
	UpdateSetsDefault() bool
	insertDefaultRowSQL(table string) string
	// UpsertSQL writes an insert of a row that updates the row of its
	// key, or keeps it when UpdatedColumns is empty.
	UpsertSQL(u Upsert) string
	maxParameters() int
}

// profileRules is how an engine profiles a table's columns.
type profileRules interface {
	// ProfilesInOneQuery: the engine profiles all of a table's columns in
	// one statement of its own, as DuckDB's SUMMARIZE.
	ProfilesInOneQuery() bool
	// Comparable reports whether the server can compare a column type's
	// values, for their minimum, maximum and distinct count.
	Comparable(columnType string) bool
	// CountSQL counts a column's values that are not NULL, for a profile.
	CountSQL(column, columnType string) string
	// NullSQL is a NULL a statement selects as a column of its own, for a
	// figure a profile has none of.
	NullSQL() string
}

// typeRules is how an engine names and maps column types.
type typeRules interface {
	// CommonTypes are types of the engine's columns the table form offers;
	// any other may be typed.
	CommonTypes() []string
	columnTypeFor(duckType string) string
	CanonicalType(columnType string) string
	// TypeKindOf is the kind of a column type, with its length or
	// precision and its scale: "" for a type of no kind.
	TypeKindOf(columnType string) (kind TypeKind, size, scale string)
	// TypeOfKind is the column type of a kind, its sizes kept where the
	// type takes them.
	TypeOfKind(kind TypeKind, size, scale string) string
	// nullableWrapper: a column holds NULL only as Nullable(type), and
	// NOT NULL is never written.
	nullableWrapper() bool
	// IgnoresVarcharLength: a varchar's length is not kept.
	IgnoresVarcharLength() bool
}

// ddlRules is how an engine writes the statements that make, change and
// empty tables.
type ddlRules interface {
	// modifyColumnSQL writes the ALTER TABLE clauses, and on PostgreSQL
	// and DuckDB the COMMENT statement, changing a column: the column has
	// its new name already.
	modifyColumnSQL(d Dialect, t TableDesign, was, now ColumnDesign) ([]string, error)
	RenameObjectSQL(obj Object, name string) (string, error)
	// RenameColumnSQL is the statement renaming a column of a table.
	RenameColumnSQL(d Dialect, schema, table, column, name string) string
	// addColumnSQL is the statement adding a column, written as
	// definition, to a table.
	addColumnSQL(d Dialect, schema, table, definition string) string
	// dropColumnSQL are the statements dropping a column of a table.
	dropColumnSQL(d Dialect, schema, table string, c ColumnDesign) []string
	// columnCommentSQL is the statement changing a column's comment from
	// was, where comments are kept apart (commentsApart); "" removes it.
	columnCommentSQL(d Dialect, schema, table, column, was, comment string) string
	// tableCommentSQL is the statement setting a table's comment, which
	// "" removes where the engine keeps comments apart.
	tableCommentSQL(d Dialect, schema, table, comment string) string
	// dropConstraintSQL is the statement dropping a constraint or an
	// index of a table.
	dropConstraintSQL(d Dialect, kind ConstraintKind, schema, table, name string) string
	// createTableSuffix is what follows the parentheses of a CREATE TABLE
	// of t, whose primary key is primaryKey.
	createTableSuffix(d Dialect, t TableDesign, primaryKey []string) string
	// ScriptPreamble is what a schema's script starts with; functions says it
	// makes functions.
	ScriptPreamble(functions bool) string
	// autoIncrementSQL is what a column that numbers its rows says so
	// with, "" where it says nothing.
	autoIncrementSQL() string
	// inlineIntegerKey: a key of one column that numbers its rows is
	// written in its column, as SQLite's INTEGER PRIMARY KEY.
	inlineIntegerKey() bool
	// primaryKeyClause: CREATE TABLE writes a PRIMARY KEY (…) line.
	primaryKeyClause() bool
	// notNullLast: a column's NOT NULL follows its default and what
	// numbers its rows, as Oracle's syntax has it.
	notNullLast() bool
	// keepsColumnExtra: a column's Extra is written in its definition.
	keepsColumnExtra() bool
	// columnCommentInline: comments are written in the column's
	// definition, and the table's in its CREATE TABLE.
	columnCommentInline() bool
	// uniqueAsConstraint: a unique constraint added to a table made is
	// added as a constraint, not as a unique index.
	uniqueAsConstraint() bool
	// replacesPrimaryKeyAtOnce: a table's primary key changes in one
	// statement, dropped and added, as the table may not lack one between.
	replacesPrimaryKeyAtOnce() bool
	// namesTablesWithinSchema: an index and a foreign key name their
	// table without its schema, which is theirs.
	namesTablesWithinSchema() bool
	// TruncateToEmpty: a table's rows are all deleted by TRUNCATE, not
	// DELETE.
	TruncateToEmpty() bool
}

// designRules is what the table designer offers for an engine's tables, and
// how it reads them.
type designRules interface {
	// FirstColumn is the key column a new table starts with: one numbering
	// its rows where the engine does.
	FirstColumn() ColumnDesign
	// RebuildsToAlter: a table changes by being made again, and takes no
	// key added later.
	RebuildsToAlter() bool
	// HasComments: tables and columns keep comments.
	HasComments() bool
	// HasAutoNumbering: a new column may number its rows itself.
	HasAutoNumbering() bool
	// HasForeignKeys: the engine's tables have foreign keys.
	HasForeignKeys() bool
	// HasForeignKeyActions: a foreign key takes ON DELETE and ON UPDATE.
	HasForeignKeyActions() bool
	// ForeignKeyNamesUniqueInSchema: two tables' foreign keys cannot
	// share a name.
	ForeignKeyNamesUniqueInSchema() bool
	// HasSecondaryIndexes: the engine's tables have indexes besides their
	// keys.
	HasSecondaryIndexes() bool
	// KeepsKeyNames: a foreign key is known by its name, not only by what
	// it points at.
	KeepsKeyNames() bool
	// NamesConstraintsItself: the engine names a table's unique
	// constraints and foreign keys from their places and columns.
	NamesConstraintsItself() bool
	// KeysOfMadeTable says why the keys, checks and unique constraints of
	// a table made cannot change, "" when they can.
	KeysOfMadeTable() string
	// FixedKeysNote is what the table designer says of the keys and checks
	// of a table made, "" when it can change them.
	FixedKeysNote() string
	// readDesignExtras reads into a table's design what the Dialect does
	// not read: checks, defaults and the like.
	readDesignExtras(ctx context.Context, d *DB, t *TableDesign) error
	// NormalizeModelTable leaves out of a table read what a data model
	// would write again.
	NormalizeModelTable(t *TableDesign)
}

// accountRules is how an engine lists and manages accounts and privileges.
type accountRules interface {
	// ManagesAccounts: the app manages the engine's users.
	ManagesAccounts() bool
	ListAccounts(ctx context.Context, q Querier) ([]Account, error)
	AccountPrivileges(ctx context.Context, q Querier, a Account) ([]Privilege, error)
	accountName(a Account) string
	CreateAccountSQL(n NewAccount) (string, error)
	PasswordSQL(a Account, password string) (string, error)
	DropAccountSQL(a Account) []string
	GrantSQL(privileges []string, schema, table string, a Account) ([]string, error)
	// GrantRoleSQL is the statement making an account a member of a role.
	GrantRoleSQL(d Dialect, role, a Account) string
	// Privileges are those a grant offers.
	Privileges() []string
	// AccountForm is what the account form asks, and says, for the engine.
	AccountForm() AccountFormFields
}

// backupRules is how an engine backs up, restores and maintains tables.
type backupRules interface {
	// BackupFormats are the forms the engine's databases are backed up in,
	// the one the app offers first first; none for ClickHouse, whose BACKUP
	// runs on the server.
	BackupFormats() []BackupFormat
	PlanBackup(ctx context.Context, d *DB, o BackupOptions) (ToolRun, error)
	PlanRestore(ctx context.Context, d *DB, database, path string, clean bool) (ToolRun, error)
	// BackupNote says how the engine's databases are backed up, or restored.
	BackupNote(restore bool) string
	// BackupChoices are what the backup dialog asks of the engine's backup.
	BackupChoices() BackupChoices
	// BackupScope is the navigator node the engine backs up.
	BackupScope() BackupScope
	backupToolChecksCAOnly(d *DB) bool
	// MaintenanceCommands are the commands that keep a table, named as
	// quotedTable, in shape; a label says what the command locks.
	MaintenanceCommands(quotedTable string) []MaintenanceCommand
}
