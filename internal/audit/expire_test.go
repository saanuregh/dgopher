package audit_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dgopher/internal/audit"
)

func TestArchiveRetentionExpiryAndCrashIdempotency(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	archDir := filepath.Join(dir, "audit")
	d := openState(t, dir)

	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var nowNano atomic.Int64
	nowNano.Store(base.Add(-100 * 24 * time.Hour).UnixNano())
	l := openLogWith(t, d,
		audit.WithArchiveDir(archDir),
		audit.WithLimits(15, 7, 1000),
		audit.WithNow(func() time.Time { return time.Unix(0, nowNano.Load()).UTC() }),
	)

	// 8 entries at -100d (Archive 1: 1..8), 8 entries at -50d (Archive 2: 9..16),
	// 14 entries at -5d (Archive 3: 17..24 + live).
	for i := range 8 {
		if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("old1 %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	nowNano.Store(base.Add(-50 * 24 * time.Hour).UnixNano())
	for i := range 8 {
		if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("old2 %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	nowNano.Store(base.Add(-5 * 24 * time.Hour).UnixNano())
	for i := range 14 {
		if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("recent %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	nowNano.Store(base.UnixNano())
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	names := listArchiveNames(t, archDir)
	if len(names) != 3 {
		t.Fatalf("expected 3 archives before retention, got %v", names)
	}

	// Copy Archive 2 bytes for crash-recovery test later, and set recent mtime
	// on Archive 1 to prove expiry inspects actual Event.Time rather than mtime.
	arch2Path := filepath.Join(archDir, names[1])
	arch2Bytes, err := os.ReadFile(arch2Path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(archDir, names[0]), base, base); err != nil {
		t.Fatal(err)
	}

	// Enable 30-day retention: Archives 1 and 2 expire; Archive 3 stays.
	// Also tests separate KindRotated vs KindPruned ThroughSeq monotonicity:
	// KindRotated(24) was appended before KindPruned(8) and KindPruned(16).
	l.SetRetentionDays(30)
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	names = listArchiveNames(t, archDir)
	if len(names) != 1 || names[0] != "audit-000000000017-000000000024.jsonl.gz" {
		t.Fatalf("remaining archives = %v", names)
	}

	v, err := l.Verify()
	if err != nil || !v.Intact() || v.Full() {
		t.Fatalf("verify after prune = %+v, err = %v", v, err)
	}
	if v.FirstSeq != 17 || v.PrunedThrough != 16 || v.ArchiveFiles != 1 || v.Archived != 8 {
		t.Fatalf("verify pruned metadata = %+v", v)
	}

	// Export of pruned log also verifies cleanly with VerifyFile.
	var buf bytes.Buffer
	if err := l.Export(&buf); err != nil {
		t.Fatal(err)
	}
	expPath := filepath.Join(t.TempDir(), "pruned.jsonl")
	if err := os.WriteFile(expPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	ev, err := audit.VerifyFile(expPath)
	if err != nil || !ev.Intact() || ev.Full() || ev.FirstSeq != 17 || ev.PrunedThrough != 16 || ev.Entries != v.Entries {
		t.Fatalf("VerifyFile pruned = %+v, err = %v", ev, err)
	}

	// Simulate post-commit, pre-unlink crash: put Archive 2 back on disk.
	if err := os.WriteFile(arch2Path, arch2Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	beforeHead, _, _ := l.Head()
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	afterHead, _, _ := l.Head()
	if afterHead != beforeHead {
		t.Fatalf("crash-leftover archive appended duplicate KindPruned: head %d -> %d", beforeHead, afterHead)
	}
	if _, err := os.Stat(arch2Path); !os.IsNotExist(err) {
		t.Fatalf("crash-leftover archive was not removed: err = %v", err)
	}
	if v2, err := l.Verify(); err != nil || !v2.Intact() || v2.FirstSeq != 17 {
		t.Fatalf("verify after crash recovery = %+v, err = %v", v2, err)
	}
}

func TestLowVolumeLiveExpiryAndLoneMarkerGuard(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	archDir := filepath.Join(dir, "audit")
	d := openState(t, dir)

	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var nowNano atomic.Int64
	nowNano.Store(base.Add(-60 * 24 * time.Hour).UnixNano())
	l := openLogWith(t, d,
		audit.WithArchiveDir(archDir),
		audit.WithLimits(100, 50, 1000),
		audit.WithNow(func() time.Time { return time.Unix(0, nowNano.Load()).UTC() }),
	)
	for i := range 5 {
		if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("SELECT %d", i+1)}); err != nil {
			t.Fatal(err)
		}
	}

	nowNano.Store(base.UnixNano())
	l.SetRetentionDays(30)
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	// All 5 old rows expired; KindPruned (#6) appended BEFORE delete so seq never resets to 1.
	if got := countLive(t, d); got != 1 {
		t.Fatalf("live rows = %d, want 1 (KindPruned)", got)
	}
	v, err := l.Verify()
	if err != nil || !v.Intact() || v.Full() || v.FirstSeq != 6 || v.PrunedThrough != 5 || v.Entries != 1 {
		t.Fatalf("verify after live prune = %+v, err = %v", v, err)
	}

	// Advance clock past retention again: lone KindPruned guard prevents self-replacement.
	later := base.Add(60 * 24 * time.Hour)
	nowNano.Store(later.UnixNano())
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	headSeq, _, _ := l.Head()
	if headSeq != 6 {
		t.Fatalf("lone KindPruned replaced itself: head seq = %d, want 6", headSeq)
	}

	// Record an old entry (#7) and a fresh entry (#8), then prune again.
	oldTime := later.Add(-45 * 24 * time.Hour)
	if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Time: oldTime, Statement: "SELECT 7"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: "SELECT 8"}); err != nil {
		t.Fatal(err)
	}
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	v2, err := l.Verify()
	if err != nil || !v2.Intact() || v2.Full() || v2.FirstSeq != 8 || v2.PrunedThrough != 7 || v2.Entries != 2 {
		t.Fatalf("verify after second live prune = %+v, err = %v", v2, err)
	}
}

func TestReadBackfillsArchivesAndSkipsUncommittedOverlap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	archDir := filepath.Join(dir, "audit")
	d := openState(t, dir)
	l := openLogWith(t, d, audit.WithArchiveDir(archDir), audit.WithLimits(15, 7, 1000))

	// Write 12 non-traffic statements followed by 16 traffic events so the
	// oldest statements rotate into archives while mostly traffic stays live.
	for i := range 12 {
		if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("stmt %d", i+1)}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 16 {
		l.Traffic(func() audit.Event { return audit.Event{Statement: fmt.Sprintf("probe %d", i+1)} })
	}
	if err := l.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	names := listArchiveNames(t, archDir)
	if len(names) < 2 {
		t.Fatalf("expected >= 2 archives, got %v", names)
	}

	// Drop a fake pre-commit overlap archive covering live seqs to confirm
	// Read() ignores uncommitted overlaps and emits zero duplicates.
	liveEvents, err := l.Read(0, true)
	if err != nil || len(liveEvents) == 0 {
		t.Fatalf("live read: %d %v", len(liveEvents), err)
	}
	firstLive := liveEvents[len(liveEvents)-1].Seq
	overlapPath := filepath.Join(archDir, fmt.Sprintf("audit-%012d-%012d.jsonl.gz", firstLive, firstLive+5))
	writeGzip(t, overlapPath, readGzip(t, filepath.Join(archDir, names[0])))

	got, err := l.Read(10, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 10 {
		t.Fatalf("Read(10, false) returned %d entries, want 10", len(got))
	}
	seen := map[int64]bool{}
	for i, e := range got {
		if e.Kind == audit.KindTraffic {
			t.Fatalf("traffic leaked into Read(10, false): %+v", e)
		}
		if seen[e.Seq] {
			t.Fatalf("duplicate seq %d in Read backfill", e.Seq)
		}
		seen[e.Seq] = true
		if i > 0 && got[i-1].Seq <= e.Seq {
			t.Fatalf("Read not strictly descending at %d: %d <= %d", i, got[i-1].Seq, e.Seq)
		}
	}
}

func TestConcurrentMultiWindowRotationAndVerifySnapshot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	archDir := filepath.Join(dir, "audit")
	d1, d2 := openState(t, dir), openState(t, dir)
	l1 := openLogWith(t, d1, audit.WithArchiveDir(archDir), audit.WithLimits(20, 10, 5))
	l2 := openLogWith(t, d2, audit.WithArchiveDir(archDir), audit.WithLimits(20, 10, 5))

	var wg sync.WaitGroup
	for w, l := range []*audit.Log{l1, l2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 35 {
				if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("w%d-%d", w, i)}); err != nil {
					t.Errorf("record w%d-%d: %v", w, i, err)
					return
				}
				if i%7 == 0 {
					v, err := l.Verify()
					if err != nil || !v.Intact() {
						t.Errorf("concurrent verify w%d-%d: %+v %v", w, i, v, err)
						return
					}
					var buf bytes.Buffer
					if err := l.Export(&buf); err != nil {
						t.Errorf("concurrent export w%d-%d: %v", w, i, err)
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	if err := l1.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := l2.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	v, err := l1.Verify()
	if err != nil || !v.Intact() || !v.Full() {
		t.Fatalf("final verify = %+v, err = %v", v, err)
	}
	if v.ArchiveFiles == 0 || v.Archived == 0 {
		t.Fatalf("expected rotated archives under concurrent load, got %+v", v)
	}
}

func TestSymlinkRefusalAndOrphanTempCleanup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	archDir := filepath.Join(dir, "audit")
	d := openState(t, dir)
	l := openLogWith(t, d, audit.WithArchiveDir(archDir), audit.WithLimits(10, 5, 1000))

	if err := os.MkdirAll(archDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldTmp := filepath.Join(archDir, ".audit-000000000001.tmp-99-abcdef")
	freshTmp := filepath.Join(archDir, ".audit-000000000001.tmp-99-123456")
	if err := os.WriteFile(oldTmp, []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(freshTmp, []byte("active"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(oldTmp, past, past); err != nil {
		t.Fatal(err)
	}
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldTmp); !os.IsNotExist(err) {
		t.Fatalf("old orphan temp file not removed: %v", err)
	}
	if _, err := os.Stat(freshTmp); err != nil {
		t.Fatalf("fresh temp file should remain: %v", err)
	}

	// Symlinked archive directory must be refused.
	symParent := t.TempDir()
	realTarget := t.TempDir()
	symArchDir := filepath.Join(symParent, "audit")
	if err := os.Symlink(realTarget, symArchDir); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	d2 := openState(t, symParent)
	l2 := openLogWith(t, d2, audit.WithArchiveDir(symArchDir), audit.WithLimits(4, 2, 1000))
	for i := range 6 {
		if _, err := l2.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l2.Maintain(context.Background()); err == nil {
		t.Fatal("Maintain accepted symlinked archive directory")
	}
	if _, err := l2.Verify(); err == nil {
		t.Fatal("Verify accepted symlinked archive directory")
	}
}

func TestReclaimSpaceAndCloseLifecycle(t *testing.T) {
	// Not parallel: mutates package-level reclaim thresholds.
	defer audit.SetReclaimThresholds(4096, 4096)()

	dir := t.TempDir()
	archDir := filepath.Join(dir, "audit")
	d := openState(t, dir)
	l, err := audit.Open(d.SQL(), audit.WithArchiveDir(archDir), audit.WithLimits(10, 5, 1000))
	if err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("x", 2048)
	for i := range 20 {
		if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: payload + fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Pending traffic is flushed cleanly by Close, and double Close is a no-op.
	l.Traffic(func() audit.Event { return audit.Event{Statement: "SELECT 'before_close'"} })
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := d.SQL().QueryRow("SELECT COUNT(*) FROM audit WHERE event LIKE '%before_close%'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("Close did not flush pending traffic: count=%d err=%v", count, err)
	}

	// Legacy auto_vacuum = 0 database upgrades to INCREMENTAL via one-time
	// VACUUM when freelist exceeds threshold and >50% of pages.
	legacyDir := t.TempDir()
	legacyArch := filepath.Join(legacyDir, "audit")
	ld := openState(t, legacyDir)
	if _, err := ld.SQL().Exec("PRAGMA auto_vacuum = NONE; VACUUM;"); err != nil {
		t.Fatal(err)
	}
	var modeBefore int
	if err := ld.SQL().QueryRow("PRAGMA auto_vacuum").Scan(&modeBefore); err != nil || modeBefore != 0 {
		t.Fatalf("legacy auto_vacuum before = %d, err = %v", modeBefore, err)
	}
	ll := openLogWith(t, ld, audit.WithArchiveDir(legacyArch), audit.WithLimits(6, 2, 1000))
	big := strings.Repeat("y", 4096)
	for i := range 20 {
		if _, err := ll.Record(audit.Event{Kind: audit.KindStatement, Statement: big + fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ll.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	var modeAfter int
	if err := ld.SQL().QueryRow("PRAGMA auto_vacuum").Scan(&modeAfter); err != nil || modeAfter != 2 {
		t.Fatalf("legacy auto_vacuum after reclaim = %d, want 2 (err=%v)", modeAfter, err)
	}
}

func TestArchiveExpiryGuards(t *testing.T) {
	t.Parallel()

	t.Run("cannot_launder_deleted_first_archive", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		archDir := filepath.Join(dir, "audit")
		d := openState(t, dir)
		base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		var nowNano atomic.Int64
		nowNano.Store(base.Add(-60 * 24 * time.Hour).UnixNano())
		l := openLogWith(t, d,
			audit.WithArchiveDir(archDir),
			audit.WithLimits(12, 6, 1000),
			audit.WithNow(func() time.Time { return time.Unix(0, nowNano.Load()).UTC() }),
		)
		for i := range 22 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("old %d", i)}); err != nil {
				t.Fatal(err)
			}
		}
		nowNano.Store(base.UnixNano())
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		names := listArchiveNames(t, archDir)
		if len(names) < 2 {
			t.Fatalf("expected >= 2 archives, got %v", names)
		}
		// Unauthorized deletion of Archive 1.
		if err := os.Remove(filepath.Join(archDir, names[0])); err != nil {
			t.Fatal(err)
		}
		l.SetRetentionDays(30)
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		// Archive 2 must NOT be pruned, and Verify must remain broken!
		if remaining := listArchiveNames(t, archDir); len(remaining) != len(names)-1 {
			t.Fatalf("retention laundered unauthorized deletion: remaining=%v", remaining)
		}
		if v, err := l.Verify(); err != nil || v.Intact() {
			t.Fatalf("Verify should stay broken after tampering, got %+v %v", v, err)
		}
	})

	t.Run("leftover_archive_with_rotated_pruned_marker", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		archDir := filepath.Join(dir, "audit")
		d := openState(t, dir)
		base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		var nowNano atomic.Int64
		nowNano.Store(base.Add(-60 * 24 * time.Hour).UnixNano())
		l := openLogWith(t, d,
			audit.WithArchiveDir(archDir),
			audit.WithLimits(10, 5, 1000),
			audit.WithNow(func() time.Time { return time.Unix(0, nowNano.Load()).UTC() }),
		)
		for i := range 14 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("old %d", i)}); err != nil {
				t.Fatal(err)
			}
		}
		nowNano.Store(base.UnixNano())
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		names := listArchiveNames(t, archDir)
		arch1Path := filepath.Join(archDir, names[0])
		arch1Bytes, err := os.ReadFile(arch1Path)
		if err != nil {
			t.Fatal(err)
		}
		// Prune Archive 1, then rotate enough fresh entries so its KindPruned
		// marker itself moves out of live SQLite into a newer archive.
		l.SetRetentionDays(30)
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		l.SetRetentionDays(0)
		for i := range 25 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("fresh %d", i)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		// Put Archive 1 back as a crash leftover, re-enable retention, Maintain.
		if err := os.WriteFile(arch1Path, arch1Bytes, 0o600); err != nil {
			t.Fatal(err)
		}
		headBefore, _, _ := l.Head()
		l.SetRetentionDays(30)
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		headAfter, _, _ := l.Head()
		if headAfter != headBefore {
			t.Fatalf("duplicate KindPruned appended: head %d -> %d", headBefore, headAfter)
		}
		if _, err := os.Stat(arch1Path); !os.IsNotExist(err) {
			t.Fatalf("leftover Archive 1 not removed: %v", err)
		}
		if v, err := l.Verify(); err != nil || !v.Intact() {
			t.Fatalf("Verify after rotated-pruned leftover cleanup = %+v, err = %v", v, err)
		}
	})

	t.Run("self_anchored_pruned_archive_still_expires", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		archDir := filepath.Join(dir, "audit")
		d := openState(t, dir)
		base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		var nowNano atomic.Int64
		nowNano.Store(base.Add(-120 * 24 * time.Hour).UnixNano())
		l := openLogWith(t, d,
			audit.WithArchiveDir(archDir),
			audit.WithLimits(10, 5, 1000),
			audit.WithNow(func() time.Time { return time.Unix(0, nowNano.Load()).UTC() }),
		)
		// Low-volume live prune creates #4: KindPruned(1..3) as first live row.
		for i := range 3 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprint(i)}); err != nil {
				t.Fatal(err)
			}
		}
		nowNano.Store(base.Add(-60 * 24 * time.Hour).UnixNano())
		l.SetRetentionDays(30)
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		// Write enough entries at -60d so #4..#8 rotate into an archive whose
		// own first entry (#4) carries the KindPruned(1..3) anchor.
		l.SetRetentionDays(0)
		for i := range 12 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("mid %d", i)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		if names := listArchiveNames(t, archDir); len(names) == 0 {
			t.Fatal("expected rotated archive containing self-anchored KindPruned")
		}
		// Advance clock past retention and expire that archive.
		nowNano.Store(base.UnixNano())
		l.SetRetentionDays(30)
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		if names := listArchiveNames(t, archDir); len(names) != 0 {
			t.Fatalf("self-anchored archive failed to expire: %v", names)
		}
		if v, err := l.Verify(); err != nil || !v.Intact() || v.Full() {
			t.Fatalf("verify after expiring self-anchored archive = %+v, err = %v", v, err)
		}
	})

	t.Run("tampered_pruned_row_cannot_delete_archives", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		archDir := filepath.Join(dir, "audit")
		d := openState(t, dir)
		l := openLogWith(t, d, audit.WithArchiveDir(archDir), audit.WithLimits(8, 4, 1000))
		for i := range 14 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("s %d", i)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		names := listArchiveNames(t, archDir)
		if len(names) == 0 {
			t.Fatal("expected archive")
		}
		// Inject a forged KindPruned row with an invalid hash claiming throughSeq=999.
		forged := `{"seq":99,"time":"2026-06-01T00:00:00Z","user":"u","kind":"pruned","rotation":{"fromSeq":1,"throughSeq":999,"throughHash":"` + strings.Repeat("a", 64) + `","throughTime":"2026-06-01T00:00:00Z"},"prev":"","hash":"` + strings.Repeat("b", 64) + `"}`
		if _, err := d.SQL().Exec("INSERT INTO audit (seq, time, kind, hash, event) VALUES (99, '2026-06-01T00:00:00Z', 'pruned', ?, ?)", strings.Repeat("b", 64), forged); err != nil {
			t.Fatal(err)
		}
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			if _, err := os.Stat(filepath.Join(archDir, n)); err != nil {
				t.Fatalf("tampered KindPruned deleted archive %s: %v", n, err)
			}
		}
	})
}

