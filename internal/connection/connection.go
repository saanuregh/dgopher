// Package connection is a saved connection's live state: its pool, its
// status, and the schema read so far, read and changed on the UI thread.
package connection

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"dgopher/internal/connectcmd"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/sqltext"
)

// Status is where a connection is in its life.
type Status int

const (
	StatusIdle Status = iota
	StatusConnecting
	StatusConnected
	StatusFailed
)

// Conn is a saved connection and, once connected, its pool and what is
// known of its schema. Like the rest of the app's state, it is read and
// changed on the main thread only.
type Conn struct {
	Config  db.Config
	Project *project.Project // whose dgopher.json keeps it
	// Generation counts disconnects: a connect that finishes after one belongs
	// to settings that may have changed, and is dropped.
	Generation int
	// ExpandWhenLoaded opens the default schema in the navigator once the
	// schemas are read.
	ExpandWhenLoaded bool
	Status           Status
	Err              string
	ErrKind          db.ProblemKind // what Err most likely means
	// Cause is why the connection last failed, as Fail keeps it, nil
	// unless it is failed.
	Cause *Failure
	// Store is the open pool or client, nil when not connected. Only a
	// store that opened is assigned: a nil *db.DB in it would read as
	// connected.
	Store   db.Store
	Version string
	// Command is the Run before command kept running for the open
	// store, nil when there is none; it stops when the store closes.
	Command *connectcmd.Process
	Waiters []func()
	// HeldAt is when something last held the connection, as a tab open
	// on it; its pool keeps when it last sent something (db.DB.LastUsed).
	HeldAt time.Time
	// KeepAliveAt is when the sessions are next looked at to be kept
	// alive; KeepAliveRunning, while they are (app keepConnectionsAlive).
	KeepAliveAt      time.Time
	KeepAliveRunning bool

	// The schema, as far as it was read.
	DefaultSchema string
	Databases     []string // PostgreSQL's other databases
	Schemas       map[string][]string
	Objects       map[SchemaKey][]db.Object
	Items         map[SchemaKey][]db.Item
	Columns       map[ObjectKey][]db.Column
	Relations     map[ObjectKey]Relations
	Signatures    map[string][]db.Signature // by lower-case name; nil until read
	Loading       map[any]bool
	LoadErr       map[any]string
	// OnChange is called on the main thread after live connection state
	// (status, errors, or catalog) changes, so UI signals can react
	// without importing the UI package here.
	OnChange func()
	// resets counts Resets: a read begun before one belongs to a pool or
	// catalog since dropped, and its result is too.
	resets int
}

// Changed notifies OnChange when set.
func (cn *Conn) Changed() {
	if cn != nil && cn.OnChange != nil {
		cn.OnChange()
	}
}

// DB is the connection's SQL pool, nil when it is not connected or not
// SQL.
func (cn *Conn) DB() *db.DB {
	d, _ := cn.Store.(*db.DB)
	return d
}

// KV is the connection's key-value client, nil when it is not connected
// or not key-value.
func (cn *Conn) KV() *db.KV {
	kv, _ := cn.Store.(*db.KV)
	return kv
}

// Doc is the connection's document client, nil when it is not connected
// or not a document engine.
func (cn *Conn) Doc() *db.Doc {
	d, _ := cn.Store.(*db.Doc)
	return d
}

// TLSState is whether the open connection uses TLS, as the server
// negotiated it: "TLS", "no TLS", or "" for a file or when it is not
// connected.
func (cn *Conn) TLSState() string {
	if cn.Store == nil {
		return ""
	}
	return cn.Store.TLSState()
}

// Place is where work runs: a connection, and a database of it, "" for
// the connection's own.
type Place struct {
	Conn     *Conn
	Database string
}

// PlaceOf is a place of the connection, its database "" when it is the
// connection's own.
func (cn *Conn) PlaceOf(database string) Place {
	if database == cn.Config.Database {
		database = ""
	}
	return Place{Conn: cn, Database: database}
}

// Fail marks the connection failed by err, keeping its text and kind,
// and its Failure.
func (cn *Conn) Fail(err error) {
	cn.Status, cn.Err, cn.ErrKind = StatusFailed, err.Error(), db.ClassifyConnectError(err)
	cn.Cause = failureOf(err)
	cn.Changed()
}

// Rank orders connections problems first: failed, then not open, then
// open.
func (cn *Conn) Rank() int {
	switch cn.Status {
	case StatusFailed:
		return 0
	case StatusConnected:
		return 2
	}
	return 1
}

// SwitchesDatabase reports whether a tab of the connection can switch
// to another of its databases.
func (cn *Conn) SwitchesDatabase() bool {
	return cn.Config.Engine.DatabasesNeedOwnConnection() && len(cn.Databases) > 1
}

