package fileimport

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/duckdb/duckdb-go/v2"

	"dgopher/internal/lists"
)

// kind is what a column's cells hold, as a sheet is read.
type kind int

const (
	kindNone kind = 0
	kindInt  kind = 1 << iota
	kindFloat
	kindBool
	kindDate
	kindTime
	kindText
)

func kindOf(v any) kind {
	switch x := v.(type) {
	case nil:
		return kindNone
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return kindInt
		}
		return kindFloat
	case bool:
		return kindBool
	case time.Time:
		if x.Hour() == 0 && x.Minute() == 0 && x.Second() == 0 && x.Nanosecond() == 0 {
			return kindDate
		}
		return kindTime
	}
	return kindText
}

// duckType is the DuckDB type of a column whose cells hold kinds.
func duckType(kinds kind, allText bool) string {
	switch {
	case allText || kinds&kindText != 0:
		return "VARCHAR"
	case kinds == kindNone:
		return "VARCHAR"
	case kinds == kindInt:
		return "BIGINT"
	case kinds&^(kindInt|kindFloat) == 0:
		return "DOUBLE"
	case kinds == kindBool:
		return "BOOLEAN"
	case kinds == kindDate:
		return "DATE"
	case kinds&^(kindDate|kindTime) == 0:
		return "TIMESTAMP"
	}
	return "VARCHAR" // mixed: numbers beside dates or booleans
}

// cellText is a cell's value as text, for a column of text.
func cellText(v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case time.Time:
		if kindOf(x) == kindDate {
			return x.Format(time.DateOnly)
		}
		return x.Format("2006-01-02 15:04:05.999")
	}
	return v
}

// loadExcel reads a sheet into the table src: once to find its columns
// and their types, then to load its rows.
func (f *File) loadExcel(ctx context.Context, opt Options) error {
	wb, err := openWorkbook(ctx, f.Path)
	if err != nil {
		return err
	}
	defer wb.zip.Close()
	f.Sheets, f.Sheet = wb.sheets, wb.sheets[0]
	if opt.Sheet != "" {
		if _, ok := wb.parts[opt.Sheet]; !ok {
			return fmt.Errorf("the workbook has no sheet %q", opt.Sheet)
		}
		f.Sheet = opt.Sheet
	}
	var first []any
	var kinds []kind
	width, rows := 0, 0
	err = wb.sheetRows(ctx, f.Sheet, func(row []any) error {
		if rows == 0 {
			first = append([]any(nil), row...)
		}
		rows++
		width = max(width, len(row))
		for len(kinds) < len(row) {
			kinds = append(kinds, kindNone)
		}
		if rows > 1 || opt.Header == HeaderNone {
			for i, v := range row {
				kinds[i] |= kindOf(v)
			}
		}
		return ctx.Err()
	})
	if err != nil {
		return err
	}
	if width == 0 {
		return fmt.Errorf("the sheet %s is empty", f.Sheet)
	}
	f.HasHeader = opt.Header == HeaderFirstRow || opt.Header == HeaderDetect && namesColumns(first)
	if !f.HasHeader {
		// The first row is data, which the first pass left out.
		for i, v := range first {
			kinds[i] |= kindOf(v)
		}
	}
	for len(kinds) < width {
		kinds = append(kinds, kindNone)
	}
	names := make([]string, width)
	for i := range names {
		if f.HasHeader && i < len(first) && first[i] != nil {
			names[i] = strings.TrimSpace(fmt.Sprint(cellText(first[i])))
		}
	}
	f.Columns = make([]Column, width)
	for i, name := range uniqueNames(names) {
		f.Columns[i] = Column{Name: name, Type: duckType(kinds[i], opt.AllText)}
	}
	return f.createAndAppend(ctx, func(add func([]any) error) error {
		n := 0
		return wb.sheetRows(ctx, f.Sheet, func(row []any) error {
			if n++; n == 1 && f.HasHeader {
				return nil
			}
			vals := make([]any, width)
			for i := range vals {
				if i >= len(row) || row[i] == nil {
					continue
				}
				switch f.Columns[i].Type {
				case "VARCHAR":
					vals[i] = cellText(row[i])
				case "BIGINT":
					vals[i] = int64(row[i].(float64))
				default:
					vals[i] = row[i]
				}
			}
			return add(vals)
		})
	})
}

// namesColumns reports whether a first row reads as the columns' names:
// text in every cell, none twice.
func namesColumns(row []any) bool {
	seen := map[string]bool{}
	for _, v := range row {
		s, ok := v.(string)
		s = strings.TrimSpace(s)
		if !ok || s == "" || seen[s] {
			return false
		}
		seen[s] = true
	}
	return len(row) > 0
}

// uniqueNames names the columns without one column1, column2, …, and
// tells apart names given twice with a number.
func uniqueNames(names []string) []string {
	named := make([]string, len(names))
	for i, n := range names {
		if n == "" {
			n = fmt.Sprintf("column%d", i+1)
		}
		named[i] = n
	}
	return lists.UniqueNames(named, true)
}

// createAndAppend creates the table src of the file's columns, and
// appends the rows fill adds.
func (f *File) createAndAppend(ctx context.Context, fill func(add func([]any) error) error) error {
	defs := lists.Map(f.Columns, func(c Column) string { return quoteIdent(c.Name) + " " + c.Type })
	if _, err := f.db.ExecContext(ctx, "CREATE TABLE src ("+strings.Join(defs, ", ")+")"); err != nil {
		return err
	}
	conn, err := f.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(dc any) error {
		app, err := duckdb.NewAppenderFromConn(dc.(driver.Conn), "", "src")
		if err != nil {
			return err
		}
		err = fill(func(row []any) error {
			vals := lists.Map(row, func(v any) driver.Value { return v })
			if err := app.AppendRow(vals...); err != nil {
				return err
			}
			return ctx.Err()
		})
		return errors.Join(err, app.Close())
	})
}
