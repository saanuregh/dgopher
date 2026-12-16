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

	"github.com/egoist/mygo/ui"
)

func newTestBackupDialog(cn *connection.Conn, restore bool, path string) *backupDialog {
	return &backupDialog{
		open:     ui.NewSignal(true),
		conn:     cn,
		restore:  restore,
		format:   ui.NewSignal(0),
		content:  ui.NewSignal(0),
		path:     ui.NewSignal(path),
		clean:    ui.NewSignal(false),
		running:  ui.NewSignal(false),
		linesVer: ui.NewSignal[uint64](0),
		err:      ui.NewSignal(""),
		done:     ui.NewSignal(false),
	}
}

// A SQLite database backs up as a copy, audited; a SQL file restores as
// Run SQL File runs it.
func TestBackup(t *testing.T) {
	a, tt, cn, _ := liteApp(t, "")
	cn.DB().SQL.Exec(`CREATE TABLE t (a INT)`)
	a.openBackup(cn, "", false)
	b := a.dialogSlots.backup.Peek()
	b.path.Set(filepath.Join(t.TempDir(), "copy.sqlite"))
	tt.Frame()
	testutil.Snapshot(t, tt, "backup")
	if err := tt.Click("Back Up"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the backup", func() bool { return b.done.Peek() || b.err.Peek() != "" })
	if b.err.Peek() != "" {
		t.Fatal(b.err.Peek())
	}
	if _, err := os.Stat(b.path.Peek()); err != nil {
		t.Fatal(err)
	}
	events, _ := cn.Project.Audit.Read(0, false)
	if last := events[0]; last.Kind != audit.KindBackup || !strings.Contains(last.Statement, "VACUUM INTO") {
		t.Fatalf("audited %+v", last)
	}
	sql := filepath.Join(t.TempDir(), "rows.sql")
	os.WriteFile(sql, []byte("INSERT INTO t VALUES (1);\n"), 0o600)
	a.dialogSlots.backup.Clear()
	a.openBackup(cn, "", true)
	b = a.dialogSlots.backup.Peek()
	b.path.Set(sql)
	a.startBackup(b)
	x := a.dialogSlots.sqlFile.Peek()
	if x == nil || x.path != sql {
		t.Fatalf("the SQL file is not read: %+v", x)
	}
	testutil.WaitFor(t, tt, "the survey", func() bool { return !x.reading.Peek() })
	a.confirmSQLFile(x)
	cf := a.confirm.Peek()
	if cf == nil || cf.Action != "Restore" {
		t.Fatalf("the restore is not asked: %+v", cf)
	}
	cf.OnConfirm()
	a.confirm.Clear()
	testutil.WaitFor(t, tt, "the restore", func() bool { return x.finished.Peek() })
	if x.err.Peek() != "" {
		t.Fatal(x.err.Peek())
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
	b := newTestBackupDialog(cn, true, "dump.bak")
	job := backupJob{
		cn:      cn,
		cfg:     cn.Config,
		choices: db.BackupChoices{RestoreEndsSessions: true},
		poolOf:  cn.PoolFor(""),
		base:    cn.DB(),
	}
	a.runBackup(b, job, nil)
	if b.running.Peek() || !strings.Contains(b.err.Peek(), "open.sql") {
		t.Fatalf("runBackup did not block on open tx: running=%v err=%q", b.running.Peek(), b.err.Peek())
	}
	txTab.openTx = false

	// 2. agreedDuringJob dismisses active confirm when ctx cancels.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() {
		done <- a.agreedDuringJob(ctx, cn, db.ToolRun{Warning: "watch out"}, "Restore into lite?", "Restore")
	}()
	testutil.WaitFor(t, tt, "confirm shown", func() bool { return a.confirm.Peek() != nil })
	cancel()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("agreedDuringJob returned true after ctx cancel")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agreedDuringJob did not return on ctx cancel")
	}
	testutil.WaitFor(t, tt, "confirm dismissed", func() bool { return a.confirm.Peek() == nil })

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
	if a.confirm.Peek() != front {
		t.Fatalf("front confirm was disturbed")
	}
	a.confirm.Clear()

	// 4. Restore warning uses Restore title and action, not Back Up.
	b2 := newTestBackupDialog(cn, true, "dump.bak")
	job2 := backupJob{
		cn:     cn,
		cfg:    cn.Config,
		poolOf: cn.PoolFor(""),
		base:   cn.DB(),
	}
	planned := &db.ToolRun{Warning: "drops existing objects"}
	a.runBackup(b2, job2, planned)
	testutil.WaitFor(t, tt, "restore warning confirm", func() bool { return a.confirm.Peek() != nil })
	if cf := a.confirm.Peek(); cf.Title != "Restore into lite?" || cf.Action != "Restore" {
		t.Fatalf("restore warning confirm: title=%q action=%q", cf.Title, cf.Action)
	}
	b2.cancel()
	testutil.WaitFor(t, tt, "restore stopped and confirm dismissed", func() bool { return !b2.running.Peek() && a.confirm.Peek() == nil })
}
