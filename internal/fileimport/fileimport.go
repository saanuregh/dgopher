// Package fileimport reads the rows of a data file to import into a
// table: CSV, JSON and Parquet as DuckDB reads them, with the types it
// finds, and Excel workbooks and XML, which it loads into DuckDB first.
package fileimport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"dgopher/internal/cloudstorage"
	"dgopher/internal/db"
	"dgopher/internal/export"
)

// Format is a kind of file an import reads.
type Format string

const (
	CSV     Format = "csv"
	JSON    Format = "json"
	Parquet Format = "parquet"
	Excel   Format = "xlsx"
	XML     Format = "xml"
)

// Extensions are the file extensions of the formats, for a file chooser.
var Extensions = []string{"csv", "tsv", "txt", "json", "jsonl", "ndjson", "ldjson", "jsonlines", "parquet", "xlsx", "xml", "gz", "zst"}

// FormatOf is the format of a file by its extension; for a gzip or zstd
// copy, by the extension before .gz or .zst. A URL's query string is not
// part of its name.
func FormatOf(path string) (Format, bool) {
	name := strings.ToLower(Name(path))
	// DuckDB reads gzip and zstd copies of CSV and JSON files as they are.
	ext := filepath.Ext(name)
	compressed := ext == ".gz" || ext == ".zst"
	if compressed {
		name = strings.TrimSuffix(name, ext)
	}
	var format Format
	switch filepath.Ext(name) {
	case ".csv", ".tsv", ".txt":
		format = CSV
	case ".json", ".jsonl", ".ndjson", ".ldjson", ".jsonlines":
		format = JSON
	case ".parquet":
		format = Parquet
	case ".xlsx":
		format = Excel
	case ".xml":
		format = XML
	}
	if format == "" || compressed && format != CSV && format != JSON {
		return "", false
	}
	return format, true
}

// Reader is the DuckDB function that reads a file of the format in place,
// "" for a format DuckDB does not read.
func (f Format) Reader() string {
	switch f {
	case CSV:
		return "read_csv"
	case JSON:
		return "read_json"
	case Parquet:
		return "read_parquet"
	}
	return ""
}

