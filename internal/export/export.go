// Package export writes query results as CSV, TSV, JSON, JSON Lines, SQL INSERT statements, Markdown,
// an Excel workbook, Parquet, or a DuckDB database file.
package export

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dgopher/internal/db"
	"dgopher/internal/decode"
)

type Format string

const (
	CSV       Format = "csv"
	TSV       Format = "tsv"
	JSON      Format = "json"
	JSONLines Format = "jsonl"
	SQL       Format = "sql"
	Markdown  Format = "md"
	// XLSX, Parquet and DuckDBFile need a file path; see NeedsFile. Parquet
	// and DuckDBFile are written through DuckDB.
	XLSX       Format = "xlsx"
	Parquet    Format = "parquet"
	DuckDBFile Format = "duckdb"
)

func Formats() []Format {
	return []Format{CSV, TSV, JSON, JSONLines, SQL, Markdown, XLSX, Parquet, DuckDBFile}
}

// NeedsFile reports whether a format is written only to a file, never as
// text to the clipboard.
func NeedsFile(f Format) bool { return f == XLSX || f == Parquet || f == DuckDBFile }

func (f Format) Extension() string { return string(f) }

func (f Format) Label() string {
	switch f {
	case CSV:
		return "CSV"
	case TSV:
		return "TSV"
	case JSON:
		return "JSON"
	case JSONLines:
		return "JSON Lines"
	case SQL:
		return "SQL INSERT"
	case Markdown:
		return "Markdown"
	case XLSX:
		return "Excel workbook"
	case Parquet:
		return "Parquet"
	case DuckDBFile:
		return "DuckDB database"
	}
	return string(f)
}

// Options' zero value gives the default output of each format.
type Options struct {
	Header   bool
	NullText string
	// Schema and Table are raw names; the SQL writer quotes them with Quote.
	Schema string
	Table  string
	Quote  func(ident string) string
	// Engine selects the literals of Format SQL. PostgreSQL, MySQL,
	// ClickHouse and DuckDB get their own; any other engine, or none, gets
	// standard SQL as SQLite reads it.
	Engine db.Engine
	// Delimiter and QuoteChar apply to CSV only; 0 means ',' and '"'.
	Delimiter   rune
	QuoteChar   rune
	QuoteAlways bool
	BOM         bool
	// FormulaGuard prefixes ' to CSV and TSV text a spreadsheet would read
	// as a formula.
	FormulaGuard bool
	// RowsPerInsert above 1 groups rows into multi-row INSERT statements.
	RowsPerInsert int
}

type RowWriter interface {
	Write(row []any) error
	Close() error
}

func NewWriter(w io.Writer, f Format, columns []string, opt Options) (RowWriter, error) {
	buffered := bufio.NewWriter(w)
	if NeedsFile(f) {
		return nil, fmt.Errorf("export: %s needs a file path", f.Label())
	}
	base := baseWriter{out: buffered, columns: columns, opt: opt}
	if opt.BOM {
		base.put("\ufeff")
	}
	switch f {
	case CSV, TSV:
		cw := &delimitedWriter{baseWriter: base, tsv: f == TSV}
		if f == CSV {
			if err := cw.configureCSV(); err != nil {
				return nil, err
			}
		}
		if opt.Header {
			header := columns
			if opt.FormulaGuard {
				header = make([]string, len(columns))
				for i, c := range columns {
					header[i] = guardFormula(c)
				}
			}
			if err := cw.writeFields(header); err != nil {
				return nil, err
			}
		}
		return cw, nil
	case JSON, JSONLines:
		return &jsonWriter{baseWriter: base, lines: f == JSONLines, keys: uniqueKeys(columns)}, nil
	case SQL:
		return newSQLWriter(base), nil
	case Markdown:
		mw := &markdownWriter{baseWriter: base}
		mw.writeHeader()
		return mw, nil
	}
	return nil, fmt.Errorf("export: unknown format %q", f)
}

