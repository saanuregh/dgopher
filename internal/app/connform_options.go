package app

import (
	"fmt"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// optionsPage holds how the app behaves with the connection: when it
// connects, commits, and gives up on idle transactions and slow
// statements.
func optionsPage(c *ui.Context, f *connForm, engine db.Engine) {
	pal := widgets.PaletteOf(c)
	ui.Field(c, "Auto-connect", func() {
		ui.Checkbox(c, &f.cfg.AutoConnect, "Connect as DGopher starts, and when its editors are shown")
	}).Description("Off, the connection opens when you open it, or run a statement in one of its editors.")
	if engine.Transactions() {
		ui.Field(c, "Commit", func() {
			ui.Select(c, &f.commit, commitLabels).Label("Commit mode")
		})
		ui.Field(c, "Idle transactions", func() {
			ui.Row(c).Gap(8).Children(func() {
				if !f.idleNever {
					ui.NumberInput(c, &f.idleMin, 0, 1440, 5).Label("Minutes")
					ui.Text(c, "minutes").TextColor(pal.Muted)
				}
				ui.Checkbox(c, &f.idleNever, "Never roll back")
			})
		}).Description(fmt.Sprintf("A transaction left idle this long is rolled back, after a warning you can cancel. 0 takes the environment's default: %d minutes on %s.",
			int(connection.DefaultIdleTx(db.Environments()[f.env]).Minutes()), db.Environments()[f.env].Label()))
	}
	if !engine.IsFile() {
		ui.Field(c, "Idle connection", func() {
			ui.Row(c).Gap(8).Children(func() {
				if !f.idleConnNever {
					ui.NumberInput(c, &f.idleConnMin, 0, 1440, 5).Label("Minutes")
					ui.Text(c, "minutes").TextColor(pal.Muted)
				}
				ui.Checkbox(c, &f.idleConnNever, "Never disconnect")
			})
		}).Description(fmt.Sprintf("A connection unused this long disconnects; its editors stay, and connect it again when you run. 0 takes the environment's default: %s on %s.",
			idleSpan(connection.DefaultIdleConnection(db.Environments()[f.env])), db.Environments()[f.env].Label()))
	}
	if engine.IsSQL() && !engine.IsFile() {
		ui.Field(c, "Keep-alive", func() {
			ui.Row(c).Gap(8).Children(func() {
				ui.NumberInput(c, &f.keepAlive, 0, 86400, 30).Label("Seconds")
				ui.Text(c, "seconds, 0 for off").TextColor(pal.Muted)
			})
		}).Description("Pings each idle tab's connection this often, so that firewalls and proxies do not drop it. Pings do not count as use for the idle limits.")
	}
	if engine.IsSQL() {
		ui.Field(c, "Statement timeout", func() {
			ui.Row(c).Gap(8).Children(func() {
				ui.NumberInput(c, &f.timeout, 0, 86400, 30).Label("Seconds")
				ui.Text(c, "seconds, 0 for none").TextColor(pal.Muted)
			})
		})
	}
}