// EscapeGlob is a path DuckDB reads as the one file it names: DuckDB
// reads [, * and ? as a pattern of many files, and [x] as x. Outside
// Windows a backslash escapes in a pattern and no escape keeps one, so a
// path holding one stays as it is, which DuckDB reads when it matches no
// other file.
func EscapeGlob(path string) string {
	if runtime.GOOS != "windows" && strings.Contains(path, `\`) {
		return path
	}
	return strings.NewReplacer("[", "[[]", "*", "[*]", "?", "[?]").Replace(path)
}

// Name is a file's name: a URL's last path segment, without its query
// string, where pre-signed URLs carry their signature.
func Name(path string) string {
	if cloudstorage.IsURL(path) {
		return cloudstorage.DisplayName(path)
	}
	return filepath.Base(path)
}

func (f Format) Label() string {
	switch f {
	case CSV:
		return "CSV"
	case JSON:
		return "JSON"
	case Parquet:
		return "Parquet"
	case Excel:
		return "Excel workbook"
	case XML:
		return "XML"
	}
	return string(f)
}

// Header says whether the first row of a CSV file or a sheet names the
// columns.
type Header int

const (
	HeaderDetect Header = iota
	HeaderFirstRow
	HeaderNone
)

// Options say how to read a file; their zero value finds out what it can.
type Options struct {
	// Delimiter separates a CSV file's values, 0 to detect it.
	Delimiter rune
	Header    Header
	// AllText reads every column as text, as a file of mixed types needs.
	AllText bool
	// Sheet is the sheet of a workbook to read, "" for the first.
	Sheet string
	// Rows is the element of an XML file each of which is a row, as a
	// path from the root such as "orders/order"; "" for the most repeated.
	Rows string
	// Cloud is what a URL is read with, nil for local files alone.
	Cloud *db.CloudAccess
}

// Column is a column of a file, with the type DuckDB reads it as.
type Column struct {
	Name, Type string
}

// File is a data file open for an import.
type File struct {
	Path    string
	Format  Format
	Columns []Column
	// Delimiter and HasHeader are how a CSV file was read, as given or as
	// detected.
	Delimiter rune
	HasHeader bool
	// Sheets are a workbook's sheets, and Sheet the one read.
	Sheets []string
	Sheet  string
	// Rows is the element of an XML file read as rows.
	Rows string

	db   *sql.DB
	link string // a link to Path without glob characters, to remove
}

// Open reads what a file holds: its columns, and how to read its rows.
// A URL, as s3://, is read by DuckDB with opt.Cloud; a URL's glob
// characters are DuckDB's pattern, as typed.
func Open(ctx context.Context, path string, opt Options) (file *File, err error) {
	var f *File
	defer func() {
		if p := recover(); p != nil {
			if f != nil {
				f.Close()
			}
			file, err = nil, fmt.Errorf("%s could not be read: %v", Name(path), p)
		}
	}()
	format, ok := FormatOf(path)
	if !ok {
		return nil, fmt.Errorf("%s: DGopher imports CSV, JSON, Parquet, Excel and XML files", Name(path))
	}
	url := cloudstorage.IsURL(path)
	switch {
	case url && format.Reader() == "":
		// Excel and XML are read in Go, from local files.
		return nil, fmt.Errorf("%s: DGopher imports CSV, JSON and Parquet files from a URL", Name(path))
	case !url:
		if _, err := os.Stat(path); err != nil {
			return nil, err
		}
	}
	sqldb, err := db.OpenScratchDuckDB(opt.Cloud)
	if err != nil {
		return nil, err
	}
	// One connection, for the source view to stay where it was made.
	sqldb.SetMaxOpenConns(1)
	f = &File{Path: path, Format: format, db: sqldb}
	if err := f.load(ctx, opt); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (f *File) load(ctx context.Context, opt Options) error {
	switch f.Format {
	case Excel:
		return f.loadExcel(ctx, opt)
	case XML:
		return f.loadXML(ctx, opt)
	}
	path, err := f.readablePath()
	if err != nil {
		return err
	}
	lit := quoteString(path)
	reader := f.Format.Reader()
	var from string
	// with is the source read with one more option, for a CSV or JSON
	// file, whose types DuckDB guesses.
	var with func(option string) string
	switch f.Format {
	case CSV:
		args, err := f.csvArgs(ctx, lit, opt)
		if err != nil {
			return err
		}
		from = reader + "(" + strings.Join(args, ", ") + ")"
		with = func(option string) string {
			return reader + "(" + strings.Join(append(slices.Clip(args), option), ", ") + ")"
		}
	case JSON:
		from = reader + "(" + lit + ", format = 'auto')"
		with = func(option string) string { return reader + "(" + lit + ", format = 'auto', " + option + ")" }
	case Parquet:
		from = reader + "(" + lit + ")"
	}
	cols, err := describe(ctx, f.db, "SELECT * FROM "+from)
	if err != nil {
		return err
	}
	if with != nil && !opt.AllText {
		if from, err = f.keepWideIntegers(ctx, f.Format, cols, from, with); err != nil {
			return err
		}
	}
	if len(cols) > export.ExcelMaxColumns {
		return fmt.Errorf("%s has %d columns; an import takes at most %d", Name(f.Path), len(cols), export.ExcelMaxColumns)
	}
	// Nested values, as a JSON object in a column, go as JSON text; exact
	// numbers, which the driver would read as floats, as their digits.
	sel := make([]string, len(cols))
	for i, c := range cols {
		sel[i] = quoteIdent(c.Name)
		switch {
		case nested(c.Type):
			sel[i] = "to_json(" + quoteIdent(c.Name) + ")::VARCHAR AS " + quoteIdent(c.Name)
			cols[i].Type = "JSON"
		case exact(c.Type):
			sel[i] = quoteIdent(c.Name) + "::VARCHAR AS " + quoteIdent(c.Name)
		}
	}
	if _, err := f.db.ExecContext(ctx, "CREATE VIEW src AS SELECT "+strings.Join(sel, ", ")+" FROM "+from); err != nil {
		return err
	}
	f.Columns = cols
	return nil
}

// readablePath is the file's path as DuckDB reads it: DuckDB takes *, ?
// and [ for patterns of many files, so a name holding one is read through
// a link without them. A URL is read as it is, its pattern DuckDB's.
func (f *File) readablePath() (string, error) {
	if cloudstorage.IsURL(f.Path) || !strings.ContainsAny(f.Path, "*?[") {
		return f.Path, nil
	}
	abs, err := filepath.Abs(f.Path)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "dgopher-import-")
	if err != nil {
		return "", err
	}
	link := filepath.Join(dir, "file"+strings.ToLower(filepath.Ext(f.Path)))
	if err := os.Symlink(abs, link); err != nil {
		os.RemoveAll(dir)
		return "", err
	}
	f.link = dir
	return link, nil
}

// keepWideIntegers reads as text a column DuckDB guessed DOUBLE that holds
// an integer past 64 bits, whose digits a DOUBLE would round. It returns
// the source to read, and sets those columns' type to VARCHAR.
func (f *File) keepWideIntegers(ctx context.Context, format Format, cols []Column, from string, with func(string) string) (string, error) {
	var doubles []int
	for i, c := range cols {
		if c.Type == "DOUBLE" || c.Type == "FLOAT" {
			doubles = append(doubles, i)
		}
	}
	if len(doubles) == 0 {
		return from, nil
	}
	types := func(text func(i int) bool) string {
		parts := make([]string, len(cols))
		for i, c := range cols {
			t := c.Type
			if text(i) {
				t = "VARCHAR"
			}
			parts[i] = quoteString(c.Name) + ": " + quoteString(t)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	textual := with("all_varchar = true")
	if format == JSON {
		textual = with("columns = " + types(func(int) bool { return true }))
	}
	sel := make([]string, len(doubles))
	for k, i := range doubles {
		col := quoteIdent(cols[i].Name)
		sel[k] = "count(*) FILTER (WHERE regexp_full_match(trim(" + col + "), '[+-]?[0-9]+') AND TRY_CAST(" + col + " AS BIGINT) IS NULL)"
	}
	counts := make([]int64, len(sel))
	ptrs := make([]any, len(sel))
	for i := range counts {
		ptrs[i] = &counts[i]
	}
	if err := f.db.QueryRowContext(ctx, "SELECT "+strings.Join(sel, ", ")+" FROM "+textual).Scan(ptrs...); err != nil {
		return "", err
	}
	wide := map[int]bool{}
	for k, i := range doubles {
		if counts[k] > 0 {
			wide[i] = true
		}
	}
	if len(wide) == 0 {
		return from, nil
	}
	var out string
	if format == JSON {
		out = with("columns = " + types(func(i int) bool { return wide[i] }))
	} else {
		var parts []string
		for i := range wide {
			parts = append(parts, quoteString(cols[i].Name)+": 'VARCHAR'")
		}
		slices.Sort(parts)
		out = with("types = {" + strings.Join(parts, ", ") + "}")
	}
	for i := range wide {
		cols[i].Type = "VARCHAR"
	}
	return out, nil
}

// csvArgs are the arguments of read_csv for a CSV file read as given,
// finding out what is not: its delimiter and whether its first row names
// the columns.
func (f *File) csvArgs(ctx context.Context, lit string, opt Options) ([]string, error) {
	var delim string
	var header bool
	err := f.db.QueryRowContext(ctx, "SELECT Delimiter, HasHeader FROM sniff_csv("+lit+")").Scan(&delim, &header)
	if err != nil {
		return nil, fmt.Errorf("reading %s as CSV: %w", Name(f.Path), err)
	}
	f.Delimiter, f.HasHeader = []rune(delim + ",")[0], header
	if opt.Delimiter != 0 {
		f.Delimiter = opt.Delimiter
	}
	switch opt.Header {
	case HeaderFirstRow:
		f.HasHeader = true
	case HeaderNone:
		f.HasHeader = false
	}
	args := []string{lit, "delim = " + quoteString(string(f.Delimiter)), fmt.Sprintf("header = %v", f.HasHeader)}
	if opt.AllText {
		args = append(args, "all_varchar = true")
	}
	return args, nil
}

// Close forgets the file.
func (f *File) Close() error {
	if f.link != "" {
		os.RemoveAll(f.link)
	}
	return f.db.Close()
}

// Count counts the rows of the file.
func (f *File) Count(ctx context.Context) (int64, error) {
	var n int64
	err := f.db.QueryRowContext(ctx, "SELECT count(*) FROM src").Scan(&n)
	return n, err
}

// Preview reads the first n rows.
func (f *File) Preview(ctx context.Context, n int) ([][]any, error) {
	var out [][]any
	err := f.query(ctx, fmt.Sprintf("SELECT * FROM src LIMIT %d", n), func(row []any) error {
		out = append(out, row)
		return nil
	})
	return out, err
}

// Read hands every row to each, batch rows at a time, and returns how
// many there were.
func (f *File) Read(ctx context.Context, batch int, each func(rows [][]any) error) (n int64, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%s could not be read: %v", Name(f.Path), p)
		}
	}()
	rows := make([][]any, 0, batch)
	err = f.query(ctx, "SELECT * FROM src", func(row []any) error {
		rows = append(rows, row)
		if len(rows) < batch {
			return nil
		}
		n += int64(len(rows))
		err := each(rows)
		rows = make([][]any, 0, batch)
		return err
	})
	if err == nil && len(rows) > 0 {
		n += int64(len(rows))
		err = each(rows)
	}
	return n, err
}

func (f *File) query(ctx context.Context, q string, each func([]any) error) error {
	rows, err := f.db.QueryContext(ctx, q)
	if err != nil {
		return err
	}
	defer rows.Close()
	n := len(f.Columns)
	for rows.Next() {
		vals := make([]any, n)
		ptrs := make([]any, n)
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		if err := each(vals); err != nil {
			return err
		}
	}
	return rows.Err()
}

// describe returns the columns of a query, as DuckDB types them.
func describe(ctx context.Context, d *sql.DB, q string) ([]Column, error) {
	rows, err := d.QueryContext(ctx, "DESCRIBE "+q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []Column
	for rows.Next() {
		var c Column
		var null, key, def, extra sql.NullString
		if err := rows.Scan(&c.Name, &c.Type, &null, &key, &def, &extra); err != nil {
			return nil, err
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(cols) == 0 {
		return nil, errors.New("the file has no columns")
	}
	return cols, nil
}

// nested reports whether a DuckDB type holds other values: a struct, a
// map, a list or an array.
func nested(t string) bool {
	return strings.HasPrefix(t, "STRUCT") || strings.HasPrefix(t, "MAP") || strings.HasSuffix(t, "]") || strings.HasPrefix(t, "UNION")
}

// exact reports whether a DuckDB type holds numbers a float64 would
// round: decimals, and integers past 64 bits (BIGNUM past 128, in a CSV).
func exact(t string) bool {
	return strings.HasPrefix(t, "DECIMAL") || t == "HUGEINT" || t == "UHUGEINT" || t == "UBIGINT" || t == "BIGNUM"
}

func quoteString(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

var quoteIdent = db.DialectOf(db.DuckDB).Quote
