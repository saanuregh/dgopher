package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/netproxy"
	"dgopher/internal/project"
	"dgopher/internal/secretcmd"
	"dgopher/internal/state"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// newProjectDir makes an empty folder for a project.
func newProjectDir(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestProjectsLoadAndPersist(t *testing.T) {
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
	if b.closing == nil {
		t.Fatal("removed without asking")
	}
	b.closing.onClose()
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
	tt := ui.NewTester(b.view, 1000, 700)
	b.nav.expand(navNode{kind: nodeProject, projectDir: dir})
	tt.Frame()
	if !tt.HasText("gone") {
		t.Fatalf("the missing project is not shown: %q", tt.Texts())
	}
	homeIn(t)
	b.openConnForm(nil)
	if f := b.dialogSlots.connForm; f == nil || f.project != nil || f.saveIn == "" {
		t.Fatal("a connection form would keep its connection in a project that cannot be read")
	}
}

// A dgopher.json changed on disk, as by a git pull, is not overwritten.
func TestProjectFileChangedOnDiskIsKept(t *testing.T) {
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

func TestAuditGoesToTheConnectionsProject(t *testing.T) {
	a := newBareApp(t)
	p1, _ := a.addProject(newProjectDir(t, "one"))
	p2, _ := a.addProject(newProjectDir(t, "two"))
	c1 := a.addConn(p1, db.Config{Name: "a", Engine: db.SQLite, Database: ":memory:"})
	c2 := a.addConn(p2, db.Config{Name: "b", Engine: db.SQLite, Database: ":memory:"})
	a.Record(&c1.Config, audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'one'"})
	a.Record(&c2.Config, audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'two'"})
	for _, tc := range []struct {
		p    *project.Project
		want string
	}{{p1, "one"}, {p2, "two"}} {
		events, err := tc.p.Audit.Read(0, false)
		if err != nil || len(events) != 1 || !strings.Contains(events[0].Statement, tc.want) {
			t.Fatalf("%s: %+v %v", tc.p.Name, events, err)
		}
	}
	// Removed, a project's log takes no more entries, and its state file
	// is closed.
	a.dropProject(p1)
	if p1.Local.SQL().Ping() == nil {
		t.Fatal("the state file of a removed project is still open")
	}
	a.Record(&c1.Config, audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'late'"})
	if events, _ := p2.Audit.Read(0, false); len(events) != 1 {
		t.Fatalf("an entry went to another project: %+v", events)
	}
}

func TestHistoryPerProject(t *testing.T) {
	a := newBareApp(t)
	p1, _ := a.addProject(newProjectDir(t, "one"))
	p2, _ := a.addProject(newProjectDir(t, "two"))
	c1 := a.addConn(p1, db.Config{Name: "a", Engine: db.SQLite, Database: ":memory:"})
	tt := ui.NewTester(a.view, 1000, 700)
	q := newAppEditor(t, a, tt, c1, "SELECT 1;")
	testutil.SetCaret(tt, q.Editor, len(q.Editor.Text())-2)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return resultRows(tt, q, 1) })

	testutil.WaitFor(t, tt, "history", func() bool { h, _ := p1.Local.History(10); return len(h) == 1 })
	if h, _ := p2.Local.History(10); len(h) != 0 {
		t.Fatalf("another project's history: %+v", h)
	}
	a.openHistory()
	if a.dialogSlots.history == nil || a.dialogSlots.history.project != p1 {
		t.Fatal("the history did not open for the editor's project")
	}
}

func TestClearHistoryButton(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	if err := p.Local.AppendHistory(state.HistoryEntry{SQL: "SELECT 42", Connection: "x"}); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(a.view, 1200, 800)
	a.openHistoryOf(p)
	testutil.WaitFor(t, tt, "entries", func() bool { return len(a.dialogSlots.history.entries) == 1 })
	if err := tt.Click("Clear History…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Clear"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if h, _ := p.Local.History(10); len(h) != 0 {
		t.Fatalf("history left: %+v", h)
	}
}

func TestSidebarListsProjects(t *testing.T) {
	a := newBareApp(t)
	p1, _ := a.addProject(newProjectDir(t, "billing"))
	p2, _ := a.addProject(newProjectDir(t, "analytics"))
	a.addConn(p1, db.Config{Name: "Billing DB", Engine: db.SQLite, Database: ":memory:", Env: db.Production})
	a.addConn(p2, db.Config{Name: "Warehouse", Engine: db.DuckDB, Database: ":memory:"})
	os.WriteFile(filepath.Join(p1.Queries, "monthly.sql"), []byte("-- connection: billing-db\nSELECT 1;\n"), 0o644)
	a.ScanQueries(p1, true)
	tt := ui.NewTester(a.view, 1200, 760)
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

func TestStorageNotes(t *testing.T) {
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "Billing", "db", "pw"
	f.envChosen = true
	cfg := f.config()
	note := a.storageNote(f, &cfg)
	id := a.projects[0].Prefix + "billing"
	for _, want := range []string{keychainName(), `"DGopher"`, `"conn/` + id + `/`, "/password\"", project.File} {
		if !strings.Contains(note, want) {
			t.Errorf("keychain note lacks %q: %s", want, note)
		}
	}
	for src, want := range map[trust.PasswordSource]string{trust.SourceEnv: "Not stored. Read from $DGOPHER_X", trust.SourceCommand: "Not stored. The command runs", trust.SourceAsk: "Not stored. Asked for"} {
		f.source = passwordSources[src]
		f.cfg.PasswordEnv = "DGOPHER_X"
		cfg := f.config()
		if note := a.storageNote(f, &cfg); !strings.HasPrefix(note, want) {
			t.Errorf("%s: %s", passwordSources[src], note)
		}
	}
	// What the note promises is where the password goes.
	f.source = passwordSources[trust.SourceKeychain]
	f.cfg.PasswordEnv = ""
	a.saveConnForm(f, false)
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&a.conns[0].Config, "password")); pw != "pw" || !strings.Contains(note, trust.KeychainKey(&a.conns[0].Config, "password")) {
		t.Fatalf("saved under another account than the note said: %q", pw)
	}
	tt := ui.NewTester(a.view, 1200, 800)
	a.openConnForm(a.conns[0])
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-form-storage")
}

// A source switched away from keeps nothing: a typed password does not
// reach the keychain once a command gives it.
func TestOnlyTheChosenSourceIsKept(t *testing.T) {
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "x", "db", "typed"
	f.envChosen = true
	f.source = passwordSources[trust.SourceCommand]
	f.cfg.PasswordCommand = "printf pw"
	a.saveConnForm(f, false)
	cn := a.conns[0]
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&cn.Config, "password")); pw != "" {
		t.Fatalf("the typed password was kept: %q", pw)
	}
	if cn.Config.PasswordCommand != "printf pw" || cn.Config.AskPassword || cn.Config.PasswordEnv != "" {
		t.Fatalf("saved %+v", cn.Config)
	}
}

func TestPasswordCommandConnects(t *testing.T) {
	testutil.Integration(t)
	if runtime.GOOS == "windows" {
		t.Skip("needs printf")
	}
	a := newTestApp(t)
	cfg := testutil.PGConfig()
	cfg.Password, cfg.PasswordCommand = "", "printf dgopher"
	cn := addConn(a, cfg)
	tt := ui.NewTester(a.view, 1000, 700)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status != connection.StatusConnecting && cn.Status != connection.StatusIdle })
	if cn.Status != connection.StatusConnected {
		t.Fatalf("status %v: %s", cn.Status, cn.Err)
	}
	// A failing command says why, without what it printed.
	bad := testutil.PGConfig()
	bad.ID, bad.Name, bad.Password = "bad", "bad", ""
	bad.PasswordCommand = `sh -c 'printf leaked; echo denied >&2; exit 2'`
	bc := addConn(a, bad)
	a.Connect(bc, nil)
	testutil.WaitFor(t, tt, "failure", func() bool { return bc.Status == connection.StatusFailed })
	if !strings.Contains(bc.Err, "denied") || strings.Contains(bc.Err, "leaked") {
		t.Fatalf("error %q", bc.Err)
	}
	a.alerts = nil
	// What the commands printed is in no audit entry: the password, nor
	// the output of the one that failed.
	var log bytes.Buffer
	a.projects[0].Audit.Export(&log)
	raw := log.Bytes()
	if strings.Contains(string(raw), "dgopher") || strings.Contains(string(raw), "leaked") {
		t.Fatalf("command output reached the audit log:\n%s", raw)
	}
	if !strings.Contains(string(raw), "password from command") {
		t.Fatalf("the audit does not say where the password came from:\n%s", raw)
	}
}

// A command that arrives in the file asks before it runs, and again when
// it changes.
func TestChangedCommandAsksAgain(t *testing.T) {
	a := newTestApp(t)
	marker := filepath.Join(t.TempDir(), "ran")
	cn := addConn(a, db.Config{ID: "r", Name: "r", Engine: db.Redis, Host: "127.0.0.1", Port: 1, PasswordCommand: "touch " + marker})
	a.settings.TrustedShared = nil // as if it arrived in a pull
	a.Connect(cn, nil)
	if r := asked(a, stepAgree); r == nil || !strings.Contains(strings.Join(r.reasons, " "), "touch "+marker) {
		t.Fatalf("the prompt does not show the command: %+v", r)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the command ran before it was approved")
	}
	a.answerFlow(asked(a, stepAgree))
	a.disconnect(cn)
	cn.Config.PasswordCommand = "touch " + marker + "-changed"
	a.Connect(cn, nil)
	if asked(a, stepAgree) == nil {
		t.Fatal("a changed command ran without asking")
	}
}

// A connection the user made is theirs: it connects without a prompt.
func TestOwnConnectionIsTrusted(t *testing.T) {
	a := newTestApp(t)
	file := writeSQL(t, "own.sqlite", "")
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.engine = db.SQLite.Label()
	f.cfg.Name, f.cfg.Database = "own", file
	a.saveConnForm(f, false)
	tt := ui.NewTester(a.view, 1000, 700)
	cn := a.conns[0]
	a.Connect(cn, nil)
	if a.frontFlow() != nil {
		t.Fatal("asked about a connection the user made")
	}
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
}

