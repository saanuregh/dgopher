package app

import (
	"slices"
	"strings"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/store/storetest"
	"dgopher/internal/testutil"
	"dgopher/internal/testutil/duckhome"

	"github.com/egoist/mygo/ui"
)

// quackConn is a connection to a DuckDB server nobody runs: the test
// never gets past the extensions.
func quackConn(a *App) *connection.Conn {
	return addConn(a, db.Config{ID: "dq", Name: "analytics", Engine: db.Quack, Host: "127.0.0.1", Port: 1, Env: db.Development})
}

// A DuckDB server's connect asks for the extensions it needs before
// anything else, leaving the connection not connected, not failed, while
// it asks; Cancel fails it saying what it needs, and connecting again
// asks again; Download and Connect downloads them and connects again.
func TestConnectAsksForQuackExtensions(t *testing.T) {
	duckhome.Isolate(t)
	installs := fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := ui.NewTester(a.view, 1200, 800)
	cn := quackConn(a)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the question", func() bool { return tt.HasText(extensionTitle) })
	for _, want := range []string{"Connecting to analytics needs 2 DuckDB extensions that aren't built into DGopher.", "httpfs", "quack",
		"talks to DuckDB servers", "58 MB", "Download and Connect"} {
		if !tt.HasText(want) {
			t.Errorf("no %q in %q", want, tt.Texts())
		}
	}
	if cn.Status != connection.StatusIdle || cn.Err != "" {
		t.Fatalf("while asking: %v %q", cn.Status, cn.Err)
	}
	testutil.Snapshot(t, tt, "quack-extensions-question")

	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	if !strings.Contains(cn.Err, "needs DuckDB's httpfs and quack extensions") || installs.count() != 0 {
		t.Fatalf("after Cancel: %q, %d downloads", cn.Err, installs.count())
	}

	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "the question again", func() bool { return tt.HasText(extensionTitle) })
	if err := tt.Click("Download and Connect"); err != nil {
		t.Fatal(err)
	}
	// The fake installs nothing, so the connect asks once more.
	testutil.WaitFor(t, tt, "the download, then the connect", func() bool { return installs.count() == 2 && tt.HasText(extensionTitle) })
	if !slices.Equal(installs.installed(), []string{"httpfs", "quack"}) {
		t.Fatalf("installs %q", installs.calls)
	}
}

// A quiet reconnect, as after waking, asks nothing: the notification
// says what the connection needs.
func TestQuietReconnectNeedsExtensions(t *testing.T) {
	duckhome.Isolate(t)
	fakeInstall(t)
	a := newTestAppOn(t, storetest.MemorySecrets())
	tt := ui.NewTester(a.view, 1200, 800)
	cn := quackConn(a)
	a.connect(cn, nil, connectQuiet)
	testutil.WaitFor(t, tt, "the failure", func() bool { return cn.Status == connection.StatusFailed })
	if tt.HasText(extensionTitle) || !strings.Contains(cn.Err, "extensions") {
		t.Fatalf("a quiet reconnect asked, or said %q", cn.Err)
	}
}
