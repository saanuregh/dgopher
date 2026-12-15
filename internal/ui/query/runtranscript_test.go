package query

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// tookPattern matches a duration as widgets.FormatDuration writes it.
var tookPattern = regexp.MustCompile(`\d+(?:\.\d+)?(?:µs|ms|s)\b`)

// purposeNames shortens the purposes a run's statements are audited with.
var purposeNames = map[string]string{
	"":                  "user",
	purposeManualCommit: "manual-commit",
	purposeExplain:      "explain",
	purposeScanCheck:    "scan-check",
	purposeCount:        "count",
}

// runTranscript is what a run left, as the audit log and the editor's
// Output have it: the audit events from the events-th and the messages
// from the messages-th, one per line, durations written as <took>.
func runTranscript(a *fakeQueryHost, q *Tab, events, messages int) string {
	var b strings.Builder
	for _, e := range a.Events[events:] {
		purpose, ok := purposeNames[e.Purpose]
		if !ok {
			purpose = e.Purpose
		}
		b.WriteString("audit " + e.Kind)
		if e.Kind == audit.KindStatement {
			b.WriteString(" " + purpose)
		}
		b.WriteString(": " + e.Statement)
		if e.Detail != "" {
			b.WriteString(" | " + e.Detail)
		}
		if e.Error != "" {
			b.WriteString(" ! " + e.Error)
		}
		b.WriteString("\n")
	}
	for _, m := range q.messages[messages:] {
		kind := "note"
		if m.err {
			kind = "error"
		}
		b.WriteString(kind + ": " + m.text)
		if m.detail != "" {
			b.WriteString(" | " + m.detail)
		}
		b.WriteString("\n")
	}
	return tookPattern.ReplaceAllString(b.String(), "<took>")
}

// wantTranscript fails the test unless the run left want.
func wantTranscript(t *testing.T, a *fakeQueryHost, q *Tab, events, messages int, want string) {
	t.Helper()
	if got := runTranscript(a, q, events, messages); got != want {
		t.Fatalf("the run left:\n%s\nwant:\n%s", got, want)
	}
}

// liteFile makes a SQLite file holding table t (id, a), with setup run
// in it.
func liteFile(t *testing.T, setup ...string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "t.sqlite")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(context.Background(), db.Config{Name: "s", Engine: db.SQLite, Database: file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, s := range append([]string{"CREATE TABLE t (id INTEGER PRIMARY KEY, a INTEGER)"}, setup...) {
		if _, err := d.SQL.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	return file
}

// liteEditor opens an editor on a SQLite file made by liteFile, of
// connection cfg with the file filled in.
func liteEditor(t *testing.T, cfg db.Config, text string, setup ...string) (*fakeQueryHost, *ui.Tester, *connection.Conn, *Tab, string) {
	t.Helper()
	file := liteFile(t, setup...)
	cfg.Engine, cfg.Database = db.SQLite, file
	if cfg.ID == "" {
		cfg.ID, cfg.Name = "lite", "lite"
	}
	a, tt, cn, q := openEditor(t, cfg, 1000, 700, text)
	testutil.WaitFor(t, tt, "the schemas", func() bool { return cn.DefaultSchema != "" })
	t.Cleanup(func() {
		if q.Session() != nil {
			q.Session().Close()
		}
	})
	return a, tt, cn, q, file
}

// liteCommitted lists the ids of t that another connection sees.
func liteCommitted(t *testing.T, file string) string {
	t.Helper()
	return sqliteValue(t, file, "SELECT coalesce(group_concat(id, ','), '') FROM (SELECT id FROM t ORDER BY id)")
}
