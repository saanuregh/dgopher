package app

import (
	"fmt"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// paneNode mounts a node of the window's groups: a group, or a split of
// two, which the user resizes.
func (a *App) paneNode(w *window, n *panes.Node) {
	if n.Leaf() {
		a.groupView(w, n.Group)
		return
	}
	split := ui.SplitPercent
	if n.Axis == panes.Column {
		split = ui.SplitVerticalPercent
	}
	split(n.Percent, func() { a.paneNode(w, n.First) }, func() { a.paneNode(w, n.Then) }).
		Key(fmt.Sprintf("split-%p", n)).
		Style(s.Grow(1))
}

// groupView mounts a group: its tab bar when the window has several, the
// tab in front, and where a dragged tab may go. The focus going into it,
// or a press on it, makes it the focused group.
func (a *App) groupView(w *window, g *panes.Group) {
	c := ui.Current()
	col := ui.Column().Key(fmt.Sprintf("group-%d", g.ID)).Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.MinHeight(0))
	ui.Watch(g.Tabs.Active, func(t, _ widgets.Tab) {
		if sn, ok := t.(widgets.ShownNotifier); ok && g.InView != t {
			g.InView = t
			sn.Shown()
			return
		}
		g.InView = t
	})
	// The keys coming into it, or a press anywhere on it, as on a chart or
	// empty space that takes no keys.
	ui.Watch(col.FocusWithin, func(in, prev bool) {
		if in && !prev && w.panes.Focused() != g {
			w.panes.Focus(g)
		}
	})
	col.OnPressInside(func() {
		if w.panes.Focused() != g {
			w.panes.Focus(g)
		}
	})

	col.Children(func() {
		ui.Show(w.several, func() {
			bar := ui.Row().Style(
				s.Height(func() float32 { return barHeightFor(c) }),
				s.NoShrink(true),
				s.Background(widgets.SidebarColor()),
				s.BorderColor(s.Palette.Border),
				s.BorderWidth(0, 0, 1, 0),
			)
			// Dropped on the bar past the tabs: last in the group.
			bar.OnDrop(func(d tabDrag, _ ui.Point) {
				a.Post(func() { a.moveTabToGroup(w, d.tab, g, g.Tabs.Len()) })
			})
			bar.Children(func() {
				a.tabBar(w, g)
				ui.Spacer()
				widgets.IconButton(widgets.IconColumns, "Split Right").
					Tooltip(func() string { keymap.Version(); return keymap.Hint("Split right", keymap.SplitRight) }).
					OnClick(func() { a.Post(func() { a.splitTab(w, g, panes.Right) }) })
				widgets.IconButton(widgets.IconX, "Close Group").
					Tooltip(func() string {
						keymap.Version()
						return keymap.Hint("Close the group: its tabs move beside", keymap.ClosePane)
					}).
					OnClick(func() { a.Post(func() { w.closeGroup(g) }) })
			})
		})

		content := ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinHeight(0))
		// Refcount hover across content and its child dropZones, deferring the
		// clear via c.Post so moving from content onto a zone does not unmount
		// the zones before the zone's OnDragOver runs.
		overCount := 0
		setDropOver := func(tab widgets.Tab, over bool) {
			if over {
				overCount++
				g.Dropping.Set(tab)
				return
			}
			if overCount > 0 {
				overCount--
			}
			if overCount == 0 {
				c.Post(func() {
					if overCount == 0 {
						g.Dropping.Set(nil)
					}
				})
			}
		}
		content.OnDragOver(func(d tabDrag, over bool) { setDropOver(d.tab, over) }).
			OnDrop(func(tabDrag, ui.Point) {})

		content.Children(func() {
			ui.DynamicOn(g.Tabs.Active, func(t widgets.Tab) {
				if t != nil {
					a.pane(w, g, t)
					return
				}
				a.Post(func() { a.dropEmptyGroup(w, g) }) // as a restored group no tab came back to
				widgets.EmptyState(nil, "No tabs in this group", "", nil)
			})
			ui.DynamicOn(g.Dropping.Get, func(t widgets.Tab) {
				if t != nil {
					a.dropZones(w, g, t, setDropOver)
				}
			})
		})
	})
}