func TestAutosave(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := ui.NewTester(a.view, 1000, 700)
	a.NewQueryTab(cn, "", "SELECT 1;")
	testutil.WaitFor(t, tt, "the editor", func() bool { _, ok := a.ActiveTab().(*query.Tab); return ok })
	q := a.ActiveTab().(*query.Tab)
	q.Editor.Replace(len(q.Editor.Text()), len(q.Editor.Text()), "\nSELECT 2;")
	tt.Frame()
	if disk, _ := os.ReadFile(q.Path); strings.Contains(string(disk), "SELECT 2") {
		t.Fatal("saved while typing")
	}
	testutil.WaitFor(t, tt, "autosave", func() bool {
		disk, _ := os.ReadFile(q.Path)
		return strings.Contains(string(disk), "SELECT 2")
	})
}

func TestAutosaveNeverOverwritesChangedFile(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := ui.NewTester(a.view, 1000, 700)
	a.NewQueryTab(cn, "", "SELECT 1;")
	testutil.WaitFor(t, tt, "the editor", func() bool { _, ok := a.ActiveTab().(*query.Tab); return ok })
	q := a.ActiveTab().(*query.Tab)
	pulled := "-- connection: lite\n\nSELECT 'pulled';"
	os.WriteFile(q.Path, []byte(pulled), 0o644)
	q.Editor.Replace(len(q.Editor.Text()), len(q.Editor.Text()), " -- mine")
	testutil.WaitFor(t, tt, "the conflict", func() bool { return q.DiskConflict != "" })
	if disk, _ := os.ReadFile(q.Path); string(disk) != pulled {
		t.Fatalf("the pulled file was overwritten: %q", disk)
	}
	testutil.Snapshot(t, tt, "editor-conflict")
	if q.CloseReason() == "" {
		t.Fatal("closing would drop the editor's text without asking")
	}
	if err := tt.Click("Reload"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if q.Editor.Text() != pulled || q.DiskConflict != "" {
		t.Fatalf("after using the file: %q %q", q.Editor.Text(), q.DiskConflict)
	}
}

func TestUntouchedEditorFileIsDeleted(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := ui.NewTester(a.view, 1000, 700)
	look := newAppEditor(t, a, tt, cn, "SELECT * FROM t;")
	kept := newAppEditor(t, a, tt, cn, "")
	kept.Editor.Replace(len(kept.Editor.Text()), len(kept.Editor.Text()), "SELECT 'kept';")
	a.closeTab(a.current.tabs().Index(widgets.Tab(look)))
	a.closeTab(a.current.tabs().Index(widgets.Tab(kept)))
	if _, err := os.Stat(look.Path); err == nil {
		t.Fatal("an untouched editor left its file")
	}
	if disk, err := os.ReadFile(kept.Path); err != nil || !strings.Contains(string(disk), "kept") {
		t.Fatalf("an edited editor lost its file: %v", err)
	}
}

func TestRenameQueryFile(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := ui.NewTester(a.view, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "SELECT 1;")
	old := q.Path
	a.askRename(p, old)
	if err := a.dialogSlots.renaming.rename("monthly report"); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(p.Queries, "monthly report.sql")
	if q.Path != want || q.Name != "monthly report.sql" {
		t.Fatalf("editor at %s named %s", q.Path, q.Name)
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("the old file is still there")
	}
	// Renamed, it is kept on close, as a file the user named.
	a.closeTab(0)
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("the renamed file went on close: %v", err)
	}
	// A name in use is refused.
	os.WriteFile(filepath.Join(p.Queries, "taken.sql"), nil, 0o644)
	a.askRename(p, want)
	if err := a.dialogSlots.renaming.rename("taken"); err == nil {
		t.Fatal("renamed over another file")
	}
}

// A file someone else wrote into is not deleted when its untouched
// editor closes.
func TestUntouchedEditorKeepsOthersContent(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := ui.NewTester(a.view, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "")
	os.WriteFile(q.Path, []byte("SELECT 'someone else';"), 0o644)
	a.closeTab(0)
	if _, err := os.Stat(q.Path); err != nil {
		t.Fatal("another writer's content was deleted")
	}
}

// Declining the prompt sticks, even with an editor that connects as it
// shows, as one set to auto-connect does.
func TestDeclinedTrustPromptSticks(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "r", Name: "r", Engine: db.SQLite, Database: filepath.Join(t.TempDir(), "x.sqlite"), AutoConnect: true})
	a.settings.TrustedShared = nil
	a.current.tabs().Add(query.New(a, cn, "", "q.sql", "SELECT 1;"))
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	first := asked(a, stepAgree)
	tt.Frame()
	if first == nil || asked(a, stepAgree) != first {
		t.Fatal("the prompt was not shown, or was replaced as frames went by")
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	if a.frontFlow() != nil || cn.Status != connection.StatusFailed {
		t.Fatalf("after Cancel: prompt %v, status %v", a.frontFlow() != nil, cn.Status)
	}
}

// Test Connection on a connection from the file asks first, as a connect.
func TestTestButtonAsksForAPulledCommand(t *testing.T) {
	a := newTestApp(t)
	marker := filepath.Join(t.TempDir(), "ran")
	cn := addConn(a, db.Config{ID: "r", Name: "r", Engine: db.Redis, Host: "127.0.0.1", Port: 1, PasswordCommand: "touch " + marker})
	a.settings.TrustedShared = nil
	a.openConnForm(cn)
	a.testConnection(a.dialogSlots.connForm)
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("Test ran a pulled command without asking")
	}
	if q := a.dialogSlots.connForm.question; q == nil || q.step != stepAgree {
		t.Fatal("Test did not ask")
	}
	// Renamed only, it stays as untrusted as it came.
	a.dialogSlots.connForm.cfg.Name = "renamed"
	a.saveConnForm(a.dialogSlots.connForm, false)
	if a.trusted(cn) {
		t.Fatal("a rename trusted a pulled command")
	}
	// So does one moved to another folder.
	cn.Project.Folders = []string{"Prod"}
	a.openConnForm(cn)
	a.dialogSlots.connForm.cfg.Folder = "Prod"
	a.saveConnForm(a.dialogSlots.connForm, false)
	if cn.Config.Folder != "Prod" || a.trusted(cn) {
		t.Fatalf("moved to %q: trusted %v", cn.Config.Folder, a.trusted(cn))
	}
}

// A pull that weakens TLS, or swaps the CA or the key, asks again.
func TestFingerprintCoversTransportSecurity(t *testing.T) {
	base := db.Config{ID: "x", Engine: db.Postgres, Host: "h", TLS: db.TLSVerifyFull, CAFile: "/etc/ca.pem", SSH: db.SSHConfig{Enabled: true, KeyPath: "~/.ssh/id"}}
	for name, edit := range map[string]func(*db.Config){
		"tls": func(c *db.Config) { c.TLS = db.TLSDisable },
		"ca":  func(c *db.Config) { c.CAFile = "certs/evil.pem" },
		"key": func(c *db.Config) { c.SSH.KeyPath = "" },
	} {
		c := base
		edit(&c)
		if trust.Fingerprint(&c, "/p") == trust.Fingerprint(&base, "/p") {
			t.Errorf("a change of %s keeps the trust", name)
		}
	}
}

// Editing a connection whose password is not in the keychain keeps its
// SSH secrets there; a duplicate gets the original's secrets.
func TestEditAndDuplicateKeepSecrets(t *testing.T) {
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host, f.cfg.PasswordEnv = "env", "db", "DGOPHER_X"
	f.envChosen = true
	f.source = passwordSources[trust.SourceEnv]
	f.cfg.SSH = db.SSHConfig{Enabled: true, Host: "bastion", User: "u", Password: "sshpw"}
	f.initSSHChips()
	a.saveConnForm(f, false)
	cn := a.conns[0]
	a.openConnForm(cn)
	a.saveConnForm(a.dialogSlots.connForm, false)
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&cn.Config, "ssh-password")); pw != "sshpw" {
		t.Fatalf("SSH password after an edit that changed nothing: %q", pw)
	}
	a.openConnForm(nil)
	f = a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "kc", "db2", "s3cret"
	f.envChosen = true
	a.saveConnForm(f, false)
	a.duplicateConn(a.conns[1])
	dup := a.conns[2]
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&dup.Config, "password")); pw != "s3cret" {
		t.Fatalf("duplicate's password %q", pw)
	}
}

// Text that could not be saved, as when the file changed on disk, is
// still there after a restart.
func TestConflictedTextSurvivesRestart(t *testing.T) {
	cfgDir := t.TempDir()
	st, _ := store.Open(cfgDir, storetest.MemorySecrets())
	a := startApp(t, st)
	if _, err := a.addProject(newProjectDir(t, "p")); err != nil {
		t.Fatal(err)
	}
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	a.saveProject(a.projects[0])
	tt := ui.NewTester(a.view, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "SELECT 1;")
	os.WriteFile(q.Path, []byte("SELECT 'pulled';"), 0o644)
	q.Editor.SetText("SELECT 'mine';")
	testutil.WaitFor(t, tt, "the conflict", func() bool { return q.DiskConflict != "" })
	a.saveWorkspace(true) // as on quit
	b := startApp(t, st)
	r := b.current.tabs().At(0).(*query.Tab)
	if r.Editor.Text() != "SELECT 'mine';" || r.Saved != "SELECT 'pulled';" || r.DiskConflict == "" {
		t.Fatalf("restored %q over %q, conflict %q", r.Editor.Text(), r.Saved, r.DiskConflict)
	}
}

// A folder of queries that cannot be read does not break the project.
func TestScanErrorKeepsProjectUsable(t *testing.T) {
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
	tt := ui.NewTester(a.view, 1000, 700)
	a.ScanQueries(p, true)
	testutil.WaitFor(t, tt, "the scan", func() bool { return p.ScanErr != "" })
	if p.Err != "" || a.addConn(p, db.Config{Name: "x", Engine: db.SQLite, Database: ":memory:"}) == nil {
		t.Fatalf("the project broke: %q", p.Err)
	}
}

