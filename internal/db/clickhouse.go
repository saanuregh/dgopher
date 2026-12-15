package db

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/sqltext"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// ServerParam is an argument the server binds itself, as a ClickHouse
// {name:Type} parameter; Value is its text, \N for NULL.
type ServerParam struct {
	Name, Value string
}

// withServerParams moves the ServerParams out of args and, on ClickHouse,
// into ctx.
func withServerParams(ctx context.Context, e Engine, args []any) (context.Context, []any, error) {
	params := clickhouse.Parameters{}
	var rest []any
	for _, a := range args {
		if p, ok := a.(ServerParam); ok {
			params[p.Name] = p.Value
		} else {
			rest = append(rest, a)
		}
	}
	if len(params) == 0 {
		return ctx, args, nil
	}
	if r, ok := SQL(e); !ok || !r.takesServerParameters() {
		return ctx, nil, fmt.Errorf("%s does not take server parameters", e)
	}
	return clickhouse.Context(ctx, clickhouse.WithParameters(params)), rest, nil
}

type clickhouseEngine struct{ clickhouseDialect }

var _ SQLRules = clickhouseEngine{}

func (clickhouseEngine) Label() string                   { return "ClickHouse" }
func (clickhouseEngine) Base() Engine                    { return ClickHouse }
func (clickhouseEngine) ColorHex() string                { return "#d4a10a" }
func (clickhouseEngine) Mark() string                    { return "CH" }
func (clickhouseEngine) DefaultPort() int                { return 9000 }
func (clickhouseEngine) DefaultUser() string             { return "default" }
func (clickhouseEngine) Kind() EngineKind                { return KindSQL }
func (clickhouseEngine) Transactions() bool              { return false }
func (clickhouseEngine) Savepoints() bool                { return false }
func (clickhouseEngine) TransactionalDDL() bool          { return false }
func (clickhouseEngine) DatabaseField() (string, string) { return "Database", "" }
func (clickhouseEngine) urlSchemes() []string            { return []string{"clickhouse", "ch"} }

// containerImage: the native port before HTTP's
// (https://hub.docker.com/_/clickhouse).
func (clickhouseEngine) containerImage() containerImage {
	return containerImage{
		repos:    []string{"clickhouse/clickhouse-server", "yandex/clickhouse-server"},
		logins:   []containerLogin{{user: "CLICKHOUSE_USER", password: "CLICKHOUSE_PASSWORD"}},
		database: []string{"CLICKHOUSE_DB"},
		ports:    []containerPort{{port: 9000}, {port: 8123, scheme: "clickhouse:http"}},
	}
}

func (clickhouseEngine) urlTLSParameters() map[string]map[string]TLSMode {
	return clickhouseURLTLS
}

func (clickhouseEngine) CloudIdentities() []Identity      { return nil }
func (clickhouseEngine) ClearTextPassword() bool          { return false }
func (clickhouseEngine) OffersCancelChoice() bool         { return false }
func (clickhouseEngine) WarpgatePort() int                { return 0 }
func (clickhouseEngine) ServerEnforcesReadOnly() bool     { return true }
func (clickhouseEngine) ServerReadOnlySince() string      { return "" }
func (clickhouseEngine) DatabasesNeedOwnConnection() bool { return false }
func (clickhouseEngine) DefaultSchemaName() string        { return "default" }
func (clickhouseEngine) FileExtensions() []string         { return nil }

