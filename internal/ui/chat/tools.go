package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	agent "github.com/saanuregh/agent-cli-connector/bindings/go"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/export"
	"dgopher/internal/lists"
	"dgopher/internal/redact"
	"dgopher/internal/safety"
	"dgopher/internal/sqltext"
)

// maxRows is how many rows a read gives the agent; maxResult how many
// bytes of them.
const (
	maxRows   = 200
	maxResult = 24 << 10
)

// onMain runs f on the UI thread, where the app's state is read, and
// returns what it returned, or the context's error once it ends first.
func onMain[T any](ctx context.Context, post func(func()), f func() T) (T, error) {
	done := make(chan T, 1)
	post(func() { done <- f() })
	select {
	case v := <-done:
		return v, nil
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

var (
	noArgs       = json.RawMessage(`{"type":"object","properties":{}}`)
	tablesSchema = json.RawMessage(`{"type":"object","properties":{
		"connection":{"type":"string","description":"The connection's name, as list_connections gives it. Empty for the editor's."},
		"database":{"type":"string","description":"The database, on servers with several; empty for the connection's."},
		"schema":{"type":"string","description":"The schema; empty for the connection's default."}}}`)
	describeSchema = json.RawMessage(`{"type":"object","properties":{
		"connection":{"type":"string"},
		"database":{"type":"string"},
		"schema":{"type":"string"},
		"table":{"type":"string","description":"The table or view's name."}},"required":["table"]}`)
	querySchema = json.RawMessage(`{"type":"object","properties":{
		"connection":{"type":"string"},
		"database":{"type":"string"},
		"sql":{"type":"string","description":"One statement that only reads, such as a SELECT."}},"required":["sql"]}`)
)

type place struct {
	Connection string `json:"connection"`
	Database   string `json:"database"`
	Schema     string `json:"schema"`
	Table      string `json:"table"`
	SQL        string `json:"sql"`
}

// onMainTool runs f on the UI thread unless the chat closed, ctx ended, or
// ctx belongs to an earlier session generation.
func onMainTool[T any](t *Chat, ctx context.Context, f func() T) (T, error) {
	type result struct {
		v     T
		stale bool
	}
	r, err := onMain(ctx, t.a.Post, func() result {
		if t.staleTool(ctx) || ctx.Err() != nil {
			return result{stale: true}
		}
		return result{v: f()}
	})
	if err != nil {
		var zero T
		return zero, err
	}
	if r.stale {
		var zero T
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		return zero, context.Canceled
	}
	return r.v, nil
}

// toolGenKey carries the session generation on tool call contexts so
// callbacks from a restarted or closed session cannot mutate the chat.
type toolGenKey struct{}

// withToolGen tags tool's handler context with session generation gen.
func withToolGen(gen int, tool agent.Tool) agent.Tool {
	handler := tool.Handler
	tool.Handler = func(ctx context.Context, call agent.ToolCallRequest) (agent.ToolResult, error) {
		return handler(context.WithValue(ctx, toolGenKey{}, gen), call)
	}
	return tool
}

// staleTool reports whether ctx belongs to a closed chat or an earlier
// session generation. Called on the UI thread.
func (t *Chat) staleTool(ctx context.Context) bool {
	if t.closed {
		return true
	}
	if gen, ok := ctx.Value(toolGenKey{}).(int); ok && gen != t.gen {
		return true
	}
	return false
}

// tools are the app's tools the agent may call.
func (t *Chat) tools(gen int) []agent.Tool {
	read := func(tool agent.Tool) agent.Tool {
		tool.ReadOnly = true
		return tool
	}
	tools := []agent.Tool{
		read(agent.NewTool("list_connections", "Lists DGopher's database connections: name, engine, environment, whether connected and read-only, and the database.", noArgs, t.listConnections)),
		read(agent.NewTool("list_tables", "Lists the tables and views of a schema of a connection, with the schemas there are.", tablesSchema, t.listTables)),
		read(agent.NewTool("describe_table", "Describes a table's columns: name, type, nullable, default, primary key and comment.", describeSchema, t.describeTable)),
		read(agent.NewTool("run_read_query", fmt.Sprintf("Runs one read-only statement on a connection, once the user allows it, and returns up to %d rows as a Markdown table. Refused on production, and for any statement that changes something.", maxRows), querySchema, t.runReadQuery)),
		// ReadOnly, though it adds to the editor's file: the agent's
		// harness (pi's dontAsk) then runs it without a prompt of its own,
		// as the chat asks the user itself.
		read(t.chartTool()),
	}
	return lists.Map(tools, func(tool agent.Tool) agent.Tool { return redactErrors(withToolGen(gen, tool)) })
}

// redactErrors hides the secrets in the errors a tool gives the agent, as
// a server's or a driver's error may quote a password or a statement.
func redactErrors(tool agent.Tool) agent.Tool {
	handler := tool.Handler
	tool.Handler = func(ctx context.Context, call agent.ToolCallRequest) (agent.ToolResult, error) {
		res, err := handler(ctx, call)
		if err != nil {
			if msg := redact.Secrets(err.Error()); msg != err.Error() {
				err = errors.New(msg) // the original quotes the secret
			}
		}
		if res.IsError {
			for i := range res.Content {
				res.Content[i].Text = redact.Secrets(res.Content[i].Text)
			}
		}
		return res, err
	}
	return tool
}

// connInfo is a connection as list_connections tells it.
type connInfo struct {
	Name        string `json:"name"`
	Engine      string `json:"engine"`
	Environment string `json:"environment"`
	Connected   bool   `json:"connected"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
	Database    string `json:"database,omitempty"`
	Current     bool   `json:"editorConnection,omitempty"`
	// NoRows is set where the user keeps the rows from the agent.
	NoRows bool `json:"noRowsToAgent,omitempty"`
}

func (t *Chat) listConnections(ctx context.Context, _ struct{}) (agent.ToolResult, error) {
	infos, err := onMainTool(t, ctx, func() []connInfo {
		var out []connInfo
		for _, cn := range t.a.Connections() {
			cfg := cn.Config
			out = append(out, connInfo{Name: cfg.Name, Engine: cfg.Engine.Label(), Environment: cfg.Env.Label(),
				Connected: cn.Status == connection.StatusConnected, ReadOnly: cfg.ReadOnly, Database: cfg.Database, Current: cn == t.conn(), NoRows: cfg.NoRowsToChat})
		}
		return out
	})
	if err != nil {
		return agent.ToolResult{}, err
	}
	return agent.JSONResult(infos)
}

// findConn is the connection a tool names, by name or ID, any case; the
// editor's for none.
func (t *Chat) findConn(name string) (*connection.Conn, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		if cn := t.conn(); cn != nil {
			return cn, nil
		}
		if conns := t.a.Connections(); len(conns) == 1 {
			return conns[0], nil
		}
		return nil, errors.New("name a connection: list_connections gives their names")
	}
	for _, cn := range t.a.Connections() {
		if strings.EqualFold(cn.Config.Name, name) || strings.EqualFold(cn.Config.ID, name) {
			return cn, nil
		}
	}
	return nil, fmt.Errorf("there is no connection %q: list_connections gives their names", name)
}

// sqlPool is a connected SQL connection's pool for a database, read on
// the UI thread.
type sqlPool struct {
	cn     *connection.Conn
	cfg    db.Config
	poolOf func(context.Context) (*db.DB, error)
	pool   *db.DB
}

// connected finds a connection a tool names, connected and of SQL: one
// not connected, the user is asked to connect first.
func (t *Chat) connected(ctx context.Context, name, database string) (sqlPool, error) {
	type found struct {
		p        sqlPool
		need     *connection.Conn
		needName string
		err      error
	}
	find := func() (found, error) {
		return onMainTool(t, ctx, func() found {
			cn, err := t.findConn(name)
			switch {
			case err != nil:
				return found{err: err}
			case !cn.Config.Engine.IsSQL():
				return found{err: fmt.Errorf("%s is %s, which runs no SQL", cn.Config.Name, cn.Config.Engine.Label())}
			case cn.Status != connection.StatusConnected:
				return found{need: cn, needName: cn.Config.Name}
			}
			return found{p: sqlPool{cn: cn, cfg: cn.Config, poolOf: cn.PoolFor(database), pool: cn.DB()}}
		})
	}
	f, err := find()
	if err == nil && f.need != nil {
		if err = t.askToConnect(ctx, f.need); err == nil {
			f, err = find()
			if err == nil && f.need != nil {
				err = fmt.Errorf("%s is not connected", f.needName)
			}
		}
	}
	if err == nil {
		err = f.err
	}
	return f.p, err
}

// schemaOf is the pool of the database a tool names, and its schema:
// the one named, else the connection's default.
func (t *Chat) schemaOf(ctx context.Context, p place) (*db.DB, string, error) {
	c, err := t.connected(ctx, p.Connection, p.Database)
	if err != nil {
		return nil, "", err
	}
	d, err := c.poolOf(ctx)
	if err != nil {
		return nil, "", err
	}
	schema := p.Schema
	if schema == "" {
		schema, _ = d.Dialect.CurrentSchema(ctx, d.Catalog())
	}
	return d, schema, nil
}

type tableInfo struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func (t *Chat) listTables(ctx context.Context, p place) (agent.ToolResult, error) {
	d, schema, err := t.schemaOf(ctx, p)
	if err != nil {
		return agent.ErrorResult(err.Error()), nil
	}
	schemas, _ := d.Dialect.Schemas(ctx, d.Catalog())
	objs, err := d.Dialect.ObjectNames(ctx, d.Catalog(), schema)
	if err != nil {
		return agent.ErrorResult(err.Error()), nil
	}
	tables := lists.Map(objs, func(o db.Object) tableInfo { return tableInfo{Name: o.Name, Kind: string(o.Kind)} })
	return agent.JSONResult(map[string]any{"schema": schema, "schemas": schemas, "tables": tables})
}

func (t *Chat) describeTable(ctx context.Context, p place) (agent.ToolResult, error) {
	d, schema, err := t.schemaOf(ctx, p)
	if err != nil {
		return agent.ErrorResult(err.Error()), nil
	}
	cols, err := d.Dialect.Columns(ctx, d.Catalog(), schema, p.Table)
	if err != nil {
		return agent.ErrorResult(err.Error()), nil
	}
	if len(cols) == 0 {
		return agent.ErrorResult(fmt.Sprintf("%s.%s has no columns, or is not there: list_tables gives the tables", schema, p.Table)), nil
	}
	return agent.JSONResult(map[string]any{"schema": schema, "table": p.Table, "columns": cols})
}

// formatSQL is a statement as the editor's Format writes it, for a card
// to read easily.
func formatSQL(cfg *db.Config, sql string) string {
	return strings.TrimSpace(sqltext.FormatWith(sql, db.LexDialect(cfg.Engine), sqltext.SplitOptions{}))
}

// readRefusal says why a statement is not run for the agent, "" when it
// may be, once the user allows it: one statement, that only reads, on a
// connection not production, that the safety policy lets run without
// asking. checked is that statement, without the text around it: what
// runs.
func readRefusal(cfg *db.Config, sql string) (checked, why string) {
	if cfg.Env == db.Production {
		return "", cfg.Name + " is production: the chat runs nothing there. Write the statement in a sql block for the user to insert in the editor and run."
	}
	d := db.LexDialect(cfg.Engine)
	stmts := sqltext.SplitWith(sql, d, sqltext.SplitOptions{Mode: sqltext.SemicolonOnly})
	if len(stmts) != 1 {
		return "", fmt.Sprintf("give one statement, not %d", len(stmts))
	}
	checked = stmts[0].Text
	if how := fileReader(cfg.Engine, checked); how != "" {
		return "", "the statement reads the server's files or URLs (" + how + "): the chat reads the connection's data alone; write it in a sql block for the user to run"
	}
	err := safety.CheckRead(cfg, checked)
	if err == nil {
		return checked, ""
	}
	var r *safety.ReadRefusal
	if !errors.As(err, &r) {
		return "", err.Error()
	}
	switch r.Kind {
	case safety.NotOneStatement:
		return "", fmt.Sprintf("give one statement, not %d", r.Statements)
	case safety.NotARead:
		return "", "the statement is not a read: write it in a sql block for the user to insert in the editor, review and run"
	case safety.PolicyBlocks:
		return "", r.Verdict.Blocked
	default:
		return "", "the statement needs the user's confirmation: write it in a sql block for the user to run in the editor"
	}
}

func (t *Chat) runReadQuery(ctx context.Context, p place) (agent.ToolResult, error) {
	sql := strings.TrimSpace(p.SQL)
	c, err := t.connected(ctx, p.Connection, p.Database)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return agent.ToolResult{}, err
		}
		return agent.ErrorResult(err.Error()), nil
	}
	checkRead := func(cfg *db.Config) (string, string) {
		checked, why := readRefusal(cfg, sql)
		if why == "" && cfg.NoRowsToChat {
			why = cfg.Name + " keeps its rows from the AI chat: write the statement in a sql block for the user to run in the editor"
		}
		return checked, why
	}
	checked, why := checkRead(&c.cfg)
	if why != "" {
		_, _ = onMainTool(t, ctx, func() struct{} { t.a.RecordBlocked(c.cn, "AI chat: "+why, sql); return struct{}{} })
		return agent.ErrorResult("Not run: " + why), nil
	}
	// The user allows each read, or every read of the connection for
	// the rest of the chat.
	sql = checked
	r := &request{id: fmt.Sprintf("read-%d", t.nextID.Add(1)), title: "Run a read on " + c.cfg.Name, sql: formatSQL(&c.cfg, sql), conn: c.cfg.ID,
		connName: c.cfg.Name, answer: make(chan decision, 1), always: true}
	asked, err := onMainTool(t, ctx, func() bool {
		if t.allowReads[c.cfg.ID] {
			return false
		}
		r.detail = "Up to " + fmt.Sprint(maxRows) + " of its rows go to " + providerLabel(t.provider) + "."
		t.requests = append(t.requests, r)
		return true
	})
	if err != nil {
		t.a.Post(func() { t.answer(r, deny, "") })
		return agent.ToolResult{}, err
	}
	allowAll := false
	if asked {
		select {
		case d := <-r.answer:
			switch d {
			case deny:
				return agent.ErrorResult("The user did not allow the statement to run."), nil
			case allowAlways:
				allowAll = true
			}
		case <-ctx.Done():
			t.a.Post(func() { t.answer(r, deny, "") })
			return agent.ToolResult{}, ctx.Err()
		}
	}
	// Re-validate on the UI thread after approval: the connection may have
	// switched to Production, enabled NoRowsToChat, or disconnected meanwhile.
	type recheck struct {
		cfg     db.Config
		pool    *db.DB
		checked string
		why     string
	}
	rc, err := onMainTool(t, ctx, func() recheck {
		if c.cn.Status != connection.StatusConnected || c.cn.DB() == nil {
			return recheck{why: c.cn.Config.Name + " is not connected"}
		}
		checked, why := checkRead(&c.cn.Config)
		if why != "" {
			t.a.RecordBlocked(c.cn, "AI chat: "+why, sql)
			return recheck{why: why}
		}
		if allowAll {
			t.allowReads[c.cn.Config.ID] = true
		}
		return recheck{cfg: c.cn.Config, pool: c.cn.DB(), checked: checked}
	})
	if err != nil {
		return agent.ToolResult{}, err
	}
	if rc.why != "" {
		return agent.ErrorResult("Not run: " + rc.why), nil
	}
	c.cfg, c.pool, sql = rc.cfg, rc.pool, rc.checked
	return t.read(ctx, c, p.Database, sql)
}

// read runs a read on a session of its own, as a job of the connection,
// audited, and returns its first rows.
func (t *Chat) read(ctx context.Context, c sqlPool, database, sql string) (agent.ToolResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	finish, err := onMainTool(t, ctx, func() func() { return t.a.StartJob(c.cn, "A read the AI chat runs", cancel) })
	if err != nil {
		return agent.ToolResult{}, err
	}
	defer finish()
	if timeout := time.Duration(c.cfg.StatementTimeout) * time.Second; timeout > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, timeout)
		defer stop()
	}
	start := time.Now()
	columns, rows, more, err := fetch(ctx, c.pool, c.cfg, database, sql)
	// The app's, not typed by the user: the user allowed it.
	cfg := c.cfg
	t.a.Record(&cfg, audit.Event{Kind: audit.KindStatement, Database: database, Statement: sql, Purpose: "a read the AI chat ran, as the user allowed",
		Rows: int64(len(rows)), DurationMS: time.Since(start).Milliseconds(), Err: err})
	if err != nil {
		return agent.ErrorResult(redact.Error(err.Error(), sql)), nil
	}
	return agent.TextResult(rowsText(columns, rows, more)), nil
}

// fetch reads a statement's first rows on a session of its own, in a
// read-only transaction where the engine has one.
func fetch(ctx context.Context, pool *db.DB, cfg db.Config, database, sql string) (columns []string, rows [][]any, more bool, err error) {
	// A pool of one connection would run the read in the user's open
	// transaction, as part of it.
	if pool != nil {
		if tx, _ := pool.SharedTx(); tx != db.TxNone {
			return nil, nil, false, errors.New("not run: the user has a transaction open on this connection, which the read would join; ask them to commit or roll it back first")
		}
	}
	cur, release, err := connection.ReadQuery(ctx, pool, cfg, database, sql)
	if err != nil {
		return nil, nil, false, err
	}
	defer release()
	rows, err = cur.Fetch(maxRows)
	columns = lists.Map(cur.Columns, func(c db.ColumnInfo) string { return c.Name })
	return columns, rows, !cur.Done(), err
}

// rowsText writes rows as a Markdown table for the agent, cut at
// maxResult bytes.
func rowsText(columns []string, rows [][]any, more bool) string {
	if len(columns) == 0 {
		return "The statement returned no columns."
	}
	text, err := export.Text(export.Markdown, columns, rows, export.Options{Header: true})
	if err != nil {
		return err.Error()
	}
	if len(text) > maxResult {
		text = strings.ToValidUTF8(text[:maxResult], "") + "\n… cut here, too long."
	}
	note := fmt.Sprintf("%d rows.", len(rows))
	if more {
		note = fmt.Sprintf("The first %d rows; there are more.", len(rows))
	}
	return text + "\n" + note
}
