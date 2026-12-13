package export

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"dgopher/internal/db"
	"dgopher/internal/lists"
)

// ---- CSV / TSV ----

type delimitedWriter struct {
	baseWriter
	csv *csv.Writer
	tsv bool
	// custom CSV quoting, used when encoding/csv cannot express the options
	custom      bool
	delim       string
	quote       string
	quoteAlways bool
}

func (d *delimitedWriter) configureCSV() error {
	delim, quote := d.opt.Delimiter, d.opt.QuoteChar
	if delim == 0 {
		delim = ','
	}
	if quote == 0 {
		quote = '"'
	}
	if delim == quote || delim == '\r' || delim == '\n' || quote == '\r' || quote == '\n' || !utf8.ValidRune(delim) || !utf8.ValidRune(quote) {
		return fmt.Errorf("export: invalid CSV delimiter %q or quote %q", delim, quote)
	}
	if quote == '"' && !d.opt.QuoteAlways {
		d.csv = csv.NewWriter(d.out)
		d.csv.Comma = delim
		return nil
	}
	d.custom, d.delim, d.quote, d.quoteAlways = true, string(delim), string(quote), d.opt.QuoteAlways
	return nil
}

func (d *delimitedWriter) customField(f string) string {
	needs := d.quoteAlways || strings.Contains(f, d.delim) || strings.Contains(f, d.quote) || strings.ContainsAny(f, "\r\n") ||
		(f != "" && (f[0] == ' ' || f[0] == '\t'))
	if !needs {
		return f
	}
	return d.quote + strings.ReplaceAll(f, d.quote, d.quote+d.quote) + d.quote
}