func (clickhouseEngine) ActivityPages() []ActivityPage {
	return []ActivityPage{{
		Name: "Sessions", Live: true,
		Stop: func(r []any) string {
			return "KILL QUERY WHERE query_id = " + Literal(ClickHouse, r[0]) + " ASYNC"
		},
		Query: `SELECT query_id, user, round(elapsed, 1) AS seconds, read_rows, formatReadableSize(memory_usage) AS memory, left(query, 400) AS query
FROM system.processes WHERE query_id != queryID() ORDER BY elapsed DESC`,
	}, {
		Name: "Statistics",
		Query: `SELECT any(left(query, 400)) AS query, count() AS calls, round(sum(query_duration_ms)) AS total_ms, round(avg(query_duration_ms), 1) AS mean_ms,
  max(query_duration_ms) AS max_ms, sum(read_rows) AS read_rows, formatReadableSize(sum(read_bytes)) AS read, formatReadableSize(max(memory_usage)) AS peak_memory
FROM system.query_log WHERE type = 'QueryFinish' AND event_time > now() - INTERVAL 1 DAY
GROUP BY normalized_query_hash ORDER BY total_ms DESC LIMIT 500`,
		Hint: "Statistics come from system.query_log, which the server keeps when log_queries is on.",
	}, {
		Name: "Metrics", Live: true, Metrics: true,
		Query: `SELECT uptime() AS uptime,
  (SELECT value FROM system.metrics WHERE metric = 'Query') AS queries,
  (SELECT sum(value) FROM system.metrics WHERE metric IN ('TCPConnection', 'HTTPConnection', 'MySQLConnection', 'PostgreSQLConnection')) AS connections,
  (SELECT value FROM system.metrics WHERE metric = 'MemoryTracking') AS memory,
  (SELECT value FROM system.metrics WHERE metric = 'Merge') AS merges,
  (SELECT count() FROM system.parts WHERE active) AS parts,
  (SELECT value FROM system.asynchronous_metrics WHERE metric = 'LoadAverage1') AS load,
  (SELECT value FROM system.events WHERE event = 'Query') AS queries_run,
  (SELECT value FROM system.events WHERE event = 'SelectedRows') AS rows_read,
  (SELECT value FROM system.events WHERE event = 'InsertedRows') AS rows_inserted`,
	}}
}

func (clickhouseEngine) dialect() Dialect { return clickhouseDialect{} }

func (clickhouseEngine) open(ctx context.Context, cfg Config, ep endpoint, tc *tls.Config, w wire) (openedPool, error) {
	if cfg.TLS == TLSPrefer && !speaksTLS(ctx, ep, tc) {
		tc = nil
	}
	if !cfg.ReadOnly {
		return openedPool{sql: openClickHouse(cfg, ep, tc, w, false), tls: tc}, nil
	}
	// A user the server keeps read-only may not change readonly, even to
	// 2: probe without OnConnect statements so user SQL never runs before
	// readonly=2 is set on a writable user.
	probeWire := w
	probeWire.statements = nil
	probe := openClickHouse(cfg, ep, tc, probeWire, false)
	level, err := clickhouseReadOnlyLevel(ctx, probe)
	if err != nil {
		probe.Close()
		return openedPool{}, err
	}
	if level != 0 && len(w.statements) == 0 {
		return openedPool{sql: probe, tls: tc}, nil
	}
	probe.Close()
	return openedPool{sql: openClickHouse(cfg, ep, tc, w, level == 0), tls: tc}, nil
}

// clickhouseReadOnlyLevel is the user's own readonly setting: 0 when it may
// write.
func clickhouseReadOnlyLevel(ctx context.Context, sqldb *sql.DB) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var level uint64
	err := sqldb.QueryRowContext(ctx, "SELECT toUInt64(getSetting('readonly'))").Scan(&level)
	return level, err
}

func (clickhouseEngine) tlsState(_ context.Context, _ *sql.DB, _ Config, tc *tls.Config) string {
	return tlsWord(tc != nil)
}

func (clickhouseEngine) pingStatement() string                     { return "-- ping" }
func (clickhouseEngine) beginStatements(driver.TxOptions) []string { return nil }
func (clickhouseEngine) endStatement(bool) string                  { return "" }
func (clickhouseEngine) pingsOnReset() bool                        { return false }
func (clickhouseEngine) execUnprepared() bool                      { return false }
func (clickhouseEngine) bytesAreBinary() bool                      { return false }
func (clickhouseEngine) cancelQuerySQL(int64) string               { return "" }
func (clickhouseEngine) connectionIDSQL() string                   { return "" }
func (clickhouseEngine) pingAfterError() bool                      { return false }
func (clickhouseEngine) takesServerParameters() bool               { return true }
func (clickhouseEngine) copyFromStdin() bool                       { return false }
func (clickhouseEngine) CreateFile(context.Context, string) error  { return noFileError(ClickHouse) }
func (clickhouseEngine) versionQuery() string                      { return "SELECT version()" }
func (clickhouseEngine) LexDialect() sqltext.Dialect               { return sqltext.ClickHouse }
func (clickhouseEngine) BeginStatement() string                    { return "BEGIN" }
func (clickhouseEngine) ReadOnlyBeginSQL() string                  { return "" }
func (clickhouseEngine) followsTransactionByVerbs() bool           { return false }

