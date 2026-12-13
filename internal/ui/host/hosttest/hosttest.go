// Package hosttest holds FakeHost, a host.Base for the tab packages' tests.
package hosttest

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/safety"
	"dgopher/internal/secretcmd"
	"dgopher/internal/settings"
	"dgopher/internal/state"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// FakeHost is a host.Base for tests: a window of tabs whose errors,
// toasts, confirmations and audit records are kept to check. Connections
// open as the app opens them, without its prompts.
type FakeHost struct {
	tb       host.TB
	settings settings.Settings
	layout   widgets.Layout
	Project  *project.Project
	Conns    []*connection.Conn
	Tabs     []widgets.Tab
	active   int
	focus    host.FocusTarget
	// Zoomed is the steps the window would have zoomed by (ZoomInput).
	Zoomed    int
	zoomSteps widgets.ZoomSteps
	// Overlay, when set, draws over the active tab, under a confirmation,
	// as the dialogs of a package built on this host.
	Overlay func(c *ui.Context)

	// What the app would have shown or kept.
	Confirm *widgets.ConfirmRequest
	Pending *host.PendingRequest
	Discard func()
	Errors  []string
	// Reports are the errors shown, as Errors, with their hints and actions.
	Reports []widgets.ErrorReport
	Toasts  []string
	// JobTitles are the jobs started, in order.
	JobTitles []string
	// ToastRun is what the button of the last toast does, nil without one.
	ToastRun func()
	// Notified are the notices asked for, however long the work took.
	Notified  []host.Notice
	Clipboard string
	// ClipboardReads counts ReadClipboard calls.
	ClipboardReads int
	Queries        []string // texts of the query tabs asked for
	Events         []audit.Event
	// AfterRecord, when set, runs after each event Record keeps, on the
	// goroutine that recorded it.
	AfterRecord func(e audit.Event)

	mu    sync.Mutex
	now   time.Time
	queue []func()
	// working counts the background work going on, which settle waits for.
	working int
}

var _ host.Base = (*FakeHost)(nil)

// Connections are the connections added.
func (h *FakeHost) Connections() []*connection.Conn { return h.Conns }

