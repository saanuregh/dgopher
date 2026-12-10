package app

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/redact"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// welcome is the start page: for a project with connections, what there
// is to open (home); before that, how to begin.
func (a *App) welcome(c *ui.Context) {
	if len(a.conns) > 0 {
		a.home(c)
		return
	}
	pal := widgets.PaletteOf(c)
	t := c.Theme()
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(48, 48).Gap(28).MaxWidth(860).Children(func() {
			ui.Row(c).Gap(16).Children(func() {
				ui.Box(c).Size(56, 56).Radius(widgets.RadiusLarge).Center().
					LinearGradient(ui.LinearGradient{From: ui.Hex("#2563eb"), To: ui.Hex("#7c3aed"), Angle: 135}).
					Children(func() {
						ui.Icon(c, widgets.IconDatabase).FontSize(widgets.IconDisplay).TextColor(ui.RGB(255, 255, 255))
					})
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, "DGopher").FontSize(widgets.TextDisplay).Bold()
					ui.Text(c, "Dig into your databases.").FontSize(widgets.TextTitle)
					ui.Text(c, "PostgreSQL, MySQL, ClickHouse, SQLite, DuckDB, Redis and their kin: fast, keyboard-first, careful with production.").TextColor(pal.Muted)
				})
			})
			ui.Grid(c).Columns(4).GapX(12).Children(func() {
				card := func(ic *ui.SVG, title, detail, key string, onClick func()) {
					b := ui.ButtonBase(c).Padding(14).Radius(widgets.RadiusLarge).Border(1, t.Border).Label(title).AlignItems(ui.Start) // tops in line, whatever their text
					if b.Hovered() {
						b.Background(pal.Hover).Border(1, t.Accent)
					}
					b.Children(func() {
						ui.Column(c).Gap(6).Grow(1).AlignItems(ui.Stretch).Children(func() {
							// The key at the far end of the icon's row, where
							// it takes no room from the title.
							ui.Row(c).Height(22).AlignItems(ui.Center).Children(func() { // one height, keycap or not
								ui.Icon(c, ic).FontSize(widgets.IconLarge).TextColor(t.Accent)
								ui.Spacer(c)
								if k := keymap.First(key); k != "" {
									widgets.Keycap(c, k)
								}
							})
							ui.Text(c, title).Bold()
							ui.Text(c, detail).FontSize(widgets.TextSmall).TextColor(pal.Muted)
						})
					})
					if b.Clicked() {
						onClick()
					}
				}
				card(widgets.IconPlus, "New connection", "A server, a file, or a pasted URL", keymap.NewConnection, func() { a.openConnForm(nil) })
				card(widgets.IconLayers, "Try the sample", "A small shop in SQLite, to explore", "", a.openSample)
				card(widgets.IconFolder, "Add a project folder", "A Git repository's connections and .sql files", keymap.AddFolder, a.addExistingProject)
			})
			if !a.settings.TourDone {
				ui.Row(c).Gap(10).AlignItems(ui.Center).Padding(10, 14).Radius(widgets.RadiusLarge).Background(widgets.TintNotice(t.Accent)).Children(func() {
					ui.Icon(c, widgets.IconWand).TextColor(t.Accent).FontSize(widgets.IconLarge)
					ui.Text(c, "New here? A one-minute tour shows how DGopher works.").Grow(1).Shrink(1)
					if ui.PrimaryButton(c, "Take the Tour").Clicked() {
						a.startTour()
					}
				})
			}
			a.shortcutTips(c)
		})
	})
}

// home is the start page of a project with connections: what there is
// to open comes first, the connections and the query files last worked
// on; how to begin, which a returning user has done, is a row of links.
func (a *App) home(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(32, 48).Gap(24).MaxWidth(860).Children(func() {
			a.connectionCards(c)
			if recent := a.recentQueries(recentQueryCount); len(recent) > 0 {
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, "Recent Queries").Bold().TextColor(pal.Muted).FontSize(widgets.TextSmall).Padding(0, 0, 4, 0)
					for _, r := range recent {
						row := widgets.RowButton(c.Key("recent-"+r.project.Prefix+r.file), "Open "+r.file, false)
						row.Children(func() {
							ui.Row(c).Gap(8).Grow(1).AlignItems(ui.Center).Children(func() {
								ui.Icon(c, widgets.IconFile).FontSize(widgets.IconMedium).TextColor(pal.Muted)
								ui.Text(c, r.file).SingleLine().Shrink(1)
								ui.Spacer(c)
								if r.conn != "" {
									ui.Text(c, r.conn).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine()
								}
								ui.Text(c, widgets.RelativeTime(a.Now().Sub(r.mod))).FontSize(widgets.TextSmall).TextColor(pal.Muted).Width(96).TextAlign(ui.End)
							})
						})
						if row.Clicked() {
							a.openQueryFile(r.project, r.file, nil)
						}
					}
				})
			}
			ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				if ui.Button(c, "New Connection…").Tooltip(keymap.Hint("A server, a file, or a pasted URL", keymap.NewConnection)).Clicked() {
					a.openConnForm(nil)
				}
				if ui.Button(c, "Add Existing Folder…").Tooltip(keymap.Hint("A Git repository's connections and .sql files", keymap.AddFolder)).Clicked() {
					a.addExistingProject()
				}
				if !a.settings.TourDone && ui.Link(c, "Take the Tour", "").Clicked() {
					a.startTour()
				}
			})
			a.shortcutTips(c)
		})
	})
}

