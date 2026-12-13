package app

import (
	"fmt"
	"slices"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// tabBarFrame is what one frame of a group's tab bar gathers as it draws
// the tabs, acted on after they are drawn.
type tabBarFrame struct {
	g            *panes.Group
	w            *window
	height       float32
	focusedGroup bool
	// titles counts the tabs of each title.
	titles    map[string]int
	closed    widgets.Tab
	dropped   *tabDrag // and where to, after the tabs are drawn
	droppedAt int
}

func (a *App) tabBar(c *ui.Context, g *panes.Group) {
	w := a.current
	l := &g.Tabs
	f := &tabBarFrame{g: g, w: w, height: barHeight(c), focusedGroup: w.panes.Focused() == g}
	// A tab names its connection under its title only where another
	// shares the title, as two query-1.sql: its dot and tooltip say it
	// otherwise, and the status bar for the one in front.
	f.titles = map[string]int{}
	for _, tb := range l.All() {
		f.titles[tb.Title()]++
	}
	ui.ScrollHorizontal(c).TrackScroll(&g.TabScroll).Shrink(1).Children(func() {
		ui.Row(c).AlignItems(ui.Stretch).Children(func() {
			for i, tb := range l.All() {
				a.tabItem(c, f, i, tb)
			}
		})
	})
	if g.TabScroll.MaxX > 0 {
		a.openTabsMenu(c, g)
	}
	if f.dropped != nil {
		d, at := *f.dropped, f.droppedAt
		a.Post(func() { a.moveTabToGroup(w, d.tab, g, at) })
	}
	if f.closed != nil {
		a.closeTabOf(f.closed)
	}
}

// tabItem draws the tab tb, the i-th of the group.
func (a *App) tabItem(c *ui.Context, f *tabBarFrame, i int, tb widgets.Tab) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	g, w := f.g, f.w
	l := &g.Tabs
	on := i == l.ActiveIndex()
	pinned := l.Pinned(tb)
	groups := byConnection(tabPlaces(tb))
	item := ui.ButtonBase(c.Key(tabKey(tb))).Padding(0, 6, 0, 12).Height(f.height).MaxWidth(260).Label(tb.Title()).
		Drag(tabDrag{tb})
	if at, ok := item.DragMissed(); ok && outsideWindow(c, at) {
		a.Post(func() { a.tearOut(w, tb, at) })
	}
	if len(groups) > 0 {
		item.Tooltip(placesTooltip(groups))
	}
	switch {
	case on:
		item.Background(t.Background)
	case item.Hovered():
		item.Background(pal.Hover)
	}
	if on && g.RevealTab {
		item.ScrollIntoView()
		g.RevealTab = false
	}
	hovered := item.Hovered()
	item.Transition(tabMotion)
	// A short line between two tabs in the back; the one in front
	// stands out on its own.
	if next := i + 1; !on && next < l.Len() && next != l.ActiveIndex() {
		item.DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X + r.W - 1, Y: r.Y + r.H/2 - 9, W: 1, H: 18}, t.Border, 0)
		})
	}
	if on {
		// The tab in front carries a line: in the accent where the
		// keys go, gray in a group beside it. Its lighter
		// background alone is too near the others' to find.
		line := t.Accent
		if !f.focusedGroup {
			line = t.TextMuted.Alpha(0.5)
		}
		item.DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 2}, line, 0)
		})
	}
	// A tab dropped on another takes its place, which the side it
	// comes from shows; from another group, it goes before it.
	dragged, over := ui.DragOver[tabDrag](item)
	over = over && dragged.tab != tb && (!l.Contains(dragged.tab) || l.Pinned(dragged.tab) == pinned)
	if d, ok := ui.Drop[tabDrag](item); ok {
		f.dropped, f.droppedAt = &d, i
	}
	item.HandleInput(func(ev ui.InputEvent) bool { return a.closeOnMiddlePress(w, tb, ev) })
	item.Children(func() {
		if over {
			bar := ui.Box(c).Absolute().Top(0).Bottom(0).Width(2).Background(t.Accent)
			if at := l.Index(dragged.tab); at < 0 || at > i {
				bar.Left(0)
			} else {
				bar.Right(0)
			}
		}
		ui.Row(c).Gap(7).Grow(1).Children(func() {
			a.tabContents(c, f, tb, groups, on, hovered, pinned)
		})
	})
	if item.Clicked() {
		a.chooseTab(g, i)
	}
	item.ContextMenu(func(m *ui.Menu) { a.tabMenu(m, w, g, tb, i, on, &f.closed) })
}

