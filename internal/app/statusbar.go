package app

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/dashboard"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// statusBar is the window's edge under the work: the thin line of the
// app's work going on. What a tab runs on is in its group's own status
// bar (tabStatus).
func (a *App) statusBar(c *ui.Context) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	// Its top edge is the app's one sign of work going on: a thin bar,
	// moving, once work has lasted a moment, in place of the line drawn
	// there otherwise, so that nothing moves.
	busy := a.busy()
	switch {
	case !busy:
		a.busySince = time.Time{}
	case a.busySince.IsZero():
		a.busySince = time.Now()
	}
	// Once up, it stays a moment: work ending just after it showed would
	// otherwise flash it.
	show := busy && widgets.Lasted(c, a.busySince)
	switch {
	case show:
		if a.busyShown.IsZero() {
			a.busyShown = time.Now()
		}
	case !a.busyShown.IsZero():
		switch left := widgets.MinShown - time.Since(a.busyShown); {
		case busy:
			show = true // work began again while it was up: it stays
		case left > 0:
			show = true
			c.After(left)
		default:
			a.busyShown = time.Time{}
		}
	}
	if show {
		widgets.ActivityBar(c)
	} else {
		ui.Box(c).Height(2).Background(pal.Sidebar).BorderWidth(1, 0, 0, 0).BorderColor(t.Border)
	}
}

// tabStatus is a tab's own status bar, under it, in its group: where it
// runs, how, and its transaction; each group's describes its own tab, as
// a split shows several.
func (a *App) tabStatus(c *ui.Context, tab widgets.Tab) {
	a.statusOf(c, tab, byConnection(tabPlaces(tab)))
}

// statusOf is a status bar of the connections of groups, and the
// transaction of tab, nil for none.
func (a *App) statusOf(c *ui.Context, tab widgets.Tab, groups []connPlaces) {
	pal := widgets.PaletteOf(c)
	th := c.Theme()
	ui.Row(c.Key("tab-status")).Height(24).Padding(0, 10).Gap(10).AlignItems(ui.Center).Clip().
		Background(pal.Sidebar).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
		a.connectionStatus(c, tab, groups)
	})
}

// connectionStatus is the status bar's account of the connection of the
// tab in front, or of the several it runs on.
func (a *App) connectionStatus(c *ui.Context, tab widgets.Tab, groups []connPlaces) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	switch len(groups) {
	case 0:
		ui.Text(c, "No connection").FontSize(widgets.TextSmall).TextColor(pal.Muted)
		ui.Spacer(c)
		return
	case 1:
	default:
		a.connChips(c, tab, groups)
		ui.Spacer(c)
		return
	}
	g := groups[0]
	cn := g.conn
	connBadge(c, cn)
	if w := g.where(); w != "" {
		ui.Text(c, "· "+w).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine()
	}
	status := "disconnected"
	if !a.Online() && !cn.Config.Engine.IsFile() {
		status = "offline"
	}
	switch cn.Status {
	case connection.StatusConnected:
		status = cn.Config.Engine.Label()
		if cn.Version != "" {
			status += " " + widgets.FirstLine(cn.Version)
		}
		if s := tlsStateOf(cn.Store); s != "" {
			status += ", " + s
		}
	case connection.StatusConnecting:
		status = "connecting…"
	case connection.StatusFailed:
		status = "" // the tab above says why, once
	}
	if status != "" {
		// The first to give way as the group narrows.
		ui.Text(c, status).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(1).MinWidth(0).ContentTransition(ui.ContentTransition{})
	}
	if cn.Config.ReadOnly {
		ui.Row(c).Gap(4).Children(func() {
			ui.Icon(c, widgets.IconLock).FontSize(widgets.IconSmall)
			ui.Text(c, "read-only").FontSize(widgets.TextSmall)
		})
	}
	if cn.Config.SSH.Enabled {
		ui.Text(c, "SSH "+cn.Config.SSH.Host).FontSize(widgets.TextSmall).TextColor(pal.Muted)
	}
	ui.Spacer(c)
	// After the spacer, Cancel moves nothing as it comes and goes.
	if since, ok := a.connectStarted(cn); ok && widgets.Lasted(c, since) && widgets.Appear(widgets.StatusButton(c.Key("cancel-connect"), "Cancel")).Tooltip("Stop connecting").Clicked() {
		a.CancelConnect(cn)
	}
	switch tb := tab.(type) {
	case *query.Tab:
		switch tb.Tx {
		case db.TxOpen:
			widgets.Appear(ui.Text(c.Key("transaction-state"), "● transaction open").FontSize(widgets.TextSmall).TextColor(t.Warning).ContentTransition(ui.ContentTransition{}))
		case db.TxFailed:
			widgets.Appear(ui.Text(c.Key("transaction-state"), "● transaction failed").FontSize(widgets.TextSmall).TextColor(t.Danger).ContentTransition(ui.ContentTransition{}))
		}
	}
	if cn.Config.Engine.Transactions() {
		if cn.Config.ManualCommit() {
			ui.Text(c, "manual commit").FontSize(widgets.TextSmall).TextColor(pal.Muted).Tooltip("Writes open a transaction that you commit or roll back")
		} else {
			ui.Text(c, "auto-commit").FontSize(widgets.TextSmall).TextColor(pal.Muted)
		}
	}
}

