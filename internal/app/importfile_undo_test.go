package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// ddlCommitsApp is a SQLite connection that the app takes for MySQL,
// whose CREATE TABLE commits, so a failed write into a new table drops it.
func ddlCommitsApp(t *testing.T, env db.Environment) (*App, *ui.Tester, *connection.Conn) {
	t.Helper()
	a, tt, cn, _ := liteApp(t, env)
	cn.Config.Engine = db.MySQL
	return a, tt, cn
}

// importIntoNew opens an import of text into a new table named table,
// and waits for the file to be read.
func importIntoNew(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn, table, text string) *importState {
	t.Helper()
	path := filepath.Join(t.TempDir(), table+".csv")
	os.WriteFile(path, []byte(text), 0o600)
	a.startImport(cn, "", "main", nil, path)
	x := a.importing
	testutil.WaitFor(t, tt, "the file", func() bool { return !x.loading })
	if x.err != "" {
		t.Fatal(x.err)
	}
	x.table = table
	return x
}

// The confirmation of an import into a new table names the DROP TABLE a
// failure runs, where creating a table commits, and only there.
func TestImportPreviewListsCompensatingDrop(t *testing.T) {
	a, tt, cn := ddlCommitsApp(t, db.Production)
	x := importIntoNew(t, a, tt, cn, "people", "id,name\n1,Ada\n")
	a.confirmImport(x)
	if a.confirm == nil {
		t.Fatalf("an import on production did not ask: %q", x.err)
	}
	want := `If this fails, a table it created is dropped: DROP TABLE "main"."people"`
	if !strings.Contains(a.confirm.Preview, want) {
		t.Fatalf("the preview does not name the DROP:\n%s", a.confirm.Preview)
	}
	a.confirm = nil

	a, tt, cn, _ = liteApp(t, db.Production)
	x = importIntoNew(t, a, tt, cn, "people", "id,name\n1,Ada\n")
	a.confirmImport(x)
	if a.confirm == nil {
		t.Fatalf("an import on production did not ask: %q", x.err)
	}
	if strings.Contains(a.confirm.Preview, "DROP") {
		t.Fatalf("SQLite rolls its CREATE back, yet the preview names a DROP:\n%s", a.confirm.Preview)
	}
}

// A failed import into a table it created drops the table, and the
// audit log has the DROP.
func TestFailedImportAuditsDrop(t *testing.T) {
	a, tt, cn := ddlCommitsApp(t, db.Development)
	x := importIntoNew(t, a, tt, cn, "bad", "id\n1\n1\n")
	x.newCols[0].typ = "INTEGER PRIMARY KEY"
	a.confirmImport(x)
	confirmIfAsked(a)
	testutil.WaitFor(t, tt, "the import", func() bool { return !x.running })
	if !strings.Contains(x.err, "the table was not created") {
		t.Fatalf("a failing import: %q", x.err)
	}
	var n int
	if err := cn.DB().SQL.QueryRow(`SELECT count(*) FROM bad`).Scan(&n); err == nil {
		t.Fatal("a failed import left its table")
	}
	e := findEvent(t, a, "the DROP", func(e audit.Event) bool {
		return e.Kind == audit.KindStatement && strings.HasPrefix(e.Statement, "DROP TABLE")
	})
	if e.Statement != `DROP TABLE "main"."bad"` || e.ConnectionID != cn.Config.ID || e.Error != "" {
		t.Fatalf("the DROP's entry: %+v", e)
	}
}

// When rolling back a failed import fails too, the error says so, keeps
// the rollback's error, and does not claim a rollback.
func TestFailedImportKeepsRollbackError(t *testing.T) {
	a, tt, cn, _ := liteApp(t, db.Development)
	// A conflict on this column ends the transaction itself, so the
	// import's own ROLLBACK finds none to end.
	mustExec(t, cn.DB(), `CREATE TABLE t (a INTEGER UNIQUE ON CONFLICT ROLLBACK)`)
	path := filepath.Join(t.TempDir(), "t.csv")
	os.WriteFile(path, []byte("a\n1\n1\n"), 0o600)
	obj := db.Object{Schema: "main", Name: "t", Kind: db.KindTable}
	a.startImport(cn, "", "main", &obj, path)
	x := a.importing
	testutil.WaitFor(t, tt, "the mapping", func() bool { return x.file != nil && len(x.mapping) == 1 && x.columns != nil })
	a.confirmImport(x)
	confirmIfAsked(a)
	testutil.WaitFor(t, tt, "the import", func() bool { return !x.running && x.err != "" })
	if strings.Contains(x.err, "rolled back") || !strings.Contains(x.err, "Rolling back the transaction failed") ||
		!strings.Contains(x.err, "no transaction is active") {
		t.Fatalf("the error of a failed rollback: %q", x.err)
	}
}

