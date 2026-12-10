package db

import "fmt"

// engineRules is what every engine answers, Redis and an engine no build
// knows included.
type engineRules interface {
	Label() string
	// Base is the engine whose rules a flavor runs on, the engine itself
	// for one that is not a flavor.
	Base() Engine
	// ColorHex tints the engine's icon, as "#rrggbb".
	ColorHex() string
	// Mark is the two letters that stand for the engine where its name
	// has no room, as on a connection's badge in the navigator.
	Mark() string
	DefaultPort() int
	DefaultUser() string
	Kind() EngineKind
	Transactions() bool
	Savepoints() bool
	TransactionalDDL() bool
	// DatabaseField is the connection form's label of the database, and
	// what it shows when empty.
	DatabaseField() (label, placeholder string)
	urlSchemes() []string
	// containerImage is how a container of the engine's images is
	// reached, the zero value for an engine that has none.
	containerImage() containerImage
	// urlTLSParameters are a URL's TLS parameters, with the mode each of
	// their values means.
	urlTLSParameters() map[string]map[string]TLSMode
	// CloudIdentities are the Identities a connection may log in with,
	// none for an engine that takes no token.
	CloudIdentities() []Identity
	ClearTextPassword() bool
	// OffersCancelChoice: a connection may cancel a statement with one sent
	// from a separate connection (CancelByStatement), as gateways that drop
	// the protocol's own cancel need, instead of the driver's cancel.
	OffersCancelChoice() bool
	// WarpgatePort is Warpgate's default listener for the engine's
	// protocol, 0 where Warpgate reaches the engine only through its SSH
	// listener.
	WarpgatePort() int
	// ServerEnforcesReadOnly: the server refuses the writes of a
	// read-only connection too, not the app's check alone.
	ServerEnforcesReadOnly() bool
	// ServerReadOnlySince is the server version from which
	// ServerEnforcesReadOnly holds, the app's check alone before it; ""
	// when it holds on every version the app supports.
	ServerReadOnlySince() string
	DatabasesNeedOwnConnection() bool
	// DefaultSchemaName is the schema a database's tables are in unless
	// named, "" when that is the connection's database.
	DefaultSchemaName() string
	// FileExtensions are those of the engine's database files, for a file
	// engine.
	FileExtensions() []string
	// ActivityPages are the pages of the server's activity, none for an
	// engine that runs inside the app.
	ActivityPages() []ActivityPage
}

// EngineKind is the family of an engine, whose rules it answers besides
// engineRules.
type EngineKind int

const (
	// KindSQL engines speak SQL; their rules are SQLRules.
	KindSQL EngineKind = iota + 1
	// KindKeyValue engines store values by key; their rules are
	// KeyValueRules.
	KindKeyValue
	// KindDocument engines store documents; their rules are DocumentRules.
	KindDocument
)

// KeyValueRules is what a key-value engine answers besides; packages
// outside db reach it through KeyValue.
type KeyValueRules interface {
	engineRules
	// DefaultKeySeparator splits key names into folders unless a
	// connection says otherwise.
	DefaultKeySeparator() string
	// NoSearchNote tells a server without search where it comes from.
	NoSearchNote() string
	// ClusterDatabases reports whether a cluster may hold databases
	// other than 0.
	ClusterDatabases() bool
	// BloomFilterType is how TYPE names a Bloom filter of the engine's
	// module.
	BloomFilterType() string
}

// SQLRules is what an engine that speaks SQL answers besides; packages
// outside db reach it through SQL.
type SQLRules interface {
	engineRules
	Dialect
	connectionRules
	sessionRules
	transactionRules
	queryRules
	planRules
	literalRules
	rowRules
	profileRules
	typeRules
	ddlRules
	designRules
	accountRules
	backupRules
}

// ExplainRun is how to get a plan on one session: Before, then Statement,
// whose rows hold the plan unless Read's do, then After, even on failure.
type ExplainRun struct {
	Before    []string
	Statement string
	// Offset is how many bytes of Statement come before the user's text.
	Offset int
	// Read is "" when Statement's own rows hold the plan.
	Read string
	// RunsWhole: Statement's rows are read to their end, and dropped,
	// before Read, as what Oracle measures of a run is of a cursor read
	// whole.
	RunsWhole bool
	// ReviewsTyped: the safety policy reads the statement as typed,
	// Statement[Offset:], not Statement: the app's text around it, as
	// Oracle's EXPLAIN PLAN, writes only rows Discard removes.
	ReviewsTyped bool
	// Discard removes what Statement wrote for Read, in a transaction the
	// session held before the run; one the run began itself is rolled
	// back instead (Session.RunExplain).
	Discard []string
	After   []string
}