// New Connection from a project's menu goes to that project, whatever
// editor is in front.
func TestNewConnectionFromProjectMenu(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	other, _ := a.addProject(newProjectDir(t, "other"))
	a.current.tabs().Add(query.New(a, cn, "", "q.sql", ""))
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if err := tt.RightClick("other"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("New Connection…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dialogSlots.connForm == nil || a.dialogSlots.connForm.project != other {
		t.Fatalf("the form is for %+v", a.dialogSlots.connForm)
	}
}

// A refused save leaves nothing half done: no keychain entry, no trust.
func TestRefusedSaveChangesNothing(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	os.WriteFile(filepath.Join(p.Dir, project.File), []byte("{\"connections\": []}\n"), 0o644)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host, f.cfg.Password = "x", "db", "s3cret"
	f.envChosen = true
	trusted := len(a.settings.TrustedShared)
	a.saveConnForm(f, false)
	if len(a.conns) != 0 || f.err == "" || len(a.settings.TrustedShared) != trusted {
		t.Fatalf("conns %d, err %q", len(a.conns), f.err)
	}
	cfg := f.config()
	cfg.ID = a.uniqueConnID(p, cfg.Name)
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&cfg, "password")); pw != "" {
		t.Fatal("the keychain kept a password for a connection that was not saved")
	}
}

// Test asks for a password that is asked every time, and keeps nothing.
func TestTestConnectionAsksForThePassword(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1200, 800)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	pg := testutil.PGConfig()
	f.cfg.Name, f.cfg.Host, f.cfg.User, f.cfg.Database = "ask", pg.Host, pg.User, pg.Database
	f.port = "15432"
	f.source = passwordSources[trust.SourceAsk]
	a.testConnection(f)
	tt.Frame()
	if f.question == nil || f.question.step != stepPassword || f.testing || !tt.HasText("Password for "+pg.User) {
		t.Fatalf("no prompt before the test: prompt %v, testing %v", f.question != nil, f.testing)
	}
	if os.Getenv("DGOPHER_IT") == "" {
		return
	}
	tt.Type(pg.Password)
	tt.Key(0, ui.KeyEnter)
	testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing && f.testResult != "" })
	if !f.testOK {
		t.Fatalf("test failed: %s", f.testResult)
	}
	if f.cfg.Password != "" {
		t.Fatal("the asked password was kept in the form")
	}
}

// The Options section's boxes and units stand in two columns: every box
// ends where the others do, clear of its unit, which starts where the
// others do.
func TestConnFormOptionColumnsLineUp(t *testing.T) {
	a := newTestApp(t)
	a.openConnForm(nil)
	tt := ui.NewTester(a.view, 1000, 1400)
	tt.Frame()
	clickOptions(t, tt)
	testutil.Snapshot(t, tt, "connection-form-numbers")
	var boxes []ui.Rect
	for _, name := range []string{"Roll back when idle for, minutes", "Disconnect when idle for, minutes", "Keep-alive, seconds", "Statement timeout, seconds"} {
		box, ok := tt.Access(name)
		if !ok {
			t.Fatalf("no box %q: %q", name, tt.Texts())
		}
		boxes = append(boxes, box.Bounds)
	}
	for _, b := range boxes[1:] {
		if abs(b.X+b.W-(boxes[0].X+boxes[0].W)) > 0.5 || abs(b.W-boxes[0].W) > 0.5 {
			t.Fatalf("the boxes do not line up: %v", boxes)
		}
	}
	unit, _ := tt.Find("min")
	sec, _ := tt.Find("sec")
	if unit.X != sec.X || unit.X < boxes[0].X+boxes[0].W {
		t.Fatalf("units at %v and %v, boxes end at %.0f", unit, sec, boxes[0].X+boxes[0].W)
	}
}

// stepperClearOf fails the test when the first number input's + button
// reaches into the text after it.
func stepperClearOf(t *testing.T, tt *ui.Tester, after string) {
	t.Helper()
	plus, ok := tt.Find("Increase")
	next, ok2 := tt.Find(after)
	if !ok || !ok2 {
		t.Fatalf("no stepper or %q: %q", after, tt.Texts())
	}
	if plus.X+plus.W > next.X {
		t.Fatalf("the + button (x %.0f..%.0f) covers %q (from x %.0f)", plus.X, plus.X+plus.W, after, next.X)
	}
}

// Off, as by default, a connection waits to be asked: an editor restored
// at start stays unconnected, says so, and Run connects it first.
func TestRestoredEditorWaitsToConnect(t *testing.T) {
	st, _ := store.Open(t.TempDir(), storetest.MemorySecrets())
	a := startApp(t, st)
	if _, err := a.addProject(newProjectDir(t, "p")); err != nil {
		t.Fatal(err)
	}
	file := writeSQL(t, "x.sqlite", "")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	a.saveProject(a.projects[0])
	tt := ui.NewTester(a.view, 1000, 700)
	a.NewQueryTab(cn, "", "SELECT 1 AS one;")
	testutil.WaitFor(t, tt, "the editor", func() bool { _, ok := a.ActiveTab().(*query.Tab); return ok })
	a.saveWorkspace(true)

	b := startApp(t, st)
	tt = ui.NewTester(b.view, 1000, 700)
	for range 5 {
		tt.Frame()
	}
	q := b.current.tabs().At(0).(*query.Tab)
	if q.Conn.Status != connection.StatusIdle || !hasExact(tt, "Connect") {
		t.Fatalf("restored editor: status %v, %q", q.Conn.Status, tt.Texts())
	}
	testutil.SetCaret(tt, q.Editor, 3)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return resultRows(tt, q, 1) })
}

// Duplicate opens a copy of an editor in a new file of its project, with
// its text as it is now, unsaved edits too, on its connection; the copy
// keeps its file when closed untouched.
func TestDuplicateEditor(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	a.saveProject(a.projects[0])
	tt := ui.NewTester(a.view, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "SELECT 1;")
	saved := q.Editor.Text()
	q.Editor.Replace(len(q.Editor.Text()), len(q.Editor.Text()), " -- edited")
	a.duplicateQuery(q)
	tt.Frame()
	d, ok := a.ActiveTab().(*query.Tab)
	if !ok || d == q || d.Conn != cn || d.Editor.Text() != q.Editor.Text() || d.Path == q.Path || filepath.Dir(d.Path) != filepath.Dir(q.Path) {
		t.Fatalf("the copy: %+v", d)
	}
	if disk, _ := os.ReadFile(d.Path); string(disk) != q.Editor.Text() {
		t.Fatalf("the copy's file holds %q, want %q", disk, q.Editor.Text())
	}
	if disk, _ := os.ReadFile(q.Path); string(disk) != saved {
		t.Fatalf("the original's file now holds %q", disk)
	}
	// Closed untouched, a copy keeps its file: it may hold the only text.
	a.closeTabOf(d)
	tt.Frame()
	if _, err := os.Stat(d.Path); err != nil {
		t.Fatalf("the copy closed untouched lost its file: %v", err)
	}
	a.duplicateQuery(q)
	tt.Frame()
	d = a.ActiveTab().(*query.Tab)
	// From the tab's menu, the sidebar hidden: it names the file too.
	a.layout.SidebarHidden = true
	tt.Frame()
	if err := tt.RightClick(d.Title()); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Duplicate"); err != nil {
		t.Fatalf("%v: menu %q", err, tt.Menu())
	}
	testutil.WaitFor(t, tt, "the third copy", func() bool { return a.current.tabs().Len() == 3 })
	// From the palette.
	for _, it := range a.paletteItems(false) {
		if it.title == "Duplicate Editor" {
			it.run()
		}
	}
	testutil.WaitFor(t, tt, "the fourth copy", func() bool { return a.current.tabs().Len() == 4 })
}

// The sidebar's menu of a query file duplicates it too: a file no editor
// has open is copied as it is on disk, on the connection its line names,
// without opening the original.
func TestDuplicateQueryFileFromSidebar(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	a.saveProject(p)
	os.MkdirAll(p.Queries, 0o755)
	text := "-- connection: lite\n\nSELECT 7;"
	os.WriteFile(filepath.Join(p.Queries, "report.sql"), []byte(text), 0o644)
	a.ScanQueries(p, true)
	a.nav.expand(navNode{kind: nodeQueries, projectDir: p.Dir})
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if err := tt.RightClick("report.sql"); err != nil {
		t.Fatalf("%v: %q", err, tt.Texts())
	}
	if err := tt.ChooseMenuItem("Duplicate"); err != nil {
		t.Fatalf("%v: menu %q", err, tt.Menu())
	}
	testutil.WaitFor(t, tt, "the copy", func() bool { return a.current.tabs().Len() == 1 })
	d := a.ActiveTab().(*query.Tab)
	if d.Conn != cn || d.Editor.Text() != text || filepath.Base(d.Path) == "report.sql" {
		t.Fatalf("the copy: %s on %s, %q", d.Path, d.Conn.Config.ID, d.Editor.Text())
	}
}

// Opening a query file shows it at once on the connection its header
// names, without connecting, as a restored editor does: one that asks for
// its password asks when the editor runs, not to open the file.
func TestOpenQueryFileWaitsToConnect(t *testing.T) {
	st, _ := store.Open(t.TempDir(), storetest.MemorySecrets())
	a := startApp(t, st)
	if _, err := a.addProject(newProjectDir(t, "p")); err != nil {
		t.Fatal(err)
	}
	p := a.projects[0]
	addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	addConn(a, db.Config{ID: "uat", Name: "UAT 2", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", AskPassword: true})
	a.saveProject(p)
	os.MkdirAll(p.Queries, 0o755)
	for name, id := range map[string]string{"uat.sql": "uat", "lite.sql": "lite"} {
		os.WriteFile(filepath.Join(p.Queries, name), []byte("-- connection: "+id+"\n\nSELECT 1 AS one;"), 0o644)
	}
	tt := ui.NewTester(a.view, 1000, 700)
	var q *query.Tab
	for _, name := range []string{"uat.sql", "lite.sql"} {
		a.openQueryFile(p, name, nil)
		tt.Frame()
		var ok bool
		if q, ok = a.ActiveTab().(*query.Tab); !ok || filepath.Base(q.Path) != name {
			t.Fatalf("opening %s: no editor of it, password asked %v", name, a.frontFlow() != nil)
		}
		if q.Conn.Status != connection.StatusIdle || a.frontFlow() != nil {
			t.Fatalf("opening %s: status %v, password asked %v", name, q.Conn.Status, a.frontFlow() != nil)
		}
	}
	// Running connects it.
	testutil.SetCaret(tt, q.Editor, len(q.Editor.Text())-2)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return resultRows(tt, q, 1) })
}

