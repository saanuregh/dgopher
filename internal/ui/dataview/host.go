package dataview

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime/debug"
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

// Host is what the data view needs of the app.
type Host interface {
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
	FocusWant() *string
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
	OpenTable(cn *connection.Conn, database string, obj db.Object, page int)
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
	Dialogs() *Dialogs
	// StartJob counts work on a connection as running until finish is
	// called, on any goroutine: quitting, disconnecting and deleting the
	// connection list title, which says what the work does and what
	// stopping it loses, and stop it with cancel.
	StartJob(cn *connection.Conn, title string, cancel context.CancelFunc) (finish func())
}

// JobHost is what RunJob needs of the app.
type JobHost interface {
	connection.Runner
	StartJob(cn *connection.Conn, title string, cancel context.CancelFunc) (finish func())
}

// RunJob runs work as h.Background does, as a job of cn (StartJob) until
// work returns. When work stops on a panic, stopped runs on the UI thread
// in place of what work returns, to end what showed the work running.
func RunJob(h JobHost, cn *connection.Conn, title string, cancel context.CancelFunc, stopped func(), work func() func()) {
	finish := h.StartJob(cn, title, cancel)
	BackgroundResetOnPanic(h, stopped, func() func() {
		defer finish()
		return work()
	})
}

// BackgroundResetOnPanic runs work as h.Background does; when work stops
// on a panic, reset is posted to the UI thread, ahead of the error
// h.Background posts, to end what showed the work running.
func BackgroundResetOnPanic(h connection.Runner, reset func(), work func() func()) {
	h.Background(func() func() {
		returned := false
		defer func() {
			if !returned {
				h.Post(reset)
			}
		}()
		apply := work()
		returned = true
		return apply
	})
}

// panicLog writes background panics to stderr past the standard logger,
// whose lines the app also lists: the user is shown the panic already.
var panicLog = log.New(os.Stderr, "", log.LstdFlags)

// RecoverBackground, deferred by the goroutine running background work,
// keeps a panic of the work from ending the app: it logs the panic, its
// secrets hidden, with its stack, and has show tell the user, through
// post, the panic's full text and stack under Details; then reset, when
// set, runs through post, to end what showed the work running.
func RecoverBackground(post func(func()), show func(widgets.ErrorReport), reset func()) {
	if p := recover(); p != nil {
		reportPanic(post, show, reset, p)
	}
}

// reportPanic is RecoverBackground's report of the recovered panic p.
func reportPanic(post func(func()), show func(widgets.ErrorReport), reset func(), p any) {
	text := redact.Secrets(fmt.Sprint(p))
	stack := debug.Stack()
	panicLog.Printf("background task: panic: %s\n%s", text, stack)
	post(func() {
		show(widgets.ErrorReport{
			Title: "Something went wrong",
			Hint: "A background task stopped on an internal error: " + widgets.OneLine(widgets.FirstLine(text), 300) +
				". The app kept running; the task may be incomplete.",
			Detail: text + "\n\n" + string(stack),
		})
	})
	if reset != nil {
		post(reset)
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

// CloseSession closes sess, off the main thread, and tells the user when
// its open transaction could not be rolled back first, so closing it may
// have committed it.
func CloseSession(a Host, name string, sess *db.Session) {
	if err := sess.Close(); errors.Is(err, db.ErrTxMayBeCommitted) {
		a.Post(func() {
			r := widgets.ErrorReportOf(name+": the transaction may have been committed", err)
			r.Detail = redact.Secrets(r.Detail)
			a.ShowReport(r)
		})
	}
}

// Notice is an event told by a system notification, a sound or both,
// while DGopher is in the background.
type Notice struct {
	// AtRisk tells at once, as the "When work is at risk" setting says.
	// Otherwise the notice is the end of long work begun at Started, told
	// as "When long work ends" says once it took the seconds set.
	AtRisk  bool
	Started time.Time
	Title   string
	Body    string
	// Tab is the tab the event is of: the notice is told unless that tab's
	// window has the focus, and a click brings the tab forward. Nil for
	// app-wide work, told unless a window of the app has the focus.
	Tab widgets.Tab
	// ID replaces a notification still shown with the same ID, as a
	// warning by what came of it; "" gives each its own.
	ID string
	// Show runs on the UI thread after a click has brought the window
	// forward, when set.
	Show func()
}

// NoticeBody is the body of a notice of work on conn begun at started:
// the tab, the connection and how long it took, then detail and the first
// line of errText, each on its own line when not empty.
func NoticeBody(tab, conn string, started time.Time, detail, errText string) string {
	body := tab + " on " + conn + " · " + widgets.FormatDuration(time.Since(started))
	if detail != "" {
		body += "\n" + detail
	}
	if errText != "" {
		body += "\n" + NoticeError(errText)
	}
	return body
}

// NoticeError is the first line of an error's text, without its secrets,
// as a notice shows it.
func NoticeError(text string) string { return redact.Secrets(widgets.FirstLine(text)) }