func TestRecordRetriesSQLiteBusyPastBusyTimeout(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d1, d2 := openState(t, dir), openState(t, dir)
	if _, err := d2.SQL().Exec("PRAGMA busy_timeout = 50"); err != nil {
		t.Fatal(err)
	}
	l2 := openLogWith(t, d2)

	tx, err := d1.SQL().Begin()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(150 * time.Millisecond)
		_ = tx.Rollback()
	}()

	seq, err := l2.Record(audit.Event{Kind: audit.KindStatement, Statement: "SELECT 1"})
	<-done
	if err != nil {
		t.Fatalf("Record failed under transient SQLITE_BUSY: %v", err)
	}
	if seq != 1 {
		t.Fatalf("seq = %d, want 1", seq)
	}
}

func TestCloseInterruptsSQLiteBusyRetry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d1, d2 := openState(t, dir), openState(t, dir)
	if _, err := d2.SQL().Exec("PRAGMA busy_timeout = 50"); err != nil {
		t.Fatal(err)
	}
	l2 := openLogWith(t, d2)

	tx, err := d1.SQL().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	recErr := make(chan error, 1)
	go func() {
		_, err := l2.Record(audit.Event{Kind: audit.KindStatement, Statement: "SELECT 1"})
		recErr <- err
	}()

	time.Sleep(100 * time.Millisecond)
	start := time.Now()
	if err := l2.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("Close waited %v instead of interrupting busy retry", took)
	}
	select {
	case err := <-recErr:
		if err == nil {
			t.Fatal("Record succeeded while another connection held BEGIN IMMEDIATE")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Record did not stop after Close")
	}
}
