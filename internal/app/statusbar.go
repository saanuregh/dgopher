package app

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/dashboard"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// statusBar is the window's edge under the work: the thin line of the
// app's work going on. What a tab runs on is in its group's own status
// bar (tabStatus).
func (a *App) statusBar(_ *window) {
	c := ui.Current()
	show := ui.NewSignal(false)
	var since, shownAt time.Time
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stop)

	var update func()
	update = func() {
		stop()
		now := c.Now()
		busy := ui.Untrack(a.busy)
		if busy {
			if since.IsZero() {
				since = now
			}
			// Once up, it stays a moment: work ending just after it showed
			// would otherwise flash it.
			if !shownAt.IsZero() {
				show.Set(true)
				return
			}
			left := widgets.ShowAfter - now.Sub(since)
			if left <= 0 {
				shownAt = now
				show.Set(true)
				return
			}
			show.Set(false)
			cancel = c.After(left, update)
			return
		}
		since = time.Time{}
		if !shownAt.IsZero() {
			left := widgets.MinShown - now.Sub(shownAt)
			if left > 0 {
				show.Set(true)
				cancel = c.After(left, update)
				return
			}
			shownAt = time.Time{}
		}
		show.Set(false)
	}
	ui.Watch(a.busy, func(_, _ bool) { update() })

	// Its top edge is the app's one sign of work going on: a thin bar,
	// moving, once work has lasted a moment, in place of the line drawn
	// there otherwise, so that nothing moves.
	ui.Show(show, func() {
		widgets.ActivityBar()
	}, func() {
		ui.Box().Style(style.Height(2), style.Background(widgets.SidebarColor()), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0))
	})
}

// tabStatus is a tab's own status bar, under it, in its group: where it
// runs, how, and its transaction; each group's describes its own tab, as
// a split shows several.
func (a *App) tabStatus(tab widgets.Tab) {
	placesKey := func() string {
		groups := byConnection(tabPlaces(tab))
		var b strings.Builder
		for _, g := range groups {
			a.TrackConn(g.conn)
			b.WriteString(g.conn.Config.ID)
			b.WriteByte(0)
			for _, d := range g.databases {
				b.WriteString(d)
				b.WriteByte(1)
			}
		}
		return b.String()
	}
	ui.DynamicOn(placesKey, func(string) {
		groups := ui.Untrack(func() []connPlaces { return byConnection(tabPlaces(tab)) })
		a.statusOf(tab, groups)
	})
}

// statusOf is a status bar of the connections of groups, and the
// transaction of tab, nil for none.
func (a *App) statusOf(tab widgets.Tab, groups []connPlaces) {
	ui.Row().Key("tab-status").Style(
		style.Height(24),
		style.Padding(0, 10),
		style.Gap(10),
		style.Align(style.Center),
		style.Overflow(style.Clip),
		style.Background(widgets.SidebarColor()),
		style.BorderColor(style.Palette.Border),
		style.BorderWidth(1, 0, 0, 0),
	).Children(func() {
		a.connectionStatus(tab, groups)
	})
}

// connectionStatus is the status bar's account of the connection of the
// tab in front, or of the several it runs on.
func (a *App) connectionStatus(tab widgets.Tab, groups []connPlaces) {
	switch len(groups) {
	case 0:
		ui.Text("No connection").Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		ui.Spacer()
		return
	case 1:
	default:
		a.connChips(tab, groups)
		ui.Spacer()
		return
	}
	g := groups[0]
	cn := g.conn
	a.connBadge(cn)
	if w := g.where(); w != "" {
		ui.Text("· "+w).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
	}
	statusText := func() string {
		a.TrackConn(cn)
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
			if s := cn.TLSState(); s != "" {
				status += ", " + s
			}
		case connection.StatusConnecting:
			status = "connecting…"
		case connection.StatusFailed:
			status = "" // the tab above says why, once
		}
		return status
	}
	ui.Show(func() bool { return statusText() != "" }, func() {
		// The first to give way as the group narrows.
		ui.Text(statusText).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1), style.MinWidth(0)).ContentTransition(ui.ContentTransition{})
	})
	ui.Show(func() bool { a.TrackConn(cn); return cn.Config.ReadOnly }, func() {
		ui.Row().Style(style.Gap(4)).Children(func() {
			ui.Icon(widgets.IconLock).Style(style.FontSize(widgets.IconSmall))
			ui.Text("read-only").Style(style.FontSize(widgets.TextSmall))
		})
	})
	ui.Show(func() bool { a.TrackConn(cn); return cn.Config.SSH.Enabled }, func() {
		ui.Text(func() string { a.TrackConn(cn); return "SSH " + cn.Config.SSH.Host }).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
	})
	ui.Spacer()
	// After the spacer, Cancel moves nothing as it comes and goes.
	cancelShown := widgets.Lasted(func() time.Time {
		since, ok := a.connectStarted(cn)
		if !ok {
			return time.Time{}
		}
		return since
	})
	ui.Show(cancelShown, func() {
		widgets.Appear(widgets.StatusButton("Cancel").Key("cancel-connect")).Tooltip("Stop connecting").OnClick(func() {
			a.CancelConnect(cn)
		})
	})
	if tb, ok := tab.(*query.Tab); ok {
		txState := func() db.TxState {
			tb.TxVersion()
			return tb.Tx
		}
		ui.DynamicOn(txState, func(st db.TxState) {
			switch st {
			case db.TxOpen:
				widgets.Appear(ui.Text("● transaction open").Key("transaction-state").Style(style.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Warning)).ContentTransition(ui.ContentTransition{}))
			case db.TxFailed:
				widgets.Appear(ui.Text("● transaction failed").Key("transaction-state").Style(style.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Danger)).ContentTransition(ui.ContentTransition{}))
			}
		})
	}
	if cn.Config.Engine.Transactions() {
		commitText := func() string {
			a.TrackConn(cn)
			if cn.Config.ManualCommit() {
				return "manual commit"
			}
			return "auto-commit"
		}
		commitTip := func() string {
			a.TrackConn(cn)
			if cn.Config.ManualCommit() {
				return "Writes open a transaction that you commit or roll back"
			}
			return ""
		}
		ui.Text(commitText).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor())).Tooltip(commitTip)
	}
}