// NewFakeHost returns a host with one empty project, in a folder of the
// test's.
func NewFakeHost(t host.TB) *FakeHost {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p, _, err := project.Load(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	h := &FakeHost{tb: t, settings: settings.Default(), layout: widgets.DefaultLayout(), Project: p}
	// As the app quits: the work going on and what it posts first, as it
	// may hand a tab its session, then the tabs, as their sessions hold a
	// connection of the pools, with the work their closing starts, then
	// the pools, then the project's state. On Windows, a database file
	// still open after that is reported (testutil.StillOpen).
	t.Cleanup(func() {
		h.settle()
		for _, tab := range h.Tabs {
			tab.Close()
		}
		h.settle()
		files := []string{filepath.Join(dir, project.LocalDir, state.FileName)}
		for _, cn := range h.Conns {
			if cn.Store != nil {
				cn.Store.Close()
			}
			if filepath.IsAbs(cn.Config.Database) {
				files = append(files, cn.Config.Database)
			}
		}
		p.Close()
		for _, f := range files {
			if held := testutil.StillOpen(f); held != "" {
				t.Error(held)
			}
		}
	})
	return h
}

// ProjectConns are the connections of a project.
func (h *FakeHost) ProjectConns(p *project.Project) []*connection.Conn {
	var out []*connection.Conn
	for _, cn := range h.Conns {
		if cn.Project == p {
			out = append(out, cn)
		}
	}
	return out
}

// AddConn adds a connection of the host's project, not yet connected.
func (h *FakeHost) AddConn(cfg db.Config) *connection.Conn {
	cfg.ID = h.Project.Prefix + cfg.ID
	cn := &connection.Conn{Config: cfg, Project: h.Project}
	cn.Reset()
	h.Conns = append(h.Conns, cn)
	return cn
}

// View draws the active tab and the Overlay, after the work posted since
// the last frame, as the app does.
func (h *FakeHost) View(c *ui.Context) {
	h.mu.Lock()
	h.now = c.Now()
	queue := h.queue
	h.queue = nil
	h.mu.Unlock()
	for _, fn := range queue {
		fn()
	}
	if h.active < len(h.Tabs) {
		h.Tabs[h.active].View(c)
	}
	if h.Overlay != nil {
		h.Overlay(c)
	}
	if r := h.Confirm; r != nil {
		widgets.ConfirmView(c, r)
		if !r.Open {
			if !r.Answered && r.OnCancel != nil {
				r.OnCancel()
			}
			h.Confirm = nil
		}
	}
	widgets.FinishCards(c)
}

// settleWait is how long settle waits for work that does not end, as a
// read a test left blocked: the test's end goes on without it.
const settleWait = 5 * time.Second

// settle waits for the work going on in the background and runs what it
// posted, again while that starts more: a test that ends with work going
// on, as a table's first rows being read, would otherwise leave what the
// work brings, as a session and its open file, to nobody.
func (h *FakeHost) settle() {
	for deadline := time.Now().Add(settleWait); ; time.Sleep(time.Millisecond) {
		h.mu.Lock()
		working, queue := h.working, h.queue
		h.queue = nil
		h.mu.Unlock()
		for _, fn := range queue {
			fn()
		}
		if len(queue) == 0 && (working == 0 || time.Now().After(deadline)) {
			return
		}
	}
}

func (h *FakeHost) Post(fn func()) {
	h.mu.Lock()
	h.queue = append(h.queue, fn)
	h.mu.Unlock()
}

func (h *FakeHost) Background(work func() func()) {
	h.mu.Lock()
	h.working++
	h.mu.Unlock()
	go func() {
		// Counted as done once what it brings is posted: settle then
		// finds it in the queue.
		defer func() {
			h.mu.Lock()
			h.working--
			h.mu.Unlock()
		}()
		defer host.RecoverBackground(h.Post, h.ShowReport, nil)
		if done := work(); done != nil {
			h.Post(done)
		}
	}()
}

// StartJob keeps only the job's title: nothing quits or disconnects the fake.
func (h *FakeHost) StartJob(cn *connection.Conn, title string, cancel context.CancelFunc) (finish func()) {
	h.JobTitles = append(h.JobTitles, title)
	return func() {}
}

func (h *FakeHost) Settings() *settings.Settings { return &h.settings }

func (h *FakeHost) Layout() *widgets.Layout { return &h.layout }

func (h *FakeHost) SaveSettings() {}

// ZoomInput counts the steps the gestures given it zoom by, in Zoomed.
func (h *FakeHost) ZoomInput(ev ui.InputEvent) bool {
	step, took := h.zoomSteps.Step(ev)
	h.Zoomed += step
	return took
}

func (h *FakeHost) ShowError(title, message string) {
	h.ShowReport(widgets.ErrorReport{Title: title, Detail: message})
}

func (h *FakeHost) ShowReport(r widgets.ErrorReport) {
	h.Errors = append(h.Errors, r.Title+": "+r.Detail)
	h.Reports = append(h.Reports, r)
}

func (h *FakeHost) Toast(text, action string, run func()) {
	h.Toasts = append(h.Toasts, text)
	h.ToastRun = nil
	if action != "" {
		h.ToastRun = run
	}
}

func (h *FakeHost) Notify(n host.Notice) { h.Notified = append(h.Notified, n) }

func (h *FakeHost) WriteClipboard(text string) { h.Clipboard = text }

func (h *FakeHost) ReadClipboard() string {
	h.ClipboardReads++
	return h.Clipboard
}

func (h *FakeHost) Now() time.Time {
	h.mu.Lock()
	now := h.now
	h.mu.Unlock()
	if !now.IsZero() {
		return now
	}
	return time.Now()
}

func (h *FakeHost) FocusWant() *host.FocusTarget { return &h.focus }

// Connect opens the connection as the app does, without its prompts.
func (h *FakeHost) Connect(cn *connection.Conn, then func()) { h.connect(cn, then, true) }

// ConnectInline is Connect without the error alert, as the app's.
func (h *FakeHost) ConnectInline(cn *connection.Conn, then func()) { h.connect(cn, then, false) }

func (h *FakeHost) connect(cn *connection.Conn, then func(), alert bool) {
	switch cn.Status {
	case connection.StatusConnected:
		if then != nil {
			then()
		}
		return
	case connection.StatusConnecting:
		if then != nil {
			cn.Waiters = append(cn.Waiters, then)
		}
		return
	}
	if then != nil {
		cn.Waiters = append(cn.Waiters, then)
	}
	cn.Status = connection.StatusConnecting
	cfg := cn.Config
	h.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		store, err := db.OpenStore(ctx, cfg, nil)
		return func() {
			if err != nil {
				cn.Fail(err)
				cn.Waiters = nil
				if alert {
					h.ShowReport(widgets.ErrorReportOf("Could not connect to "+cfg.Name, err))
				}
				return
			}
			cn.Reset()
			cn.Status, cn.Store = connection.StatusConnected, store
			if cn.DB() != nil {
				connection.LoadSchemas(h, cn, "", nil)
			}
			waiters := cn.Waiters
			cn.Waiters = nil
			for _, w := range waiters {
				w()
			}
		}
	})
}

