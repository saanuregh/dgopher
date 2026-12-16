package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// listedLakeApp lists s3://lake/2026/orders-11.parquet under the lake
// credential, its 2026/ folder open.
func listedLakeApp(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	duckhome.Isolate(t)
	installedAre(t, "httpfs", "aws")
	fakeLister(t, func(_ context.Context, prefix string, _ *atomic.Int64) (bucketPage, error) {
		return groupObjects(prefix, []string{"s3://lake/2026/orders-11.parquet", "s3://lake/2026/notes.csv"}), nil
	})
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, lakeCredential())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	a.nav.expand(credNode(a, "lake"))
	testutil.WaitFor(t, tt, "the listing", func() bool { return tt.HasText("2026/") })
	a.nav.expand(navNode{kind: nodeBucketFolder, projectDir: a.projects[0].Dir, folder: "lake", name: "s3://lake/2026/", under: "s3://lake/"})
	testutil.WaitFor(t, tt, "the folder's listing", func() bool { return tt.HasText("orders-11.parquet") })
	return a, tt
}

// editorAtEnd opens an editor on the project's Files (DuckDB), its caret
// after its text.
func editorAtEnd(t *testing.T, a *App, tt *ui.Tester, cn *connection.Conn) *query.Tab {
	t.Helper()
	q := newAppEditor(t, a, tt, cn, "SELECT * FROM ")
	testutil.SetCaret(tt, q.Editor, len(q.Editor.Text()))
	tt.Frame()
	return q
}

// A file's menu writes the DuckDB call reading it at the editor's caret.
func TestInsertFileIntoEditor(t *testing.T) {
	a, tt := listedLakeApp(t)
	q := editorAtEnd(t, a, tt, a.filesConnection(a.projects[0]))
	before := q.Editor.Text()
	if err := tt.RightClick("orders-11.parquet"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "storage-file-menu")
	if err := chooseMenuItem(tt, "Insert into Editor"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "storage-file-inserted")
	if want := before + "read_parquet('s3://lake/2026/orders-11.parquet')"; q.Editor.Text() != want {
		t.Fatalf("the editor holds %q, want %q", q.Editor.Text(), want)
	}
	// A CSV is read with read_csv; the row drags the same text.
	n := navNode{kind: nodeBucketFile, projectDir: a.projects[0].Dir, folder: "lake", name: "s3://lake/2026/notes.csv", under: "s3://lake/2026/"}
	if got := a.fileDragNode(a.nav.files.Item(filesRowOf(a, n))); got != (widgets.NameDrag{Text: "read_csv('s3://lake/2026/notes.csv')"}) {
		t.Fatalf("the CSV's row drags %#v", got)
	}
}

// A folder's menu writes the read of all its Parquet files, at any depth.
func TestInsertFolderIntoEditor(t *testing.T) {
	a, tt := listedLakeApp(t)
	q := editorAtEnd(t, a, tt, a.filesConnection(a.projects[0]))
	before := q.Editor.Text()
	chooseOn(t, tt, "2026/", "Insert into Editor")
	if want := before + "read_parquet('s3://lake/2026/**/*.parquet')"; q.Editor.Text() != want {
		t.Fatalf("the editor holds %q, want %q", q.Editor.Text(), want)
	}
}

// A file dragged onto a Files editor writes its read at the caret.
func TestDragBucketFileIntoEditor(t *testing.T) {
	a, tt := listedLakeApp(t)
	q := editorAtEnd(t, a, tt, a.filesConnection(a.projects[0]))
	before := q.Editor.Text()
	dragTo(t, tt, "orders-11.parquet", "SQL editor")
	if want := before + "read_parquet('s3://lake/2026/orders-11.parquet')"; q.Editor.Text() != want {
		t.Fatalf("after the drag the editor holds %q, want %q", q.Editor.Text(), want)
	}
}

// Without an editor that reads cloud storage in front, nothing is
// written: a notice says what to open.
func TestInsertWithoutCloudEditorSays(t *testing.T) {
	a, tt := listedLakeApp(t)
	chooseOn(t, tt, "orders-11.parquet", "Insert into Editor")
	if !tt.HasText("Open an editor on Files (DuckDB) first") {
		t.Fatalf("no notice: %q", tt.Texts())
	}
	// An editor on a SQLite connection does not read the bucket.
	file := filepath.Join(t.TempDir(), "x.db")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cn := a.addConn(a.projects[0], db.Config{Name: "local", Engine: db.SQLite, Database: file})
	q := editorAtEnd(t, a, tt, cn)
	before := q.Editor.Text()
	chooseOn(t, tt, "orders-11.parquet", "Insert into Editor")
	if q.Editor.Text() != before || !strings.Contains(strings.Join(tt.Texts(), "\n"), "Open an editor on Files (DuckDB) first") {
		t.Fatalf("the editor holds %q; %q", q.Editor.Text(), tt.Texts())
	}
}
