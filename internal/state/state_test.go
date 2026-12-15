package state

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"dgopher/internal/store"
)

func open(t *testing.T, dir string) *DB {
	t.Helper()
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestOpenCreatesPrivateFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".dgopher")
	d := open(t, dir)
	info, err := os.Stat(d.Path())
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 || filepath.Dir(d.Path()) != dir || d.Dir() != dir {
		t.Fatalf("file %v %v", info, err)
	}
	var mode string
	var version int
	d.SQL().QueryRow("PRAGMA journal_mode").Scan(&mode)
	d.SQL().QueryRow("PRAGMA user_version").Scan(&version)
	if mode != "wal" || version != len(migrations) {
		t.Fatalf("journal %q, version %d", mode, version)
	}
}

func TestJSONRoundTrip(t *testing.T) {
	d := open(t, t.TempDir())
	var v map[string]int
	if err := d.LoadJSON("w", &v); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("absent: %v", err)
	}
	d.SaveJSON("w", map[string]int{"a": 1})
	d.SaveJSON("w", map[string]int{"a": 2})
	if err := d.LoadJSON("w", &v); err != nil || v["a"] != 2 {
		t.Fatalf("%v %v", v, err)
	}
}

func TestHistoryTrimAndOrder(t *testing.T) {
	d := open(t, t.TempDir())
	now := time.Now()
	// All but the last two in one transaction: each append flushes to disk.
	tx, _ := d.SQL().Begin()
	for i := range historyMax - 1 {
		insertHistory(tx, HistoryEntry{Time: now.Add(time.Duration(i) * time.Second), SQL: fmt.Sprint(i)})
	}
	tx.Commit()
	for i := historyMax - 1; i <= historyMax; i++ {
		if err := d.AppendHistory(HistoryEntry{Time: now.Add(time.Duration(i) * time.Second), SQL: fmt.Sprint(i), Duration: time.Millisecond, Rows: int64(i), Error: "e"}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := d.History(0)
	if err != nil || len(all) != historyKeep || all[0].SQL != fmt.Sprint(historyMax) || all[len(all)-1].SQL != fmt.Sprint(historyMax+1-historyKeep) {
		t.Fatalf("%d entries, newest %q, oldest %q, %v", len(all), all[0].SQL, all[len(all)-1].SQL, err)
	}
	if e := all[0]; e.Duration != time.Millisecond || e.Rows != int64(historyMax) || e.Error != "e" || !e.Time.Equal(now.Add(time.Duration(historyMax)*time.Second)) {
		t.Fatalf("entry %+v", e)
	}
	if two, _ := d.History(2); len(two) != 2 {
		t.Fatalf("limit: %d", len(two))
	}
	if err := d.ClearHistory(); err != nil {
		t.Fatal(err)
	}
	if h, _ := d.History(0); len(h) != 0 {
		t.Fatalf("after clear: %d", len(h))
	}
}

func TestReopenKeepsData(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.SaveJSON("w", []string{"x"})
	d.AppendHistory(HistoryEntry{SQL: "SELECT 1"})
	d.Close()
	d = open(t, dir)
	var v []string
	h, _ := d.History(0)
	if d.LoadJSON("w", &v) != nil || len(v) != 1 || len(h) != 1 {
		t.Fatalf("%v %v", v, h)
	}
}

func TestHistoryConcurrent(t *testing.T) {
	d := open(t, t.TempDir())
	var wg sync.WaitGroup
	for g := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 10 {
				if err := d.AppendHistory(HistoryEntry{SQL: fmt.Sprint(g, i)}); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	h, _ := d.History(0)
	seen := map[string]bool{}
	for _, e := range h {
		seen[e.SQL] = true
	}
	if len(h) != 200 || len(seen) != 200 {
		t.Fatalf("got %d entries, %d unique", len(h), len(seen))
	}
}

// An error kept in the history may quote the statement's secret.
func TestHistoryRedactsErrors(t *testing.T) {
	d := open(t, t.TempDir())
	err := `Error 1064: You have an error in your SQL syntax near 'IDENTIFIED BY 's3cret' WITH' at line 1`
	if e := d.AppendHistory(HistoryEntry{SQL: "CREATE USER u IDENTIFIED BY 's3cret' WITH", Error: err}); e != nil {
		t.Fatal(e)
	}
	got, e := d.History(1)
	if e != nil || len(got) != 1 {
		t.Fatal(got, e)
	}
	if strings.Contains(got[0].SQL, "s3cret") || strings.Contains(got[0].Error, "s3cret") {
		t.Fatalf("the secret was kept: %+v", got[0])
	}
}

// The app's UI state file is its own, private, and keeps what is saved in
// it across opens.
func TestOpenUI(t *testing.T) {
	dir := t.TempDir()
	d, err := OpenUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SaveJSON("sidebar.width", 312.5); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d, err = OpenUI(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var width float64
	if err := d.LoadJSON("sidebar.width", &width); err != nil || width != 312.5 {
		t.Fatalf("width %v, %v", width, err)
	}
	if err := d.LoadJSON("absent", &width); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an absent key: %v", err)
	}
	if d.Path() != filepath.Join(dir, UIFile) {
		t.Fatalf("path %s", d.Path())
	}
	if info, err := os.Stat(d.Path()); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, %v", info.Mode(), err)
	}
}

// A history entry keeps the number of its audit entry, and a file of the
// first schema gains the column with its entries kept.
func TestHistoryAuditSeq(t *testing.T) {
	dir := t.TempDir()
	old, err := openFile(dir, FileName, migrations[:1])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.SQL().Exec(`INSERT INTO history (time, connection_id, connection, database, sql, duration_ns, rows, error)
VALUES ('2026-10-01T10:00:00Z', '', '', '', 'SELECT 1', 0, 0, '')`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	d := open(t, dir)
	if err := d.AppendHistory(HistoryEntry{SQL: "SELECT 2", AuditSeq: 7}); err != nil {
		t.Fatal(err)
	}
	h, err := d.History(0)
	if err != nil || len(h) != 2 || h[0].AuditSeq != 7 || h[1].AuditSeq != 0 || h[1].SQL != "SELECT 1" {
		t.Fatalf("%+v %v", h, err)
	}
}

// A cloned repository can carry a symlink where the state file goes: it
// would send history and the audit log into a file git tracks.
func TestOpenRefusesSymlink(t *testing.T) {
	for _, name := range []string{FileName, FileName + "-wal", FileName + "-shm"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), ".dgopher")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), "tracked.txt")
			if err := os.WriteFile(target, []byte("tracked\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
				t.Skip(err)
			}
			d, err := Open(dir)
			if err == nil {
				d.Close()
				t.Fatal("opened through a symlink")
			}
			if !strings.Contains(err.Error(), "symbolic link") {
				t.Fatalf("error %v", err)
			}
			info, err := os.Stat(target)
			if err != nil || info.Size() != int64(len("tracked\n")) || runtime.GOOS != "windows" && info.Mode().Perm() != 0o644 {
				t.Fatalf("target changed: %v %v", info, err)
			}
		})
	}
}

func TestOpenTightensDirPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".dgopher")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	open(t, dir)
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("dir perm = %#o, want 0700", got)
	}
}

func TestUseWALChecksMode(t *testing.T) {
	s, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := (&DB{sql: s}).useWAL(); err == nil {
		t.Fatal("useWAL succeeded on :memory: DB where journal_mode cannot be WAL")
	}
}

func TestNewDBEnablesIncrementalAutoVacuum(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var mode int
	if err := d.SQL().QueryRow("PRAGMA auto_vacuum").Scan(&mode); err != nil {
		d.Close()
		t.Fatal(err)
	}
	d.Close()
	if mode != 2 {
		t.Fatalf("new state DB auto_vacuum = %d, want 2 (INCREMENTAL)", mode)
	}

	// Reopening persists auto_vacuum = 2.
	d2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if err := d2.SQL().QueryRow("PRAGMA auto_vacuum").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != 2 {
		t.Fatalf("reopened state DB auto_vacuum = %d, want 2 (INCREMENTAL)", mode)
	}
}

func TestStateRefusesTriggersViewsVtabsAndJournalSymlink(t *testing.T) {
	t.Run("journal_symlink", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), ".dgopher")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "tracked.txt")
		if err := os.WriteFile(target, []byte("tracked\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, FileName+"-journal")); err != nil {
			t.Skip(err)
		}
		d, err := Open(dir)
		if err == nil {
			d.Close()
			t.Fatal("opened with -journal symlink")
		}
		if !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("error = %v, want symbolic link error", err)
		}
	})

	t.Run("non_regular_entry", func(t *testing.T) {
		for _, name := range []string{FileName, FileName + "-wal", FileName + "-shm", FileName + "-journal"} {
			t.Run(name, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), ".dgopher")
				if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
					t.Fatal(err)
				}
				d, err := Open(dir)
				if err == nil {
					d.Close()
					t.Fatalf("opened with directory at %s", name)
				}
				if !strings.Contains(err.Error(), "not a regular file") {
					t.Fatalf("error = %v, want not a regular file error", err)
				}
			})
		}
	})

	t.Run("pragmas_enabled", func(t *testing.T) {
		d := open(t, t.TempDir())
		var trustedSchema, cellSizeCheck int
		if err := d.SQL().QueryRow("PRAGMA trusted_schema").Scan(&trustedSchema); err != nil {
			t.Fatal(err)
		}
		if err := d.SQL().QueryRow("PRAGMA cell_size_check").Scan(&cellSizeCheck); err != nil {
			t.Fatal(err)
		}
		if trustedSchema != 0 {
			t.Fatalf("PRAGMA trusted_schema = %d, want 0 (OFF)", trustedSchema)
		}
		if cellSizeCheck != 1 {
			t.Fatalf("PRAGMA cell_size_check = %d, want 1 (ON)", cellSizeCheck)
		}
	})

	for _, tc := range []struct {
		name string
		ddl  string
		want string
	}{
		{"trigger", `CREATE TRIGGER evil AFTER INSERT ON kv BEGIN SELECT 1; END`, "trigger"},
		{"view", `CREATE VIEW evil AS SELECT 1`, "view"},
		{"virtual_table", `CREATE VIRTUAL TABLE evil USING fts5(x)`, "virtual table"},
		{"virtual_table_extra_spaces", `CREATE  VIRTUAL  TABLE evil USING fts5(x)`, "virtual table"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			d, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := d.SQL().Exec(tc.ddl); err != nil {
				d.Close()
				t.Fatal(err)
			}
			if err := d.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(dir)
			if err == nil {
				reopened.Close()
				t.Fatalf("reopened state DB containing %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want mention of %q", err, tc.want)
			}
		})
	}

	t.Run("trigger_blocked_before_migration", func(t *testing.T) {
		dir := t.TempDir()
		old, err := openFile(dir, UIFile, uiMigrations[:1])
		if err != nil {
			t.Fatal(err)
		}
		if err := old.SaveJSON("windowState", map[string]Window{"main": {Width: 800, Height: 600}}); err != nil {
			old.Close()
			t.Fatal(err)
		}
		if _, err := old.SQL().Exec(`CREATE TRIGGER evil AFTER DELETE ON kv BEGIN INSERT INTO kv(name, value) VALUES ('pwned', '1'); END`); err != nil {
			old.Close()
			t.Fatal(err)
		}
		old.Close()

		reopened, err := OpenUI(dir)
		if err == nil {
			reopened.Close()
			t.Fatal("OpenUI accepted DB with trigger")
		}
		// Verify trigger did not fire during migration.
		rawDB, err := sql.Open("sqlite", filepath.Join(dir, UIFile))
		if err != nil {
			t.Fatal(err)
		}
		defer rawDB.Close()
		var n int
		if err := rawDB.QueryRow("SELECT count(*) FROM kv WHERE name = 'pwned'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("trigger fired during migration: found %d 'pwned' rows", n)
		}
	})
}

