package audit_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/state"
)

func openLogWith(t *testing.T, d *state.DB, opts ...audit.Option) *audit.Log {
	t.Helper()
	l, err := audit.Open(d.SQL(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func countLive(t *testing.T, d *state.DB) int {
	t.Helper()
	var n int
	if err := d.SQL().QueryRow("SELECT COUNT(*) FROM audit").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func listArchiveNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, de := range entries {
		if strings.HasPrefix(de.Name(), "audit-") && strings.HasSuffix(de.Name(), ".jsonl.gz") {
			out = append(out, de.Name())
		}
	}
	return out
}

func TestRotationHysteresisAndMultiSegment(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	archDir := filepath.Join(dir, "audit")
	d := openState(t, dir)
	l := openLogWith(t, d, audit.WithArchiveDir(archDir), audit.WithLimits(20, 10, 1000))

	// Exactly at rotateMax (20): Maintain does not rotate.
	for i := range 20 {
		if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("SELECT %d", i+1)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if names := listArchiveNames(t, archDir); len(names) != 0 {
		t.Fatalf("rotated at threshold: %v", names)
	}

	// Cross threshold (21 live rows): rotates oldest 10 into segment 1..10,
	// appends KindRotated (#22), leaves 12 live rows.
	if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: "SELECT 21"}); err != nil {
		t.Fatal(err)
	}
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	names := listArchiveNames(t, archDir)
	if len(names) != 1 || names[0] != "audit-000000000001-000000000010.jsonl.gz" {
		t.Fatalf("archives = %v", names)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(archDir); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("archive dir perm = %#o, err = %v", info.Mode().Perm(), err)
		}
		if info, err := os.Stat(filepath.Join(archDir, names[0])); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("archive file perm = %#o, err = %v", info.Mode().Perm(), err)
		}
	}
	if got := countLive(t, d); got != 12 {
		t.Fatalf("live rows = %d, want 12", got)
	}

	// Write 25 more (37 live rows): Maintain catches up in multiple 10-row batches.
	for i := range 25 {
		if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("SELECT %d", 100+i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	names = listArchiveNames(t, archDir)
	if len(names) != 3 {
		t.Fatalf("archives = %v, want 3 segments", names)
	}
	if live := countLive(t, d); live > 20 || live < 10 {
		t.Fatalf("live rows = %d, want within [10, 20]", live)
	}

	v, err := l.Verify()
	if err != nil || !v.Intact() || !v.Full() {
		t.Fatalf("verify = %+v, err = %v", v, err)
	}
	if v.Archived != 30 || v.ArchiveFiles != 3 || v.FirstSeq != 1 || v.PrunedThrough != 0 {
		t.Fatalf("verify counts = %+v", v)
	}
	headSeq, headHash, err := l.Head()
	if err != nil || headSeq != int64(v.Entries) || headHash == "" {
		t.Fatalf("head = (%d, %q, %v), entries = %d", headSeq, headHash, err, v.Entries)
	}

	// Export streams archives + live rows into one continuous verifiable file.
	var buf bytes.Buffer
	if err := l.Export(&buf); err != nil {
		t.Fatal(err)
	}
	expPath := filepath.Join(t.TempDir(), "export.jsonl")
	if err := os.WriteFile(expPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	ev, err := audit.VerifyFile(expPath)
	if err != nil || !ev.Intact() || !ev.Full() || ev.Entries != v.Entries {
		t.Fatalf("VerifyFile = %+v, err = %v (want %d entries)", ev, err, v.Entries)
	}
}

func TestRotationAbortsOnCorruption(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	archDir := filepath.Join(dir, "audit")
	d := openState(t, dir)
	// Seed 15 entries without auto-rotation so background maintenance cannot
	// rotate the prefix before entry 2 is tampered below.
	seed := openLogWith(t, d)
	for i := range 15 {
		if _, err := seed.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("SELECT %d", i+1)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	// Tamper entry 2 inside the candidate rotation prefix.
	if _, err := d.SQL().Exec(`UPDATE audit SET event = replace(event, 'SELECT 2', 'SELECT 999') WHERE seq = 2`); err != nil {
		t.Fatal(err)
	}
	l := openLogWith(t, d, audit.WithArchiveDir(archDir), audit.WithLimits(10, 5, 1000))
	if err := l.Maintain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if names := listArchiveNames(t, archDir); len(names) != 0 {
		t.Fatalf("corrupt prefix was rotated: %v", names)
	}
	if got := countLive(t, d); got != 15 {
		t.Fatalf("live rows = %d, want 15 unchanged", got)
	}
	if v, err := l.Verify(); err != nil || v.Intact() || v.Broken != 2 {
		t.Fatalf("verify = %+v, err = %v", v, err)
	}
}

func TestArchiveTamperingAndMissingDetection(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*state.DB, *audit.Log, string, []string) {
		t.Helper()
		dir := t.TempDir()
		archDir := filepath.Join(dir, "audit")
		d := openState(t, dir)
		l := openLogWith(t, d, audit.WithArchiveDir(archDir), audit.WithLimits(12, 6, 1000))
		for i := range 22 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("SELECT %d", i+1)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		names := listArchiveNames(t, archDir)
		if len(names) < 2 {
			t.Fatalf("expected >= 2 archives, got %v", names)
		}
		return d, l, archDir, names
	}

	t.Run("tampered_entry_in_archive", func(t *testing.T) {
		t.Parallel()
		_, l, archDir, names := setup(t)
		p := filepath.Join(archDir, names[0])
		raw := readGzip(t, p)
		tampered := bytes.Replace(raw, []byte("SELECT 2"), []byte("SELECT 9"), 1)
		writeGzip(t, p, tampered)
		v, err := l.Verify()
		if err != nil || v.Intact() || v.Broken != 2 {
			t.Fatalf("verify = %+v, err = %v", v, err)
		}
	})

	t.Run("corrupted_gzip_bytes", func(t *testing.T) {
		t.Parallel()
		_, l, archDir, names := setup(t)
		p := filepath.Join(archDir, names[0])
		if err := os.WriteFile(p, []byte("not-a-gzip-stream"), 0o600); err != nil {
			t.Fatal(err)
		}
		v, err := l.Verify()
		if err != nil || v.Intact() || v.Broken != 1 {
			t.Fatalf("verify = %+v, err = %v", v, err)
		}
	})

	t.Run("deleted_first_archive_without_pruned", func(t *testing.T) {
		t.Parallel()
		_, l, archDir, names := setup(t)
		if err := os.Remove(filepath.Join(archDir, names[0])); err != nil {
			t.Fatal(err)
		}
		v, err := l.Verify()
		if err != nil || v.Intact() || !strings.Contains(v.Reason, "the entries before it were removed") {
			t.Fatalf("verify = %+v, err = %v", v, err)
		}
	})

	t.Run("deleted_middle_archive", func(t *testing.T) {
		t.Parallel()
		_, l, archDir, names := setup(t)
		if err := os.Remove(filepath.Join(archDir, names[1])); err != nil {
			t.Fatal(err)
		}
		v, err := l.Verify()
		if err != nil || v.Intact() {
			t.Fatalf("verify = %+v, err = %v", v, err)
		}
	})

	t.Run("empty_live_table_with_archives", func(t *testing.T) {
		t.Parallel()
		d, l, _, _ := setup(t)
		if _, err := d.SQL().Exec("DELETE FROM audit"); err != nil {
			t.Fatal(err)
		}
		v, err := l.Verify()
		if err != nil || v.Intact() || !strings.Contains(v.Reason, "empty") {
			t.Fatalf("verify = %+v, err = %v", v, err)
		}
	})

	t.Run("renamed_archive_range_mismatch", func(t *testing.T) {
		t.Parallel()
		_, l, archDir, names := setup(t)
		badName := "audit-000000000001-000000000005.jsonl.gz"
		if err := os.Rename(filepath.Join(archDir, names[0]), filepath.Join(archDir, badName)); err != nil {
			t.Fatal(err)
		}
		v, err := l.Verify()
		if err != nil || v.Intact() {
			t.Fatalf("verify = %+v, err = %v", v, err)
		}
	})

	t.Run("missing_rotation_metadata", func(t *testing.T) {
		t.Parallel()
		d := openState(t, t.TempDir())
		l := openLogWith(t, d)
		if _, err := l.Record(audit.Event{Kind: audit.KindRotated, Detail: "no metadata"}); err != nil {
			t.Fatal(err)
		}
		v, err := l.Verify()
		if err != nil || v.Intact() || !strings.Contains(v.Reason, "missing its metadata") {
			t.Fatalf("verify = %+v, err = %v", v, err)
		}
	})

	t.Run("non_monotonic_pruned_through_seq", func(t *testing.T) {
		t.Parallel()
		d := openState(t, t.TempDir())
		l := openLogWith(t, d)
		for i := range 3 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprint(i)}); err != nil {
				t.Fatal(err)
			}
		}
		h := strings.Repeat("a", 64)
		if _, err := l.Record(audit.Event{
			Kind:     audit.KindPruned,
			Rotation: &audit.Rotation{FromSeq: 1, ThroughSeq: 2, ThroughHash: h, ThroughTime: time.Now().UTC()},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := l.Record(audit.Event{
			Kind:     audit.KindPruned,
			Rotation: &audit.Rotation{FromSeq: 1, ThroughSeq: 2, ThroughHash: h, ThroughTime: time.Now().UTC()},
		}); err != nil {
			t.Fatal(err)
		}
		v, err := l.Verify()
		if err != nil || v.Intact() || !strings.Contains(v.Reason, "strictly increasing") {
			t.Fatalf("verify = %+v, err = %v", v, err)
		}
	})
}

func TestCorruptGzipAndLimitsClamp(t *testing.T) {
	t.Parallel()

	t.Run("corrupted_gzip_crc_and_deflate_payload", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		archDir := filepath.Join(dir, "audit")
		d := openState(t, dir)
		l := openLogWith(t, d, audit.WithArchiveDir(archDir), audit.WithLimits(8, 4, 1000))
		for i := range 12 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("SELECT %d", i)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(archDir, listArchiveNames(t, archDir)[0])
		orig, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		// Corrupt the final CRC32/ISIZE trailer byte.
		badCRC := append([]byte(nil), orig...)
		badCRC[len(badCRC)-5] ^= 0xff
		if err := os.WriteFile(p, badCRC, 0o600); err != nil {
			t.Fatal(err)
		}
		v, err := l.Verify()
		if err != nil || v.Intact() || !strings.Contains(v.Reason, "is damaged") {
			t.Fatalf("bad CRC verify = %+v, err = %v", v, err)
		}
		// Corrupt the deflate block header right after the 10-byte gzip header
		// (reserved block type 3 -> flate.CorruptInputError).
		badDeflate := append([]byte(nil), orig...)
		badDeflate[10] = 0xff
		if err := os.WriteFile(p, badDeflate, 0o600); err != nil {
			t.Fatal(err)
		}
		v2, err := l.Verify()
		if err != nil || v2.Intact() || !strings.Contains(v2.Reason, "is damaged") {
			t.Fatalf("bad deflate verify = %+v, err = %v", v2, err)
		}
	})

	t.Run("with_limits_prevents_batch_size_one_loop", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		archDir := filepath.Join(dir, "audit")
		d := openState(t, dir)
		l := openLogWith(t, d, audit.WithArchiveDir(archDir), audit.WithLimits(6, 5, 1000))
		for i := range 8 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprint(i)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		if v, err := l.Verify(); err != nil || !v.Intact() || !v.Full() {
			t.Fatalf("verify = %+v, err = %v", v, err)
		}
	})

	t.Run("tampered_sql_kind_column_cannot_delete_archive", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		archDir := filepath.Join(dir, "audit")
		d := openState(t, dir)
		l := openLogWith(t, d, audit.WithArchiveDir(archDir), audit.WithLimits(8, 4, 1000))
		for i := range 10 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprint(i)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		names := listArchiveNames(t, archDir)
		if len(names) != 1 {
			t.Fatalf("expected 1 archive, got %v", names)
		}
		if _, err := d.SQL().Exec("UPDATE audit SET kind = 'pruned' WHERE kind = 'rotated'"); err != nil {
			t.Fatal(err)
		}
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := listArchiveNames(t, archDir); len(got) != 1 || got[0] != names[0] {
			t.Fatalf("unhashed SQL kind column caused archive deletion: before=%v after=%v", names, got)
		}
	})

	t.Run("unanchored_empty_prev_archive_cannot_be_laundered", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		archDir := filepath.Join(dir, "audit")
		d := openState(t, dir)
		oldTime := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
		now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

		seal := func(e audit.Event) (audit.Event, []byte) {
			e.Hash = ""
			raw, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(raw)
			e.Hash = hex.EncodeToString(sum[:])
			signed, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			return e, signed
		}

		// Craft valid-hash entries 5..8 with prev="" on seq 5 (no KindPruned).
		var archBuf bytes.Buffer
		prev := ""
		for seq := int64(5); seq <= 8; seq++ {
			e, line := seal(audit.Event{Seq: seq, Time: oldTime, User: "u", Kind: audit.KindStatement, Statement: fmt.Sprintf("a%d", seq), Prev: prev})
			prev = e.Hash
			archBuf.Write(line)
			archBuf.WriteByte('\n')
		}
		if err := os.MkdirAll(archDir, 0o700); err != nil {
			t.Fatal(err)
		}
		archPath := filepath.Join(archDir, "audit-000000000005-000000000008.jsonl.gz")
		writeGzip(t, archPath, archBuf.Bytes())

		// Insert live entries 9..10 chaining from entry 8.
		for seq := int64(9); seq <= 10; seq++ {
			e, line := seal(audit.Event{Seq: seq, Time: now, User: "u", Kind: audit.KindStatement, Statement: fmt.Sprintf("l%d", seq), Prev: prev})
			prev = e.Hash
			if _, err := d.SQL().Exec("INSERT INTO audit (seq, time, kind, hash, event) VALUES (?, ?, ?, ?, ?)",
				e.Seq, e.Time.Format(time.RFC3339Nano), e.Kind, e.Hash, string(line)); err != nil {
				t.Fatal(err)
			}
		}

		l := openLogWith(t, d,
			audit.WithArchiveDir(archDir),
			audit.WithLimits(100, 50, 1000),
			audit.WithNow(func() time.Time { return now }),
		)
		l.SetRetentionDays(30)
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(archPath); err != nil {
			t.Fatalf("unanchored seq>1 prev=\"\" archive was pruned/laundered: %v", err)
		}
		if v, err := l.Verify(); err != nil || v.Intact() {
			t.Fatalf("Verify should still report broken, got %+v %v", v, err)
		}
	})

	t.Run("concurrent_verify_and_export_during_archive_pruning", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		archDir := filepath.Join(dir, "audit")
		d := openState(t, dir)
		oldTime := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
		now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
		l := openLogWith(t, d,
			audit.WithArchiveDir(archDir),
			audit.WithLimits(8, 4, 1000),
			audit.WithNow(func() time.Time { return now }),
		)
		for i := range 24 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Time: oldTime, Statement: fmt.Sprintf("old %d", i)}); err != nil {
				t.Fatal(err)
			}
		}
		for i := range 6 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Time: now, Statement: fmt.Sprintf("fresh %d", i)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			l.SetRetentionDays(30)
			if err := l.Maintain(context.Background()); err != nil {
				t.Errorf("maintain during verify/export: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			for range 10 {
				v, err := l.Verify()
				if err == nil && !v.Intact() {
					t.Errorf("concurrent verify falsely reported broken: %+v", v)
					return
				}
				var buf bytes.Buffer
				if err := l.Export(&buf); err == nil && buf.Len() > 0 {
					p := filepath.Join(t.TempDir(), "snap.jsonl")
					if werr := os.WriteFile(p, buf.Bytes(), 0o600); werr != nil {
						t.Errorf("write export: %v", werr)
						return
					}
					if ev, verr := audit.VerifyFile(p); verr != nil || !ev.Intact() {
						t.Errorf("concurrent export produced broken log: %+v %v", ev, verr)
						return
					}
				}
			}
		}()
		wg.Wait()
	})
}

