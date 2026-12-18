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
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// welcome is the start page: for a project with connections, what there
// is to open (home); before that, how to begin.
func (a *App) welcome() {
	ui.Show(func() bool {
		_ = a.connsVer.Get()
		return len(a.conns) > 0
	}, a.home, a.welcomeEmpty)
}

func (a *App) welcomeEmpty() {
	c := ui.Current()
	ui.ScrollView().Style(style.Grow(1)).Children(func() {
		const startPadHero widgets.SpaceUnit = 12 // 48 DIP page margin
		ui.Column().Style(style.Padding(widgets.Pad(startPadHero)), style.Gap(widgets.Space(widgets.SpaceXXL)), style.MaxWidth(860)).Children(func() {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceLG))).Children(func() {
				ui.Box().Style(style.Width(56), style.Height(56), style.Radius(widgets.RadiusLarge), style.Align(style.Center), style.Justify(style.Center), ui.GradientFill(ui.LinearGradient{From: style.Hex("#2563eb"), To: style.Hex("#7c3aed"), Angle: 135})).
					Children(func() {
						ui.Icon(widgets.IconDatabase).Style(style.FontSize(widgets.IconDisplay), style.TextColor(widgets.LightTheme().AccentText))
					})
				ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
					ui.Text("DGopher").Style(widgets.FontSize(widgets.TextDisplay), style.FontWeight(style.Bold))
					ui.Text("Dig into your databases.").Style(widgets.FontSize(widgets.TextTitle))
					ui.Text("PostgreSQL, MySQL, SQL Server, Oracle, ClickHouse, SQLite, DuckDB, Redis, MongoDB and their kin: fast, keyboard-first, careful with production.").Style(style.TextColor(widgets.MutedColor()))
				})
			})
			ui.Box().Key("start-cards").Label("Quick actions").Style(style.Columns(style.Repeat(3, style.Fr(1))), style.GapX(widgets.Space(widgets.SpaceMD))).Children(func() {
				card := func(ic *ui.SVG, title, detail, key string, onClick func()) {
					b := ui.ButtonBase().Style(
						style.Padding(widgets.Pad(widgets.SpaceLG)),
						style.Radius(widgets.RadiusLarge),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Border),
						style.Align(style.Start), // tops in line, whatever their text
						style.Dynamic(func() style.Attr {
							return style.Hover(style.Background(widgets.PaletteFor(c).Hover), style.BorderColor(style.Palette.Accent))
						}),
					).Label(title)
					b.Children(func() {
						ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Grow(1), style.Align(style.Stretch)).Children(func() {
							// The key at the far end of the icon's row, where
							// it takes no room from the title.
							ui.Row().Style(style.Height(22), style.Align(style.Center)).Children(func() { // one height, keycap or not
								ui.Icon(ic).Style(style.FontSize(widgets.IconLarge), style.TextColor(style.Palette.Accent))
								ui.Spacer()
								if key != "" {
									ui.DynamicOn(func() string {
										_ = keymap.Version()
										return keymap.First(key)
									}, func(k string) {
										if k != "" {
											widgets.Keycap(k)
										}
									})
								}
							})
							ui.Text(title).Style(style.FontWeight(style.Bold))
							ui.Text(detail).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
						})
					})
					b.OnClick(onClick)
				}
				card(widgets.IconPlus, "New connection", "A server, a file, or a pasted URL", keymap.NewConnection, func() { a.openConnForm(nil) })
				card(widgets.IconLayers, "Try the sample", "A small shop in SQLite, to explore", "", a.openSample)
				card(widgets.IconFolder, "Add a project folder", "A Git repository's connections and .sql files", keymap.AddFolder, a.addExistingProject)
			})
			ui.Show(func() bool {
				_ = a.settingsVer.Get()
				return !a.settings.TourDone
			}, func() {
				ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Center), style.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG)), style.Radius(widgets.RadiusLarge), style.Background(widgets.TintNotice(style.Palette.Accent))).Children(func() {
					ui.Icon(widgets.IconWand).Style(style.TextColor(style.Palette.Accent), style.FontSize(widgets.IconLarge))
					ui.Text("New here? A one-minute tour shows how DGopher works.").Style(style.Grow(1), style.Shrink(1))
					ui.PrimaryButton("Take the Tour").OnClick(func() {
						a.startTour()
					})
				})
			})
			a.shortcutTips()
		})
	})
}

