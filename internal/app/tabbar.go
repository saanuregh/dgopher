package app

import (
	"fmt"
	"slices"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) tabBar(w *window, g *panes.Group) {
	l := &g.Tabs
	// A tab names its connection under its title only where another
	// shares the title, as two query-1.sql: its dot and tooltip say it
	// otherwise, and the status bar for the one in front.
	dupTitle := func(title string) bool {
		n := 0
		for _, tb := range l.Tabs() {
			if tb.Title() == title {
				n++
				if n > 1 {
					return true
				}
			}
		}
		return false
	}
	sel := ui.NewSignal(max(0, ui.Untrack(l.ActiveIndex)))
	ui.Watch(l.ActiveIndex, func(i, _ int) {
		if i >= 0 && sel.Peek() != i {
			sel.Set(i)
		}
	})
	ui.ScrollView().Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Shrink(1)).TrackScroll(g.TabScroll).Children(func() {
		tabs := ui.TabsBase(sel)
		tabs.List.Label("Open tabs").Style(style.Align(style.Stretch)).OnChange(func() {
			a.chooseTab(w, g, sel.Peek())
		}).Children(func() {
			ui.For(l.Tabs, func(tb widgets.Tab) widgets.Tab { return tb }, func(tb widgets.Tab) {
				a.tabItem(w, g, tabs, tb, dupTitle)
			})
		})
	})
	ui.Show(func() bool { return g.TabScroll.MaxX() > 0 }, func() {
		a.openTabsMenu(w, g)
	})
}

// tabItem mounts the tab tb in group g of window w.
func (a *App) tabItem(w *window, g *panes.Group, tabs *ui.TabsParts, tb widgets.Tab, dupTitle func(string) bool) {
	c := ui.Current()
	l := &g.Tabs
	hovered := ui.NewSignal(false)
	// dragSide is -1 for left drop indicator, +1 for right, 0 for none.
	dragSide := ui.NewSignal(0)
	isOn := func() bool { return l.Active() == tb }
	isPinned := func() bool { return l.Pinned(tb) }

	item := tabs.Tab().Key(tabKey(tb)).Style(
		style.Padding(widgets.Pad(0, widgets.SpaceSM, 0, widgets.SpaceMD)),
		style.Height(func() float32 { return barHeightFor(c) }),
		style.MaxWidth(260),
		tabMotion,
		style.Dynamic(func() style.Attr {
			if isOn() {
				return style.Background(style.Palette.Background)
			}
			return style.Hover(style.Background(widgets.PaletteFor(c).Hover))
		}),
	).Label(tb.Title).Drag(tabDrag{tb}).
		OnHover(hovered.Set).
		OnDragMissed(func(at ui.Point) {
			if outsideWindow(c, at) {
				a.Post(func() { a.tearOut(w, tb, at) })
			}
		}).
		Tooltip(func() string {
			groups := byConnection(tabPlaces(tb))
			for _, grp := range groups {
				a.TrackConn(grp.conn)
			}
			return placesTooltip(groups)
		})

	ui.Watch(func() bool { return isOn() && g.RevealTab.Get() }, func(reveal, _ bool) {
		if reveal {
			item.ScrollIntoView(ui.ScrollIntoViewOptions{})
			g.RevealTab.Set(false)
		}
	})

	// Repaint the active indicator or separator whenever active tab, tab
	// order, or group focus changes.
	var showSep, showLine, focusedLine bool
	ui.Effect(func() {
		on := isOn()
		i := l.Index(tb)
		act := l.ActiveIndex()
		n := l.Len()
		showSep = !on && i >= 0 && i+1 < n && i+1 != act
		showLine = on
		focusedLine = w.panes.Focused() == g
		item.Repaint()
	})
	item.DrawOver(func(p *ui.Painter, r ui.Rect) {
		th := p.Theme()
		// A short line between two tabs in the back; the one in front
		// stands out on its own.
		if showSep {
			p.Fill(ui.Rect{X: r.X + r.W - 1, Y: r.Y + r.H/2 - 9, W: 1, H: 18}, th.Border, 0)
		}
		if showLine {
			// The tab in front carries a line: in the accent where the
			// keys go, gray in a group beside it. Its lighter
			// background alone is too near the others' to find.
			line := th.Accent
			if !focusedLine {
				line = th.TextMuted.Alpha(0.5)
			}
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 2}, line, 0)
		}
	})

	// A tab dropped on another takes its place, which the side it
	// comes from shows; from another group, it goes before it.
	canDrop := func(d tabDrag) bool {
		return d.tab != tb && (!l.Contains(d.tab) || l.Pinned(d.tab) == l.Pinned(tb))
	}
	item.OnDragOver(func(d tabDrag, over bool) {
		if !over || !canDrop(d) {
			dragSide.Set(0)
			return
		}
		i := l.Index(tb)
		if at := l.Index(d.tab); at < 0 || at > i {
			dragSide.Set(-1)
		} else {
			dragSide.Set(1)
		}
	}).OnDrop(func(d tabDrag, _ ui.Point) {
		dragSide.Set(0)
		if !canDrop(d) {
			return
		}
		if i := l.Index(tb); i >= 0 {
			a.Post(func() { a.moveTabToGroup(w, d.tab, g, i) })
		}
	})

	item.ObserveInput(func(ev ui.InputEvent) {
		a.closeOnMiddlePress(w, tb, ev)
	})
	item.Children(func() {
		ui.DynamicOn(dragSide.Get, func(side int) {
			if side == 0 {
				return
			}
			edge := style.Right(0)
			if side < 0 {
				edge = style.Left(0)
			}
			ui.Box().Style(style.Position(style.Absolute), style.Top(0), style.Bottom(0), edge, style.Width(2), style.Background(style.Palette.Accent))
		})
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Grow(1)).Children(func() {
			a.tabContents(g, tb, dupTitle, isOn, hovered, isPinned)
		})
	})
	item.ContextMenu(func(m *ui.Menu) { a.tabMenu(m, w, g, tb) })
}