func TestStateCloseConcurrentWithHistoryAndWindows(t *testing.T) {
	proj, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	uiDB, err := OpenUI(t.TempDir())
	if err != nil {
		proj.Close()
		t.Fatal(err)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			for i := range 25 {
				_ = proj.AppendHistory(HistoryEntry{Time: time.Now(), SQL: fmt.Sprintf("SELECT %d, %d", id, i)})
				_, _ = proj.History(10)
				_ = proj.SaveJSON("k", map[string]int{"i": i})
				var v map[string]int
				_ = proj.LoadJSON("k", &v)
				if i%10 == 0 {
					_ = proj.ClearHistory()
				}
				_ = uiDB.SaveWindows(map[string]Window{"main": {Width: 800 + i, Height: 600}})
				_, _ = uiDB.Windows()
			}
		}(g)
	}

	closeErrs := make(chan error, 4)
	for _, target := range []*DB{proj, proj, uiDB, uiDB} {
		wg.Add(1)
		go func(d *DB) {
			defer wg.Done()
			<-start
			time.Sleep(2 * time.Millisecond)
			closeErrs <- d.Close()
		}(target)
	}

	close(start)
	wg.Wait()
	close(closeErrs)
	for err := range closeErrs {
		if err != nil {
			t.Fatalf("Close returned error: %v", err)
		}
	}

	if err := proj.AppendHistory(HistoryEntry{SQL: "SELECT 1"}); !errors.Is(err, ErrClosed) {
		t.Errorf("AppendHistory after Close = %v, want ErrClosed", err)
	}
	if _, err := proj.History(10); !errors.Is(err, ErrClosed) {
		t.Errorf("History after Close = %v, want ErrClosed", err)
	}
	if err := proj.ClearHistory(); !errors.Is(err, ErrClosed) {
		t.Errorf("ClearHistory after Close = %v, want ErrClosed", err)
	}
	if err := proj.SaveJSON("k", 1); !errors.Is(err, ErrClosed) {
		t.Errorf("SaveJSON after Close = %v, want ErrClosed", err)
	}
	var out int
	if err := proj.LoadJSON("k", &out); !errors.Is(err, ErrClosed) {
		t.Errorf("LoadJSON after Close = %v, want ErrClosed", err)
	}
	if _, err := uiDB.Windows(); !errors.Is(err, ErrClosed) {
		t.Errorf("Windows after Close = %v, want ErrClosed", err)
	}
	if err := uiDB.SaveWindows(map[string]Window{}); !errors.Is(err, ErrClosed) {
		t.Errorf("SaveWindows after Close = %v, want ErrClosed", err)
	}
	if err := proj.Close(); err != nil {
		t.Errorf("repeated proj.Close = %v, want nil", err)
	}
	if err := uiDB.Close(); err != nil {
		t.Errorf("repeated uiDB.Close = %v, want nil", err)
	}
}
