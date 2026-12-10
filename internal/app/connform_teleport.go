package app

import (
	"cmp"
	"context"
	"fmt"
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

// teleportLink opens the popover from the end of the Command's label.
func (a *App) teleportLink(c *ui.Context, f *connForm) {
	link := widgets.RowButton(c, "tsh proxy db…", f.teleport.open).Padding(1, 4).Tooltip("Fill in a Teleport tunnel, tsh proxy db --tunnel")
	link.Children(func() {
		ui.Text(c, "tsh proxy db…").FontSize(widgets.TextSmall).TextColor(c.Theme().Accent)
	})
	if link.Clicked() && !f.teleport.open {
		f.teleport.open = true
		f.teleport.freeLocal = freePortFrom(teleportFirstPort)
	}
	ui.Popover(c, link, &f.teleport.open, func() { a.teleportPopover(c, f) })
}

// teleportPopover asks for the database to reach through Teleport, shows
// the command it makes and what else it changes, and writes it.
func (a *App) teleportPopover(c *ui.Context, f *connForm) {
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
	for i, w := range words {
		if strings.ContainsAny(w, " \t'\"\\$") {
			// As the command's words split again (secretcmd.Split).
			words[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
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
func (a *App) teleportLoginNote(f *connForm) string {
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
