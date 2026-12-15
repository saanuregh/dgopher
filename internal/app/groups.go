package app

import (
	"cmp"
	"fmt"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// paneNode draws a node of the window's groups: a group, or a split of
// two, which the user resizes.
func (a *App) paneNode(c *ui.Context, n *panes.Node) {
	if n.Leaf() {
		a.groupView(c, n.Group)
		return
	}
	split := ui.SplitPercent
	if n.Axis == panes.Column {
		split = ui.SplitVerticalPercent
	}
	split(c.Key(fmt.Sprintf("split-%p", n)), &n.Percent, func() { a.paneNode(c, n.First) }, func() { a.paneNode(c, n.Then) }).Grow(1)
}

// several reports whether the window shows more than one group, each
// then with a tab bar of its own, as of the frame's start.
func (a *App) several() bool { return a.current.several }

// groupView draws a group: its tab bar when the window has several, the
// tab in front, and where a dragged tab may go. The focus going into it,
// or a press on it, makes it the focused group.
func (a *App) groupView(c *ui.Context, g *panes.Group) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	w := a.current
	col := ui.Column(c.Key(fmt.Sprintf("group-%d", g.ID))).Grow(1).Shrink(1).MinWidth(0).MinHeight(0)
	col.Children(func() {
		if a.several() {
			bar := ui.Row(c).Height(barHeight(c)).Background(pal.Sidebar).BorderWidth(0, 0, 1, 0).BorderColor(th.Border)
			bar.Children(func() {
				a.tabBar(c, g)
				ui.Spacer(c)
				if widgets.IconButton(c, widgets.IconColumns, "Split Right").Tooltip(keymap.Hint("Split right", keymap.SplitRight)).Clicked() {
					a.Post(func() { a.splitTab(w, g, panes.Right) })
				}
				if widgets.IconButton(c, widgets.IconX, "Close Group").Tooltip(keymap.Hint("Close the group: its tabs move beside", keymap.ClosePane)).Clicked() {
					a.Post(func() { w.closeGroup(g) })
				}
			})
			// Dropped on the bar past the tabs: last in the group.
			if d, ok := ui.Drop[tabDrag](bar); ok {
				a.Post(func() { a.moveTabToGroup(w, d.tab, g, g.Tabs.Len()) })
			}
		}
		content := ui.Column(c).Grow(1).Shrink(1).MinHeight(0)
		content.Children(func() {
			if t := g.Tabs.Active(); t != nil {
				a.pane(c, t)
			} else {
				a.Post(func() { a.dropEmptyGroup(w, g) }) // as a restored group no tab came back to
				ui.Column(c).Grow(1).Center().Children(func() {
					ui.Text(c, "No tabs in this group").TextColor(pal.Muted)
				})
			}
			dragged, over := ui.DragOver[tabDrag](content)
			if over || g.Dropping != nil {
				t := cmp.Or[widgets.Tab](dragged.tab, g.Dropping)
				if g.Dropping = cmp.Or(a.dropZones(c, w, g, t), dragged.tab); g.Dropping == nil {
					c.Invalidate() // the zones go
				}
			}
		})
	})
	// The keys coming into it, or a press anywhere on it, as on a chart or
	// empty space that takes no keys.
	keys := col.FocusWithin()
	if (keys && !g.HadKeys || col.PressedInside()) && w.panes.Focused() != g {
		w.panes.Focus(g)
		c.Invalidate()
	}
	g.HadKeys = keys
}

// dropZones show, while a tab is dragged over a group, where it may go:
// a side of the group, splitting it there, or its middle, joining it. It
// returns the tab dragged over the zones, nil once it is over none.
func (a *App) dropZones(c *ui.Context, w *window, g *panes.Group, t widgets.Tab) widgets.Tab {
	th := c.Theme()
	var over widgets.Tab
	zone := func(label string, place func(ui.Element) ui.Element, then func(widgets.Tab)) {
		b := place(ui.Box(c.Key("drop-"+label)).Absolute()).Radius(widgets.RadiusLarge).Border(1, th.Accent).Background(widgets.TintNotice(th.Accent)).Center().Label(label)
		if d, ok := ui.DragOver[tabDrag](b); ok {
			b.Background(widgets.TintStrong(th.Accent))
			over = d.tab
		}
		b.Children(func() { ui.Text(c, label).FontSize(widgets.TextSmall).TextColor(th.Accent) })
		if d, ok := ui.Drop[tabDrag](b); ok {
			a.Post(func() { then(d.tab) })
		}
	}
	split := func(d panes.Direction) func(widgets.Tab) {
		return func(t widgets.Tab) {
			ng := w.panes.Split(g, d)
			a.moveTabToGroup(w, t, ng, 0)
		}
	}
	zone("Split Left", func(e ui.Element) ui.Element { return e.Left(8).Top(56).Bottom(56).Width(96) }, split(panes.Left))
	zone("Split Right", func(e ui.Element) ui.Element { return e.Right(8).Top(56).Bottom(56).Width(96) }, split(panes.Right))
	zone("Split Up", func(e ui.Element) ui.Element { return e.Top(8).Left(112).Right(112).Height(44) }, split(panes.Up))
	zone("Split Down", func(e ui.Element) ui.Element { return e.Bottom(8).Left(112).Right(112).Height(44) }, split(panes.Down))
	if !g.Tabs.Contains(t) {
		zone("Move Here", func(e ui.Element) ui.Element { return e.Top(64).Bottom(64).Left(112).Right(112) }, func(t widgets.Tab) { a.moveTabToGroup(w, t, g, g.Tabs.Len()) })
	}
	return over
}

// pane shows a tab, under the color of its connection's environment; of
// several groups, the focused one's is marked.
func (a *App) pane(c *ui.Context, t widgets.Tab) {
	th := c.Theme()
	// Keyed by a string: a pointer as the key loses the focus within.
	ui.Column(c.Key(tabKey(t))).Grow(1).Shrink(1).MinHeight(0).Children(func() {
		if cn := t.Connection(); cn != nil {
			// The environment's color all along the top of the work: the
			// first thing to see before typing into production.
			ui.Box(c).FillWidth().Height(3).Background(widgets.SafetyColor(&cn.Config))
		}
		if a.several() {
			band := th.Border
			if t == a.ActiveTab() {
				band = th.Accent
			}
			ui.Box(c).FillWidth().Height(2).Background(band)
		}
		ui.Column(c).Grow(1).Shrink(1).MinHeight(0).Children(func() { t.View(c) })
		a.tabStatus(c, t)
	})
}

// chooseTab brings the tab at i of a group in front, as a click on it
// does, and gives the group the window's keys.
func (a *App) chooseTab(g *panes.Group, i int) {
	a.current.panes.Focus(g)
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
	w.focusWant = host.FocusEditor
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
		a.withCurrent(w, func() { a.duplicateQuery(q) }) // in front of the new group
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
	w.focusWant = host.FocusEditor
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
