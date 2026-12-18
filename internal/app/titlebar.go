package app

import (
	"fmt"
	"runtime"

	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/plugins/updater"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The window's title bar is the top row of the sidebar and that of the
// workspace, under the window controls the system keeps
// (mygo.TitleBarHidden): the same on every system, and every part of it
// does something.

// titleBarHeight is the height of the title bar's rows, which the window
// controls fill on Windows and are centered in on Linux.
const titleBarHeight = 36

// barHeightFor is the reactive height of the rows the title bar is made of,
// never less than the room the window controls take.
func barHeightFor(c *ui.Context) float32 {
	return max(c.TitleBar().Get().Height, titleBarHeight)
}

// sidebarBar is the sidebar's top row: the project, when it is the only
// one, adding a project or a connection, and hiding the sidebar.
func (a *App) sidebarBar() {
	c := ui.Current()
	tb := c.TitleBar()
	ui.Row().Style(
		s.Dynamic(func() s.Attr {
			bar := tb.Get()
			return s.Of(s.Height(max(bar.Height, titleBarHeight)), s.Padding(0, widgets.Space(widgets.SpaceSM), 0, bar.Left+widgets.Space(widgets.SpaceMD)))
		}),
		s.Gap(widgets.Space(widgets.SpaceXXS)),
	).DragWindow().Children(func() {
		onlyProject := func() *project.Project {
			a.projectsVer.Get()
			if len(a.projects) == 1 {
				return a.projects[0]
			}
			return nil
		}
		ui.DynamicOn(onlyProject, func(p *project.Project) {
			if p != nil {
				a.projectHeader(p)
				return
			}
			// What the tree under it holds, as the sections in it are
			// named: the row is the projects', and so is its New….
			ui.Text("Projects").Style(widgets.FontSize(widgets.TextSmall), s.FontWeight(600), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Grow(1), s.Shrink(1))
		})
		widgets.IconButton(widgets.IconPlus, "New…").Menu(a.addMenu)
		widgets.IconButton(widgets.IconSidebar, "Hide Sidebar").OnClick(func() {
			a.layout.SidebarHidden.Set(true)
		})
	})
}

// workspaceBar is the workspace's top row: the tabs, the search of the
// command palette and the app's menu.
func (a *App) workspaceBar(w *window) {
	c := ui.Current()
	tb := c.TitleBar()
	ui.Row().Style(
		s.Dynamic(func() s.Attr {
			bar := tb.Get()
			hidden := w != a.main || a.layout.SidebarHidden.Get()
			left := float32(0)
			if hidden {
				left = bar.Left + widgets.Space(widgets.SpaceSM) // the sidebar holds the controls on the left
			}
			right := bar.Right + widgets.Space(widgets.SpaceSM)
			if drawsWindowButtons {
				right = 0 // the buttons go to the edge
			}
			return s.Of(s.Height(max(bar.Height, titleBarHeight)), s.Padding(0, right, 0, left))
		}),
		s.Gap(widgets.Space(widgets.SpaceXXS)),
		s.Background(widgets.SidebarColor()),
		s.BorderColor(s.Palette.Border),
		s.BorderWidth(0, 0, 1, 0),
	).DragWindow().Children(func() {
		if w == a.main {
			ui.Show(a.layout.SidebarHidden, func() {
				widgets.IconButton(widgets.IconSidebar, "Show Sidebar").OnClick(func() {
					a.layout.SidebarHidden.Set(false)
				})
			})
		}
		ui.Show(func() bool { return !w.several() }, func() {
			ui.DynamicOn(w.panes.Focused, func(g *panes.Group) {
				if g != nil {
					a.tabBar(w, g)
				}
			})
			ui.Spacer()
		}, func() {
			// What the keys go to, as each group's bar has the tabs.
			ui.Spacer()
			title := func() string {
				t := w.ActiveTab()
				if t == nil {
					return ""
				}
				s := t.Title()
				if cn := t.Connection(); cn != nil {
					a.TrackConn(cn)
					s += " — " + cn.Config.Name
				}
				return s
			}
			ui.Show(func() bool { return title() != "" }, func() {
				ui.Text(title).Style(widgets.FontSize(widgets.TextBody), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Shrink(1))
			})
			ui.Spacer()
		})
		// The window's own state: keys of two in a row, non-default zoom,
		// and transactions open anywhere.
		ui.DynamicOn(keymap.Pending, func(k string) {
			if k != "" {
				widgets.Keycap(k + " …").Key("pending-key").Tooltip("Waiting for the second key; Esc forgets it")
			}
		})
		ui.Show(func() bool { return a.zoom() != 1 }, func() {
			widgets.StatusButton(func() string {
				return fmt.Sprintf("%.0f%%", a.zoom()*100)
			}).Key("zoom-indicator").
				Style(s.FontFeatures("tnum")).
				Label(func() string { return fmt.Sprintf("Reset zoom from %.0f%% to 100%%", a.zoom()*100) }).
				Tooltip(keymap.HintFn("Window zoom — click to reset to 100%", keymap.ZoomReset)).
				OnClick(func() { a.stepZoom(0) }).
				ContextMenu(func(m *ui.Menu) {
					keymap.Item(m.Item("Zoom In"), keymap.ZoomIn).OnClick(func() { a.stepZoom(1) })
					keymap.Item(m.Item("Zoom Out"), keymap.ZoomOut).OnClick(func() { a.stepZoom(-1) })
					m.Separator()
					keymap.Item(m.Item("Reset Zoom (100%)"), keymap.ZoomReset).OnClick(func() { a.stepZoom(0) })
				})
		})
		a.txIndicator()
		a.notificationsButton()
		widgets.IconButton(widgets.IconSearch, "Search").
			Tooltip(func() string {
				keymap.Version()
				return "Search commands, tables and files (" + keymap.First(keymap.Palette) + ")"
			}).
			OnClick(func() { a.openPalette(false) })
		widgets.IconButton(widgets.IconMenu, "Menu").Menu(a.titleMenu)
		if drawsWindowButtons {
			ui.Box().Style(s.Width(6))
			a.windowButtons(w)
		}
	})
}

// drawsWindowButtons is whether the app draws the window's minimize,
// maximize and close buttons itself (mygo.WindowOptions.HideWindowButtons):
// on Windows, in its theme's colors, as Zed does. macOS keeps its traffic
// lights, and Linux the desktop's buttons, which follow its button layout.
var drawsWindowButtons = runtime.GOOS == "windows"

// windowButtons mounts the window's buttons at the end of its title bar,
// as Windows 11's: as tall as the bar, the close button red under the
// pointer, and the maximize button the one that shows the snap layouts.
func (a *App) windowButtons(w *window) {
	windowButton(func() windowGlyph { return windowGlyphMinimize }, func() string { return "Minimize" }, false).
		OnClick(func() {
			if w.native != nil {
				w.native.Minimize()
			}
		})
	windowButton(
		func() windowGlyph {
			if w.maximized.Get() {
				return windowGlyphRestore
			}
			return windowGlyphMaximize
		},
		func() string {
			if w.maximized.Get() {
				return "Restore"
			}
			return "Maximize"
		},
		false,
	).MaximizeButton().OnClick(func() {
		if w.native != nil {
			w.native.ToggleMaximize()
		}
	})
	// As the system's close button: the window's OnClose asks first about
	// what closing would lose.
	windowButton(func() windowGlyph { return windowGlyphClose }, func() string { return "Close" }, true).
		OnClick(func() {
			if w.native != nil {
				w.native.Close()
			}
		})
}

// windowGlyph is the symbol of a window button.
type windowGlyph int

const (
	windowGlyphMinimize windowGlyph = iota
	windowGlyphMaximize
	windowGlyphRestore
	windowGlyphClose
)

// windowCloseRed is the background of Windows 11's close button under the
// pointer, whatever the theme.
var windowCloseRed = s.Hex("#c42b1c")

// windowButton is one of the window's buttons: 46 DIPs wide, its glyph
// drawn in lines 10 DIPs across, as Windows draws its own.
func windowButton(glyph func() windowGlyph, label func() string, closes bool) ui.Element {
	hovered := ui.NewSignal(false)
	b := ui.ButtonBase().Style(
		s.Width(46),
		s.Height(s.Fill),
		s.Dynamic(func() s.Attr {
			if !hovered.Get() {
				return s.Attr{}
			}
			if closes {
				return s.Background(windowCloseRed)
			}
			return s.Background(widgets.TintSubtle(s.Palette.Text))
		}),
	).Label(label).Tooltip(label).OnHover(hovered.Set)

	var curGlyph windowGlyph
	ui.Effect(func() {
		curGlyph = glyph()
		hovered.Get()
		b.Repaint()
	})
	b.DrawOver(func(p *ui.Painter, r ui.Rect) {
		const size, stroke = 10, 1
		ink := p.Theme().Text
		if closes && hovered.Peek() {
			ink = s.RGB(255, 255, 255)
		}
		x, y := r.X+(r.W-size)/2, r.Y+(r.H-size)/2
		switch curGlyph {
		case windowGlyphMinimize:
			p.Line(x, y+size/2, x+size, y+size/2, stroke, ink)
		case windowGlyphMaximize:
			p.Border(ui.Rect{X: x, Y: y, W: size, H: size}, ink, stroke, 1)
		case windowGlyphRestore:
			// A window in front of another, behind it to the top right.
			p.Border(ui.Rect{X: x, Y: y + 2, W: size - 2, H: size - 2}, ink, stroke, 1)
			p.Line(x+2, y, x+size, y, stroke, ink)
			p.Line(x+size, y, x+size, y+size-2, stroke, ink)
		case windowGlyphClose:
			// Line draws only across or down: the diagonals are a path.
			var cross ui.Path
			cross.MoveTo(x, y).LineTo(x+size, y+size).MoveTo(x+size, y).LineTo(x, y+size)
			p.StrokePath(&cross, stroke, ink)
		}
	})
	return b
}

// availableUpdate is the version an update check found, "" for none. Run
// sets it once it uses the updater plugin, whose AvailableVersion panics
// without it, as in tests.
var availableUpdate = func() string { return "" }

// titleMenu is the title bar's menu: the app's menus, then its settings,
// updates and quitting, which macOS's menu bar has in the app's menu.
func (a *App) titleMenu(m *ui.Menu) {
	for _, g := range a.appMenus() {
		g := g
		m.Submenu(g.label, func(m *ui.Menu) {
			for _, e := range g.items {
				e := e
				if e.label == "" {
					m.Separator()
				} else if e.openRecent {
					m.Submenu(e.label, a.recentMenu)
				} else {
					keymap.Item(m.Item(e.label), e.id).OnClick(e.run)
				}
			}
		})
	}
	m.Separator()
	keymap.Item(m.Item("Settings…"), keymap.Settings).OnClick(a.openSettings)
	label := "Check for Updates…"
	if v := availableUpdate(); v != "" {
		label = "Update to " + v + "…"
	}
	m.Item(label).OnClick(func() {
		updater.CheckForUpdates()
	})
	keymap.Item(m.Item("Quit"), keymap.Quit).OnClick(a.menuAction(keymap.Quit))
}

// projectHeader names the only project, as its node would, with its menu.
func (a *App) projectHeader(p *project.Project) {
	head := ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Grow(1), s.Shrink(1))
	head.Children(func() { a.projectName(p) })
	node := navNode{kind: nodeProject, projectDir: p.Dir}
	head.ContextMenu(func(m *ui.Menu) { a.navMenu(m, node) })
	// Its name takes what is dragged out of a folder, to the top level:
	// the one project has no row of its own in the tree.
	a.folderDropTarget(head, p, node)
}

// projectName shows a project's folder and name, muted with why when it
// cannot be read.
func (a *App) projectName(p *project.Project) {
	c := ui.Current()
	ui.Icon(widgets.IconFolder).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconMedium))
	ui.Text(func() string {
		a.projectsVer.Get()
		return a.projectLabel(p)
	}).Style(
		s.FontWeight(s.Bold),
		s.SingleLine(true),
		s.Grow(1),
		s.Shrink(1),
		s.TextColor(func() s.Color {
			a.projectsVer.Get()
			if p.Err != "" {
				return widgets.PaletteFor(c).Muted
			}
			return s.Palette.Text
		}),
	).Tooltip(p.Dir)
	ui.Show(func() bool { a.projectsVer.Get(); return p.Err != "" }, func() {
		ui.Icon(widgets.IconAlert).Style(s.TextColor(s.Palette.Danger), s.FontSize(widgets.IconSmall)).Tooltip(func() string {
			a.projectsVer.Get()
			return p.Err
		})
	})
}