// tabContents draws inside a tab: its connections' dots, icon, title,
// marks, and its pin or close button.
func (a *App) tabContents(c *ui.Context, f *tabBarFrame, tb widgets.Tab, groups []connPlaces, on, hovered, pinned bool) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	l := &f.g.Tabs
	if len(groups) > 0 {
		tabDots(c, groups)
	}
	ic := widgets.IconCode
	if i, ok := tb.(widgets.Iconed); ok {
		ic = i.Icon()
	}
	ui.Icon(c, ic).FontSize(widgets.IconSmall).TextColor(pal.Muted)
	ui.Column(c).Shrink(1).Children(func() {
		// The one in front in the text's color, the others
		// muted: the weight stays, so no tab moves as
		// another comes in front.
		txt := ui.Text(c, tb.Title()).SingleLine().FontSize(widgets.TextBody).FontWeight(500)
		if !on && !hovered {
			txt.TextColor(t.Text.Alpha(0.7))
		}
		if sub := placesSubtitle(groups); sub != "" && f.titles[tb.Title()] > 1 {
			// Under the title, and fainter until connected,
			// as the sidebar's.
			col := pal.Muted
			if !anyConnected(groups) {
				col = col.Alpha(0.6)
			}
			ui.Text(c, sub).SingleLine().FontSize(widgets.TextMeta).TextColor(col)
		}
	})
	if n, ok := tb.(widgets.Noted); ok && n.TabNote() != "" {
		ui.Icon(c, widgets.IconLock).FontSize(widgets.IconSmall).TextColor(pal.Muted).Label("No file").Tooltip(n.TabNote())
	}
	var r string
	if m, ok := tb.(widgets.Marked); ok {
		r = m.Mark()
	} else {
		r = tb.CloseReason()
	}
	if r != "" {
		ui.Box(c).Size(6, 6).Radius(3).Background(t.Warning).Tooltip(r)
	}
	if pinned {
		pin := widgets.SmallIconButton(c, widgets.IconPin, "Unpin "+tb.Title()).Tooltip("Pinned: click to unpin")
		if pin.Clicked() {
			a.Post(func() { l.SetPinned(tb, false) }) // after the tabs are drawn
		}
		return
	}
	x := ui.ButtonBase(c).Padding(3).Radius(widgets.RadiusSmall).Label("Close " + tb.Title())
	// A file not saved yet shows a dot where the button
	// is, the button itself once pointed at.
	unsaved := false
	if u, ok := tb.(interface{ Unsaved() bool }); ok && u.Unsaved() && !hovered {
		unsaved = true
		x.Tooltip("Not saved yet")
	}
	if !on && !hovered && !unsaved {
		x.Opacity(0)
	}
	if x.Hovered() {
		x.Background(pal.Hover)
	}
	x.Children(func() {
		if unsaved {
			ui.Box(c).Size(8, 8).Margin(1.5).Radius(widgets.RadiusRound).Background(t.Text)
		} else {
			ui.Icon(c, widgets.IconX).FontSize(widgets.IconSmall).ContentTransition(ui.ContentTransition{})
		}
	})
	if x.Clicked() {
		f.closed = tb
	}
}

