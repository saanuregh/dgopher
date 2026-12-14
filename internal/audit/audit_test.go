package audit_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/state"
)

func openState(t *testing.T, dir string) *state.DB {
	t.Helper()
	d, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func openLog(t *testing.T, d *state.DB) *audit.Log {
	t.Helper()
	l, err := audit.Open(d.SQL())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// Two windows on one project write one chain.
func TestDBChainAcrossWindows(t *testing.T) {
	dir := t.TempDir()
	a, b := openLog(t, openState(t, dir)), openLog(t, openState(t, dir))
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l := a
			if i%2 == 1 {
				l = b
			}
			if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprint(i)}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	v, err := a.Verify()
	if err != nil || v.Broken != 0 || v.Entries != 20 {
		t.Fatalf("%+v %v", v, err)
	}
	if seq, hash, err := b.Head(); err != nil || seq != 20 || hash == "" {
		t.Fatalf("head %d %q %v", seq, hash, err)
	}
	events, _ := a.Read(3, false)
	if len(events) != 3 || events[0].Seq != 20 || events[2].Seq != 18 {
		t.Fatalf("read %+v", events)
	}
}

// A head that cannot be read is an error, not entry 0.
func TestHeadReportsDatabaseError(t *testing.T) {
	d := openState(t, t.TempDir())
	l := openLog(t, d)
	if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: "SELECT 1"}); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if seq, hash, err := l.Head(); err == nil {
		t.Fatalf("head %d %q without an error", seq, hash)
	}
}

func TestDBTampering(t *testing.T) {
	for name, tamper := range map[string]string{
		"changed":   `UPDATE audit SET event = replace(event, 'SET a = 3', 'SET a = 9') WHERE seq = 3`,
		"removed":   `DELETE FROM audit WHERE seq = 3`,
		"first":     `DELETE FROM audit WHERE seq = 1`,
		"reordered": `UPDATE audit SET id = id + 100 WHERE seq = 2`,
	} {
		t.Run(name, func(t *testing.T) {
			d := openState(t, t.TempDir())
			l := openLog(t, d)
			for i := range 5 {
				l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("UPDATE t SET a = %d", i+1)})
			}
			if _, err := d.SQL().Exec(tamper); err != nil {
				t.Fatal(err)
			}
			v, err := l.Verify()
			if err != nil || v.Broken == 0 || v.Reason == "" {
				t.Fatalf("not found: %+v %v", v, err)
			}
		})
	}
}

func TestDBExportVerifies(t *testing.T) {
	d := openState(t, t.TempDir())
	l := openLog(t, d)
	for i := range 4 {
		l.Record(audit.Event{Kind: audit.KindConnect, Detail: fmt.Sprint(i)})
	}
	var buf bytes.Buffer
	if err := l.Export(&buf); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "x.jsonl")
	os.WriteFile(path, buf.Bytes(), 0o600)
	if v, err := audit.VerifyFile(path); err != nil || v.Broken != 0 || v.Entries != 4 {
		t.Fatalf("%+v %v", v, err)
	}
	os.WriteFile(path, bytes.Replace(buf.Bytes(), []byte(`"detail":"2"`), []byte(`"detail":"7"`), 1), 0o600)
	if v, _ := audit.VerifyFile(path); v.Broken != 3 {
		t.Fatalf("tampered export: %+v", v)
	}
}

// legacyLog writes n entries as an older version kept them, in
// .dgopher/audit.jsonl, which an export reproduces line for line.
func legacyLog(t *testing.T, n int, statement func(int) string) (dir string, data []byte) {
	t.Helper()
	l := openLog(t, openState(t, t.TempDir()))
	for i := range n {
		l.Record(audit.Event{Kind: audit.KindStatement, Statement: statement(i)})
	}
	var buf bytes.Buffer
	l.Export(&buf)
	dir = t.TempDir()
	os.WriteFile(filepath.Join(dir, audit.FileName), buf.Bytes(), 0o600)
	return dir, buf.Bytes()
}