// ActivityPage is a page of a server's activity: what a statement lists,
// and how to stop what a row runs.
type ActivityPage struct {
	Name  string
	Query string
	// Live pages read again every 2 seconds; the others when asked, as
	// their statements weigh on the server.
	Live bool
	// Stop and Kill return the statement that cancels the query of a row,
	// and the one that ends its session, nil when the page has none. A
	// row's first column names its session; they return "" for a row
	// naming none, for which NoSession says what to do instead.
	Stop      func(row []any) string
	Kill      func(row []any) string
	NoSession string
	// Hint says what the page needs of the server, when it fails.
	Hint string
	// EmptyHint says why the page may read no rows, "" when it says nothing.
	EmptyHint string
	// Metrics shows the page's one row as tiles, with rates between reads.
	Metrics bool
}

// MaintenanceCommand is a command that keeps a table in shape.
type MaintenanceCommand struct {
	Label, SQL string
}

// TypeKind is a type's kind, as a model moved to another engine is typed
// through: the common types of SQL, sizes kept, which every engine has a
// type for.
type TypeKind string

const (
	TypeKindSmallint    TypeKind = "smallint"
	TypeKindInteger     TypeKind = "integer"
	TypeKindBigint      TypeKind = "bigint"
	TypeKindDecimal     TypeKind = "decimal"
	TypeKindReal        TypeKind = "real"
	TypeKindDouble      TypeKind = "double"
	TypeKindBoolean     TypeKind = "boolean"
	TypeKindVarchar     TypeKind = "varchar"
	TypeKindChar        TypeKind = "char"
	TypeKindText        TypeKind = "text"
	TypeKindDate        TypeKind = "date"
	TypeKindTime        TypeKind = "time"
	TypeKindTimestamp   TypeKind = "timestamp"
	TypeKindTimestampTZ TypeKind = "timestamptz"
	TypeKindUUID        TypeKind = "uuid"
	TypeKindJSON        TypeKind = "json"
	TypeKindBlob        TypeKind = "blob"
)

// NameFolding is how an engine finds an unqualified name a statement
// writes.
type NameFolding int

const (
	// NamesFoldToLower: an unquoted name is found in lower case, a quoted
	// one as written.
	NamesFoldToLower NameFolding = iota
	// NamesKeepCase: a name is found as written.
	NamesKeepCase
	// NamesIgnoreCase: a name is found whatever its case, the exact one
	// first.
	NamesIgnoreCase
	// NamesFoldToUpper: an unquoted name is found in upper case, a quoted
	// one as written, as Oracle's.
	NamesFoldToUpper
)

// ConnectionFields are what the connection form asks of an engine beyond
// host, port, user, password and database.
type ConnectionFields struct {
	// SID: the database may name an instance's SID rather than a service
	// (OracleConfig.SID).
	SID bool
	// Wallet: TLS may take the certificates of an Oracle wallet
	// (OracleConfig.Wallet).
	Wallet bool
	// Token: the secret is a token, which needs no user.
	Token bool
	// CertPin: TLS may pin the server's certificate
	// (Config.TLSFingerprint), and is either that, verified, or off.
	CertPin bool
	// KeepsAlive: the protocol keeps the connection alive itself, as
	// Quack's heartbeat, so the keep-alive option does not apply.
	KeepsAlive bool
	// NoHost: a service reached by its name, as MotherDuck, without a
	// host, a port or a network route of the user's.
	NoHost bool
	// TokenRequired: it does not connect without a token, which the open
	// refuses before anything else.
	TokenRequired bool
	// TokenNote says more of the token under its field, "" for nothing.
	TokenNote string
}

// ConstraintKind is what a dropped constraint is.
type ConstraintKind int

const (
	ConstraintForeignKey ConstraintKind = iota
	ConstraintCheck
	ConstraintIndex
	ConstraintPrimaryKey
)

// BackupChoices are what the backup dialog asks of an engine's backup.
type BackupChoices struct {
	// Content asks whether to keep the schema, the data or both.
	Content bool
	// Clean asks whether a restore drops what it makes first.
	Clean bool
	// Folder: a backup is a folder, not a file.
	Folder bool
	// RestoreKeepsPart: a restore is not one transaction, so one stopped,
	// or failed, keeps what it restored so far.
	RestoreKeepsPart bool
	// RestoresByPlan: every backup restores by PlanRestore, none as a SQL
	// file Run SQL File runs.
	RestoresByPlan bool
	// RestoreEndsSessions: a restore ends the other sessions in the
	// database, rolling their transactions back.
	RestoreEndsSessions bool
	// RestoreOnServer: every backup restores from a file on the server.
	RestoreOnServer bool
}

