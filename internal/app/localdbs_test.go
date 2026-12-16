package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/testutil"
	"dgopher/internal/trust"
)

// localFixture is an app repository: a compose file with PostgreSQL and
// Redis published, and an .env whose URL is the PostgreSQL service's. No
// container engine answers: DOCKER_HOST names a socket that is not there,
// so no test reads the computer's own containers.
func localFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(testutil.SocketDir(t), "none.sock"))
	t.Setenv("CONTAINER_HOST", "")
	dir := filepath.Join(t.TempDir(), "shop")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

var shopCompose = map[string]string{
	"compose.yaml": `services:
  db:
    image: postgres:17
    ports: ["15432:5432"]
    environment:
      POSTGRES_PASSWORD: s3cret
      POSTGRES_DB: shop
  cache:
    image: redis:8
    ports: ["16379:6379"]
`,
	".env": "DATABASE_URL=postgres://app:apppw@db:5432/shop\n",
}

// addedToasts adds the folder and gives the toasts its scan posted,
// before a frame shows them and empties the list.
func addedToasts(t *testing.T, a *App, dir string) (*project.Project, []pendingToast) {
	t.Helper()
	a.toasts = nil
	p, err := a.addProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for a.jobs.working.Load() > 0 {
		if time.Now().After(deadline) {
			t.Fatal("the scan did not end")
		}
		time.Sleep(5 * time.Millisecond)
		a.drain()
	}
	toasts := a.toasts
	a.toasts = nil
	return p, toasts
}

// waitForPicker waits for the local databases' search to land.
func waitForPicker(t *testing.T, a *App, tt *ui.Tester) *paletteState {
	t.Helper()
	p := a.dialogSlots.palette.Peek()
	if p == nil || p.label != "Local databases" {
		t.Fatal("the picker did not open")
	}
	testutil.WaitFor(t, tt, "the search", func() bool { return !strings.HasPrefix(p.message, "Looking") })
	return p
}

