package app

import (
	"fmt"
	"path"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The navigator's filter is a view of its two trees: navShown and
// navShownRoots give each outline the rows whose names hold the text
// typed and the rows that hold such rows, and the trees' keys, menus and
// drags work on what shows. Only what is known is searched: walking a closed
// node reads nothing (navChildren), so no connection is opened and no
// catalog read to be matched. The one exception: an open bucket folder
// listed past the cap lists the names starting with the text once typing
// pauses (navstoragefilter.go).

// navName is what a node shows as its name: "" for a section, a folder of
// a schema and a note, which have none of their own.
func (a *App) navName(n navNode) string {
	switch n.kind {
	case nodeConn:
		if cn := a.connByID(n.conn); cn != nil {
			return cn.Config.Name
		}
	case nodeConnFolder, nodeFileFolder:
		return path.Base(n.name)
	case nodeQueryFile, nodeDashboard, nodeModel:
		if p := a.projectByDir(n.projectDir); p != nil {
			s, _ := sectionOf(n)
			return a.fileName(p, s, n.name)
		}
	case nodeBookmark:
		if p := a.projectByDir(n.projectDir); p != nil {
			b, _ := a.bookmark(p, n)
			return b.Name
		}
	case nodeCredential, nodeBucketFolder, nodeBucketFile:
		return a.storageName(n)
	case nodeDatabase, nodeDocDatabase:
		return n.database
	case nodeDocCollection:
		return n.name
	case nodeSchema:
		return n.schema
	case nodeObject:
		return n.name
	case nodeItem, nodeColumn:
		_, name, _ := strings.Cut(n.name, "\x00")
		return name
	}
	return ""
}

// navMatches reports whether the filter's text is in a node's name, or in
// the name of a node above it: what matches shows all it holds, as a
// connection its tables. A node says what is above it in its own fields.
func (a *App) navMatches(n navNode) bool {
	has := func(s string) bool { return s != "" && strings.Contains(strings.ToLower(s), a.nav.needle) }
	if n.conn == "" {
		if n.kind == nodeConnFolder || n.kind == nodeFileFolder {
			return has(n.name) // its own name and its folders'
		}
		return has(a.navName(n))
	}
	cn := a.connByID(n.conn)
	if cn == nil {
		return false
	}
	if has(cn.Config.Name) || has(cn.Config.Folder) || has(n.database) || has(n.schema) {
		return true
	}
	switch n.kind {
	case nodeObject, nodeDocCollection:
		return has(n.name)
	case nodeItem:
		return has(a.navName(n))
	case nodeColumn, nodeFolder:
		// A table's columns and partitions show with it; a column is not
		// matched by its own name, which is read only as its table opens.
		table, _, _ := strings.Cut(n.name, "\x00")
		return has(table)
	}
	return false
}

// navHolds reports whether a node under n matches, among those known:
// down to the tables and the files, not into a table's columns.
func (a *App) navHolds(n navNode) bool {
	switch n.kind {
	case nodeObject, nodeItem, nodeColumn, nodeInfo, nodeQueryFile, nodeDashboard, nodeModel, nodeBookmark, nodeDocCollection, nodeDocIndex, nodeBucketFile:
		return false
	}
	// Asked of a node by each row above it: answered once a frame.
	if held, ok := a.nav.holds[n]; ok {
		return held
	}
	held := false
	for _, ch := range a.navChildren(n) {
		if isMatchesNote(ch) || ch.kind != nodeInfo && (a.navMatches(ch) || a.navHolds(ch)) {
			held = true
			break
		}
	}
	a.nav.holds[n] = held
	return held
}

// navKeep leaves, of nodes, those the filter shows.
func (a *App) navKeep(nodes []navNode) []navNode {
	out := make([]navNode, 0, len(nodes))
	for _, n := range nodes {
		if isMatchesNote(n) || n.kind != nodeInfo && (a.navMatches(n) || a.navHolds(n)) {
			out = append(out, n)
		}
	}
	return out
}

// navShownRoots are a pane's roots under the filter: the database tree's,
// or those of the projects' files.
func (a *App) navShownRoots(files bool) []navNode {
	if a.nav.needle == "" {
		return a.paneRoots(files)
	}
	return a.navKeep(a.paneRoots(files))
}

// navShown are a node's children under the filter: all of them under a
// node that matches, else those that match or hold a match.
func (a *App) navShown(n navNode) []navNode {
	kids := a.navChildren(n)
	if kids == nil || a.nav.needle == "" || a.navMatches(n) { // nil: a leaf, as a note
		return kids
	}
	return a.navKeep(kids)
}

// navFilterSync takes up the text typed: the nodes above each match are
// opened, so that it shows, from the trees as open as they were before the
// filter; cleared, they are that again, and the row chosen meanwhile is
// brought into view.
func (a *App) navFilterSync() {
	if a.nav.holds == nil {
		a.nav.holds = map[navNode]bool{}
	}
	clear(a.nav.holds)
	raw := a.nav.filter.Peek()
	a.storageFilterSync(strings.TrimSpace(raw))
	needle := strings.ToLower(strings.TrimSpace(raw))
	if needle == a.nav.needle {
		return
	}
	panes := a.nav.panes()
	if a.nav.needle == "" {
		a.nav.openBefore = nil
		for _, pane := range panes {
			a.nav.openBefore = append(a.nav.openBefore, pane.open.PeekKeys()...)
		}
	}
	// The row chosen under the filter, in the pane that had the keys.
	var chosen *navNode
	if n, ok := panes[b2i(a.nav.inFiles)].chosen(); ok && n.kind != nodeInfo {
		chosen = &n
	}
	a.nav.needle = needle
	a.nav.needleSig.Set(needle)
	for _, pane := range panes {
		pane.open.Clear()
	}
	for _, n := range a.nav.openBefore {
		a.nav.expand(n)
	}
	if needle == "" {
		a.nav.openBefore = nil
		if chosen != nil {
			a.nav.revealNode(chosen)
			a.bumpReveal()
		}
		return
	}
	var down func(n navNode)
	down = func(n navNode) {
		if !a.navHolds(n) {
			return
		}
		a.nav.expand(n)
		for _, ch := range a.navChildren(n) {
			down(ch)
		}
	}
	for _, files := range []bool{false, true} {
		for _, root := range a.paneRoots(files) {
			down(root)
		}
	}
	a.nav.revealNode(nil)
	a.nav.pickMatch = true
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// navPickMatch chooses the first row that matches by its own name, once
// the trees show the filter's rows, the files' before the database
// tree's, as they show: ↵ in the box then opens it.
func (a *App) navPickMatch() {
	if !a.nav.pickMatch {
		return
	}
	a.nav.pickMatch = false
	panes := a.nav.panes()
	for _, i := range [2]int{1, 0} {
		pane := panes[i]
		for r := range pane.Rows() {
			n := pane.Item(r)
			if n.kind != nodeColumn && strings.Contains(strings.ToLower(a.navName(n)), a.nav.needle) {
				pane.selectNode(n)
				a.nav.setInFiles(i == 1)
				return
			}
		}
	}
}

var navMatchStyle = style.Of(
	style.Underline(true),
	style.DecorationColor(style.Palette.Warning),
	style.DecorationThickness(2),
	style.UnderlineOffset(3),
)

func navMatchAt(name, needle string) int {
	low := strings.ToLower(name)
	// A name whose lower case is another length cannot be cut by it.
	if needle != "" && len(low) == len(name) {
		return strings.Index(low, needle)
	}
	return -1
}

func navMatchSpans(name, needle string) []ui.Span {
	at := navMatchAt(name, needle)
	if at < 0 {
		return []ui.Span{{Text: name}}
	}
	end := at + len(needle)
	return []ui.Span{
		{Text: name[:at]},
		{Text: name[at:end], Style: navMatchStyle},
		{Text: name[end:]},
	}
}

func navNameTextOf[V ui.StringValue](a *App, name V, read func() string) ui.Element {
	box := ui.Row().Style(style.MinWidth(0), style.Align(style.Center))
	box.Children(func() {
		ui.DynamicOn(func() bool {
			return navMatchAt(read(), a.nav.needleSig.Get()) >= 0
		}, func(matched bool) {
			if !matched {
				ui.Text(name).Style(style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
				return
			}
			ui.Spans(func() []ui.Span {
				return navMatchSpans(read(), a.nav.needleSig.Get())
			}).Label(name).Style(style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
		})
	})
	return box
}

// navNameText is a row's name, with the letters the filter matched
// underlined in the warning's color: why the row shows reads at a glance.
// A line and not a background, which is as tall as the row's text and
// reads as heavy as the chosen row's tint. Plain ui.Text is used whenever
// there is no match so ui.Spans's pointer handler does not block tree row
// drags.
func (a *App) navNameText(name string) ui.Element {
	return navNameTextOf(a, name, func() string { return name })
}

// navNameTextFn is navNameText for a row whose name changes reactively.
func (a *App) navNameTextFn(name func() string) ui.Element {
	return navNameTextOf(a, name, name)
}

// navCount is the count beside a heading of n things: nothing for none,
// and under a filter that leaves fewer, how many of them show.
func (a *App) navCount(heading navNode, n int) string {
	if n == 0 {
		return ""
	}
	if a.nav.needle != "" {
		if shown := a.navShownUnder(heading); shown < n {
			return fmt.Sprintf("%d/%d", shown, n)
		}
	}
	return fmt.Sprint(n)
}

// navShownUnder counts what the filter shows under a heading, through the
// folders of connections, which a section's count does not count.
func (a *App) navShownUnder(heading navNode) int {
	shown := 0
	for _, ch := range a.navShown(heading) {
		switch ch.kind {
		case nodeInfo:
		case nodeConnFolder:
			shown += a.navShownUnder(ch)
		default:
			shown++
		}
	}
	return shown
}

// navFilterBox is the navigator's filter, under its bar: ↵ opens the row
// chosen, ↓ goes on to its pane, Esc clears it.
func (a *App) navFilterBox(w *window) {
	ui.Row().Style(style.Padding(widgets.Pad(0, widgets.SpaceSM, widgets.SpaceSM))).Children(func() {
		in := widgets.SearchBox(a.nav.filter, "Filter by name", 0)
		in.Label("Filter the navigator").
			Tooltip("Show the connections, tables, files, dashboards and models whose names hold what you type")
		keymap.InterceptPending(in.Element)
		in.OnSubmit(func() {
			// The match chosen is in the pane navPickMatch found it in.
			pane := a.nav.panes()[b2i(a.nav.inFiles)]
			if n, ok := pane.chosen(); ok {
				a.activate(n)
			}
		})
		in.OnShortcut(0, ui.KeyDown, func() {
			// To the pane of the match chosen; with nothing typed, to
			// the one under the box, the files'.
			w.requestFocus([2]host.FocusTarget{host.FocusNav, host.FocusNavFiles}[b2i(a.nav.inFiles || a.nav.needle == "")])
		})
		host.OnFocusTarget(a, host.FocusNavFilter, func() bool {
			in.Focus()
			return true
		})
	})
}

// navNoMatch says that the filter leaves nothing, what it did not search,
// and the way out: in place of the two panes, which have no rows to show.
func (a *App) navNoMatch() {
	ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceXXL, widgets.SpaceLG, widgets.SpaceLG)), style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
		ui.Icon(widgets.IconSearch).Style(style.FontSize(widgets.IconLarge), style.TextColor(widgets.MutedColor()), style.Margin(0, 0, 4, 0))
		ui.Text(func() string {
			return "No matches for “" + strings.TrimSpace(a.nav.filter.Get()) + "”"
		}).Style(style.TextAlign(style.Center))
		ui.Text(func() string {
			a.connsVer.Get()
			for _, cn := range a.conns {
				a.TrackConn(cn)
			}
			return a.navUnsearched()
		}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.TextAlign(style.Center))
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Margin(6, 0, 0, 0)).Children(func() {
			ui.Button("Clear Filter").OnClick(func() {
				a.nav.filter.Set("")
			})
			widgets.Keycap("Esc")
		})
	})
}

// navUnsearched says which tables the filter could not match: those of the
// connections not opened, whose names are not known.
func (a *App) navUnsearched() string {
	closed := 0
	for _, cn := range a.conns {
		if cn.Status != connection.StatusConnected {
			closed++
		}
	}
	switch {
	case closed == 0:
		return "Tables not listed yet were not searched."
	case closed == len(a.conns):
		return "No connection is open, so no tables were searched."
	}
	return fmt.Sprintf("%s not open: %s tables were not searched.", widgets.Count(closed, "connection"), map[bool]string{true: "its", false: "their"}[closed == 1])
}
