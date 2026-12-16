package db

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/lists"
	"dgopher/internal/sqltext"

	"github.com/go-sql-driver/mysql"
)

type mysqlEngine struct{ mysqlDialect }

var _ SQLRules = mysqlEngine{}

func (mysqlEngine) Label() string                   { return "MySQL" }
func (mysqlEngine) Base() Engine                    { return MySQL }
func (mysqlEngine) ColorHex() string                { return "#00758f" }
func (mysqlEngine) Mark() string                    { return "MY" }
func (mysqlEngine) DefaultPort() int                { return 3306 }
func (mysqlEngine) DefaultUser() string             { return "root" }
func (mysqlEngine) Kind() EngineKind                { return KindSQL }
func (mysqlEngine) Transactions() bool              { return true }
func (mysqlEngine) Savepoints() bool                { return true }
func (mysqlEngine) TransactionalDDL() bool          { return false }
func (mysqlEngine) DatabaseField() (string, string) { return "Database", "" }
func (mysqlEngine) urlSchemes() []string            { return []string{"mysql"} }

// containerImage: the app's user before root
// (https://hub.docker.com/_/mysql).
func (mysqlEngine) containerImage() containerImage {
	return containerImage{
		repos:    []string{"mysql", "mysql/mysql-server"},
		logins:   []containerLogin{{user: "MYSQL_USER", password: "MYSQL_PASSWORD"}, {password: "MYSQL_ROOT_PASSWORD"}},
		database: []string{"MYSQL_DATABASE"},
	}
}

func (mysqlEngine) urlTLSParameters() map[string]map[string]TLSMode {
	return mysqlURLTLS
}

func (mysqlEngine) CloudIdentities() []Identity      { return tokenIdentities }
func (mysqlEngine) ClearTextPassword() bool          { return true }
func (mysqlEngine) OffersCancelChoice() bool         { return false }
func (mysqlEngine) WarpgatePort() int                { return 33306 }
func (mysqlEngine) ServerEnforcesReadOnly() bool     { return true }
func (mysqlEngine) ServerReadOnlySince() string      { return "" }
func (mysqlEngine) DatabasesNeedOwnConnection() bool { return false }
func (mysqlEngine) DefaultSchemaName() string        { return "" }
func (mysqlEngine) FileExtensions() []string         { return nil }

func (mysqlEngine) ActivityPages() []ActivityPage {
	return []ActivityPage{mysqlSessionsPage(), {
		Name: "Locks", Live: true, Stop: sessionStatement(mysqlStopQuery), Kill: sessionStatement(mysqlEndSession),
		Query: `SELECT t.PROCESSLIST_ID AS id, t.PROCESSLIST_USER AS user, CONCAT_WS('.', l.OBJECT_SCHEMA, l.OBJECT_NAME) AS object,
  l.INDEX_NAME AS index_name, l.LOCK_TYPE AS lock_type, l.LOCK_MODE AS mode, l.LOCK_STATUS AS status,
  (SELECT GROUP_CONCAT(bt.PROCESSLIST_ID) FROM performance_schema.data_lock_waits w
   JOIN performance_schema.threads bt ON bt.THREAD_ID = w.BLOCKING_THREAD_ID
   WHERE w.REQUESTING_ENGINE_LOCK_ID = l.ENGINE_LOCK_ID) AS waits_for,
  LEFT(t.PROCESSLIST_INFO, 300) AS query
FROM performance_schema.data_locks l JOIN performance_schema.threads t ON t.THREAD_ID = l.THREAD_ID
WHERE t.PROCESSLIST_ID <> CONNECTION_ID()
UNION ALL
SELECT t.PROCESSLIST_ID, t.PROCESSLIST_USER, CONCAT_WS('.', m.OBJECT_SCHEMA, m.OBJECT_NAME), NULL, CONCAT('METADATA ', m.OBJECT_TYPE),
  m.LOCK_TYPE, m.LOCK_STATUS, NULL, LEFT(t.PROCESSLIST_INFO, 300)
FROM performance_schema.metadata_locks m JOIN performance_schema.threads t ON t.THREAD_ID = m.OWNER_THREAD_ID
WHERE t.PROCESSLIST_ID IS NOT NULL AND t.PROCESSLIST_ID <> CONNECTION_ID() AND m.OBJECT_TYPE IN ('TABLE', 'SCHEMA')
ORDER BY status = 'GRANTED', id`,
		Hint: "Locks come from performance_schema, which the server must have on, and the user may read.",
	}, mysqlStatisticsPage("Statistics come from performance_schema, which the server must have on, and the user may read.")}
}