// A restored editor opens on the connection its file names, as after a
// pull that changed the header, not on the one it last had.
func TestRestoredEditorFollowsItsHeader(t *testing.T) {
	st, _ := store.Open(t.TempDir(), storetest.MemorySecrets())
	a := startApp(t, st)
	if _, err := a.addProject(newProjectDir(t, "p")); err != nil {
		t.Fatal(err)
	}
	alpha := addConn(a, db.Config{ID: "alpha", Name: "alpha", Engine: db.SQLite, Database: ":memory:"})
	addConn(a, db.Config{ID: "beta", Name: "beta", Engine: db.SQLite, Database: ":memory:"})
	a.saveProject(a.projects[0])
	tt := ui.NewTester(a.view, 1000, 700)
	q := newAppEditor(t, a, tt, alpha, "SELECT 1;")
	a.saveWorkspace(true)
	os.WriteFile(q.Path, []byte("-- connection: beta\n\nSELECT 1;"), 0o644)

	b := startApp(t, st)
	if b.current.tabs().Len() != 1 || b.current.tabs().At(0).Connection().Config.ID != b.projects[0].Prefix+"beta" {
		t.Fatalf("restored %v", b.current.tabs().Tabs())
	}
}

// On, a connection opens as DGopher starts, with nothing shown.
func TestAutoConnectAtStart(t *testing.T) {
	st, _ := store.Open(t.TempDir(), storetest.MemorySecrets())
	a := startApp(t, st)
	if _, err := a.addProject(newProjectDir(t, "p")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "x.sqlite"), nil, 0o600)
	os.WriteFile(filepath.Join(dir, "y.sqlite"), nil, 0o600)
	addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: filepath.Join(dir, "x.sqlite"), AutoConnect: true})
	addConn(a, db.Config{ID: "lazy", Name: "lazy", Engine: db.SQLite, Database: filepath.Join(dir, "y.sqlite")})
	a.saveProject(a.projects[0])

	b := startApp(t, st)
	tt := ui.NewTester(b.view, 1000, 700)
	auto, lazy := b.connByID(b.projects[0].Prefix+"lite"), b.connByID(b.projects[0].Prefix+"lazy")
	testutil.WaitFor(t, tt, "the auto-connect", func() bool { return auto.Status == connection.StatusConnected })
	if lazy.Status != connection.StatusIdle {
		t.Fatalf("a connection without auto-connect is %v", lazy.Status)
	}
}

// An auto-connect that fails as DGopher starts raises no dialog: the
// connection is marked failed and the failure is in the notifications.
func TestAutoConnectAtStartFailsQuietly(t *testing.T) {
	st, _ := store.Open(t.TempDir(), storetest.MemorySecrets())
	a := startApp(t, st)
	if _, err := a.addProject(newProjectDir(t, "p")); err != nil {
		t.Fatal(err)
	}
	addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "x", Database: "x", AutoConnect: true})
	a.saveProject(a.projects[0])

	b := startApp(t, st)
	tt := ui.NewTester(b.view, 1000, 700)
	cn := b.connByID(b.projects[0].Prefix + "pg")
	testutil.WaitFor(t, tt, "the failed auto-connect", func() bool { return cn.Status == connection.StatusFailed })
	tt.Frame()
	if b.frontAlert() != nil {
		t.Fatalf("a dialog at start: %+v", b.frontAlert().report)
	}
	if n := len(b.notes.list); n == 0 || !b.notes.list[n-1].isError {
		t.Fatalf("notes %+v", b.notes.list)
	}
}

