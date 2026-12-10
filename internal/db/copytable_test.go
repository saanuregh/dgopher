package db

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

// copyBetween copies table t of one in-memory SQLite database into
// another, and returns what the read and the write recorded, in order.
func copyBetween(t *testing.T, src, dst *DB, mode CopyMode) (int64, []string, error) {
	t.Helper()
	var recorded []string
	c := TableCopy{From: src, FromEngine: SQLite, FromSchema: "main", To: dst, ToEngine: SQLite, ToSchema: "main", Table: "t", Mode: mode, Progress: func(int64) {}}
	n, err := CopyTable(context.Background(), c,
		func(sql string, rows int64, _ time.Duration, err error) {
			recorded = append(recorded, fmt.Sprintf("read %s (%d rows)", sql, rows))
		},
		func(ctx context.Context, plan WritePlan, rows RowSource) (int64, error) {
			sess, err := dst.Session(ctx)
			if err != nil {
				return 0, err
			}
			defer sess.Close()
			return WriteRows(ctx, sess, plan, rows, func(sql string, _ time.Duration, _ error) {
				recorded = append(recorded, "write "+sql)
			})
		})
	return n, recorded, err
}

// A copy makes the table on the target, writes the rows read from the
// source, and records the read after what the write recorded.
func TestCopyTableCreatesAndRecordsInOrder(t *testing.T) {
	src, dst := memoryLite(t), memoryLite(t)
	if _, err := src.SQL.Exec(`CREATE TABLE t (a INTEGER, b TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := src.SQL.Exec(`INSERT INTO t VALUES (1, 'x'), (2, 'y')`); err != nil {
		t.Fatal(err)
	}
	n, recorded, err := copyBetween(t, src, dst, CopyCreate)
	if n != 2 || err != nil {
		t.Fatalf("copied %d: %v", n, err)
	}
	want := []string{`write CREATE TABLE "main"."t" (` + "\n" + `  "a" INTEGER,` + "\n" + `  "b" TEXT` + "\n)",
		`read SELECT "a", "b" FROM "main"."t" (2 rows)`}
	if !slices.Equal(recorded, want) {
		t.Fatalf("recorded %q, want %q", recorded, want)
	}
	var rows int
	dst.SQL.QueryRow(`SELECT count(*) FROM t`).Scan(&rows)
	if rows != 2 {
		t.Fatalf("%d rows on the target", rows)
	}
	// Again, into the table now there: stopped, or its rows replaced.
	if _, _, err := copyBetween(t, src, dst, CopyCreate); err == nil || err.Error() != "t is in main already: append to it, or replace its rows" {
		t.Fatalf("a copy onto a table there: %v", err)
	}
	n, recorded, err = copyBetween(t, src, dst, CopyReplace)
	if n != 2 || err != nil || recorded[0] != `write DELETE FROM "main"."t"` {
		t.Fatalf("a copy replacing the rows: %d %v %q", n, err, recorded)
	}
}