type SchemaKey struct{ Database, Schema string }

type ObjectKey struct{ Database, Schema, Name string }

func (cn *Conn) Reset() {
	cn.resets++
	cn.Schemas = map[string][]string{}
	cn.Objects = map[SchemaKey][]db.Object{}
	cn.Items = map[SchemaKey][]db.Item{}
	cn.Columns = map[ObjectKey][]db.Column{}
	cn.Relations = map[ObjectKey]Relations{}
	cn.Signatures = nil
	cn.Loading = map[any]bool{}
	cn.LoadErr = map[any]string{}
	cn.Databases = nil
	cn.DefaultSchema = ""
	cn.Cause = nil
	cn.Changed()
}

// ForgetCatalog forgets the tables, items and columns read, for the
// navigator to read them again, as after statements that change them.
func (cn *Conn) ForgetCatalog() {
	clear(cn.Objects)
	clear(cn.Items)
	clear(cn.Columns)
	clear(cn.Relations)
	for k := range cn.LoadErr {
		if _, ok := k.(relationsKey); ok {
			delete(cn.LoadErr, k)
		}
	}
	cn.Changed()
}

// sinceReset returns whether no Reset came since it was called, for a
// read's result to check, on the main thread, before it lands.
func (cn *Conn) sinceReset() func() bool {
	n := cn.resets
	return func() bool { return cn.resets == n }
}

// PoolFor returns how to get the pool of one of the connection's
// databases. It reads the connection on the main thread, where a
// disconnect changes it; the function it returns runs anywhere.
func (cn *Conn) PoolFor(database string) func(ctx context.Context) (*db.DB, error) {
	pool := cn.DB()
	return func(ctx context.Context) (*db.DB, error) {
		if pool == nil {
			return nil, errors.New("not connected")
		}
		return pool.Database(ctx, database)
	}
}

// Runner runs work for the connections: off the UI thread, and back on it.
type Runner interface {
	// Post runs fn on the UI thread before the next frame.
	Post(fn func())
	// Background runs work off the UI thread; the function it returns
	// runs on the UI thread.
	Background(work func() func())
}

// schemasKey is what LoadSchemas marks a database's loading and errors by.
func schemasKey(database string) SchemaKey {
	return SchemaKey{Database: database, Schema: "\x00schemas"}
}

// SchemasError is why a database's schemas could not be read, "" when
// they were or are being.
func (cn *Conn) SchemasError(database string) string { return cn.LoadErr[schemasKey(database)] }

func loadCatalog[T any](r Runner, cn *Conn, database string, key any, timeout time.Duration, read func(context.Context, *db.DB) (T, error), apply func(T)) {
	if cn.Loading[key] {
		return
	}
	cn.Loading[key] = true
	delete(cn.LoadErr, key)
	cn.Changed()
	poolOf := cn.PoolFor(database) // read on the main thread
	live := cn.sinceReset()
	r.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		d, err := poolOf(ctx)
		var val T
		if err == nil {
			val, err = read(ctx, d)
		}
		return func() {
			if !live() {
				return
			}
			delete(cn.Loading, key)
			if err != nil {
				cn.LoadErr[key] = err.Error()
				cn.Changed()
				return
			}
			apply(val)
		}
	})
}

// LoadSchemas reads the schemas (and PostgreSQL's databases) of a
// connection's database, then calls then.
func LoadSchemas(r Runner, cn *Conn, database string, then func()) {
	type result struct {
		schemas, dbs []string
		current      string
	}
	loadCatalog(r, cn, database, schemasKey(database), 30*time.Second, func(ctx context.Context, d *db.DB) (result, error) {
		var res result
		var err error
		res.schemas, err = d.Dialect.Schemas(ctx, d.Catalog())
		res.current, _ = d.Dialect.CurrentSchema(ctx, d.Catalog())
		if database == "" {
			res.dbs, _ = d.Dialect.Databases(ctx, d.Catalog())
		}
		return res, err
	}, func(res result) {
		cn.Schemas[database] = res.schemas
		if database == "" {
			cn.Databases = res.dbs
			cn.DefaultSchema = res.current
		}
		cn.Changed()
		if then != nil {
			then()
		}
	})
}

// ObjectsOf is the tables and views of a schema as read so far, and whether
// they are read; when they are not and no reading of them failed, it starts
// reading them.
func ObjectsOf(r Runner, cn *Conn, database, schema string) ([]db.Object, bool) {
	key := SchemaKey{Database: database, Schema: schema}
	objs, ok := cn.Objects[key]
	if !ok && cn.LoadErr[key] == "" {
		LoadObjects(r, cn, database, schema)
	}
	return objs, ok
}

