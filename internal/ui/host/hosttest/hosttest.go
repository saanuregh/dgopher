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
	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/safety"
	"dgopher/internal/secretcmd"
	"dgopher/internal/settings"
	"dgopher/internal/state"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FakeHost is a host.Base for tests: a window of tabs whose errors,
// toasts, confirmations and audit records are kept to check. Connections
// open as the app opens them, without its prompts.
type FakeHost struct {
	tb          host.TB
	settings    settings.Settings
	settingsVer *ui.Signal[uint64]
	layout      *widgets.Layout
	Project     *project.Project
	Conns       []*connection.Conn
	Tabs        []widgets.Tab
	active      int
	activeTab   *ui.Signal[widgets.Tab]
	focusWant   *ui.Signal[host.FocusReq]
	focusSeq    uint64
	connVer     map[*connection.Conn]*ui.Signal[uint64]
	// Zoomed is the steps the window would have zoomed by (ZoomPinch/ZoomScroll).
	Zoomed    int
	zoomSteps widgets.ZoomSteps
	// Overlay, when set, mounts over the active tab, under a confirmation,
	// as the dialogs of a package built on this host.
	Overlay func()

	// What the app would have shown or kept.
	Confirm    *widgets.ConfirmRequest
	confirmSig *ui.Signal[*widgets.ConfirmRequest]
	Pending    *host.PendingRequest
	Discard    func()
	Errors     []string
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

	mu sync.Mutex

	queueMu sync.Mutex
	ctx     *ui.Context
	wakeCtx *ui.Context
	waking  bool
	queue   []func()
	// working counts the background work going on, which settle waits for.
	working int
}

var _ host.Base = (*FakeHost)(nil)

// Connections are the connections added.
func (h *FakeHost) Connections() []*connection.Conn { return h.Conns }

// NewFakeHost returns a host with one empty project, in a folder of the
// test's. It takes a turn on MyGo's reactive graph before creating signals
// so LIFO cleanup runs tester assertions and close before settle.
func NewFakeHost(t host.TB) *FakeHost {
	t.Helper()
	ui.TakeTurn(t)
	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p, _, err := project.Load(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	h := &FakeHost{
		tb:          t,
		settings:    settings.Default(),
		settingsVer: ui.NewSignal[uint64](0),
		layout:      widgets.NewLayout(widgets.DefaultLayout()),
		Project:     p,
		activeTab:   ui.NewSignal[widgets.Tab](nil),
		focusWant:   ui.NewSignal(host.FocusReq{}),
		connVer:     map[*connection.Conn]*ui.Signal[uint64]{},
		confirmSig:  ui.NewSignal[*widgets.ConfirmRequest](nil),
	}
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
		widgets.SetEditorFontSize(settings.Default().EditorFont)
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
	h.ensureConnSig(cn)
	h.Conns = append(h.Conns, cn)
	return cn
}

func (h *FakeHost) ensureConnSig(cn *connection.Conn) *ui.Signal[uint64] {
	sig, ok := h.connVer[cn]
	if !ok {
		sig = ui.NewSignal[uint64](0)
		h.connVer[cn] = sig
		prev := cn.OnChange
		cn.OnChange = func() {
			if prev != nil {
				prev()
			}
			sig.Set(sig.Peek() + 1)
		}
	}
	return sig
}

// View mounts the fake window: attaches the UI context for Post/Now/focus,
// flushes pre-mount queued posts via c.Post, attaches keymap dispatch and
// hover cards, and shows the active tab, Overlay, and confirmation dialog.
func (h *FakeHost) View() {
	c := ui.Current()
	h.queueMu.Lock()
	h.ctx = c
	h.wakeCtx = c
	needWake := len(h.queue) > 0 && !h.waking
	if needWake {
		h.waking = true
	}
	h.queueMu.Unlock()
	if needWake {
		c.Post(h.drainMain)
	}
	ui.OnCleanup(func() {
		h.queueMu.Lock()
		if h.ctx == c {
			h.ctx = nil
		}
		if h.wakeCtx == c {
			h.wakeCtx = nil
			h.waking = false
		}
		h.queueMu.Unlock()
	})

	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill))
	keymap.AttachWindow(root)
	host.AttachZoom(h, root)
	root.Children(func() {
		ui.DynamicOn(h.activeTab.Get, func(tab widgets.Tab) {
			if tab != nil {
				tab.View()
			}
		})
		if h.Overlay != nil {
			h.Overlay()
		}
		ui.DynamicOn(h.confirmSig.Get, func(r *widgets.ConfirmRequest) {
			if r == nil {
				return
			}
			widgets.ConfirmView(r)
			ui.Watch(r.Open.Get, func(open, _ bool) {
				if !open {
					if !r.Answered && r.OnCancel != nil {
						r.OnCancel()
					}
					if h.Confirm == r {
						h.Confirm = nil
					}
					if h.confirmSig.Peek() == r {
						h.confirmSig.Set(nil)
					}
				}
			})
		})
		widgets.HoverCardHost()
	})
}

