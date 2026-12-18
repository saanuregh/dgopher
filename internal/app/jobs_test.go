package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/servers"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/host/hosttest"

	"github.com/egoist/mygo/ui"
)

// liteApp is an app with a SQLite file connected.
func liteApp(t *testing.T, env db.Environment) (*App, *ui.Tester, *connection.Conn, string) {
	t.Helper()
	a := newTestApp(t)
	file := writeSQL(t, "jobs.sqlite", "")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file, Env: env})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	connectNow(t, a, tt, cn)
	return a, tt, cn, file
}

func writeSQL(t *testing.T, name, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// connectNow connects cn and waits until it is connected.
func connectNow(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn) {
	t.Helper()
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
}

// confirmIfAsked answers yes to an open confirmation, if there is one.
func confirmIfAsked(a *App) {
	if c := a.confirm.Peek(); c != nil {
		c.OnConfirm()
		a.confirm.Clear()
	}
}

// mustExec runs each statement on d, and stops the test at the first that fails.
func mustExec(t *testing.T, d *db.DB, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		if _, err := d.SQL.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
}

// auditEvents reads the audit log of the app's first project.
func auditEvents(t *testing.T, a *App) []audit.Event {
	t.Helper()
	events, err := a.projects[0].Audit.Read(0, false)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// rollbackAudited finds the ROLLBACK the app ran for a file that left its
// transaction open.
func rollbackAudited(t *testing.T, a *App, line string) *audit.Event {
	t.Helper()
	for _, e := range auditEvents(t, a) {
		if e.Kind == audit.KindStatement && e.Statement == "ROLLBACK" && strings.Contains(e.Detail, line) {
			return &e
		}
	}
	return nil
}

// A file that begins a transaction and never commits it is rolled back
// on purpose, audited, and reported as failed with the BEGIN's line.
func TestSQLFileOpenTransactionRolledBackAndReported(t *testing.T) {
	a, tt, cn, _ := liteApp(t, db.Development)
	path := writeSQL(t, "open.sql", "CREATE TABLE t (a int);\nBEGIN;\nINSERT INTO t VALUES (1);\nINSERT INTO t VALUES (2);\n")
	x := runFile(t, a, tt, cn, path, nil)
	if x.oneTx.Peek() {
		t.Fatal("a file with its own BEGIN ran in the app's transaction")
	}
	if !strings.Contains(x.err.Peek(), "BEGIN at line 2 was never committed; its changes were rolled back") || len(x.failures) != 0 {
		t.Fatalf("the end of the file: %q, %q", x.err.Peek(), x.failures)
	}
	var n int
	if err := cn.DB().SQL.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d rows stayed (%v)", n, err)
	}
	if e := rollbackAudited(t, a, "line 2"); e == nil || e.Error != "" {
		t.Fatalf("the rollback was not audited: %+v", e)
	}
	failed := false
	for _, e := range auditEvents(t, a) {
		if e.Kind == audit.KindScript && strings.Contains(e.Error, "never committed") {
			failed = true
		}
	}
	if !failed {
		t.Fatal("the file was audited as a success")
	}

	// Stopped at an error inside the transaction: the same.
	path = writeSQL(t, "fails.sql", "CREATE TABLE u (a int);\nBEGIN;\nINSERT INTO u VALUES (1);\nINSERT INTO missing VALUES (1);\n")
	x = runFile(t, a, tt, cn, path, nil)
	if !strings.Contains(x.err.Peek(), "stopped at the first error") || !strings.Contains(x.err.Peek(), "BEGIN at line 2 was never committed; its changes were rolled back") {
		t.Fatalf("a failing file: %q", x.err.Peek())
	}
	if err := cn.DB().SQL.QueryRow(`SELECT count(*) FROM u`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d rows stayed (%v)", n, err)
	}

	// DuckDB's one connection, which every session shares.
	duck := addConn(a, db.Config{ID: "duck", Name: "duck", Engine: db.DuckDB, Database: ":memory:"})
	connectNow(t, a, tt, duck)
	x = runFile(t, a, tt, duck, writeSQL(t, "duck.sql", "CREATE TABLE d (a int);\nBEGIN;\nINSERT INTO d VALUES (1);\n"), nil)
	if !strings.Contains(x.err.Peek(), "BEGIN at line 2 was never committed; its changes were rolled back") {
		t.Fatalf("DuckDB: %q", x.err.Peek())
	}
	if err := duck.DB().SQL.QueryRow(`SELECT count(*) FROM d`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("DuckDB: %d rows stayed (%v)", n, err)
	}
}

// The same on the servers, whose drivers report the transaction.
func TestIntegrationSQLFileOpenTransaction(t *testing.T) {
	testutil.Integration(t)
	for _, c := range []struct {
		cfg   db.Config
		begin string
	}{
		{testutil.PGConfig(), "BEGIN"},
		{db.Config{ID: "my", Name: "my", Engine: db.MySQL, Host: servers.Host, Port: servers.MySQL.Port, User: servers.MySQL.User, Password: servers.MySQL.Password, Database: servers.MySQL.Database}, "START TRANSACTION"},
	} {
		t.Run(string(c.cfg.Engine), func(t *testing.T) {
			a := newTestApp(t)
			cn := addConn(a, c.cfg)
			tt := testutil.NewTester(t, a.viewMain, 1200, 800)
			connectNow(t, a, tt, cn)
			cn.DB().SQL.Exec(`DROP TABLE IF EXISTS it_open_tx`)
			defer cn.DB().SQL.Exec(`DROP TABLE IF EXISTS it_open_tx`)
			path := writeSQL(t, "open.sql", "CREATE TABLE it_open_tx (a int);\n"+c.begin+";\nINSERT INTO it_open_tx VALUES (1);\n")
			x := runFile(t, a, tt, cn, path, nil)
			if !strings.Contains(x.err.Peek(), c.begin+" at line 2 was never committed; its changes were rolled back") {
				t.Fatalf("the end of the file: %q, %q", x.err.Peek(), x.failures)
			}
			var n int
			if err := cn.DB().SQL.QueryRow(`SELECT count(*) FROM it_open_tx`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("%d rows stayed (%v)", n, err)
			}
			if e := rollbackAudited(t, a, "line 2"); e == nil || e.Error != "" {
				t.Fatalf("the rollback: %+v", e)
			}
		})
	}
}

// On production, a file that writes asks for the connection's name; one
// that only reads runs without asking.
func TestSQLFileProductionNeedsTypedName(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, db.Production)
	path := writeSQL(t, "writes.sql", "CREATE TABLE p (a int);\nINSERT INTO p VALUES (1);\n")
	a.startSQLFileRun(cn, "", path, "")
	x := a.dialogSlots.sqlFile.Peek()
	testutil.WaitFor(t, tt, "the survey", func() bool { return !x.reading.Peek() })
	a.confirmSQLFile(x)
	if a.confirm.Peek() == nil || !a.confirm.Peek().TypeName {
		t.Fatalf("a writing file on production: %+v", a.confirm.Peek())
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "run-sql-file-production")
	a.confirm.Peek().OnConfirm()
	a.confirm.Clear()
	testutil.WaitFor(t, tt, "the run", func() bool { return !x.running.Peek() })
	var n int
	if err := cn.DB().SQL.QueryRow(`SELECT count(*) FROM p`).Scan(&n); x.err.Peek() != "" || err != nil || n != 1 {
		t.Fatalf("the run: %q, %d rows (%v)", x.err.Peek(), n, err)
	}

	path = writeSQL(t, "reads.sql", "SELECT count(*) FROM p;\n")
	a.startSQLFileRun(cn, "", path, "")
	x = a.dialogSlots.sqlFile.Peek()
	testutil.WaitFor(t, tt, "the survey", func() bool { return !x.reading.Peek() })
	a.confirmSQLFile(x)
	if a.confirm.Peek() != nil {
		t.Fatalf("a reading file asked: %+v", a.confirm.Peek())
	}
	testutil.WaitFor(t, tt, "the run", func() bool { return x.finished.Peek() })
	if x.err.Peek() != "" {
		t.Fatal(x.err.Peek())
	}
}

