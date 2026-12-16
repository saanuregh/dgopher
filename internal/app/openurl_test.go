package app

import (
	"database/sql"
	"dgopher/internal/cloudstorage"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"
	"dgopher/internal/testutil/s3server"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// typeURL opens Open URL by its key and types text into it.
func typeURL(t *testing.T, a *App, tt *ui.Tester, text string) {
	t.Helper()
	tt.Frame()
	k, ok := keymap.Primary(keymap.OpenURL)
	if !ok {
		t.Fatal("Open URL has no key")
	}
	tt.Key(k.Mods, k.Key)
	tt.Frame()
	p := a.dialogSlots.palette.Peek()
	if p == nil || !p.urls {
		t.Fatalf("the key did not open Open URL: %+v", p)
	}
	p.query.Set(text)
	tt.Frame()
}

func shownTitles(a *App) []string {
	var titles []string
	for _, it := range a.dialogSlots.palette.Peek().shown {
		titles = append(titles, it.title+" | "+it.detail)
	}
	return titles
}

// The Open row names the format and what signs the URL: a credential by
// its name and environment, the AWS chain for an uncovered s3:// URL,
// or nothing for a public https:// one.
func TestOpenURLNamesSigner(t *testing.T) {
	t.Parallel()
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, cloudstorage.Credential{ID: "lake", Name: "prod-lake", Kind: cloudstorage.S3, Scope: "s3://acme-prod-lake/", SignIn: cloudstorage.AWSChain, Env: db.Production})
	addCredential(t, a, cloudstorage.Credential{ID: "dev", Name: "dev-lake", Kind: cloudstorage.S3, Scope: "s3://acme-dev-lake/", SignIn: cloudstorage.AWSChain})
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	for _, c := range []struct{ url, open string }{
		{"s3://acme-prod-lake/2026/*.parquet", "Open | Parquet · prod-lake signs · Production"},
		{"s3://acme-dev-lake/a.csv", "Open | CSV · dev-lake signs"},
		{"s3://partner-share/drop/orders.csv", "Open | CSV · signed by your AWS chain (no storage credential)"},
		{"https://data.example.org/opendata/trips.csv?sig=1", "Open | CSV · public"},
	} {
		typeURL(t, a, tt, c.url)
		want := []string{c.open, "Import into a Connection… | "}
		if c.url == "s3://partner-share/drop/orders.csv" {
			want = append(want, "New Storage Credential for s3://partner-share/… | ")
		}
		if got := shownTitles(a); !slices.Equal(got, want) {
			t.Errorf("%s: rows %q, want %q", c.url, got, want)
		}
		if !tt.HasText(widgets.KeyLabel("⌥↵")) {
			t.Errorf("%s: no Alt+Enter key shown: %q", c.url, tt.Texts())
		}
		switch c.url {
		case "s3://acme-prod-lake/2026/*.parquet":
			testutil.Snapshot(t, tt, "openurl-credential")
		case "s3://partner-share/drop/orders.csv":
			testutil.Snapshot(t, tt, "openurl-aws-chain")
		default:
			if strings.HasPrefix(c.url, "https") {
				testutil.Snapshot(t, tt, "openurl-public")
			}
		}
		a.dialogSlots.palette.Clear()
	}
}

func TestOpenURLRefusesUnknownScheme(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	typeURL(t, a, tt, "ftp://files.example.org/a.csv")
	if len(a.dialogSlots.palette.Peek().shown) != 0 || !tt.HasText("Not a URL DGopher can open. Use s3://, gs://, r2://, az:// or https://.") {
		t.Fatalf("rows %q, texts %q", shownTitles(a), tt.Texts())
	}
	testutil.Snapshot(t, tt, "openurl-unknown-scheme")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if a.focusedWindow().tabs().Len() != 0 {
		t.Fatal("Enter opened a tab")
	}
}

