package query

import (
	"fmt"
	"os"
	"testing"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/dataview/dataviewtest"

	"github.com/egoist/mygo/ui"
)

// fakeQueryHost is the query tab's host in tests: the data view's fake,
// with the query tab's dialogs; snippets do nothing, saves are counted.
type fakeQueryHost struct {
	*dataviewtest.FakeHost
	dialogs Dialogs
	saves   int
	// disconnects counts the editors' Disconnects.
	disconnects int
	// switched are the connections editors were asked to switch to.
	switched []string
	// opened are the query files asked for, as path@offset.
	opened []string
	// afterRun, when set, runs after each statement recorded, on the
	// goroutine that ran it.
	afterRun func(kind string)
	chatDir  string
	// extensionAsks are the extensions asked for, one list per question.
	extensionAsks [][]string
	// cloudScan is what CloudScan gives, nil for no cloud access.
	cloudScan *CloudScan
	// paths are the cloud folders listed, by URL, for any connection.
	paths map[string][]BucketPath
	// pathAsks counts the calls of BucketPaths.
	pathAsks        int
	cloudAccessFile string
	cloudAccessOn   bool
}

func (h *fakeQueryHost) RecordRun(cfg db.Config, kind, database, stmt string, rows int64, d time.Duration, err error) {
	h.FakeHost.RecordRun(cfg, kind, database, stmt, rows, d, err)
	if h.afterRun != nil {
		h.afterRun(kind)
	}
}

func (h *fakeQueryHost) RecordTyped(cfg db.Config, t audit.TypedRun) {
	h.FakeHost.RecordTyped(cfg, t)
	if h.afterRun != nil {
		h.afterRun(t.Kind)
	}
}

func newFakeQueryHost(t *testing.T) *fakeQueryHost {
	h := &fakeQueryHost{FakeHost: dataviewtest.NewFakeHost(t), chatDir: t.TempDir()}
	prev := h.Overlay
	h.Overlay = func() {
		if prev != nil {
			prev()
		}
		DialogsView(h)
	}
	return h
}

func (h *fakeQueryHost) QueryDialogs() *Dialogs { return &h.dialogs }

func (h *fakeQueryHost) AskSnippet(*Tab) {}

func (h *fakeQueryHost) Online() bool { return true }

func (h *fakeQueryHost) ChatDir() string { return h.chatDir }

func (h *fakeQueryHost) Disconnect(cn *connection.Conn) { h.disconnects++ }

func (h *fakeQueryHost) AskExtensions(cn *connection.Conn, names []string, verb string, then func()) {
	h.extensionAsks = append(h.extensionAsks, names)
}

func (h *fakeQueryHost) CloudScan(*connection.Conn) *CloudScan { return h.cloudScan }

func (h *fakeQueryHost) BucketPaths(_ *connection.Conn, folder string, _ bool) ([]BucketPath, ListingState) {
	h.pathAsks++
	if p, ok := h.paths[folder]; ok {
		return p, ListingDone
	}
	return nil, ListingNone
}

func (h *fakeQueryHost) StopBucketListing(*connection.Conn, string) {}

func (h *fakeQueryHost) StorageSigner(*connection.Conn) func(string) (string, db.Environment, bool) {
	return nil
}

func (h *fakeQueryHost) CloudAccessFile(*connection.Conn) (string, bool) {
	return h.cloudAccessFile, h.cloudAccessOn
}

func (h *fakeQueryHost) AskCloudAccess(*connection.Conn) {}

func (h *fakeQueryHost) SaveSQLFile(*Tab, bool) { h.saves++ }

func (h *fakeQueryHost) ScanQueries(*project.Project, bool) {}

func (h *fakeQueryHost) RemoveQueryFile(path string) error { return os.Remove(path) }

func (h *fakeQueryHost) SwitchConnection(q *Tab, id string) { h.switched = append(h.switched, id) }

func (h *fakeQueryHost) OpenQueryFile(path string, at int) {
	h.opened = append(h.opened, fmt.Sprint(path, "@", at))
}

// view draws the window, and the query tab's dialogs over it.
func (h *fakeQueryHost) view() {
	h.FakeHost.View()
}

// newEditor opens an editor on text, connected, as the active tab.
func newEditor(t *testing.T, h *fakeQueryHost, tt *ui.Tester, cn *connection.Conn, text string) *Tab {
	t.Helper()
	h.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	q := New(h, cn, "", "query", text)
	h.AddTab(q)
	tt.Frame()
	return q
}

// openEditor adds cfg to a new host, draws it at w×h and opens a connected editor on text.
func openEditor(t *testing.T, cfg db.Config, w, h int, text string) (*fakeQueryHost, *ui.Tester, *connection.Conn, *Tab) {
	t.Helper()
	a := newFakeQueryHost(t)
	cn := a.AddConn(cfg)
	tt := testutil.NewTester(t, a.view, float32(w), float32(h))
	return a, tt, cn, newEditor(t, a, tt, cn, text)
}

// applyEdits presses ⌘S and confirms the review of the grid's edits.
func applyEdits(t *testing.T, a *fakeQueryHost, tt *ui.Tester) {
	t.Helper()
	tt.Key(ui.Cmd, ui.KeyS)
	testutil.WaitFor(t, tt, "the review", func() bool { return a.Confirm != nil })
	r := a.Confirm
	r.Answered = true
	r.Open.Set(false)
	a.Confirm = nil
	r.OnConfirm()
}

// commitOffered reports whether the toolbar's Commit can be pressed: a
// transaction is open, and shows as one.
func commitOffered(tt *ui.Tester) bool {
	commit, ok := tt.AccessNamed("Commit")
	return ok && !commit.Disabled
}