// BackupScope is the navigator node an engine backs up.
type BackupScope int

const (
	BackupScopeNone BackupScope = iota
	BackupScopeDatabase
	BackupScopeSchema
)

// AccountFormFields are what the account form asks, and says, for an
// engine.
type AccountFormFields struct {
	// Host asks where an account may connect from.
	Host bool
	// RoleWithoutHost asks no host for a role, which has none.
	RoleWithoutHost bool
	// CreateOptions asks whether a new user may create databases and
	// roles.
	CreateOptions bool
	// GrantTargetLabel names what a grant's privileges are on.
	GrantTargetLabel string
	// PrivilegesNote says which privileges are listed, "" for no note.
	PrivilegesNote string
}

var registeredRules = map[Engine]engineRules{
	Postgres:    postgresEngine{},
	CockroachDB: cockroachdbEngine{},
	YugabyteDB:  yugabytedbEngine{},
	TimescaleDB: timescaledbEngine{},
	MySQL:       mysqlEngine{},
	MariaDB:     mariadbEngine{},
	TiDB:        tidbEngine{},
	ClickHouse:  clickhouseEngine{},
	Redis:       redisEngine{},
	Valkey:      valkeyEngine{},
	MongoDB:     mongodbEngine{},
	FerretDB:    ferretdbEngine{},
	SQLite:      sqliteEngine{},
	DuckDB:      duckdbEngine{},
	Quack:       quackEngine{},
	MotherDuck:  motherduckEngine{},
	SQLServer:   sqlserverEngine{},
	Oracle:      oracleEngine{},
}

// rulesOf returns an engine's rules; unknownEngine's for an ID no build
// knows.
func rulesOf(e Engine) engineRules {
	if r, ok := registeredRules[e]; ok {
		return r
	}
	return unknownEngine{id: e}
}

// SQL returns the engine's SQL rules; false for an engine that does not
// speak SQL or that no build knows.
func SQL(e Engine) (SQLRules, bool) {
	r, ok := rulesOf(e).(SQLRules)
	return r, ok
}

// KeyValue returns the engine's key-value rules; false for an engine that
// is not key-value or that no build knows.
func KeyValue(e Engine) (KeyValueRules, bool) {
	r, ok := rulesOf(e).(KeyValueRules)
	return r, ok
}

// rulesOfDialect returns the SQL rules of a Dialect's engine: every
// Dialect is a SQL engine's.
func rulesOfDialect(d Dialect) SQLRules {
	r, _ := SQL(d.Engine())
	return r
}

// The backup dialog's notes; an engine without one of its own shows
// mysqldump's.
const (
	mysqldumpBackupNote = "mysqldump writes it, in one transaction, with routines, triggers and events; it must be installed."
	sqlFileRestoreNote  = "A SQL file, as mysqldump writes, runs as Run SQL File runs it."
)

// backupNoteFor is the restore note when restoring, else the backup note.
func backupNoteFor(restore bool, restoreNote, backupNote string) string {
	if restore {
		return restoreNote
	}
	return backupNote
}

// sessionStatement returns the statement acting on the session a row's
// first column names.
func sessionStatement(format string) func(row []any) string {
	return func(r []any) string { return fmt.Sprintf(format, Display(r[0])) }
}

// The methods below give the rules every engine answers to the packages
// outside db, which reach the SQL rules through SQL. The functions after
// them combine rules, or keep the answer the switches they replaced gave
// an engine without SQL rules.

// Label is the engine's display name.
func (e Engine) Label() string { return rulesOf(e).Label() }

// Base is the engine a flavor runs on, as MySQL for MariaDB; the engine
// itself for one that is not a flavor.
func (e Engine) Base() Engine { return rulesOf(e).Base() }

// DefaultPort is the port the engine listens on unless configured otherwise.
func (e Engine) DefaultPort() int { return rulesOf(e).DefaultPort() }

// DefaultUser is the user most installations of the engine start with.
func (e Engine) DefaultUser() string { return rulesOf(e).DefaultUser() }

// IsSQL reports whether the engine speaks SQL.
func (e Engine) IsSQL() bool { return e.Kind() == KindSQL }

// IsKeyValue reports whether the engine stores values by key, as Redis.
func (e Engine) IsKeyValue() bool { return e.Kind() == KindKeyValue }

// Kind is the engine's family; SQL for an engine no build knows.
func (e Engine) Kind() EngineKind { return rulesOf(e).Kind() }

// IsFile reports whether the engine's databases are files on this
// computer, opened by path rather than reached over the network.
func (e Engine) IsFile() bool { return len(rulesOf(e).FileExtensions()) > 0 }