// A log of files, rotated and with a write cut short at its end, comes
// over as it was, and goes on from its last entry.
func TestImportFiles(t *testing.T) {
	old, data := legacyLog(t, 6, func(i int) string { return fmt.Sprint(i) })
	// Rotated: the first three entries in a file of their own.
	lines := strings.SplitAfter(string(data), "\n")
	os.WriteFile(filepath.Join(old, "audit-000000000003.jsonl"), []byte(strings.Join(lines[:3], "")), 0o600)
	os.WriteFile(filepath.Join(old, audit.FileName), []byte(strings.Join(lines[3:], "")+`{"seq":7,"ti`), 0o600)

	d := openState(t, t.TempDir())
	tx, _ := d.SQL().Begin()
	files, n, err := audit.ImportFiles(tx, old)
	if err != nil || n != 7 || len(files) != 2 {
		t.Fatalf("%v %d %v", files, n, err)
	}
	tx.Commit()
	l := openLog(t, d)
	l.Record(audit.Event{Kind: audit.KindDisconnect})
	v, err := l.Verify()
	if err != nil || v.Broken != 0 || v.Entries != 8 {
		t.Fatalf("%+v %v", v, err)
	}
	events, _ := l.Read(2, false)
	if events[1].Kind != audit.KindRecovered || !strings.Contains(events[1].Detail, "damaged bytes after entry 6") {
		t.Fatalf("recovered %+v", events[1])
	}
}

// A chain already broken in the files stays broken, at the same entry.
func TestImportKeepsBrokenChain(t *testing.T) {
	old, data := legacyLog(t, 4, func(i int) string { return fmt.Sprintf("x%d", i) })
	path := filepath.Join(old, audit.FileName)
	os.WriteFile(path, bytes.Replace(data, []byte(`"x1"`), []byte(`"y1"`), 1), 0o600)
	before, _ := audit.VerifyFile(path)
	d := openState(t, t.TempDir())
	tx, _ := d.SQL().Begin()
	if _, _, err := audit.ImportFiles(tx, old); err != nil {
		t.Fatal(err)
	}
	tx.Commit()
	after, _ := openLog(t, d).Verify()
	if before.Broken != 2 || after.Broken != 2 || after.Reason != before.Reason {
		t.Fatalf("files %+v, state %+v", before, after)
	}
}

// An entry whose number was set to 0, or removed, is not the end of a
// sound chain.
func TestDBTamperedSeqZero(t *testing.T) {
	for _, tamper := range []string{
		`UPDATE audit SET event = json_set(event, '$.seq', 0) WHERE seq = 2`,
		`UPDATE audit SET event = json_remove(event, '$.seq') WHERE seq = 2`,
	} {
		d := openState(t, t.TempDir())
		l := openLog(t, d)
		for range 3 {
			l.Record(audit.Event{Kind: audit.KindConnect})
		}
		d.SQL().Exec(tamper)
		if v, err := l.Verify(); err != nil || v.Intact() {
			t.Fatalf("%s: %+v %v", tamper, v, err)
		}
	}
}

// A last entry written whole, but for its line end, is an entry.
func TestImportLastLineWithoutNewline(t *testing.T) {
	old, data := legacyLog(t, 2, func(i int) string { return fmt.Sprint(i) })
	os.WriteFile(filepath.Join(old, audit.FileName), bytes.TrimSuffix(data, []byte("\n")), 0o600)
	d := openState(t, t.TempDir())
	tx, _ := d.SQL().Begin()
	if _, n, err := audit.ImportFiles(tx, old); err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	tx.Commit()
	if events, _ := openLog(t, d).Read(0, false); len(events) != 2 || events[0].Kind == audit.KindRecovered {
		t.Fatalf("%+v", events)
	}
}

