package redis

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
)

// Deleting keys stopped by the user says so in words, with the count
// deleted.
func TestStoppedBulkDeleteSaysSo(t *testing.T) {
	f := newFakeRedis(t, func(args []string) any {
		switch strings.ToUpper(args[0]) {
		case "SCAN":
			return []any{"7", []string{"a", "b"}}
		case "UNLINK", "DEL":
			time.Sleep(150 * time.Millisecond)
			return int64(len(args) - 1)
		}
		return unhandled{}
	})
	a, tt, _, r := openFake(t, f, db.Development)
	r.openBulk(bulkDelete)
	b := r.bulk.Peek()
	b.counted.Set("x*")
	b.count.Set(4)
	r.deleteKeys(b)
	a.Confirm.OnConfirm()
	a.Confirm = nil
	testutil.WaitFor(t, tt, "a deletion", func() bool { return b.done.Peek() > 0 })
	b.cancel()
	testutil.WaitFor(t, tt, "the stop", func() bool { return !b.running.Peek() })
	if errText := b.err.Peek(); !strings.HasPrefix(errText, "Stopped after ") || strings.Contains(errText, "context") {
		t.Fatalf("stopped: %q", errText)
	}
}

// Bulk failure notifications omit raw server and OS error text, matching
// console notifications so sensitive key names or paths do not leak.
func TestNotifyBulkOmitsRawErrorText(t *testing.T) {
	f := newFakeRedis(t, func(args []string) any {
		switch strings.ToUpper(args[0]) {
		case "SCAN":
			return []any{"0", []string{"secret:key"}}
		case "UNLINK", "DEL":
			return errors.New("ERR NOPERM for key secret-delete-detail")
		case "TYPE":
			return fakeStatus("string")
		case "EXISTS":
			return int64(0)
		case "GET":
			return errors.New("ERR secret-export-detail")
		case "WATCH", "MULTI", "SET":
			return errors.New("ERR secret-import-detail")
		}
		return unhandled{}
	})
	a, tt, _, r := openFake(t, f, db.Development)

	// 1. Delete failure
	r.openBulk(bulkDelete)
	b := r.bulk.Peek()
	b.counted.Set("secret:*")
	b.count.Set(1)
	r.deleteKeys(b)
	a.Confirm.OnConfirm()
	a.Confirm = nil
	testutil.WaitFor(t, tt, "delete failure notice", func() bool { return len(a.Notified) == 1 })

	// 2. Export failure (OS error with full path)
	missingDir := filepath.Join(t.TempDir(), "missing-secret-dir")
	b.pattern.Set("secret:*")
	b.path.Set(filepath.Join(missingDir, "keys.jsonl"))
	r.exportKeys(b)
	testutil.WaitFor(t, tt, "export failure notice", func() bool { return len(a.Notified) == 2 })

	// 3. Import failure (server error)
	b.kind = bulkImport
	b.path.Set(filepath.Join(t.TempDir(), "import.jsonl"))
	val := "v"
	b.dumps.Set([]db.KeyDump{{Key: "secret:key", Type: "string", String: &val}})
	r.importKeys(b)
	if a.Confirm != nil {
		a.Confirm.OnConfirm()
		a.Confirm = nil
	}
	testutil.WaitFor(t, tt, "import failure notice", func() bool { return len(a.Notified) == 3 })

	cases := []struct {
		title     string
		wantBody  string
		forbidden []string
	}{
		{"Delete failed", "Cache · keys on Cache", []string{"secret-delete-detail", "NOPERM"}},
		{"Export failed", "keys.jsonl", []string{"missing-secret-dir", "no such file", "secret-export-detail"}},
		{"Import failed", "import.jsonl", []string{"secret-import-detail", "secret:key"}},
	}
	for i, c := range cases {
		n := a.Notified[i]
		if n.Title != c.title || !strings.Contains(n.Body, c.wantBody) {
			t.Errorf("notice %d: got %+v, want title %q and body containing %q", i, n, c.title, c.wantBody)
		}
		for _, bad := range c.forbidden {
			if strings.Contains(n.Body, bad) {
				t.Errorf("notice %d leaked raw error text %q in %q", i, bad, n.Body)
			}
		}
	}
}

// Close cancels a running bulk operation, and analyseMemory ignores re-entrant
// calls while an analysis is already running.
func TestCloseCancelsBulkAndAnalyseMemoryNoReentry(t *testing.T) {
	t.Run("Close cancels running bulk", func(t *testing.T) {
		f := newFakeRedis(t, func(args []string) any {
			switch strings.ToUpper(args[0]) {
			case "SCAN":
				return []any{"7", []string{"a", "b"}}
			case "UNLINK", "DEL":
				time.Sleep(150 * time.Millisecond)
				return int64(len(args) - 1)
			}
			return unhandled{}
		})
		a, tt, _, r := openFake(t, f, db.Development)
		r.openBulk(bulkDelete)
		b := r.bulk.Peek()
		b.counted.Set("x*")
		b.count.Set(4)
		r.deleteKeys(b)
		a.Confirm.OnConfirm()
		a.Confirm = nil
		testutil.WaitFor(t, tt, "bulk delete started", func() bool { return b.running.Peek() && b.done.Peek() > 0 })

		r.Close()
		testutil.WaitFor(t, tt, "bulk delete cancelled by Close", func() bool { return !b.running.Peek() })
		if errText := b.err.Peek(); !strings.HasPrefix(errText, "Stopped after ") {
			t.Fatalf("after Close: b.err = %q, want Stopped after ...", errText)
		}
	})

	t.Run("analyseMemory ignores re-entry", func(t *testing.T) {
		var analysisActive atomic.Bool
		var analysisScans atomic.Int32
		started := make(chan struct{})
		release := make(chan struct{})
		var startOnce sync.Once
		f := newFakeRedis(t, func(args []string) any {
			switch strings.ToUpper(args[0]) {
			case "SCAN":
				if !analysisActive.Load() {
					return []any{"0", []string{}}
				}
				if analysisScans.Add(1) == 1 {
					startOnce.Do(func() { close(started) })
					select {
					case <-release:
					case <-time.After(2 * time.Second):
					}
				}
				return []any{"0", []string{}}
			case "DBSIZE":
				return int64(0)
			}
			return unhandled{}
		})
		_, tt, _, r := openFake(t, f, db.Development)
		testutil.WaitFor(t, tt, "initial scan done", func() bool { return !r.scanning.Peek() && r.scanDone.Peek() })

		analysisActive.Store(true)
		r.analyseMemory()
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("first analyseMemory did not start")
		}
		// Re-entrant call while first analysis is running must be ignored.
		r.analyseMemory()
		time.Sleep(100 * time.Millisecond)
		if got := analysisScans.Load(); got != 1 {
			close(release)
			t.Fatalf("re-entrant analyseMemory started %d scans, want 1", got)
		}
		close(release)
		testutil.WaitFor(t, tt, "analyseMemory done", func() bool { return r.memory.cancel == nil })
	})
}
