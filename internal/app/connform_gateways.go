package app

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/tsh"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// teleportForm is the tsh proxy db popover: what it asks, what Undo puts
// back after it wrote the command, and the login tsh status read for the
// command in the form.
type teleportForm struct {
	open                                            bool
	proxy, cluster, database, dbUser, dbName, local string
	freeLocal                                       int
	undo                                            *teleportUndo
	// login is tsh status's answer for loginFor, the command it was read
	// for; reading is the command being read.
	login             *tsh.Login
	loginFor, reading string
}

// teleportUndo is the form as it was before the popover wrote it.
type teleportUndo struct {
	cfg         db.Config
	runBefore   bool
	port, tls   string
	readyWithin string
}

// teleportFirstPort is where the local port offered starts looking.
const teleportFirstPort = 16432

// popoverLink is a small accent link that opens a popover, running
// onOpen once as it opens.
func popoverLink(c *ui.Context, label, tip string, open *bool, onOpen, body func()) {
	link := widgets.RowButton(c, label, *open).Padding(1, 4).Tooltip(tip)
	link.Children(func() {
		ui.Text(c, label).FontSize(widgets.TextSmall).TextColor(c.Theme().Accent)
	})
	if link.Clicked() && !*open {
		*open = true
		if onOpen != nil {
			onOpen()
		}
	}
	ui.Popover(c, link, open, body)
}

// teleportLink opens the popover from the end of the Command's label.
func (f *connForm) teleportLink(a *App, c *ui.Context) {
	popoverLink(c, "tsh proxy db…", "Fill in a Teleport tunnel, tsh proxy db --tunnel", &f.teleport.open, func() {
		f.teleport.freeLocal = freePortFrom(teleportFirstPort)
	}, func() { f.teleportPopover(a, c) })
}

// teleportPopover asks for the database to reach through Teleport, shows
// the command it makes and what else it changes, and writes it.
func (f *connForm) teleportPopover(a *App, c *ui.Context) {
	tp := &f.teleport
	pal := widgets.PaletteOf(c)
	ui.Column(c).Width(410).Padding(14).Gap(10).Children(func() {
		ui.Text(c, "tsh proxy db").FontWeight(600)
		fieldRow(c, span(6, popoverField(c, "Teleport proxy", "your tsh login's", &tp.proxy)), span(6, popoverField(c, "Cluster", "current", &tp.cluster)))
		fieldRow(c, span(6, popoverField(c, "Database", "orders-prod", &tp.database)), span(6, popoverField(c, "Database user", "app", &tp.dbUser)))
		fieldRow(c, span(8, popoverField(c, "Database name", "the user's default", &tp.dbName)),
			span(4, popoverField(c, "Local port", strconv.Itoa(f.teleportPort()), &tp.local)))
		ui.Text(c, f.teleportLine()).Font(widgets.MonoFont).FontSize(widgets.TextBody).Selectable()
		ui.Text(c, f.teleportAlso()).FontSize(widgets.TextSmall).TextColor(pal.Muted)
		if f.cfg.SSH.Enabled {
			ui.Text(c, "The SSH tunnel is on, so 127.0.0.1 would be the SSH server's, not this computer's. Turn the tunnel off.").
				FontSize(widgets.TextSmall).TextColor(c.Theme().Warning)
		}
		ui.Row(c).Gap(8).Children(func() {
			ui.Spacer(c)
			if ui.Button(c, "Cancel").Clicked() {
				tp.open = false
			}
			why := widgets.When(strings.TrimSpace(tp.database) == "" || strings.TrimSpace(tp.dbUser) == "", "Name the database and its user.")
			write := widgets.Unavailable(ui.PrimaryButton(c, "Write Command"), why)
			if why == "" && widgets.Activated(c, write) {
				f.writeTeleport()
				a.Toast("Wrote the command and set Server to 127.0.0.1:"+f.port, "Undo", f.undoTeleport)
			}
		})
	})
}

// popoverField is a labelled text input for a fieldRow span.
func popoverField(c *ui.Context, label, placeholder string, value *string) func() {
	return func() {
		ui.Field(c, label, func() { ui.TextInput(c, value).Placeholder(placeholder).Label(label) })
	}
}

// teleportPort is the local port the tunnel listens on: as typed, else
// the one free when the popover opened.
func (f *connForm) teleportPort() int {
	return typedPort(f.teleport.local, max(f.teleport.freeLocal, teleportFirstPort))
}

// teleportLine is the command the popover writes.
func (f *connForm) teleportLine() string {
	tp := f.teleport
	words := []string{"tsh", "proxy", "db", "--tunnel"}
	if p := strings.TrimSpace(tp.proxy); p != "" {
		words = append(words, "--proxy="+p)
	}
	if cl := strings.TrimSpace(tp.cluster); cl != "" {
		words = append(words, "--cluster="+cl)
	}
	words = append(words, "--port", strconv.Itoa(f.teleportPort()))
	if u := strings.TrimSpace(tp.dbUser); u != "" {
		words = append(words, "--db-user", u)
	}
	if n := strings.TrimSpace(tp.dbName); n != "" {
		words = append(words, "--db-name", n)
	}
	words = append(words, cmp.Or(strings.TrimSpace(tp.database), "orders-prod"))
	return joinCommand(words)
}