// An entry written before the fields of what was typed existed hashes as
// it did: its chain still verifies.
func TestOldEntryHashUnchanged(t *testing.T) {
	d := openState(t, t.TempDir())
	old := `{"seq":1,"time":"2026-10-01T10:00:00Z","user":"u@h","kind":"statement","connection":"c","statement":"SELECT 1","rows":1,"prev":"","hash":"%s"}`
	sum := sha256.Sum256([]byte(strings.Replace(old, `"hash":"%s"`, `"hash":""`, 1)))
	if _, err := d.SQL().Exec("INSERT INTO audit (seq, time, kind, hash, event) VALUES (1, '2026-10-01T10:00:00Z', 'statement', ?, ?)",
		hex.EncodeToString(sum[:]), fmt.Sprintf(old, hex.EncodeToString(sum[:]))); err != nil {
		t.Fatal(err)
	}
	l := openLog(t, d)
	if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: "SELECT 2", Typed: "SELECT ${n}", Params: "n = 2", Origin: audit.OriginTyped}); err != nil {
		t.Fatal(err)
	}
	if v, err := l.Verify(); err != nil || !v.Intact() || v.Entries != 2 {
		t.Fatalf("%+v %v", v, err)
	}
}

// Record returns the number of the entry it wrote, which the history
// keeps to find it again.
func TestRecordReturnsSeq(t *testing.T) {
	l := openLog(t, openState(t, t.TempDir()))
	for want := int64(1); want <= 3; want++ {
		seq, err := l.Record(audit.Event{Kind: audit.KindConnect})
		if err != nil || seq != want {
			t.Fatalf("seq %d, want %d: %v", seq, want, err)
		}
	}
	events, _ := l.Read(1, false)
	if len(events) != 1 || events[0].Seq != 3 {
		t.Fatalf("%+v", events)
	}
}

// Traffic waits, then is written in the order it was sent, before an
// entry recorded after it; the chain holds across both.
func TestTrafficBeforeRecordInOrder(t *testing.T) {
	l := openLog(t, openState(t, t.TempDir()))
	for i := range 3 {
		l.Traffic(func() audit.Event { return audit.Event{Statement: fmt.Sprint("SELECT ", i)} })
	}
	seq, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: "DELETE FROM t"})
	if err != nil || seq != 4 {
		t.Fatalf("seq %d: %v", seq, err)
	}
	all, _ := l.Read(0, true)
	if len(all) != 4 || all[0].Statement != "DELETE FROM t" || all[3].Statement != "SELECT 0" || all[3].Kind != audit.KindTraffic {
		t.Fatalf("%+v", all)
	}
	if v, err := l.Verify(); err != nil || !v.Intact() || v.Entries != 4 {
		t.Fatalf("%+v %v", v, err)
	}
	if shown, _ := l.Read(0, false); len(shown) != 1 || shown[0].Seq != 4 {
		t.Fatalf("without traffic: %+v", shown)
	}
}

// Traffic is written on its own soon after it is sent, and at once on
// Flush.
func TestTrafficWrittenWithoutRecord(t *testing.T) {
	d := openState(t, t.TempDir())
	l := openLog(t, d)
	l.Traffic(func() audit.Event { return audit.Event{Statement: "SELECT 1"} })
	deadline := time.Now().Add(3 * time.Second)
	for {
		// Not by Read, which writes what waits first.
		var n int
		if d.SQL().QueryRow("SELECT count(*) FROM audit").Scan(&n); n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("traffic not written")
		}
		time.Sleep(20 * time.Millisecond)
	}
	l.Traffic(func() audit.Event { return audit.Event{Statement: "SELECT 2"} })
	if err := l.Flush(); err != nil {
		t.Fatal(err)
	}
	if all, _ := l.Read(0, true); len(all) != 2 {
		t.Fatalf("after Flush: %+v", all)
	}
}