// recentQueryCount is how many query files the start page lists.
const recentQueryCount = 6

// recentQuery is a query file of a project, with the connection it names
// and when it last changed.
type recentQuery struct {
	project *project.Project
	file    string
	conn    string
	mod     time.Time
}

// recentQueries are the n query files last changed, of every project,
// the latest first.
func (a *App) recentQueries(n int) []recentQuery {
	var all []recentQuery
	for _, p := range a.projects {
		for _, f := range p.Files {
			fc := p.FileConnections[f]
			r := recentQuery{project: p, file: f, mod: fc.Mod}
			if cn := a.connByID(p.Prefix + fc.ID); cn != nil {
				r.conn = cn.Config.Name
			}
			all = append(all, r)
		}
	}
	slices.SortStableFunc(all, func(x, y recentQuery) int { return y.mod.Compare(x.mod) })
	return all[:min(n, len(all))]
}

// connectionCards are the start page's connections, each a card that
// opens an editor on it, or the key browser of a key-value engine.
func (a *App) connectionCards(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	t := c.Theme()
	ui.Column(c).Gap(8).Children(func() {
		ui.Text(c, "Connections").Bold().TextColor(pal.Muted).FontSize(widgets.TextSmall)
		ui.Grid(c).Columns(2).GapX(10).GapY(8).Children(func() {
			for _, cn := range a.conns {
				retry := false // its Retry was clicked, not the card
				row := ui.ButtonBase(c.Key("welcome-"+cn.Config.ID)).Padding(10, 14).Radius(widgets.RadiusLarge).Border(1, t.Border).Label("Open " + cn.Config.Name)
				if row.Hovered() {
					row.Background(pal.Hover)
				}
				row.Children(func() {
					ui.Row(c).Gap(10).Grow(1).Children(func() {
						// The environment's color down the card's side, which
						// tells production at a glance, then the connection's
						// mark as the navigator has it: its engine, gray until
						// it is open, and its dot.
						ui.Box(c).Size(4, 32).Radius(2).Background(widgets.EnvColor(&cn.Config))
						widgets.ConnBadge(c, cn, t.Background)
						ui.Column(c).Grow(1).Shrink(1).Gap(2).Children(func() {
							ui.Text(c, cn.Config.Name).Bold().SingleLine()
							ui.Text(c, connSummary(&cn.Config)).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine()
						})
						if cn.Status == connection.StatusFailed {
							why := cmp.Or(cn.ErrKind.Hint(), redact.Secrets(cn.Err))
							ui.Icon(c, widgets.IconAlert).FontSize(widgets.IconMedium).TextColor(t.Danger).Tooltip(widgets.FirstLine(why))
							if ui.Button(c.Key("retry-"+cn.Config.ID), "Retry").Padding(3, 10).FontSize(widgets.TextSmall).Clicked() {
								retry = true
							}
						}
						if cn.Config.ReadOnly {
							ui.Icon(c, widgets.IconLock).FontSize(widgets.IconSmall).TextColor(pal.Muted)
						}
					})
				})
				if retry {
					a.Connect(cn, nil)
				} else if row.Clicked() {
					a.NewQueryTab(cn, "", "") // the key browser for a key-value engine
				}
			}
		})
	})
}

// shortcutTips are the keys worth knowing first, under the start page.
func (a *App) shortcutTips(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	ui.Row(c).Gap(16).Wrap().Children(func() {
		tip := func(keys, what string) {
			if keys == "" {
				return // its key taken away
			}
			ui.Row(c).Gap(6).Children(func() {
				widgets.Keycap(c, keys)
				ui.Text(c, what).FontSize(widgets.TextBody).TextColor(pal.Muted)
			})
		}
		tip(keymap.First(keymap.Palette), "every command")
		tip(keymap.First(keymap.OpenTable), "open a table")
		tip(keymap.First(keymap.Run), "run")
		if ui.Link(c, keymap.Hint("All shortcuts", keymap.ShortcutsList), "").FontSize(widgets.TextBody).Clicked() {
			a.shortcutsDialog.open = true
		}
	})
}

// hostedSummary is a hosted service's connection, which names no host:
// the service and the database it opens.
func hostedSummary(cfg *db.Config) string {
	return cfg.Engine.Label() + " · " + cmp.Or(cfg.Database, "all databases")
}

func connSummary(cfg *db.Config) string {
	if cfg.Engine.IsFile() {
		return cfg.Engine.Label() + " · " + cfg.Database
	}
	if connectionFields(cfg.Engine).NoHost {
		return hostedSummary(cfg)
	}
	s := cfg.Engine.Label() + " · "
	if cfg.User != "" {
		s += cfg.User + "@"
	}
	s += cfg.Host
	if cfg.Port > 0 {
		s += fmt.Sprintf(":%d", cfg.Port)
	}
	if cfg.Database != "" {
		s += "/" + cfg.Database
	}
	switch cfg.Redis.Mode {
	case db.RedisCluster:
		s += " (cluster)"
	case db.RedisSentinel:
		s += " (sentinel master " + cfg.Redis.Master + ")"
	}
	if m := mongoSummary(cfg); len(m) > 0 {
		s += " (" + strings.Join(m, ", ") + ")"
	}
	if cfg.SSH.Enabled {
		s += " via " + cfg.SSH.Host
	}
	return s
}
