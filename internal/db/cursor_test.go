package db

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"testing"
)

type multiResultConnector struct {
	sets [][][]driver.Value
}

func (c multiResultConnector) Connect(context.Context) (driver.Conn, error) {
	return multiResultConn(c), nil
}

func (c multiResultConnector) Driver() driver.Driver { return nil }

type multiResultConn struct {
	sets [][][]driver.Value
}

func (multiResultConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (multiResultConn) Close() error                        { return nil }
func (multiResultConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c multiResultConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &multiResultRows{sets: c.sets}, nil
}

type multiResultRows struct {
	sets [][][]driver.Value
	set  int
	row  int
}

func (r *multiResultRows) Columns() []string { return []string{"val"} }
func (r *multiResultRows) Close() error      { return nil }

func (r *multiResultRows) Next(dest []driver.Value) error {
	if r.set >= len(r.sets) || r.row >= len(r.sets[r.set]) {
		return io.EOF
	}
	copy(dest, r.sets[r.set][r.row])
	r.row++
	return nil
}

func (r *multiResultRows) HasNextResultSet() bool {
	return r.set+1 < len(r.sets)
}

func (r *multiResultRows) NextResultSet() error {
	if r.set+1 >= len(r.sets) {
		return io.EOF
	}
	r.set++
	r.row = 0
	return nil
}

// ReadAll keeps bytesAreBinary on result sets after the first so valid
// UTF-8 []byte values stay []byte rather than turning into strings.
func TestCursorReadAllPreservesBytesAreBinary(t *testing.T) {
	sqlDB := sql.OpenDB(multiResultConnector{
		sets: [][][]driver.Value{
			{{[]byte("first")}},
			{{[]byte("second")}},
		},
	})
	defer sqlDB.Close()

	rows, err := sqlDB.QueryContext(context.Background(), "SELECT 1; SELECT 2")
	if err != nil {
		t.Fatal(err)
	}
	cur, err := newCursor(rows, &cancelWatch{}, true)
	if err != nil {
		t.Fatal(err)
	}
	more, err := cur.ReadAll(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(more) != 1 {
		t.Fatalf("got %d following result sets, want 1", len(more))
	}

	firstRows, err := cur.Fetch(10)
	if err != nil || len(firstRows) != 1 {
		t.Fatalf("first Fetch: rows=%v err=%v", firstRows, err)
	}
	if b, ok := firstRows[0][0].([]byte); !ok || !bytes.Equal(b, []byte("first")) {
		t.Fatalf("first result value = %T(%v), want []byte(first)", firstRows[0][0], firstRows[0][0])
	}

	secondRows, err := more[0].Fetch(10)
	if err != nil || len(secondRows) != 1 {
		t.Fatalf("second Fetch: rows=%v err=%v", secondRows, err)
	}
	if b, ok := secondRows[0][0].([]byte); !ok || !bytes.Equal(b, []byte("second")) {
		t.Fatalf("second result value = %T(%v), want []byte(second)", secondRows[0][0], secondRows[0][0])
	}
}