// A question asked from a dialog shows above it: a click where the Run SQL
// File dialog's Cancel is reaches the confirmation, not the dialog.
func TestQuestionAboveSQLFileDialog(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, db.Production)
	path := writeSQL(t, "writes.sql", "CREATE TABLE p (a int);\nINSERT INTO p VALUES (1);\n")
	a.startSQLFileRun(cn, "", path, "")
	x := a.dialogSlots.sqlFile.Peek()
	testutil.WaitFor(t, tt, "the survey", func() bool { return !x.reading.Peek() })
	tt.Frame()
	cancel, ok := tt.Find("Cancel")
	if !ok {
		t.Fatal("no Cancel in the Run SQL File dialog")
	}
	a.confirmSQLFile(x)
	tt.Frame()
	tt.ClickAt(ui.Point{X: cancel.X + cancel.W/2, Y: cancel.Y + cancel.H/2})
	tt.Frame()
	if !x.open.Peek() || a.dialogSlots.sqlFile.Peek() != x {
		t.Fatal("the click reached the Run SQL File dialog under the confirmation")
	}
}

// Run clicked again while its confirmation shows, then both confirmations
// answered, runs the file once.
func TestSQLFileRunsOnce(t *testing.T) {
	t.Parallel()
	a, tt, cn, _ := liteApp(t, db.Production)
	path := writeSQL(t, "writes.sql", "CREATE TABLE IF NOT EXISTS p (a int);\nINSERT INTO p VALUES (1);\n")
	a.startSQLFileRun(cn, "", path, "")
	x := a.dialogSlots.sqlFile.Peek()
	testutil.WaitFor(t, tt, "the survey", func() bool { return !x.reading.Peek() })
	a.confirmSQLFile(x)
	a.confirmSQLFile(x)
	tt.Frame()
	for a.confirm.Peek() != nil {
		r := a.confirm.Peek()
		r.OnConfirm()
		r.Open.Set(false)
		r.Answered = true
		tt.Frame()
	}
	testutil.WaitFor(t, tt, "the run", func() bool { return !x.running.Peek() })
	// A confirmation answered once the run finished runs nothing either.
	a.runSQLFile(x)
	testutil.WaitFor(t, tt, "the run", func() bool { return !x.running.Peek() })
	var n int
	if err := cn.DB().SQL.QueryRow(`SELECT count(*) FROM p`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the file ran into %d rows (%v)", n, err)
	}
}