// mysqlSessionsPage lists the server's sessions, as MySQL and MariaDB
// show them.
func mysqlSessionsPage() ActivityPage {
	return ActivityPage{
		Name: "Sessions", Live: true, Stop: sessionStatement(mysqlStopQuery), Kill: sessionStatement(mysqlEndSession),
		Query: `SELECT ID AS id, USER AS user, HOST AS host, DB AS db, COMMAND AS command, TIME AS seconds, STATE AS state, LEFT(INFO, 400) AS query
FROM information_schema.PROCESSLIST WHERE ID <> CONNECTION_ID() ORDER BY COMMAND = 'Sleep', TIME DESC`,
	}
}

// mysqlStatisticsPage lists statements by the time they took, from
// performance_schema, with what the page needs of the server.
func mysqlStatisticsPage(hint string) ActivityPage {
	return ActivityPage{
		Name: "Statistics",
		Query: `SELECT LEFT(DIGEST_TEXT, 400) AS query, SCHEMA_NAME AS db, COUNT_STAR AS calls, ROUND(SUM_TIMER_WAIT / 1e9, 1) AS total_ms,
  ROUND(AVG_TIMER_WAIT / 1e9, 2) AS mean_ms, ROUND(MAX_TIMER_WAIT / 1e9, 1) AS max_ms, SUM_ROWS_SENT AS rows_sent, SUM_ROWS_EXAMINED AS rows_examined
FROM performance_schema.events_statements_summary_by_digest WHERE DIGEST_TEXT IS NOT NULL
ORDER BY SUM_TIMER_WAIT DESC LIMIT 500`,
		Hint: hint,
	}
}

func (mysqlEngine) dialect() Dialect { return mysqlDialect{} }

func (mysqlEngine) open(_ context.Context, cfg Config, ep endpoint, tc *tls.Config, w wire) (openedPool, error) {
	sqldb, connector, err := openMySQL(cfg, ep, tc, w, "transaction_read_only")
	return openedPool{sql: sqldb, connector: connector, tls: tc}, err
}

func (mysqlEngine) tlsState(ctx context.Context, sqldb *sql.DB, cfg Config, tc *tls.Config) string {
	if cfg.TLS == TLSPrefer {
		return negotiatedMySQLTLS(ctx, sqldb)
	}
	// Without prefer's fallback to plain text, the connection uses TLS
	// exactly when it was asked for.
	return tlsWord(tc != nil)
}

func (mysqlEngine) pingStatement() string { return "-- ping" }

func (mysqlEngine) beginStatements(opts driver.TxOptions) []string {
	var out []string
	if level := sql.IsolationLevel(opts.Isolation); level != sql.LevelDefault {
		out = append(out, "SET TRANSACTION ISOLATION LEVEL "+map[sql.IsolationLevel]string{
			sql.LevelRepeatableRead:  "REPEATABLE READ",
			sql.LevelReadCommitted:   "READ COMMITTED",
			sql.LevelReadUncommitted: "READ UNCOMMITTED",
			sql.LevelSerializable:    "SERIALIZABLE",
		}[level])
	}
	if opts.ReadOnly {
		return append(out, "START TRANSACTION READ ONLY")
	}
	return append(out, "START TRANSACTION")
}

func (mysqlEngine) endStatement(commit bool) string {
	if commit {
		return "COMMIT"
	}
	return "ROLLBACK"
}

func (mysqlEngine) pingsOnReset() bool   { return false }
func (mysqlEngine) execUnprepared() bool { return false }
func (mysqlEngine) bytesAreBinary() bool { return false }

func (mysqlEngine) cancelQuerySQL(connectionID int64) string {
	return fmt.Sprintf("KILL QUERY %d", connectionID)
}

func (mysqlEngine) connectionIDSQL() string { return "SELECT CONNECTION_ID()" }

func (mysqlEngine) pingAfterError() bool                     { return true }
func (mysqlEngine) takesServerParameters() bool              { return false }
func (mysqlEngine) copyFromStdin() bool                      { return false }
func (mysqlEngine) CreateFile(context.Context, string) error { return noFileError(MySQL) }
func (mysqlEngine) versionQuery() string                     { return "SELECT VERSION()" }
func (mysqlEngine) LexDialect() sqltext.Dialect              { return sqltext.MySQL }
func (mysqlEngine) BeginStatement() string                   { return "START TRANSACTION" }
func (mysqlEngine) ReadOnlyBeginSQL() string                 { return "START TRANSACTION READ ONLY" }
func (mysqlEngine) followsTransactionByVerbs() bool          { return true }

