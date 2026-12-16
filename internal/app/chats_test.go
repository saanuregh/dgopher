package app

import (
	"os"
	"path/filepath"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/store"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/chat/chattest"
	"dgopher/internal/ui/query"
)

// The AI chat key with no editor in front opens one on the connection in
// front, with its chat; with an editor in front, it is that editor's.
func TestToggleChatOpensEditor(t *testing.T) {
	a := newTestApp(t)
	chattest.FakeAgent(t)
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.viewMain, 1300, 800)
	tt.Frame()
	a.toggleChat()
	tt.Frame()
	q, ok := a.ActiveTab().(*query.Tab)
	if !ok || q.Conn != cn || !q.ChatOpen() {
		t.Fatalf("active tab %T", a.ActiveTab())
	}
	testutil.WaitFor(t, tt, "the chat", func() bool { return testutil.HasTextContaining(tt, "about this editor") })
	a.toggleChat() // the chat has the keys: it hides
	a.toggleChat()
	tt.Frame()
	if a.focusedWindow().tabs().Len() != 1 {
		t.Fatalf("%d tabs", a.focusedWindow().tabs().Len())
	}
}

// An editor's chat comes back after a restart, open as it was, to
// continue its session.
func TestChatKeptAcrossRestart(t *testing.T) {
	chattest.FakeAgent(t)
	cfgDir := t.TempDir()
	st, _ := store.Open(cfgDir, storetest.MemorySecrets())
	a := startApp(t, st)
	projDir := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(projDir, 0o755)
	p, err := a.addProject(projDir)
	if err != nil {
		t.Fatal(err)
	}
	cn := addConn(a, db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: writeSQL(t, "x.sqlite", "")})
	a.saveProject(p)
	tt := testutil.NewTester(t, a.viewMain, 1300, 800)
	connectNow(t, a, tt, cn)
	a.toggleChat()
	q := a.ActiveTab().(*query.Tab)
	q.Chat().Send("hi")
	testutil.WaitFor(t, tt, "the session", func() bool { return q.Chat().SessionID() != "" && !q.Chat().Busy() })
	_, session, _ := q.ChatState()
	if session == "" {
		t.Fatal("no session")
	}
	a.saveWorkspace(true)

	st2, _ := store.Open(cfgDir, storetest.MemorySecrets())
	b := startApp(t, st2)
	r, ok := b.main.tabs().Active().(*query.Tab)
	if !ok {
		t.Fatalf("restored %T", b.main.tabs().Active())
	}
	if provider, s, open := r.ChatState(); provider != "claude" || s != session || !open {
		t.Fatalf("chat %q %q %v", provider, s, open)
	}
}
