package app

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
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

// lakeObjects are the fake lake bucket's objects, with their sizes.
var lakeObjects = map[string]int64{
	"s3://lake/2025/a.parquet":          10,
	"s3://lake/2026/11/x.parquet":       10,
	"s3://lake/2026/orders-11.parquet":  2 << 20,
	"s3://lake/2026/orders-12.parquet":  3 << 20,
	"s3://lake/2026/manifest.json":      512,
	"s3://other/2026/orders-11.parquet": 1,
}

// listings counts the fake bucket's listings, by prefix.
type listings struct {
	mu    sync.Mutex
	calls map[string]int
}

func (l *listings) of(prefix string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls[prefix]
}

func (l *listings) total() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, c := range l.calls {
		n += c
	}
	return n
}

// fakeLake lists lakeObjects, counting the listings; wait, when set, runs
// before each answers, as a slow listing.
func fakeLake(t *testing.T, wait func(ctx context.Context, prefix string) error) *listings {
	t.Helper()
	l := &listings{calls: map[string]int{}}
	fakeLister(t, func(ctx context.Context, prefix string, _ *atomic.Int64) (bucketPage, error) {
		l.mu.Lock()
		l.calls[prefix]++
		l.mu.Unlock()
		if wait != nil {
			if err := wait(ctx, prefix); err != nil {
				return bucketPage{}, err
			}
		}
		var files []string
		for u := range lakeObjects {
			if strings.HasPrefix(u, prefix) {
				files = append(files, u)
			}
		}
		page := groupObjects(prefix, files)
		for i, e := range page.entries {
			if !e.folder {
				page.entries[i].size = lakeObjects[e.url]
			}
		}
		return page, nil
	})
	return l
}

// lakeApp is an app whose project has the lake credential, its
// extensions installed.
func lakeApp(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	duckhome.Isolate(t)
	installedAre(t, "httpfs", "aws")
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeCredential())
	return a, testutil.NewTester(t, a.viewMain, 1200, 800)
}

// framesFor draws frames for d, as time passes with nothing typed.
func framesFor(tt *ui.Tester, d time.Duration) {
	for rem := d; rem > 0; {
		adv := min(50*time.Millisecond, rem)
		rem -= adv
		tt.Advance(adv)
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}
}

// offersPaths reports whether the editor's completions show, with each
// of names.
func offersPaths(tt *ui.Tester, q *query.Tab, names ...string) bool {
	if !q.Editor.State.CompletionsOpen() {
		return false
	}
	for _, n := range names {
		if !tt.HasText(n) {
			return false
		}
	}
	return true
}