// One transaction is the default wherever the engine holds schema changes
// in one and the file has no transaction control of its own.
func TestSQLFileOneTransactionDefault(t *testing.T) {
	t.Parallel()
	a, tt, lite, _ := liteApp(t, db.Development)
	plain := writeSQL(t, "plain.sql", "CREATE TABLE d (id integer primary key);\nINSERT INTO d VALUES (1);\nINSERT INTO d VALUES (1);\n")
	own := writeSQL(t, "own.sql", "BEGIN;\nCREATE TABLE e (a int);\nCOMMIT;\n")
	for _, c := range []struct {
		engine db.Engine
		path   string
		oneTx  bool
	}{
		{db.SQLite, plain, true}, {db.Postgres, plain, true}, {db.DuckDB, plain, true},
		{db.MySQL, plain, false}, {db.ClickHouse, plain, false}, {db.SQLite, own, false},
	} {
		cn := lite
		if c.engine != db.SQLite {
			cn = addConn(a, db.Config{ID: string(c.engine), Name: string(c.engine), Engine: c.engine})
		}
		a.startSQLFileRun(cn, "", c.path, "")
		x := a.dialogSlots.sqlFile.Peek()
		testutil.WaitFor(t, tt, "the survey", func() bool { return !x.reading.Peek() })
		if x.err.Peek() != "" || x.oneTx.Peek() != c.oneTx {
			t.Errorf("%s %s: one transaction %v, want %v (%q)", c.engine, filepath.Base(c.path), x.oneTx.Peek(), c.oneTx, x.err.Peek())
		}
		x.open.Set(false)
		tt.Frame()
	}

	// As it is by default: the failing row leaves nothing of the file.
	x := runFile(t, a, tt, lite, plain, nil)
	if !strings.Contains(x.err.Peek(), "nothing of the file stays") {
		t.Fatalf("all or nothing: %q", x.err.Peek())
	}
	if err := lite.DB().SQL.QueryRow(`SELECT count(*) FROM d`).Scan(new(int)); err == nil {
		t.Fatal("the failed file left its table")
	}
}

