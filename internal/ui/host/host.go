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

	"github.com/egoist/mygo/ui"
)

// FocusTarget is where a key asked the keyboard focus to go. The view that
// holds that place takes it, and sets it back to FocusNone once it has it.
type FocusTarget string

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
	// Layout is the windows' layout, which the app keeps as it changes.
	Layout() *widgets.Layout
	// ZoomInput gives the app input over a view that takes its own, as
	// an editor or a grid: a pinch, or scrolling with ⌘ held, zooms the
	// window. It reports whether ev was one, which the view then leaves.
	ZoomInput(ev ui.InputEvent) bool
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
	// Now is the time the current frame started.
	Now() time.Time
	// FocusWant is where a key asked the keyboard focus to go; the view
	// holding that place takes it and clears it.
	FocusWant() *FocusTarget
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
	Helper()
	TempDir() string
	Error(args ...any)
	Fatal(args ...any)
	Cleanup(func())
}