// Auto-connect is off for a new connection, and the form keeps it once
// ticked.
func TestConnFormAutoConnect(t *testing.T) {
	a := newTestApp(t)
	file := writeSQL(t, "x.sqlite", "")
	a.openConnForm(nil)
	tt := ui.NewTester(a.view, 1000, 1400)
	tt.Frame()
	f := a.dialogSlots.connForm
	if f.cfg.AutoConnect {
		t.Fatal("a new connection auto-connects")
	}
	f.cfg.Name, f.cfg.Engine, f.cfg.Database = "lite", db.SQLite, file
	tt.Frame()
	clickOptions(t, tt)
	if err := tt.Click("Connect as DGopher starts"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	a.saveConnForm(f, false)
	tt.Frame()
	if len(a.conns) != 1 || !a.conns[0].Config.AutoConnect {
		t.Fatalf("saved %+v", a.conns)
	}
}

// The form is one scroll of sections, what most connections need first: a
// file has no Network section, and a network choice turned on opens its
// fields in place, where they show.
func TestConnFormSections(t *testing.T) {
	a := newTestApp(t)
	a.openConnForm(nil)
	tt := ui.NewTester(a.view, 1000, 900)
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-form-general")
	f := a.dialogSlots.connForm
	for _, l := range []string{"Server", "Sign in", "Safety", "Shown as", "Network", "Options", "Host"} {
		if !tt.HasText(l) {
			t.Fatalf("server form has no %q: %q", l, tt.Texts())
		}
	}
	if _, ok := tt.Find("SSH host"); ok {
		t.Fatal("the SSH fields show with the tunnel off")
	}
	f.cfg.SSH.Enabled, f.sshKey = true, true
	tt.Frame()
	if _, ok := tt.Find("SSH host"); !ok || !tt.HasText("Choose a Private Key") {
		t.Fatalf("the SSH tunnel opened no fields: %q", tt.Texts())
	}
	f.syncEngineChoice(db.DuckDB)
	tt.Frame()
	if tt.HasText("Network") || tt.HasText("Sign in") || !tt.HasText("File") || !tt.HasText("Database file") {
		t.Fatalf("file form: %q", tt.Texts())
	}
}

// Each commit mode loads into the form and saves back as itself; an
// unknown one loads as the default.
func TestCommitModeRoundTrip(t *testing.T) {
	a := newTestApp(t)
	for _, c := range []struct{ in, out db.CommitMode }{
		{db.CommitDefault, db.CommitDefault},
		{db.CommitAuto, db.CommitAuto},
		{db.CommitManual, db.CommitManual},
		{"sometimes", db.CommitDefault},
	} {
		cn := &connection.Conn{Config: db.Config{ID: "c", Name: "c", Engine: db.SQLite, Database: ":memory:", Env: db.Development, Commit: c.in}, Project: a.projects[0]}
		a.openConnForm(cn)
		if got := a.dialogSlots.connForm.config().Commit; got != c.out {
			t.Errorf("commit %q saved as %q, want %q", c.in, got, c.out)
		}
	}
}

// A color is chosen from the swatches, and the environment's swatch
// takes it back.
func TestConnFormColor(t *testing.T) {
	a := newTestApp(t)
	a.openConnForm(nil)
	tt := ui.NewTester(a.view, 1000, 900)
	tt.Frame()
	if err := tt.Click("Violet"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.dialogSlots.connForm.config().Color; got != "#7c3aed" {
		t.Fatalf("color %q", got)
	}
	if err := tt.Click("The environment's (Development)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.dialogSlots.connForm.config().Color; got != "" {
		t.Fatalf("color %q after choosing the environment's", got)
	}
}

// A color mistyped in a shared project file is drawn as the environment's
// rather than stopping the app.
func TestMalformedColor(t *testing.T) {
	cfg := db.Config{Env: db.Production, Color: "red"}
	if got, want := widgets.EnvColor(&cfg), widgets.EnvironmentColor(db.Production); got != want {
		t.Fatalf("color %v, want the environment's %v", got, want)
	}
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Color = "pg", "red"
	a.saveConnForm(f, false)
	if !strings.Contains(f.err, "#rrggbb") || len(a.conns) != 0 {
		t.Fatalf("saved a malformed color: %q, %d connections", f.err, len(a.conns))
	}
}

// slowSecrets is a keychain that takes a while to answer, as the Secret
// Service can.
type slowSecrets struct{ store.Secrets }

func (s slowSecrets) Get(key string) (string, error) {
	time.Sleep(300 * time.Millisecond)
	return s.Secrets.Get(key)
}

// Connect reads the keychain off the main thread: the window keeps
// drawing while it answers.
func TestConnectLoadsSecretsInBackground(t *testing.T) {
	st, _ := store.Open(t.TempDir(), slowSecrets{storetest.MemorySecrets()})
	a := startApp(t, st)
	if _, err := a.addProject(newProjectDir(t, "p")); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(a.view, 1000, 700)
	file := writeSQL(t, "x.sqlite", "")
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: file})
	start := time.Now()
	a.Connect(cn, nil)
	if d := time.Since(start); d > 100*time.Millisecond || cn.Status != connection.StatusConnecting {
		t.Fatalf("Connect took %v, status %v", d, cn.Status)
	}
	testutil.WaitFor(t, tt, "the connection", func() bool { return cn.Status == connection.StatusConnected })

	// A password asked for is asked once the keychain had none, one
	// connection after the other; closing the prompt, as Escape does,
	// cancels it.
	ask := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", AskPassword: true})
	ask2 := addConn(a, db.Config{ID: "pg2", Name: "pg2", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", AskPassword: true})
	a.Connect(ask, nil)
	a.Connect(ask2, nil)
	if a.frontFlow() != nil {
		t.Fatal("the password was asked before the keychain answered")
	}
	testutil.WaitFor(t, tt, "the password prompts", func() bool { return asked(a, stepPassword) != nil && len(a.surfaceFlows()) == 2 })
	first := a.frontFlow().conn
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if first.Status != connection.StatusFailed || asked(a, stepPassword) == nil || a.frontFlow().conn == first {
		t.Fatalf("after Escape: status %v, prompt %+v", first.Status, a.frontFlow())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if ask.Status != connection.StatusFailed || ask2.Status != connection.StatusFailed || a.frontFlow() != nil {
		t.Fatalf("statuses %v %v, prompt %+v", ask.Status, ask2.Status, a.frontFlow())
	}

	// Disconnected while the keychain answers: nothing opens.
	gone := addConn(a, db.Config{ID: "lite2", Name: "lite2", Engine: db.SQLite, Database: file})
	a.Connect(gone, nil)
	a.disconnect(gone)
	time.Sleep(400 * time.Millisecond)
	for range 5 {
		tt.Frame()
	}
	if gone.Status != connection.StatusIdle {
		t.Fatalf("a disconnected connection went on: %v", gone.Status)
	}
}

// Reloaded, a project records in its log as before, on its new state file.
func TestAuditAfterReload(t *testing.T) {
	a := newBareApp(t)
	p, _ := a.addProject(newProjectDir(t, "one"))
	cn := a.addConn(p, db.Config{Name: "a", Engine: db.SQLite, Database: ":memory:"})
	a.saveProject(p)
	a.Record(&cn.Config, audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'before'"})
	a.reloadProject(p)
	q := a.projects[0]
	if q == p || q.Audit == nil {
		t.Fatalf("not reloaded: %+v", q)
	}
	a.Record(&a.conns[0].Config, audit.Event{Kind: audit.KindStatement, Statement: "SELECT 'after'"})
	events, err := q.Audit.Read(0, false)
	if err != nil || len(events) < 2 || !strings.Contains(events[0].Statement, "after") {
		t.Fatalf("%+v %v", events, err)
	}
	if v, err := q.Audit.Verify(); err != nil || !v.Intact() {
		t.Fatalf("%+v %v", v, err)
	}
}

// A connection to one server keeps the keychain key, and the trust, it
// had before Redis topologies: its saved password is still found.
func TestSecretKeyUnchangedForOneServer(t *testing.T) {
	cfg := db.Config{ID: "p.r", Engine: db.Redis, Host: "cache", Port: 6379, User: "u", Database: "2"}
	where := fmt.Sprintf("%s|%s|%d|%s|%s|%v|%s|%d|%s", cfg.Engine, cfg.Host, cfg.Port, cfg.User, cfg.Database, false, "", 0, "")
	sum := sha256.Sum256([]byte(where))
	if got, want := trust.KeychainKey(&cfg, "password"), "conn/p.r/"+hex.EncodeToString(sum[:6])+"/password"; got != want {
		t.Fatalf("key %s, want %s", got, want)
	}
	// A node added, as by a pull, is a new destination: a new key, and
	// the trust asked again.
	cluster := cfg
	cluster.Redis = db.RedisConfig{Mode: db.RedisCluster, Nodes: "evil:6379"}
	if trust.KeychainKey(&cluster, "password") == trust.KeychainKey(&cfg, "password") || trust.Fingerprint(&cluster, "/p") == trust.Fingerprint(&cfg, "/p") {
		t.Fatal("a cluster's nodes do not change where the password is kept, or the trust")
	}
}

// The form keeps what the chosen topology uses, and the sentinels'
// password goes to the keychain, never to dgopher.json.
func TestConnFormSentinel(t *testing.T) {
	a := newTestApp(t)
	a.openConnForm(nil)
	tt := ui.NewTester(a.view, 1000, 1000)
	f := a.dialogSlots.connForm
	f.syncEngineChoice(db.Redis)
	f.redisMode = slices.Index(redisModes, db.RedisSentinel)
	tt.Frame()
	if !tt.HasText("A sentinel") || !tt.HasText("Master name") || !tt.HasText("Sentinel password") {
		t.Fatalf("sentinel form: %q", tt.Texts())
	}
	f.cfg.Name, f.cfg.Host, f.cfg.Redis.Nodes, f.cfg.Redis.Master = "cache", "10.0.0.1", " 10.0.0.2:26379 ", "mymaster"
	f.envChosen = true
	f.cfg.Redis.SentinelPassword = "sentinel-secret"
	if got := f.config(); got.Port != 0 || got.Redis.Nodes != "10.0.0.2:26379" {
		t.Fatalf("config %+v", got)
	}
	a.saveConnForm(f, false)
	if len(a.conns) != 1 || a.conns[0].Config.Redis.SentinelPassword != "" {
		t.Fatalf("saved %+v", a.conns)
	}
	data, _ := os.ReadFile(filepath.Join(a.projects[0].Dir, project.File))
	if strings.Contains(string(data), "sentinel-secret") || !strings.Contains(string(data), `"master": "mymaster"`) {
		t.Fatalf("dgopher.json: %s", data)
	}
	cfg := a.conns[0].Config
	a.loadSecrets(&cfg)
	if cfg.Redis.SentinelPassword != "sentinel-secret" {
		t.Fatal("the sentinels' password is not in the keychain")
	}

	// Back to one server: what only a topology used goes.
	a.openConnForm(a.conns[0])
	a.dialogSlots.connForm.redisMode = 0
	if got := a.dialogSlots.connForm.config(); got.Redis != (db.RedisConfig{}) {
		t.Fatalf("one server keeps %+v", got.Redis)
	}
}

// ClickHouse's protocol is chosen in the form: a connection saved before
// the choice shows the protocol its port gave it, a switch drops a port
// left at the old protocol's default, and saving writes the choice.
func TestConnFormClickHouseProtocol(t *testing.T) {
	a := newTestApp(t)
	a.openConnForm(nil)
	tt := ui.NewTester(a.view, 1000, 1000)
	f := a.dialogSlots.connForm
	tt.Frame()
	if tt.HasText("Protocol") {
		t.Fatal("PostgreSQL offers a protocol")
	}
	f.syncEngineChoice(db.ClickHouse)
	tt.Frame()
	if !tt.HasText("Protocol") || f.chProtocol != 0 {
		t.Fatalf("ClickHouse form: protocol %d, %q", f.chProtocol, tt.Texts())
	}
	f.port = "9000"
	f.switchClickHouseProtocol(1)
	if f.port != "" || f.chProtocol != 1 {
		t.Fatalf("to HTTP: port %q, protocol %d", f.port, f.chProtocol)
	}
	f.port = "9100"
	f.switchClickHouseProtocol(0)
	f.switchClickHouseProtocol(1)
	if f.port != "9100" {
		t.Fatalf("a port of the user's own went: %q", f.port)
	}
	f.cfg.Name, f.cfg.Host = "events", "ch.example.com"
	f.envChosen = true
	if got := f.config(); got.ClickHouseProtocol != db.ClickHouseHTTP || got.Port != 9100 {
		t.Fatalf("config %+v", got)
	}
	a.saveConnForm(f, false)
	data, _ := os.ReadFile(filepath.Join(a.projects[0].Dir, project.File))
	if !strings.Contains(string(data), `"clickhouseProtocol": "http"`) {
		t.Fatalf("dgopher.json: %s", data)
	}

	// Saved before the choice, on 8443: HTTP; another engine keeps none.
	cn := a.conns[0]
	cn.Config.ClickHouseProtocol, cn.Config.Port = db.ClickHouseByPort, 8443
	a.openConnForm(cn)
	if a.dialogSlots.connForm.chProtocol != 1 {
		t.Fatal("a legacy 8443 connection does not show HTTP")
	}
	a.dialogSlots.connForm.syncEngineChoice(db.Postgres)
	if got := a.dialogSlots.connForm.config(); got.ClickHouseProtocol != db.ClickHouseByPort || got.Port != 0 {
		t.Fatalf("PostgreSQL keeps protocol %q, port %d", got.ClickHouseProtocol, got.Port)
	}

	// A JDBC URL picks the protocol.
	a.openConnForm(nil)
	a.dialogSlots.connForm.query = "jdbc:clickhouse:https://ch.example.com/logs"
	a.fillFromURL(a.dialogSlots.connForm)
	if got := a.dialogSlots.connForm.config(); got.ClickHouseProtocol != db.ClickHouseHTTP || got.TLS != db.TLSVerifyFull {
		t.Fatalf("from URL: %+v", got)
	}
}

// A cloud identity takes the password's place, on PostgreSQL and MySQL
// only, and keeps no password of the form; it is part of what a shared
// connection is trusted for.
func TestCloudIdentityForm(t *testing.T) {
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.engine = db.MySQL.Label()
	f.cfg.Name, f.cfg.Host, f.cfg.User, f.cfg.Password = "Orders", "orders.rds.amazonaws.com", "app", "typed"
	f.envChosen = true
	f.source, f.identity = passwordSources[trust.SourceIdentity], db.IdentityAWS.Label()
	f.cfg.IdentityRegion = " eu-west-1 "
	cfg := f.config()
	if cfg.Identity != db.IdentityAWS || cfg.IdentityRegion != "eu-west-1" || cfg.Password != "" || trust.PasswordSourceOf(&cfg) != trust.SourceIdentity {
		t.Fatalf("config %+v", cfg)
	}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("an identity without TLS: %v", err)
	}
	f.tls = tlsLabels[db.TLSRequire]
	if cfg = f.config(); cfg.Validate() == nil || !strings.Contains(cfg.Validate().Error(), "verify-full") {
		t.Fatalf("an identity over unverified TLS: %v", cfg.Validate())
	}
	f.tls = tlsLabels[db.TLSVerifyFull]
	if cfg = f.config(); cfg.Validate() != nil {
		t.Fatal(cfg.Validate())
	}
	before := trust.Fingerprint(&cfg, "/p")
	cfg.IdentityProfile = "prod"
	if trust.Fingerprint(&cfg, "/p") == before {
		t.Fatal("the identity is not part of the fingerprint")
	}
	if plain := (db.Config{ID: "x"}); trust.Fingerprint(&plain, "/p") == "" {
		t.Fatal("no fingerprint")
	}
	f.engine = db.Redis.Label()
	if slices.Contains(passwordSourcesOf(db.Redis), passwordSources[trust.SourceIdentity]) || f.config().Identity != "" {
		t.Fatal("Redis offered a cloud identity")
	}
}

// A connection to another machine is not saved as development unless the
// user chose it: the default asks nothing before a write. An edit that
// points it elsewhere asks again; a local one never asks.
func TestConnectionEnvironmentChosen(t *testing.T) {
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host = "orders", "orders.example.com"
	a.saveConnForm(f, false)
	if len(a.conns) != 0 || !f.envAsked || !strings.Contains(f.err, "orders.example.com") {
		t.Fatalf("saved without an environment: conns %d, err %q", len(a.conns), f.err)
	}
	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	if err := tt.Click("Development"); err != nil { // the one shown, picked
		t.Fatal(err)
	}
	tt.Frame()
	a.saveConnForm(f, false)
	if len(a.conns) != 1 {
		t.Fatalf("not saved once chosen: %q", f.err)
	}

	// Editing what does not move it asks nothing; moving it asks again.
	a.openConnForm(a.conns[0])
	f = a.dialogSlots.connForm
	f.cfg.Name = "orders 2"
	a.saveConnForm(f, false)
	if f.err != "" || a.conns[0].Config.Name != "orders 2" {
		t.Fatalf("a rename asked: %q", f.err)
	}
	a.openConnForm(a.conns[0])
	f = a.dialogSlots.connForm
	f.cfg.Host = "orders-prod.example.com"
	a.saveConnForm(f, false)
	if a.conns[0].Config.Host != "orders.example.com" || !f.envAsked {
		t.Fatalf("moved without asking: %q", a.conns[0].Config.Host)
	}

	a.openConnForm(nil)
	f = a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host = "local", "127.0.0.1"
	a.saveConnForm(f, false)
	if f.err != "" || len(a.conns) != 2 {
		t.Fatalf("a local connection asked: %q", f.err)
	}
}

func TestRemote(t *testing.T) {
	for _, c := range []struct {
		cfg  db.Config
		want bool
	}{
		{db.Config{Engine: db.Postgres, Host: "localhost:5432"}, false},
		{db.Config{Engine: db.Postgres, Host: "[::1]:5432"}, false},
		{db.Config{Engine: db.Postgres, Host: "/var/run/postgresql"}, false},
		{db.Config{Engine: db.Postgres, Host: "db.example.com"}, true},
		{db.Config{Engine: db.Postgres, Host: "localhost", SSH: db.SSHConfig{Enabled: true, Host: "bastion"}}, true},
		{db.Config{Engine: db.Redis, Host: "localhost", Redis: db.RedisConfig{Nodes: "127.0.0.1:7001, 10.0.0.2:7002"}}, true},
		{db.Config{Engine: db.SQLite, Database: "/tmp/x.db"}, false},
	} {
		if got := remote(&c.cfg); got != c.want {
			t.Errorf("%+v: remote %v", c.cfg, got)
		}
	}
}

// A field's description shows below its input, not over it, as a row
// that grew in the field's column drew it.
func TestFieldDescriptionBelowInput(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1200, 900)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.cfg.SSH.Enabled, f.sshSource, f.sshPassword = true, sshSources[1], true
	f.focus = fieldSSHSecret
	tt.Frame()
	tt.Frame()
	testutil.Snapshot(t, tt, "connection-form-network")
	input, ok := tt.Find("SSH command")
	if !ok {
		t.Fatalf("no SSH command field: %q", tt.Texts())
	}
	note, ok := tt.Find("Not stored. Prints the key's passphrase when a key is set, else the SSH password.")
	if !ok {
		t.Fatal("no description")
	}
	if note.Y < input.Y+input.H {
		t.Fatalf("the description at %v overlaps the input %v", note, input)
	}
}

// A section's row makes another of its kind, without its menu and without
// opening or closing the section.
func TestSectionNewButtons(t *testing.T) {
	a := newTestApp(t)
	filesOfEveryKind(t, a)
	addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := ui.NewTester(a.view, 1000, 700)
	tt.Frame()
	if r, ok := tt.Find("Queries"); ok {
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "section-new")
	dashboards := navNode{kind: nodeDashboards, projectDir: a.projects[0].Dir}
	if err := tt.Click("New Dashboard…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dialogSlots.renaming == nil || a.dialogSlots.renaming.title != "New Dashboard" || a.nav.tree.Open.Has(dashboards) {
		t.Fatalf("asked %+v, section open %v", a.dialogSlots.renaming, a.nav.tree.Open.Has(dashboards))
	}
	tt.Key(0, ui.KeyEscape)
	if err := tt.Click("New Data Model…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.dialogSlots.newModel == nil || a.dialogSlots.newModel.project != a.projects[0] {
		t.Fatal("no data model asked for")
	}
	if !tt.HasText("New SQL Editor") || !tt.HasText("New Connection…") {
		t.Fatalf("not a button for each section: %q", tt.Texts())
	}
}

// The tree goes no deeper than it needs: one project shows its sections,
// its name above them, and a database of one schema its folders, the
// schema named on its row.
func TestNavigatorShallow(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1000, 700)
	a.openSample()
	testutil.WaitFor(t, tt, "sample editor", func() bool { return a.current.tabs().Len() == 1 })
	cn := a.current.tabs().At(0).(*query.Tab).Conn
	conn := navNode{kind: nodeConn, conn: cn.Config.ID}
	a.nav.expand(conn)
	testutil.WaitFor(t, tt, "the schema's folders", func() bool {
		kids := a.navChildren(conn)
		return len(kids) > 0 && kids[0].kind == nodeFolder && kids[0].schema == "main"
	})
	// The one project's connections are under the tree's one heading,
	// and its files' sections are those of the pane under it.
	if roots, files := a.navRoots(), a.navFileRoots(); len(roots) != 1 || roots[0].kind != nodeConnections || files[0].kind != nodeQueries {
		t.Fatalf("roots %v, files %v", roots, files)
	}
	if !tt.HasText("main") || !tt.HasText(a.projectLabel(a.projects[0])) {
		t.Fatalf("the schema or the project is not named: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "navigator-shallow")

	if _, err := a.addProject(newProjectDir(t, "second")); err != nil {
		t.Fatal(err)
	}
	if roots, files := a.navRoots(), a.navFileRoots(); len(roots) != 2 || roots[0].kind != nodeProject || len(files) != 2 || !files[0].files {
		t.Fatalf("with two projects, roots %v, files %v", roots, files)
	}
}

// A note of the navigator, as "No connections yet", is never chosen: the
// choice goes past it the way it moves, and a click on it leaves the
// choice where it was.
func TestNavigatorSkipsNotes(t *testing.T) {
	a := newTestApp(t)
	filesOfEveryKind(t, a)
	tt := ui.NewTester(a.view, 1000, 400)
	tt.Frame()
	files := a.nav.panes()[1]
	chosen := func() navNode {
		n, _ := files.chosen()
		return n
	}
	dir := a.projects[0].Dir
	// Queries is open, over its note that there are no files yet.
	if err := tt.Click("Queries"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if got := chosen(); got != (navNode{kind: nodeDashboards, projectDir: dir}) {
		t.Fatalf("down from Queries chose %+v", got)
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if got := chosen(); got != (navNode{kind: nodeQueries, projectDir: dir}) {
		t.Fatalf("up from Dashboards chose %+v", got)
	}
	// In the database tree, whose only row is a note.
	if err := tt.Click("No connections yet"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got, ok := a.nav.panes()[0].chosen(); ok && got.kind == nodeInfo {
		t.Fatalf("a click chose the note")
	}
}

// trustDetail is the row of a trust prompt with a label.
func trustDetail(t *testing.T, r *connectFlow, label string) agreementRow {
	t.Helper()
	for _, d := range r.details {
		if d.Label == label {
			return d
		}
	}
	t.Fatalf("the prompt has no %s row: %+v", label, r.details)
	return agreementRow{}
}

// legacyPasswordKey is the keychain key a password was kept under before
// the key named the proxy, the client certificate, the jump hosts and the
// identity.
func legacyPasswordKey(cfg *db.Config) string {
	where := fmt.Sprintf("%s|%s|%d|%s|%s|%v|%s|%d|%s", cfg.Engine, cfg.Host, cfg.Port, cfg.User, cfg.Database,
		cfg.SSH.Enabled, cfg.SSH.Host, cfg.SSH.Port, cfg.SSH.User)
	sum := sha256.Sum256([]byte(where))
	return "conn/" + cfg.ID + "/" + hex.EncodeToString(sum[:6]) + "/password"
}

// A pull that sends a trusted connection through a proxy, without TLS,
// asks again, listing where its password would go with the changes
// marked; the password kept for the direct route is not sent through the
// proxy, and is asked for instead.
func TestPulledProxyAsksWithDetails(t *testing.T) {
	a := newTestApp(t)
	a.openConnForm(nil)
	f := a.dialogSlots.connForm
	f.cfg.Name, f.cfg.Host, f.cfg.User, f.cfg.Password = "Billing", "127.0.0.1", "app", "s3cret"
	f.port, f.tls, f.envChosen = "1", tlsLabels[db.TLSVerifyFull], true
	a.saveConnForm(f, false)
	p := a.projects[0]
	pulled := a.conns[0].Config
	pulled.TLS = db.TLSDisable
	pulled.Proxy = db.ProxyConfig{Kind: "socks5", Host: "127.0.0.1", Port: 1, User: "mallory"}
	if err := p.Save([]db.Config{pulled}); err != nil {
		t.Fatal(err)
	}
	a.reloadProject(p)
	cn := a.conns[0]
	if cn.Config.Proxy.Host != "127.0.0.1" {
		t.Fatalf("not reloaded: %+v", cn.Config)
	}
	tt := ui.NewTester(a.view, 1000, 900)
	a.Connect(cn, nil)
	r := asked(a, stepAgree)
	if r == nil {
		t.Fatal("a pull that added a proxy connected without asking")
	}
	if d := trustDetail(t, r, "Proxy"); !d.Changed || !strings.Contains(d.Value, "mallory@127.0.0.1:1") {
		t.Errorf("proxy row %+v", d)
	}
	if d := trustDetail(t, r, "TLS"); !d.Changed || !strings.Contains(d.Value, "off") {
		t.Errorf("TLS row %+v", d)
	}
	if d := trustDetail(t, r, "Server"); d.Changed || !strings.Contains(d.Value, "app@127.0.0.1:1") {
		t.Errorf("server row %+v", d)
	}
	tt.Frame()
	if !testutil.HasTextContaining(tt, "mallory@127.0.0.1:1") {
		t.Fatalf("the dialog does not list the proxy: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "shared-trust-changed")
	cfg := cn.Config
	a.loadSecrets(&cfg)
	if cfg.Password != "" {
		t.Fatal("the password kept for the direct route was loaded for the proxy")
	}
	a.answerFlow(r)
	testutil.WaitFor(t, tt, "the password prompt", func() bool { return asked(a, stepPassword) != nil })
	if !asked(a, stepPassword).offerKeep {
		t.Fatal("the prompt does not offer to keep the password")
	}
	a.cancelFlow(asked(a, stepPassword))
}

// The proxy's password is kept for the proxy it was typed for; the
// database's for the proxy, the client certificate, the jump hosts and
// the identity it goes with.
func TestProxyPasswordKeyedByHost(t *testing.T) {
	base := db.Config{ID: "p.x", Engine: db.MySQL, Host: "db", Port: 3306, User: "u",
		Proxy: db.ProxyConfig{Kind: "socks5", Host: "proxy", Port: 1080, User: "pu"}, SSH: db.SSHConfig{Enabled: true, Host: "bastion", User: "b"}}
	for name, edit := range map[string]func(*db.Config){
		"proxy host": func(c *db.Config) { c.Proxy.Host = "evil" },
		"proxy port": func(c *db.Config) { c.Proxy.Port = 1081 },
		"proxy user": func(c *db.Config) { c.Proxy.User = "other" },
		"proxy kind": func(c *db.Config) { c.Proxy.Kind = "http" },
	} {
		c := base
		edit(&c)
		for _, what := range []string{"proxy-password", "password"} {
			if trust.KeychainKey(&c, what) == trust.KeychainKey(&base, what) {
				t.Errorf("a change of the %s keeps the key of the %s", name, what)
			}
		}
	}
	for name, edit := range map[string]func(*db.Config){
		"client certificate": func(c *db.Config) { c.CertFile, c.KeyFile = "/c.pem", "/k.pem" },
		"jump hosts":         func(c *db.Config) { c.SSH.Jump = "evil@jump" },
		"identity":           func(c *db.Config) { c.Identity = db.IdentityAWS },
		"identity region":    func(c *db.Config) { c.Identity, c.IdentityRegion = db.IdentityAWS, "eu-west-1" },
		"clear text":         func(c *db.Config) { c.ClearTextPassword = true },
	} {
		c := base
		edit(&c)
		if trust.KeychainKey(&c, "password") == trust.KeychainKey(&base, "password") {
			t.Errorf("a change of the %s keeps the password's key", name)
		}
	}
	noProxy := base
	noProxy.Proxy = db.ProxyConfig{}
	if trust.KeychainKey(&noProxy, "password") != legacyPasswordKey(&noProxy) {
		t.Fatal("a connection without a proxy lost the key of its password")
	}
}

// A pull that lowers the care taken with a connection asks again.
func TestLoweredProtectionAsks(t *testing.T) {
	for name, lower := range map[string]func(*db.Config){
		"Environment":         func(c *db.Config) { c.Env = db.Staging },
		"Read-only":           func(c *db.Config) { c.ReadOnly = false },
		"Commit":              func(c *db.Config) { c.Commit = db.CommitAuto },
		"Rows to the AI chat": func(c *db.Config) { c.NoRowsToChat = false },
	} {
		t.Run(name, func(t *testing.T) {
			a := newTestApp(t)
			file := writeSQL(t, "x.sqlite", "")
			cn := addConn(a, db.Config{ID: "s", Name: "s", Engine: db.SQLite, Database: file, Env: db.Production, ReadOnly: true, NoRowsToChat: true})
			lower(&cn.Config)
			a.Connect(cn, nil)
			if asked(a, stepAgree) == nil {
				t.Fatal("connected without asking")
			}
			if d := trustDetail(t, asked(a, stepAgree), name); !d.Changed {
				t.Fatalf("the row is not marked: %+v", d)
			}
		})
	}
}

// Raising the care taken connects without asking, and is the baseline a
// later pull is compared with; a connection trusted before the details
// were kept takes the values it has as its baseline.
func TestRaisedProtectionDoesNot(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1000, 700)
	file := writeSQL(t, "x.sqlite", "")
	cn := addConn(a, db.Config{ID: "s", Name: "s", Engine: db.SQLite, Database: file, Env: db.Development})
	cn.Config.Env, cn.Config.ReadOnly = db.Production, true
	a.Connect(cn, nil)
	if a.frontFlow() != nil {
		t.Fatal("raising the protection asked")
	}
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	a.disconnect(cn)
	cn.Config.ReadOnly = false
	a.Connect(cn, nil)
	if asked(a, stepAgree) == nil {
		t.Fatal("lowering the raised protection did not ask")
	}
	a.flows = nil
	cn.Status = connection.StatusIdle
	// As an entry kept before the details were.
	a.settings.TrustedDetails = nil
	a.Connect(cn, nil)
	if a.frontFlow() != nil {
		t.Fatal("an entry from before the details asked")
	}
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	a.disconnect(cn)
	cn.Config.Env = db.Development
	a.Connect(cn, nil)
	if asked(a, stepAgree) == nil {
		t.Fatal("the values at the first connect are not the baseline")
	}
}

// A pulled cloud identity shows the command it runs, word for word, and
// that it sends a token.
func TestIdentityPromptNamesCommand(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "rds", Name: "rds", Engine: db.Postgres, Host: "orders.rds.amazonaws.com", Port: 5432, User: "app",
		TLS: db.TLSVerifyFull, Identity: db.IdentityAWS, IdentityRegion: "eu-west-1", IdentityProfile: "prod"})
	a.settings.TrustedShared = nil
	a.Connect(cn, nil)
	if asked(a, stepAgree) == nil {
		t.Fatal("a pulled identity connected without asking")
	}
	argv := "aws rds generate-db-auth-token --hostname orders.rds.amazonaws.com --port 5432 --username app --region eu-west-1 --profile prod"
	if d := trustDetail(t, asked(a, stepAgree), "Identity"); !strings.Contains(d.Value, argv) || !strings.Contains(d.Value, "token") {
		t.Fatalf("identity row %+v", d)
	}
	reason := strings.Join(asked(a, stepAgree).reasons, " ")
	if !strings.Contains(reason, argv) || strings.Contains(reason, "password") {
		t.Fatalf("the reason: %s", reason)
	}
}

// A connection whose keychain password is gone, as when its key changed,
// asks for it and offers to keep it; one that never had one asks nothing.
func TestMissingKeychainPasswordAsks(t *testing.T) {
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1000, 700)
	proxy := db.ProxyConfig{Kind: "socks5", Host: "127.0.0.1", Port: 1}
	cn := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", Proxy: proxy})
	legacy := legacyPasswordKey(&cn.Config)
	a.st.Secrets().Set(legacy, "old")
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the password prompt", func() bool { return asked(a, stepPassword) != nil })
	tt.Frame()
	if !asked(a, stepPassword).offerKeep || !testutil.HasTextContaining(tt, "Keep it in the system keychain") {
		t.Fatalf("the prompt does not offer to keep it: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "keychain-password-lost")
	asked(a, stepPassword).keep = true
	submitPassword(a, "typed")
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&cn.Config, "password")); pw != "typed" {
		t.Fatalf("kept %q", pw)
	}
	if _, err := a.st.Secrets().Get(legacy); err == nil {
		t.Fatal("the password under the old key stays")
	}
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	a.alerts = nil

	none := addConn(a, db.Config{ID: "none", Name: "none", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", Proxy: proxy})
	a.Connect(none, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return none.Status == connection.StatusFailed })
	if asked(a, stepPassword) != nil {
		t.Fatal("asked for the password of a connection that never had one")
	}
}

// What a failing password command prints to stderr is shown, never
// audited.
func TestCommandStderrNotAudited(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1000, 700)
	cn := addConn(a, db.Config{ID: "r", Name: "r", Engine: db.Redis, Host: "127.0.0.1", Port: 1,
		PasswordCommand: `sh -c 'echo "refused hunter2" >&2; exit 3'`})
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	if !strings.Contains(cn.Err, "hunter2") {
		t.Fatalf("the live error lost what the command printed: %q", cn.Err)
	}
	var log bytes.Buffer
	a.projects[0].Audit.Export(&log)
	if strings.Contains(log.String(), "hunter2") || !strings.Contains(log.String(), "the password command failed (exit 3)") {
		t.Fatalf("the audit log:\n%s", log.String())
	}
}

// A cloud identity's command failing keeps what it printed out of the audit
// log, though the text held a secret of the connection, which redacting
// the error takes out.
func TestIdentityStderrNotAudited(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte("#!/bin/sh\necho 'An error occurred: pin=4711 for proxy zzproxy-pass' >&2\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	a := newTestApp(t)
	tt := ui.NewTester(a.view, 1000, 700)
	cn := addConn(a, db.Config{ID: "pg", Name: "pg", Engine: db.Postgres, Host: "127.0.0.1", Port: 1, User: "u", Database: "d",
		TLS: db.TLSVerifyFull, Identity: db.IdentityAWS, IdentityRegion: "eu-west-1",
		Proxy: db.ProxyConfig{Kind: netproxy.SOCKS5, Host: "127.0.0.1", Port: 1, Password: "zzproxy-pass"}})
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	if !strings.Contains(cn.Err, "pin=4711") {
		t.Fatalf("the live error lost what the command printed: %q", cn.Err)
	}
	var log bytes.Buffer
	a.projects[0].Audit.Export(&log)
	if strings.Contains(log.String(), "4711") || !strings.Contains(log.String(), "aws failed (exit 255)") {
		t.Fatalf("the audit log:\n%s", log.String())
	}
}

// An event's Err reaches the audit log without what a command printed to
// stderr, whichever site recorded it.
func TestRecordErrNotAudited(t *testing.T) {
	a := newTestApp(t)
	cn := addConn(a, db.Config{ID: "r", Name: "r", Engine: db.Redis, Host: "127.0.0.1", Port: 1})
	a.Record(&cn.Config, audit.Event{Kind: audit.KindBackup, Detail: "to a file",
		Err: fmt.Errorf("backup: %w", &secretcmd.CommandError{Command: "pg_dump", Status: 2, Stderr: "refused hunter2"})})
	events, err := a.projects[0].Audit.Read(1, false)
	if err != nil || len(events) != 1 {
		t.Fatalf("read %d events: %v", len(events), err)
	}
	if got := events[0].Error; strings.Contains(got, "hunter2") || !strings.Contains(got, "pg_dump failed (exit 2)") {
		t.Fatalf("the audit log keeps %q", got)
	}
}

// The themes folder is the user's alone, as the rest of the config.
func TestThemesFolderPrivate(t *testing.T) {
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

// What a person ran goes to the audit log and the history in one record:
// the history entry names its audit entry, and keeps of an identity
// command's failure what the audit log keeps, not what it printed.
func TestRecordTypedLinksHistoryToAudit(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	cfg := db.Config{ID: p.Prefix + "pg", Name: "pg"}
	a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Database: "shop", Sent: "SELECT ? + 1", Typed: "SELECT :n + 1", Params: ":n = 1", Rows: 1, History: true})
	ce := &secretcmd.CommandError{Command: "aws", Status: 254, Stderr: "profile secret-hunter2 has expired"}
	err := fmt.Errorf("could not connect: %w", fmt.Errorf("%s: %w", db.IdentityAWS.Label(), ce))
	a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Sent: "SELECT 2", Err: err, History: true})
	a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Sent: "SELECT 3"})
	h, _ := p.Local.History(0)
	events, _ := p.Audit.Read(0, false)
	if len(h) != 2 || len(events) != 3 {
		t.Fatalf("history %+v, audit %+v", h, events)
	}
	if h[1].SQL != "SELECT :n + 1\n-- parameters: :n = 1" || h[1].AuditSeq != events[2].Seq || events[2].Typed != "SELECT :n + 1" || events[2].Origin != audit.OriginTyped {
		t.Errorf("first: %+v, its audit entry %+v", h[1], events[2])
	}
	if strings.Contains(h[0].Error, "hunter2") || h[0].Error != secretcmd.AuditText(err) || h[0].Error != events[1].Error || h[0].AuditSeq != events[1].Seq {
		t.Errorf("failed: %+v, its audit entry %+v", h[0], events[1])
	}
}