func TestOpenURLRefusesExcel(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	typeURL(t, a, tt, "s3://acme-prod-lake/finance/q3.xlsx")
	if len(a.dialogSlots.palette.Peek().shown) != 0 || !tt.HasText("Excel files can't be read from a URL yet. Download it, then drop the file.") {
		t.Fatalf("rows %q, texts %q", shownTitles(a), tt.Texts())
	}
	testutil.Snapshot(t, tt, "openurl-excel")
	a.dialogSlots.palette.Clear()
	typeURL(t, a, tt, "https://example.org/feed.xml")
	if len(a.dialogSlots.palette.Peek().shown) != 0 || !tt.HasText("XML files can't be read from a URL yet. Download it, then drop the file.") {
		t.Fatalf("rows %q, texts %q", shownTitles(a), tt.Texts())
	}
}

// A pre-signed URL's signature is kept neither in Recent nor in the
// editor's comment line; Open URL lists it when nothing is typed.
func TestRecentDropsQuery(t *testing.T) {
	duckhome.Isolate(t)
	fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	const signed = "https://data.example.org/opendata/trips.csv?X-Amz-Signature=secret"
	typeURL(t, a, tt, signed)
	tt.Key(0, ui.KeyEnter)
	// The editor's run ends asking for httpfs, which the test's DuckDB
	// lacks: the question, a dialog that takes the keys, is waited for so
	// it can be dismissed before Open URL's key is pressed again.
	testutil.WaitFor(t, tt, "the editor's run to ask for httpfs", func() bool {
		q, ok := a.ActiveTab().(*query.Tab)
		return ok && q.Title() == "trips.csv" && !q.Running && a.dialogSlots.extensions.Peek() != nil
	})
	q := a.ActiveTab().(*query.Tab)
	comment := ""
	for _, line := range strings.Split(q.Editor.Text(), "\n") {
		if strings.Contains(line, "read in place") {
			comment = line
		}
	}
	if strings.Contains(comment, "secret") || !strings.Contains(comment, "-- https://data.example.org/opendata/trips.csv, read in place by DuckDB") {
		t.Errorf("the comment line %q", comment)
	}
	if !strings.Contains(q.Editor.Text(), "'"+signed+"'") {
		t.Errorf("the query does not read the URL as given: %q", q.Editor.Text())
	}
	// The signature would stay in a query file, which a project may
	// commit: the editor keeps none.
	if q.Path != "" {
		t.Errorf("the editor of a signed URL has a file: %s", q.Path)
	}
	filepath.WalkDir(a.projects[0].Dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if data, _ := os.ReadFile(path); strings.Contains(string(data), "X-Amz-Signature") {
				t.Errorf("%s holds the signature", path)
			}
		}
		return nil
	})
	if got := loadRecentURLs(a.projects[0]); !slices.Equal(got, []string{"https://data.example.org/opendata/trips.csv"}) {
		t.Fatalf("recent %q", got)
	}
	a.confirm.Clear()
	a.dialogSlots.extensions.Clear()
	typeURL(t, a, tt, "")
	if p := a.dialogSlots.palette.Peek(); !tt.HasText("RECENT") || len(p.shown) != 1 || p.shown[0].title != "https://data.example.org/opendata/trips.csv" || p.shown[0].detail != "public" {
		t.Fatalf("recent rows %q, texts %q", shownTitles(a), tt.Texts())
	}
	testutil.Snapshot(t, tt, "openurl-recent")
}

// The editor of a signed URL keeps no file, so closing it once edited
// asks first: its text would be lost.
func TestSignedURLEditorAsksBeforeClosingEdits(t *testing.T) {
	duckhome.Isolate(t)
	fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	typeURL(t, a, tt, "https://data.example.org/trips.csv?X-Goog-Signature=abc")
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the editor's run to ask for httpfs", func() bool {
		q, ok := a.ActiveTab().(*query.Tab)
		return ok && q.Title() == "trips.csv" && !q.Running && a.dialogSlots.extensions.Peek() != nil
	})
	a.confirm.Clear()
	a.dialogSlots.extensions.Clear()
	q := a.ActiveTab().(*query.Tab)
	if q.Mark() != "" {
		t.Fatalf("unedited, it marks %q", q.Mark())
	}
	q.SetText(q.FileText() + "\nSELECT 2;\n")
	a.closeTabOf(q)
	tt.Frame()
	if a.closing.Peek() == nil || !strings.Contains(a.closing.Peek().reason, "in no file") {
		t.Fatalf("closed without asking: %+v", a.closing.Peek())
	}
}