// TransactionalDDL reports whether the engine's schema changes can run in
// a transaction, all or none, as PostgreSQL's, SQLite's and DuckDB's can.
func (e Engine) TransactionalDDL() bool { return rulesOf(e).TransactionalDDL() }

// Transactions reports whether a client can hold a transaction of the
// engine's open: ClickHouse and Redis have none.
func (e Engine) Transactions() bool { return rulesOf(e).Transactions() }

// Savepoints reports whether the engine nests a savepoint in an open
// transaction, which a failed statement can roll back to alone: DuckDB's
// grammar has none, and ClickHouse holds no transactions.
func (e Engine) Savepoints() bool { return rulesOf(e).Savepoints() }

// ColorHex tints the engine's icon, as "#rrggbb".
func (e Engine) ColorHex() string { return rulesOf(e).ColorHex() }

// Mark is the two letters that stand for the engine where its name has
// no room: PG for PostgreSQL, CH for ClickHouse.
func (e Engine) Mark() string { return rulesOf(e).Mark() }

// DatabaseField is the connection form's label of the database, and what
// it shows when empty.
func (e Engine) DatabaseField() (label, placeholder string) { return rulesOf(e).DatabaseField() }

// CloudIdentity reports whether a connection may log in with an Identity.
func (e Engine) CloudIdentity() bool { return len(e.CloudIdentities()) > 0 }

// CloudIdentities are the Identities a connection may log in with.
func (e Engine) CloudIdentities() []Identity { return rulesOf(e).CloudIdentities() }

// ClearTextPassword reports whether a connection may send its password as
// clear text.
func (e Engine) ClearTextPassword() bool { return rulesOf(e).ClearTextPassword() }

// OffersCancelChoice says whether a connection may set CancelWith to
// CancelByStatement.
func (e Engine) OffersCancelChoice() bool { return rulesOf(e).OffersCancelChoice() }

// WarpgatePort is Warpgate's default port for the engine, 0 for none but
// its SSH listener.
func (e Engine) WarpgatePort() int { return rulesOf(e).WarpgatePort() }

// WarpgatePostgresPort is Warpgate's default PostgreSQL listener, where it
// asks for approvals in the browser.
const WarpgatePostgresPort = 55432

// ServerEnforcesReadOnly reports whether the server refuses the writes of
// a read-only connection too, not the app's check alone.
func (e Engine) ServerEnforcesReadOnly() bool { return rulesOf(e).ServerEnforcesReadOnly() }

// ServerReadOnlySince is the server version from which the server refuses
// a read-only connection's writes, "" when every supported one does.
func (e Engine) ServerReadOnlySince() string { return rulesOf(e).ServerReadOnlySince() }

// DatabasesNeedOwnConnection reports whether each database of a server
// is reached by a connection of its own.
func (e Engine) DatabasesNeedOwnConnection() bool { return rulesOf(e).DatabasesNeedOwnConnection() }

// DefaultSchemaName is the schema a database's tables are in unless
// named, "" when that is the connection's database.
func (e Engine) DefaultSchemaName() string { return rulesOf(e).DefaultSchemaName() }

// FileExtensions are those of a file engine's database files.
func (e Engine) FileExtensions() []string { return rulesOf(e).FileExtensions() }

// ActivityPages are the pages of the server's activity, none for an
// engine that runs inside the app.
func (e Engine) ActivityPages() []ActivityPage { return rulesOf(e).ActivityPages() }

// Explain is how to get a statement's plan, false when the engine cannot:
// an engine without SQL rules is sent EXPLAIN, and explains without
// running.
func Explain(e Engine, statement string, analyze bool) (ExplainRun, bool) {
	if r, ok := SQL(e); ok {
		return r.Explain(statement, analyze)
	}
	if analyze {
		return explainWithPrefix("", statement), false
	}
	return explainWithPrefix("EXPLAIN ", statement), true
}

// ReadsAllResults reports whether a statement may return several
// results, as a T-SQL batch does, which are read whole as it runs.
func ReadsAllResults(e Engine) bool {
	r, ok := SQL(e)
	return ok && r.readsAllResults()
}

// JSONPathSQL reads a JSON column, quoted, at path, keys and array places;
// leaf reads a scalar as text rather than a part of the document.
func JSONPathSQL(e Engine, column string, path []any, leaf bool) string {
	if r, ok := SQL(e); ok {
		return r.JSONPathSQL(column, path, leaf)
	}
	return jsonPathSQL(column, path, leaf, false)
}

// SchemaChangesCommit reports whether a schema change cannot be part of a
// transaction, so that a table is made before one opens.
func SchemaChangesCommit(e Engine) bool {
	_, ok := SQL(e)
	return ok && !e.TransactionalDDL()
}
