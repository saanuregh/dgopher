package app

import (
	"bytes"
	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/netproxy"
	"dgopher/internal/project"
	"dgopher/internal/secretcmd"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAuditTrail(t *testing.T) {
	a := newTestApp(t)
	file := writeSQL(t, "audited.sqlite", "")
	cfg := db.Config{ID: "lite", Name: "Ledger", Engine: db.SQLite, Database: file, Env: db.Production}
	cn := addConn(a, cfg)
	tt := testutil.NewTester(t, a.viewMain, 1280, 820)
	connectNow(t, a, tt, cn)
	a.NewQueryTab(cn, "", "CREATE TABLE accounts (id INTEGER PRIMARY KEY, owner TEXT, balance INT);")
	w := a.focusedWindow()
	testutil.WaitFor(t, tt, "tab", func() bool { return w.tabs().Len() == 1 })
	q := w.tabs().At(0).(*query.Tab)
	testutil.SetCaret(tt, q.Editor, 3)
	q.Run(query.RunStatement)
	// Production asks inside the run, a frame or more later.
	testutil.WaitFor(t, tt, "the CREATE's question", func() bool { return a.confirm.Peek() != nil })
	cf := a.confirm.Peek()
	cf.Answered = true
	cf.Open.Set(false)
	cf.OnConfirm()
	a.confirm.Clear()
	testutil.WaitFor(t, tt, "create", func() bool { return !q.Running && q.Tx != db.TxNone })
	q.FinishTx(true, func(error) {})

	testutil.WaitFor(t, tt, "commit", func() bool { return !q.Running && q.Tx == db.TxNone })
	// A statement with a secret, and one the read-only guard refuses.
	q.Editor.SetText("ALTER USER app WITH PASSWORD 'hunter2';")
	testutil.SetCaret(tt, q.Editor, 3)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the ALTER USER's question", func() bool { return a.confirm.Peek() != nil })
	// Cancelled: the question would cover the audit viewer, and the run
	// waiting for it would hold the editor.
	cf = a.confirm.Peek()
	cf.Answered = true
	cf.Open.Set(false)
	cf.OnCancel()
	a.confirm.Clear()
	testutil.WaitFor(t, tt, "the cancelled run", func() bool { return !q.Running })
	ro := cn.Config
	cn.Config.ReadOnly = true
	q.Editor.SetText("DELETE FROM accounts WHERE id = 1;")
	testutil.SetCaret(tt, q.Editor, 3)
	q.Run(query.RunStatement)
	a.clearAlerts()
	cn.Config = ro

	testutil.WaitFor(t, tt, "catalog reads to finish", func() bool { return len(cn.Loading) == 0 })
	tt.Frame()
	testutil.WaitFor(t, tt, "catalog reads settled", func() bool { return len(cn.Loading) == 0 })

	events := auditEvents(t, a)
	kinds := map[string]int{}
	for _, e := range events {
		kinds[e.Kind]++
		if strings.Contains(e.Statement, "hunter2") {
			t.Errorf("a secret reached the audit log: %q", e.Statement)
		}
		if e.Connection != "Ledger" || e.Environment != "production" || e.User == "" {
			t.Errorf("entry without its context: %+v", e)
		}
	}
	for _, k := range []string{audit.KindConnect, audit.KindConfirm, audit.KindStatement, audit.KindBlocked} {
		if kinds[k] == 0 {
			t.Errorf("no %s entry: %v", k, kinds)
		}
	}
	whole, err := a.projects[0].Audit.Verify()
	if err != nil || whole.Broken != 0 {
		t.Fatalf("verify: %+v %v", whole, err)
	}
	a.openAudit()
	testutil.WaitFor(t, tt, "audit viewer", func() bool { return len(a.dialogSlots.history.Peek().audit.events) == len(events) })
	a.dialogSlots.history.Peek().audit.row.Set(1)
	tt.Frame()
	testutil.Snapshot(t, tt, "audit")
	if err := tt.Click("Verify Integrity"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the check", func() bool { return tt.HasText(fmt.Sprintf("✓ Chain intact: %d entries", whole.Entries)) })
	a.projects[0].Local.SQL().Exec("UPDATE audit SET event = replace(event, 'Ledger', 'Ledgr') WHERE seq = 2")
	if err := tt.Click("Verify Integrity"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the broken chain", func() bool {
		return tt.HasText("✗ Entry 2: the entry was changed after it was written")
	})
}

func TestAuditGoesToTheConnectionsProject(t *testing.T) {
	a := newBareApp(t)
	p1, _ := a.addProject(newProjectDir(t, "one"))
	p2, _ := a.addProject(newProjectDir(t, "two"))
	c1 := a.addConn(p1, db.Config{Name: "a", Engine: db.SQLite, Database: ":memory:"})
	c2 := a.addConn(p2, db.Config{Name: "b", Engine: db.SQLite, Database: ":memory:"})
	a.Record(&c1.Config, audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'one'"})
	a.Record(&c2.Config, audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'two'"})
	for _, tc := range []struct {
		p    *project.Project
		want string
	}{{p1, "one"}, {p2, "two"}} {
		events, err := tc.p.Audit.Read(0, false)
		if err != nil || len(events) != 1 || !strings.Contains(events[0].Statement, tc.want) {
			t.Fatalf("%s: %+v %v", tc.p.Name, events, err)
		}
	}
	// Removed, a project's log takes no more entries, and its state file
	// is closed.
	a.dropProject(p1)
	if p1.Local.SQL().Ping() == nil {
		t.Fatal("the state file of a removed project is still open")
	}
	a.Record(&c1.Config, audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'late'"})
	if events, _ := p2.Audit.Read(0, false); len(events) != 1 {
		t.Fatalf("an entry went to another project: %+v", events)
	}
}

// Reloaded, a project records in its log as before, on its new state file.
func TestAuditAfterReload(t *testing.T) {
	a := newBareApp(t)
	p, _ := a.addProject(newProjectDir(t, "one"))
	cn := a.addConn(p, db.Config{Name: "a", Engine: db.SQLite, Database: ":memory:"})
	a.saveProject(p)
	a.Record(&cn.Config, audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'before'"})
	a.reloadProject(p)
	q := a.projects[0]
	if q == p || q.Audit == nil {
		t.Fatalf("not reloaded: %+v", q)
	}
	a.Record(&a.conns[0].Config, audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'after'"})
	events, err := q.Audit.Read(0, false)
	if err != nil || len(events) < 2 || !strings.Contains(events[0].Statement, "after") {
		t.Fatalf("%+v %v", events, err)
	}
	if v, err := q.Audit.Verify(); err != nil || !v.Intact() {
		t.Fatalf("%+v %v", v, err)
	}
}

// What a failing password command prints to stderr is shown, never
// audited.
func TestCommandStderrNotAudited(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	cn := addConn(a, db.Config{ID: "r", Name: "r", Engine: db.Redis, Host: "127.0.0.1", Port: 1,
		PasswordCommand: `sh -c 'echo "refused hunter2" >&2; exit 3'`})
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	if !strings.Contains(cn.Err, "hunter2") {
		t.Fatalf("the live error lost what the command printed: %q", cn.Err)
	}
	var log bytes.Buffer
	a.projects[0].Audit.Export(&log)
	if strings.Contains(log.String(), "hunter2") || !strings.Contains(log.String(), "the password command failed (exit 3)") {
		t.Fatalf("the audit log:\n%s", log.String())
	}
}

// A cloud identity's command failing keeps what it printed out of the audit
// log, though the text held a secret of the connection, which redacting
// the error takes out.
func TestIdentityStderrNotAudited(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte("#!/bin/sh\necho 'An error occurred: pin=4711 for proxy zzproxy-pass' >&2\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	cn := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", Database: "d",
		TLS: db.TLSVerifyFull, Identity: db.IdentityAWS, IdentityRegion: "eu-west-1",
		Proxy: db.ProxyConfig{Kind: netproxy.SOCKS5, Host: "127.0.0.1", Port: 1, Password: "zzproxy-pass"}})
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	if !strings.Contains(cn.Err, "pin=4711") {
		t.Fatalf("the live error lost what the command printed: %q", cn.Err)
	}
	var log bytes.Buffer
	a.projects[0].Audit.Export(&log)
	if strings.Contains(log.String(), "4711") || !strings.Contains(log.String(), "aws failed (exit 255)") {
		t.Fatalf("the audit log:\n%s", log.String())
	}
}

// An event's Err reaches the audit log without what a command printed to
// stderr, whichever site recorded it.
func TestRecordErrNotAudited(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "r", Name: "r", Engine: db.Redis, Host: "127.0.0.1", Port: 1})
	a.Record(&cn.Config, audit.Event{Kind: audit.KindBackup, Detail: "to a file",
		Err: fmt.Errorf("backup: %w", &secretcmd.CommandError{Command: "pg_dump", Status: 2, Stderr: "refused hunter2"})})
	events, err := a.projects[0].Audit.Read(1, false)
	if err != nil || len(events) != 1 {
		t.Fatalf("read %d events: %v", len(events), err)
	}
	if got := events[0].Error; strings.Contains(got, "hunter2") || !strings.Contains(got, "pg_dump failed (exit 2)") {
		t.Fatalf("the audit log keeps %q", got)
	}
}

// Every statement a connection sends is its project's traffic, the
// editor's and the app's own reads alike, redacted, in order before what
// is recorded after it.
func TestEverySendIsTraffic(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	cn := a.addConn(p, db.Config{Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "SELECT 41 + 1 AS v;")
	testutil.SetCaret(tt, q.Editor, len(q.Editor.Text())-2)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return resultRows(tt, q, 1) })
	a.recordSent(&cn.Config, db.Sent{Text: "ALTER USER u PASSWORD 'hunter2'", Args: 2})
	a.recordSent(&cn.Config, db.Sent{Redis: []string{"AUTH", "u", "hunter2"}})
	a.recordSent(&cn.Config, db.Sent{Redis: []string{"CONFIG", "SET", "requirepass", "hunter2"}, Err: errors.New("ERR Invalid argument 'hunter2' for CONFIG SET 'requirepass'")})
	a.recordSent(&cn.Config, db.Sent{Text: "INSERT INTO t VALUES " + strings.Repeat("('é'),", 2000)})
	events, err := p.Audit.Read(0, true)
	if err != nil {
		t.Fatal(err)
	}
	var sent, typed int64
	for _, e := range events {
		if strings.Contains(e.Statement, "hunter2") || strings.Contains(e.Error, "hunter2") {
			t.Errorf("a secret reached the traffic: stmt=%q err=%q", e.Statement, e.Error)
		}
		switch {
		case e.Kind == audit.KindTraffic && e.Statement == "SELECT 41 + 1 AS v" && e.Connection == "lite" && e.ConnectionID == cn.Config.ID:
			sent = e.Seq
		case e.Kind == audit.KindStatement && e.Statement == "SELECT 41 + 1 AS v":
			typed = e.Seq
		case e.Kind == audit.KindTraffic && strings.HasPrefix(e.Statement, "ALTER USER") && e.Params != "2 sent apart":
			t.Errorf("values sent apart: %+v", e)
		}
	}
	if long := events[0].Statement; len(long) > trafficTextMax+40 || !strings.HasSuffix(long, "… (14021 bytes)") || !utf8.ValidString(long) {
		t.Errorf("a long statement kept as %d bytes: …%q", len(long), long[max(0, len(long)-40):])
	}
	if sent == 0 || typed == 0 || sent > typed {
		t.Fatalf("traffic entry %d, typed entry %d: %+v", sent, typed, events)
	}
	if shown, _ := p.Audit.Read(0, false); slices.ContainsFunc(shown, func(e audit.Event) bool { return e.Kind == audit.KindTraffic }) {
		t.Fatal("traffic read without asking for it")
	}
	if v, err := p.Audit.Verify(); err != nil || !v.Intact() {
		t.Fatalf("%+v %v", v, err)
	}
}

// The audit log hides traffic until its box is ticked.
func TestAuditTrafficToggle(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	cfg := db.Config{ID: p.Prefix + "pg", Name: "pg", Engine: db.Postgres}
	a.recordSent(&cfg, db.Sent{Text: "SELECT relname FROM pg_class", Took: 3 * time.Millisecond})
	a.recordSent(&cfg, db.Sent{Text: "-- ping"})
	a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Sent: "SELECT 1"})
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.openAudit()
	v := a.dialogSlots.history.Peek().audit
	testutil.WaitFor(t, tt, "the log", func() bool { return v.read })
	if len(v.events) != 1 {
		t.Fatalf("traffic shown before it was asked for: %+v", v.events)
	}
	if err := tt.Click("Traffic"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the traffic", func() bool { return len(v.events) == 3 })
	tt.Frame()
	if !tt.HasText("SELECT relname FROM pg_class") {
		t.Fatal("the traffic does not show")
	}
	testutil.Snapshot(t, tt, "audit-traffic")
}

// A connection renamed while connected sends under its new name.
func TestTrafficFollowsRename(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	cn := a.addConn(p, db.Config{Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the connection", func() bool { return cn.DB() != nil })
	cn.Config.Name, cn.Config.Env = "ledger", db.Production
	relabel(cn)
	if _, err := cn.DB().SQL.Exec("SELECT 1"); err != nil {
		t.Fatal(err)
	}
	events, _ := p.Audit.Read(1, true)
	if len(events) != 1 || events[0].Connection != "ledger" || events[0].Environment != string(db.Production) {
		t.Fatalf("%+v", events)
	}
}

func TestAuditVerifiedBannerFormats(t *testing.T) {
	t.Parallel()
	if label, _ := auditVerifiedText(audit.Verification{Entries: 12, FirstSeq: 1}); label != "✓ Chain intact: 12 entries" {
		t.Fatalf("unrotated = %q", label)
	}
	if label, tip := auditVerifiedText(audit.Verification{Entries: 120, Archived: 100, ArchiveFiles: 4, FirstSeq: 1}); label != "✓ Chain intact: 120 entries (100 archived)" || !strings.Contains(tip, "4 files") {
		t.Fatalf("archived = %q / %q", label, tip)
	}
	if label, tip := auditVerifiedText(audit.Verification{Entries: 40, Archived: 20, ArchiveFiles: 1, FirstSeq: 51, PrunedThrough: 50}); label != "✓ Chain intact from #51: 40 entries (50 pruned)" || !strings.Contains(tip, "Entries 1–50") {
		t.Fatalf("pruned = %q / %q", label, tip)
	}
}

func TestAuditViewRendersPrunedBannerAndChip(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	oldTime := time.Now().UTC().Add(-60 * 24 * time.Hour)
	for i := range 3 {
		if _, err := p.Audit.Record(audit.Event{Kind: audit.KindStatement, Time: oldTime, Statement: fmt.Sprintf("SELECT %d", i+1)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Audit.Record(audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'live'"}); err != nil {
		t.Fatal(err)
	}
	p.Audit.SetRetentionDays(30)
	if err := p.Audit.Maintain(t.Context()); err != nil {
		t.Fatal(err)
	}

	tt := testutil.NewTester(t, a.viewMain, 1280, 820)
	a.openAudit()
	v := a.dialogSlots.history.Peek().audit
	testutil.WaitFor(t, tt, "pruned audit log", func() bool {
		return v.read && slices.ContainsFunc(v.events, func(e audit.Event) bool { return e.Kind == audit.KindPruned })
	})
	if err := tt.Click("Verify Integrity"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "pruned verification banner", func() bool {
		return tt.HasText("✓ Chain intact from #4: 2 entries (3 pruned)")
	})
	if !tt.HasText("pruned") {
		t.Fatalf("pruned chip missing: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "audit-pruned-light")
	tt.SetDark(true)
	tt.Frame()
	testutil.Snapshot(t, tt, "audit-pruned-dark")
}

// recordSent must never mutate the caller's Redis argument slice (which
// would race with concurrent callers or async Traffic flushes), and must
// scrub embedded URL/connection-string secrets, over-4096-byte secrets, and
// ACL !hash rules from both the recorded statement and error.
func TestRecordSentRedisAsyncSafeAndScrubbed(t *testing.T) {
	t.Parallel()
	a := newBareApp(t)
	p, _ := a.addProject(newProjectDir(t, "redis-audit"))
	cn := a.addConn(p, db.Config{Name: "r", Engine: db.Redis, Host: "127.0.0.1", Port: 6379})

	// 1. Caller's slice is never mutated even when an arg exceeds trafficTextMax,
	// and mutating the caller's slice immediately after recordSent does not race.
	bigVal := strings.Repeat("x", trafficTextMax+500)
	setArgs := []string{"SET", "k", bigVal}
	a.recordSent(&cn.Config, db.Sent{Redis: setArgs})
	if setArgs[2] != bigVal {
		t.Fatalf("recordSent mutated caller's Redis slice: len=%d, want %d", len(setArgs[2]), len(bigVal))
	}
	setArgs[2] = "reused-by-caller"

	// 2. When no project/audit exists, caller's slice is also untouched.
	noProjCfg := db.Config{ID: "unknown-prefix/1", Name: "missing", Engine: db.Redis}
	untouched := []string{"SET", "k", bigVal}
	a.recordSent(&noProjCfg, db.Sent{Redis: untouched})
	if untouched[2] != bigVal {
		t.Fatalf("recordSent mutated slice when project had no audit: len=%d", len(untouched[2]))
	}

	// 3. Embedded URL password and quoted connection-string password inside AUTH args.
	urlArgs := []string{"AUTH", "u", "postgres://a:innerpw@h"}
	a.recordSent(&cn.Config, db.Sent{Redis: urlArgs, Err: errors.New("ERR auth failed for innerpw")})
	urlArgs[2] = "mutated"

	connArgs := []string{"AUTH", "u", `host=h password='my secret pw'`}
	a.recordSent(&cn.Config, db.Sent{Redis: connArgs, Err: errors.New("ERR rejected my secret pw")})
	connArgs[2] = "mutated"

	// 4. Secret longer than trafficTextMax echoed in error is scrubbed in full.
	longSecret := strings.Repeat("s", trafficTextMax+200) + "tailsecret99"
	longArgs := []string{"CONFIG", "SET", "requirepass", longSecret}
	a.recordSent(&cn.Config, db.Sent{Redis: longArgs, Err: errors.New("ERR bad value " + longSecret)})
	if longArgs[3] != longSecret {
		t.Fatalf("recordSent mutated caller's long secret arg")
	}
	longArgs[3] = "mutated"

	// 5. ACL SETUSER !hash rule scrubbed from both statement and error.
	const hash = "5e884898da28047151d0e56f8dc6292773603d0d6aabbdd62a11ef721d1542d8"
	a.recordSent(&cn.Config, db.Sent{
		Redis: []string{"ACL", "SETUSER", "alice", "on", "!" + hash},
		Err:   errors.New("ERR invalid hash " + hash),
	})

	events, err := p.Audit.Read(0, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 5 {
		t.Fatalf("got %d traffic events, want 5: %+v", len(events), events)
	}
	for _, e := range events {
		for _, secret := range []string{"innerpw", "my secret pw", "tailsecret99", "5e8848"} {
			if strings.Contains(e.Statement, secret) || strings.Contains(e.Error, secret) {
				t.Errorf("secret %q leaked into audit event: stmt=%q err=%q", secret, e.Statement, e.Error)
			}
		}
		if strings.Contains(e.Statement, "reused-by-caller") || strings.Contains(e.Statement, "mutated") {
			t.Errorf("post-call caller mutation reached async audit event: %+v", e)
		}
	}
}