// openTabsMenu lists the group's tabs, for a bar too narrow to show them
// all.
func (a *App) openTabsMenu(c *ui.Context, g *panes.Group) {
	l := &g.Tabs
	widgets.IconButton(c, widgets.IconDropdown, "Open Tabs").Menu(func(m *ui.Menu) {
		for i, tb := range l.All() {
			label := tb.Title()
			if sub := tabSubtitle(tb); sub != "" {
				label += " — " + sub
			}
			if m.Item(label).Checked(i == l.ActiveIndex()).Chosen() {
				a.chooseTab(g, i)
				g.RevealTab = true
			}
		}
	})
}

// tabMotion has a tab grow in as it opens and close up as it goes, its
// neighbours sliding over. Its colors change at once: tabs change places
// in front often, by keys as much as clicks.
var tabMotion = ui.ElementTransition{
	Position: true,
	Size:     true,
	Enter:    &ui.Motion{Collapse: true},
	Exit:     &ui.Motion{Collapse: true},
	Duration: 150 * time.Millisecond,
}

// tabDots are a tab's connections, problems first: a dot each, up to
// maxChips, then how many more. A failure says why inside the tab.
func tabDots(c *ui.Context, groups []connPlaces) {
	ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
		for _, g := range groups[:min(maxChips, len(groups))] {
			widgets.ConnDot(c, g.conn)
		}
		if n := len(groups) - maxChips; n > 0 {
			ui.Text(c, fmt.Sprintf("+%d", n)).FontSize(widgets.TextMeta).TextColor(widgets.PaletteOf(c).Muted)
		}
	})
}

// middleButton is the pointer's middle button, as input events number it.
const middleButton = 2

// closeOnMiddlePress closes a tab of w pressed with the middle button,
// and reports whether it took the press; a pinned one stays, saying why,
// as with the close key.
func (a *App) closeOnMiddlePress(w *window, tb widgets.Tab, ev ui.InputEvent) bool {
	if ev.Kind != ui.InputPointerDown || ev.Button != middleButton {
		return false
	}
	if w.pinned(tb) {
		a.sayPinned(tb)
		return true
	}
	a.Post(func() { a.closeTabOf(tb) })
	return true
}

// tabDrag is a tab dragged along a tab bar, to another group's, or to a
// side of a group.
type tabDrag struct{ tab widgets.Tab }

// tabMenu is a tab's menu; Close sets closed to the tab.
func (a *App) tabMenu(m *ui.Menu, w *window, g *panes.Group, tb widgets.Tab, i int, on bool, closed *widgets.Tab) {
	if q, ok := tb.(*query.Tab); ok && q.Path != "" && m.Item("Rename…").Chosen() {
		a.askRename(q.Conn.Project, q.Path)
	}
	if q, ok := tb.(*query.Tab); ok && m.Item("Duplicate").Chosen() {
		a.Post(func() { a.duplicateQuery(q) })
	}
	pinned := g.Tabs.Pinned(tb)
	pin := "Pin"
	if pinned {
		pin = "Unpin"
	}
	if m.Item(pin).Chosen() {
		a.Post(func() { g.Tabs.SetPinned(tb, !pinned) }) // after the tabs are drawn
	}
	if widgets.MenuItem(m.Item("Move to New Window"), widgets.When(a.current != a.main && w.tabCount() == 1, "This is the only tab in this window")).Chosen() {
		a.Post(func() { a.moveToWindow(tb, nil) })
	}
	if a.current != a.main && m.Item("Move to Main Window").Chosen() {
		a.Post(func() { a.moveToWindow(tb, a.main) })
	}
	m.Separator()
	_, isQuery := tb.(*query.Tab)
	for _, s := range []struct {
		label, id string
		d         panes.Direction
	}{{"Split Right", keymap.SplitRight, panes.Right}, {"Split Down", keymap.SplitDown, panes.Down}} {
		if widgets.MenuItem(keymap.Item(m.Item(s.label), s.id), widgets.When(g.Tabs.Len() == 1 && !isQuery, "Open another tab to split this pane")).Chosen() {
			a.Post(func() {
				g.Tabs.Select(tb)
				a.splitTab(w, g, s.d)
			})
		}
	}
	if groups := w.panes.Groups(); len(groups) > 1 {
		m.Submenu("Move to Group", func(m *ui.Menu) {
			for n, to := range groups {
				label := fmt.Sprintf("Group %d", n+1)
				if front := to.Tabs.Active(); front != nil {
					label += " — " + front.Title()
				}
				if widgets.MenuItem(m.Item(label), widgets.When(to == g, "Already in this group")).Chosen() {
					a.Post(func() { a.moveTabToGroup(w, tb, to, to.Tabs.Len()) })
				}
			}
		})
		if keymap.Item(m.Item("Close Group"), keymap.ClosePane).Chosen() {
			a.Post(func() { w.closeGroup(g) })
		}
	}
	m.Separator()
	if keymap.Item(m.Item("Close"), keymap.CloseTab).Chosen() {
		*closed = tb
	}
	for _, bulk := range bulkCloses(tb, i) {
		if widgets.MenuItem(m.Item(bulk.label), widgets.When(!anyUnpinned(g, bulk.which), "No unpinned tabs to close")).Chosen() {
			a.closeTabs(g, bulk.which)
		}
	}
	m.Separator()
	if widgets.MenuItem(keymap.Item(m.Item("Reopen Closed Tab"), keymap.ReopenTab), widgets.When(len(a.closedTabs) == 0, "No closed tabs to reopen")).Chosen() {
		a.Post(a.reopenTab)
	}
}

