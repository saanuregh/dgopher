package fileimport

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/s3server"
)

// A URL is read by DuckDB as it is: no stat of a local file of that name,
// and no link for its glob characters.
func TestOpenURLNeitherStatsNorLinks(t *testing.T) {
	duckhome.Isolate(t)
	_, err := Open(context.Background(), "s3://lake/orders[1].csv?X-Amz-Signature=x", Options{})
	if err == nil {
		t.Fatal("read a bucket without access")
	}
	if errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "dgopher-import-") {
		t.Fatalf("treated as a local file: %v", err)
	}
	if _, err := Open(context.Background(), "https://example.org/book.xlsx", Options{}); err == nil || !strings.Contains(err.Error(), "from a URL") {
		t.Fatalf("an Excel URL: %v", err)
	}
}

// With the cloud access given, a bucket's file is read, its glob
// characters passed to DuckDB as a pattern.
func TestOpenURLReadsBucket(t *testing.T) {
	s := s3server.Start(t)
	s.Bucket(t, "lake")
	duckhome.Isolate(t, "httpfs")
	scratch, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scratch.Exec("COPY (SELECT 1 AS id, 'a' AS name) TO " + db.Literal(db.DuckDB, s.Path(t, "lake", "orders1.parquet"))); err != nil {
		t.Fatal(err)
	}
	scratch.Close()
	f, err := Open(context.Background(), "s3://lake/orders[1].parquet", Options{Cloud: &db.CloudAccess{Allowed: true, Secrets: []string{s.SecretSQL("lake")}}})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if want := []Column{{"id", "INTEGER"}, {"name", "VARCHAR"}}; !reflect.DeepEqual(f.Columns, want) || f.link != "" {
		t.Fatalf("columns %+v, link %q", f.Columns, f.link)
	}
}