// maxChips is how many connections the status bar shows of a tab running
// on several, problems first; a button lists the others.
const maxChips = 3

// connChips shows each connection of a tab running on several: its state,
// its environment when staging or production, its name and databases,
// which its menu acts on.
func (a *App) connChips(tab widgets.Tab, groups []connPlaces) {
	c := ui.Current()
	shown := groups[:min(maxChips, len(groups))]
	for _, g := range shown {
		g := g
		chip := ui.ButtonBase().Style(
			style.Padding(1, 4),
			style.Radius(widgets.RadiusSmall),
			style.Dynamic(func() style.Attr {
				return style.Hover(style.Background(widgets.PaletteFor(c).Hover))
			}),
		).Label(g.label()).Tooltip(func() string {
			a.TrackConn(g.conn)
			return placesTooltip([]connPlaces{g})
		})
		chip.Children(func() {
			ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
				// Staging and production keep their word, which the safety
				// model leans on; the default environment needs none.
				widgets.ConnState(g.conn, host.ConnStatus(a, g.conn))
				ui.Show(func() bool {
					a.TrackConn(g.conn)
					env := g.conn.Config.Env
					return env == db.Staging || env == db.Production
				}, func() {
					a.envBadge(g.conn)
				})
				a.connName(g.conn)
				if w := g.where(); w != "" {
					ui.Text("· "+w).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
				}
			})
		})
		chip.Menu(func(m *ui.Menu) { a.connMenu(m, tab, g) })
	}
	if rest := groups[len(shown):]; len(rest) > 0 {
		label := fmt.Sprintf("+%d more", len(rest))
		more := ui.ButtonBase().Style(style.Padding(1, 6), style.Radius(widgets.RadiusSmall)).Label(label).Tooltip(func() string {
			for _, g := range rest {
				a.TrackConn(g.conn)
			}
			return placesTooltip(rest)
		})
		more.Children(func() {
			ui.Text(label).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		})
		more.Menu(func(m *ui.Menu) {
			for _, g := range rest {
				g := g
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
		m.Item("Disconnect").OnClick(func() {
			a.askDisconnect(cn)
		})
	case connection.StatusFailed:
		m.Item("Retry").OnClick(func() {
			a.Connect(cn, nil)
		})
		m.Item("Show Error").OnClick(func() {
			a.ShowReport(a.connectionReport(cn, nil))
		})
	case connection.StatusIdle:
		m.Item("Connect").OnClick(func() {
			a.Connect(cn, nil)
		})
	}
}

// connBadge shows a connection's environment and name.
func (a *App) connBadge(cn *connection.Conn) {
	a.envBadge(cn)
	a.connName(cn)
}

// envBadge names a connection's environment in its color.
func (a *App) envBadge(cn *connection.Conn) {
	ui.Row().Style(
		style.Gap(5),
		style.Padding(1, 8),
		style.Radius(widgets.RadiusSmall),
		style.Background(func() style.Color {
			a.TrackConn(cn)
			return widgets.LabelFill(widgets.EnvironmentColor(cn.Config.Env))
		}),
	).Children(func() {
		ui.Text(func() string {
			a.TrackConn(cn)
			return cn.Config.Env.Label()
		}).Style(style.FontSize(widgets.TextMeta), style.FontWeight(style.Bold), style.TextColor(style.RGB(255, 255, 255)))
	})
}

// connName is a connection's name as the status bar shows it.
func (a *App) connName(cn *connection.Conn) {
	ui.Text(func() string {
		a.TrackConn(cn)
		return cn.Config.Name
	}).Style(style.FontSize(widgets.TextSmall), style.FontWeight(style.Bold))
}