// A dropped local file whose name holds glob characters is read as
// exactly that file, not as a pattern matching others.
func TestLocalGlobCharactersStillEscaped(t *testing.T) {
	duckhome.Isolate(t)
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "d1.csv"), []byte("n\n1\n2\n3\n"), 0o600)
	bracketed := filepath.Join(dir, "d[1].csv")
	os.WriteFile(bracketed, []byte("n\n7\n"), 0o600)
	tt.Frame()
	if !tt.DropFiles(ui.Point{X: 500, Y: 350}, bracketed) {
		t.Fatal("the window did not take the dropped file")
	}
	testutil.WaitFor(t, tt, "the file's one row", func() bool {
		q, ok := a.ActiveTab().(*query.Tab)
		return ok && resultRows(tt, q, 1)
	})
	if q := a.ActiveTab().(*query.Tab); !strings.Contains(q.Editor.Text(), "d[[]1].csv") {
		t.Fatalf("not escaped: %q", q.Editor.Text())
	}
}

// writeParquet writes n rows to a bucket's object of s.
func writeParquet(t *testing.T, s *s3server.Server, bucket, key string, n int) {
	t.Helper()
	scratch, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	defer scratch.Close()
	if _, err := scratch.Exec("COPY (SELECT range AS id, 'x' || range AS name FROM range(" + strconv.Itoa(n) + ")) TO " + db.Literal(db.DuckDB, s.Path(t, bucket, key))); err != nil {
		t.Fatal(err)
	}
}

func localCredential(s *s3server.Server) cloudstorage.Credential {
	return cloudstorage.Credential{ID: "local", Name: "Local S3", Kind: cloudstorage.S3Compatible, Scope: "s3://lake/", SignIn: cloudstorage.Keys,
		KeyID: s3server.KeyID, Secret: s3server.Secret, Region: s3server.Region, Endpoint: s.Endpoint, PathStyle: true, NoTLS: true}
}

// Enter on a bucket's file opens an editor named after it on Files
// (DuckDB), which reads it with the project's credential.
func TestOpenURLOpensEditorOnFiles(t *testing.T) {
	s := s3server.Start(t)
	s.Bucket(t, "lake")
	duckhome.Isolate(t, "httpfs")
	writeParquet(t, s, "lake", "2026/orders.parquet", 42)
	a := newTestAppOn(t, storetest.MemorySecrets())
	addCredential(t, a, localCredential(s))
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	typeURL(t, a, tt, "s3://lake/2026/orders.parquet")
	if got := shownTitles(a); len(got) == 0 || got[0] != "Open | Parquet · Local S3 signs" {
		t.Fatalf("rows %q", got)
	}
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the rows", func() bool {
		q, ok := a.ActiveTab().(*query.Tab)
		return ok && resultRows(tt, q, 42)
	})
	q := a.ActiveTab().(*query.Tab)
	if q.Title() != "orders.parquet" || q.Conn.Config.Name != "Files (DuckDB)" || q.Conn.Config.Database != ":memory:" {
		t.Fatalf("editor %q on %q (%s)", q.Title(), q.Conn.Config.Name, q.Conn.Config.Database)
	}
	testutil.Snapshot(t, tt, "openurl-opened")
}

// Alt+Enter imports the URL's file into the connection chosen, reading
// it with the project's credential.
func TestImportFromURL(t *testing.T) {
	s := s3server.Start(t)
	s.Bucket(t, "lake")
	duckhome.Isolate(t, "httpfs")
	writeParquet(t, s, "lake", "orders.parquet", 7)
	a, tt, cn, _ := liteApp(t, "")
	addCredential(t, a, localCredential(s))
	typeURL(t, a, tt, "s3://lake/orders.parquet")
	tt.Key(ui.Alt, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the import dialog", func() bool {
		x := a.dialogSlots.importing.Peek()
		return x != nil && !x.loading.Peek()
	})
	x := a.dialogSlots.importing.Peek()
	if x.err.Peek() != "" || x.table.Peek() != "orders" || len(x.newCols) != 2 {
		t.Fatalf("import of %q: err %q, table %q, columns %d", x.path, x.err.Peek(), x.table.Peek(), len(x.newCols))
	}
	testutil.Snapshot(t, tt, "openurl-import")
	a.confirmImport(x)
	confirmIfAsked(a)
	testutil.WaitFor(t, tt, "the import", func() bool { return !x.running.Peek() && a.dialogSlots.importing.Peek() == nil })
	var n int
	if err := cn.DB().SQL.QueryRow(`SELECT count(*) FROM orders`).Scan(&n); err != nil || n != 7 {
		t.Fatalf("imported %d rows: %v", n, err)
	}
}

