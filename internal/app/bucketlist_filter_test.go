package app

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"dgopher/internal/db"
)

// A filter's listing keeps the files at the folder's level though a
// matching subfolder holds more than the cap.
func TestFilterListingKeepsLevelFiles(t *testing.T) {
	old := listCap
	listCap = 3
	t.Cleanup(func() { listCap = old })
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		if err := os.WriteFile(filepath.Join(dir, "a", fmt.Sprintf("%02d.csv", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.csv"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	// Buckets name objects with '/'; DuckDB lists local files on Windows
	// with '\'.
	prefix := filepath.ToSlash(dir) + "/"
	files, err := db.GlobObjects(context.Background(), d, prefix, "a", listCap, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range files {
		files[i] = filepath.ToSlash(files[i])
	}
	page := groupObjects(prefix, files)
	var got []string
	for _, e := range page.entries {
		got = append(got, e.url[len(prefix):])
	}
	if len(got) != 2 || got[0] != "a/" || got[1] != "a.csv" || !page.capped {
		t.Fatalf("entries %q, capped %v", got, page.capped)
	}
}