var tsvEscaper = strings.NewReplacer(`\`, `\\`, "\t", `\t`, "\n", `\n`, "\r", `\r`)

func (d *delimitedWriter) writeFields(fields []string) error {
	if d.csv != nil {
		return d.csv.Write(fields)
	}
	if d.custom {
		for i, f := range fields {
			if i > 0 {
				d.put(d.delim)
			}
			d.put(d.customField(f))
		}
		d.put("\n")
		return d.err
	}
	for i, f := range fields {
		if i > 0 {
			d.put("\t")
		}
		d.put(tsvEscaper.Replace(f))
	}
	d.put("\n")
	return d.err
}

func (d *delimitedWriter) Write(row []any) error {
	if err := d.checkRow(row); err != nil {
		return err
	}
	fields := make([]string, len(row))
	for i, v := range row {
		if isNil(v) {
			fields[i] = d.opt.NullText
		} else {
			fields[i] = text(v)
			if d.opt.FormulaGuard && isText(v) {
				fields[i] = guardFormula(fields[i])
			}
		}
	}
	return d.writeFields(fields)
}

// isText reports whether a value is text, which alone the formula guard
// changes: a negative number stays a number.
func isText(v any) bool {
	switch t := deref(v).(type) {
	case string:
		return true
	case []byte:
		return utf8.Valid(t)
	}
	return false
}

func guardFormula(s string) string {
	if startsFormula(s) {
		return "'" + s
	}
	return s
}

func startsFormula(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return s != "" && strings.ContainsRune("=+-@\t\r\n＝＋－＠", r)
}

func (d *delimitedWriter) Close() error {
	if d.csv != nil {
		d.csv.Flush()
		if err := d.csv.Error(); err != nil {
			return err
		}
	}
	return d.finish()
}

// ---- JSON ----

type jsonWriter struct {
	baseWriter
	lines bool
	keys  []string
	rows  int
}

func uniqueKeys(columns []string) []string {
	return lists.Map(lists.UniqueNames(columns, false), jsonString)
}

func (j *jsonWriter) Write(row []any) error {
	if err := j.checkRow(row); err != nil {
		return err
	}
	if !j.lines {
		if j.rows == 0 {
			j.put("[\n")
		} else {
			j.put(",\n")
		}
	}
	j.put("{")
	for i, v := range row {
		if i > 0 {
			j.put(",")
		}
		j.put(j.keys[i])
		j.put(":")
		j.put(jsonValue(v))
	}
	j.put("}")
	if j.lines {
		j.put("\n")
	}
	j.rows++
	return j.err
}

func (j *jsonWriter) Close() error {
	if !j.lines {
		if j.rows == 0 {
			j.put("[]\n")
		} else {
			j.put("\n]\n")
		}
	}
	return j.finish()
}

// ---- SQL ----

type sqlWriter struct {
	baseWriter
	prefix  string
	inBatch int
}

func newSQLWriter(base baseWriter) *sqlWriter {
	quote := base.opt.Quote
	if quote == nil {
		quote = quoteDuckIdent
	}
	name := cmp.Or(base.opt.Table, "exported")
	table := quote(name)
	if base.opt.Schema != "" {
		table = quote(base.opt.Schema) + "." + table
	}
	cols := lists.Map(base.columns, quote)
	return &sqlWriter{baseWriter: base, prefix: "INSERT INTO " + table + " (" + strings.Join(cols, ", ") + ") VALUES"}
}

func sqlLiteral(v any, e db.Engine) string {
	if isNil(v) {
		return "NULL"
	}
	if _, ok := db.SQL(e); !ok {
		// Standard SQL has no escape for NUL; SQLite, whose literals are
		// otherwise standard, joins it in with char(0).
		e = db.SQLite
	}
	v = deref(v)
	switch x := v.(type) {
	case []byte:
		// The cursor turns text columns into strings, so bytes come from a
		// binary column, or are not UTF-8: as text they would load as other
		// bytes, since PostgreSQL reads '\x41' into a bytea as "A".
		return db.Literal(e, x)
	case bool:
		if x {
			return "TRUE"
		}
		return "FALSE"
	case float32:
		if f := float64(x); math.IsNaN(f) || math.IsInf(f, 0) {
			return db.Literal(e, floatText(f, 32))
		}
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return db.Literal(e, floatText(x, 64))
		}
	case string, time.Time:
		return db.Literal(e, text(x))
	}
	if s, ok := scalarText(v); ok {
		return s
	}
	return db.Literal(e, text(v))
}

func (s *sqlWriter) Write(row []any) error {
	if err := s.checkRow(row); err != nil {
		return err
	}
	multi := s.opt.RowsPerInsert > 1
	switch {
	case !multi:
		s.put(s.prefix + " (")
	case s.inBatch == 0:
		s.put(s.prefix + "\n  (")
	default:
		s.put(",\n  (")
	}
	for i, v := range row {
		if i > 0 {
			s.put(", ")
		}
		s.put(sqlLiteral(v, s.opt.Engine))
	}
	s.put(")")
	s.inBatch++
	if !multi || s.inBatch == s.opt.RowsPerInsert {
		s.put(";\n")
		s.inBatch = 0
	}
	return s.err
}

func (s *sqlWriter) Close() error {
	if s.inBatch > 0 {
		s.put(";\n")
	}
	return s.finish()
}

// ---- Markdown ----

type markdownWriter struct{ baseWriter }

var markdownEscaper = strings.NewReplacer(`\`, `\\`, "&", "&amp;", "<", "&lt;", `|`, `\|`, "\r\n", "<br>", "\n", "<br>", "\r", "<br>")

func (m *markdownWriter) line(cells []string) {
	m.put("|")
	for _, c := range cells {
		m.put(" " + markdownEscaper.Replace(c) + " |")
	}
	m.put("\n")
}

func (m *markdownWriter) writeHeader() {
	m.line(m.columns)
	m.put("|")
	for range m.columns {
		m.put(" --- |")
	}
	m.put("\n")
}

func (m *markdownWriter) Write(row []any) error {
	if err := m.checkRow(row); err != nil {
		return err
	}
	cells := make([]string, len(row))
	for i, v := range row {
		if isNil(v) {
			cells[i] = m.opt.NullText
		} else {
			cells[i] = text(v)
		}
	}
	m.line(cells)
	return m.err
}

func (m *markdownWriter) Close() error { return m.finish() }
