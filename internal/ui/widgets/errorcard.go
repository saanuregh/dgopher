package widgets

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/redact"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ErrorAction is a button beside an error, as Retry.
type ErrorAction struct {
	Label string
	Run   func()
}

// ErrorReport is an error as the user sees it.
type ErrorReport struct {
	Title   string
	Hint    string // plain-language cause, may be ""
	Detail  string // full redacted text
	Actions []ErrorAction
}

// ErrorCard draws a report: title, hint, the full text selectable under a
// Details disclosure (open when there is no hint), Copy, and the actions.
// Clicking an action runs its Run callback and then onAction (if non-nil).
func ErrorCard(r ErrorReport, open *ui.Signal[bool], copyText func(string), onAction func()) {
	ui.Column().Style(s.Gap(12)).Children(func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.Icon(IconAlert).Style(s.TextColor(s.Palette.Danger), s.FontSize(IconLarge))
			ui.Text(r.Title).Style(s.FontSize(TextTitle), s.FontWeight(s.Bold))
		})
		details := func() {
			ui.ScrollView().Style(s.MaxHeight(300)).Children(func() {
				ui.Text(r.Detail).Selectable()
			})
		}
		if r.Hint == "" {
			// Without a hint the full text is all there is to read.
			details()
		} else {
			ui.Text(r.Hint)
			ui.Collapsible("Details", open, details)
		}
		ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
			ui.Button("Copy").OnClick(func() {
				if copyText != nil {
					copyText(r.Detail)
				}
			})
			for i, a := range r.Actions {
				a := a
				var b ui.Element
				if i == len(r.Actions)-1 {
					b = ui.PrimaryButton(a.Label).Key(i)
				} else {
					b = ui.Button(a.Label).Key(i)
				}
				b.OnClick(func() {
					if a.Run != nil {
						a.Run()
					}
					if onAction != nil {
						onAction()
					}
				})
			}
		})
	})
}

// ErrorBanner draws a report in a row where the failure happened: its
// title and the first line of its hint, else of its text, with the text
// whole on hover, the report's actions, and Details, which hands the report
// to show. The text shown is redacted.
func ErrorBanner(r ErrorReport, show func(ErrorReport)) {
	r, line := bannerText(r)
	NoticeBar(s.Palette.Danger, func() {
		ui.Text(line).Style(s.Grow(1), s.Shrink(1)).Selectable().Tooltip(r.Detail)
		reportButtons(r, show, false)
	})
}

// ErrorBlock draws a report as ErrorBanner does, stacked for a narrow
// place such as a dashboard panel: the text above, the buttons under it.
func ErrorBlock(r ErrorReport, show func(ErrorReport)) {
	r, line := bannerText(r)
	ui.Column().Style(s.Padding(8, 12), s.Gap(6), s.Background(TintNotice(s.Palette.Danger))).Children(func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.Icon(IconAlert).Style(s.TextColor(s.Palette.Danger), s.FontSize(IconMedium))
			ui.Text(line).Style(s.FontSize(TextBody), s.Grow(1), s.Shrink(1)).Selectable().Tooltip(r.Detail)
		})
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() { reportButtons(r, show, true) })
	})
}

// bannerText redacts a report and gives the line a banner shows of it.
func bannerText(r ErrorReport) (ErrorReport, string) {
	r.Detail = redact.Secrets(r.Detail)
	line := r.Hint
	if line == "" {
		line = r.Detail
	}
	return r, r.Title + ": " + FirstLine(line)
}

// reportButtons draws a report's actions and Details, which hands the
// report to show; compact ones fit a short place.
func reportButtons(r ErrorReport, show func(ErrorReport), compact bool) {
	button := func(label string) ui.Element {
		b := ui.Button(label)
		if compact {
			b.Style(s.Padding(3, 10), s.FontSize(TextSmall))
		}
		return b
	}
	for i, a := range r.Actions {
		a := a
		button(a.Label).Key(i).OnClick(func() {
			if a.Run != nil {
				a.Run()
			}
		})
	}
	button("Details").OnClick(func() {
		if show != nil {
			show(r)
		}
	})
}

// ErrorReportOf is a database error's report: its text, and the hint
// db.DescribeError finds, as for a transaction that clashed.
func ErrorReportOf(title string, err error) ErrorReport {
	return ErrorReport{Title: title, Hint: db.DescribeError(err).Hint, Detail: err.Error()}
}

// ErrorText is a database error's text followed by that hint, where the
// error shows as text alone.
func ErrorText(err error) string {
	if hint := db.DescribeError(err).Hint; hint != "" {
		return err.Error() + "\n\n" + hint
	}
	return err.Error()
}

// ConnectionReport is a failed connection's report, offering to edit the
// connection and to retry; retry and edit may be nil.
func ConnectionReport(cn *connection.Conn, retry, edit func()) ErrorReport {
	r := ErrorReport{Title: "Could not connect to " + cn.Config.Name, Hint: cn.ErrKind.Hint(), Detail: cn.Err}
	if edit != nil {
		r.Actions = append(r.Actions, ErrorAction{Label: "Edit Connection", Run: edit})
	}
	if retry != nil {
		r.Actions = append(r.Actions, ErrorAction{Label: "Retry", Run: retry})
	}
	return r
}
