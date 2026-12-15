package host

import (
	"context"
	"fmt"
	"log"
	"os"
	"runtime/debug"

	"dgopher/internal/connection"
	"dgopher/internal/redact"
	"dgopher/internal/ui/widgets"
)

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
			if !returned && reset != nil {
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

// Go runs fn in a goroutine with RecoverBackground deferred, so a panic
// is logged and shown to the user rather than ending the app.
func Go(post func(func()), show func(widgets.ErrorReport), fn func()) {
	go func() {
		defer RecoverBackground(post, show, nil)
		fn()
	}()
}

// RecoverBackground, deferred by the goroutine running background work,
// keeps a panic of the work from ending the app: it logs the panic, its
// secrets hidden, with its stack, and, when post and show are set, has
// show tell the user, through post, the panic's full text and stack under
// Details; then reset, when post and reset are set, runs through post, to
// end what showed the work running.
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
	if post == nil {
		return
	}
	if show != nil {
		post(func() {
			show(widgets.ErrorReport{
				Title: "Something went wrong",
				Hint: "A background task stopped on an internal error: " + widgets.OneLine(widgets.FirstLine(text), 300) +
					". The app kept running; the task may be incomplete.",
				Detail: text + "\n\n" + string(stack),
			})
		})
	}
	if reset != nil {
		post(reset)
	}
}
