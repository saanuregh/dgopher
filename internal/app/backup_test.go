package app

import (
	"dgopher/internal/audit"
	"dgopher/internal/testutil"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A SQLite database backs up as a copy, audited; a SQL file restores as
// Run SQL File runs it.
func TestBackup(t *testing.T) {
	a, tt, cn, _ := liteApp(t, "")
	cn.DB().SQL.Exec(`CREATE TABLE t (a INT)`)
	a.openBackup(cn, "", false)
	b := a.dialogSlots.backup
	b.path = filepath.Join(t.TempDir(), "copy.sqlite")
	tt.Frame()
	testutil.Snapshot(t, tt, "backup")
	if err := tt.Click("Back Up"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the backup", func() bool { return b.done || b.err != "" })
	if b.err != "" {
		t.Fatal(b.err)
	}
	if _, err := os.Stat(b.path); err != nil {
		t.Fatal(err)
	}
	events, _ := cn.Project.Audit.Read(0, false)
	if last := events[0]; last.Kind != audit.KindBackup || !strings.Contains(last.Statement, "VACUUM INTO") {
		t.Fatalf("audited %+v", last)
	}
	sql := filepath.Join(t.TempDir(), "rows.sql")
	os.WriteFile(sql, []byte("INSERT INTO t VALUES (1);\n"), 0o600)
	a.dialogSlots.backup = nil
	a.openBackup(cn, "", true)
	a.dialogSlots.backup.path = sql
	a.startBackup(a.dialogSlots.backup)
	x := a.dialogSlots.sqlFile
	if x == nil || x.path != sql {
		t.Fatalf("the SQL file is not read: %+v", x)
	}
	testutil.WaitFor(t, tt, "the survey", func() bool { return !x.reading })
	a.confirmSQLFile(x)
	if a.confirm == nil || a.confirm.Action != "Restore" {
		t.Fatalf("the restore is not asked: %+v", a.confirm)
	}
	a.confirm.OnConfirm()
	a.confirm = nil
	testutil.WaitFor(t, tt, "the restore", func() bool { return x.finished })
	if x.err != "" {
		t.Fatal(x.err)
	}
}
