package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"

	"github.com/egoist/mygo/ui"
)

// cappedLake lists s3://lake/ past the cap, none of whose names hold
// "orders-9", and answers any narrower listing with what starts with it:
// the folder orders-9/ and the file orders-90000.parquet. It records the
// prefixes asked, in order.
func cappedLake(t *testing.T) *listedPrefixes {
	t.Helper()
	installedAre(t, "httpfs", "aws")
	l := &listedPrefixes{}
	fakeLister(t, func(_ context.Context, prefix string, _ *atomic.Int64) (bucketPage, error) {
		l.add(prefix)
		if prefix == "s3://lake/" {
			var files []string
			for i := range listCap + 1 {
				files = append(files, fmt.Sprintf("s3://lake/raw/%05d.json", i))
			}
			return groupObjects(prefix, files), nil
		}
		var files []string
		for _, f := range []string{"s3://lake/orders-9/a.parquet", "s3://lake/orders-90000.parquet"} {
			if strings.HasPrefix(f, prefix) {
				files = append(files, f)
			}
		}
		return groupObjects("s3://lake/", files), nil
	})
	return l
}

type listedPrefixes struct {
	mu       sync.Mutex
	prefixes []string
}

func (l *listedPrefixes) add(p string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prefixes = append(l.prefixes, p)
}

func (l *listedPrefixes) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.prefixes)
}

// openCappedLake shows the capped scope of the lake credential.
func openCappedLake(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeCredential())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	a.nav.expand(credNode(a, "lake"))
	testutil.WaitFor(t, tt, "the capped listing", func() bool { return tt.HasText(noteCapped) })
	return a, tt
}

// typeFilter types text in the navigator's filter a letter a frame, as
// fast as a person types.
func typeFilter(tt *ui.Tester, a *App, text string) {
	for i := range text {
		a.nav.filter.Set(text[:i+1])
		tt.Frame()
		tt.Advance(50 * time.Millisecond)
	}
}

// The filter, in a folder listed past the cap, lists again the names
// that start with it once typing pauses, and shows them marked.
func TestFilterListsCappedFolder(t *testing.T) {
	l := cappedLake(t)
	a, tt := openCappedLake(t)
	a.nav.filter.Set("orders-9")
	tt.Frame()
	if got := l.all(); len(got) != 1 {
		t.Fatalf("listed before the pause: %q", got)
	}
	testutil.WaitFor(t, tt, "the matches", func() bool { return tt.HasText("orders-90000.parquet") })
	if !tt.HasText("orders-9/") || !testutil.HasTextContaining(tt, "Matches for “orders-9”") {
		t.Fatalf("want the folder, the file and the mark: %q", tt.Texts())
	}
	if got := l.all(); !slices.Equal(got, []string{"s3://lake/", "s3://lake/orders-9"}) {
		t.Fatalf("listings %q", got)
	}
	testutil.Snapshot(t, tt, "storage-filter-matches")
}

// Typing several letters lists once, for the text typed last.
func TestFilterDebounces(t *testing.T) {
	l := cappedLake(t)
	a, tt := openCappedLake(t)
	typeFilter(tt, a, "orders-9")
	testutil.WaitFor(t, tt, "the matches", func() bool { return tt.HasText("orders-90000.parquet") })
	time.Sleep(400 * time.Millisecond)
	tt.Frame()
	if got := l.all(); !slices.Equal(got, []string{"s3://lake/", "s3://lake/orders-9"}) {
		t.Fatalf("listings %q", got)
	}
}

// Cleared, the filter shows the capped list again, without listing.
func TestFilterClearRestoresCap(t *testing.T) {
	l := cappedLake(t)
	a, tt := openCappedLake(t)
	a.nav.filter.Set("orders-9")
	testutil.WaitFor(t, tt, "the matches", func() bool { return tt.HasText("orders-90000.parquet") })
	a.nav.filter.Set("")
	tt.Frame()
	tt.Frame()
	if tt.HasText("orders-90000.parquet") || testutil.HasTextContaining(tt, "Matches for") || !tt.HasText(noteCapped) {
		t.Fatalf("after clearing: %q", tt.Texts())
	}
	time.Sleep(400 * time.Millisecond)
	tt.Frame()
	if got := l.all(); len(got) != 2 {
		t.Fatalf("listings %q", got)
	}
	for key := range a.nav.storage.lists {
		if key.match != "" {
			t.Fatalf("the filter's listing is kept: %+v", key)
		}
	}
}

// Glob characters typed are matched as themselves.
func TestFilterEscapesGlob(t *testing.T) {
	l := cappedLake(t)
	a, tt := openCappedLake(t)
	a.nav.filter.Set("a*b?[1]")
	testutil.WaitFor(t, tt, "the listing", func() bool { return len(l.all()) == 2 })
	if got := l.all()[1]; got != "s3://lake/a[*]b[?][[]1]" {
		t.Fatalf("listed %q", got)
	}
}
