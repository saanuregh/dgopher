package export

import (
	"bufio"
	"cmp"
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/duckdb/duckdb-go/v2"

	"dgopher/internal/db"
	"dgopher/internal/lists"
)

// Column describes one result column; DatabaseType picks the Parquet or DuckDB column type.
type Column struct{ Name, DatabaseType string }

// NewFileWriter writes format f to a new file at path; it refuses a file
// that exists. On a failed Close the partial file is removed.
func NewFileWriter(path string, f Format, cols []Column, opt Options) (RowWriter, error) {
	switch f {
	case XLSX:
		return newXLSXWriter(path, cols, opt)
	case Parquet, DuckDBFile:
		return newDuckWriter(path, f, cols, opt)
	}
	// Exported rows may be private: the file is the user's alone.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	names := lists.Map(cols, func(c Column) string { return c.Name })
	buf := bufio.NewWriterSize(file, 1<<16)
	w, err := NewWriter(buf, f, names, opt)
	if err != nil {
		file.Close()
		os.Remove(path)
		return nil, err
	}
	return &fileWriter{RowWriter: w, buf: buf, file: file, path: path}, nil
}

type fileWriter struct {
	RowWriter
	buf  *bufio.Writer
	file *os.File
	path string
	err  error
}

func (w *fileWriter) Write(row []any) error {
	if w.err == nil {
		w.err = w.RowWriter.Write(row)
	}
	return w.err
}

func (w *fileWriter) Close() error {
	err := w.err
	if cerr := w.RowWriter.Close(); err == nil {
		err = cerr
	}
	if ferr := w.buf.Flush(); err == nil {
		err = ferr
	}
	if cerr := w.file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(w.path)
	}
	return err
}

// ---- DuckDB-backed formats ----

type duckKind int

const (
	kindVarchar duckKind = iota
	kindBigint
	kindHugeint
	kindDouble
	kindDecimal
	kindBoolean
	kindDate
	kindTimestamp
	kindTimestampTZ
	kindTime
	kindUUID
	kindBlob
	kindJSON
)

type duckColumn struct {
	kind         duckKind
	width, scale int
}

func (c duckColumn) sqlType() string {
	switch c.kind {
	case kindBigint:
		return "BIGINT"
	case kindHugeint:
		return "HUGEINT"
	case kindDouble:
		return "DOUBLE"
	case kindDecimal:
		return fmt.Sprintf("DECIMAL(%d,%d)", c.width, c.scale)
	case kindBoolean:
		return "BOOLEAN"
	case kindDate:
		return "DATE"
	case kindTimestamp:
		return "TIMESTAMP"
	case kindTimestampTZ:
		return "TIMESTAMPTZ"
	case kindTime:
		return "TIME"
	case kindUUID:
		return "UUID"
	case kindBlob:
		return "BLOB"
	case kindJSON:
		return "JSON"
	}
	return "VARCHAR"
}

var decimalType = regexp.MustCompile(`^(?:decimal|numeric)\s*\(\s*(\d+)\s*(?:,\s*(\d+)\s*)?\)$`)

func duckType(databaseType string) duckColumn {
	t := strings.ToLower(strings.TrimSpace(databaseType))
	if m := decimalType.FindStringSubmatch(t); m != nil {
		p, _ := strconv.Atoi(m[1])
		s, _ := strconv.Atoi(m[2])
		switch {
		case p > 38 || p < 1 || s > p:
			return duckColumn{kind: kindVarchar}
		}
		return duckColumn{kind: kindDecimal, width: p, scale: s}
	}
	if strings.HasPrefix(t, "timestamp") && (strings.Contains(t, "with time zone") || strings.HasSuffix(t, "tz")) {
		return duckColumn{kind: kindTimestampTZ}
	}
	if i := strings.IndexAny(t, "( "); i > 0 && !strings.HasPrefix(t, "double precision") {
		t = t[:i]
	}
	switch t {
	case "int", "integer", "int2", "int4", "int8", "smallint", "tinyint", "mediumint", "bigint", "serial", "smallserial",
		"bigserial", "serial4", "serial8", "int16", "int32", "int64", "uint8", "uint16", "uint32", "long":
		return duckColumn{kind: kindBigint}
	case "hugeint", "int128":
		return duckColumn{kind: kindHugeint}
	case "real", "float", "float4", "float8", "float32", "float64", "double", "double precision":
		return duckColumn{kind: kindDouble}
	case "numeric", "decimal", "money":
		// No precision given: exact up to 29 digits and 9 decimals; a value
		// past that fails the export rather than round.
		return duckColumn{kind: kindDecimal, width: 38, scale: 9}
	case "bool", "boolean":
		return duckColumn{kind: kindBoolean}
	case "date":
		return duckColumn{kind: kindDate}
	case "timestamp", "datetime", "datetime2", "datetime64", "smalldatetime":
		return duckColumn{kind: kindTimestamp}
	case "timestamptz", "datetimeoffset":
		return duckColumn{kind: kindTimestampTZ}
	case "time":
		return duckColumn{kind: kindTime}
	case "uuid", "uniqueidentifier":
		return duckColumn{kind: kindUUID}
	case "blob", "bytea", "binary", "varbinary", "longblob", "mediumblob", "tinyblob", "image":
		return duckColumn{kind: kindBlob}
	case "json", "jsonb":
		return duckColumn{kind: kindJSON}
	}
	return duckColumn{kind: kindVarchar}
}

type duckWriter struct {
	format    Format
	path      string
	stageDir  string
	stagePath string
	table     string
	names     []string
	cols      []duckColumn
	conn      driver.Conn
	connector *duckdb.Connector
	appender  *duckdb.Appender
	created   bool
	// pending holds the first rows until each column has a value that is
	// not NULL to choose its type, or maxPendingRows of them.
	pending [][]any
	err     error
}

