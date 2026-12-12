package app

import (
	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/secretcmd"
	"dgopher/internal/state"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/query"
	"fmt"
	"strings"
	"testing"
)

func TestHistoryPerProject(t *testing.T) {
	t.Parallel()
	a := newBareApp(t)
	p1, _ := a.addProject(newProjectDir(t, "one"))
	p2, _ := a.addProject(newProjectDir(t, "two"))
	c1 := a.addConn(p1, db.Config{Name: "a", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(a.view, 1000, 700)
	q := newAppEditor(t, a, tt, c1, "SELECT 1;")
	testutil.SetCaret(tt, q.Editor, len(q.Editor.Text())-2)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return resultRows(tt, q, 1) })

	testutil.WaitFor(t, tt, "history", func() bool { h, _ := p1.Local.History(10); return len(h) == 1 })
	if h, _ := p2.Local.History(10); len(h) != 0 {
		t.Fatalf("another project's history: %+v", h)
	}
	a.openHistory()
	if a.dialogSlots.history == nil || a.dialogSlots.history.project != p1 {
		t.Fatal("the history did not open for the editor's project")
	}
}

func TestClearHistoryButton(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	if err := p.Local.AppendHistory(state.HistoryEntry{SQL: "SELECT 42", Connection: "x"}); err != nil {
		t.Fatal(err)
	}
	tt := testutil.NewTester(a.view, 1200, 800)
	a.openHistoryOf(p)
	testutil.WaitFor(t, tt, "entries", func() bool { return len(a.dialogSlots.history.entries) == 1 })
	if err := tt.Click("Clear History…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Clear"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if h, _ := p.Local.History(10); len(h) != 0 {
		t.Fatalf("history left: %+v", h)
	}
}

// What a person ran goes to the audit log and the history in one record:
// the history entry names its audit entry, and keeps of an identity
// command's failure what the audit log keeps, not what it printed.
func TestRecordTypedLinksHistoryToAudit(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	cfg := db.Config{ID: p.Prefix + "pg", Name: "pg"}
	a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Database: "shop", Sent: "SELECT ? + 1", Typed: "SELECT :n + 1", Params: ":n = 1", Rows: 1, History: true})
	ce := &secretcmd.CommandError{Command: "aws", Status: 254, Stderr: "profile secret-hunter2 has expired"}
	err := fmt.Errorf("could not connect: %w", fmt.Errorf("%s: %w", db.IdentityAWS.Label(), ce))
	a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Sent: "SELECT 2", Err: err, History: true})
	a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Sent: "SELECT 3"})
	h, _ := p.Local.History(0)
	events, _ := p.Audit.Read(0, false)
	if len(h) != 2 || len(events) != 3 {
		t.Fatalf("history %+v, audit %+v", h, events)
	}
	if h[1].SQL != "SELECT :n + 1\n-- parameters: :n = 1" || h[1].AuditSeq != events[2].Seq || events[2].Typed != "SELECT :n + 1" || events[2].Origin != audit.OriginTyped {
		t.Errorf("first: %+v, its audit entry %+v", h[1], events[2])
	}
	if strings.Contains(h[0].Error, "hunter2") || h[0].Error != secretcmd.AuditText(err) || h[0].Error != events[1].Error || h[0].AuditSeq != events[1].Seq {
		t.Errorf("failed: %+v, its audit entry %+v", h[0], events[1])
	}
}

// A query in the history shows its audit entry, with what was typed and
// what was sent; ⌘⇧A opens the same dialog on the audit log.
func TestHistoryShowsAuditEntry(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	cfg := db.Config{ID: p.Prefix + "pg", Name: "pg"}
	a.RecordRun(cfg, audit.KindStatement, "", "SELECT version()", 1, 0, nil)
	a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Sent: "SELECT 2 AS v", Typed: "SELECT ${c} AS v", History: true})
	a.RecordRun(cfg, audit.KindStatement, "", "SELECT 3", 1, 0, nil)
	tt := testutil.NewTester(a.view, 1200, 800)
	a.openHistoryOf(p)
	testutil.WaitFor(t, tt, "entries", func() bool { return len(a.dialogSlots.history.entries) == 1 })
	a.dialogSlots.history.row = 0
	tt.Frame()
	testutil.Snapshot(t, tt, "history-queries")
	if err := tt.Click("Show in Audit Log"); err != nil {
		t.Fatal(err)
	}
	v := a.dialogSlots.history.audit
	testutil.WaitFor(t, tt, "the audit entry", func() bool { return v.read && v.row >= 0 })
	if e := v.shown()[v.row]; a.dialogSlots.history.tab != historyAudit || e.Seq != 2 || e.Typed != "SELECT ${c} AS v" {
		t.Fatalf("tab %d, chosen %+v", a.dialogSlots.history.tab, e)
	}
	tt.Frame()
	if !tt.HasText("SELECT ${c} AS v") || !tt.HasText("SELECT 2 AS v") {
		t.Fatal("the entry does not show what was typed and what was sent")
	}
	testutil.Snapshot(t, tt, "history-audit")
	v.origin = 2
	if got := v.shown(); len(got) != 2 || got[0].Origin != audit.OriginApp {
		t.Fatalf("the app's entries: %+v", got)
	}
	a.dialogSlots.history.open = false
	tt.Frame()
	a.openAudit()
	if a.dialogSlots.history == nil || a.dialogSlots.history.tab != historyAudit || a.dialogSlots.history.audit == nil {
		t.Fatal("⌘⇧A did not open the audit log's tab")
	}
}

// A project that could not be read shows why in both tabs, and has no
// history to clear.
func TestHistoryOfUnreadProject(t *testing.T) {
	t.Parallel()
	a := newBareApp(t)
	p := &project.Project{Name: "broken", Err: "dgopher.json: not valid JSON"}
	tt := testutil.NewTester(a.view, 1200, 800)
	a.openAuditOf(p)
	tt.Frame()
	if !tt.HasText("The project could not be read: dgopher.json: not valid JSON") {
		t.Fatal("the audit tab does not say why")
	}
	a.dialogSlots.history.showQueries(a)
	tt.Frame()
	if err := tt.Click("Clear History…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.closing != nil || !tt.HasText("The project could not be read: dgopher.json: not valid JSON") {
		t.Fatalf("clearing an unread project's history was offered: %+v", a.closing)
	}
}