// dropZones show, while a tab is dragged over a group, where it may go:
// a side of the group, splitting it there, or its middle, joining it.
func (a *App) dropZones(w *window, g *panes.Group, t widgets.Tab, setDropOver func(widgets.Tab, bool)) {
	zone := func(label string, place s.Attr, then func(widgets.Tab)) {
		hovered := ui.NewSignal(false)
		b := ui.Box().Key("drop-"+label).Style(
			s.Position(s.Absolute),
			place,
			s.Radius(widgets.RadiusLarge),
			s.BorderWidth(1), s.BorderColor(s.Palette.Accent),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(func() s.Color {
				if hovered.Get() {
					return widgets.TintStrong(s.Palette.Accent)
				}
				return widgets.TintNotice(s.Palette.Accent)
			}),
		).Label(label)
		b.OnDragOver(func(d tabDrag, over bool) {
			hovered.Set(over)
			setDropOver(d.tab, over)
		}).OnDrop(func(d tabDrag, _ ui.Point) {
			hovered.Set(false)
			a.Post(func() { then(d.tab) })
		})
		b.Children(func() {
			ui.Text(label).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(s.Palette.Accent))
		})
	}
	split := func(d panes.Direction) func(widgets.Tab) {
		return func(t widgets.Tab) {
			ng := w.panes.Split(g, d)
			a.moveTabToGroup(w, t, ng, 0)
		}
	}
	zone("Split Left", s.Of(s.Left(8), s.Top(56), s.Bottom(56), s.Width(96)), split(panes.Left))
	zone("Split Right", s.Of(s.Right(8), s.Top(56), s.Bottom(56), s.Width(96)), split(panes.Right))
	zone("Split Up", s.Of(s.Top(8), s.Left(112), s.Right(112), s.Height(44)), split(panes.Up))
	zone("Split Down", s.Of(s.Bottom(8), s.Left(112), s.Right(112), s.Height(44)), split(panes.Down))
	ui.Show(func() bool { return !g.Tabs.Contains(t) }, func() {
		zone("Move Here", s.Of(s.Top(64), s.Bottom(64), s.Left(112), s.Right(112)), func(t widgets.Tab) {
			a.moveTabToGroup(w, t, g, g.Tabs.Len())
		})
	})
}

// pane shows a tab, under the color of its connection's environment; of
// several groups, the focused one's is marked.
func (a *App) pane(w *window, g *panes.Group, t widgets.Tab) {
	// Keyed by a string: a pointer as the key loses the focus within.
	ui.Column().Key(tabKey(t)).Style(s.Grow(1), s.Shrink(1), s.MinHeight(0)).Children(func() {
		// The environment's color all along the top of the work: the
		// first thing to see before typing into production.
		stripeCfg := func() *db.Config { return a.tabStripeConfig(t) }
		ui.Show(func() bool { return stripeCfg() != nil }, func() {
			widgets.EnvStripe(stripeCfg)
		})
		ui.Show(w.several, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(2), s.NoShrink(true), s.Background(func() s.Color {
				if w.panes.Focused() == g {
					return s.Palette.Accent
				}
				return s.Palette.Border
			}))
		})
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinHeight(0)).Children(func() { t.View() })
		a.tabStatus(t)
	})
}

// tabStripeConfig returns the connection config for t's top environment stripe,
// tracking every contributing connection. For multi-connection Placed tabs
// without a single Connection(), it picks the highest-risk connection when any
// is Staging or Production, or the single shared connection when all places
// belong to one connection.
func (a *App) tabStripeConfig(t widgets.Tab) *db.Config {
	if cn := t.Connection(); cn != nil {
		a.TrackConn(cn)
		return &cn.Config
	}
	places := tabPlaces(t)
	if len(places) == 0 {
		return nil
	}
	var best *connection.Conn
	same := true
	for _, pl := range places {
		if pl.Conn == nil {
			continue
		}
		a.TrackConn(pl.Conn)
		if best == nil {
			best = pl.Conn
			continue
		}
		if pl.Conn != best {
			same = false
		}
		if envRisk(pl.Conn.Config.Env) > envRisk(best.Config.Env) {
			best = pl.Conn
		}
	}
	if best == nil {
		return nil
	}
	if same || best.Config.Env == db.Staging || best.Config.Env == db.Production {
		return &best.Config
	}
	return nil
}

