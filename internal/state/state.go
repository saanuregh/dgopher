// Package state keeps a project's own state, which git ignores, in one
// SQLite file: the open editors, query history, grid filters and row
// colours, and the audit log; and the app's UI state, as the layout of its
// windows, in another, in its data folder.
package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dgopher/internal/sqltext"
	"dgopher/internal/store"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrClosed is returned when an operation is attempted on a closed state DB.
var ErrClosed = errors.New("state database is closed")

// FileName is the state's file in the project's .dgopher folder.
const FileName = "state.sqlite"

// UIFile is the app's UI state's file, in its data folder.
const UIFile = "ui.sqlite"

const (
	historyMax  = 5000
	historyKeep = 4000
)

// migrations bring the file's schema up to date, in order; user_version
// counts those applied. A change of schema is a new one at the end.
var migrations = []func(*sql.Tx) error{
	func(tx *sql.Tx) error {
		_, err := tx.Exec(`
CREATE TABLE kv (name TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	time TEXT NOT NULL,
	connection_id TEXT NOT NULL,
	connection TEXT NOT NULL,
	database TEXT NOT NULL,
	sql TEXT NOT NULL,
	duration_ns INTEGER NOT NULL,
	rows INTEGER NOT NULL,
	error TEXT NOT NULL
);
-- The audit log, in the order written: event is the entry's JSON, which
-- its hash covers. seq is not the key: a log two windows wrote at once
-- has numbers twice, which Verify reports.
CREATE TABLE audit (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	seq INTEGER NOT NULL,
	time TEXT NOT NULL,
	kind TEXT NOT NULL,
	hash TEXT NOT NULL,
	event TEXT NOT NULL
);`)
		return err
	},
	func(tx *sql.Tx) error {
		_, err := tx.Exec(`ALTER TABLE history ADD COLUMN audit_seq INTEGER NOT NULL DEFAULT 0`)
		return err
	},
	func(tx *sql.Tx) error {
		// The entries apart from traffic, newest first, as package audit
		// reads them without it: traffic outnumbers them.
		_, err := tx.Exec(`CREATE INDEX audit_entries ON audit (id) WHERE kind != 'traffic'`)
		return err
	},
}