// longSelect runs for minutes on SQLite, unless it is cancelled.
const longSelect = "WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000000000) SELECT count(*) FROM c;\n"

// startLongFile runs a file that begins a transaction, inserts a row into
// t, then runs longSelect, and returns once that runs.
func startLongFile(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn) *sqlFileRun {
	t.Helper()
	path := writeSQL(t, "long.sql", "CREATE TABLE t (a int);\nBEGIN;\nINSERT INTO t VALUES (1);\n"+longSelect)
	a.startSQLFileRun(cn, "", path, "")
	x := a.dialogSlots.sqlFile.Peek()
	testutil.WaitFor(t, tt, "the survey", func() bool { return !x.reading.Peek() })
	a.confirmSQLFile(x)
	if a.confirm.Peek() != nil {
		t.Fatalf("asked: %+v", a.confirm.Peek())
	}
	testutil.WaitFor(t, tt, "the long statement", func() bool { return x.done.Load() == 3 })
	return x
}

// Quitting lists the work running, with what stopping it loses; once
// agreed, the quit stops the work and waits for it before closing the
// connections.
func TestQuitListsRunningJobs(t *testing.T) {
	a, tt, cn, file := liteApp(t, db.Development)
	x := startLongFile(t, a, tt, cn)
	quit := false
	if a.requestQuit(func() { quit = true }) || a.closing.Peek() == nil {
		t.Fatal("quit without asking about the file running")
	}
	if r := a.closing.Peek().reason; !strings.Contains(r, "long.sql") || !strings.Contains(r, "stopping it") {
		t.Fatalf("the reason: %q", r)
	}
	tt.Frame()
	// The question come in: a dialog fades into its place.
	tt.Advance(time.Second)
	tt.Frame()
	testutil.Snapshot(t, tt, "quit-running-job")
	r := a.closing.Peek()
	r.open.Set(false)
	r.onClose()
	if !quit {
		t.Fatal("did not quit")
	}
	a.shutdown() // as quitting does, once agreed
	if jobs := a.runningJobs(); len(jobs) != 0 {
		t.Fatalf("%d jobs still run after the quit", len(jobs))
	}
	testutil.WaitFor(t, tt, "the file's end", func() bool { return !x.running.Peek() })
	if !strings.Contains(x.err.Peek(), "BEGIN at line 2 was never committed; its changes were rolled back") {
		t.Fatalf("the file: %q", x.err.Peek())
	}
	// The quit closed the project's state: read its audit log again.
	p, _, err := project.Load(a.projects[0].Dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	events, err := p.Audit.Read(0, false)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(events, func(e audit.Event) bool {
		return e.Kind == audit.KindStatement && e.Statement == "ROLLBACK" && strings.Contains(e.Detail, "line 2")
	}); i < 0 || events[i].Error != "" {
		t.Fatalf("the rollback in %+v", events)
	}
	if rowsIn(t, file) != "0" {
		t.Fatal("the file's transaction was not rolled back")
	}
}

// Disconnecting lists the work running on the connection, then stops it
// and closes the pool once it ended, its transaction rolled back.
func TestDisconnectCancelsJobs(t *testing.T) {
	t.Parallel()
	a, tt, cn, file := liteApp(t, db.Development)
	x := startLongFile(t, a, tt, cn)
	pool := cn.DB()
	a.requestDisconnect("Disconnect lite?", "Disconnect", []*connection.Conn{cn}, func() { a.disconnect(cn) })
	if a.closing.Peek() == nil || !strings.Contains(a.closing.Peek().reason, "long.sql") {
		t.Fatalf("disconnected without asking: %+v", a.closing.Peek())
	}
	r := a.closing.Peek()
	r.open.Set(false)
	r.onClose()
	testutil.WaitFor(t, tt, "the file's end", func() bool { return !x.running.Peek() })
	if !strings.Contains(x.err.Peek(), "cancelled") || !strings.Contains(x.err.Peek(), "BEGIN at line 2 was never committed; its changes were rolled back") {
		t.Fatalf("the file: %q", x.err.Peek())
	}
	if e := rollbackAudited(t, a, "line 2"); e == nil || e.Error != "" {
		t.Fatalf("the rollback: %+v", e)
	}
	testutil.WaitFor(t, tt, "the pool to close", func() bool { return pool.SQL.Ping() != nil })
	if rowsIn(t, file) != "0" {
		t.Fatal("the file's transaction was not rolled back")
	}

	// Deleting a connection asks about its work too.
	connectNow(t, a, tt, cn)
	_, cancel := context.WithCancel(context.Background())
	finish := a.StartJob(cn, "Importing rows.csv into t: stopping it rolls the import back.", cancel)
	a.askDeleteConn(cn)
	if a.closing.Peek() == nil || !strings.Contains(a.closing.Peek().reason, "Importing rows.csv") {
		t.Fatalf("deleting: %+v", a.closing.Peek())
	}
	a.closing.Clear()
	finish()
	if r := a.endPrompt(endDisconnect, "", "", a.tabsOf(cn), []*connection.Conn{cn}); r != nil {
		t.Fatalf("a finished job is still listed: %q", r.reason)
	}
}

// Disconnecting closes the pool only once the jobs it stopped have ended,
// for them to roll back what they left open.
func TestDisconnectWaitsForJobs(t *testing.T) {
	a, tt, cn, _ := liteApp(t, db.Development)
	pool := cn.DB()
	cancelled := make(chan struct{})
	finish := a.StartJob(cn, "Waiting: stopping it loses nothing.", func() { close(cancelled) })
	a.disconnect(cn)
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("disconnecting did not stop the job")
	}
	for range 5 {
		tt.Frame()
		time.Sleep(20 * time.Millisecond)
		if err := pool.SQL.Ping(); err != nil {
			t.Fatalf("the pool closed under the running job: %v", err)
		}
	}
	finish()
	testutil.WaitFor(t, tt, "the pool to close", func() bool { return pool.SQL.Ping() != nil })
}

