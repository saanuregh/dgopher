package db

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// CopyMode is what a copy does with a table the target has.
type CopyMode int

const (
	CopyCreate  CopyMode = iota // makes it; one there already stops the copy
	CopyAppend                  // adds the rows to it, making it if it is not there
	CopyReplace                 // deletes its rows first
)

// EmptyTable is the statement a copy that replaces a table's rows runs
// first: TRUNCATE where the engine empties a table so, else DELETE.
func EmptyTable(d Dialect, e Engine, schema, table string) string {
	if r, ok := SQL(e); ok && r.TruncateToEmpty() {
		return "TRUNCATE TABLE " + QualifiedName(d, schema, table)
	}
	return "DELETE FROM " + QualifiedName(d, schema, table)
}

// TableCopy is a table copied, with its rows, from a schema of one
// database into a schema of another, of the same engine or another. The
// engines are the connections', whose rules the copy follows: they are
// passed apart from the pools so tests can run other engines' rules on
// SQLite.
type TableCopy struct {
	From       *DB
	FromEngine Engine
	FromSchema string
	To         *DB
	ToEngine   Engine
	ToSchema   string
	Table      string
	Mode       CopyMode
	Progress   func(int64)
}

// CopyTable copies a table's rows into the target's schema, making the
// table there first when it is not. The rows are read on a session of the
// source's own, and written by write, as WriteRows writes them. recordRead
// is called with the read once it ends, after what write recorded.
func CopyTable(ctx context.Context, c TableCopy, recordRead func(sql string, rows int64, took time.Duration, err error),
	write func(ctx context.Context, plan WritePlan, rows RowSource) (int64, error)) (int64, error) {
	src, dst, fromSchema, toSchema, table := c.From, c.To, c.FromSchema, c.ToSchema, c.Table
	srcCols, err := src.Dialect.Columns(ctx, src.Catalog(), fromSchema, table)
	if err != nil {
		return 0, err
	}
	objs, err := dst.Dialect.Objects(ctx, dst.Catalog(), toSchema)
	if err != nil {
		return 0, err
	}
	exists := slices.ContainsFunc(objs, func(o Object) bool { return o.Name == table })
	if exists && c.Mode == CopyCreate {
		return 0, fmt.Errorf("%s is in %s already: append to it, or replace its rows", table, toSchema)
	}
	design := CopyDesign(c.FromEngine, srcCols, c.ToEngine, toSchema, table)
	dstCols := make([]Column, len(design.Columns))
	for i, col := range design.Columns {
		dstCols[i] = Column{Name: col.Name, Type: col.Type, Nullable: col.Nullable, PrimaryKey: col.PrimaryKey}
	}
	var create, empty string
	if exists {
		// Into the columns the table has of the same names.
		have, err := dst.Dialect.Columns(ctx, dst.Catalog(), toSchema, table)
		if err != nil {
			return 0, err
		}
		var keep []Column
		var keepSrc []Column
		for i, col := range srcCols {
			if j := slices.IndexFunc(have, func(h Column) bool { return strings.EqualFold(h.Name, col.Name) }); j >= 0 {
				keep, keepSrc = append(keep, have[j]), append(keepSrc, srcCols[i])
			}
		}
		if len(keep) == 0 {
			return 0, fmt.Errorf("%s in %s has none of the columns of the table copied", table, toSchema)
		}
		dstCols, srcCols = keep, keepSrc
		if c.Mode == CopyReplace {
			empty = EmptyTable(dst.Dialect, c.ToEngine, toSchema, table)
		}
	} else {
		ch, err := NewTableChange(dst.Dialect, design)
		if err != nil {
			return 0, err
		}
		create = ch.Statements()[0]
	}
	sess, err := src.Session(ctx)
	if err != nil {
		return 0, err
	}
	defer sess.Close()
	names := make([]string, len(srcCols))
	canonical := make([]string, len(srcCols))
	for i, col := range srcCols {
		names[i] = src.Dialect.Quote(col.Name)
		canonical[i] = CanonicalType(c.FromEngine, col.Type)
	}
	selectRows := "SELECT " + strings.Join(names, ", ") + " FROM " + QualifiedName(src.Dialect, fromSchema, table)
	started := time.Now()
	rowsRead := int64(-1)
	cursor, readErr := sess.Query(ctx, selectRows)
	defer func() {
		recordRead(selectRows, rowsRead, time.Since(started), readErr)
	}()
	if readErr != nil {
		return 0, readErr
	}
	defer cursor.Close()
	rowsRead = 0
	target := &EditTarget{Dialect: dst.Dialect, Schema: toSchema, Table: table, Columns: dstCols}
	toEngine := c.ToEngine
	plan := WritePlan{Engine: toEngine, Target: target, Columns: dstCols, Create: create, Empty: empty, Verb: "copied", Progress: c.Progress}
	return write(ctx, plan, func(ctx context.Context, batch int, emit func([][]any) error) error {
		for {
			rows, err := cursor.Fetch(batch)
			if err != nil {
				readErr = err
				return err
			}
			if len(rows) == 0 {
				if cursor.Truncated() {
					readErr = errors.New("the source keeps one connection, whose rows are read ahead up to a limit: copy in parts")
					return readErr
				}
				return nil
			}
			rowsRead += int64(len(rows))
			for _, row := range rows {
				for i, v := range row {
					row[i] = InsertValue(toEngine, v, canonical[i])
				}
			}
			if err := emit(rows); err != nil {
				return err
			}
		}
	})
}