func (h *FakeHost) drainMain() {
	for {
		h.queueMu.Lock()
		if len(h.queue) == 0 {
			h.waking = false
			h.queueMu.Unlock()
			return
		}
		batch := h.queue
		h.queue = nil
		h.queueMu.Unlock()
		for _, fn := range batch {
			fn()
		}
	}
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
		h.queueMu.Lock()
		working, queue := h.working, h.queue
		h.queue = nil
		h.queueMu.Unlock()
		for _, fn := range queue {
			fn()
		}
		if len(queue) == 0 && (working == 0 || time.Now().After(deadline)) {
			return
		}
	}
}

func (h *FakeHost) Post(fn func()) {
	h.queueMu.Lock()
	h.queue = append(h.queue, fn)
	var c *ui.Context
	if !h.waking && h.wakeCtx != nil {
		h.waking = true
		c = h.wakeCtx
	}
	h.queueMu.Unlock()
	if c != nil {
		c.Post(h.drainMain)
	}
}

func (h *FakeHost) Background(work func() func()) {
	h.queueMu.Lock()
	h.working++
	h.queueMu.Unlock()
	go func() {
		// Counted as done once what it brings is posted: settle then
		// finds it in the queue.
		defer func() {
			h.queueMu.Lock()
			h.working--
			h.queueMu.Unlock()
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

func (h *FakeHost) Layout() *widgets.Layout { return h.layout }

func (h *FakeHost) SaveSettings() { h.NotifySettingsChanged() }

func (h *FakeHost) TrackSettings() uint64 { return h.settingsVer.Get() }

// NotifySettingsChanged wakes reactive TrackSettings subscribers.
func (h *FakeHost) NotifySettingsChanged() {
	widgets.SetEditorFontSize(h.settings.EditorFont)
	h.settingsVer.Set(h.settingsVer.Peek() + 1)
}

// ZoomPinch counts the steps the pinch gesture zooms by, in Zoomed.
func (h *FakeHost) ZoomPinch(ev ui.Pinch) {
	h.Zoomed += h.zoomSteps.Pinch(ev)
}

// ZoomScroll counts the steps a ⌘-scroll gesture zooms by, in Zoomed, and
// reports whether ev was a zoom gesture.
func (h *FakeHost) ZoomScroll(ev ui.ScrollEvent) bool {
	step, took := h.zoomSteps.Scroll(ev)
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
	h.queueMu.Lock()
	c := h.ctx
	h.queueMu.Unlock()
	if c != nil {
		return c.Now()
	}
	return time.Now()
}

func (h *FakeHost) RequestFocus(target host.FocusTarget) {
	h.focusSeq++
	seq := h.focusSeq
	h.focusWant.Set(host.FocusReq{Target: target, Seq: seq})
	h.queueMu.Lock()
	c := h.ctx
	h.queueMu.Unlock()
	if c != nil {
		c.Post(func() { h.ClearFocus(seq) })
	}
}

func (h *FakeHost) FocusRequest() host.FocusReq { return h.focusWant.Get() }

func (h *FakeHost) ClearFocus(seq uint64) {
	if cur := h.focusWant.Peek(); cur.Seq == seq {
		h.focusWant.Set(host.FocusReq{})
	}
}

func (h *FakeHost) TrackConn(cn *connection.Conn) uint64 {
	if cn == nil {
		return 0
	}
	return h.ensureConnSig(cn).Get()
}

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
	cn.Changed()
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
			cn.Changed()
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
	h.activeTab.Set(t)
}

func (h *FakeHost) ReplaceTab(old, next widgets.Tab) {
	if i := slices.Index(h.Tabs, old); i >= 0 {
		h.Tabs[i] = next
		if i == h.active {
			h.activeTab.Set(next)
		}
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
			h.activeTab.Set(t)
			return true
		}
	}
	return false
}

func (h *FakeHost) NewQueryTab(cn *connection.Conn, database, text string) {
	h.Queries = append(h.Queries, text)
}

func (h *FakeHost) AskConfirm(cn *connection.Conn, v safety.Verdict, title, action, preview string, onConfirm func()) *widgets.ConfirmRequest {
	r := &widgets.ConfirmRequest{
		Open:      ui.NewSignal(true),
		Typed:     ui.NewSignal(""),
		Conn:      cn,
		Title:     title,
		Reasons:   v.Reasons,
		Preview:   preview,
		TypeName:  v.TypeName,
		TypeWhat:  v.TypeWhat,
		Action:    action,
		OnConfirm: onConfirm,
	}
	h.Confirm = r
	h.confirmSig.Set(r)
	return r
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
func (t *FakeTableTab) View()                        { ui.Text(t.Object.Name) }

// OpenTable connects cn and adds a FakeTableTab, for packages whose tests
// use this host without dataview.
func (h *FakeHost) OpenTable(cn *connection.Conn, database string, obj db.Object, page int) {
	h.Connect(cn, func() { h.AddTab(h.NewTableTab(cn, database, obj, page)) })
}

// NewTableTab returns a FakeTableTab for cn and obj.
func (h *FakeHost) NewTableTab(cn *connection.Conn, database string, obj db.Object, page int) widgets.Tab {
	return &FakeTableTab{Conn: cn, Database: database, Object: obj, Page: page}
}
