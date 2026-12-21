// Package host is what every tab package needs of the app (Base), and the
// background work, notices and transaction state they share.
package host

import (
	"context"
	"errors"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/redact"
	"dgopher/internal/safety"
	"dgopher/internal/settings"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// FocusTarget is where a key asked the keyboard focus to go. The view that
// holds that place takes it via OnFocusTarget and clears the request.
type FocusTarget string

// FocusReq is a pending keyboard focus request, numbered so each request is
// distinct even when asking for the same target twice in a row.
type FocusReq struct {
	Target FocusTarget
	Seq    uint64
}

const (
	FocusNone FocusTarget = ""
	// FocusNav is the navigator's tree of connections, FocusNavFiles its
	// tree of files, and FocusNavFilter its filter box.
	FocusNav       FocusTarget = "nav"
	FocusNavFiles  FocusTarget = "nav-files"
	FocusNavFilter FocusTarget = "nav-filter"
	// FocusFilter is the front tab's filter, FocusEditor its main view, and
	// FocusResults its results.
	FocusFilter  FocusTarget = "filter"
	FocusEditor  FocusTarget = "editor"
	FocusResults FocusTarget = "results"
)

// Table tab page indices, shared by the table tab and packages that open one.
const (
	TablePageData = iota
	TablePageStructure
	TablePageDDL
	TablePageDiagram
)

// Base is what every tab needs of the app.
type Base interface {
	connection.Runner
	Settings() *settings.Settings
	SaveSettings()
	// TrackSettings subscribes the running reactive binding, memo, or Watch to
	// live settings changes and returns the current settings change version.
	TrackSettings() uint64
	// Layout is the windows' layout, which the app keeps as it changes.
	Layout() *widgets.Layout
	// ZoomPinch zooms the window from a pinch gesture.
	ZoomPinch(ev ui.Pinch)
	// ZoomScroll zooms the window from scrolling with ⌘ held, and reports
	// whether ev was a zoom gesture, which the view then leaves.
	ZoomScroll(ev ui.ScrollEvent) bool
	ShowError(title, message string)
	// ShowReport shows an error with its hint and actions.
	ShowReport(r widgets.ErrorReport)
	// Toast shows text, with a button doing run when action is set.
	Toast(text, action string, run func())
	// Notify tells of an event while DGopher is in the background, as the
	// settings choose.
	Notify(n Notice)
	WriteClipboard(text string)
	ReadClipboard() string
	// Now is the UI clock's current time.
	Now() time.Time
	// RequestFocus asks the view holding target to take keyboard focus.
	RequestFocus(target FocusTarget)
	// FocusRequest returns the pending focus request reactively.
	FocusRequest() FocusReq
	// ClearFocus clears the pending focus request when its sequence still
	// matches seq.
	ClearFocus(seq uint64)
	// TrackConn subscribes the running reactive binding, memo, or Watch to
	// live state changes on cn (status, errors, and catalog) and returns its
	// change version; returns 0 for nil or untracked connections.
	TrackConn(cn *connection.Conn) uint64
	Connect(cn *connection.Conn, then func())
	AddTab(t widgets.Tab)
	// ReplaceTab puts next in the place of old, which closes.
	ReplaceTab(old, next widgets.Tab)
	ActiveTab() widgets.Tab
	// KeysTo reports whether a tab takes the shortcuts pressed: the tab in
	// front, of the pane with the focus when two tabs show side by side.
	KeysTo(t widgets.Tab) bool
	// ActivateTab brings forward the first tab match accepts, and reports
	// whether there was one.
	ActivateTab(match func(widgets.Tab) bool) bool
	NewQueryTab(cn *connection.Conn, database, text string)
	AskConfirm(cn *connection.Conn, v safety.Verdict, title, action, preview string, onConfirm func()) *widgets.ConfirmRequest
	// AskPending asks what becomes of n changes not applied yet before
	// the rows are read again: apply them first, discard them, or cancel.
	AskPending(n int, apply, discard, cancel func())
	RecordBlocked(cn *connection.Conn, why, what string)
	Record(cfg *db.Config, e audit.Event)
	RecordRun(cfg db.Config, kind, database, stmt string, rows int64, d time.Duration, err error)
	RecordTyped(cfg db.Config, t audit.TypedRun)
	ProjectConfigs(p *project.Project) []db.Config
	// StartJob counts work on a connection as running until finish is
	// called, on any goroutine: quitting, disconnecting and deleting the
	// connection list title, which says what the work does and what
	// stopping it loses, and stop it with cancel.
	StartJob(cn *connection.Conn, title string, cancel context.CancelFunc) (finish func())
}

// AttachZoom wires pinch and ⌘-scroll zoom gestures on el to a and registers
// a's zoom handlers for the current window context.
func AttachZoom(a Base, el ui.Element) {
	widgets.RegisterWindowZoom(a.ZoomScroll, a.ZoomPinch)
	el.OnPinch(a.ZoomPinch)
	el.OnScroll(a.ZoomScroll)
}

// OnFocusTarget watches h.FocusRequest() and invokes focus when a non-zero
// request targets target. When focus returns true, OnFocusTarget clears
// that request so no other view consumes it.
func OnFocusTarget(h Base, target FocusTarget, focus func() bool) {
	ui.Watch(h.FocusRequest, func(req, _ FocusReq) {
		if req.Seq != 0 && req.Target == target && focus() {
			h.ClearFocus(req.Seq)
		}
	})
}

// SettingsVersion returns the current settings version without subscribing.
func SettingsVersion(a Base) uint64 {
	if a == nil {
		return 0
	}
	return ui.Untrack(a.TrackSettings)
}

// ConnVersion returns the current connection version without subscribing.
func ConnVersion(a Base, cn *connection.Conn) uint64 {
	if a == nil {
		return 0
	}
	return ui.Untrack(func() uint64 { return a.TrackConn(cn) })
}

// OnSettingsChange invokes fn whenever live settings differ from *synced,
// including when an unmounted view remounts after settings changed while hidden.
func OnSettingsChange(a Base, synced *uint64, fn func()) {
	ui.Watch(a.TrackSettings, func(ver, _ uint64) {
		if ver == *synced {
			return
		}
		*synced = ver
		fn()
	})
}

// ConnStatus returns a reactive getter of cn's status for widgets.ConnDot,
// widgets.ConnBadge, and widgets.ConnState.
func ConnStatus(a Base, cn *connection.Conn) func() connection.Status {
	return func() connection.Status {
		a.TrackConn(cn)
		if cn == nil {
			return connection.StatusIdle
		}
		return cn.Status
	}
}

// ConnConfig returns a reactive getter of cn's config for widgets.RunsOn,
// widgets.EnvBadge, widgets.EnvStripe, and widgets.EnvModal.
func ConnConfig(a Base, cn *connection.Conn) func() *db.Config {
	return func() *db.Config {
		a.TrackConn(cn)
		if cn == nil {
			return nil
		}
		return &cn.Config
	}
}

// FileDialog runs the system's file dialogs for a, with a panic of their
// goroutine reported as RecoverBackground reports one, and a dialog that
// did not open reported too.
func FileDialog(a interface {
	Post(func())
	ShowReport(widgets.ErrorReport)
}) widgets.FileDialog {
	return widgets.FileDialog{
		Post:     a.Post,
		Panicked: func(p any) { reportPanic(a.Post, a.ShowReport, nil, p) },
		Failed:   func(err error) { a.ShowReport(widgets.ErrorReportOf("The file dialog did not open", err)) },
	}
}

// The system's calls; tests replace them.
var (
	openPath   = mygo.Shell.OpenPath
	revealItem = mygo.Shell.RevealItem
)

// OpenPath opens path in the system's app for it, a folder in the file
// manager, and tells the user when it could not, under title.
func OpenPath(a interface{ ShowReport(widgets.ErrorReport) }, title, path string) {
	if err := openPath(path); err != nil {
		a.ShowReport(widgets.ErrorReportOf(title, err))
	}
}

// RevealItem shows the file at path selected in the system's file
// manager, off the main thread, and tells the user when it could not.
func RevealItem(a interface {
	connection.Runner
	ShowReport(widgets.ErrorReport)
}, path string) {
	a.Background(func() func() {
		if err := revealItem(path); err != nil {
			return func() { a.ShowReport(widgets.ErrorReportOf("Could not show the file in its folder", err)) }
		}
		return nil
	})
}

// CloseSession closes sess, off the main thread, and tells the user when
// its open transaction could not be rolled back first, so closing it may
// have committed it.
func CloseSession(a Base, name string, sess *db.Session) {
	if err := sess.Close(); errors.Is(err, db.ErrTxMayBeCommitted) {
		a.Post(func() {
			r := widgets.ErrorReportOf(name+": the transaction may have been committed", err)
			r.Detail = redact.Secrets(r.Detail)
			a.ShowReport(r)
		})
	}
}

// PendingRequest is a question about changes not applied yet, with what
// each answer does.
type PendingRequest struct {
	N                      int
	Apply, Discard, Cancel func()
}

// TB is what the test hosts need of a test: testing.TB's methods.
type TB interface {
	Name() string
	Helper()
	TempDir() string
	Error(args ...any)
	Fatal(args ...any)
	Cleanup(func())
}
