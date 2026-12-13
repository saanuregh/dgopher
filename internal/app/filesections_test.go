package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/ui/dashboard"
)

func TestFileSectionReadFilesCache(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	now := time.Now()
	a.projectFiles.now = func() time.Time { return now }
	p := a.projects[0]
	first := dashboard.File(p, "", "Sales")
	if _, err := (&dashboard.Dashboard{Name: "Sales", Panels: []dashboard.Panel{}}).Save(first, nil); err != nil {
		t.Fatal(err)
	}
	got := a.readFiles(p, dashboardsSection)
	if len(got.Files) != 1 {
		t.Fatalf("initial files = %v, want 1", got.Files)
	}

	// External disk change within the 2s TTL must not re-stat.
	second := dashboard.File(p, "", "Ops")
	if _, err := (&dashboard.Dashboard{Name: "Ops", Panels: []dashboard.Panel{}}).Save(second, nil); err != nil {
		t.Fatal(err)
	}
	future := now.Add(time.Minute)
	if err := os.Chtimes(dashboardsSection.root(p), future, future); err != nil {
		t.Fatal(err)
	}
	now = now.Add(fileStatTTL - time.Millisecond)
	if cached := a.readFiles(p, dashboardsSection); len(cached.Files) != 1 {
		t.Fatalf("within 2s TTL readFiles re-statted disk: got %v, want cached 1 file", cached.Files)
	}

	// Invalidation picks up changes immediately on the next read.
	a.invalidateFileLists()
	if refreshed := a.readFiles(p, dashboardsSection); len(refreshed.Files) != 2 {
		t.Fatalf("after invalidation readFiles = %v, want 2 files", refreshed.Files)
	}

	// Another external disk change is picked up once the 2s TTL expires.
	third := dashboard.File(p, "", "Costs")
	if _, err := (&dashboard.Dashboard{Name: "Costs", Panels: []dashboard.Panel{}}).Save(third, nil); err != nil {
		t.Fatal(err)
	}
	later := future.Add(time.Minute)
	if err := os.Chtimes(dashboardsSection.root(p), later, later); err != nil {
		t.Fatal(err)
	}
	now = now.Add(fileStatTTL)
	if expired := a.readFiles(p, dashboardsSection); len(expired.Files) != 3 {
		t.Fatalf("after TTL expiry readFiles = %v, want 3 files", expired.Files)
	}
}

func TestBookmarkMissingCache(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	now := time.Now()
	a.projectFiles.now = func() time.Time { return now }
	p := a.projects[0]
	path := filepath.Join(p.Queries, "orders.sql")
	if err := os.MkdirAll(p.Queries, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("SELECT 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := project.Bookmark{Name: "orders", File: p.StoredPath(path)}
	if why := a.bookmarkMissing(p, b); why != "" {
		t.Fatalf("existing file reported missing: %q", why)
	}

	// External removal within the 2s TTL must use the cached result.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	now = now.Add(fileStatTTL - time.Millisecond)
	if why := a.bookmarkMissing(p, b); why != "" {
		t.Fatalf("within 2s TTL bookmarkMissing re-statted disk: got %q, want cached empty", why)
	}

	// After TTL expiry, bookmarkMissing re-stats and reports the file gone.
	now = now.Add(time.Millisecond)
	if why := a.bookmarkMissing(p, b); why == "" {
		t.Fatalf("after TTL expiry bookmarkMissing = %q, want missing message", why)
	}

	// Recreating the file and invalidating picks it up immediately.
	if err := os.WriteFile(path, []byte("SELECT 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.invalidateBookmarkMissing()
	if why := a.bookmarkMissing(p, b); why != "" {
		t.Fatalf("after invalidation bookmarkMissing = %q, want empty", why)
	}
}

func TestConnFormFileErrorCache(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pathA := filepath.Join(dir, "a.sqlite")
	pathB := filepath.Join(dir, "b.sqlite")
	if err := os.WriteFile(pathA, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	f := &connForm{
		cfg:                db.Config{Database: pathA},
		engine:             db.SQLite.Label(),
		connFormValidation: connFormValidation{now: func() time.Time { return now }},
	}
	if got := f.fileError(); got != "" {
		t.Fatalf("existing file error = %q, want empty", got)
	}

	// Removing the file externally within the 2s TTL must use the cached result.
	if err := os.Remove(pathA); err != nil {
		t.Fatal(err)
	}
	now = now.Add(fileStatTTL - time.Millisecond)
	if got := f.fileError(); got != "" {
		t.Fatalf("within 2s TTL fileError re-statted disk: got %q, want cached empty", got)
	}

	// Changing the path must invalidate immediately.
	f.cfg.Database = pathB
	if got := f.fileError(); got == "" {
		t.Fatalf("after path change to missing file, fileError = %q, want error", got)
	}

	// Switching back to pathA (missing) and recreating it: cached until TTL or engine/readOnly change.
	f.cfg.Database = pathA
	if got := f.fileError(); got == "" {
		t.Fatalf("missing pathA fileError = %q, want error", got)
	}
	if err := os.WriteFile(pathA, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := f.fileError(); got == "" {
		t.Fatalf("within 2s TTL after recreating pathA, fileError = %q, want cached error", got)
	}
	// Changing ReadOnly invalidates immediately.
	f.cfg.ReadOnly = true
	if got := f.fileError(); got != "" {
		t.Fatalf("after ReadOnly change, fileError = %q, want empty", got)
	}
	// Removing again and advancing past TTL invalidates via TTL.
	if err := os.Remove(pathA); err != nil {
		t.Fatal(err)
	}
	now = now.Add(fileStatTTL)
	if got := f.fileError(); got == "" {
		t.Fatalf("after TTL expiry on removed pathA, fileError = %q, want error", got)
	}
}
