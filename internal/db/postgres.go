package db

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/connectwait"
	"dgopher/internal/secretcmd"
	"dgopher/internal/sqltext"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/otan/gopgkrb5"
)

// execExtended runs a statement without arguments through the extended
// protocol, whose one Parse message the server refuses for text holding
// more than one statement. pgx sends such a statement through the simple
// protocol, which would run every statement of the text. Errors map to
// driver.ErrBadConn as stdlib.Conn.ExecContext maps them.
func execExtended(ctx context.Context, conn *sql.Conn, query string) (int64, error) {
	var tag pgconn.CommandTag
	err := conn.Raw(func(dc any) error {
		c, ok := driverConn(dc).(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("unexpected PostgreSQL driver connection %T", dc)
		}
		pc := c.Conn().PgConn()
		if pc.IsClosed() {
			return driver.ErrBadConn
		}
		var err error
		start := time.Now()
		tag, err = pc.ExecParams(ctx, query, nil, nil, nil, nil).Close()
		recordOn(dc, query, start, err)
		if err != nil && pgconn.SafeToRetry(err) {
			return driver.ErrBadConn
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// CopyFrom runs a PostgreSQL COPY … FROM STDIN, sending data, the rows
// as the COPY's format writes them, as a dump's lines do; it reports how
// many rows it wrote.
func (s *Session) CopyFrom(ctx context.Context, query string, data io.Reader) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(ctx); err != nil {
		return 0, err
	}
	if r, ok := s.db.rules(); !ok || !r.copyFromStdin() || s.conn == nil {
		return 0, errors.New("COPY FROM STDIN is PostgreSQL's")
	}
	wasTx := s.txState()
	var tag pgconn.CommandTag
	err := s.conn.Raw(func(dc any) error {
		c, ok := driverConn(dc).(*stdlib.Conn)
		if !ok {
			return fmt.Errorf("unexpected PostgreSQL driver connection %T", dc)
		}
		var err error
		start := time.Now()
		tag, err = c.Conn().PgConn().CopyFrom(ctx, data, query)
		recordOn(dc, query, start, err)
		return err
	})
	if err != nil {
		return 0, s.afterError(err, wasTx)
	}
	return tag.RowsAffected(), nil
}

type postgresEngine struct{ postgresDialect }

var _ SQLRules = postgresEngine{}

func (postgresEngine) Label() string                   { return "PostgreSQL" }
func (postgresEngine) Base() Engine                    { return Postgres }
func (postgresEngine) ColorHex() string                { return "#336791" }
func (postgresEngine) Mark() string                    { return "PG" }
func (postgresEngine) DefaultPort() int                { return 5432 }
func (postgresEngine) DefaultUser() string             { return "postgres" }
func (postgresEngine) Kind() EngineKind                { return KindSQL }
func (postgresEngine) Transactions() bool              { return true }
func (postgresEngine) Savepoints() bool                { return true }
func (postgresEngine) TransactionalDDL() bool          { return true }
func (postgresEngine) DatabaseField() (string, string) { return "Database", "postgres" }
func (postgresEngine) urlSchemes() []string            { return []string{"postgres", "postgresql"} }

// containerImage: the official image, the images built on it, and
// Bitnami's, which reads its own keys besides
// (https://hub.docker.com/_/postgres,
// https://github.com/bitnami/containers/tree/main/bitnami/postgresql).
func (postgresEngine) containerImage() containerImage {
	return containerImage{
		repos:    []string{"postgres", "postgis/postgis", "pgvector/pgvector", "bitnami/postgresql"},
		logins:   []containerLogin{{user: "POSTGRES_USER", password: "POSTGRES_PASSWORD"}, {user: "POSTGRESQL_USERNAME", password: "POSTGRESQL_PASSWORD"}},
		database: []string{"POSTGRES_DB", "POSTGRESQL_DATABASE"},
	}
}

func (postgresEngine) urlTLSParameters() map[string]map[string]TLSMode {
	return postgresURLTLS
}

func (postgresEngine) CloudIdentities() []Identity      { return tokenIdentities }
func (postgresEngine) ClearTextPassword() bool          { return false }
func (postgresEngine) OffersCancelChoice() bool         { return true }
func (postgresEngine) WarpgatePort() int                { return WarpgatePostgresPort }
func (postgresEngine) ServerEnforcesReadOnly() bool     { return true }
func (postgresEngine) ServerReadOnlySince() string      { return "" }
func (postgresEngine) DatabasesNeedOwnConnection() bool { return true }
func (postgresEngine) DefaultSchemaName() string        { return "public" }
func (postgresEngine) FileExtensions() []string         { return nil }

func (postgresEngine) dialect() Dialect { return postgresDialect{} }

func (postgresEngine) open(ctx context.Context, cfg Config, ep endpoint, tc *tls.Config, w wire) (openedPool, error) {
	sqldb, connector, err := openPostgres(cfg, ep, tc, w, ConnectPrompts(ctx))
	p := openedPool{sql: sqldb, tls: tc, bindMessages: bindPostgresMessages}
	if cfg.CancelWith == CancelByStatement {
		// The pool's sessions then cancel with pg_cancel_backend, sent from
		// a connection of its own (watchCancel).
		p.connector = connector
	}
	return p, err
}

func (postgresEngine) tlsState(ctx context.Context, sqldb *sql.DB, _ Config, _ *tls.Config) string {
	return negotiatedPostgresTLS(ctx, sqldb)
}

func (postgresEngine) pingStatement() string { return "-- ping" }

func (postgresEngine) beginStatements(opts driver.TxOptions) []string {
	text := "begin"
	switch sql.IsolationLevel(opts.Isolation) {
	case sql.LevelReadUncommitted:
		text += " isolation level read uncommitted"
	case sql.LevelReadCommitted:
		text += " isolation level read committed"
	case sql.LevelRepeatableRead, sql.LevelSnapshot:
		text += " isolation level repeatable read"
	case sql.LevelSerializable:
		text += " isolation level serializable"
	}
	if opts.ReadOnly {
		text += " read only"
	}
	return []string{text}
}

func (postgresEngine) endStatement(commit bool) string { return lowerEndStatement(commit) }
func (postgresEngine) pingsOnReset() bool              { return true }
func (postgresEngine) execUnprepared() bool            { return true }
func (postgresEngine) bytesAreBinary() bool            { return false }

// cancelQuerySQL and connectionIDSQL are used when the connection
// cancels by statement (CancelByStatement); otherwise the pool has no
// cancel connector, and pgx sends a CancelRequest.
func (postgresEngine) cancelQuerySQL(pid int64) string {
	return fmt.Sprintf("SELECT pg_cancel_backend(%d)", pid)
}
func (postgresEngine) connectionIDSQL() string                  { return "SELECT pg_backend_pid()" }
func (postgresEngine) pingAfterError() bool                     { return false }
func (postgresEngine) takesServerParameters() bool              { return false }
func (postgresEngine) copyFromStdin() bool                      { return true }
func (postgresEngine) CreateFile(context.Context, string) error { return noFileError(Postgres) }
func (postgresEngine) versionQuery() string                     { return "SHOW server_version" }
func (postgresEngine) LexDialect() sqltext.Dialect              { return sqltext.Postgres }
func (postgresEngine) BeginStatement() string                   { return "BEGIN" }
func (postgresEngine) ReadOnlyBeginSQL() string                 { return "START TRANSACTION READ ONLY" }
func (postgresEngine) followsTransactionByVerbs() bool          { return false }

func (postgresEngine) identify(ctx context.Context, q *sql.DB) (Engine, string, error) {
	return identifyPostgresFamily(ctx, q)
}

func (postgresEngine) afterFailedStatement(v txByVerbs, _ error, _ bool, _ func() bool) txByVerbs {
	return v
}

func (postgresEngine) autocommitMayBeOff() bool                              { return false }
func (postgresEngine) ExecutableComments() bool                              { return false }
func (postgresEngine) commitsImplicitlyWords([]string, func() []string) bool { return false }

func (postgresEngine) setsAutocommitWords([]string, func() []string) (on, ok bool) {
	return false, false
}

func (postgresEngine) beginIsCompound([]string) bool    { return false }
func (postgresEngine) savepointBeginsTransaction() bool { return false }

// PostgreSQL's VACUUM, CREATE and DROP of a DATABASE or a TABLESPACE,
// ALTER SYSTEM and the CONCURRENTLY forms of index commands.
func (postgresEngine) OutsideTransaction(sql string) bool {
	words := nameWords(sql, sqltext.Postgres)
	if len(words) == 0 {
		return false
	}
	switch words[0] {
	case "VACUUM":
		return true
	case "ALTER":
		return len(words) > 1 && words[1] == "SYSTEM"
	case "REINDEX":
		return slices.Contains(words, "CONCURRENTLY")
	case "CREATE", "DROP":
		if len(words) > 1 && (words[1] == "DATABASE" || words[1] == "TABLESPACE") {
			return true
		}
		// CREATE [UNIQUE] INDEX CONCURRENTLY, DROP INDEX CONCURRENTLY:
		// the word only there, never a table of that name.
		i := slices.Index(words[:min(3, len(words))], "INDEX")
		return i > 0 && i+1 < len(words) && words[i+1] == "CONCURRENTLY"
	}
	return false
}

func (postgresEngine) TableTransactionsSQL() string      { return "" }
func (postgresEngine) TableKeepsTransactions([]any) bool { return true }
func (postgresEngine) RollbackWarningsSQL() string       { return "" }
func (postgresEngine) RollbackKeptChanges([][]any) bool  { return false }
func (postgresEngine) RowCountWord() string              { return "changed" }
func (postgresEngine) implicitTransactionsSQL() string   { return "" }
func (postgresEngine) transactionStateSQL() string       { return "" }
func (postgresEngine) driverCommitsStatements() bool     { return false }
func (postgresEngine) ownRowCountSQL() string            { return "" }

func (postgresEngine) driverTxState(_ context.Context, conn *sql.Conn, _ *int64) (TxState, bool) {
	return rawTxState(conn, postgresTxState)
}

func (postgresEngine) UseSchemaSQL(schema string) string {
	return "SET search_path TO " + postgresDialect{}.Quote(schema)
}

func (postgresEngine) EditorSchemaPreamble(schema string) string {
	return "SET search_path TO " + postgresDialect{}.Quote(schema) + ";\n\n"
}

func (postgresEngine) NameFolding() NameFolding { return NamesFoldToLower }

func (postgresEngine) Search(ctx context.Context, d *DB, text string, definitions bool) ([]SearchHit, bool, error) {
	text = strings.ToLower(text)
	return searchWith(ctx, d, text, postgresSearch, []any{text, definitions})
}

func (postgresEngine) EnumValues(ctx context.Context, d *DB, typ string) ([]string, error) {
	return queryStrings(ctx, d.Catalog(), `SELECT enumlabel FROM pg_enum WHERE enumtypid = to_regtype($1) ORDER BY enumsortorder`, strings.TrimSpace(typ))
}

func (postgresEngine) ParameterAsText() bool { return true }

func (postgresEngine) textLiteral(s string) string {
	return textLiteral(s, "chr(0)", escapeStringLiteral)
}

func (postgresEngine) bytesLiteral(b []byte) string {
	return `E'\\x` + hex.EncodeToString(b) + `'::bytea`
}

func (postgresEngine) BooleansAreNumbers() bool { return false }
func (postgresEngine) offsetTimesAsUTC() bool   { return false }

func (postgresEngine) keyParameter(placeholder, _ string) string { return placeholder }

func (postgresEngine) castParameter(placeholder, columnType string) string {
	return placeholder + "::text::" + columnType
}

func (postgresEngine) insertDefaultRowSQL(table string) string {
	return "INSERT INTO " + table + " DEFAULT VALUES"
}

func (postgresEngine) maxParameters() int               { return 65535 }
func (postgresEngine) ProfilesInOneQuery() bool         { return false }
func (postgresEngine) CountSQL(column, _ string) string { return "count(" + column + ")" }
func (postgresEngine) NullSQL() string                  { return "NULL" }

func (postgresEngine) Comparable(columnType string) bool {
	return !slices.Contains([]string{"json", "xml", "point", "line", "lseg", "box", "path", "polygon", "circle"}, strings.ToLower(columnType))
}

func (postgresEngine) StableOrderByKey() bool           { return true }
func (postgresEngine) UpdateSetsDefault() bool          { return true }
func (postgresEngine) InterruptAbortsTransaction() bool { return false }
func (postgresEngine) FileReadingFunctions() []string   { return postgresFileReaders }
func (postgresEngine) FileNamesInStrings() bool         { return false }

func (postgresEngine) LikeFilterSQL(column, pattern string, not bool) string {
	return "CAST(" + column + " AS TEXT)" + likeOperator(true, not) + pattern
}

func (e postgresEngine) JSONPathSQL(column string, path []any, leaf bool) string {
	var b strings.Builder
	b.WriteString(column)
	for i, p := range path {
		op := "->"
		if leaf && i == len(path)-1 {
			op = "->>"
		}
		b.WriteString(op)
		switch x := p.(type) {
		case int:
			b.WriteString(strconv.Itoa(x))
		case string:
			b.WriteString(e.textLiteral(x))
		}
	}
	return b.String()
}

func (postgresEngine) UpsertSQL(u Upsert) string { return upsertOnConflictSQL(u) }

func (postgresEngine) rowLimit(n int) (string, string)      { return limitAtEnd(n) }
func (postgresEngine) ShownColumnSQL(string, string) string { return "" }

func (postgresEngine) readsAllResults() bool                  { return false }
func (postgresEngine) sessionDatabaseSQL() string             { return "" }
func (postgresEngine) ConnectionFields() ConnectionFields     { return ConnectionFields{} }
func (postgresEngine) sessionStartSQL() []string              { return nil }
func (postgresEngine) messagesSQL() string                    { return "" }
func (postgresEngine) transactionStateAndMessagesSQL() string { return "" }
func (postgresEngine) TakesEffectAtOnce(string) bool          { return false }
func (postgresEngine) booleanLiteral(b bool) string           { return booleanWord(b) }
func (postgresEngine) nonFiniteLiteral(f float64) string {
	return standardLiteral(nonFiniteWord(f)) + "::float8"
}

// negotiatedPostgresTLS reads whether a connection of a PostgreSQL pool
// uses TLS, from pgx's connection.
func negotiatedPostgresTLS(ctx context.Context, sqldb *sql.DB) string {
	conn, err := sqldb.Conn(ctx)
	if err != nil {
		return ""
	}
	defer conn.Close()
	state := ""
	conn.Raw(func(dc any) error {
		if c, ok := driverConn(dc).(*stdlib.Conn); ok {
			_, on := c.Conn().PgConn().Conn().(*tls.Conn)
			state = tlsWord(on)
		}
		return nil
	})
	return state
}

func init() {
	// A server asking for Kerberos gets the ticket of the user's kinit:
	// the credentials cache of KRB5CCNAME, as /etc/krb5.conf or
	// KRB5_CONFIG configure; on Windows, the user's own credentials.
	pgconn.RegisterGSSProvider(func() (pgconn.GSS, error) {
		gss, err := gopgkrb5.NewGSS()
		if err != nil {
			return nil, fmt.Errorf("Kerberos: %w", err)
		}
		return gss, nil
	})
}

// openPostgres opens a pool; kept shows what the server says as a new
// connection of the pool opens, as a gateway's approval link, once the
// connect that gave it is over.
func openPostgres(cfg Config, ep endpoint, tc *tls.Config, w wire, kept AskFunc) (*sql.DB, driver.Connector, error) {
	pc, err := postgresConfig(cfg, ep, tc)
	if err != nil {
		return nil, nil, err
	}
	opts := []stdlib.OptionOpenDB{stdlib.OptionShouldPing(postgresShouldPing), stdlib.OptionAfterConnect(func(_ context.Context, c *pgx.Conn) error {
		c.PgConn().CustomData()[connectedData] = true
		return nil
	}), stdlib.OptionBeforeConnect(func(ctx context.Context, cc *pgx.ConnConfig) error {
		cc.OnNotice = func(c *pgconn.PgConn, n *pgconn.Notice) { postgresNotice(ctx, kept, c, n) }
		if cfg.Identity == "" {
			return nil
		}
		token, err := identityToken(ctx, cfg)
		cc.Password = token
		return err
	})}
	// A cloud identity's token comes first, from its command, in the same
	// limit.
	limit := 15 * time.Second
	if cfg.Identity != "" {
		limit += secretcmd.Timeout
	}
	inner := limitedConnect{stdlib.GetConnector(*pc, opts...), limit}
	auxWire := w
	auxWire.statements = nil
	return sql.OpenDB(w.connector(inner)), auxWire.connector(inner), nil
}

// postgresConfig is the pgx configuration of a connection, made of the
// connection's settings alone. pgx, as libpq, also reads the PG*
// environment variables, ~/.pgpass, the service file and the files under
// ~/.postgresql: every setting they could give is set here, so that none
// of them changes where the connection goes, as whom, or how it uses TLS.
func postgresConfig(cfg Config, ep endpoint, tc *tls.Config) (*pgx.ConnConfig, error) {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(cfg.User, cfg.Password),
		Host:   net.JoinHostPort(ep.host, strconv.Itoa(ep.port)),
		Path:   "/" + cfg.Database,
	}
	q := url.Values{}
	// None here, not PGCONNECT_TIMEOUT's either: limitedConnect gives the
	// connect its 15 s, which a gateway's approval can lift.
	q.Set("connect_timeout", "0")
	switch cfg.TLS {
	case "", TLSDisable:
		q.Set("sslmode", "disable")
	case TLSPrefer:
		q.Set("sslmode", "prefer")
	default:
		q.Set("sslmode", "require")
	}
	// Empty, they hide what the environment and the home directory hold:
	// PGSSLROOTCERT=system alone would turn prefer into verify-full.
	for _, k := range []string{"sslrootcert", "sslcert", "sslkey", "sslpassword", "passfile", "require_auth",
		"min_protocol_version", "max_protocol_version"} {
		q.Set(k, "")
	}
	q.Set("sslnegotiation", "postgres")
	q.Set("sslsni", "1")
	q.Set("target_session_attrs", "any")
	q.Set("channel_binding", "prefer")
	u.RawQuery = q.Encode()
	pc, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, redact(err, cfg)
	}
	// The URL leaves out what is empty, which pgx then fills from the
	// environment, the operating system's user, or ~/.pgpass.
	pc.Database, pc.Password = cfg.Database, cfg.Password
	pc.User = cfg.User
	if pc.User == "" {
		pc.User = osUserName()
	}
	pc.KerberosSrvName, pc.KerberosSpn = "", ""
	// Only the app's parameters: PGOPTIONS, PGTZ, PGAPPNAME and a service
	// file's would land here too. Set here rather than in the URL, whose
	// query writes a space as +.
	pc.RuntimeParams = map[string]string{"application_name": appName}
	if cfg.TLS == TLSPrefer || cfg.TLS == TLSRequire {
		// A server that declines TLS, or whoever sits in the middle with a
		// certificate of its own, which neither mode checks, would
		// otherwise be sent the password as it is.
		pc.RequireAuth = "!password"
	}
	// A cancelled query asks the server to stop it, and keeps the
	// connection, its session settings and its transaction; pgx would
	// otherwise close the connection. Cancelling by statement, the
	// driver's context ends only once pg_cancel_backend failed or did not
	// stop the statement in time: pgx then closes the connection at once,
	// as the CancelRequest would be lost too.
	if cfg.CancelWith != CancelByStatement {
		pc.BuildContextWatcherHandler = func(c *pgconn.PgConn) ctxwatch.Handler {
			return &pgconn.CancelRequestContextWatcherHandler{Conn: c, DeadlineDelay: 10 * time.Second}
		}
	}
	if tc != nil {
		// Our own TLS settings: verification against the real host name
		// even through a tunnel, and the CA the user chose.
		pc.TLSConfig = tc
		for _, fb := range pc.Fallbacks {
			if fb.TLSConfig != nil {
				fb.TLSConfig = tc
			}
		}
	}
	if cfg.ReadOnly {
		// The server refuses writes in every transaction of the session.
		pc.RuntimeParams["default_transaction_read_only"] = "on"
	}
	return pc, nil
}

// messagesData is where a session's messageLog sits in its connection's
// CustomData, and connectedData marks a connection that opened.
const (
	messagesData  = "dgopher.messages"
	connectedData = "dgopher.connected"
)

// bindPostgresMessages has the notices of a session's connection kept for
// the session (Session.TakeMessages), as RAISE NOTICE's.
func bindPostgresMessages(conn *sql.Conn, log *messageLog) {
	conn.Raw(func(dc any) error {
		if c, ok := driverConn(dc).(*stdlib.Conn); ok {
			c.Conn().PgConn().CustomData()[messagesData] = log
		}
		return nil
	})
}

// postgresNotice gives a notice to the session its connection is bound to
// (bindPostgresMessages); else, as while the connection opens, to what
// shows the connect, ctx's prompts or kept: a gateway such as Warpgate
// sends its approval link so, and waits.
func postgresNotice(ctx context.Context, kept AskFunc, c *pgconn.PgConn, n *pgconn.Notice) {
	text := noticeText(n)
	if log, ok := c.CustomData()[messagesData].(*messageLog); ok {
		log.add(text)
		return
	}
	if c.CustomData()[connectedData] == true {
		// Of a query the app ran for itself, as a view's rows: no editor
		// shows its messages.
		return
	}
	ask := ConnectPrompts(ctx)
	if ask == nil {
		ask = kept
	}
	if ask == nil {
		return
	}
	if ctx.Err() != nil {
		ctx = context.Background()
	}
	connectPrompt(ctx, ask, ConnectPrompt{Stage: StageServer, Instruction: text})
}

// noticeText writes a notice as psql does: its severity and message, then
// its detail and hint.
func noticeText(n *pgconn.Notice) string {
	text := n.Severity + ": " + n.Message
	if n.Detail != "" {
		text += "\nDETAIL: " + n.Detail
	}
	if n.Hint != "" {
		text += "\nHINT: " + n.Hint
	}
	return text
}

// limitedConnect gives each new connection d to open, as libpq's
// connect_timeout, lifted while the server asks the user something
// (connectwait).
type limitedConnect struct {
	driver.Connector
	d time.Duration
}

func (c limitedConnect) Connect(ctx context.Context) (driver.Conn, error) {
	ctx, cancel := connectwait.Context(ctx, c.d)
	defer cancel()
	return c.Connector.Connect(ctx)
}

// osUserName is the user PostgreSQL's clients log in as when none is
// given: the operating system's, without a Windows domain.
func osUserName() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	name := u.Username
	if i := strings.LastIndex(name, `\`); i >= 0 {
		name = name[i+1:]
	}
	return name
}
