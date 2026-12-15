package app

import (
	"context"
	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/testutil"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// Restoring re-checks open transactions in runBackup (preventing TOCTOU after
// confirm opens), agreedDuringJob dismisses its confirmation on ctx.Done(),
// and restore warnings use Restore title/action.
func TestBackupRestoreOpenTxTOCTOUAndDismissConfirm(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, db.Development)

	// 1. TOCTOU: transaction opened after startBackup is caught by runBackup.
	txTab := &fakeTxTab{
		cn:     cn,
		title:  "open.sql",
		openTx: true,
		times:  connection.TxTimes{Opened: time.Now(), Used: time.Now()},
	}
	a.AddTab(txTab)
	b := &backupDialog{open: true, conn: cn, restore: true, path: "dump.bak"}
	job := backupJob{
		cn:      cn,
		cfg:     cn.Config,
		choices: db.BackupChoices{RestoreEndsSessions: true},
		poolOf:  cn.PoolFor(""),
		base:    cn.DB(),
	}
	a.runBackup(b, job, nil)
	if b.running || !strings.Contains(b.err, "open.sql") {
		t.Fatalf("runBackup did not block on open tx: running=%v err=%q", b.running, b.err)
	}
	txTab.openTx = false

	// 2. agreedDuringJob dismisses active confirm when ctx cancels.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() {
		done <- a.agreedDuringJob(ctx, cn, db.ToolRun{Warning: "watch out"}, "Restore into lite?", "Restore")
	}()
	testutil.WaitFor(t, tt, "confirm shown", func() bool { return a.confirm != nil })
	cancel()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("agreedDuringJob returned true after ctx cancel")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agreedDuringJob did not return on ctx cancel")
	}
	testutil.WaitFor(t, tt, "confirm dismissed", func() bool { return a.confirm == nil })

	// 3. agreedDuringJob dismisses queued confirm without disturbing front confirm.
	front := a.AskConfirm(cn, safety.Verdict{Confirm: true, Reasons: []string{"first"}}, "Front?", "OK", "", func() {})
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan bool, 1)
	go func() {
		done2 <- a.agreedDuringJob(ctx2, cn, db.ToolRun{Warning: "queued"}, "Restore into lite?", "Restore")
	}()
	testutil.WaitFor(t, tt, "queued confirm", func() bool { return len(a.confirmQueue) == 1 })
	cancel2()
	<-done2
	testutil.WaitFor(t, tt, "queued confirm dismissed", func() bool { return len(a.confirmQueue) == 0 })
	if a.confirm != front {
		t.Fatalf("front confirm was disturbed")
	}
	a.confirm = nil

	// 4. Restore warning uses Restore title and action, not Back Up.
	b2 := &backupDialog{open: true, conn: cn, restore: true, path: "dump.bak"}
	job2 := backupJob{
		cn:     cn,
		cfg:    cn.Config,
		poolOf: cn.PoolFor(""),
		base:   cn.DB(),
	}
	planned := &db.ToolRun{Warning: "drops existing objects"}
	a.runBackup(b2, job2, planned)
	testutil.WaitFor(t, tt, "restore warning confirm", func() bool { return a.confirm != nil })
	if a.confirm.Title != "Restore into lite?" || a.confirm.Action != "Restore" {
		t.Fatalf("restore warning confirm: title=%q action=%q", a.confirm.Title, a.confirm.Action)
	}
	b2.cancel()
	testutil.WaitFor(t, tt, "restore stopped and confirm dismissed", func() bool { return !b2.running && a.confirm == nil })
}