func (h *FakeHost) AddTab(t widgets.Tab) {
	h.Tabs = append(h.Tabs, t)
	h.active = len(h.Tabs) - 1
}

func (h *FakeHost) ReplaceTab(old, next widgets.Tab) {
	if i := slices.Index(h.Tabs, old); i >= 0 {
		h.Tabs[i] = next
		old.Close()
	}
}

func (h *FakeHost) KeysTo(t widgets.Tab) bool { return t == h.ActiveTab() }

func (h *FakeHost) ActiveTab() widgets.Tab {
	if h.active < len(h.Tabs) {
		return h.Tabs[h.active]
	}
	return nil
}

func (h *FakeHost) ActivateTab(match func(widgets.Tab) bool) bool {
	for i, t := range h.Tabs {
		if match(t) {
			h.active = i
			return true
		}
	}
	return false
}

func (h *FakeHost) NewQueryTab(cn *connection.Conn, database, text string) {
	h.Queries = append(h.Queries, text)
}

func (h *FakeHost) AskConfirm(cn *connection.Conn, v safety.Verdict, title, action, preview string, onConfirm func()) *widgets.ConfirmRequest {
	h.Confirm = &widgets.ConfirmRequest{Open: true, Conn: cn, Title: title, Reasons: v.Reasons, Preview: preview,
		TypeName: v.TypeName, TypeWhat: v.TypeWhat, Action: action, OnConfirm: onConfirm}
	return h.Confirm
}

// AskDiscard is the Redis tab's, whose tests use this host too.
func (h *FakeHost) AskDiscard(title, reason, action string, onDiscard func()) { h.Discard = onDiscard }

func (h *FakeHost) AskPending(n int, apply, discard, cancel func()) {
	h.Pending = &host.PendingRequest{N: n, Apply: apply, Discard: discard, Cancel: cancel}
}

func (h *FakeHost) RecordBlocked(cn *connection.Conn, why, what string) {
	h.mu.Lock()
	h.Events = append(h.Events, audit.Event{Kind: audit.KindBlocked, Statement: what, Detail: why})
	h.mu.Unlock()
}

// Record writes the error, and who wrote the statement, as the app's does.
func (h *FakeHost) Record(cfg *db.Config, e audit.Event) {
	if e.Err != nil && e.Error == "" {
		e.Error = secretcmd.AuditText(e.Err)
	}
	h.mu.Lock()
	h.Events = append(h.Events, e.WithOrigin())
	after := h.AfterRecord
	h.mu.Unlock()
	if after != nil {
		after(e)
	}
}

// RecordedEvents returns a snapshot of the audit events recorded so far.
func (h *FakeHost) RecordedEvents() []audit.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.Events)
}

func (h *FakeHost) RecordRun(cfg db.Config, kind, database, stmt string, rows int64, d time.Duration, err error) {
	h.Record(&cfg, audit.Event{Kind: kind, Statement: stmt, Rows: rows, Err: err})
}

func (h *FakeHost) RecordTyped(cfg db.Config, t audit.TypedRun) { h.Record(&cfg, t.Event()) }

// ConnByID finds a connection of the host by its ID, as the app does.
func (h *FakeHost) ConnByID(id string) *connection.Conn {
	for _, cn := range h.Conns {
		if cn.Config.ID == id {
			return cn
		}
	}
	return nil
}

func (h *FakeHost) ProjectConfigs(p *project.Project) []db.Config {
	var out []db.Config
	for _, cn := range h.Conns {
		if cn.Project == p {
			out = append(out, cn.Config)
		}
	}
	return out
}

// FakeTableTab is a placeholder table tab returned by FakeHost.NewTableTab
// for packages that open or replace table tabs without importing dataview.
type FakeTableTab struct {
	Conn     *connection.Conn
	Database string
	Object   db.Object
	Page     int
}

func (t *FakeTableTab) Title() string                { return t.Object.Name }
func (t *FakeTableTab) Connection() *connection.Conn { return t.Conn }
func (t *FakeTableTab) CloseReason() string          { return "" }
func (t *FakeTableTab) Close()                       {}
func (t *FakeTableTab) View(c *ui.Context)           { ui.Text(c, t.Object.Name) }

// OpenTable connects cn and adds a FakeTableTab, for packages whose tests
// use this host without dataview.
func (h *FakeHost) OpenTable(cn *connection.Conn, database string, obj db.Object, page int) {
	h.Connect(cn, func() { h.AddTab(h.NewTableTab(cn, database, obj, page)) })
}

// NewTableTab returns a FakeTableTab for cn and obj.
func (h *FakeHost) NewTableTab(cn *connection.Conn, database string, obj db.Object, page int) widgets.Tab {
	return &FakeTableTab{Conn: cn, Database: database, Object: obj, Page: page}
}