// LoadObjects reads the tables and views of a schema, as much of them as
// the connection reads of its catalog: their names alone, or every
// column after them, and the schema's items too.
func LoadObjects(r Runner, cn *Conn, database, schema string) {
	key := SchemaKey{Database: database, Schema: schema}
	if cn.Loading[key] {
		return
	}
	cn.Loading[key] = true
	delete(cn.LoadErr, key)
	cn.Changed()
	depth := cn.Config.CatalogOf(database, schema)
	poolOf := cn.PoolFor(database) // read on the main thread
	live := cn.sinceReset()
	r.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var objs []db.Object
		if err == nil {
			if depth == db.CatalogNames {
				objs, err = d.Dialect.ObjectNames(ctx, d.Catalog(), schema)
			} else {
				objs, err = d.Dialect.Objects(ctx, d.Catalog(), schema)
			}
		}
		return func() {
			if !live() {
				return
			}
			delete(cn.Loading, key)
			if cn.Config.CatalogOf(database, schema) != depth {
				// Read as it was set before it changed: read again.
				LoadObjects(r, cn, database, schema)
				return
			}
			if err != nil {
				cn.LoadErr[key] = err.Error()
				cn.Changed()
				return
			}
			if objs == nil {
				objs = []db.Object{}
			}
			cn.Objects[key] = objs
			cn.Changed()
			if depth == db.CatalogColumns || depth == db.CatalogEverything {
				loadSchemaColumns(r, cn, database, schema)
			}
			if depth == db.CatalogEverything {
				LoadItems(r, cn, database, schema)
			}
		}
	})
}

// columnsKey is what loadSchemaColumns marks a schema's loading and
// errors by, apart from its tables'.
type columnsKey SchemaKey

// loadSchemaColumns reads every column of a schema at once. Not read, the
// columns are read a table at a time, as needed.
func loadSchemaColumns(r Runner, cn *Conn, database, schema string) {
	loadCatalog(r, cn, database, columnsKey{Database: database, Schema: schema}, 2*time.Minute, func(ctx context.Context, d *db.DB) (map[string][]db.Column, error) {
		return d.Dialect.SchemaColumns(ctx, d.Catalog(), schema)
	}, func(cols map[string][]db.Column) {
		for name, c := range cols {
			cn.Columns[ObjectKey{Database: database, Schema: schema, Name: name}] = c
		}
		cn.Changed()
	})
}

// SchemaColumnsError is why a schema's columns could not be read at once,
// "" when they were, are being, or are read as needed.
func (cn *Conn) SchemaColumnsError(database, schema string) string {
	return cn.LoadErr[columnsKey{Database: database, Schema: schema}]
}

// itemsKey is what LoadItems marks a schema's loading and errors by,
// apart from its tables'.
type itemsKey SchemaKey

// LoadItems reads the routines, triggers, sequences, types and the like
// of a schema.
func LoadItems(r Runner, cn *Conn, database, schema string) {
	key := SchemaKey{Database: database, Schema: schema}
	loadCatalog(r, cn, database, itemsKey(key), 30*time.Second, func(ctx context.Context, d *db.DB) ([]db.Item, error) {
		return d.Dialect.Items(ctx, d.Catalog(), schema)
	}, func(items []db.Item) {
		if items == nil {
			items = []db.Item{}
		}
		cn.Items[key] = items
		cn.Changed()
	})
}

// ItemsError is why a schema's items could not be read, "" when they
// were or are being.
func (cn *Conn) ItemsError(database, schema string) string {
	return cn.LoadErr[itemsKey(SchemaKey{Database: database, Schema: schema})]
}

// LoadColumns reads the columns of a table, then calls then.
func LoadColumns(r Runner, cn *Conn, database, schema, name string, then func([]db.Column)) {
	key := ObjectKey{Database: database, Schema: schema, Name: name}
	if cols, ok := cn.Columns[key]; ok {
		if then != nil {
			then(cols)
		}
		return
	}
	if cn.Loading[key] {
		return
	}
	cn.Loading[key] = true
	cn.Changed()
	poolOf := cn.PoolFor(database) // read on the main thread
	live := cn.sinceReset()
	r.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := poolOf(ctx)
		var cols []db.Column
		if err == nil {
			cols, err = d.Dialect.Columns(ctx, d.Catalog(), schema, name)
		}
		return func() {
			if !live() {
				return
			}
			delete(cn.Loading, key)
			if err != nil {
				cn.LoadErr[key] = err.Error()
				cn.Changed()
				return
			}
			cn.Columns[key] = cols
			cn.Changed()
			if then != nil {
				then(cols)
			}
		}
	})
}