func (mysqlEngine) identify(ctx context.Context, q *sql.DB) (Engine, string, error) {
	return identifyMySQLFamily(ctx, q)
}

// The server rolls back the whole transaction of a deadlock's victim, and
// of a lock wait timeout when told to. Under autocommit off a failed
// statement begins a transaction too.
func (mysqlEngine) afterFailedStatement(v txByVerbs, err error, beginsAny bool, rollsBackOnTimeout func() bool) txByVerbs {
	if n := mysqlErrorNumber(err); n == 1213 || n == 1205 && rollsBackOnTimeout != nil && rollsBackOnTimeout() {
		v.tx = TxNone
	} else if beginsAny {
		v.tx = TxOpen
	}
	return v
}

func (mysqlEngine) autocommitMayBeOff() bool { return true }
func (mysqlEngine) ExecutableComments() bool { return true }

func (mysqlEngine) commitsImplicitlyWords(words []string, all func() []string) bool {
	return commitsImplicitly(words, all)
}

func (mysqlEngine) setsAutocommitWords(_ []string, all func() []string) (on, ok bool) {
	return setsAutocommit(all())
}

// beginIsCompound: MariaDB's BEGIN NOT ATOMIC … END is a compound
// statement, not a transaction.
func (mysqlEngine) beginIsCompound(words []string) bool { return wordAt(words, 1) == "NOT" }

func (mysqlEngine) savepointBeginsTransaction() bool { return false }
func (mysqlEngine) OutsideTransaction(string) bool   { return false }
func (mysqlEngine) TableTransactionsSQL() string {
	return `SELECT e.TRANSACTIONS FROM information_schema.TABLES t
JOIN information_schema.ENGINES e ON e.ENGINE = t.ENGINE
WHERE t.TABLE_SCHEMA = COALESCE(NULLIF(?, ''), DATABASE()) AND t.TABLE_NAME = ?`
}

// TableKeepsTransactions: an engine says NO when it keeps none, as MyISAM.
func (mysqlEngine) TableKeepsTransactions(row []any) bool {
	return len(row) == 0 || !strings.EqualFold(Display(row[0]), "NO")
}

func (mysqlEngine) RollbackWarningsSQL() string { return "SHOW WARNINGS" }

// RollbackKeptChanges looks for warning 1196: some changes to a table
// that keeps no transactions could not be rolled back.
func (mysqlEngine) RollbackKeptChanges(warnings [][]any) bool {
	return slices.ContainsFunc(warnings, func(r []any) bool { return len(r) > 1 && Display(r[1]) == "1196" })
}

func (mysqlEngine) RowCountWord() string            { return "matched" }
func (mysqlEngine) implicitTransactionsSQL() string { return "" }
func (mysqlEngine) transactionStateSQL() string     { return "" }
func (mysqlEngine) driverCommitsStatements() bool   { return false }
func (mysqlEngine) ownRowCountSQL() string          { return "" }

func (mysqlEngine) driverTxState(_ context.Context, conn *sql.Conn, _ *int64) (TxState, bool) {
	return rawTxState(conn, func(dc any) (TxState, bool) {
		c, ok := mysqlConnValue(dc)
		if !ok {
			return TxNone, false
		}
		return mysqlTxState(c)
	})
}

func (mysqlEngine) UseSchemaSQL(schema string) string {
	return "USE " + mysqlDialect{}.Quote(schema)
}

func (mysqlEngine) EditorSchemaPreamble(string) string { return "" }
func (mysqlEngine) NameFolding() NameFolding           { return NamesIgnoreCase }

func (mysqlEngine) Search(ctx context.Context, d *DB, text string, definitions bool) ([]SearchHit, bool, error) {
	text = strings.ToLower(text)
	return searchWith(ctx, d, text, mysqlSearch, []any{text, definitions, text})
}

func (mysqlEngine) EnumValues(_ context.Context, _ *DB, typ string) ([]string, error) {
	return enumListValues(typ, true), nil
}

func (mysqlEngine) ParameterAsText() bool                     { return false }
func (mysqlEngine) textLiteral(s string) string               { return "'" + mysqlEscaper.Replace(s) + "'" }
func (mysqlEngine) bytesLiteral(b []byte) string              { return hexLiteral(b) }
func (mysqlEngine) BooleansAreNumbers() bool                  { return true }
func (mysqlEngine) offsetTimesAsUTC() bool                    { return false }
func (mysqlEngine) keyParameter(placeholder, _ string) string { return placeholder }

func (mysqlEngine) castParameter(placeholder, _ string) string { return placeholder }

