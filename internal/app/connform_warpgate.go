package app

import (
	"net"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// warpgateForm is the Warpgate popover: what it asks, and what Undo puts
// back after it wrote the settings.
type warpgateForm struct {
	open               bool
	host, user, target string
	undo               *warpgateUndo
}

// warpgateUndo is the form as it was before the popover wrote it.
type warpgateUndo struct {
	cfg                           db.Config
	port, tls, keepAlive, sshPort string
}

// warpgateSSHPort is Warpgate's default SSH listener
// (warpgate-common/src/config/defaults.rs at v0.32.0).
const warpgateSSHPort = 2222

// warpgateLink opens the popover from the end of the Server heading.
func (a *App) warpgateLink(c *ui.Context, f *connForm) {
	link := widgets.RowButton(c, "Warpgate…", f.warpgate.open).Padding(1, 4).Tooltip("Fill in the settings to reach the server through Warpgate")
	link.Children(func() {
		ui.Text(c, "Warpgate…").FontSize(widgets.TextSmall).TextColor(c.Theme().Accent)
	})
	if link.Clicked() {
		f.warpgate.open = true
	}
	ui.Popover(c, link, &f.warpgate.open, func() { a.warpgatePopover(c, f) })
}

// warpgatePopover asks for Warpgate's host, the user and the target, shows
// what it sets, and writes it.
func (a *App) warpgatePopover(c *ui.Context, f *connForm) {
	w := &f.warpgate
	pal := widgets.PaletteOf(c)
	engine := engineByLabel(f.engine)
	ui.Column(c).Width(410).Padding(14).Gap(10).Children(func() {
		ui.Text(c, "Warpgate").FontWeight(600)
		fieldRow(c, span(12, popoverField(c, "Warpgate host", "warpgate.example.com", &w.host)))
		fieldRow(c, span(6, popoverField(c, "Your Warpgate user", "alice", &w.user)), span(6, popoverField(c, "Target", "billing-prod", &w.target)))
		ui.Text(c, f.warpgateLine()).Font(widgets.MonoFont).FontSize(widgets.TextBody).Selectable()
		ui.Text(c, warpgateAlso(engine)).FontSize(widgets.TextSmall).TextColor(pal.Muted)
		if warn := warpgateWarning(engine); warn != "" {
			ui.Text(c, warn).FontSize(widgets.TextSmall).TextColor(c.Theme().Warning)
		}
		ui.Row(c).Gap(8).Children(func() {
			ui.Spacer(c)
			if ui.Button(c, "Cancel").Clicked() {
				w.open = false
			}
			why := widgets.When(strings.TrimSpace(w.host) == "" || strings.TrimSpace(w.user) == "" || strings.TrimSpace(w.target) == "",
				"Name Warpgate's host, your user and the target.")
			write := widgets.Unavailable(ui.PrimaryButton(c, "Write Settings"), why)
			if why == "" && widgets.Activated(c, write) {
				f.writeWarpgate()
				a.Toast("Wrote the settings to reach "+strings.TrimSpace(w.target)+" through Warpgate", "Undo", f.undoWarpgate)
			}
		})
	})
}

// warpgateUser is the user name Warpgate reads the target from: user#target
// on its database listeners, user:target on its SSH one
// (warpgate-common/src/auth/selector.rs).
func (f *connForm) warpgateUser(ssh bool) string {
	sep := "#"
	if ssh {
		sep = ":"
	}
	return strings.TrimSpace(f.warpgate.user) + sep + strings.TrimSpace(f.warpgate.target)
}

// warpgateLine is where the popover points the connection.
func (f *connForm) warpgateLine() string {
	port := engineByLabel(f.engine).WarpgatePort()
	host := strings.TrimSpace(f.warpgate.host)
	if host == "" {
		host = "warpgate.example.com"
	}
	if port == 0 {
		return "SSH " + f.warpgateUser(true) + " @ " + net.JoinHostPort(host, strconv.Itoa(warpgateSSHPort))
	}
	return f.warpgateUser(false) + " @ " + net.JoinHostPort(host, strconv.Itoa(port))
}

// warpgateAlso says what writing the settings changes besides the
// address and the user.
func warpgateAlso(e db.Engine) string {
	switch {
	case e.WarpgatePort() == 0:
		return "Turns the SSH tunnel on, to Warpgate's SSH listener. Server stays the database as the target sees it."
	case warpgatePostgres(e) && e.OffersCancelChoice():
		return "Also sets TLS to Verify, Cancel with to pg_cancel_backend, and Keep-alive to 60 s. " +
			"Leave Password empty if you sign in to Warpgate with Google: you approve each connection in your browser."
	case warpgatePostgres(e):
		return "Also sets TLS to Verify, and Keep-alive to 60 s. " +
			"Leave Password empty if you sign in to Warpgate with Google: you approve each connection in your browser."
	}
	return "Also sets TLS to Verify. Needs a Warpgate password: MySQL can't show Warpgate's approval link."
}

// warpgateWarning says what approvals cost, where Warpgate asks for them.
func warpgateWarning(e db.Engine) string {
	if !warpgatePostgres(e) {
		return ""
	}
	return "Without Warpgate's web_approval_grace_period_seconds, every new tab and every cancel waits for your approval, and a cancel then drops the connection after 5 s."
}

// warpgatePostgres reports whether e reaches Warpgate on its PostgreSQL
// listener, where it asks for approvals in the browser.
func warpgatePostgres(e db.Engine) bool { return e.WarpgatePort() == db.WarpgatePostgresPort }

// writeWarpgate writes the popover's settings.
func (f *connForm) writeWarpgate() {
	w := &f.warpgate
	w.undo = &warpgateUndo{cfg: f.cfg, port: f.port, tls: f.tls, keepAlive: f.keepAliveText, sshPort: f.sshPort}
	engine := engineByLabel(f.engine)
	host := strings.TrimSpace(w.host)
	if port := engine.WarpgatePort(); port != 0 {
		f.cfg.Host, f.port, f.cfg.User = host, strconv.Itoa(port), f.warpgateUser(false)
		f.tls = tlsLabels[db.TLSVerifyFull]
		if warpgatePostgres(engine) {
			f.keepAliveText = "60"
		}
		if engine.OffersCancelChoice() {
			f.cfg.CancelWith = db.CancelByStatement
		}
	} else {
		f.cfg.SSH.Enabled, f.cfg.SSH.Host, f.sshPort, f.cfg.SSH.User = true, host, strconv.Itoa(warpgateSSHPort), f.warpgateUser(true)
	}
	w.open = false
}

// undoWarpgate puts back what writeWarpgate changed.
func (f *connForm) undoWarpgate() {
	u := f.warpgate.undo
	if u == nil {
		return
	}
	f.cfg, f.port, f.tls, f.keepAliveText, f.sshPort = u.cfg, u.port, u.tls, u.keepAlive, u.sshPort
	f.warpgate.undo = nil
}
