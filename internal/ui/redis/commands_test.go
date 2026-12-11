package redis

import (
	"slices"
	"strings"
	"testing"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/testutil"
)

// A command the policy refuses is recorded as blocked, reported, and
// neither asked about nor run.
func TestGuardedRunBlocksRefusedCommand(t *testing.T) {
	f := newFakeRedis(t, nil)
	a, _, cn, r := openFake(t, f, db.Development)
	cn.Config.ReadOnly = true
	args := []string{"SET", "k", "v"}
	var refused string
	ran := false
	r.guardedRun(guardedCommand{
		verdict: safety.ReviewRedis(&cn.Config, cn.KV(), args),
		logged:  "SET k v", refused: func(why string) { refused = why },
		title: "Run SET?", action: "Run", preview: "SET k v",
		run: func() { ran = true },
	})
	if ran || a.Confirm != nil || refused == "" {
		t.Fatalf("a refused command ran %v, asked %+v, reported %q", ran, a.Confirm, refused)
	}
	if n := len(a.Events); n == 0 || a.Events[n-1].Kind != audit.KindBlocked || a.Events[n-1].Statement != "SET k v" {
		t.Fatalf("the refusal was not recorded: %+v", a.Events)
	}
}

// A command run through the helper is audited with its secrets hidden.
func TestGuardedRunAuditsRedacted(t *testing.T) {
	f := newFakeRedis(t, func(args []string) any {
		if strings.EqualFold(args[0], "CONFIG") {
			return fakeStatus("OK")
		}
		return unhandled{}
	})
	a, tt, _, r := openFake(t, f, db.Development)
	r.write([]string{"CONFIG", "SET", "requirepass", "hunter2"}, nil)
	if a.Confirm != nil {
		a.Confirm.OnConfirm()
		a.Confirm = nil
	}
	testutil.WaitFor(t, tt, "the audit", func() bool {
		return slices.ContainsFunc(a.RecordedEvents(), func(e audit.Event) bool { return strings.HasPrefix(e.Statement, "CONFIG SET") })
	})
	for _, e := range a.RecordedEvents() {
		if strings.Contains(e.Statement, "hunter2") {
			t.Fatalf("the audit holds the secret: %q", e.Statement)
		}
	}
	if len(f.SentNamed("CONFIG")) != 1 {
		t.Fatalf("CONFIG SET was not sent once: %v", f.Sent())
	}
}

// A risky command asks first with the site's title and preview, and runs
// only once the user agrees.
func TestGuardedRunAsksOnRisk(t *testing.T) {
	f := newFakeRedis(t, nil)
	a, tt, cn, r := openFake(t, f, db.Production)
	args := []string{"SET", "k", "v"}
	ran := false
	r.guardedRun(guardedCommand{
		verdict: safety.ReviewRedis(&cn.Config, cn.KV(), args),
		logged:  "SET k v", refused: func(string) { t.Fatal("refused") },
		title: "Run SET on Cache?", action: "Run", preview: "SET k v",
		run: func() { ran = true },
	})
	if ran || a.Confirm == nil || a.Confirm.Title != "Run SET on Cache?" || a.Confirm.Preview != "SET k v" || a.Confirm.Action != "Run" {
		t.Fatalf("a production write ran %v without the right question: %+v", ran, a.Confirm)
	}
	a.Confirm.OnConfirm()
	tt.Frame()
	if !ran {
		t.Fatal("agreeing did not run the command")
	}
}