// tabContents mounts inside a tab: its connections' dots, icon, title,
// marks, and its pin or close button.
func (a *App) tabContents(g *panes.Group, tb widgets.Tab, dupTitle func(string) bool, isOn func() bool, hovered *ui.Signal[bool], isPinned func() bool) {
	c := ui.Current()
	l := &g.Tabs
	a.tabDotsView(tb)

	ic := widgets.IconCode
	if i, ok := tb.(widgets.Iconed); ok {
		ic = i.Icon()
	}
	ui.Icon(ic).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor()))

	ui.Column().Style(style.Shrink(1)).Children(func() {
		// The one in front in the text's color, the others
		// muted: the weight stays, so no tab moves as
		// another comes in front.
		ui.Text(tb.Title).Style(
			style.SingleLine(true),
			widgets.FontSize(widgets.TextBody),
			style.FontWeight(500),
			style.TextColor(func() style.Color {
				if !isOn() && !hovered.Get() {
					return style.Palette.Text.Alpha(0.7)
				}
				return style.Palette.Text
			}),
		)
		subText := func() string {
			if !dupTitle(tb.Title()) {
				return ""
			}
			groups := byConnection(tabPlaces(tb))
			for _, grp := range groups {
				a.TrackConn(grp.conn)
			}
			return placesSubtitle(groups)
		}
		ui.Show(func() bool { return subText() != "" }, func() {
			// Under the title, and fainter until connected,
			// as the sidebar's.
			ui.Text(subText).Style(
				style.SingleLine(true),
				widgets.FontSize(widgets.TextMeta),
				style.TextColor(func() style.Color {
					col := widgets.PaletteFor(c).Muted
					groups := byConnection(tabPlaces(tb))
					for _, grp := range groups {
						a.TrackConn(grp.conn)
					}
					if !anyConnected(groups) {
						return col.Alpha(0.6)
					}
					return col
				}),
			)
		})
	})

	if n, ok := tb.(widgets.Noted); ok {
		ui.Show(func() bool { return n.TabNote() != "" }, func() {
			ui.Icon(widgets.IconLock).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor())).Label("No file").Tooltip(n.TabNote)
		})
	}
	markReason := func() string {
		if m, ok := tb.(widgets.Marked); ok {
			return m.Mark()
		}
		return tb.CloseReason()
	}
	ui.Show(func() bool { return markReason() != "" }, func() {
		ui.Box().Style(style.Width(6), style.Height(6), style.Radius(widgets.RadiusRound), style.Background(style.Palette.Warning)).Tooltip(markReason)
	})

	ui.Show(isPinned, func() {
		widgets.SmallIconButton(widgets.IconPin, "").Label(func() string { return "Unpin " + tb.Title() }).
			Tooltip("Pinned: click to unpin").
			OnClick(func() { a.Post(func() { l.SetPinned(tb, false) }) })
	}, func() {
		unsavedTab, hasUnsaved := tb.(interface{ Unsaved() bool })
		isUnsaved := func() bool { return hasUnsaved && unsavedTab.Unsaved() && !hovered.Get() }
		x := ui.ButtonBase().Style(
			style.Padding(widgets.Pad(widgets.SpaceXS)),
			style.Radius(widgets.RadiusSmall),
			ui.LiveOpacity(func() float32 {
				if !isOn() && !hovered.Get() && !isUnsaved() {
					return 0
				}
				return 1
			}),
			style.Dynamic(func() style.Attr {
				return style.Hover(style.Background(widgets.PaletteFor(c).Hover))
			}),
		).Label(func() string { return "Close " + tb.Title() }).
			Tooltip(func() string {
				if isUnsaved() {
					return "Not saved yet"
				}
				return ""
			}).
			OnClick(func() { a.closeTabOf(tb) })
		x.Children(func() {
			ui.Show(isUnsaved, func() {
				ui.Box().Style(style.Width(8), style.Height(8), style.Margin(1.5), style.Radius(widgets.RadiusRound), style.Background(style.Palette.Text))
			}, func() {
				ui.Icon(widgets.IconX).Style(style.FontSize(widgets.IconSmall)).ContentTransition(ui.ContentTransition{})
			})
		})
	})
}

