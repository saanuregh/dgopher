package query

import (
	"fmt"
	"syscall"
	"testing"

	"dgopher/internal/db"
)

// A statement that fails because the connection failed shows the hint of
// its class under the message; one stopped by the statement timeout does
// not take the connect timeout's hint.
func TestErrorPanelShowsConnectionHint(t *testing.T) {
	t.Parallel()
	_, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1000, 700, "SELECT * FROM nowhere")
	runWith(t, tt, q, "SELECT", RunStatement)
	if len(q.results) != 1 || q.results[0].err == "" {
		t.Fatalf("ran %+v", q.results)
	}
	refused := fmt.Errorf("read: %w", syscall.ECONNREFUSED)
	hint := db.ProblemRefused.Hint()
	q.results[0].errHint = runErrorHint(refused, false)
	q.bumpResults()
	tt.Frame()
	if !tt.HasText(hint) {
		t.Fatalf("no hint %q: %q", hint, tt.Texts())
	}
	if got := runErrorHint(refused, true); got != "" {
		t.Errorf("a statement timeout got the hint %q", got)
	}
	if got := runErrorHint(fmt.Errorf("no such table: nowhere"), false); got != "" {
		t.Errorf("an unknown error got the hint %q", got)
	}
}

// The error panel's "Allow Cloud Access…" button disappears reactively once
// cloud access is enabled for the DuckDB file.
func TestErrorPanelCloudAccessReactive(t *testing.T) {
	t.Parallel()
	a, tt, _, q := openEditor(t, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"}, 1000, 700, "SELECT 1")
	a.cloudAccessFile = "/tmp/lake.duckdb"
	a.cloudAccessOn = false
	q.results = []*result{{
		sql:      "SELECT * FROM 's3://bucket/a.parquet'",
		err:      "S3FileSystem has been disabled by configuration",
		cloudOff: "S3",
	}}
	q.resultIdx = 0
	q.bumpResults()
	q.showResults()
	tt.Frame()
	tt.Frame()
	if _, ok := tt.AccessNamed("Allow Cloud Access…"); !ok {
		t.Fatalf("missing Allow Cloud Access button: %q", tt.Texts())
	}

	// Enabling cloud access and notifying settings updates the mounted error panel.
	a.cloudAccessOn = true
	a.SaveSettings()
	tt.Frame()
	tt.Frame()
	if _, ok := tt.AccessNamed("Allow Cloud Access…"); ok {
		t.Fatalf("Allow Cloud Access button stayed stale after enabling cloud access: %q", tt.Texts())
	}
}
