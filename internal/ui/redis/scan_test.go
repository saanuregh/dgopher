package redis

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
)

// A scan that runs out of time keeps the keys it found and goes on from
// where it stopped, and still counts the database's keys.
func TestScanTimeoutKeepsKeysFound(t *testing.T) {
	var scans atomic.Int32
	f := newFakeRedis(t, func(args []string) any {
		switch args[0] {
		case "SCAN":
			n := scans.Add(1)
			if args[1] == "0" {
				return []any{"5", []string{"a", "b", "c"}}
			}
			if n == 2 {
				time.Sleep(600 * time.Millisecond)
			}
			return []any{"0", []string{"d"}}
		case "DBSIZE":
			return int64(4)
		}
		return unhandled{}
	})
	scanTimeout = 200 * time.Millisecond
	t.Cleanup(func() { scanTimeout = 30 * time.Second })
	_, tt, _, r := openFake(t, f, db.Staging)
	testutil.WaitFor(t, tt, "the scan", func() bool { return !r.scanning.Peek() && (r.scanErr.Peek() != "" || len(r.keys) > 0) })
	if !slices.Equal(r.keys, []string{"a", "b", "c"}) || r.cursor.Cursor != 5 || r.scanDone.Peek() {
		t.Fatalf("after the timeout: keys %v, cursor %+v, done %v", r.keys, r.cursor, r.scanDone.Peek())
	}
	if r.scanErr.Peek() == "" || r.dbsize.Peek() != 4 {
		t.Fatalf("error %q, dbsize %d", r.scanErr.Peek(), r.dbsize.Peek())
	}
	r.scan()
	testutil.WaitFor(t, tt, "Scan More", func() bool { return !r.scanning.Peek() && r.scanDone.Peek() })
	if !slices.Equal(r.keys, []string{"a", "b", "c", "d"}) || r.scanErr.Peek() != "" {
		t.Fatalf("after Scan More: keys %v, error %q", r.keys, r.scanErr.Peek())
	}
}

// rescan while a scan is already in flight cancels the old scan, ignores its
// late results, and runs the new pattern's scan immediately.
func TestRescanCancelsInFlightScan(t *testing.T) {
	firstStarted := make(chan struct{})
	var firstOnce sync.Once
	f := newFakeRedis(t, func(args []string) any {
		switch args[0] {
		case "SCAN":
			pattern := ""
			for i := 2; i+1 < len(args); i += 2 {
				if args[i] == "MATCH" {
					pattern = args[i+1]
				}
			}
			if pattern == "new:*" {
				return []any{"0", []string{"new:1", "new:2"}}
			}
			firstOnce.Do(func() { close(firstStarted) })
			time.Sleep(250 * time.Millisecond)
			return []any{"0", []string{"old:1", "old:2"}}
		case "DBSIZE":
			return int64(4)
		}
		return unhandled{}
	})
	_, tt, _, r := openFake(t, f, db.Development)
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("initial scan did not start")
	}
	if !r.scanning.Peek() {
		t.Fatal("expected initial scan to be in flight")
	}
	r.pattern = "new:*"
	r.rescan()
	testutil.WaitFor(t, tt, "new scan to finish", func() bool { return !r.scanning.Peek() && r.scanDone.Peek() })
	// Wait past the old scan's sleep so any unguarded late callback would land.
	time.Sleep(350 * time.Millisecond)
	tt.Frame()
	if !slices.Equal(r.keys, []string{"new:1", "new:2"}) {
		t.Fatalf("after rescan during active scan: got keys %v, want [new:1 new:2]", r.keys)
	}
}