func (clickhouseEngine) identify(context.Context, *sql.DB) (Engine, string, error) {
	return ClickHouse, "", nil
}

func (clickhouseEngine) afterFailedStatement(v txByVerbs, _ error, _ bool, _ func() bool) txByVerbs {
	return v
}

func (clickhouseEngine) autocommitMayBeOff() bool                              { return false }
func (clickhouseEngine) ExecutableComments() bool                              { return false }
func (clickhouseEngine) commitsImplicitlyWords([]string, func() []string) bool { return false }

func (clickhouseEngine) setsAutocommitWords([]string, func() []string) (on, ok bool) {
	return false, false
}

func (clickhouseEngine) beginIsCompound([]string) bool     { return false }
func (clickhouseEngine) savepointBeginsTransaction() bool  { return false }
func (clickhouseEngine) OutsideTransaction(string) bool    { return false }
func (clickhouseEngine) TableTransactionsSQL() string      { return "" }
func (clickhouseEngine) TableKeepsTransactions([]any) bool { return true }
func (clickhouseEngine) RollbackWarningsSQL() string       { return "" }
func (clickhouseEngine) RollbackKeptChanges([][]any) bool  { return false }
func (clickhouseEngine) RowCountWord() string              { return "changed" }
func (clickhouseEngine) implicitTransactionsSQL() string   { return "" }
func (clickhouseEngine) transactionStateSQL() string       { return "" }
func (clickhouseEngine) driverCommitsStatements() bool     { return false }
func (clickhouseEngine) ownRowCountSQL() string            { return "" }

func (clickhouseEngine) driverTxState(context.Context, *sql.Conn, *int64) (TxState, bool) {
	return TxNone, false
}

func (clickhouseEngine) Explain(statement string, analyze bool) (ExplainRun, bool) {
	if analyze {
		return explainWithPrefix("", statement), false
	}
	return explainWithPrefix("EXPLAIN json = 1, description = 1, indexes = 1 ", statement), true
}

func (clickhouseEngine) parsePlan(_ []string, rows [][]any) (*Plan, bool) {
	return parseClickHousePlan(planText(rows))
}

// scanCheck is EXPLAIN ESTIMATE: its plan tells no rows, but the estimate
// tells those each MergeTree table's read reads, after its parts and
// marks are chosen.
func (clickhouseEngine) scanCheck(statement string) (ExplainRun, bool) {
	return explainWithPrefix("EXPLAIN ESTIMATE ", statement), true
}

// scansOf reads EXPLAIN ESTIMATE's rows, a table each.
func (clickhouseEngine) scansOf(names [][]string, rows [][][]any) []Scan {
	var out []Scan
	for i, cols := range names {
		database, table, read := slices.Index(cols, "database"), slices.Index(cols, "table"), slices.Index(cols, "rows")
		if database < 0 || table < 0 || read < 0 {
			continue
		}
		for _, r := range rows[i] {
			if len(r) == len(cols) {
				out = append(out, Scan{Schema: Display(r[database]), Table: Display(r[table]), Step: "ReadFromMergeTree", Rows: valueNumber(r[read])})
			}
		}
	}
	return out
}

func (clickhouseEngine) tableRowsSQL([]Scan) (string, []any) { return "", nil }

// indexParentsSQL is "": the plans advise no index on a part of a table.
func (clickhouseEngine) indexParentsSQL([][2]string) (string, []any) { return "", nil }

func (c clickhouseEngine) PreviewNewName(col string) string { return c.Quote(col + " → new") }

func (clickhouseEngine) advisePlanStep(n *PlanNode, add func(n *PlanNode, format string, args ...any) *Advice) {
	if !strings.HasPrefix(n.Op, "ReadFromMergeTree") {
		return
	}
	var indexes []map[string]any
	if json.Unmarshal([]byte(n.Prop("Indexes")), &indexes) != nil {
		return
	}
	for _, ix := range indexes {
		if str(ix, "Type") != "PrimaryKey" {
			continue
		}
		initial, selected := jsonNumber(ix["Initial Granules"]), jsonNumber(ix["Selected Granules"])
		if initial > 1 && selected == initial {
			add(n, "The primary key narrows nothing: all %s granules of %s are read. A WHERE on the sorting key's first columns would skip most.", count(initial), n.Target)
		}
	}
}

func (clickhouseEngine) UseSchemaSQL(schema string) string {
	return "USE " + clickhouseDialect{}.Quote(schema)
}