// Stopping an import keeps why it stopped in the error.
func TestCancelledImportKeepsCause(t *testing.T) {
	a, _, cn, _ := liteApp(t, db.Development)
	mustExec(t, cn.DB(), `CREATE TABLE t (a INTEGER)`)
	cols := []db.Column{{Name: "a", Type: "INTEGER"}}
	target := &db.EditTarget{Dialect: cn.DB().Dialect, Schema: "main", Table: "t", Columns: cols}
	stop := errors.New("stopped by the test")
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	_, err := writeRows(ctx, a, cn.DB(), cn.Config, "", rowWrite{target: target, cols: cols, verb: "imported", progress: func(int64) {},
		read: func(ctx context.Context, n int, emit func([][]any) error) error {
			if err := emit([][]any{{db.Typed("1")}}); err != nil {
				return err
			}
			cancel(stop)
			return ctx.Err()
		}})
	if !errors.Is(err, stop) || !strings.HasPrefix(err.Error(), "cancelled") || !strings.Contains(err.Error(), "the transaction was rolled back") {
		t.Fatalf("a cancelled import: %v", err)
	}
	var n int
	cn.DB().SQL.QueryRow(`SELECT count(*) FROM t`).Scan(&n)
	if n != 0 {
		t.Fatalf("a cancelled import left %d rows", n)
	}
}

// The confirmation of a copy names the DROP TABLE that a failure runs on
// each table it creates, where creating a table commits.
func TestCopyPreviewListsCompensatingDrop(t *testing.T) {
	a := newTestApp(t)
	from := addConn(a, db.Config{ID: "from", Name: "from", Engine: db.SQLite, Database: writeSQL(t, "from.sqlite", "")})
	to := addConn(a, db.Config{ID: "to", Name: "to", Engine: db.SQLite, Database: writeSQL(t, "to.sqlite", ""), Env: db.Production})
	tt := ui.NewTester(a.view, 1200, 800)
	for _, cn := range []*connection.Conn{from, to} {
		connectNow(t, a, tt, cn)
	}
	to.Config.Engine = db.MySQL
	mustExec(t, from.DB(), `CREATE TABLE items (id INTEGER)`)
	a.openCopy(from, "", "main", []string{"items"})
	x := a.copying
	x.target.label = targetLabel(to)
	tt.Frame()
	x.target.schema, x.mode = "shop", copyCreate
	tt.Frame()
	a.startCopy(x)
	if a.confirm == nil {
		t.Fatalf("a copy into production did not ask: %q", x.err)
	}
	if want := "If this fails, a table it created is dropped: DROP TABLE `shop`.`items`"; !strings.Contains(a.confirm.Preview, want) {
		t.Fatalf("the preview does not name the DROP:\n%s", a.confirm.Preview)
	}
}

// A policy that refuses the DROP TABLE a failed import would run refuses
// the import, and nothing is sent.
func TestImportRefusedWhenDropIsBlocked(t *testing.T) {
	a, tt, cn := ddlCommitsApp(t, db.Development)
	cn.Config.ReadOnly = true
	x := importIntoNew(t, a, tt, cn, "people", "id,name\n1,Ada\n")
	a.confirmImport(x)
	if a.confirm != nil || x.running || !strings.Contains(x.err, "read-only") {
		t.Fatalf("an import whose DROP is refused: asked=%v running=%v error=%q", a.confirm != nil, x.running, x.err)
	}
	var n int
	if err := cn.DB().SQL.QueryRow(`SELECT count(*) FROM people`).Scan(&n); err == nil {
		t.Fatal("a refused import created its table")
	}
}