// A job that does not end when stopped holds a disconnect or a quit up
// only for jobStopWait.
func TestStopJobsTimesOut(t *testing.T) {
	old := jobStopWait
	jobStopWait = 50 * time.Millisecond
	t.Cleanup(func() { jobStopWait = old })
	a, _, cn, _ := liteApp(t, db.Development)
	finish := a.StartJob(cn, "Stuck: stopping it loses nothing.", func() {})
	defer finish()
	start := time.Now()
	stopJobs(a.runningJobs())
	if took := time.Since(start); took < jobStopWait || took > 2*time.Second {
		t.Fatalf("stopping took %s", took)
	}
}

// A job that runs steps after it is stopped, as a restore's After, holds a
// disconnect or a quit up past jobStopWait, up to its own wait more.
func TestStopJobsWaitsForStepsAfterStop(t *testing.T) {
	old := jobStopWait
	jobStopWait = 50 * time.Millisecond
	t.Cleanup(func() { jobStopWait = old })
	a, _, cn, _ := liteApp(t, db.Development)
	stopped := make(chan struct{})
	finish := a.startJobWaiting(cn, "Restoring: stopping it rolls it back.", func() { close(stopped) }, time.Second)
	go func() {
		<-stopped
		time.Sleep(300 * time.Millisecond) // the steps after the stop
		finish()
	}()
	start := time.Now()
	stopJobs(a.runningJobs())
	if took := time.Since(start); took < 300*time.Millisecond || took > 2*time.Second || len(a.runningJobs()) != 0 {
		t.Fatalf("stopping took %s; %d jobs left", took, len(a.runningJobs()))
	}
}