// A folder the navigator listed completes at once, from its listing:
// files with their sizes; accepting a folder completes inside it.
func TestURLCompletionFromCache(t *testing.T) {
	calls := fakeLake(t, nil)
	a, tt := lakeApp(t)
	tt.Frame()
	cred := credNode(a, "lake")
	folder := navNode{kind: nodeBucketFolder, projectDir: a.projects[0].Dir, folder: "lake", name: "s3://lake/2026/", under: "s3://lake/"}
	a.nav.expand(cred)
	a.nav.expand(folder)
	testutil.WaitFor(t, tt, "the navigator's listing", func() bool { return tt.HasText("orders-12.parquet") })
	a.nav.collapse(folder)
	a.nav.collapse(cred)
	tt.Frame()
	if tt.HasText("orders-12.parquet") {
		t.Fatal("the folder still shows in the navigator")
	}
	_, q := filesEditor(t, a, tt, "")
	tt.Type("SELECT * FROM 's3://lake/2026/o")
	tt.Frame()
	tt.Frame()
	if !offersPaths(tt, q, "orders-11.parquet", "orders-12.parquet", "2.0 MB") {
		t.Fatalf("no completion from the cached listing: open %v, texts %q", q.Editor.State.CompletionsOpen(), tt.Texts())
	}
	testutil.Snapshot(t, tt, "url-completion")
	if calls.of("s3://lake/2026/") != 1 {
		t.Fatalf("listed again: %v", calls.calls)
	}
	// A folder accepted opens its own level.
	q.Editor.SetText("SELECT * FROM 's3://lake/202")
	testutil.SetCaret(tt, q.Editor, len(q.Editor.Text()))
	tt.Type("6")
	tt.Frame()
	testutil.WaitFor(t, tt, "the folder", func() bool { return offersPaths(tt, q, "2026/") })
	testutil.Snapshot(t, tt, "url-completion-folder")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := q.Editor.Text(); got != "SELECT * FROM 's3://lake/2026/" {
		t.Fatalf("after accepting the folder: %q", got)
	}
	tt.Frame()
	if !offersPaths(tt, q, "orders-11.parquet", "11/") {
		t.Fatalf("accepting a folder does not complete inside it: open %v, texts %q", q.Editor.State.CompletionsOpen(), tt.Texts())
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := q.Editor.Text(); !strings.HasPrefix(got, "SELECT * FROM 's3://lake/2026/") || strings.HasSuffix(got, "/") {
		t.Fatalf("after accepting a file: %q", got)
	}
}

// A folder not listed yet is listed once typing pauses, not at each key,
// and completes when its listing arrives.
func TestURLCompletionListsOnce(t *testing.T) {
	calls := fakeLake(t, nil)
	a, tt := lakeApp(t)
	_, q := filesEditor(t, a, tt, "")
	tt.Type("SELECT * FROM 's3://lake/2026/")
	tt.Frame()
	for _, k := range []string{"o", "r", "d"} {
		tt.Type(k)
		tt.Frame()
		if n := calls.total(); n != 0 {
			t.Fatalf("listed while typing %q: %d", k, n)
		}
	}
	testutil.WaitFor(t, tt, "the completion", func() bool { return offersPaths(tt, q, "orders-11.parquet", "orders-12.parquet") })
	framesFor(tt, 400*time.Millisecond)
	if calls.of("s3://lake/2026/") != 1 || calls.total() != 1 {
		t.Fatalf("listings %v, want one of s3://lake/2026/", calls.calls)
	}
	// More typing in the folder reads the listing kept.
	tt.Type("e")
	framesFor(tt, 400*time.Millisecond)
	if calls.total() != 1 || !offersPaths(tt, q, "orders-11.parquet") {
		t.Fatalf("listings %v, open %v", calls.calls, q.Editor.State.CompletionsOpen())
	}
}

// A URL no credential's scope covers completes nothing and lists nothing,
// nor does a public one.
func TestURLCompletionOutsideScopeNothing(t *testing.T) {
	calls := fakeLake(t, nil)
	a, tt := lakeApp(t)
	_, q := filesEditor(t, a, tt, "")
	for _, text := range []string{"SELECT * FROM 's3://other/2026/o", "SELECT * FROM 'https://lake/2026/o", "SELECT * FROM 'gs://lake/2026/o"} {
		q.Editor.SetText("")
		tt.Frame()
		tt.Type(text)
		framesFor(tt, 400*time.Millisecond)
		if calls.total() != 0 || tt.HasText("orders-11.parquet") {
			t.Fatalf("%s: listings %v, texts %q", text, calls.calls, tt.Texts())
		}
	}
}

// On another engine, a URL completes nothing and lists nothing.
func TestURLCompletionNotOnOtherEngines(t *testing.T) {
	calls := fakeLake(t, nil)
	a, tt := lakeApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	connectNow(t, a, tt, cn)
	q := newAppEditor(t, a, tt, cn, "")
	tt.Type("SELECT * FROM 's3://lake/2026/o")
	framesFor(tt, 400*time.Millisecond)
	if calls.total() != 0 || tt.HasText("orders-11.parquet") {
		t.Fatalf("listings %v, texts %q", calls.calls, tt.Texts())
	}
	if !q.Editor.HasFocus() {
		t.Fatal("the editor lost the keys")
	}
}

// Leaving the literal before the pause lists nothing; leaving it while
// its folder is listed stops the listing.
func TestURLCompletionCancelledWhenCaretLeaves(t *testing.T) {
	var stopped atomic.Int32
	calls := fakeLake(t, func(ctx context.Context, _ string) error {
		<-ctx.Done()
		stopped.Add(1)
		return ctx.Err()
	})
	a, tt := lakeApp(t)
	_, q := filesEditor(t, a, tt, "")
	tt.Type("SELECT * FROM 's3://lake/2026/o")
	tt.Frame()
	testutil.SetCaret(tt, q.Editor, 0)
	framesFor(tt, 400*time.Millisecond)
	if calls.total() != 0 {
		t.Fatalf("listed after the caret left: %v", calls.calls)
	}
	// At the scope's own level, whose credential row the navigator shows.
	q.Editor.SetText("")
	tt.Frame()
	tt.Type("SELECT * FROM 's3://lake/2")
	testutil.WaitFor(t, tt, "the listing", func() bool { return calls.of("s3://lake/") == 1 })
	framesFor(tt, 300*time.Millisecond)
	if stopped.Load() != 0 {
		t.Fatal("the listing stopped with the caret in the literal")
	}
	testutil.SetCaret(tt, q.Editor, 0)
	testutil.WaitFor(t, tt, "the listing stopped", func() bool { return stopped.Load() == 1 })
	if calls.total() != 1 {
		t.Fatalf("listings %v", calls.calls)
	}
}

// Against a real bucket: the folder's files complete with their sizes.
func TestURLCompletionFromBucket(t *testing.T) {
	s := s3server.Start(t)
	s.Bucket(t, "lake")
	duckhome.Isolate(t, "httpfs")
	writeParquet(t, s, "lake", "2026/orders-11.parquet", 100)
	writeParquet(t, s, "lake", "2026/orders-12.parquet", 200)
	if err := os.MkdirAll(s.Path(t, "lake", "2026/archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeParquet(t, s, "lake", "2026/archive/old.parquet", 1)
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, localCredential(s))
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	_, q := filesEditor(t, a, tt, "")
	tt.Type("SELECT * FROM 's3://lake/2026/")
	tt.Type("o")
	testutil.WaitFor(t, tt, "the completion", func() bool { return offersPaths(tt, q, "orders-11.parquet", "orders-12.parquet") })
	if !testutil.HasTextContaining(tt, " KB") && !testutil.HasTextContaining(tt, " B") {
		t.Fatalf("no sizes: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "url-completion-bucket")
}

// lakeFolder is the navigator's row of a folder of the lake credential.
func lakeFolder(a *App, url string) navNode {
	return navNode{kind: nodeBucketFolder, projectDir: a.projects[0].Dir, folder: "lake", name: url, under: "s3://lake/"}
}

// A folder the navigator was listing when typing paused, whose row then
// closed and stopped it, is listed for the editor after the next pause.
func TestURLCompletionListsAfterNavigatorStops(t *testing.T) {
	var calls *listings
	calls = fakeLake(t, func(ctx context.Context, prefix string) error {
		if prefix == "s3://lake/2026/" && calls.of(prefix) == 1 {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	})
	a, tt := lakeApp(t)
	tt.Frame()
	a.nav.expand(credNode(a, "lake"))
	testutil.WaitFor(t, tt, "the scope's listing", func() bool { return tt.HasText("2026/") })
	a.nav.expand(lakeFolder(a, "s3://lake/2026/"))
	testutil.WaitFor(t, tt, "the folder's listing", func() bool { return calls.of("s3://lake/2026/") == 1 })
	_, q := filesEditor(t, a, tt, "")
	tt.Type("SELECT * FROM 's3://lake/2026/o")
	framesFor(tt, 400*time.Millisecond)
	a.nav.collapse(lakeFolder(a, "s3://lake/2026/"))
	testutil.WaitFor(t, tt, "the completion", func() bool { return offersPaths(tt, q, "orders-11.parquet") })
	if n := calls.of("s3://lake/2026/"); n != 2 {
		t.Fatalf("listings of the folder: %d, want 2", n)
	}
}

// A listing the editor started that the navigator's open row then shows
// is not stopped as the caret leaves the literal.
func TestURLCompletionKeepsListingTheNavigatorShows(t *testing.T) {
	var stopped atomic.Int32
	calls := fakeLake(t, func(ctx context.Context, prefix string) error {
		if prefix != "s3://lake/2026/" {
			return nil
		}
		<-ctx.Done()
		stopped.Add(1)
		return ctx.Err()
	})
	a, tt := lakeApp(t)
	_, q := filesEditor(t, a, tt, "")
	tt.Type("SELECT * FROM 's3://lake/2026/o")
	testutil.WaitFor(t, tt, "the editor's listing", func() bool { return calls.of("s3://lake/2026/") == 1 })
	a.nav.expand(credNode(a, "lake"))
	testutil.WaitFor(t, tt, "the scope's listing", func() bool { return tt.HasText("2026/") })
	a.nav.expand(lakeFolder(a, "s3://lake/2026/"))
	framesFor(tt, 100*time.Millisecond)
	testutil.SetCaret(tt, q.Editor, 0)
	framesFor(tt, 300*time.Millisecond)
	if stopped.Load() != 0 || calls.of("s3://lake/2026/") != 1 {
		t.Fatalf("stopped %d, listings %v", stopped.Load(), calls.calls)
	}
	// Collapsed with no editor waiting, it stops.
	a.nav.collapse(lakeFolder(a, "s3://lake/2026/"))
	testutil.WaitFor(t, tt, "the listing stopped", func() bool { return stopped.Load() == 1 })
}

// A listing that failed is tried again after the next pause in typing,
// not before it.
func TestURLCompletionRetriesAfterFailure(t *testing.T) {
	var calls *listings
	calls = fakeLake(t, func(_ context.Context, prefix string) error {
		if prefix == "s3://lake/2026/" && calls.of(prefix) == 1 {
			return errors.New("connection reset")
		}
		return nil
	})
	a, tt := lakeApp(t)
	_, q := filesEditor(t, a, tt, "")
	tt.Type("SELECT * FROM 's3://lake/2026/o")
	testutil.WaitFor(t, tt, "the listing", func() bool { return calls.of("s3://lake/2026/") == 1 })
	framesFor(tt, 600*time.Millisecond)
	if calls.total() != 1 || q.Editor.State.CompletionsOpen() {
		t.Fatalf("listings %v, open %v", calls.calls, q.Editor.State.CompletionsOpen())
	}
	tt.Type("r")
	testutil.WaitFor(t, tt, "the completion", func() bool { return offersPaths(tt, q, "orders-11.parquet") })
	if n := calls.of("s3://lake/2026/"); n != 2 {
		t.Fatalf("listings of the folder: %d, want 2", n)
	}
}
