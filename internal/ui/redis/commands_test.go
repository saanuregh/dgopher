package redis

import (
	"os"
	"path/filepath"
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

// Post-confirm callbacks fail cleanly when the connection disconnects
// (KV() == nil) and refuse writes when the connection flips to ReadOnly while
// the confirmation dialog is open.
func TestRedisPostConfirmNilKVAndReadOnly(t *testing.T) {
	t.Run("nil KV fails cleanly without panic", func(t *testing.T) {
		f := newFakeRedis(t, nil)
		a, _, cn, r := openFake(t, f, db.Production)
		origStore := cn.Store

		confirmWithNilKV := func(name string, trigger func()) {
			t.Helper()
			cn.Store = origStore
			a.Confirm = nil
			trigger()
			if a.Confirm == nil {
				t.Fatalf("%s: expected confirmation dialog", name)
			}
			cn.Store = nil
			cb := a.Confirm.OnConfirm
			a.Confirm = nil
			cb()
		}

		// 1. review
		prevErrs := len(a.Errors)
		confirmWithNilKV("review", func() { r.write([]string{"SET", "k", "v"}, nil) })
		if len(a.Errors) == prevErrs || !strings.Contains(a.Errors[len(a.Errors)-1], "not connected") {
			t.Fatalf("review nil KV: errors=%v", a.Errors)
		}

		// 2. runConsole
		r.consoleLog.Set(nil)
		confirmWithNilKV("runConsole", func() { r.runConsole("SET k v") })
		if log := r.consoleLog.Peek(); len(log) == 0 || !strings.Contains(log[len(log)-1].text, "not connected") {
			t.Fatalf("runConsole nil KV: log=%+v", log)
		}

		// 3. startCommandFile
		cmdPath := filepath.Join(t.TempDir(), "cmd.redis")
		if err := os.WriteFile(cmdPath, []byte("SET k v\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r.consoleLog.Set(nil)
		confirmWithNilKV("startCommandFile", func() { r.runCommandFile(cmdPath) })
		if log := r.consoleLog.Peek(); r.file.Peek() != nil || len(log) == 0 || !strings.Contains(log[len(log)-1].text, "not connected") {
			t.Fatalf("startCommandFile nil KV: file=%v log=%+v", r.file.Peek(), log)
		}

		// 4. deleteKeys
		r.openBulk(bulkDelete)
		b := r.bulk.Peek()
		b.counted.Set("k*")
		b.count.Set(2)
		confirmWithNilKV("deleteKeys", func() { r.deleteKeys(b) })
		if b.running.Peek() || !strings.Contains(b.err.Peek(), "not connected") {
			t.Fatalf("deleteKeys nil KV: running=%v err=%q", b.running.Peek(), b.err.Peek())
		}

		// 5. importKeys
		r.openBulk(bulkImport)
		b = r.bulk.Peek()
		val := "v"
		b.path.Set(filepath.Join(t.TempDir(), "in.jsonl"))
		b.dumps.Set([]db.KeyDump{{Key: "k", Type: "string", String: &val}})
		b.replace.Set(true)
		confirmWithNilKV("importKeys", func() { r.importKeys(b) })
		if b.running.Peek() || !strings.Contains(b.err.Peek(), "not connected") {
			t.Fatalf("importKeys nil KV: running=%v err=%q", b.running.Peek(), b.err.Peek())
		}

		// 6. resetSlowLog
		r.slow.err.Set("")
		confirmWithNilKV("resetSlowLog", func() { r.resetSlowLog() })
		if !strings.Contains(r.slow.err.Peek(), "not connected") {
			t.Fatalf("resetSlowLog nil KV: err=%q", r.slow.err.Peek())
		}

		// 7. runMonitor
		r.monitor.err.Set("")
		confirmWithNilKV("startMonitor", func() { r.startMonitor() })
		if r.monitor.cancel != nil || !strings.Contains(r.monitor.err.Peek(), "not connected") {
			t.Fatalf("runMonitor nil KV: cancel=%v err=%q", r.monitor.cancel != nil, r.monitor.err.Peek())
		}

		// 8. analyseMemory
		r.memory.err.Set("")
		confirmWithNilKV("startAnalysis", func() { r.startAnalysis() })
		if r.memory.cancel != nil || !strings.Contains(r.memory.err.Peek(), "not connected") {
			t.Fatalf("analyseMemory nil KV: cancel=%v err=%q", r.memory.cancel != nil, r.memory.err.Peek())
		}

		// 9. loadWhole
		r.selected.Set("big")
		r.info.Set(db.KeyInfo{Length: loadWholeAsk + 1})
		r.loadingKey.Set(false)
		r.keyErr.Set("")
		confirmWithNilKV("askLoadWhole", func() { r.askLoadWhole() })
		if r.loadingKey.Peek() || !strings.Contains(r.keyErr.Peek(), "not connected") {
			t.Fatalf("loadWhole nil KV: loading=%v err=%q", r.loadingKey.Peek(), r.keyErr.Peek())
		}

		// 10. listenTo
		cn.Store = nil
		r.pubsub.err.Set("")
		r.listenTo("news")
		if r.pubsub.cancel != nil || !strings.Contains(r.pubsub.err.Peek(), "not connected") {
			t.Fatalf("listenTo nil KV: cancel=%v err=%q", r.pubsub.cancel != nil, r.pubsub.err.Peek())
		}

		cn.Store = origStore
	})

	t.Run("ReadOnly flip during confirm blocks and audits", func(t *testing.T) {
		f := newFakeRedis(t, func(args []string) any {
			return fakeStatus("OK")
		})
		a, tt, cn, r := openFake(t, f, db.Production)
		testutil.WaitFor(t, tt, "initial scan", func() bool { return !r.scanning.Peek() })

		confirmWithReadOnly := func(name string, trigger func()) {
			t.Helper()
			cn.Config.ReadOnly = false
			a.Confirm = nil
			beforeBlocked := countBlocked(a.RecordedEvents())
			trigger()
			if a.Confirm == nil {
				t.Fatalf("%s: expected confirmation dialog", name)
			}
			cn.Config.ReadOnly = true
			cb := a.Confirm.OnConfirm
			a.Confirm = nil
			cb()
			tt.Frame()
			if countBlocked(a.RecordedEvents()) != beforeBlocked+1 {
				t.Fatalf("%s: expected KindBlocked audit event", name)
			}
		}

		// 1. review (with fallback)
		prevErrs := len(a.Errors)
		confirmWithReadOnly("review", func() {
			r.review([]string{"UNLINK", "k"}, []string{"DEL", "k"}, "", nil)
		})
		if len(a.Errors) == prevErrs || !strings.Contains(a.Errors[len(a.Errors)-1], "Not allowed") {
			t.Fatalf("review ReadOnly flip: errors=%v", a.Errors)
		}

		// 2. runConsole
		r.consoleLog.Set(nil)
		confirmWithReadOnly("runConsole", func() { r.runConsole("SET k v") })
		if log := r.consoleLog.Peek(); len(log) == 0 || !strings.HasPrefix(log[len(log)-1].text, "(refused)") {
			t.Fatalf("runConsole ReadOnly flip: log=%+v", log)
		}

		// 3. deleteKeys
		r.openBulk(bulkDelete)
		b := r.bulk.Peek()
		b.counted.Set("k*")
		b.count.Set(2)
		confirmWithReadOnly("deleteKeys", func() { r.deleteKeys(b) })
		if b.running.Peek() || b.err.Peek() == "" {
			t.Fatalf("deleteKeys ReadOnly flip: running=%v err=%q", b.running.Peek(), b.err.Peek())
		}

		// 4. importKeys
		r.openBulk(bulkImport)
		b = r.bulk.Peek()
		val := "v"
		b.path.Set(filepath.Join(t.TempDir(), "in.jsonl"))
		b.dumps.Set([]db.KeyDump{{Key: "k", Type: "string", String: &val}})
		b.replace.Set(true)
		confirmWithReadOnly("importKeys", func() { r.importKeys(b) })
		if b.running.Peek() || b.err.Peek() == "" {
			t.Fatalf("importKeys ReadOnly flip: running=%v err=%q", b.running.Peek(), b.err.Peek())
		}

		// 5. resetSlowLog
		r.slow.err.Set("")
		confirmWithReadOnly("resetSlowLog", func() { r.resetSlowLog() })
		if r.slow.err.Peek() == "" {
			t.Fatal("resetSlowLog ReadOnly flip: expected error")
		}

		for _, cmd := range []string{"SET", "UNLINK", "DEL", "SLOWLOG"} {
			if sent := f.SentNamed(cmd); len(sent) > 0 {
				t.Fatalf("ReadOnly flip still sent %s: %v", cmd, sent)
			}
		}
	})
}

func countBlocked(events []audit.Event) int {
	n := 0
	for _, e := range events {
		if e.Kind == audit.KindBlocked {
			n++
		}
	}
	return n
}

func TestNewKeyNXNilAndZSetScoreValidation(t *testing.T) {
	t.Run("SET NX nil reports already exists and skips then", func(t *testing.T) {
		f := newFakeRedis(t, func(args []string) any {
			if strings.EqualFold(args[0], "SET") {
				return nil // NX nil reply: key already exists
			}
			return unhandled{}
		})
		a, tt, _, r := openFake(t, f, db.Development)
		r.newKey.Set(newNewKeyForm())
		tt.Frame()
		form := r.newKey.Peek()
		form.typ.Set("string")
		form.key.Set("existing")
		form.value.Set("val")
		tt.Frame()
		if err := tt.Click("Create"); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "SET NX error", func() bool { return len(a.Reports) > 0 || r.selected.Peek() == "existing" })
		if len(a.Reports) == 0 || !strings.Contains(a.Reports[len(a.Reports)-1].Detail, "already exists: nothing was created") {
			t.Fatalf("expected already-exists error report, got reports=%+v selected=%q", a.Reports, r.selected.Peek())
		}
		if r.selected.Peek() == "existing" {
			t.Fatal("then callback opened existing key despite NX nil reply")
		}
	})

	t.Run("zset score validation rejects invalid and non-finite scores", func(t *testing.T) {
		f := newFakeRedis(t, func(args []string) any {
			if strings.EqualFold(args[0], "ZADD") {
				return int64(1)
			}
			return unhandled{}
		})
		_, tt, _, r := openFake(t, f, db.Development)
		r.newKey.Set(newNewKeyForm())
		tt.Frame()
		form := r.newKey.Peek()
		form.typ.Set("zset")
		form.key.Set("scores")
		form.value.Set("alice")
		tt.Frame()

		for _, bad := range []string{"", "abc", "NaN", "Inf", "+Inf", "-Inf"} {
			form.field.Set(bad)
			tt.Frame()
			if err := tt.Click("Create"); err != nil {
				t.Fatalf("score %q: click Create: %v", bad, err)
			}
			tt.Frame()
			if !form.open.Peek() {
				t.Fatalf("score %q: modal closed on invalid score", bad)
			}
			if !tt.HasText("Score must be a finite number.") {
				t.Fatalf("score %q: missing validation error text: %v", bad, tt.Texts())
			}
			if len(f.SentNamed("ZADD")) > 0 {
				t.Fatalf("score %q: sent ZADD %v", bad, f.SentNamed("ZADD"))
			}
		}

		// Valid finite score succeeds.
		form.field.Set("42.5")
		tt.Frame()
		if err := tt.Click("Create"); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, tt, "ZADD sent", func() bool { return len(f.SentNamed("ZADD")) == 1 })
		if got := f.SentNamed("ZADD")[0]; !slices.Equal(got, []string{"ZADD", "scores", "42.5", "alice"}) {
			t.Fatalf("ZADD args = %q", got)
		}
	})
}