func (mysqlEngine) insertDefaultRowSQL(table string) string {
	return "INSERT INTO " + table + " () VALUES ()"
}

func (mysqlEngine) maxParameters() int               { return 65535 }
func (mysqlEngine) ProfilesInOneQuery() bool         { return false }
func (mysqlEngine) CountSQL(column, _ string) string { return "count(" + column + ")" }
func (mysqlEngine) NullSQL() string                  { return "NULL" }
func (mysqlEngine) Comparable(string) bool           { return true }
func (mysqlEngine) StableOrderByKey() bool           { return true }
func (mysqlEngine) UpdateSetsDefault() bool          { return true }
func (mysqlEngine) InterruptAbortsTransaction() bool { return false }
func (mysqlEngine) FileReadingFunctions() []string   { return mysqlFileReaders }
func (mysqlEngine) FileNamesInStrings() bool         { return false }

func (mysqlEngine) LikeFilterSQL(column, pattern string, not bool) string {
	return "CAST(" + column + " AS CHAR)" + likeOperator(false, not) + pattern
}

// MySQL reads a backslash in a string as an escape.
func (mysqlEngine) JSONPathSQL(column string, path []any, leaf bool) string {
	return jsonPathSQL(column, path, leaf, true)
}

func (mysqlEngine) UpsertSQL(u Upsert) string {
	insert := u.InsertSQL()
	if len(u.UpdatedColumns) == 0 {
		return "INSERT IGNORE" + strings.TrimPrefix(insert, "INSERT")
	}
	sets := lists.Map(u.UpdatedColumns, func(c string) string { return c + " = VALUES(" + c + ")" })
	return insert + "\nON DUPLICATE KEY UPDATE " + strings.Join(sets, ", ")
}

func (mysqlEngine) rowLimit(n int) (string, string)      { return limitAtEnd(n) }
func (mysqlEngine) ShownColumnSQL(string, string) string { return "" }

func (mysqlEngine) ManagesAccounts() bool { return true }