// maxChips is how many connections the status bar shows of a tab running
// on several, problems first; a button lists the others.
const maxChips = 3

// connChips shows each connection of a tab running on several: its state,
// its environment when staging or production, its name and databases,
// which its menu acts on.
func (a *App) connChips(c *ui.Context, tab widgets.Tab, groups []connPlaces) {
	pal := widgets.PaletteOf(c)
	shown := groups[:min(maxChips, len(groups))]
	for _, g := range shown {
		chip := ui.ButtonBase(c).Padding(1, 4).Radius(widgets.RadiusSmall).Label(g.label()).Tooltip(placesTooltip([]connPlaces{g}))
		if chip.Hovered() {
			chip.Background(pal.Hover)
		}
		chip.Children(func() {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				// Staging and production keep their word, which the safety
				// model leans on; the default environment needs none.
				widgets.ConnState(c, g.conn)
				if env := g.conn.Config.Env; env == db.Staging || env == db.Production {
					envBadge(c, g.conn)
				}
				connName(c, g.conn)
				if w := g.where(); w != "" {
					ui.Text(c, "· "+w).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine()
				}
			})
		})
		chip.Menu(func(m *ui.Menu) { a.connMenu(m, tab, g) })
	}
	if rest := groups[len(shown):]; len(rest) > 0 {
		label := fmt.Sprintf("+%d more", len(rest))
		more := ui.ButtonBase(c).Padding(1, 6).Radius(widgets.RadiusSmall).Label(label).Tooltip(placesTooltip(rest))
		more.Children(func() { ui.Text(c, label).FontSize(widgets.TextSmall).TextColor(pal.Muted) })
		more.Menu(func(m *ui.Menu) {
			for _, g := range rest {
				m.Submenu(g.label()+" — "+connStateText(g.conn), func(m *ui.Menu) { a.connMenu(m, tab, g) })
			}
		})
	}
}

// connMenu is a status bar chip's menu: the connection's databases the tab
// runs on, with the dashboard's panels on each, then what connects or
// disconnects it.
func (a *App) connMenu(m *ui.Menu, tab widgets.Tab, g connPlaces) {
	cn := g.conn
	d, _ := tab.(*dashboard.Tab) // the status bar's own tab, whichever group has the keys
	for _, database := range g.databases {
		label := cmp.Or(database, cn.Config.Database, cn.Config.Name)
		if d != nil {
			label += " — " + strings.Join(d.PanelsOn(connection.Place{Conn: cn, Database: database}), ", ")
		}
		m.Item(label).Disabled(true)
	}
	m.Separator()
	switch cn.Status {
	case connection.StatusConnected:
		if m.Item("Disconnect").Chosen() {
			a.askDisconnect(cn)
		}
	case connection.StatusFailed:
		if m.Item("Retry").Chosen() {
			a.Connect(cn, nil)
		}
		if m.Item("Show Error").Chosen() {
			a.ShowReport(a.connectionReport(cn, nil))
		}
	case connection.StatusIdle:
		if m.Item("Connect").Chosen() {
			a.Connect(cn, nil)
		}
	}
}

// connBadge shows a connection's environment and name.
func connBadge(c *ui.Context, cn *connection.Conn) {
	envBadge(c, cn)
	connName(c, cn)
}

// envBadge names a connection's environment in its color.
func envBadge(c *ui.Context, cn *connection.Conn) {
	ui.Row(c).Gap(5).Padding(1, 8).Radius(widgets.RadiusSmall).Background(widgets.LabelFill(widgets.EnvironmentColor(cn.Config.Env))).Children(func() {
		ui.Text(c, cn.Config.Env.Label()).FontSize(widgets.TextMeta).Bold().TextColor(ui.RGB(255, 255, 255))
	})
}

// connName is a connection's name as the status bar shows it.
func connName(c *ui.Context, cn *connection.Conn) {
	ui.Text(c, cn.Config.Name).FontSize(widgets.TextSmall).Bold()
}

// tlsStateOf is whether an open connection uses TLS, as the server
// negotiated it: "TLS", "no TLS", or "" for a file.
func tlsStateOf(s db.Store) string {
	if s == nil {
		return ""
	}
	return s.TLSState()
}