func envRisk(e db.Environment) int {
	switch e {
	case db.Production:
		return 2
	case db.Staging:
		return 1
	default:
		return 0
	}
}

// chooseTab brings the tab at i of a group in front, as a click on it
// does, and gives the group the window's keys.
func (a *App) chooseTab(w *window, g *panes.Group, i int) {
	w.panes.Focus(g)
	g.Tabs.SelectAt(i)
}

// moveTabToGroup moves a tab of the window to a group of it, at i, in
// front there, and focuses that group; its old group goes when left
// empty.
func (a *App) moveTabToGroup(w *window, t widgets.Tab, to *panes.Group, i int) {
	from := w.panes.GroupOf(t)
	if from == nil || w.panes.Index(to) < 0 {
		return
	}
	if from == to {
		to.Tabs.Move(t, i)
		w.panes.Focus(to)
		return
	}
	pinned := from.Tabs.Pinned(t)
	from.Tabs.Remove(t)
	to.Tabs.Insert(t, i, pinned)
	w.panes.Focus(to)
	if from.Tabs.Len() == 0 {
		a.dropEmptyGroup(w, from)
	}
	w.requestFocus(host.FocusEditor)
}

// splitTab moves the tab in front of a group to a new group beside it in
// direction d; with no other tab to leave behind, a group of one tab is
// split with a copy of a SQL editor, else the split is refused.
func (a *App) splitTab(w *window, g *panes.Group, d panes.Direction) {
	t := g.Tabs.Active()
	if t == nil {
		return
	}
	if g.Tabs.Len() == 1 {
		q, ok := t.(*query.Tab)
		if !ok {
			a.Toast("One tab cannot be split: open another to split the group", "", nil)
			return
		}
		ng := w.panes.Split(g, d)
		w.panes.Focus(ng)
		a.duplicateQueryIn(w, q) // in front of the new group
		return
	}
	ng := w.panes.Split(g, d)
	a.moveTabToGroup(w, t, ng, 0)
}

// moveTabToward moves the tab in front of the focused group to the group
// beside it in direction d, made when there is none.
func (a *App) moveTabToward(w *window, d panes.Direction) {
	g := w.panes.Focused()
	t := g.Tabs.Active()
	if t == nil {
		return
	}
	if to := w.panes.Neighbor(g, d); to != nil {
		a.moveTabToGroup(w, t, to, to.Tabs.Len())
		return
	}
	if g.Tabs.Len() == 1 {
		return // the group would be left empty beside itself
	}
	a.moveTabToGroup(w, t, w.panes.Split(g, d), 0)
}

// focusGroup gives the keys to a group, and the focus to its tab.
func (w *window) focusGroup(g *panes.Group) {
	if g == nil {
		return
	}
	w.panes.Focus(g)
	w.requestFocus(host.FocusEditor)
}

// closeGroup takes a group away, its tabs going to the group beside it,
// unclosed: nothing in them is lost.
func (w *window) closeGroup(g *panes.Group) {
	if w.panes.Len() < 2 || w.panes.Index(g) < 0 {
		return
	}
	tabs := g.Tabs.Tabs()
	pinned := make([]bool, len(tabs))
	for i, t := range tabs {
		pinned[i] = g.Tabs.Pinned(t)
	}
	to := w.panes.Beside(g) // the one beside, whichever has the keys
	g.Tabs.TakeAll()
	w.panes.Remove(g)
	for i, t := range tabs {
		to.Tabs.Insert(t, to.Tabs.Len(), pinned[i])
	}
	w.panes.Focus(to)
}

// joinGroups puts every group's tabs in the focused one.
func (a *App) joinGroups(w *window) {
	for w.panes.Len() > 1 {
		for _, g := range w.panes.Groups() {
			if g != w.panes.Focused() {
				w.closeGroup(g)
				break
			}
		}
	}
}
