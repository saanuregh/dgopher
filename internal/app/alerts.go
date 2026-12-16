package app

import (
	"slices"

	"dgopher/internal/redact"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

type alertRequest struct {
	open   *ui.Signal[bool]
	report widgets.ErrorReport
	// details is whether the report's full text is shown under its hint.
	details *ui.Signal[bool]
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
	a.alerts = append(a.alerts, &alertRequest{
		open:    ui.NewSignal(true),
		report:  r,
		details: ui.NewSignal(false),
	})
	a.alertsVer.Set(a.alertsVer.Peek() + 1)
	return true
}

func (a *App) removeAlert(al *alertRequest) {
	before := len(a.alerts)
	a.alerts = slices.DeleteFunc(a.alerts, func(x *alertRequest) bool { return x == al })
	if len(a.alerts) != before {
		a.alertsVer.Set(a.alertsVer.Peek() + 1)
	}
}

func (a *App) clearAlerts() {
	if len(a.alerts) == 0 {
		return
	}
	a.alerts = nil
	a.alertsVer.Set(a.alertsVer.Peek() + 1)
}

// noteReport records an error report in the notifications.
func (a *App) noteReport(r widgets.ErrorReport) {
	a.note(notification{isError: true, title: r.Title, hint: r.Hint, detail: redact.Secrets(r.Detail), actions: r.Actions})
}

// frontAlert is the error shown, nil when there is none.
func (a *App) frontAlert() *alertRequest {
	_ = a.alertsVer.Get()
	if len(a.alerts) == 0 {
		return nil
	}
	return a.alerts[0]
}

func (a *App) alertCount() int {
	_ = a.alertsVer.Get()
	return len(a.alerts)
}