// A panic in background work shows an error, its secrets hidden, its
// first line as the hint and its full text and stack under Details, and
// the app goes on; a job's UI ends as it would have, and the job is no longer
// running.
func TestBackgroundPanicRecovered(t *testing.T) {
	a, tt, cn, _ := liteApp(t, db.Development)
	stopped := false
	_, cancel := context.WithCancel(context.Background())
	host.RunJob(a, cn, "Panicking: stopping it loses nothing.", cancel, func() { stopped = true }, func() func() {
		panic("dial postgres://u:hunter2@h/db failed\nsecond line")
	})
	testutil.WaitFor(t, tt, "the error", func() bool { return a.frontAlert() != nil && stopped })
	al := a.frontAlert()
	r := al.report
	if r.Title != "Something went wrong" || !strings.Contains(r.Hint, "A background task stopped on an internal error: dial postgres://u:") ||
		strings.Contains(r.Hint, "second line") || !strings.Contains(r.Hint, "The app kept running") ||
		!strings.Contains(r.Detail, "second line") || !strings.Contains(r.Detail, "goroutine") ||
		strings.Contains(r.Hint+r.Detail, "hunter2") {
		t.Fatalf("the error: %+v", r)
	}
	if jobs := a.runningJobs(); len(jobs) != 0 {
		t.Fatalf("%d jobs still run", len(jobs))
	}
	a.alerts = nil

	// So does the fake host of the feature packages' tests.
	h := hosttest.NewFakeHost(t)
	ht := testutil.NewTester(t, h.View, 800, 600)
	h.Background(func() func() { panic("boom") })
	testutil.WaitFor(t, ht, "the fake host's error", func() bool { return len(h.Errors) > 0 })
	if r := h.Reports[0]; r.Title != "Something went wrong" || !strings.HasPrefix(r.Hint, "A background task stopped on an internal error: boom.") {
		t.Fatalf("the fake host: %+v", h.Reports)
	}
}

// A panic in background work started with a reset shows the error and
// runs the reset, so what waits on the work does not stay busy; work that
// returns runs what it returns and not the reset.
func TestBackgroundResetOnPanic(t *testing.T) {
	t.Parallel()
	a := newBareApp(t)
	tt := testutil.NewTester(t, a.viewMain, 800, 600)
	reset := false
	host.BackgroundResetOnPanic(a, func() { reset = true }, func() func() { panic("boom") })
	testutil.WaitFor(t, tt, "the error and the reset", func() bool { return a.frontAlert() != nil && reset })
	if !strings.Contains(a.frontAlert().report.Detail, "boom") {
		t.Fatalf("the error: %q", a.frontAlert().report.Detail)
	}
	a.alerts = nil

	reset, applied := false, false
	host.BackgroundResetOnPanic(a, func() { reset = true }, func() func() { return func() { applied = true } })
	testutil.WaitFor(t, tt, "the apply", func() bool { return applied })
	if reset || a.frontAlert() != nil {
		t.Fatalf("reset %v, alert %v", reset, a.frontAlert())
	}
}

// Post(nil), nil entries in queue, and BackgroundResetOnPanic(nil) must not
// panic when drained.
func TestBackgroundResetOnPanicNilAndPostNil(t *testing.T) {
	t.Parallel()
	a := newBareApp(t)
	tt := testutil.NewTester(t, a.viewMain, 800, 600)

	a.Post(nil)
	a.queueMu.Lock()
	a.queue = append(a.queue, nil)
	a.queueMu.Unlock()
	a.drain()

	host.BackgroundResetOnPanic(a, nil, func() func() { panic("boom-nil-reset") })
	testutil.WaitFor(t, tt, "the error", func() bool { return a.frontAlert() != nil })
	if !strings.Contains(a.frontAlert().report.Detail, "boom-nil-reset") {
		t.Fatalf("unexpected alert: %+v", a.frontAlert().report)
	}
}

