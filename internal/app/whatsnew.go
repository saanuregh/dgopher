package app

import (
	"dgopher/internal/changelog"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// Changelog is CHANGELOG.md, which the main package embeds and sets
// before Run.
var Changelog string

// appVersion is the running version, "" when unknown. Run sets it to the
// bundle's; tests set their own.
var appVersion = func() string { return "" }

// whatsNewDialog is the release notes dialog, holding the notes it shows.
type whatsNewDialog struct {
	open  *ui.Signal[bool]
	notes string
}

// checkWhatsNew records the running version as seen, first opening its
// release notes when it is newer than the version that ran before. A first
// install, which had no settings file, and a downgrade show nothing; so
// does a launch whose start page offers the tour, which comes first. It
// runs after the workspaces are restored: with tabs, the start page does
// not show.
func (a *App) checkWhatsNew(firstInstall bool) {
	v := appVersion()
	notes := changelog.Section(Changelog, v)
	if v == "" || notes == "" || a.settings.LastSeenVersion == v {
		return
	}
	tourBanner := !a.settings.TourDone && a.main.tabCount() == 0
	if !firstInstall && !tourBanner &&
		(a.settings.LastSeenVersion == "" || changelog.Newer(v, a.settings.LastSeenVersion)) {
		a.dialogSlots.whatsNew.Set(&whatsNewDialog{open: ui.NewSignal(true), notes: notes})
	}
	a.settings.LastSeenVersion = v
	a.SaveSettings()
}

// openWhatsNew shows the running version's release notes, when it has any.
func (a *App) openWhatsNew() {
	if notes := changelog.Section(Changelog, appVersion()); notes != "" {
		a.dialogSlots.whatsNew.Set(&whatsNewDialog{open: ui.NewSignal(true), notes: notes})
	} else {
		a.dialogSlots.whatsNew.Clear()
	}
}

func (d *whatsNewDialog) view(_ *App) *ui.Signal[bool] {
	c := ui.Current()
	size := c.Size()
	v := appVersion()
	if d.open == nil {
		d.open = ui.NewSignal(true)
	}
	widgets.Dialog(d.open, widgets.DialogMedium, func(panel ui.Element) {
		panel.Style(s.MaxHeight(func() float32 { return min(680, size.Get().Height-60) })).Label("What's New in DGopher")
		widgets.DialogHeader(func() {
			widgets.DialogTitle("What's New in DGopher " + v).Style(s.Grow(1))
			ui.Text("Esc to close").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
		}).Style(s.Align(s.Baseline))
		ui.ScrollView().Style(s.Shrink(1)).Children(func() {
			widgets.DialogBody(func() {
				markdown.View(d.notes, &markdown.Options{WrapCode: true}).Style(s.Width(s.Fill))
			}).Style(s.Width(s.Fill))
		})
		widgets.DialogActions(func() {
			ui.Spacer()
			ui.Button("Close").OnClick(func() {
				d.open.Set(false)
			})
		})
	})
	return d.open
}

func (*whatsNewDialog) onClose(*App) {}