func (clickhouseEngine) EditorSchemaPreamble(string) string { return "" }
func (clickhouseEngine) NameFolding() NameFolding           { return NamesKeepCase }

func (clickhouseEngine) Search(ctx context.Context, d *DB, text string, definitions bool) ([]SearchHit, bool, error) {
	text = strings.ToLower(text)
	return searchWith(ctx, d, text, clickhouseSearch, []any{text, definitions, text})
}

func (clickhouseEngine) EnumValues(_ context.Context, _ *DB, typ string) ([]string, error) {
	if m := clickhouseEnum.FindStringSubmatch(clickhouseInnerType(strings.TrimSpace(typ))); m != nil {
		return quotedValues(m[2], true), nil
	}
	return nil, nil
}

func (clickhouseEngine) ParameterAsText() bool { return false }

func (clickhouseEngine) textLiteral(s string) string {
	return "'" + clickHouseEscaper.Replace(s) + "'"
}

func (clickhouseEngine) bytesLiteral(b []byte) string {
	return "unhex('" + hex.EncodeToString(b) + "')"
}

func (clickhouseEngine) BooleansAreNumbers() bool                  { return false }
func (clickhouseEngine) offsetTimesAsUTC() bool                    { return true }
func (clickhouseEngine) keyParameter(placeholder, _ string) string { return placeholder }

func (clickhouseEngine) castParameter(placeholder, _ string) string { return placeholder }

func (clickhouseEngine) insertDefaultRowSQL(table string) string {
	return "INSERT INTO " + table + " DEFAULT VALUES"
}

func (clickhouseEngine) maxParameters() int               { return 65535 }
func (clickhouseEngine) ProfilesInOneQuery() bool         { return false }
func (clickhouseEngine) CountSQL(column, _ string) string { return "count(" + column + ")" }
func (clickhouseEngine) NullSQL() string                  { return "NULL" }

func (clickhouseEngine) Comparable(columnType string) bool {
	t := strings.ToLower(columnType)
	return !slices.ContainsFunc([]string{"map(", "object(", "json", "variant(", "dynamic", "nested("}, func(p string) bool { return strings.HasPrefix(t, p) })
}

func (clickhouseEngine) StableOrderByKey() bool           { return false }
func (clickhouseEngine) UpdateSetsDefault() bool          { return true }
func (clickhouseEngine) InterruptAbortsTransaction() bool { return false }
func (clickhouseEngine) FileReadingFunctions() []string   { return clickhouseFileReaders }
func (clickhouseEngine) FileNamesInStrings() bool         { return false }

func (clickhouseEngine) LikeFilterSQL(column, pattern string, not bool) string {
	return "toString(" + column + ")" + likeOperator(true, not) + pattern
}

func (c clickhouseEngine) JSONPathSQL(column string, path []any, leaf bool) string {
	fn := "JSONExtractRaw"
	if leaf {
		fn = "JSONExtractString"
	}
	parts := []string{column}
	for _, p := range path {
		switch x := p.(type) {
		case int:
			parts = append(parts, strconv.Itoa(x+1)) // ClickHouse counts from 1
		case string:
			parts = append(parts, c.textLiteral(x))
		}
	}
	return fn + "(" + strings.Join(parts, ", ") + ")"
}

func (clickhouseEngine) UpsertSQL(u Upsert) string {
	return "-- ClickHouse has no upsert: a ReplacingMergeTree keeps the last row of a key.\n" + u.InsertSQL()
}

func (clickhouseEngine) rowLimit(n int) (string, string)      { return limitAtEnd(n) }
func (clickhouseEngine) ShownColumnSQL(string, string) string { return "" }

func (clickhouseEngine) CommonTypes() []string {
	return []string{"Int32", "Int64", "UInt32", "UInt64", "Float64", "Decimal(12,2)", "Bool", "String", "LowCardinality(String)",
		"Date", "Date32", "DateTime", "DateTime64(3)", "UUID"}
}

func (clickhouseEngine) FirstColumn() ColumnDesign {
	return ColumnDesign{Name: "id", PrimaryKey: true, Type: "UInt64"}
}

func (clickhouseEngine) columnTypeFor(duckType string) string {
	return columnTypesFor(duckType).clickhouse
}

func (clickhouseEngine) CanonicalType(typ string) string {
	return clickhouseCanonical(strings.TrimSpace(typ))
}

