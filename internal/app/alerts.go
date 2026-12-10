package app

import (
	"slices"

	"dgopher/internal/redact"
	"dgopher/internal/ui/widgets"
)

type alertRequest struct {
	open   bool
	report widgets.ErrorReport
	// details is whether the report's full text is shown under its hint.
	details bool
}

func (a *App) ShowError(title, message string) {
	a.ShowReport(widgets.ErrorReport{Title: title, Detail: message})
}

// ShowReport shows an error, after those shown before it; one already
// waiting with the same title and text is not shown twice. The one shown
// does not count: its own action, as Retry, may raise it again.
func (a *App) ShowReport(r widgets.ErrorReport) {
	r.Detail = redact.Secrets(r.Detail)
	if a.showAlert(r) {
		a.noteReport(r)
	}
}

// showAlert queues r's dialog, unless the same one already waits, and
// reports whether it did.
func (a *App) showAlert(r widgets.ErrorReport) bool {
	if len(a.alerts) > 1 && slices.ContainsFunc(a.alerts[1:], func(al *alertRequest) bool {
		return al.report.Title == r.Title && al.report.Detail == r.Detail
	}) {
		return false
	}
	a.alerts = append(a.alerts, &alertRequest{open: true, report: r})
	return true
}

// noteReport records an error report in the notifications.
func (a *App) noteReport(r widgets.ErrorReport) {
	a.note(notification{isError: true, title: r.Title, hint: r.Hint, detail: redact.Secrets(r.Detail), actions: r.Actions})
}

// frontAlert is the error shown, nil when there is none.
func (a *App) frontAlert() *alertRequest {
	if len(a.alerts) == 0 {
		return nil
	}
	return a.alerts[0]
}