// openTabsMenu lists the group's tabs, for a bar too narrow to show them
// all.
func (a *App) openTabsMenu(w *window, g *panes.Group) {
	l := &g.Tabs
	widgets.IconButton(widgets.IconDropdown, "Open Tabs").Menu(func(m *ui.Menu) {
		for i, tb := range l.All() {
			i := i
			label := tb.Title()
			if sub := tabSubtitle(tb); sub != "" {
				label += " — " + sub
			}
			m.Item(label).Checked(i == l.ActiveIndex()).OnClick(func() {
				a.chooseTab(w, g, i)
				g.RevealTab.Set(true)
			})
		}
	})
}

// tabMotion has a tab grow in as it opens and close up as it goes, its
// neighbours sliding over. Its colors change at once: tabs change places
// in front often, by keys as much as clicks.
var tabMotion = style.Of(
	ui.Animate(&ui.Transition{
		Position:  true,
		Size:      true,
		Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut},
	}),
	style.Enter(style.Collapse(true)),
	style.Exit(style.Collapse(true)),
)

// tabDotsView mounts a tab's connection dots, problems first: a dot each,
// up to maxChips, then how many more.
func (a *App) tabDotsView(tb widgets.Tab) {
	connKey := func() string {
		groups := byConnection(tabPlaces(tb))
		if len(groups) == 0 {
			return ""
		}
		var b string
		for _, grp := range groups {
			a.TrackConn(grp.conn)
			b += grp.conn.Config.ID + "\x00"
		}
		return b
	}
	ui.DynamicOn(connKey, func(k string) {
		if k == "" {
			return
		}
		groups := ui.Untrack(func() []connPlaces { return byConnection(tabPlaces(tb)) })
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXXS)), style.Align(style.Center)).Children(func() {
			for _, grp := range groups[:min(maxChips, len(groups))] {
				widgets.ConnDot(grp.conn, host.ConnStatus(a, grp.conn))
			}
			if n := len(groups) - maxChips; n > 0 {
				ui.Textf("+%d", n).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
			}
		})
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