// While a job runs, the app holds the system off slowing it down with its
// windows out of sight (App Nap): one hold for the jobs together, let go
// once the last one ends.
func TestJobsKeepTheAppRunning(t *testing.T) {
	a, tt, cn, _ := liteApp(t, db.Development)
	var holds, held atomic.Int32
	a.system.keepRunning = func(string) func() {
		holds.Add(1)
		held.Add(1)
		return func() { held.Add(-1) }
	}
	first := a.StartJob(cn, "First: stopping it loses nothing.", func() {})
	second := a.StartJob(cn, "Second: stopping it loses nothing.", func() {})
	testutil.WaitFor(t, tt, "the hold", func() bool { return held.Load() == 1 })
	first()
	time.Sleep(50 * time.Millisecond)
	if held.Load() != 1 {
		t.Fatal("let go while a job still runs")
	}
	second()
	testutil.WaitFor(t, tt, "the release", func() bool { return held.Load() == 0 })
	if n := holds.Load(); n != 1 {
		t.Fatalf("held %d times for two jobs together", n)
	}
}

// Removing a project with running work returns without blocking the UI
// thread, keeps the project's audit log open until the rollback audit entry
// lands, and reloading an active project keeps the new project's audit
// routing after the old project drains.
func TestDropProjectWaitsForRollbackAuditAndReloadKeepsNewProject(t *testing.T) {
	t.Run("drop waits for rollback audit", func(t *testing.T) {
		a, tt, cn, file := liteApp(t, db.Development)
		p := cn.Project
		x := startLongFile(t, a, tt, cn)

		start := time.Now()
		a.dropProject(p)
		if took := time.Since(start); took > 2*time.Second {
			t.Fatalf("dropProject blocked the UI thread for %s", took)
		}
		if len(a.projects) != 0 {
			t.Fatalf("project still listed after dropProject: %d", len(a.projects))
		}
		testutil.WaitFor(t, tt, "the file's end", func() bool { return !x.running.Peek() })
		if !strings.Contains(x.err.Peek(), "BEGIN at line 2 was never committed; its changes were rolled back") {
			t.Fatalf("the file: %q", x.err.Peek())
		}
		a.draining.Wait()
		if p.Local.SQL().Ping() == nil {
			t.Fatal("removed project state remained open after draining")
		}

		reopened, _, err := project.Load(p.Dir, false)
		if err != nil {
			t.Fatal(err)
		}
		defer reopened.Close()
		events, err := reopened.Audit.Read(0, false)
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(events, func(e audit.Event) bool {
			return e.Kind == audit.KindStatement && e.Statement == "ROLLBACK" && strings.Contains(e.Detail, "line 2")
		}); i < 0 || events[i].Error != "" {
			t.Fatalf("rollback audit entry lost after dropProject: %+v", events)
		}
		if v, err := reopened.Audit.Verify(); err != nil || !v.Intact() {
			t.Fatalf("audit chain broken: %+v %v", v, err)
		}
		if rowsIn(t, file) != "0" {
			t.Fatal("the file's transaction was not rolled back")
		}
	})

	t.Run("reload keeps new project after old drains", func(t *testing.T) {
		a, tt, cn, _ := liteApp(t, db.Development)
		p := cn.Project
		a.saveProject(p)
		cfg := cn.Config

		cancelled := make(chan struct{})
		release := make(chan struct{})
		finish := a.StartJob(cn, "Running work: stopping it rolls back.", func() { close(cancelled) })
		go func() {
			<-release
			a.Record(&cfg, audit.Event{Kind: audit.KindStatement, Statement: "ROLLBACK", Detail: "reload cleanup"})
			finish()
		}()

		a.reloadProject(p)
		if a.closing.Peek() == nil {
			t.Fatal("reloadProject did not prompt for running job")
		}
		r := a.closing.Peek()
		r.open.Set(false)
		r.onClose()

		if len(a.projects) != 1 {
			t.Fatalf("expected 1 reloaded project, got %d", len(a.projects))
		}
		q := a.projects[0]
		if q == p || q.Audit == nil {
			t.Fatalf("project not reloaded: %+v", q)
		}
		select {
		case <-cancelled:
		case <-time.After(5 * time.Second):
			t.Fatal("reloadProject did not cancel running job")
		}
		close(release)
		testutil.WaitFor(t, tt, "job finished", func() bool { return len(a.runningJobs()) == 0 })
		a.draining.Wait()
		if p.Local.SQL().Ping() == nil {
			t.Fatal("old reloaded project state remained open after draining")
		}
		if q.Local.SQL().Ping() != nil {
			t.Fatal("new reloaded project state was closed when old project drained")
		}

		a.audit.mu.Lock()
		routed := a.audit.projects[p.Prefix]
		a.audit.mu.Unlock()
		if routed != q {
			t.Fatalf("audit routing after old project drained = %p, want new project %p", routed, q)
		}
		a.Record(&a.conns[0].Config, audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'after-reload'"})
		events, err := q.Audit.Read(0, false)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(events, func(e audit.Event) bool { return e.Statement == "ROLLBACK" && e.Detail == "reload cleanup" }) {
			t.Fatalf("missing reload cleanup rollback entry: %+v", events)
		}
		if !slices.ContainsFunc(events, func(e audit.Event) bool { return e.Statement == "SELECT 'after-reload'" }) {
			t.Fatalf("missing post-reload entry: %+v", events)
		}
		if v, err := q.Audit.Verify(); err != nil || !v.Intact() {
			t.Fatalf("audit chain broken after reload: %+v %v", v, err)
		}
	})
}

// Quitting while a background connect is opening a file database — whether
// still in flight or already queued to apply on the UI thread — closes the
// opened store so the file is released before shutdown returns.
func TestShutdownClosesInFlightSQLiteConnect(t *testing.T) {
	assertFileReleased := func(t *testing.T, a *App, file string) {
		t.Helper()
		a.openMu.Lock()
		remaining := len(a.openStores)
		a.openMu.Unlock()
		if remaining != 0 {
			t.Fatalf("%d opened stores remained after shutdown", remaining)
		}
		if runtime.GOOS == "linux" {
			fds, err := os.ReadDir("/proc/self/fd")
			if err == nil {
				for _, fd := range fds {
					target, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name()))
					if err == nil && (target == file || strings.HasPrefix(target, file+" ")) {
						t.Fatalf("database file still open after shutdown: fd %s -> %s", fd.Name(), target)
					}
				}
			}
		}
		if err := os.Remove(file); err != nil {
			t.Fatalf("remove %s after shutdown: %v", file, err)
		}
	}

	t.Run("opened before shutdown without draining UI queue", func(t *testing.T) {
		a := newTestApp(t)
		file := writeSQL(t, "queued.sqlite", "")
		cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
		a.open(cn, cn.Config, false)
		a.storeOps.Wait()

		a.openMu.Lock()
		n := len(a.openStores)
		a.openMu.Unlock()
		if n != 1 {
			t.Fatalf("expected 1 unclaimed opened store before shutdown, got %d", n)
		}
		a.shutdown()
		if cn.Store != nil {
			t.Fatal("cn.Store unexpectedly populated without UI drain")
		}
		assertFileReleased(t, a, file)
	})

	t.Run("in-flight open cancelled by shutdown", func(t *testing.T) {
		for range 5 {
			a := newTestApp(t)
			file := writeSQL(t, "inflight.sqlite", "")
			cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
			a.open(cn, cn.Config, false)
			a.shutdown()
			assertFileReleased(t, a, file)
		}
	})
}
