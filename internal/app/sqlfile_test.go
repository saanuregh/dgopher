package app

import (
	"dgopher/internal/audit"
	"dgopher/internal/testutil"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file of SQL runs without an editor: read through once to say what it
// holds and ask once, then run as it streams; all or nothing when asked.
func TestRunSQLFile(t *testing.T) {
	a, tt, cn, _ := liteApp(t, "")
	var b strings.Builder
	b.WriteString("CREATE TABLE gone (a int);\nDROP TABLE gone;\nCREATE TABLE t (id integer primary key, note text);\n")
	for i := range 3000 {
		fmt.Fprintf(&b, "INSERT INTO t VALUES (%d, 'row; %d');\n", i, i)
	}
	path := filepath.Join(t.TempDir(), "dump.sql")
	os.WriteFile(path, []byte(b.String()), 0o600)

	a.startSQLFileRun(cn, "", path, "")
	x := a.dialogSlots.sqlFile.Peek()
	testutil.WaitFor(t, tt, "the survey", func() bool { return !x.reading.Peek() })
	if x.Statements != 3003 || x.Verbs["INSERT"] != 3000 || len(x.Dangerous) != 1 || !strings.HasPrefix(x.dangerousLines[0], "line 2: DROP TABLE gone") || !x.Verdict.Confirm {
		t.Fatalf("survey: %d statements %v, dangerous %q, verdict %+v", x.Statements, x.Verbs, x.dangerousLines, x.Verdict)
	}
	testutil.Snapshot(t, tt, "run-sql-file")
	x.open.Set(false)
	tt.Frame()

	x = runFile(t, a, tt, cn, path, nil)
	var n int
	cn.DB().SQL.QueryRow(`SELECT count(*) FROM t`).Scan(&n)
	if x.err.Peek() != "" || n != 3000 || x.done.Load() != 3003 {
		t.Fatalf("run: %q, %d rows, %d statements", x.err.Peek(), n, x.done.Load())
	}
	var script, drops int
	events := auditEvents(t, a)
	for _, e := range events {
		if e.Kind == audit.KindScript && strings.Contains(e.Detail, "sha256 "+x.Hash) && e.Rows == 3000 {
			script++
		}
		if e.Kind == audit.KindStatement && e.Statement == "DROP TABLE gone" {
			drops++
		}
	}
	if script != 1 || drops != 1 {
		t.Fatalf("audited %d scripts, %d drops", script, drops)
	}

	// All or nothing: a failing row leaves nothing of the file.
	os.WriteFile(path, []byte("CREATE TABLE u (id integer primary key);\nINSERT INTO u VALUES (1);\nINSERT INTO u VALUES (1);\n"), 0o600)
	x = runFile(t, a, tt, cn, path, func(x *sqlFileRun) { x.oneTx.Set(true) })
	if !strings.Contains(x.err.Peek(), "nothing of the file stays") || len(x.failures) != 1 || !strings.HasPrefix(x.failures[0], "Line 3:") {
		t.Fatalf("all or nothing: %q, %q", x.err.Peek(), x.failures)
	}
	if err := cn.DB().SQL.QueryRow(`SELECT count(*) FROM u`).Scan(&n); err == nil {
		t.Fatal("the failed file left its table")
	}

	// A file changed since it was read is not run.
	a.startSQLFileRun(cn, "", path, "")
	x = a.dialogSlots.sqlFile.Peek()
	testutil.WaitFor(t, tt, "the survey", func() bool { return !x.reading.Peek() })
	os.WriteFile(path, []byte("DROP TABLE t;\n"), 0o600)
	a.runSQLFile(x)
	if !strings.Contains(x.err.Peek(), "changed since it was read") || x.running.Peek() {
		t.Fatalf("a changed file: %q", x.err.Peek())
	}
}

func TestRunSQLFileRedactsFailureError(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, "")
	path := filepath.Join(t.TempDir(), "fail.sql")
	os.WriteFile(path, []byte("SELECT * FROM \"https://u:urlsecret99@h/db\";\nSELECT * FROM \"host=h password=connpw99\";\n"), 0o600)
	x := runFile(t, a, tt, cn, path, func(x *sqlFileRun) { x.stopOnError.Set(false) })
	if len(x.failures) != 2 {
		t.Fatalf("expected 2 failures, got %d: %q", len(x.failures), x.failures)
	}
	for _, secret := range []string{"urlsecret99", "connpw99"} {
		for _, f := range x.failures {
			if strings.Contains(f, secret) {
				t.Errorf("failure kept secret %q: %q", secret, f)
			}
		}
	}
}

// A dump of pg_dump runs: \restrict skipped, COPY's rows loaded.
func TestRunPostgresDump(t *testing.T) {
	testutil.Integration(t)
	a := newTestApp(t)
	cn := addConn(a, testutil.PGConfig())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	cn.DB().SQL.Exec(`DROP TABLE IF EXISTS public.it_dump`)
	defer cn.DB().SQL.Exec(`DROP TABLE IF EXISTS public.it_dump`)
	dump := "\\restrict k\n\nSET client_encoding = 'UTF8';\nCREATE TABLE public.it_dump (a integer, b text);\n\nCOPY public.it_dump (a, b) FROM stdin;\n1\tsemi; colon\n2\t\\N\n\\.\n\n\\unrestrict k\n"
	path := filepath.Join(t.TempDir(), "dump.sql")
	os.WriteFile(path, []byte(dump), 0o600)
	x := runFile(t, a, tt, cn, path, nil)
	var n int
	var nulls int
	cn.DB().SQL.QueryRow(`SELECT count(*), count(*) FILTER (WHERE b IS NULL) FROM public.it_dump`).Scan(&n, &nulls)
	if x.err.Peek() != "" || n != 2 || nulls != 1 {
		t.Fatalf("dump: %q %q, %d rows, %d NULL", x.err.Peek(), x.failures, n, nulls)
	}
}