// tabMenu is a tab's menu.
func (a *App) tabMenu(m *ui.Menu, w *window, g *panes.Group, tb widgets.Tab) {
	i := g.Tabs.Index(tb)
	if q, ok := tb.(*query.Tab); ok && q.Path != "" {
		m.Item("Rename…").OnClick(func() {
			a.askRename(q.Conn.Project, q.Path)
		})
	}
	if q, ok := tb.(*query.Tab); ok {
		m.Item("Duplicate").OnClick(func() {
			a.Post(func() { a.duplicateQueryIn(w, q) })
		})
	}
	pinned := g.Tabs.Pinned(tb)
	pin := "Pin"
	if pinned {
		pin = "Unpin"
	}
	m.Item(pin).OnClick(func() {
		a.Post(func() { g.Tabs.SetPinned(tb, !pinned) })
	})
	widgets.MenuItem(m.Item("Move to New Window"), widgets.When(w != a.main && w.tabCount() == 1, "This is the only tab in this window")).
		OnClick(func() { a.Post(func() { a.moveToWindow(tb, nil) }) })
	if w != a.main {
		m.Item("Move to Main Window").OnClick(func() {
			a.Post(func() { a.moveToWindow(tb, a.main) })
		})
	}
	m.Separator()
	_, isQuery := tb.(*query.Tab)
	for _, s := range []struct {
		label, id string
		d         panes.Direction
	}{{"Split Right", keymap.SplitRight, panes.Right}, {"Split Down", keymap.SplitDown, panes.Down}} {
		s := s
		widgets.MenuItem(keymap.Item(m.Item(s.label), s.id), widgets.When(g.Tabs.Len() == 1 && !isQuery, "Open another tab to split this pane")).
			OnClick(func() {
				a.Post(func() {
					g.Tabs.Select(tb)
					a.splitTab(w, g, s.d)
				})
			})
	}
	if groups := w.panes.Groups(); len(groups) > 1 {
		m.Submenu("Move to Group", func(m *ui.Menu) {
			for n, to := range groups {
				to := to
				label := fmt.Sprintf("Group %d", n+1)
				if front := to.Tabs.Active(); front != nil {
					label += " — " + front.Title()
				}
				widgets.MenuItem(m.Item(label), widgets.When(to == g, "Already in this group")).
					OnClick(func() { a.Post(func() { a.moveTabToGroup(w, tb, to, to.Tabs.Len()) }) })
			}
		})
		keymap.Item(m.Item("Close Group"), keymap.ClosePane).OnClick(func() {
			a.Post(func() { w.closeGroup(g) })
		})
	}
	m.Separator()
	keymap.Item(m.Item("Close"), keymap.CloseTab).OnClick(func() {
		a.closeTabOf(tb)
	})
	for _, bulk := range bulkCloses(tb, i) {
		bulk := bulk
		widgets.MenuItem(m.Item(bulk.label), widgets.When(!anyUnpinned(g, bulk.which), "No unpinned tabs to close")).
			OnClick(func() { a.closeTabs(g, bulk.which) })
	}
	m.Separator()
	widgets.MenuItem(keymap.Item(m.Item("Reopen Closed Tab"), keymap.ReopenTab), widgets.When(len(a.closedTabs) == 0, "No closed tabs to reopen")).
		OnClick(func() { a.Post(a.reopenTab) })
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
