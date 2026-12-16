package app

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/s3server"
	"dgopher/internal/ui/query"

	"github.com/egoist/mygo/ui"
)

const scanTitlePart = "of cloud files?"

// lowerLargeScan has a scan over limit bytes ask, for the test.
func lowerLargeScan(t *testing.T, limit int64) {
	t.Helper()
	old := largeScan
	largeScan = limit
	t.Cleanup(func() { largeScan = old })
}

// fakeSizeScan stands for the files' sizing: it counts its calls and
// answers with sizes, or as answer says.
func fakeSizeScan(t *testing.T, answer func(ctx context.Context, urls []string) ([]query.ScanSize, error)) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	old := sizeScan
	sizeScan = func(ctx context.Context, _ *db.CloudAccess, urls []string) ([]query.ScanSize, error) {
		calls.Add(1)
		return answer(ctx, urls)
	}
	t.Cleanup(func() { sizeScan = old })
	return &calls
}

// lakeEditor is an editor on Files with a credential for the local S3
// server's lake bucket, which holds a Parquet file of n rows.
func lakeEditor(t *testing.T, n int, text string) (*App, *ui.Tester, *query.Tab) {
	t.Helper()
	s := s3server.Start(t)
	s.Bucket(t, "lake")
	duckhome.Isolate(t, "httpfs")
	writeParquet(t, s, "lake", "2026/orders.parquet", n)
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, localCredential(s))
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	_, q := filesEditor(t, a, tt, text)
	return a, tt, q
}

const lakeQuery = "SELECT count(*) FROM 's3://lake/2026/*.parquet'"

func startRun(t *testing.T, tt *ui.Tester, q *query.Tab) {
	t.Helper()
	testutil.SetCaret(tt, q.Editor, 0)
	q.Run(query.RunStatement)
}

