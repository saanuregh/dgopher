package host

import (
	"time"

	"dgopher/internal/redact"
	"dgopher/internal/ui/widgets"
)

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