// Traffic beyond what may wait is counted, not kept, and the count is an
// entry of its own.
func TestTrafficOverflowCounted(t *testing.T) {
	defer audit.SetTrafficLimits(3, 100)()
	l := openLog(t, openState(t, t.TempDir()))
	for i := range 5 {
		l.Traffic(func() audit.Event { return audit.Event{Statement: fmt.Sprint(i)} })
	}
	if err := l.Flush(); err != nil {
		t.Fatal(err)
	}
	all, _ := l.Read(0, true)
	if len(all) != 4 || !strings.Contains(all[0].Detail, "2 ") || all[0].Kind != audit.KindTraffic {
		t.Fatalf("%+v", all)
	}
}

// Traffic a failed write loses is counted with what was not kept before,
// once, by the next write.
func TestTrafficLostToFailedWriteCounted(t *testing.T) {
	defer audit.SetTrafficLimits(3, 100)()
	d := openState(t, t.TempDir())
	l := openLog(t, d)
	for i := range 5 {
		l.Traffic(func() audit.Event { return audit.Event{Statement: fmt.Sprint(i)} })
	}
	d.SQL().Exec("CREATE TRIGGER no_writes BEFORE INSERT ON audit BEGIN SELECT RAISE(FAIL, 'disk full'); END")
	if err := l.Flush(); err == nil {
		t.Fatal("the write did not fail")
	}
	d.SQL().Exec("DROP TRIGGER no_writes")
	if _, err := l.Record(audit.Event{Kind: audit.KindConnect}); err != nil {
		t.Fatal(err)
	}
	all, _ := l.Read(0, true)
	if len(all) != 2 || !strings.HasPrefix(all[1].Detail, "5 statements") {
		t.Fatalf("%+v", all)
	}
}

func TestReadOperationsReturnFlushError(t *testing.T) {
	setup := func(t *testing.T) *audit.Log {
		t.Helper()
		d := openState(t, t.TempDir())
		l := openLog(t, d)
		if _, err := d.SQL().Exec("CREATE TRIGGER no_writes BEFORE INSERT ON audit BEGIN SELECT RAISE(FAIL, 'disk full'); END"); err != nil {
			t.Fatal(err)
		}
		l.Traffic(func() audit.Event { return audit.Event{Statement: "SELECT 1"} })
		return l
	}
	t.Run("Head", func(t *testing.T) {
		if _, _, err := setup(t).Head(); err == nil {
			t.Fatal("Head returned nil error when Flush failed")
		}
	})
	t.Run("Read", func(t *testing.T) {
		if _, err := setup(t).Read(0, true); err == nil {
			t.Fatal("Read returned nil error when Flush failed")
		}
	})
	t.Run("Verify", func(t *testing.T) {
		if _, err := setup(t).Verify(); err == nil {
			t.Fatal("Verify returned nil error when Flush failed")
		}
	})
	t.Run("Export", func(t *testing.T) {
		var buf bytes.Buffer
		if err := setup(t).Export(&buf); err == nil {
			t.Fatal("Export returned nil error when Flush failed")
		}
	})
}

