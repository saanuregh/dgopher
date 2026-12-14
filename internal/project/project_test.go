package project

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"dgopher/internal/audit"
	"dgopher/internal/cloudstorage"
	"dgopher/internal/db"
)

// Save writes connections without secrets and without the app's ID
// prefix, Load reads them back, and a file changed by someone else is not
// overwritten.
func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p, _, err := Load(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	cfg := db.Config{ID: p.Prefix + "pg", Name: "Shop", Engine: db.Postgres, Host: "localhost", Password: "hunter2"}
	cfg.SSH.Password, cfg.SSH.KeyPassphrase = "ssh-secret", "key-secret"
	if err := p.Save([]db.Config{cfg}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, File))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"hunter2", "ssh-secret", "key-secret", p.Prefix} {
		if strings.Contains(string(data), secret) {
			t.Errorf("%s holds %q:\n%s", File, secret, data)
		}
	}
	again, pc, err := Load(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
	if len(pc.Connections) != 1 || pc.Connections[0].ID != "pg" || pc.Connections[0].Host != "localhost" {
		t.Fatalf("read back %+v", pc.Connections)
	}
	if err := os.WriteFile(filepath.Join(dir, File), append(data, ' '), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.Save([]db.Config{cfg}); !errors.Is(err, errChanged) {
		t.Errorf("saving over a changed file: %v", err)
	}
}

func TestHeaderConnection(t *testing.T) {
	for text, want := range map[string]string{
		"-- connection: billing-prod\n\nSELECT 1": "billing-prod",
		"\n\n  --connection:local\n":              "local",
		"SELECT 1\n\n\n\n\n-- connection: late":   "",
		"-- connection:\nSELECT 1":                "",
	} {
		if got := HeaderConnection(text); got != want {
			t.Errorf("HeaderConnection(%q) = %q, want %q", text, got, want)
		}
	}
}

// HeaderAt finds the connection being typed in a header line, and only
// there.
func TestHeaderAt(t *testing.T) {
	text := "-- connection: bil\nSELECT 'é' -- connection: x"
	if start, typed, ok := HeaderAt(text, 18); !ok || start != 15 || typed != "bil" {
		t.Errorf("in the header: %d %q %v", start, typed, ok)
	}
	if _, typed, ok := HeaderAt("-- connection: ", 15); !ok || typed != "" {
		t.Errorf("after the colon: %q %v", typed, ok)
	}
	if _, _, ok := HeaderAt(text, 16); ok {
		t.Error("the caret inside the name completes it")
	}
	if _, _, ok := HeaderAt(text, len(text)); ok {
		t.Error("a comment after a statement is a header")
	}
	if _, _, ok := HeaderAt("\n\n\n\n\n-- connection: b", 22); ok {
		t.Error("a header below the fifth line")
	}
	// Offsets count bytes, past names of several bytes and bytes that are
	// not UTF-8.
	for _, name := range []string{"é日", "a\xffb"} {
		head := "-- é\n-- connection: " + name
		if start, typed, ok := HeaderAt(head+"\nSELECT 1", len(head)); !ok || start != len(head)-len(name) || typed != name {
			t.Errorf("%q: %d %q %v, want %d", name, start, typed, ok, len(head)-len(name))
		}
	}
}

// MoveJSON moves a shared file to its new name as it is written there,
// unless it changed since it was read or the name is taken.
func TestMoveJSON(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	was, err := SaveJSON(from, nil, map[string]string{"name": "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := MoveJSON(from, to, []byte("{}\n"), map[string]string{"name": "b"}); !errors.Is(err, ErrChanged) {
		t.Fatalf("moved a file changed since: %v", err)
	}
	if err := os.WriteFile(to, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if data, err := MoveJSON(from, to, was, map[string]string{"name": "b"}); data != nil || err == nil {
		t.Fatalf("moved onto a file there: %v", err)
	}
	os.Remove(to)
	data, err := MoveJSON(from, to, was, map[string]string{"name": "b"})
	if err != nil || !strings.Contains(string(data), `"b"`) {
		t.Fatalf("move: %v %s", err, data)
	}
	if _, err := os.Stat(from); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the old file stayed")
	}
	if disk, _ := os.ReadFile(to); string(disk) != string(data) {
		t.Fatalf("the new file holds %s", disk)
	}
}

// A committed .dgopher/.gitignore that ignores nothing is put back to
// ignoring everything; a .dgopher that is a symlink is refused.
func TestGitignoreRewritten(t *testing.T) {
	dir := t.TempDir()
	created, _, err := Load(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	created.Close()
	ignore := filepath.Join(dir, LocalDir, ".gitignore")
	os.WriteFile(ignore, nil, 0o644)
	p, _, err := Load(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
	if b, _ := os.ReadFile(ignore); string(b) != "*\n" {
		t.Fatalf(".gitignore %q", b)
	}

	linked := t.TempDir()
	first, _, err := Load(linked, true)
	if err != nil {
		t.Fatal(err)
	}
	first.Close()
	os.RemoveAll(filepath.Join(linked, LocalDir))
	target := t.TempDir()
	os.Symlink(target, filepath.Join(linked, LocalDir))
	if p, _, err := Load(linked, false); err == nil {
		p.Close()
		t.Fatal("a symlinked .dgopher was opened")
	}
	if entries, _ := os.ReadDir(target); len(entries) != 0 {
		t.Fatalf("wrote through the symlink: %v", entries)
	}
}

func TestContains(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "p")
	os.MkdirAll(filepath.Join(dir, "q"), 0o755)
	os.Symlink(root, filepath.Join(dir, "out"))
	os.Symlink(filepath.Join(dir, "q"), filepath.Join(dir, "in"))
	cases := map[string]bool{
		"q/a.sql": true, filepath.Join(dir, "q", "new.sql"): true, "in/a.sql": true, "a/b/c.sql": true,
		"../x": false, filepath.Join(root, "x"): false, "out/x": false, "q/../../x": false, "~/x": false, "": false,
		".git/config": false, ".dgopher/x": false, "q/.git": true, ".GIT/config": false,
	}
	if runtime.GOOS != "windows" { // not absolute there: a file in the project's volume
		cases["/etc/passwd"] = false
	}
	for path, want := range cases {
		if got := Contains(dir, path); got != want {
			t.Errorf("Contains(%q) = %v", path, got)
		}
	}
}

// The header names the view a file opens in, after its connection's line,
// and only the script's view leaves no line.
func TestHeaderView(t *testing.T) {
	for _, c := range []struct{ in, notebook string }{
		{"-- connection: lite\n\nSELECT 1;\n", "-- connection: lite\n-- view: notebook\n\nSELECT 1;\n"},
		{"SELECT 1;\n", "-- view: notebook\n\nSELECT 1;\n"},
		{"-- connection: lite\n-- view: script\n\nSELECT 1;\n", "-- connection: lite\n-- view: notebook\n\nSELECT 1;\n"},
		{"", "-- view: notebook\n\n"},
	} {
		got := SetHeaderView(c.in, true)
		if got != c.notebook || HeaderView(got) != NotebookView {
			t.Fatalf("%q: %q", c.in, got)
		}
		if back := SetHeaderView(got, false); HeaderView(back) != "" || strings.Contains(back, "view:") {
			t.Fatalf("back from %q: %q", got, back)
		}
		if rest := got[HeaderEnd(got):]; strings.Contains(rest, "--") {
			t.Fatalf("%q: the header ends before %q", got, rest)
		}
	}
	if back := SetHeaderView("-- view: notebook\n\nSELECT 1;\n", false); back != "SELECT 1;\n" {
		t.Fatalf("back: %q", back)
	}
	// A comment of the user's that only starts like it stays as it is.
	user := "-- connection: lite\n-- view: monthly_revenue\n\nSELECT 1;\n"
	if got := SetHeaderView(user, true); got != "-- connection: lite\n-- view: notebook\n-- view: monthly_revenue\n\nSELECT 1;\n" || SetHeaderView(got, false) != user {
		t.Fatalf("the user's comment changed: %q", got)
	}
	if HeaderView("SELECT 1;\n-- view: notebook\n") != NotebookView {
		t.Fatal("a view line among the first lines is the header's")
	}
}

// Storage credentials are saved with their fields, sorted by ID, and
// never their secret; a file without them saves as it was.
func TestStorageCredentialsRoundTripWithoutSecret(t *testing.T) {
	dir := t.TempDir()
	p, _, err := Load(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	cfg := db.Config{ID: p.Prefix + "pg", Name: "Shop", Engine: db.Postgres, Host: "localhost"}
	if err := p.Save([]db.Config{cfg}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, File))
	again, _, err := Load(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.Save([]db.Config{cfg}); err != nil {
		t.Fatal(err)
	}
	again.Close()
	if after, _ := os.ReadFile(filepath.Join(dir, File)); string(after) != string(before) || strings.Contains(string(after), "storage") {
		t.Fatalf("a file without credentials changed on save:\n%s\nwas\n%s", after, before)
	}

	const secret = "wJalrXUtnFEMI-secret"
	p.StorageCredentials = []cloudstorage.Credential{
		{ID: "lake", Name: "Lake", Kind: cloudstorage.S3, Scope: "s3://lake/", Env: db.Production, SignIn: cloudstorage.Keys, Region: "eu-west-1", KeyID: "AKIA1", Secret: secret},
		{ID: "archive", Name: "Archive", Kind: cloudstorage.S3, Scope: "s3://archive/", SignIn: cloudstorage.AWSChain, Profile: "ops"},
	}
	if err := p.Save([]db.Config{cfg}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, File))
	if strings.Contains(string(data), secret) {
		t.Fatalf("%s holds the secret:\n%s", File, data)
	}
	if !strings.Contains(string(data), `"storageCredentials"`) || strings.Index(string(data), `"archive"`) > strings.Index(string(data), `"lake"`) {
		t.Fatalf("credentials not saved sorted by ID:\n%s", data)
	}
	loaded, pc, err := Load(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer loaded.Close()
	want := []cloudstorage.Credential{p.StorageCredentials[1], p.StorageCredentials[0]}
	want[1].Secret = ""
	if !reflect.DeepEqual(loaded.StorageCredentials, want) || !reflect.DeepEqual(pc.StorageCredentials, want) {
		t.Fatalf("read back %+v, want %+v", loaded.StorageCredentials, want)
	}
	if p.StorageCredentials[0].Secret != secret {
		t.Error("saving cleared the secret the project holds in memory")
	}
}

func TestLoadRefusesSymlinkedQueriesOutsideProject(t *testing.T) {
	outside := t.TempDir()

	t.Run("direct symlink outside", func(t *testing.T) {
		dir := t.TempDir()
		p, _, err := Load(dir, true)
		if err != nil {
			t.Fatal(err)
		}
		p.Close()
		if err := os.RemoveAll(filepath.Join(dir, "queries")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "queries")); err != nil {
			t.Skip(err)
		}
		if p, _, err := Load(dir, false); err == nil {
			p.Close()
			t.Fatal("Load accepted a queries symlink pointing outside the project")
		} else if !strings.Contains(err.Error(), "outside the project") {
			t.Errorf("unexpected error: %v", err)
		}
	})

	t.Run("nested symlink outside", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, File), []byte(`{"queries":"sub/q","connections":[]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "sub")); err != nil {
			t.Skip(err)
		}
		if p, _, err := Load(dir, false); err == nil {
			p.Close()
			t.Fatal("Load accepted a nested symlink pointing outside the project")
		} else if !strings.Contains(err.Error(), "outside the project") {
			t.Errorf("unexpected error: %v", err)
		}
	})

	t.Run("symlink inside project allowed", func(t *testing.T) {
		dir := t.TempDir()
		p, _, err := Load(dir, true)
		if err != nil {
			t.Fatal(err)
		}
		p.Close()
		realDir := filepath.Join(dir, "real-queries")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(dir, "queries")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, filepath.Join(dir, "queries")); err != nil {
			t.Skip(err)
		}
		loaded, _, err := Load(dir, false)
		if err != nil {
			t.Fatalf("Load rejected symlink inside project: %v", err)
		}
		loaded.Close()
	})
}

func TestLoadGitignorePermissions(t *testing.T) {
	dir := t.TempDir()
	p, _, err := Load(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	p.Close()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(filepath.Join(dir, LocalDir, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf(".gitignore perm = %#o, want 0600", got)
	}
}

func TestCloseReturnsAuditFlushError(t *testing.T) {
	dir := t.TempDir()
	p, _, err := Load(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Local.SQL().Exec("CREATE TRIGGER no_writes BEFORE INSERT ON audit BEGIN SELECT RAISE(FAIL, 'disk full'); END"); err != nil {
		t.Fatal(err)
	}
	p.Audit.Traffic(func() audit.Event { return audit.Event{Statement: "SELECT 1"} })
	if err := p.Close(); err == nil {
		t.Fatal("Close returned nil error when Audit.Flush failed")
	}
}

// Project listing, loading, shared JSON helpers and bookmarks refuse
// symlinks and non-local paths that escape the project root while keeping
// normal files and folders working.
func TestProjectListAndLoadRejectExternalSymlinks(t *testing.T) {
	outside := t.TempDir()
	outsideSQL := filepath.Join(outside, "secret.sql")
	if err := os.WriteFile(outsideSQL, []byte("SELECT 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideJSON := filepath.Join(outside, "secret.json")
	if err := os.WriteFile(outsideJSON, []byte(`{"connections":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("List rejects symlinked root", func(t *testing.T) {
		dir := t.TempDir()
		link := filepath.Join(dir, "queries")
		if err := os.Symlink(outside, link); err != nil {
			t.Skip(err)
		}
		l, err := List(link, ".sql")
		if err == nil || len(l.Files) != 0 {
			t.Fatalf("List on symlinked root = (%+v, %v), want error and no files", l, err)
		}
	})

	t.Run("List skips symlinked files and directories", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "ok.sql"), []byte("SELECT 1;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "sub", "nested.sql"), []byte("SELECT 2;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideSQL, filepath.Join(root, "evil.sql")); err != nil {
			t.Skip(err)
		}
		if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
			t.Fatal(err)
		}
		l, err := List(root, ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(l.Files, []string{"ok.sql", "sub/nested.sql"}) {
			t.Errorf("List files = %q, want [ok.sql sub/nested.sql]", l.Files)
		}
		if !reflect.DeepEqual(l.Folders, []string{"sub"}) {
			t.Errorf("List folders = %q, want [sub]", l.Folders)
		}
	})

	t.Run("ListFiles rejects symlinked folder outside project", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(dir, "dashboards")); err != nil {
			t.Skip(err)
		}
		files, err := ListFiles(&Project{Dir: dir}, "dashboards")
		if err == nil || len(files) != 0 {
			t.Fatalf("ListFiles on symlinked folder = (%q, %v), want error and no files", files, err)
		}
	})

	t.Run("Load rejects symlinked dgopher.json", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Symlink(outsideJSON, filepath.Join(dir, File)); err != nil {
			t.Skip(err)
		}
		if p, _, err := Load(dir, false); err == nil {
			p.Close()
			t.Fatal("Load accepted symlinked dgopher.json")
		}
		if p, _, err := Load(dir, true); err == nil {
			p.Close()
			t.Fatal("Load(create=true) accepted symlinked dgopher.json")
		}
	})

	t.Run("LoadJSON and SaveShared reject symlinks", func(t *testing.T) {
		dir := t.TempDir()
		link := filepath.Join(dir, "link.json")
		if err := os.Symlink(outsideJSON, link); err != nil {
			t.Skip(err)
		}
		if _, _, err := LoadJSON(link, func(*map[string]any) error { return nil }); err == nil {
			t.Fatal("LoadJSON accepted symlink")
		}
		if err := SaveShared(link, nil, []byte(`{"x":1}`)); err == nil {
			t.Fatal("SaveShared accepted symlink")
		}
		danglingTarget := filepath.Join(outside, "created-via-symlink.json")
		dangling := filepath.Join(dir, "dangling.json")
		if err := os.Symlink(danglingTarget, dangling); err != nil {
			t.Fatal(err)
		}
		if err := SaveShared(dangling, nil, []byte(`{"x":1}`)); err == nil {
			t.Fatal("SaveShared accepted dangling symlink")
		}
		if _, err := os.Stat(danglingTarget); !os.IsNotExist(err) {
			t.Fatalf("SaveShared created target through dangling symlink: %v", err)
		}
	})

	t.Run("LoadBookmarks rejects non-local paths and symlinked bookmarks.json", func(t *testing.T) {
		dir := t.TempDir()
		p := &Project{Dir: dir}
		bpath := filepath.Join(dir, BookmarksFile)
		for _, bad := range []string{
			`{"bookmarks":[{"name":"up","file":"../secret.sql"}]}`,
			`{"bookmarks":[{"name":"nested","file":"queries/../../secret.sql"}]}`,
			`{"bookmarks":[{"name":"abs","file":"/etc/passwd"}]}`,
			`{"bookmarks":[{"name":"home","file":"~/secret.sql"}]}`,
		} {
			if err := os.WriteFile(bpath, []byte(bad), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, _, err := LoadBookmarks(p); err == nil {
				t.Errorf("LoadBookmarks accepted %s", bad)
			}
		}
		os.Remove(bpath)
		outsideBookmarks := filepath.Join(outside, "bookmarks.json")
		if err := os.WriteFile(outsideBookmarks, []byte(`{"bookmarks":[{"name":"ok","file":"queries/a.sql"}]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideBookmarks, bpath); err != nil {
			t.Skip(err)
		}
		if _, _, err := LoadBookmarks(p); err == nil {
			t.Fatal("LoadBookmarks accepted symlinked bookmarks.json")
		}
	})
}