func readGzip(t *testing.T, path string) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	data, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeGzip(t *testing.T, path string, data []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	if _, err := gz.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReadArchiveLinesRejectsOversizedStreamAndLine(t *testing.T) {
	setup := func(t *testing.T) (*audit.Log, string) {
		t.Helper()
		dir := t.TempDir()
		archDir := filepath.Join(dir, "audit")
		d := openState(t, dir)
		l := openLogWith(t, d, audit.WithArchiveDir(archDir), audit.WithLimits(8, 4, 1000))
		for i := range 10 {
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("SELECT %d", i+1)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.Maintain(context.Background()); err != nil {
			t.Fatal(err)
		}
		names := listArchiveNames(t, archDir)
		if len(names) != 1 {
			t.Fatalf("expected 1 archive, got %v", names)
		}
		return l, filepath.Join(archDir, names[0])
	}

	t.Run("oversized_stream", func(t *testing.T) {
		l, archPath := setup(t)
		raw := readGzip(t, archPath)
		maxLine := 0
		for _, ln := range bytes.Split(bytes.TrimRight(raw, "\n"), []byte("\n")) {
			if len(ln) > maxLine {
				maxLine = len(ln)
			}
		}
		// One byte below the valid archive's decompressed size must fail both Verify and Export.
		defer audit.SetArchiveReadLimits(int64(len(raw))-1, maxLine)()

		var out bytes.Buffer
		if err := l.Export(&out); err == nil || !strings.Contains(err.Error(), "decompressed size limit") {
			t.Fatalf("Export error = %v, want decompressed size limit error", err)
		}
		if v, err := l.Verify(); err == nil || !strings.Contains(err.Error(), "decompressed size limit") {
			t.Fatalf("Verify = (%+v, %v), want decompressed size limit error", v, err)
		}

		// A synthetic repetitive stream (gzip-bomb style) also fails Export.
		var bomb bytes.Buffer
		line := strings.Repeat("a", 100) + "\n"
		for range 30 {
			bomb.WriteString(line)
		}
		writeGzip(t, archPath, bomb.Bytes())
		out.Reset()
		if err := l.Export(&out); err == nil || !strings.Contains(err.Error(), "decompressed size limit") {
			t.Fatalf("Export on gzip bomb error = %v, want decompressed size limit error", err)
		}
	})

	t.Run("oversized_line_with_newline", func(t *testing.T) {
		l, archPath := setup(t)
		defer audit.SetArchiveReadLimits(8192, 256)()
		// Single line of 512 bytes (within stream cap, over line cap).
		writeGzip(t, archPath, []byte(strings.Repeat("b", 512)+"\n"))

		var out bytes.Buffer
		if err := l.Export(&out); err == nil {
			t.Fatalf("Export accepted oversized line (%d bytes)", out.Len())
		}
		if v, err := l.Verify(); err == nil {
			t.Fatalf("Verify did not return limit error for oversized line: v=%+v", v)
		}
	})

	t.Run("oversized_line_without_newline", func(t *testing.T) {
		l, archPath := setup(t)
		defer audit.SetArchiveReadLimits(8192, 256)()
		writeGzip(t, archPath, []byte(strings.Repeat("c", 512)))

		var out bytes.Buffer
		if err := l.Export(&out); err == nil {
			t.Fatalf("Export accepted oversized unterminated line (%d bytes)", out.Len())
		}
		if v, err := l.Verify(); err == nil {
			t.Fatalf("Verify did not return limit error for oversized unterminated line: v=%+v", v)
		}
	})

	t.Run("exact_limit_archive_succeeds", func(t *testing.T) {
		l, archPath := setup(t)
		raw := readGzip(t, archPath)
		maxLine := 0
		for _, ln := range bytes.Split(bytes.TrimRight(raw, "\n"), []byte("\n")) {
			if len(ln) > maxLine {
				maxLine = len(ln)
			}
		}
		defer audit.SetArchiveReadLimits(int64(len(raw)), maxLine)()

		v, err := l.Verify()
		if err != nil || !v.Intact() || !v.Full() {
			t.Fatalf("Verify at exact limits failed: v=%+v err=%v", v, err)
		}
		var out bytes.Buffer
		if err := l.Export(&out); err != nil {
			t.Fatalf("Export at exact limits failed: %v", err)
		}
	})
}