// maxPendingRows bounds the rows held back before a column's type is
// chosen; a column still all NULL keeps its declared type.
const maxPendingRows = 1000

var quoteDuckIdent = db.DialectOf(db.DuckDB).Quote

func ensureNotExists(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("export: %s already exists", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// duckDBPathRefusal says why DuckDB's driver cannot open path, nil when
// it can. The driver cuts the path at its first '?' and parses after '#'
// as a URL fragment, so neither may appear in a DuckDB file path.
func duckDBPathRefusal(path string) error {
	for _, c := range []string{"?", "#"} {
		if strings.Contains(path, c) {
			return fmt.Errorf("export: DuckDB file path must not contain '%s': %s", c, path)
		}
	}
	return nil
}

func newDuckWriter(path string, f Format, cols []Column, opt Options) (*duckWriter, error) {
	if err := ensureNotExists(path); err != nil {
		return nil, err
	}
	if f == DuckDBFile {
		if err := duckDBPathRefusal(path); err != nil {
			return nil, err
		}
	}
	stageDir, err := os.MkdirTemp(filepath.Dir(path), ".dgopher-export-*")
	if err != nil {
		return nil, err
	}
	stagePath := filepath.Join(stageDir, "export."+f.Extension())
	dsn := ""
	if f == DuckDBFile {
		dsn = stagePath
	}
	connector, err := duckdb.NewConnector(dsn, nil)
	if err != nil {
		os.RemoveAll(stageDir)
		return nil, err
	}
	conn, err := connector.Connect(context.Background())
	if err != nil {
		connector.Close()
		os.RemoveAll(stageDir)
		return nil, err
	}
	table := cmp.Or(opt.Table, "export")
	w := &duckWriter{format: f, path: path, stageDir: stageDir, stagePath: stagePath, table: table, conn: conn, connector: connector}
	rawNames := make([]string, len(cols))
	for i, c := range cols {
		rawNames[i] = c.Name
		w.cols = append(w.cols, duckType(c.DatabaseType))
	}
	w.names = lists.UniqueNames(rawNames, true)
	return w, nil
}

func (w *duckWriter) exec(query string) error {
	_, err := w.conn.(driver.ExecerContext).ExecContext(context.Background(), query, nil)
	return err
}

// typesKnown says whether each column that is not text has a value that
// is not NULL among the rows held back.
func (w *duckWriter) typesKnown() bool {
	for i, c := range w.cols {
		if c.kind != kindVarchar && w.firstValue(i) == nil {
			return false
		}
	}
	return true
}

func (w *duckWriter) firstValue(col int) any {
	for _, r := range w.pending {
		if !isNil(r[col]) {
			return r[col]
		}
	}
	return nil
}

// create declares the table once each column's first value that is not
// NULL shows whether it fits its column type, then appends the rows held
// back.
func (w *duckWriter) create() error {
	for i := range w.cols {
		v := w.firstValue(i)
		if w.cols[i].kind == kindVarchar || v == nil {
			continue
		}
		if _, ok := convertDuck(w.cols[i], v); !ok {
			w.cols[i] = duckColumn{kind: kindVarchar}
		}
	}
	defs := make([]string, len(w.cols))
	for i, c := range w.cols {
		defs[i] = quoteDuckIdent(w.names[i]) + " " + c.sqlType()
	}
	if err := w.exec("CREATE TABLE " + quoteDuckIdent(w.table) + " (" + strings.Join(defs, ", ") + ")"); err != nil {
		return err
	}
	app, err := duckdb.NewAppenderFromConn(w.conn, "", w.table)
	if err != nil {
		return err
	}
	w.appender = app
	w.created = true
	pending := w.pending
	w.pending = nil
	for _, r := range pending {
		if err := w.appendRow(r); err != nil {
			return err
		}
	}
	return nil
}

func (w *duckWriter) Write(row []any) error {
	if w.err != nil {
		return w.err
	}
	if len(row) != len(w.cols) {
		return fmt.Errorf("export: row has %d values, want %d", len(row), len(w.cols))
	}
	if !w.created {
		w.pending = append(w.pending, slices.Clone(row))
		if len(w.pending) < maxPendingRows && !w.typesKnown() {
			return nil
		}
		w.err = w.create()
		return w.err
	}
	w.err = w.appendRow(row)
	return w.err
}

func (w *duckWriter) appendRow(row []any) error {
	vals := make([]driver.Value, len(row))
	for i, v := range row {
		if isNil(v) {
			continue
		}
		out, ok := convertDuck(w.cols[i], v)
		if !ok {
			return fmt.Errorf("export: column %q: value %q does not fit %s", w.names[i], text(v), w.cols[i].sqlType())
		}
		vals[i] = out
	}
	return w.appender.AppendRow(vals...)
}

func (w *duckWriter) Close() error {
	defer os.RemoveAll(w.stageDir)
	err := w.err
	if err == nil && !w.created {
		err = w.create()
	}
	if w.appender != nil {
		if cerr := w.appender.Close(); err == nil {
			err = cerr
		}
	}
	if err == nil && w.format == Parquet {
		err = w.exec("COPY " + quoteDuckIdent(w.table) + " TO " + db.Literal(db.SQLite, w.stagePath) + " (FORMAT PARQUET, COMPRESSION ZSTD)")
	}
	if cerr := w.conn.Close(); err == nil {
		err = cerr
	}
	if cerr := w.connector.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(w.stagePath, 0o600) // DuckDB writes files others may read
	}
	if err == nil {
		err = publishNoOverwrite(w.stagePath, w.path)
	}
	return err
}
