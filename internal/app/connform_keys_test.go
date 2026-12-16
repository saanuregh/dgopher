package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
)

// The sheet's keys work from anywhere in it, and nothing behind it takes
// them: the test and its stop, Save, the field of a failure, and the
// search box.
func TestSheetKeys(t *testing.T) {
	t.Parallel()
	a := newTestApp(t)
	file := filepath.Join(t.TempDir(), "shop.sqlite")
	if err := db.CreateFile(context.Background(), db.SQLite, file); err != nil {
		t.Fatal(err)
	}
	lite := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:", Env: db.Development})
	tt := testutil.NewTester(t, a.viewMain, 1200, 840)
	q := newAppEditor(t, a, tt, lite, "SELECT 1")
	q.Path = writeSQL(t, "behind.sql", "-- as on disk")
	w := a.focusedWindow()
	tabs := w.tabs().Len()
	a.openConnForm(nil)
	tt.Frame()
	tt.Advance(time.Second)
	f := a.dialogSlots.connForm.Peek()
	f.chooseEngine("SQLite")
	f.cfg.Name, f.cfg.Database, f.focus = "shop", file, fieldDatabase
	f.sync()
	f.bumpFocus()
	tt.Frame()
	if !tt.HasText(testKey.Label()) || !tt.HasText("test") {
		t.Fatalf("the footer has no test key: %q", tt.Texts())
	}
	testutil.Snapshot(t, tt, "connection-sheet")

	tt.Key(testKey.Mods, testKey.Key)
	tt.Frame()
	testutil.WaitFor(t, tt, "the test", func() bool { return !f.testing })
	if !f.passed() || w.tabs().Len() != tabs {
		t.Fatalf("the test key: passed %v, tabs %d, want %d", f.passed(), w.tabs().Len(), tabs)
	}

	f.chooseEngine("PostgreSQL")
	f.cfg.Name, f.cfg.Host, f.port, f.envChosen = "hang", "127.0.0.1", strconv.Itoa(listenAndHold(t)), true
	f.tls = tlsLabels[db.TLSDisable]
	f.sync()
	tt.Frame()
	tt.Key(testKey.Mods, testKey.Key)
	tt.Frame()
	if !f.testing {
		t.Fatal("the test key did not start a test")
	}
	tt.Key(testKey.Mods, testKey.Key)
	tt.Frame()
	if f.testing || !f.testStopped {
		t.Fatal("the test key again did not stop it")
	}

	failTest(f, fmt.Errorf("dial: %w", syscall.ECONNREFUSED))
	tt.Frame()
	tt.Key(showFieldKey.Mods, showFieldKey.Key)
	tt.Frame()
	if !tt.Focused("Host") || f.errField != fieldHost {
		t.Fatalf("F6: field %d", f.errField)
	}

	tt.Key(searchKey.Mods, searchKey.Key)
	tt.Frame()
	if !tt.Focused("Search, or paste a URL") {
		t.Fatal("the search key did not reach the box")
	}

	f.chooseEngine("SQLite")
	f.cfg.Name, f.cfg.Database = "shop", file
	f.sync()
	tt.Frame()
	tt.Key(saveKey.Mods, saveKey.Key)
	tt.Frame()
	if len(a.conns) != 2 || a.dialogSlots.connForm.Peek() != nil {
		t.Fatalf("the save key: %d connections, sheet open %v", len(a.conns), a.dialogSlots.connForm.Peek() != nil)
	}
	if data, _ := os.ReadFile(q.Path); string(data) != "-- as on disk" || w.tabs().Len() != tabs {
		t.Fatalf("the editor behind took a key: %q, %d tabs", data, w.tabs().Len())
	}
}

// The welcome page has one way to a new connection, which says it takes
// a server, a file or a pasted URL.
func TestWelcomeHasOneConnectionCard(t *testing.T) {
	t.Parallel()
	a := newBareApp(t)
	tt := testutil.NewTester(t, a.viewMain, 1200, 760)
	tt.Frame()
	testutil.Snapshot(t, tt, "welcome")
	if !tt.HasText("A server, a file, or a pasted URL") || tt.HasText("Paste a URL") || !tt.HasText("Try the sample") || !tt.HasText("Add a project folder") {
		t.Fatalf("welcome: %q", tt.Texts())
	}
	a = newTestApp(t)
	tt = testutil.NewTester(t, a.viewMain, 1200, 760)
	tt.Frame()
	if tt.HasText("Paste a URL…") || !tt.HasText("New Connection…") {
		t.Fatalf("home: %q", tt.Texts())
	}
}