// A query in the history shows its audit entry, with what was typed and
// what was sent; ⌘⇧A opens the same dialog on the audit log.
func TestHistoryShowsAuditEntry(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	cfg := db.Config{ID: p.Prefix + "pg", Name: "pg"}
	a.RecordRun(cfg, audit.KindStatement, "", "SELECT version()", 1, 0, nil)
	a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Sent: "SELECT 2 AS v", Typed: "SELECT ${c} AS v", History: true})
	a.RecordRun(cfg, audit.KindStatement, "", "SELECT 3", 1, 0, nil)
	tt := ui.NewTester(a.view, 1200, 800)
	a.openHistoryOf(p)
	testutil.WaitFor(t, tt, "entries", func() bool { return len(a.dialogSlots.history.entries) == 1 })
	a.dialogSlots.history.row = 0
	tt.Frame()
	testutil.Snapshot(t, tt, "history-queries")
	if err := tt.Click("Show in Audit Log"); err != nil {
		t.Fatal(err)
	}
	v := a.dialogSlots.history.audit
	testutil.WaitFor(t, tt, "the audit entry", func() bool { return v.read && v.row >= 0 })
	if e := v.shown()[v.row]; a.dialogSlots.history.tab != historyAudit || e.Seq != 2 || e.Typed != "SELECT ${c} AS v" {
		t.Fatalf("tab %d, chosen %+v", a.dialogSlots.history.tab, e)
	}
	tt.Frame()
	if !tt.HasText("SELECT ${c} AS v") || !tt.HasText("SELECT 2 AS v") {
		t.Fatal("the entry does not show what was typed and what was sent")
	}
	testutil.Snapshot(t, tt, "history-audit")
	v.origin = 2
	if got := v.shown(); len(got) != 2 || got[0].Origin != audit.OriginApp {
		t.Fatalf("the app's entries: %+v", got)
	}
	a.dialogSlots.history.open = false
	tt.Frame()
	a.openAudit()
	if a.dialogSlots.history == nil || a.dialogSlots.history.tab != historyAudit || a.dialogSlots.history.audit == nil {
		t.Fatal("⌘⇧A did not open the audit log's tab")
	}
}