// teleportAlso says what writing the command changes besides it.
func (f *connForm) teleportAlso() string {
	at := "127.0.0.1:" + strconv.Itoa(f.teleportPort())
	return "Also sets Server to " + at + ", TLS to Off for this hop on this computer (Teleport's own is verified), clears Password " +
		"(the tunnel signs in with your Teleport certificate), Keep it running, and Ready when open to " + at + "."
}

// writeTeleport writes the popover's command, kept running and ready when
// its port opens, and points the connection at it.
func (f *connForm) writeTeleport() {
	tp := &f.teleport
	tp.undo = &teleportUndo{cfg: f.cfg, runBefore: f.runBefore, port: f.port, tls: f.tls, readyWithin: f.readyWithinText}
	local := strconv.Itoa(f.teleportPort())
	f.cfg.OnConnect.Before, f.cfg.OnConnect.KeepRunning, f.cfg.OnConnect.ReadyAt = f.teleportLine(), true, "127.0.0.1:"+local
	f.runBefore = true
	f.cfg.Host, f.port, f.cfg.User = "127.0.0.1", local, strings.TrimSpace(tp.dbUser)
	if n := strings.TrimSpace(tp.dbName); n != "" {
		f.cfg.Database = n
	}
	f.cfg.Password, f.cfg.CancelWith = "", db.CancelByRequest
	f.tls = tlsLabels[db.TLSDisable]
	tp.open = false
	f.focus = fieldBefore
}

// undoTeleport puts back what writeTeleport changed.
func (f *connForm) undoTeleport() {
	u := f.teleport.undo
	if u == nil {
		return
	}
	f.cfg, f.runBefore, f.port, f.tls, f.readyWithinText = u.cfg, u.runBefore, u.port, u.tls, u.readyWithin
	f.teleport.undo = nil
}

// teleportLoginNote is the line under Command while it is a Teleport
// tunnel: who tsh is signed in as, and until when; "" while unread or for
// another command. It reads tsh status again when the command changed.
func (f *connForm) teleportLoginNote(a *App) string {
	line := strings.TrimSpace(f.cfg.OnConnect.Before)
	c, ok := tsh.ProxyDB(line)
	tp := &f.teleport
	// Only the tsh on the PATH: a path to another, from a project file
	// not yet agreed to, is not run before the agreement.
	if !ok || !f.runBefore || len(c.Argv) == 0 || strings.TrimSuffix(c.Argv[0], ".exe") != "tsh" {
		return ""
	}
	if tp.loginFor != line && tp.reading != line {
		tp.reading = line
		a.Background(func() func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			login, err := tsh.Status(ctx, c)
			return func() {
				if tp.reading == line {
					tp.reading = ""
				}
				// A failure is not read again for this command: it says
				// nothing here, and the connect reports it.
				tp.login, tp.loginFor = nil, line
				if err == nil {
					tp.login = &login
				}
			}
		})
	}
	if tp.loginFor != line || tp.login == nil {
		return ""
	}
	return teleportLoginText(*tp.login, a.now)
}

// teleportLoginText says who tsh is signed in as, and for how long.
func teleportLoginText(l tsh.Login, now time.Time) string {
	switch l.State {
	case tsh.NotInstalled:
		return "Teleport: tsh is not installed, or not on the PATH."
	case tsh.Missing:
		return "Teleport: not signed in. Connecting offers to sign in."
	case tsh.LoginExpired:
		return "Teleport: the login expired. Connecting offers to sign in."
	}
	who := l.User
	if l.Cluster != "" {
		who += " (" + l.Cluster + ")"
	}
	left := l.ValidUntil.Sub(now)
	switch {
	case !l.ValidUntil.IsZero() && left <= 0:
		return "Teleport: the login expired. Connecting offers to sign in."
	case l.ValidUntil.IsZero():
		return "Teleport: signed in as " + who
	case left >= time.Hour:
		return fmt.Sprintf("Teleport: signed in as %s, expires in %d h", who, int(left.Hours()))
	}
	return fmt.Sprintf("Teleport: signed in as %s, expires in %d min", who, max(1, int(left.Minutes())))
}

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
func (f *connForm) warpgateLink(a *App, c *ui.Context) {
	popoverLink(c, "Warpgate…", "Fill in the settings to reach the server through Warpgate", &f.warpgate.open, nil, func() {
		f.warpgatePopover(a, c)
	})
}

// warpgatePopover asks for Warpgate's host, the user and the target, shows
// what it sets, and writes it.
func (f *connForm) warpgatePopover(a *App, c *ui.Context) {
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