func (clickhouseEngine) modifyColumnSQL(d Dialect, _ TableDesign, was, now ColumnDesign) ([]string, error) {
	if err := columnChangeError(was, now); err != nil {
		return nil, err
	}
	name := d.Quote(now.Name)
	var out []string
	defaulted := now.Default == was.Default
	if now.Type != was.Type || now.Nullable != was.Nullable {
		typ := now.Type
		if now.Nullable {
			typ = "Nullable(" + typ + ")"
		}
		modify := "MODIFY COLUMN " + name + " " + typ
		if !defaulted && now.Default != "" {
			// The rows' NULLs take the default, when the column stops
			// holding them.
			modify, defaulted = modify+" DEFAULT "+now.Default, true
		}
		out = append(out, modify)
	}
	if !defaulted {
		if now.Default == "" {
			out = append(out, "MODIFY COLUMN "+name+" REMOVE DEFAULT")
		} else {
			out = append(out, "MODIFY COLUMN "+name+" DEFAULT "+now.Default)
		}
	}
	if now.Comment != was.Comment {
		out = append(out, "COMMENT COLUMN "+name+" "+Literal(d.Engine(), now.Comment))
	}
	return out, nil
}

func (clickhouseEngine) RenameObjectSQL(obj Object, name string) (string, error) {
	return renameTableSQL(clickhouseDialect{}, obj, name), nil
}

func (clickhouseEngine) RenameColumnSQL(d Dialect, schema, table, column, name string) string {
	return renameColumnSQL(d, schema, table, column, name)
}

func (clickhouseEngine) addColumnSQL(d Dialect, schema, table, definition string) string {
	return addColumnSQL(d, schema, table, definition)
}

func (clickhouseEngine) dropColumnSQL(d Dialect, schema, table string, c ColumnDesign) []string {
	return dropColumnSQL(d, schema, table, c)
}

func (clickhouseEngine) columnCommentSQL(d Dialect, schema, table, column, _, comment string) string {
	return columnCommentSQL(d, schema, table, column, comment)
}

func (clickhouseEngine) ScriptPreamble(bool) string { return "" }

func (clickhouseEngine) TypeKindOf(typ string) (TypeKind, string, string) {
	return clickhouseKind(strings.TrimSpace(typ))
}

func (clickhouseEngine) TypeOfKind(kind TypeKind, size, scale string) string {
	return typesOfKind(kind, size, scale).clickhouse
}

func (clickhouseEngine) nullableWrapper() bool { return true }

func (clickhouseEngine) createTableSuffix(d Dialect, t TableDesign, primaryKey []string) string {
	order := "tuple()"
	if len(primaryKey) > 0 {
		order = "(" + QuoteNames(d, primaryKey) + ")"
	}
	suffix := " ENGINE = MergeTree ORDER BY " + order
	if t.Comment != "" {
		suffix += " COMMENT " + Literal(d.Engine(), t.Comment)
	}
	return suffix
}

func (clickhouseEngine) inlineIntegerKey() bool { return false }
func (clickhouseEngine) primaryKeyClause() bool { return false }
func (clickhouseEngine) RebuildsToAlter() bool  { return false }

func (clickhouseEngine) dropConstraintSQL(d Dialect, kind ConstraintKind, schema, table, name string) string {
	return dropConstraintSQL(d, kind, schema, table, name)
}

func (clickhouseEngine) uniqueAsConstraint() bool       { return false }
func (clickhouseEngine) replacesPrimaryKeyAtOnce() bool { return false }

func (clickhouseEngine) tableCommentSQL(d Dialect, schema, table, comment string) string {
	return "ALTER TABLE " + QualifiedName(d, schema, table) + " MODIFY COMMENT " + Literal(d.Engine(), comment)
}

func (clickhouseEngine) columnCommentInline() bool           { return true }
func (clickhouseEngine) HasComments() bool                   { return true }
func (clickhouseEngine) keepsColumnExtra() bool              { return false }
func (clickhouseEngine) notNullLast() bool                   { return false }
func (clickhouseEngine) autoIncrementSQL() string            { return "" }
func (clickhouseEngine) HasAutoNumbering() bool              { return false }
func (clickhouseEngine) HasForeignKeys() bool                { return false }
func (clickhouseEngine) HasForeignKeyActions() bool          { return true }
func (clickhouseEngine) ForeignKeyNamesUniqueInSchema() bool { return false }
func (clickhouseEngine) HasSecondaryIndexes() bool           { return false }
func (clickhouseEngine) KeepsKeyNames() bool                 { return true }
func (clickhouseEngine) NamesConstraintsItself() bool        { return false }
func (clickhouseEngine) namesTablesWithinSchema() bool       { return false }
func (clickhouseEngine) IgnoresVarcharLength() bool          { return false }