// From the palette to a saved connection: a server found twice is one
// row, filled into the sheet in the project read, with the app's own
// login; Save keeps the password in the keychain, never in dgopher.json,
// and the saved server is then counted, not offered.
func TestFindLocalDatabases(t *testing.T) {
	dir := localFixture(t, shopCompose)
	a := newTestApp(t)
	p, _ := addedToasts(t, a, dir)
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.openLocalDatabases(p)
	pick := waitForPicker(t, a, tt)
	tt.Frame()
	titles := func() []string {
		var out []string
		for _, it := range pick.shown {
			out = append(out, it.title+" | "+it.detail)
		}
		return out
	}
	want := []string{
		"localhost:15432/shop | PostgreSQL · app · .env: DATABASE_URL +1",
		"localhost:16379 | Redis · compose: cache",
	}
	if got := titles(); !slices.Equal(got, want) {
		t.Fatalf("rows\n%q\nwant\n%q", got, want)
	}
	testutil.Snapshot(t, tt, "local-databases-picker")
	// Typing filters on where a row was found, too; Enter adds the row.
	tt.Type("DATABASE_URL")
	tt.Frame()
	if got := titles(); len(got) != 1 {
		t.Fatalf("filtered %q", got)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tt.Frame()
	f := a.dialogSlots.connForm.Peek()
	if f == nil {
		t.Fatal("the sheet did not open")
	}
	if f.project != p || f.cfg.Engine != db.Postgres || f.cfg.Host != "localhost" || f.port != "15432" ||
		f.cfg.User != "app" || f.cfg.Password != "apppw" || f.cfg.Database != "shop" || f.cfg.Name != "db" {
		t.Fatalf("sheet %+v port %q project %v", f.cfg, f.port, f.project)
	}
	if f.cfg.Env != db.Development || !tt.HasText("· found in .env: DATABASE_URL, compose: db") {
		t.Fatalf("env %v, texts %q", f.cfg.Env, tt.Texts())
	}
	tt.Advance(time.Second)
	tt.Frame()
	testutil.Snapshot(t, tt, "local-databases-sheet")
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	cn := a.connByName("db")
	if cn == nil || cn.Project != p {
		t.Fatalf("not saved in shop: %+v, err %q", cn, f.err)
	}
	data, err := os.ReadFile(filepath.Join(dir, project.File))
	if err != nil || strings.Contains(string(data), "apppw") || strings.Contains(string(data), "s3cret") {
		t.Fatalf("%s holds a password: %s %v", project.File, data, err)
	}
	if pw, _ := a.st.Secrets().Get(trust.KeychainKey(&cn.Config, "password")); pw != "apppw" {
		t.Fatalf("keychain has %q", pw)
	}

	a.openLocalDatabases(p)
	pick = waitForPicker(t, a, tt)
	tt.Frame()
	if got := titles(); len(got) != 1 || !strings.HasPrefix(got[0], "localhost:16379") || pick.message != "1 is saved already." {
		t.Fatalf("rows %q, message %q", got, pick.message)
	}
}

// Adding a folder tells of the local servers its files name, by a toast
// whose action opens the sheet for one and the picker for several; a
// folder naming none, or only a server elsewhere, is not told of.
func TestAddFolderToastsFound(t *testing.T) {
	for _, tc := range []struct {
		name   string
		files  map[string]string
		action string
		text   string
	}{
		{"several", shopCompose, "Show…", "Found 2 local databases in shop."},
		{"one", map[string]string{".env": "REDIS_URL=redis://localhost:6379/0\n"}, "Add…", "Found Redis on localhost:6379/0 in shop."},
		{"none", nil, "", ""},
		{"elsewhere", map[string]string{".env": "DATABASE_URL=postgres://u:p@db.example.com/app\n"}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := localFixture(t, tc.files)
			a := newTestApp(t)
			_, toasts := addedToasts(t, a, dir)
			tt := testutil.NewTester(t, a.viewMain, 1200, 800)
			i := slices.IndexFunc(toasts, func(p pendingToast) bool { return strings.HasPrefix(p.text, "Found") })
			if tc.text == "" {
				if i >= 0 {
					t.Fatalf("told %q", toasts[i].text)
				}
				return
			}
			if i < 0 || toasts[i].text != tc.text || toasts[i].action != tc.action {
				t.Fatalf("toasts %+v", toasts)
			}
			toasts[i].run()
			tt.Frame()
			if tc.action == "Add…" && (a.dialogSlots.connForm.Peek() == nil || a.dialogSlots.connForm.Peek().cfg.Engine != db.Redis) {
				t.Fatal("Add… did not open the sheet filled in")
			}
			if tc.action == "Show…" && (a.dialogSlots.palette.Peek() == nil || a.dialogSlots.palette.Peek().label != "Local databases") {
				t.Fatal("Show… did not open the picker")
			}
		})
	}
}

// A toast's Add… after its project was reloaded fills the sheet in the
// project as listed now, so Save keeps the file's other connections; after
// the project was removed, it goes where a new connection goes.
func TestFoundToastAfterReload(t *testing.T) {
	dir := localFixture(t, map[string]string{".env": "REDIS_URL=redis://localhost:6379/0\n"})
	a := newTestApp(t)
	old, toasts := addedToasts(t, a, dir)
	if len(toasts) != 1 {
		t.Fatalf("toasts %+v", toasts)
	}
	tt := testutil.NewTester(t, a.viewMain, 1200, 800)
	a.reloadProject(old)
	tt.Frame()
	live := a.projectByDir(dir)
	if live == nil || live == old {
		t.Fatal("the project was not reloaded")
	}
	toasts[0].run()
	tt.Frame()
	if f := a.dialogSlots.connForm.Peek(); f == nil || f.project != live {
		t.Fatalf("sheet in %v, want the reloaded project", f.project)
	}
	a.dialogSlots.connForm.Clear()
	a.dropProject(live)
	toasts[0].run()
	tt.Frame()
	if f := a.dialogSlots.connForm.Peek(); f == nil || f.project == old || f.project == live {
		t.Fatal("the sheet took a removed project")
	}
}