// uiMigrations are the UI state's, as migrations a project state's.
var uiMigrations = []func(*sql.Tx) error{
	func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE kv (name TEXT PRIMARY KEY, value TEXT NOT NULL)`)
		return err
	},
	createWindows,
	addWindowPixels,
}

// DB is a project's state file, or the app's UI state's, whose kv table
// LoadJSON and SaveJSON use.
type DB struct {
	dir, file  string
	migrations []func(*sql.Tx) error
	sql        *sql.DB
	// closeMu guards closed and keeps Close from closing sql while callers use it.
	// Lock order: closeMu -> historyMu.
	closeMu sync.RWMutex
	closed  bool
	// historyMu keeps the trim of one append from racing another's.
	historyMu sync.Mutex
}

// Open opens, or creates, the state file of a .dgopher folder, brings its
// schema up to date, and imports what older versions kept in files.
func Open(dir string) (*DB, error) {
	d, err := openFile(dir, FileName, migrations)
	if err != nil {
		return nil, err
	}
	if err := d.importLegacy(); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// OpenUI opens, or creates, the app's UI state file in its data folder.
func OpenUI(dir string) (*DB, error) { return openFile(dir, UIFile, uiMigrations) }

// openFile opens, or creates, a state file only its owner reads, its schema
// brought up to date by migrations.
func openFile(dir, file string, migrations []func(*sql.Tx) error) (*DB, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, err
		}
	}
	path := filepath.Join(dir, file)
	// A symlink or non-regular file here, as a cloned repository can carry,
	// would send the state into another file; SQLite follows it, and its
	// -wal, -shm, and -journal files beside it.
	for _, p := range []string{path, path + "-wal", path + "-shm", path + "-journal"} {
		if err := refuseSymlink(p); err != nil {
			return nil, err
		}
	}
	// Private before SQLite writes to it; its -wal and -shm files take its mode.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return nil, err
	}
	err = makePrivate(f, path)
	f.Close()
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "synchronous(FULL)")
	q.Add("_pragma", "trusted_schema(OFF)")
	q.Add("_pragma", "cell_size_check(ON)")
	// A write transaction locks the file from its start: the audit log
	// reads its last entry and appends after it in one.
	q.Set("_txlock", "immediate")
	s, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	d := &DB{dir: dir, file: file, migrations: migrations, sql: s}
	if err := d.initNewAndMigrate(); err != nil {
		s.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return d, nil
}

// refuseSymlink fails when path exists and is a symbolic link or any other
// non-regular file (such as a junction, directory, FIFO, or device).
func refuseSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link; remove it so DGopher can keep its own state file there", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file; remove it so DGopher can keep its own state file there", path)
	}
	return nil
}

// makePrivate makes the open file f its owner's alone, after checking
// that path still names that regular file and not a symbolic link or
// non-regular file put there after the check before opening.
func makePrivate(f *os.File, path string) error {
	if err := refuseSymlink(path); err != nil {
		return err
	}
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file; remove it so DGopher can keep its own state file there", path)
	}
	named, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(opened, named) {
		return fmt.Errorf("%s changed while it was opened", path)
	}
	return f.Chmod(0o600)
}

// initNewAndMigrate sets incremental auto_vacuum on brand-new databases,
// enables WAL mode, and brings the schema up to date on one connection so
// SQLite writes auto_vacuum into page 1 when it creates the database.
func (d *DB) initNewAndMigrate() error {
	ctx := context.Background()
	conn, err := d.sql.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var pages int
	if err := conn.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err == nil && pages == 0 {
		_, _ = conn.ExecContext(ctx, "PRAGMA auto_vacuum = INCREMENTAL")
	}
	if err := d.useWALOn(ctx, conn); err != nil {
		return err
	}
	return d.migrate(ctx, conn)
}

// useWAL turns the file to write-ahead logging, which it keeps.
func (d *DB) useWAL() error {
	ctx := context.Background()
	conn, err := d.sql.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return d.useWALOn(ctx, conn)
}

// useWALOn turns the file to write-ahead logging on conn. Changing
// the mode takes the file whole, which another window opening it at the
// same moment can hold: the busy timeout does not wait for that, so this
// does.
func (d *DB) useWALOn(ctx context.Context, conn *sql.Conn) error {
	deadline := time.Now().Add(5 * time.Second)
	for {
		var mode string
		err := conn.QueryRowContext(ctx, "PRAGMA journal_mode = WAL").Scan(&mode)
		var se *sqlite.Error
		if err != nil {
			if !errors.As(err, &se) || se.Code()&0xff != sqlite3.SQLITE_BUSY || time.Now().After(deadline) {
				return err
			}
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if !strings.EqualFold(mode, "wal") {
			return fmt.Errorf("could not enable WAL journal mode (got %q)", mode)
		}
		return nil
	}
}

// migrate brings the schema up to date in one transaction, which locks the
// file from its start: windows opening it at once migrate it once.
func (d *DB) migrate(ctx context.Context, conn *sql.Conn) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	migrations := d.migrations
	if version > len(migrations) {
		return fmt.Errorf("written by a newer DGopher (schema %d, this one knows %d)", version, len(migrations))
	}
	if err := checkSchema(tx); err != nil {
		return err
	}
	if version == len(migrations) {
		return nil
	}
	for i := version; i < len(migrations); i++ {
		if err := migrations[i](tx); err != nil {
			return fmt.Errorf("schema %d: %w", i+1, err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(migrations))); err != nil {
		return err
	}
	return tx.Commit()
}

// checkSchema refuses databases containing triggers, views, or virtual
// tables: DGopher's state schemas use only plain tables and indexes, so
// any of those in a project's state file is unexpected and could execute
// code when the file is queried or migrated.
func checkSchema(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT type, name, coalesce(sql, '') FROM sqlite_master WHERE type IN ('trigger', 'view', 'table')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var typ, name, ddl string
		if err := rows.Scan(&typ, &name, &ddl); err != nil {
			return err
		}
		switch typ {
		case "trigger", "view":
			return fmt.Errorf("unexpected %s %q in state schema", typ, name)
		case "table":
			if isVirtualTableSQL(ddl) {
				return fmt.Errorf("unexpected virtual table %q in state schema", name)
			}
		}
	}
	return rows.Err()
}

// isVirtualTableSQL reports whether a sqlite_master DDL statement starts
// with CREATE VIRTUAL TABLE, ignoring leading whitespace and SQL comments.
func isVirtualTableSQL(ddl string) bool {
	var words [3]string
	n := 0
	for _, tok := range sqltext.Tokenize(ddl, sqltext.SQLite) {
		if tok.Kind == sqltext.Whitespace || tok.Kind == sqltext.Comment {
			continue
		}
		if tok.Kind != sqltext.Keyword && tok.Kind != sqltext.Identifier {
			return false
		}
		words[n] = tok.Text
		n++
		if n == 3 {
			return strings.EqualFold(words[0], "CREATE") &&
				strings.EqualFold(words[1], "VIRTUAL") &&
				strings.EqualFold(words[2], "TABLE")
		}
	}
	return false
}

// Dir is the .dgopher folder.
func (d *DB) Dir() string { return d.dir }

// Path is the state file.
func (d *DB) Path() string { return filepath.Join(d.dir, d.file) }

// SQL is the file's connection pool, for the audit log.
func (d *DB) SQL() *sql.DB { return d.sql }

func (d *DB) Close() error {
	if d == nil {
		return nil
	}
	d.closeMu.Lock()
	defer d.closeMu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	return d.sql.Close()
}

// LoadJSON decodes the named value into v; store.ErrNotFound when there is none.
func (d *DB) LoadJSON(name string, v any) error {
	d.closeMu.RLock()
	defer d.closeMu.RUnlock()
	if d.closed {
		return ErrClosed
	}
	var data string
	err := d.sql.QueryRow("SELECT value FROM kv WHERE name = ?", name).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	}
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(data), v)
}

// SaveJSON replaces the named value with v encoded as JSON.
func (d *DB) SaveJSON(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	d.closeMu.RLock()
	defer d.closeMu.RUnlock()
	if d.closed {
		return ErrClosed
	}
	_, err = d.sql.Exec("INSERT INTO kv (name, value) VALUES (?, ?) ON CONFLICT (name) DO UPDATE SET value = excluded.value", name, string(data))
	return err
}