// bulkClose is a command closing several tabs of a group: those which
// says, of those not pinned.
type bulkClose struct {
	label, command string // in a tab's menu, in the palette
	which          func(i int, t widgets.Tab) bool
}

// bulkCloses are the commands closing others than tab tb, at i, those to
// its right, or all.
func bulkCloses(tb widgets.Tab, i int) []bulkClose {
	return []bulkClose{
		{"Close Others", "Close Other Tabs", func(_ int, t widgets.Tab) bool { return t != tb }},
		{"Close to the Right", "Close Tabs to the Right", func(j int, _ widgets.Tab) bool { return j > i }},
		{"Close All", "Close All Tabs", func(int, widgets.Tab) bool { return true }},
	}
}

// anyUnpinned reports whether a tab of a group not pinned is one which
// says.
func anyUnpinned(g *panes.Group, which func(i int, t widgets.Tab) bool) bool {
	for j, t := range g.Tabs.All() {
		if !g.Tabs.Pinned(t) && which(j, t) {
			return true
		}
	}
	return false
}

// closeTabs closes the tabs of a group which says, but the pinned ones,
// from the right.
func (a *App) closeTabs(g *panes.Group, which func(i int, t widgets.Tab) bool) {
	a.Post(func() {
		var tabs []widgets.Tab
		for j, t := range slices.Backward(g.Tabs.Tabs()) {
			if !g.Tabs.Pinned(t) && which(j, t) {
				tabs = append(tabs, t)
			}
		}
		a.closeTogether(tabs)
	})
}

// closeTogether closes tabs, the first first, once the user agrees to what
// closing them loses, asked once for them all, and at once when none
// loses anything; one closed meanwhile is skipped. Reopen Closed Tab opens
// them again, the last first.
func (a *App) closeTogether(tabs []widgets.Tab) {
	if len(tabs) == 0 {
		return
	}
	end := func() {
		for _, t := range tabs {
			if w, g, at, ok := a.removeTab(t); ok {
				t.Close()
				a.rememberClosed(t, w, g, at)
			}
		}
	}
	title := "Close " + widgets.Count(len(tabs), "tab") + "?"
	if len(tabs) == 1 {
		title = "Close " + tabs[0].Title() + "?"
	}
	a.requestEnd(endClose, title, "", tabs, nil, end)
}

// tabKey identifies a tab among the elements of the frame.
func tabKey(t widgets.Tab) string { return fmt.Sprintf("tab-%p", t) }