func TestVerifyDetectsUnhashedColumnTamper(t *testing.T) {
	cases := []struct {
		name string
		sql  string
	}{
		{"seq", `UPDATE audit SET seq = 99 WHERE id = 2`},
		{"time", `UPDATE audit SET time = '2020-01-01T00:00:00Z' WHERE id = 2`},
		{"kind", `UPDATE audit SET kind = 'traffic' WHERE id = 2`},
		{"hash", `UPDATE audit SET hash = '` + strings.Repeat("0", 64) + `' WHERE id = 2`},
	}
	for _, tc := range cases {
		t.Run("verify_"+tc.name, func(t *testing.T) {
			d := openState(t, t.TempDir())
			l := openLog(t, d)
			for i := range 3 {
				if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("SELECT %d", i+1)}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := d.SQL().Exec(tc.sql); err != nil {
				t.Fatal(err)
			}
			v, err := l.Verify()
			if err != nil || v.Intact() || v.Broken != 2 || v.Entries != 1 {
				t.Fatalf("Verify after %s tamper = %+v, err = %v; want Broken=2 Entries=1", tc.name, v, err)
			}
		})
	}

	lastCases := []struct {
		name string
		sql  string
	}{
		{"seq", `UPDATE audit SET seq = 99 WHERE seq = 3`},
		{"hash", `UPDATE audit SET hash = '` + strings.Repeat("0", 64) + `' WHERE seq = 3`},
		{"invalid_json", `UPDATE audit SET event = '{not-json' WHERE seq = 3`},
	}
	for _, tc := range lastCases {
		t.Run("lastRow_"+tc.name, func(t *testing.T) {
			d := openState(t, t.TempDir())
			l := openLog(t, d)
			for i := range 3 {
				if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("SELECT %d", i+1)}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := d.SQL().Exec(tc.sql); err != nil {
				t.Fatal(err)
			}
			if seq, hash, err := l.Head(); err == nil {
				t.Fatalf("Head succeeded after %s tamper: seq=%d hash=%q", tc.name, seq, hash)
			}
			if seq, err := l.Record(audit.Event{Kind: audit.KindConnect}); err == nil {
				t.Fatalf("Record succeeded after %s tamper: seq=%d", tc.name, seq)
			}
		})
	}
}

func TestAuditCloseConcurrentWithReadsAndWrites(t *testing.T) {
	d, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	l, err := audit.Open(d.SQL(), audit.WithArchiveDir(t.TempDir()), audit.WithLimits(10, 4, 2))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		if _, err := l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("SELECT %d", i)}); err != nil {
			t.Fatal(err)
		}
	}

	start := make(chan struct{})
	var wg sync.WaitGroup

	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			for i := range 25 {
				_, _ = l.Record(audit.Event{Kind: audit.KindStatement, Statement: fmt.Sprintf("SELECT %d, %d", id, i)})
				l.Traffic(func() audit.Event { return audit.Event{Statement: fmt.Sprintf("SELECT 't-%d-%d'", id, i)} })
				_ = l.Flush()
			}
		}(g)
	}
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 20 {
				_, _ = l.Read(50, true)
				_, _, _ = l.Head()
				_, _ = l.Verify()
				var buf bytes.Buffer
				_ = l.Export(&buf)
				_ = l.Maintain(context.Background())
			}
		}()
	}

	closeErrs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			time.Sleep(2 * time.Millisecond)
			closeErrs <- l.Close()
		}()
	}

	close(start)
	wg.Wait()
	close(closeErrs)
	for err := range closeErrs {
		if err != nil {
			t.Fatalf("Close returned error: %v", err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatalf("state.DB.Close returned error: %v", err)
	}

	if _, err := l.Record(audit.Event{Kind: audit.KindConnect}); !errors.Is(err, audit.ErrClosed) {
		t.Errorf("Record after Close = %v, want ErrClosed", err)
	}
	if err := l.Flush(); !errors.Is(err, audit.ErrClosed) {
		t.Errorf("Flush after Close = %v, want ErrClosed", err)
	}
	if _, err := l.Read(10, false); !errors.Is(err, audit.ErrClosed) {
		t.Errorf("Read after Close = %v, want ErrClosed", err)
	}
	if _, _, err := l.Head(); !errors.Is(err, audit.ErrClosed) {
		t.Errorf("Head after Close = %v, want ErrClosed", err)
	}
	if _, err := l.Verify(); !errors.Is(err, audit.ErrClosed) {
		t.Errorf("Verify after Close = %v, want ErrClosed", err)
	}
	var buf bytes.Buffer
	if err := l.Export(&buf); !errors.Is(err, audit.ErrClosed) {
		t.Errorf("Export after Close = %v, want ErrClosed", err)
	}
	if err := l.Maintain(context.Background()); !errors.Is(err, audit.ErrClosed) {
		t.Errorf("Maintain after Close = %v, want ErrClosed", err)
	}
	if err := l.Close(); err != nil {
		t.Errorf("repeated Close = %v, want nil", err)
	}
}