// An import of a URL whose read needs a DuckDB extension asks for it,
// then reads the file again.
func TestImportFromURLAsksForExtension(t *testing.T) {
	duckhome.Isolate(t)
	installs := fakeInstall(t)
	a, tt, _, _ := liteApp(t, "")
	typeURL(t, a, tt, "s3://lake/orders.parquet")
	tt.Key(ui.Alt, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText("Download and Import") })
	x := a.dialogSlots.importing.Peek()
	reads := x.reads
	if err := tt.Click("Download and Import"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the read again", func() bool { return installs.count() == 1 && x.reads > reads })
}

// The File menu lists Open URL… with its key, and choosing it opens Open
// URL.
func TestFileMenuOpensURL(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := a.appMenus()[0]
	at := slices.IndexFunc(file.items, func(e menuEntry) bool { return e.label == "Open URL…" })
	if at < 0 || file.items[at].id != keymap.OpenURL || accelerator(keymap.OpenURL) == "" || !slices.Contains(menuCommands, keymap.OpenURL) {
		t.Fatalf("File has no Open URL… with its key: %+v", file.items)
	}
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	if err := tt.Click("Menu"); err != nil {
		t.Fatal(err)
	}
	if r, ok := tt.Find("File"); ok {
		tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}) // opens File, for the snapshot
		tt.Advance(time.Second)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "file-menu-open-url")
	if err := chooseMenuItem(tt, "File", "Open URL…"); err != nil {
		t.Fatalf("%v; texts %q", err, tt.Texts())
	}
	tt.Frame()
	if p := a.dialogSlots.palette.Peek(); p == nil || !p.urls {
		t.Fatalf("choosing Open URL… did not open it: %+v", p)
	}
}

const signedTabTip = "Not saved to a file: the URL carries a signature"

// The tab of a signed URL's editor, which keeps no file, carries a mark
// saying why; an ordinary URL's tab carries none.
func TestSignedURLTabMark(t *testing.T) {
	duckhome.Isolate(t)
	fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	open := func(url string) {
		t.Helper()
		typeURL(t, a, tt, url)
		tt.Key(0, ui.KeyEnter)
		testutil.WaitFor(t, tt, "the editor's run to ask for httpfs", func() bool {
			q, ok := a.ActiveTab().(*query.Tab)
			return ok && !q.Running && a.dialogSlots.extensions.Peek() != nil
		})
		a.confirm.Clear()
		a.dialogSlots.extensions.Clear()
		tt.Frame()
	}
	open("https://data.example.org/plain.csv")
	if _, ok := tt.Find("No file"); ok {
		t.Fatal("an ordinary URL's tab has the mark")
	}
	open("https://data.example.org/trips.csv?X-Amz-Signature=secret")
	r, ok := tt.Find("No file")
	if !ok {
		t.Fatalf("no mark on the signed URL's tab: %q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Advance(2 * time.Second)
	tt.Frame()
	if !tt.HasText(signedTabTip) {
		t.Fatalf("no tooltip: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "signed-url-tab-mark")
}

func TestConnectionFromURL(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.openConnForm(nil)
	tt.Frame()
	f := a.dialogSlots.connForm.Peek()
	f.query = "mysql://app:pw@db.internal:3307/shop?tls=true"
	f.fillFromURL()
	if f.engine != "MySQL" || f.cfg.Host != "db.internal" || f.port != "3307" || f.cfg.Password != "pw" || f.query != "" || f.tls != tlsLabels[db.TLSVerifyFull] {
		t.Fatalf("form %+v", f)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-from-url")
}
