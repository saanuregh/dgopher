package dataview

import (
	"dgopher/internal/connection"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// sqlDialog shows generated SQL to copy or open in an editor.
type sqlDialog struct {
	open     *ui.Signal[bool]
	title    string
	text     string
	conn     *connection.Conn
	database string
}

func showSQL(a Host, title, text string, cn *connection.Conn, database string) {
	a.Dialogs().sqlShown.set(&sqlDialog{open: ui.NewSignal(true), title: title, text: text, conn: cn, database: database})
}

func sqlDialogView(a Host, d *sqlDialog) {
	c := ui.Current()
	widgets.Modal(d.open, widgets.DialogLarge, func() {
		ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle(d.title)
			ui.ScrollView().Style(s.MaxHeight(420), s.Radius(widgets.RadiusLarge), s.Background(widgets.EditorBgColor())).Children(func() {
				ui.Text(d.text).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), s.Padding(widgets.Pad(widgets.SpaceMD))).Selectable()
			})
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Justify(s.End)).Children(func() {
				ui.Button("Copy").OnClick(func() {
					a.WriteClipboard(d.text)
					c.Toast("Copied")
				})
				ui.Button("Close").OnClick(func() {
					d.open.Set(false)
				})
				widgets.OnConfirm(ui.PrimaryButton("Open in Editor"), func() {
					d.open.Set(false)
					a.NewQueryTab(d.conn, d.database, d.text+"\n")
				})
			})
		})
	})
}