// Text renders rows in format f, for clipboard copies.
func Text(f Format, columns []string, rows [][]any, opt Options) (string, error) {
	var b strings.Builder
	w, err := NewWriter(&b, f, columns, opt)
	if err != nil {
		return "", err
	}
	for _, row := range rows {
		if err := w.Write(row); err != nil {
			return "", err
		}
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return b.String(), nil
}

type baseWriter struct {
	out     *bufio.Writer
	columns []string
	opt     Options
	err     error
}

func (b *baseWriter) checkRow(row []any) error {
	if b.err != nil {
		return b.err
	}
	if len(row) != len(b.columns) {
		return fmt.Errorf("export: row has %d values, want %d", len(row), len(b.columns))
	}
	return nil
}

func (b *baseWriter) put(s string) {
	if b.err == nil {
		_, b.err = b.out.WriteString(s)
	}
}

func (b *baseWriter) finish() error {
	if b.err != nil {
		return b.err
	}
	return b.out.Flush()
}

// ---- value conversion ----

func isNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface:
		return rv.IsNil()
	}
	return false
}

// deref unwraps pointers so *string, *int64 and similar scan targets print their value.
func deref(v any) any {
	for {
		rv := reflect.ValueOf(v)
		if rv.Kind() != reflect.Pointer || rv.IsNil() {
			return v
		}
		if _, ok := v.(fmt.Stringer); ok {
			return v
		}
		if _, ok := v.(json.Marshaler); ok {
			return v
		}
		v = rv.Elem().Interface()
	}
}

func isCollection(v any) bool {
	switch reflect.ValueOf(v).Kind() {
	case reflect.Map, reflect.Slice, reflect.Array:
		return true
	}
	return false
}

func hexText(b []byte) string { return `\x` + hex.EncodeToString(b) }

func floatText(f float64, bits int) string { return strconv.FormatFloat(f, 'g', -1, bits) }

// scalarText converts numbers, bools, and time to text; ok is false for other kinds.
func scalarText(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	case time.Time:
		return x.Format(time.RFC3339Nano), true
	case float32:
		return floatText(float64(x), 32), true
	case float64:
		return floatText(x, 64), true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if _, ok := v.(fmt.Stringer); !ok {
			return strconv.FormatInt(rv.Int(), 10), true
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if _, ok := v.(fmt.Stringer); !ok {
			return strconv.FormatUint(rv.Uint(), 10), true
		}
	}
	return "", false
}

// text converts a non-nil value to its display text.
func text(v any) string {
	v = deref(v)
	if b, ok := v.([]byte); ok {
		if utf8.Valid(b) {
			return string(b)
		}
		return hexText(b)
	}
	if s, ok := scalarText(v); ok {
		return s
	}
	if s, ok := v.(fmt.Stringer); ok {
		return s.String()
	}
	if m, ok := v.(json.Marshaler); ok {
		if out, err := m.MarshalJSON(); err == nil {
			return string(out)
		}
	}
	if isCollection(v) {
		if out, err := decode.Marshal(v); err == nil {
			return string(out)
		}
	}
	return fmt.Sprint(v)
}

func jsonString(s string) string {
	out, _ := decode.Marshal(s)
	return string(out)
}

// jsonValue converts a value to JSON text.
func jsonValue(v any) string {
	if isNil(v) {
		return "null"
	}
	v = deref(v)
	switch x := v.(type) {
	case []byte:
		if utf8.Valid(x) {
			return jsonString(string(x))
		}
		return jsonString(hexText(x))
	case time.Time:
		return jsonString(x.Format(time.RFC3339Nano))
	case bool:
		return strconv.FormatBool(x)
	case float32:
		if f := float64(x); math.IsNaN(f) || math.IsInf(f, 0) {
			return jsonString(floatText(f, 32))
		}
		return floatText(float64(x), 32)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return jsonString(floatText(x, 64))
		}
		return floatText(x, 64)
	case string:
		return jsonString(x)
	case json.Marshaler:
		if out, err := decode.Marshal(x); err == nil {
			return string(out)
		}
	}
	if s, ok := scalarText(v); ok {
		return s
	}
	if _, ok := v.(fmt.Stringer); !ok && isCollection(v) {
		if out, err := decode.Marshal(v); err == nil {
			return string(out)
		}
	}
	return jsonString(text(v))
}
