package app

import (
	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/state"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
	"dgopher/internal/ui/query"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestProjectsLoadAndPersist(t *testing.T) {
	t.Parallel()
	cfgDir := t.TempDir()
	st, _ := store.Open(cfgDir, storetest.MemorySecrets())
	a := startApp(t, st)
	one, two := newProjectDir(t, "one"), newProjectDir(t, "two")
	p1, err := a.addProject(one)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := a.addProject(two)
	if err != nil {
		t.Fatal(err)
	}
	a.addConn(p1, db.Config{Name: "a", Engine: db.SQLite, Database: ":memory:"})
	a.addConn(p2, db.Config{Name: "b", Engine: db.SQLite, Database: ":memory:"})
	// Listing a folder again selects it rather than adding it twice.
	if again, _ := a.addProject(one); again != p1 || len(a.projects) != 2 {
		t.Fatalf("listed twice: %d projects", len(a.projects))
	}

	b := startApp(t, st)
	if len(b.projects) != 2 || b.projects[0].Dir != one || b.projects[1].Dir != two {
		t.Fatalf("projects after a restart: %+v", b.settings.Projects)
	}
	if len(b.projectConns(b.projects[0])) != 1 || len(b.projectConns(b.projects[1])) != 1 {
		t.Fatalf("connections after a restart: %d", len(b.conns))
	}
	// Removing one asks, then forgets it, without touching its folder.
	b.removeProject(b.projects[0])
	if b.closing.Peek() == nil {
		t.Fatal("removed without asking")
	}
	b.closing.Peek().onClose()
	if len(b.projects) != 1 || len(b.conns) != 1 || len(b.settings.Projects) != 1 {
		t.Fatalf("after removing: %d projects, %d conns", len(b.projects), len(b.conns))
	}
	if _, err := os.Stat(filepath.Join(one, project.File)); err != nil {
		t.Fatalf("removing touched the folder: %v", err)
	}
}

// The project's own state is ignored by git, and only settings are global.
func TestProjectLocalStateIsIgnored(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	a := newTestApp(t)
	p := a.projects[0]
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	a.saveProject(p)
	a.Record(&cn.Config, audit.Event{Kind: audit.KindConnect})
	p.Local.AppendHistory(state.HistoryEntry{SQL: "SELECT 1", Connection: "lite"})
	a.saveWorkspace(true)
	cmd := exec.Command(git, "init", "-q")
	cmd.Dir = p.Dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	cmd = exec.Command(git, "status", "--porcelain", "--untracked-files=all")
	cmd.Dir = p.Dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "?? "+project.File {
		t.Fatalf("git sees:\n%s", got)
	}
	// All of it in one file: the state file, with SQLite's own beside it.
	local, _ := os.ReadDir(filepath.Join(p.Dir, project.LocalDir))
	for _, e := range local {
		switch e.Name() {
		case ".gitignore", state.FileName, state.FileName + "-wal", state.FileName + "-shm":
		default:
			t.Errorf("%s holds %s", project.LocalDir, e.Name())
		}
	}
	var ws json.RawMessage
	if h, _ := p.Local.History(0); len(h) != 1 || p.Local.LoadJSON(workspaceFile, &ws) != nil {
		t.Errorf("history %v, workspace %s", h, ws)
	}
	if events, _ := p.Audit.Read(0, false); len(events) != 1 {
		t.Errorf("audit %v", events)
	}
	entries, _ := os.ReadDir(a.st.Dir())
	for _, e := range entries {
		if e.Name() != "settings.json" {
			t.Errorf("the app config holds %s", e.Name())
		}
	}
}

func TestRelativeFilePaths(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	inside := filepath.Join(p.Dir, "data", "app.db")
	outside := filepath.Join(t.TempDir(), "elsewhere.db")
	a.addConn(p, db.Config{Name: "in", Engine: db.SQLite, Database: inside})
	a.addConn(p, db.Config{Name: "out", Engine: db.SQLite, Database: outside})
	raw, _ := os.ReadFile(filepath.Join(p.Dir, project.File))
	outsideJSON, _ := json.Marshal(outside) // as written there: Windows's backslashes escaped
	if !strings.Contains(string(raw), `"database": "data/app.db"`) || !strings.Contains(string(raw), string(outsideJSON)) {
		t.Fatalf("paths in %s:\n%s", project.File, raw)
	}
	b := newBareApp(t)
	q, err := b.addProject(p.Dir)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, cn := range b.projectConns(q) {
		got[cn.Config.Name] = cn.Config.Database
	}
	if got["in"] != inside || got["out"] != outside {
		t.Fatalf("resolved %v", got)
	}
}

// A folder that cannot be read stays listed, with why, and holds nothing.
func TestMissingProjectStaysListed(t *testing.T) {
	cfgDir := t.TempDir()
	st, _ := store.Open(cfgDir, storetest.MemorySecrets())
	a := startApp(t, st)
	dir := newProjectDir(t, "gone")
	if _, err := a.addProject(dir); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(dir)
	b := startApp(t, st)
	if len(b.projects) != 1 || b.projects[0].Err == "" {
		t.Fatalf("projects %+v", b.projects)
	}
	tt := testutil.NewTester(t, b.viewMain, 1000, 700)
	b.nav.expand(navNode{kind: nodeProject, projectDir: dir})
	tt.Frame()
	if !tt.HasText("gone") {
		t.Fatalf("the missing project is not shown: %q", tt.Texts())
	}
	homeIn(t)
	b.openConnForm(nil)
	if f := b.dialogSlots.connForm.Peek(); f == nil || f.project != nil || f.saveIn == "" {
		t.Fatal("a connection form would keep its connection in a project that cannot be read")
	}
}

// A dgopher.json changed on disk, as by a git pull, is not overwritten.
func TestProjectFileChangedOnDiskIsKept(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	a.addConn(p, db.Config{Name: "mine", Engine: db.SQLite, Database: ":memory:"})
	path := filepath.Join(p.Dir, project.File)
	pulled := []byte("{\n  \"connections\": []\n}\n")
	os.WriteFile(path, pulled, 0o644)
	a.addConn(p, db.Config{Name: "another", Engine: db.SQLite, Database: ":memory:"})
	if disk, _ := os.ReadFile(path); string(disk) != string(pulled) {
		t.Fatalf("the pulled file was overwritten:\n%s", disk)
	}
	if a.frontAlert() == nil || !strings.Contains(a.frontAlert().report.Detail, "changed on disk") {
		t.Fatalf("no error said why: %+v", a.frontAlert())
	}
}

func TestSidebarListsProjects(t *testing.T) {
	t.Parallel()
	a := newBareApp(t)
	p1, _ := a.addProject(newProjectDir(t, "billing"))
	p2, _ := a.addProject(newProjectDir(t, "analytics"))
	a.addConn(p1, db.Config{Name: "Billing DB", Engine: db.SQLite, Database: ":memory:", Env: db.Production})
	a.addConn(p2, db.Config{Name: "Warehouse", Engine: db.DuckDB, Database: ":memory:"})
	os.WriteFile(filepath.Join(p1.Queries, "monthly.sql"), []byte("-- connection: billing-db\nSELECT 1;\n"), 0o644)
	a.ScanQueries(p1, true)
	tt := testutil.NewTester(t, a.viewMain, 1200, 760)
	a.nav.expand(navNode{kind: nodeProject, projectDir: p2.Dir})
	a.nav.expand(navNode{kind: nodeQueries, projectDir: p1.Dir})
	testutil.WaitFor(t, tt, "the query file", func() bool { return tt.HasText("monthly.sql") })
	for _, s := range []string{"billing", "analytics", "Billing DB", "Warehouse", "Queries"} {
		if !tt.HasText(s) {
			t.Errorf("the sidebar lacks %q: %q", s, tt.Texts())
		}
	}
	testutil.Snapshot(t, tt, "sidebar-projects")
	// A query file opens on the connection its header names.
	cn := a.projectConns(p1)[0]
	cn.Status = connection.StatusConnected
	a.activate(navNode{kind: nodeQueryFile, projectDir: p1.Dir, name: "monthly.sql"})
	if q, ok := a.ActiveTab().(*query.Tab); !ok || q.Conn != cn {
		t.Fatalf("opened %+v", a.ActiveTab())
	}
}

// A folder of queries that cannot be read does not break the project.
func TestScanErrorKeepsProjectUsable(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("a folder's mode does not stop reading it on Windows, so chmod cannot make the scan fail")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	a := newTestApp(t)
	p := a.projects[0]
	locked := filepath.Join(p.Queries, "locked")
	os.MkdirAll(locked, 0o000)
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	a.ScanQueries(p, true)
	testutil.WaitFor(t, tt, "the scan", func() bool { return p.ScanErr != "" })
	if p.Err != "" || a.addConn(p, db.Config{Name: "x", Engine: db.SQLite, Database: ":memory:"}) == nil {
		t.Fatalf("the project broke: %q", p.Err)
	}
}

// New Connection from a project's menu goes to that project, whatever
// editor is in front.
func TestNewConnectionFromProjectMenu(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	other, _ := a.addProject(newProjectDir(t, "other"))
	a.focusedWindow().tabs().Add(query.New(a, cn, "", "q.sql", ""))
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	tt.Frame()
	if err := tt.RightClick("other"); err != nil {
		t.Fatal(err)
	}
	if err := chooseMenuItem(tt, "New Connection…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f := a.dialogSlots.connForm.Peek(); f == nil || f.project != other {
		t.Fatalf("the form is for %+v", f)
	}
}

// The themes folder is the user's alone, as the rest of the config.
func TestThemesFolderPrivate(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix permissions")
	}
	a := newTestApp(t)
	dir, err := a.makeThemesFolder()
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("the themes folder is %v", fi.Mode().Perm())
	}
}

