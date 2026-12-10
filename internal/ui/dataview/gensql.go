package dataview

import (
	"dgopher/internal/connection"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// sqlDialog shows generated SQL to copy or open in an editor.
type sqlDialog struct {
	open     bool
	title    string
	text     string
	conn     *connection.Conn
	database string
}

func showSQL(a Host, title, text string, cn *connection.Conn, database string) {
	a.Dialogs().sqlShown = &sqlDialog{open: true, title: title, text: text, conn: cn, database: database}
}

func sqlDialogView(a Host, c *ui.Context) {
	d := a.Dialogs().sqlShown
	pal := widgets.PaletteOf(c)
	widgets.Modal(c, &d.open, widgets.DialogLarge, func() {
		ui.Column(c).Gap(12).Children(func() {
			widgets.DialogTitle(c, d.title)
			ui.Scroll(c).MaxHeight(420).Radius(widgets.RadiusLarge).Background(pal.EditorBg).Children(func() {
				ui.Text(c, d.text).Font(widgets.MonoFont).FontSize(widgets.TextBody).Padding(12).Selectable()
			})
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, "Copy").Clicked() {
					a.WriteClipboard(d.text)
					c.Toast("Copied")
				}
				if ui.Button(c, "Close").Clicked() {
					d.open = false
				}
				if widgets.Activated(c, ui.PrimaryButton(c, "Open in Editor")) {
					d.open = false
					a.NewQueryTab(d.conn, d.database, d.text+"\n")
				}
			})
		})
	})
	dropClosed(&a.Dialogs().sqlShown, d, d.open)
}