func (mysqlEngine) ListAccounts(ctx context.Context, q Querier) ([]Account, error) {
	members := map[string][]string{}
	err := scanRows(ctx, q, `SELECT TO_USER, TO_HOST, FROM_USER, FROM_HOST FROM mysql.role_edges`, nil, func(scan func(...any) error) error {
		var toUser, toHost, fromUser, fromHost string
		if err := scan(&toUser, &toHost, &fromUser, &fromHost); err != nil {
			return err
		}
		key := toUser + "@" + toHost
		members[key] = append(members[key], fromUser+"@"+fromHost)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return scanAll(ctx, q, `SELECT User, Host, account_locked, password_expired, plugin, authentication_string = '' FROM mysql.user ORDER BY User, Host`, nil,
		func(scan func(...any) error) (Account, error) {
			var a Account
			var locked, expired, plugin string
			var noPassword bool
			if err := scan(&a.Name, &a.Host, &locked, &expired, &plugin, &noPassword); err != nil {
				return a, err
			}
			// A role of MySQL is an account locked and without a password.
			a.Role = locked == "Y" && noPassword
			if locked == "Y" {
				a.Attributes = append(a.Attributes, "locked")
			}
			if expired == "Y" {
				a.Attributes = append(a.Attributes, "password expired")
			}
			a.Attributes = append(a.Attributes, "logs in with "+plugin)
			a.MemberOf = members[a.Name+"@"+a.Host]
			return a, nil
		})
}

func (mysqlEngine) AccountPrivileges(ctx context.Context, q Querier, a Account) ([]Privilege, error) {
	return showGrants(ctx, q, mysqlAccountName(a))
}

func (mysqlEngine) accountName(a Account) string { return mysqlAccountName(a) }

func (mysqlEngine) CreateAccountSQL(n NewAccount) (string, error) {
	return mysqlCreateAccountSQL(MySQL, mysqlAccountName, n), nil
}

// mysqlCreateAccountSQL creates a user or a role of MySQL, or an engine
// built on it, which name and engine e's literals write.
func mysqlCreateAccountSQL(e Engine, name func(Account) string, n NewAccount) string {
	if n.Role {
		return createRoleSQL(name(n.Account))
	}
	return "CREATE USER " + name(n.Account) + " IDENTIFIED BY " + Literal(e, n.Password)
}

func (mysqlEngine) PasswordSQL(a Account, password string) (string, error) {
	return mysqlPasswordSQL(MySQL, mysqlAccountName, a, password), nil
}

// mysqlPasswordSQL changes an account's password as mysqlCreateAccountSQL
// writes it.
func mysqlPasswordSQL(e Engine, name func(Account) string, a Account, password string) string {
	return "ALTER USER " + name(a) + " IDENTIFIED BY " + Literal(e, password)
}

func (mysqlEngine) DropAccountSQL(a Account) []string { return dropUserSQL(mysqlAccountName(a), a) }

func (mysqlEngine) GrantSQL(privileges []string, schema, table string, a Account) ([]string, error) {
	return grantOnDatabaseSQL(mysqlDialect{}, privileges, schema, table, mysqlAccountName(a))
}

func (mysqlEngine) GrantRoleSQL(d Dialect, role, a Account) string { return grantRoleSQL(d, role, a) }

func (mysqlEngine) Privileges() []string { return standardPrivileges() }

func (mysqlEngine) AccountForm() AccountFormFields {
	return AccountFormFields{Host: true, GrantTargetLabel: "Database"}
}

func (mysqlEngine) readsAllResults() bool                  { return false }
func (mysqlEngine) sessionDatabaseSQL() string             { return "" }
func (mysqlEngine) ConnectionFields() ConnectionFields     { return ConnectionFields{} }
func (mysqlEngine) sessionStartSQL() []string              { return nil }
func (mysqlEngine) messagesSQL() string                    { return "" }
func (mysqlEngine) transactionStateAndMessagesSQL() string { return "" }
func (mysqlEngine) TakesEffectAtOnce(string) bool          { return false }
func (mysqlEngine) booleanLiteral(b bool) string           { return booleanWord(b) }

// nonFiniteLiteral: MySQL's numbers hold no NaN or infinity.
func (mysqlEngine) nonFiniteLiteral(float64) string { return "NULL" }

// negotiatedMySQLTLS reads whether a connection of a MySQL pool uses TLS,
// from the session's cipher.
func negotiatedMySQLTLS(ctx context.Context, sqldb *sql.DB) string {
	var name, cipher string
	if err := sqldb.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Ssl_cipher'").Scan(&name, &cipher); err != nil {
		return ""
	}
	return tlsWord(cipher != "")
}

// openMySQL returns the pool of a MySQL server, and the cancel connector
// without user on-connect statements; readOnly is the session variable
// that makes a read-only connection's transactions read-only, "" for a
// server that has none, where the app's check alone refuses writes.
func openMySQL(cfg Config, ep endpoint, tc *tls.Config, w wire, readOnly string) (*sql.DB, driver.Connector, error) {
	mc := mysql.NewConfig()
	mc.User = cfg.User
	mc.Passwd = cfg.Password
	mc.Net = "tcp"
	mc.Addr = net.JoinHostPort(ep.host, strconv.Itoa(ep.port))
	mc.DBName = cfg.Database
	mc.Timeout = 15 * time.Second
	mc.ConnectionAttributes = "program_name:" + appName
	// Rows matched, not only those changed: an edit must touch exactly
	// one row, even one already holding the new value.
	mc.ClientFoundRows = true
	// Prefer is the driver's "preferred": unverified TLS when the server
	// offers it, else plain text; here with the client certificate too.
	mc.TLS, mc.AllowFallbackToPlaintext = tc, cfg.TLS == TLSPrefer
	// LDAP, PAM and the clouds' identities take the password, or the
	// token, as it is; Validate keeps that to TLS.
	mc.AllowCleartextPasswords = cfg.ClearTextPassword || cfg.Identity != ""
	// With a BeforeConnect the driver gives each connection a copy of the
	// configuration; without, prefer's fallback to plain text clears the
	// TLS of the one configuration every later connection of the pool
	// shares, which then never asks for TLS again.
	beforeConnect := func(context.Context, *mysql.Config) error { return nil }
	if cfg.Identity != "" {
		beforeConnect = func(ctx context.Context, c *mysql.Config) error {
			token, err := identityToken(ctx, cfg)
			c.Passwd = token
			return err
		}
	}
	if err := mc.Apply(mysql.BeforeConnect(beforeConnect)); err != nil {
		return nil, nil, err
	}
	var onConnect []string
	if cfg.ReadOnly && readOnly != "" {
		// Sent as SET on every new connection.
		mc.Params = map[string]string{readOnly: "1"}
		onConnect = append(onConnect, "SET "+readOnly+" = 1")
	}
	inner, err := mysql.NewConnector(mc)
	if err != nil {
		return nil, nil, err
	}
	auxWire := w
	auxWire.statements = nil
	return sql.OpenDB(w.connector(inner, onConnect...)), auxWire.connector(inner, onConnect...), nil
}