func (clickhouseEngine) KeysOfMadeTable() string {
	return "ClickHouse cannot change a table's key, indexes or constraints here: its sorting key is fixed when the table is made"
}

func (clickhouseEngine) FixedKeysNote() string {
	return "A ClickHouse table's sorting key is fixed when it is made."
}

func (clickhouseEngine) readDesignExtras(context.Context, *DB, *TableDesign) error { return nil }

func (clickhouseEngine) NormalizeModelTable(t *TableDesign) {
	// Its sorting key is the primary key's columns, written from them.
	t.Indexes = slices.DeleteFunc(t.Indexes, func(ix IndexDesign) bool { return ix.Name == "ORDER BY" })
	t.PrimaryKeyName = ""
}

func (clickhouseEngine) TruncateToEmpty() bool { return true }
func (clickhouseEngine) ManagesAccounts() bool { return true }

func (clickhouseEngine) ListAccounts(ctx context.Context, q Querier) ([]Account, error) {
	members := map[string][]string{}
	err := scanRows(ctx, q, `SELECT coalesce(user_name, role_name), granted_role_name FROM system.role_grants`, nil, func(scan func(...any) error) error {
		var who, role string
		if err := scan(&who, &role); err != nil {
			return err
		}
		members[who] = append(members[who], role)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return scanAll(ctx, q, `SELECT name, 0, toString(auth_type) FROM system.users UNION ALL SELECT name, 1, '' FROM system.roles ORDER BY 1`, nil,
		func(scan func(...any) error) (Account, error) {
			var a Account
			var role uint8
			var auth string
			if err := scan(&a.Name, &role, &auth); err != nil {
				return a, err
			}
			a.Role = role == 1
			if auth != "" {
				a.Attributes = append(a.Attributes, "logs in with "+strings.Trim(auth, "[]'"))
			}
			a.MemberOf = members[a.Name]
			return a, nil
		})
}

func (clickhouseEngine) AccountPrivileges(ctx context.Context, q Querier, a Account) ([]Privilege, error) {
	return showGrants(ctx, q, clickhouseDialect{}.Quote(a.Name))
}

func (clickhouseEngine) accountName(a Account) string { return clickhouseDialect{}.Quote(a.Name) }

func (clickhouseEngine) CreateAccountSQL(n NewAccount) (string, error) {
	name := clickhouseDialect{}.Quote(n.Name)
	switch {
	case n.Role:
		return createRoleSQL(name), nil
	case n.Password == "":
		return "CREATE USER " + name + " IDENTIFIED WITH no_password", nil
	}
	return "CREATE USER " + name + " IDENTIFIED WITH sha256_password BY " + Literal(ClickHouse, n.Password), nil
}

func (clickhouseEngine) PasswordSQL(a Account, password string) (string, error) {
	return "ALTER USER " + clickhouseDialect{}.Quote(a.Name) + " IDENTIFIED WITH sha256_password BY " + Literal(ClickHouse, password), nil
}

func (clickhouseEngine) DropAccountSQL(a Account) []string {
	return dropUserSQL(clickhouseDialect{}.Quote(a.Name), a)
}

func (clickhouseEngine) GrantSQL(privileges []string, schema, table string, a Account) ([]string, error) {
	return grantOnDatabaseSQL(clickhouseDialect{}, privileges, schema, table, clickhouseDialect{}.Quote(a.Name))
}

func (clickhouseEngine) GrantRoleSQL(d Dialect, role, a Account) string {
	return grantRoleSQL(d, role, a)
}

func (clickhouseEngine) Privileges() []string { return []string{"SELECT", "INSERT", "ALTER", "ALL"} }

func (clickhouseEngine) AccountForm() AccountFormFields {
	return AccountFormFields{GrantTargetLabel: "Database"}
}

func (clickhouseEngine) BackupFormats() []BackupFormat { return nil }

func (clickhouseEngine) PlanBackup(_ context.Context, d *DB, o BackupOptions) (ToolRun, error) {
	if err := backupOptionsError(d.Config.Engine, o); err != nil {
		return ToolRun{}, err
	}
	return ToolRun{}, fmt.Errorf("%s backs up on its server: use BACKUP there", d.Config.Engine.Label())
}

func (clickhouseEngine) PlanRestore(_ context.Context, d *DB, _, _ string, _ bool) (ToolRun, error) {
	return ToolRun{}, restoreWithRunSQLFileError(d.Config.Engine)
}

func (clickhouseEngine) BackupNote(restore bool) string {
	return backupNoteFor(restore, sqlFileRestoreNote, mysqldumpBackupNote)
}

func (clickhouseEngine) BackupChoices() BackupChoices    { return BackupChoices{} }
func (clickhouseEngine) BackupScope() BackupScope        { return BackupScopeNone }
func (clickhouseEngine) backupToolChecksCAOnly(*DB) bool { return false }

func (clickhouseEngine) MaintenanceCommands(quotedTable string) []MaintenanceCommand {
	return []MaintenanceCommand{
		{"Optimize", "OPTIMIZE TABLE " + quotedTable},
		{"Optimize Final (merges every part)", "OPTIMIZE TABLE " + quotedTable + " FINAL"},
	}
}

func (clickhouseEngine) readsAllResults() bool                  { return false }
func (clickhouseEngine) sessionDatabaseSQL() string             { return "" }
func (clickhouseEngine) ConnectionFields() ConnectionFields     { return ConnectionFields{} }
func (clickhouseEngine) sessionStartSQL() []string              { return nil }
func (clickhouseEngine) messagesSQL() string                    { return "" }
func (clickhouseEngine) transactionStateAndMessagesSQL() string { return "" }
func (clickhouseEngine) TakesEffectAtOnce(string) bool          { return false }
func (clickhouseEngine) booleanLiteral(b bool) string           { return booleanWord(b) }

// nonFiniteLiteral: ClickHouse reads nan, inf and -inf as numbers.
func (clickhouseEngine) nonFiniteLiteral(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case f > 0:
		return "inf"
	}
	return "-inf"
}

// openClickHouse opens a pool; sendsReadOnly has each query refuse writes.
func openClickHouse(cfg Config, ep endpoint, tc *tls.Config, w wire, sendsReadOnly bool) *sql.DB {
	opt := &clickhouse.Options{
		Addr: []string{net.JoinHostPort(ep.host, strconv.Itoa(ep.port))},
		Auth: clickhouse.Auth{
			Database: cfg.Database,
			Username: cfg.User,
			Password: cfg.Password,
		},
		DialTimeout: 15 * time.Second,
		ClientInfo: clickhouse.ClientInfo{Products: []struct{ Name, Version string }{
			{Name: "dgopher", Version: "0.1"},
		}},
	}
	opt.TLS = tc
	if cfg.UsesHTTP() {
		opt.Protocol = clickhouse.HTTP
		opt.TransportFunc = clickhouseTransport(opt.Addr[0])
	}
	if sendsReadOnly {
		// 2: reads, and changes of settings, as in a query's SETTINGS clause.
		opt.Settings = clickhouse.Settings{"readonly": 2}
	}
	// The driver sends a context's deadline as max_execution_time, a
	// setting a user in readonly mode may not change: every query would fail.
	w.hidesDeadlines = true
	sqldb := sql.OpenDB(w.connector(clickhouse.Connector(opt)))
	// The driver's default, which its OpenDB gives the pool too.
	sqldb.SetConnMaxLifetime(time.Hour)
	return sqldb
}

// clickhouseTransport makes ClickHouse's HTTP transport go only to addr,
// directly. Its requests carry the password in X-ClickHouse-Key, which Go
// copies to wherever a redirect points; and the proxy of HTTP_PROXY or
// HTTPS_PROXY, which Go would use, is not the connection's.
func clickhouseTransport(addr string) func(*http.Transport) (http.RoundTripper, error) {
	return func(t *http.Transport) (http.RoundTripper, error) {
		t.Proxy = nil
		return onlyHost{addr: addr, next: t}, nil
	}
}

// onlyHost refuses requests to any address but addr.
type onlyHost struct {
	addr string
	next http.RoundTripper
}

func (o onlyHost) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != o.addr {
		if r.Body != nil {
			r.Body.Close()
		}
		return nil, fmt.Errorf("the ClickHouse server sent the request on to %s: refused, it would carry the password", r.URL.Host)
	}
	return o.next.RoundTrip(r)
}