// home is the start page of a project with connections: what there is
// to open comes first, the connections and the query files last worked
// on; how to begin, which a returning user has done, is a row of links.
func (a *App) home() {
	ui.ScrollView().Style(style.Grow(1)).Children(func() {
		const (
			startPadHomeY widgets.SpaceUnit = 8  // 32 DIP
			startPadHomeX widgets.SpaceUnit = 12 // 48 DIP
		)
		ui.Column().Style(style.Padding(widgets.Pad(startPadHomeY, startPadHomeX)), style.Gap(widgets.Space(widgets.SpaceXXL)), style.MaxWidth(860)).Children(func() {
			a.connectionCards()
			ui.DynamicOn(func() uint64 {
				return a.projectsVer.Get() + a.connsVer.Get()
			}, func(uint64) {
				recent := a.recentQueries(recentQueryCount)
				if len(recent) == 0 {
					return
				}
				ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
					widgets.SectionHeading("Recent Queries", widgets.HeadingSection).Style(style.PaddingBottom(widgets.Space(widgets.SpaceXS)))
					for _, r := range recent {
						r := r
						row := widgets.RowButton("Open "+r.file, false).Key("recent-" + r.project.Prefix + r.file)
						row.Children(func() {
							ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Grow(1), style.Align(style.Center)).Children(func() {
								ui.Icon(widgets.IconFile).Style(style.FontSize(widgets.IconMedium), style.TextColor(widgets.MutedColor()))
								ui.Text(r.file).Style(style.SingleLine(true), style.Shrink(1))
								ui.Spacer()
								if r.conn != "" {
									ui.Text(r.conn).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
								}
								ui.Text(widgets.RelativeTime(time.Since(r.mod))).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Width(96), style.TextAlign(style.End))
							})
						})
						row.OnClick(func() {
							a.openQueryFile(r.project, r.file, nil)
						})
					}
				})
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Wrap(true), style.Align(style.Center)).Children(func() {
				ui.Button("New Connection…").Tooltip(func() string {
					_ = keymap.Version()
					return keymap.Hint("A server, a file, or a pasted URL", keymap.NewConnection)
				}).OnClick(func() {
					a.openConnForm(nil)
				})
				ui.Button("Add Existing Folder…").Tooltip(func() string {
					_ = keymap.Version()
					return keymap.Hint("A Git repository's connections and .sql files", keymap.AddFolder)
				}).OnClick(func() {
					a.addExistingProject()
				})
				ui.Show(func() bool {
					_ = a.settingsVer.Get()
					return !a.settings.TourDone
				}, func() {
					ui.Link("Take the Tour", "").OnClick(func() {
						a.startTour()
					})
				})
			})
			a.shortcutTips()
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
func (a *App) connectionCards() {
	c := ui.Current()
	ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
		widgets.SectionHeading("Connections", widgets.HeadingSection)
		ui.Box().Style(style.Columns(style.Repeat(2, style.Fr(1))), style.GapX(widgets.Space(widgets.SpaceMD)), style.GapY(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.For(func() []*connection.Conn {
				_ = a.connsVer.Get()
				return slices.Clone(a.conns)
			}, func(cn *connection.Conn) any { return cn }, func(cn *connection.Conn) {
				card := ui.Row().Key("welcome-"+cn.Config.ID).Style(
					style.Radius(widgets.RadiusLarge),
					style.BorderWidth(1),
					style.BorderColor(style.Palette.Border),
					style.Align(style.Center),
					style.Overflow(style.Clip),
					style.Dynamic(func() style.Attr {
						return style.Hover(style.Background(widgets.PaletteFor(c).Hover))
					}),
				)
				card.Children(func() {
					row := ui.ButtonBase().Style(
						style.Grow(1),
						style.Shrink(1),
						style.MinWidth(0),
						style.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG)),
					).Label(func() string {
						_ = a.TrackConn(cn)
						return "Open " + cn.Config.Name
					})
					row.Children(func() {
						ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Grow(1), style.Align(style.Center)).Children(func() {
							// The environment's color down the card's side, which
							// tells production at a glance, then the connection's
							// mark as the navigator has it: its engine, gray until
							// it is open, and its dot.
							ui.Box().Style(style.Width(4), style.Height(32), style.Radius(widgets.RadiusMicro), style.Background(func() style.Color {
								_ = a.TrackConn(cn)
								return widgets.EnvColor(&cn.Config)
							}))
							widgets.ConnBadge(cn, host.ConnStatus(a, cn), style.Palette.Background)
							ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(widgets.Space(widgets.SpaceXXS))).Children(func() {
								ui.Text(func() string {
									_ = a.TrackConn(cn)
									return cn.Config.Name
								}).Style(style.FontWeight(style.Bold), style.SingleLine(true))
								ui.Text(func() string {
									_ = a.TrackConn(cn)
									return connSummary(&cn.Config)
								}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
							})
							ui.Show(func() bool {
								_ = a.TrackConn(cn)
								return cn.Config.ReadOnly
							}, func() {
								ui.Icon(widgets.IconLock).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor()))
							})
						})
					})
					row.OnClick(func() {
						a.NewQueryTab(cn, "", "") // the key browser for a key-value engine
					})
					ui.Show(func() bool {
						_ = a.TrackConn(cn)
						return cn.Status == connection.StatusFailed
					}, func() {
						ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.PaddingEnd(widgets.Space(widgets.SpaceMD)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
							ui.Icon(widgets.IconAlert).Style(style.FontSize(widgets.IconMedium), style.TextColor(style.Palette.Danger)).Tooltip(func() string {
								_ = a.TrackConn(cn)
								return widgets.FirstLine(cmp.Or(cn.ErrKind.Hint(), redact.Secrets(cn.Err)))
							})
							ui.Button("Retry").Key("retry-"+cn.Config.ID).Style(style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)), widgets.FontSize(widgets.TextSmall)).OnClick(func() {
								a.Connect(cn, nil)
							})
						})
					})
				})
			})
		})
	})
}

// shortcutTips are the keys worth knowing first, under the start page.
func (a *App) shortcutTips() {
	ui.DynamicOn(keymap.Version, func(uint64) {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceLG)), style.Wrap(true)).Children(func() {
			tip := func(keys, what string) {
				if keys == "" {
					return // its key taken away
				}
				ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
					widgets.Keycap(keys)
					ui.Text(what).Style(widgets.FontSize(widgets.TextBody), style.TextColor(widgets.MutedColor()))
				})
			}
			tip(keymap.First(keymap.Palette), "every command")
			tip(keymap.First(keymap.OpenTable), "open a table")
			tip(keymap.First(keymap.Run), "run")
			ui.Link(keymap.Hint("All shortcuts", keymap.ShortcutsList), "").Style(widgets.FontSize(widgets.TextBody)).OnClick(func() {
				a.openShortcuts()
			})
		})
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
