package s3server_test

import (
	"database/sql"
	"testing"

	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/s3server"

	_ "github.com/duckdb/duckdb-go/v2"
)

// DuckDB reads a file written into a bucket's folder through the server.
func TestDuckDBReadsABucket(t *testing.T) {
	s := s3server.Start(t)
	duckhome.Isolate(t, "httpfs")
	s.Bucket(t, "lake")
	d, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SetMaxOpenConns(1)
	if _, err := d.Exec("COPY (SELECT range AS id FROM range(42)) TO '" + s.Path(t, "lake", "2026/a.parquet") + "'"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(s.SecretSQL("test")); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.QueryRow("SELECT count(*) FROM 's3://lake/2026/*.parquet'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 42 {
		t.Fatalf("rows = %d, want 42", n)
	}
}