func TestProjectFolder(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	p := a.projects[0]
	dir := p.Dir
	a.openConnForm(nil)
	f := a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host, f.cfg.PasswordEnv = "Billing (prod)", "db.internal", "DGOPHER_BILLING_PW"
	f.envChosen = true
	f.source = passwordSources[trust.SourceEnv]
	f.env = 2
	f.saveConnForm(a, false)
	a.openConnForm(nil)
	f = a.dialogSlots.connForm.Peek()
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "Alpha", "h", "s3cret"
	f.envChosen = true
	f.engine = db.MySQL.Label()
	f.saveConnForm(a, false)
	raw, err := os.ReadFile(filepath.Join(dir, project.File))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "s3cret") || !strings.Contains(text, `"id": "billing-prod"`) || !strings.Contains(text, `"passwordEnv": "DGOPHER_BILLING_PW"`) {
		t.Fatalf("project file:\n%s", text)
	}
	if strings.Index(text, `"alpha"`) > strings.Index(text, `"billing-prod"`) {
		t.Fatalf("connections not sorted by ID:\n%s", text)
	}
	// Saving again changes nothing: the file diffs only when settings do.
	a.saveProject(p)
	again, _ := os.ReadFile(filepath.Join(dir, project.File))
	if string(again) != text {
		t.Fatal("a second save changed the file")
	}
	// The app's config holds no connection.
	entries, _ := os.ReadDir(a.st.Dir())
	for _, e := range entries {
		if e.Name() != "settings.json" {
			t.Errorf("the app config holds %s", e.Name())
		}
	}
	// A query file names its connection.
	os.MkdirAll(dir+"/queries/reports", 0o755)
	os.WriteFile(dir+"/queries/reports/top.sql", []byte("-- connection: billing-prod\nSELECT 1;\n"), 0o644)
	tt := testutil.NewTester(t, a.viewMain, 1000, 700)
	a.ScanQueries(p, true)
	testutil.WaitFor(t, tt, "query files", func() bool { return len(p.Files) == 1 })
	a.connByID(p.Prefix + "billing-prod").Status = connection.StatusConnected // no server: the editor needs none to open
	a.openQueryFile(p, "reports/top.sql", nil)
	tt.Frame()
	q, ok := a.ActiveTab().(*query.Tab)
	if !ok || q.Conn.Config.Name != "Billing (prod)" || q.Path == "" {
		t.Fatalf("opened %+v", a.ActiveTab())
	}
	testutil.Snapshot(t, tt, "project")
	// A usage in it opens it at its place, the tab open or not.
	path := filepath.Join(dir, "queries", "reports", "top.sql")
	a.OpenQueryFile(path, 30)
	tt.Frame()
	tt.Frame()
	if q.Editor.Caret() != 30 || a.ActiveTab() != q {
		t.Fatalf("caret %d, tab %v", q.Editor.Caret(), a.ActiveTab())
	}
	// Listed again, the project gives back its connections.
	a2 := newBareApp(t)
	if _, err := a2.addProject(dir); err != nil || len(a2.conns) != 2 {
		t.Fatalf("reopen: %v %d", err, len(a2.conns))
	}
}