// A scan over the limit asks first; once Run, the tab asks no more.
func TestLargeScanAsksOncePerTab(t *testing.T) {
	lowerLargeScan(t, 10<<10)
	a, tt, q := lakeEditor(t, 20000, lakeQuery)
	startRun(t, tt, q)
	testutil.WaitFor(t, tt, "the question", func() bool { return testutil.HasTextContaining(tt, scanTitlePart) })
	if !testutil.HasTextContaining(tt, "s3://lake/2026/*.parquet matches 1 file,") ||
		!testutil.HasTextContaining(tt, "Signed by Local S3.") {
		t.Fatalf("the question: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "scan-question")
	if err := tt.Click("Run"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the result", func() bool { return resultRows(tt, q, 1) })
	if runs(t, a, q.Conn, lakeQuery) != 1 {
		t.Fatal("the statement did not run once")
	}
	startRun(t, tt, q)
	testutil.WaitFor(t, tt, "the second run", func() bool { return runs(t, a, q.Conn, lakeQuery) == 2 })
	if testutil.HasTextContaining(tt, scanTitlePart) {
		t.Fatal("asked again")
	}
}

// Cancel runs nothing.
func TestCancelScanDoesNotRun(t *testing.T) {
	duckhome.Isolate(t)
	fakeSizeScan(t, func(_ context.Context, urls []string) ([]query.ScanSize, error) {
		return []query.ScanSize{{Files: 4182, Bytes: 38 << 30}}, nil
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	const stmt = "SELECT count(*) FROM 's3://clickstream/raw/**/*.parquet'"
	cn, q := filesEditor(t, a, tt, stmt)
	startRun(t, tt, q)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Run on 38.0 GB of cloud files?") })
	if !testutil.HasTextContaining(tt, "matches 4,182 files, 38.0 GB in total.") {
		t.Fatalf("the count without its thousands apart: %q", tt.Texts())
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if q.Running || runs(t, a, cn, stmt) != 0 {
		t.Fatal("Cancel ran the statement")
	}
}

// HTTPS files are not sized, as DuckDB would download them: nothing is
// asked, and the footer says the size was not checked.
func TestHTTPSNotEstimated(t *testing.T) {
	duckhome.Isolate(t)
	lowerLargeScan(t, 0)
	calls := fakeSizeScan(t, func(context.Context, []string) ([]query.ScanSize, error) {
		return nil, nil
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	const stmt = "SELECT 1 AS one WHERE 'https://example.com/a.csv' <> ''"
	_, q := filesEditor(t, a, tt, stmt)
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the result", func() bool { return resultRows(tt, q, 1) })
	if calls.Load() != 0 || testutil.HasTextContaining(tt, scanTitlePart) {
		t.Fatalf("sized %d times; texts %q", calls.Load(), tt.Texts())
	}
	if !tt.HasText("https · public · size not checked") {
		t.Fatalf("no footer note: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "scan-footer-https")
}

// A sizing that lasts past its timeout is given up: the run goes on
// without a question, and the footer says the size was not checked.
func TestEstimateTimeoutRunsWithoutAsking(t *testing.T) {
	duckhome.Isolate(t)
	lowerLargeScan(t, 0)
	old := scanSizeTimeout
	scanSizeTimeout = 50 * time.Millisecond
	t.Cleanup(func() { scanSizeTimeout = old })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	fakeSizeScan(t, func(context.Context, []string) ([]query.ScanSize, error) {
		<-release // past the timeout, whatever the context says
		return nil, nil
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	const stmt = "SELECT 1 AS one WHERE 's3://lake/big/*.parquet' <> ''"
	cn, q := filesEditor(t, a, tt, stmt)
	startRun(t, tt, q)
	testutil.WaitFor(t, tt, "the run", func() bool { return runs(t, a, cn, stmt) == 1 && resultRows(tt, q, 1) })
	if testutil.HasTextContaining(tt, scanTitlePart) {
		t.Fatal("asked after the timeout")
	}
	if !testutil.HasTextContaining(tt, "size not checked") {
		t.Fatalf("no footer note: %q", tt.Texts())
	}
}

// The footer names the scheme, the files counted and the signer.
func TestFooterNamesSchemeAndSigner(t *testing.T) {
	_, tt, q := lakeEditor(t, 10, lakeQuery)
	startRun(t, tt, q)
	testutil.WaitFor(t, tt, "the result", func() bool { return resultRows(tt, q, 1) })
	if !tt.HasText("s3 · 1 file · Local S3") {
		t.Fatalf("no footer note: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "scan-footer-s3")
}

// The footer writes a large file count with its thousands apart.
func TestFooterGroupsFileCount(t *testing.T) {
	duckhome.Isolate(t)
	lowerLargeScan(t, 1<<60)
	fakeSizeScan(t, func(context.Context, []string) ([]query.ScanSize, error) {
		return []query.ScanSize{{Files: 4182, Bytes: 1 << 20}}, nil
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	const stmt = "SELECT 1 AS one WHERE 's3://lake/big/*.parquet' <> ''"
	_, q := filesEditor(t, a, tt, stmt)
	startRun(t, tt, q)
	testutil.WaitFor(t, tt, "the result", func() bool { return resultRows(tt, q, 1) })
	if !testutil.HasTextContaining(tt, "s3 · 4,182 files") {
		t.Fatalf("no grouped count in the footer: %q", tt.Texts())
	}
}

// A query of local files sizes nothing and notes nothing.
func TestLocalQueryNoEstimate(t *testing.T) {
	duckhome.Isolate(t)
	lowerLargeScan(t, 0)
	calls := fakeSizeScan(t, func(context.Context, []string) ([]query.ScanSize, error) {
		return nil, nil
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	_, q := filesEditor(t, a, tt, "SELECT 'local/orders.parquet' AS path")
	runAt(t, tt, q, "SELECT", query.RunStatement)
	testutil.WaitFor(t, tt, "the result", func() bool { return resultRows(tt, q, 1) })
	if calls.Load() != 0 {
		t.Fatalf("sized %d times", calls.Load())
	}
	for _, s := range tt.Texts() {
		if strings.Contains(s, "size not checked") || strings.HasPrefix(s, "s3 ·") {
			t.Fatalf("a cloud note: %q", s)
		}
	}
}