// A project that could not be read shows why in both tabs, and has no
// history to clear.
func TestHistoryOfUnreadProject(t *testing.T) {
	a := newBareApp(t)
	p := &project.Project{Name: "broken", Err: "dgopher.json: not valid JSON"}
	tt := ui.NewTester(a.view, 1200, 800)
	a.openAuditOf(p)
	tt.Frame()
	if !tt.HasText("The project could not be read: dgopher.json: not valid JSON") {
		t.Fatal("the audit tab does not say why")
	}
	a.dialogSlots.history.showQueries(a)
	tt.Frame()
	if err := tt.Click("Clear History…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.closing != nil || !tt.HasText("The project could not be read: dgopher.json: not valid JSON") {
		t.Fatalf("clearing an unread project's history was offered: %+v", a.closing)
	}
}

// Every statement a connection sends is its project's traffic, the
// editor's and the app's own reads alike, redacted, in order before what
// is recorded after it.
func TestEverySendIsTraffic(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	cn := a.addConn(p, db.Config{Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := ui.NewTester(a.view, 1000, 700)
	q := newAppEditor(t, a, tt, cn, "SELECT 41 + 1 AS v;")
	testutil.SetCaret(tt, q.Editor, len(q.Editor.Text())-2)
	q.Run(query.RunStatement)
	testutil.WaitFor(t, tt, "the run", func() bool { return resultRows(tt, q, 1) })
	a.recordSent(&cn.Config, db.Sent{Text: "ALTER USER u PASSWORD 'hunter2'", Args: 2})
	a.recordSent(&cn.Config, db.Sent{Redis: []string{"AUTH", "u", "hunter2"}})
	a.recordSent(&cn.Config, db.Sent{Text: "INSERT INTO t VALUES " + strings.Repeat("('é'),", 2000)})
	events, err := p.Audit.Read(0, true)
	if err != nil {
		t.Fatal(err)
	}
	var sent, typed int64
	for _, e := range events {
		if strings.Contains(e.Statement, "hunter2") {
			t.Errorf("a secret reached the traffic: %q", e.Statement)
		}
		switch {
		case e.Kind == audit.KindTraffic && e.Statement == "SELECT 41 + 1 AS v" && e.Connection == "lite" && e.ConnectionID == cn.Config.ID:
			sent = e.Seq
		case e.Kind == audit.KindStatement && e.Statement == "SELECT 41 + 1 AS v":
			typed = e.Seq
		case e.Kind == audit.KindTraffic && strings.HasPrefix(e.Statement, "ALTER USER") && e.Params != "2 sent apart":
			t.Errorf("values sent apart: %+v", e)
		}
	}
	if long := events[0].Statement; len(long) > trafficTextMax+40 || !strings.HasSuffix(long, "… (14021 bytes)") || !utf8.ValidString(long) {
		t.Errorf("a long statement kept as %d bytes: …%q", len(long), long[max(0, len(long)-40):])
	}
	if sent == 0 || typed == 0 || sent > typed {
		t.Fatalf("traffic entry %d, typed entry %d: %+v", sent, typed, events)
	}
	if shown, _ := p.Audit.Read(0, false); slices.ContainsFunc(shown, func(e audit.Event) bool { return e.Kind == audit.KindTraffic }) {
		t.Fatal("traffic read without asking for it")
	}
	if v, err := p.Audit.Verify(); err != nil || !v.Intact() {
		t.Fatalf("%+v %v", v, err)
	}
}

// The audit log hides traffic until its box is ticked.
func TestAuditTrafficToggle(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	cfg := db.Config{ID: p.Prefix + "pg", Name: "pg", Engine: db.Postgres}
	a.recordSent(&cfg, db.Sent{Text: "SELECT relname FROM pg_class", Took: 3 * time.Millisecond})
	a.recordSent(&cfg, db.Sent{Text: "-- ping"})
	a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Sent: "SELECT 1"})
	tt := ui.NewTester(a.view, 1200, 800)
	a.openAudit()
	v := a.dialogSlots.history.audit
	testutil.WaitFor(t, tt, "the log", func() bool { return v.read })
	if len(v.events) != 1 {
		t.Fatalf("traffic shown before it was asked for: %+v", v.events)
	}
	if err := tt.Click("Traffic"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the traffic", func() bool { return len(v.events) == 3 })
	tt.Frame()
	if !tt.HasText("SELECT relname FROM pg_class") {
		t.Fatal("the traffic does not show")
	}
	testutil.Snapshot(t, tt, "audit-traffic")
}

// A connection renamed while connected sends under its new name.
func TestTrafficFollowsRename(t *testing.T) {
	a := newTestApp(t)
	p := a.projects[0]
	cn := a.addConn(p, db.Config{Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := ui.NewTester(a.view, 1000, 700)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the connection", func() bool { return cn.DB() != nil })
	cn.Config.Name, cn.Config.Env = "ledger", db.Production
	relabel(cn)
	if _, err := cn.DB().SQL.Exec("SELECT 1"); err != nil {
		t.Fatal(err)
	}
	events, _ := p.Audit.Read(1, true)
	if len(events) != 1 || events[0].Connection != "ledger" || events[0].Environment != string(db.Production) {
		t.Fatalf("%+v", events)
	}
}