// ColumnsOf is a table's columns as read so far, and whether they are
// read; when they are not and no reading of them failed, it starts
// reading them, as ObjectsOf does a schema's tables.
func ColumnsOf(r Runner, cn *Conn, database, schema, name string) ([]db.Column, bool) {
	key := ObjectKey{Database: database, Schema: schema, Name: name}
	cols, ok := cn.Columns[key]
	if !ok && cn.LoadErr[key] == "" {
		LoadColumns(r, cn, database, schema, name, nil)
	}
	return cols, ok
}

// WantColumns reads a table's columns that no one opened the table for,
// as completion and the editor's checks need them, unless the schema's
// catalog is read by names alone. It reports whether they are being
// read, for the caller to wait for them.
func WantColumns(r Runner, cn *Conn, database, schema, table string) bool {
	if cn.Config.CatalogOf(database, schema) == db.CatalogNames {
		return false
	}
	LoadColumns(r, cn, database, schema, table, nil)
	return true
}

// SortedObjects returns the objects of a schema of the kind asked, by
// name.
func SortedObjects(objs []db.Object, views bool) []db.Object {
	var out []db.Object
	for _, o := range objs {
		if isView(o) == views {
			out = append(out, o)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// CountObjects is how many of objs SortedObjects would return, without
// sorting them.
func CountObjects(objs []db.Object, views bool) int {
	n := 0
	for _, o := range objs {
		if isView(o) == views {
			n++
		}
	}
	return n
}

func isView(o db.Object) bool { return o.Kind == db.KindView || o.Kind == db.KindMaterializedView }

// DefaultIdleTx is how long a transaction may stay idle on an
// environment before it is rolled back: DBeaver's defaults.
func DefaultIdleTx(e db.Environment) time.Duration {
	switch e {
	case db.Production:
		return 10 * time.Minute
	case db.Staging:
		return 15 * time.Minute
	}
	return 30 * time.Minute
}

// IdleTxLimit is a connection's idle transaction limit; 0 for none.
func IdleTxLimit(cfg *db.Config) time.Duration {
	switch {
	case cfg.IdleTxTimeout < 0:
		return 0
	case cfg.IdleTxTimeout > 0:
		return time.Duration(cfg.IdleTxTimeout) * time.Second
	}
	return DefaultIdleTx(cfg.Env)
}

// DefaultIdleConnection is how long a connection may go unused on an
// environment before it is disconnected: DBeaver's defaults.
func DefaultIdleConnection(e db.Environment) time.Duration {
	switch e {
	case db.Production:
		return time.Hour
	case db.Staging:
		return 2 * time.Hour
	}
	return 4 * time.Hour
}

// IdleConnectionLimit is how long a connection may go unused before it
// is disconnected; 0 for never, as for DuckDB and SQLite: they hold
// nothing on a server, and an in-memory database would lose its data.
func IdleConnectionLimit(cfg *db.Config) time.Duration {
	switch {
	case cfg.Engine.IsFile() || cfg.IdleConnectionTimeout < 0:
		return 0
	case cfg.IdleConnectionTimeout > 0:
		return time.Duration(cfg.IdleConnectionTimeout) * time.Second
	}
	return DefaultIdleConnection(cfg.Env)
}

// KeepAliveInterval is how often a connection's idle sessions are pinged;
// 0 for never, as for local files, which have no network, and for the
// engines that are not SQL: Redis's client pings by itself, and MongoDB
// keeps no session on a connection of its own.
func KeepAliveInterval(cfg *db.Config) time.Duration {
	if !cfg.Engine.IsSQL() || cfg.Engine.IsFile() || cfg.KeepAlive <= 0 {
		return 0
	}
	return time.Duration(cfg.KeepAlive) * time.Second
}

// HeaderLine is what starts a query file of a connection.
func HeaderLine(cn *Conn) string {
	return sqltext.LineComment("connection: "+strings.TrimPrefix(cn.Config.ID, cn.Project.Prefix)) + "\n\n"
}

// CloseThenCancel closes cursors before cancelling their context: a
// context cancelled while rows are still open stops the query on the
// server, or drops the connection, and an open transaction with it.
func CloseThenCancel(cursors []*db.Cursor, cancel context.CancelFunc) {
	for _, c := range cursors {
		c.Close()
	}
	if cancel != nil {
		cancel()
	}
}

// OpenSession starts a session on a database of a pool, off the main
// thread.
func OpenSession(ctx context.Context, pool *db.DB, database string) (*db.Session, error) {
	if pool == nil {
		return nil, errors.New("not connected")
	}
	d, err := pool.Database(ctx, database)
	if err != nil {
		return nil, err
	}
	return d.Session(ctx)
}
