package app

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/lists"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// paletteItem is a command or a place of the command palette.
type paletteItem struct {
	title  string
	detail string
	// key is the keymap command whose keys the row shows, "" for none.
	key string
	// keys are the keys the row shows when it has no command, as "⌥↵".
	keys  string
	group string
	icon  *ui.SVG
	// conn is the connection a row is of, which then shows its badge in
	// place of the icon, as the navigator has it.
	conn *connection.Conn
	// engine shows its badge, for a row of a connection not made yet.
	engine db.Engine
	// stay leaves the palette open once the row is chosen: what it starts
	// shows there, as a server's databases once it has connected.
	stay  bool
	run   func()
	score int
}

// paletteRows is about the rows the palette shows at once, which Page Up
// and Page Down move by.
const paletteRows = 10

type paletteState struct {
	open   *ui.Signal[bool]
	query  *ui.Signal[string]
	items  []paletteItem
	shown  []paletteItem
	shownQ string
	index  *ui.Signal[int]
	ver    *ui.Signal[uint64]
	tables bool // opened with ⌘P: tables first
	places bool // opened to choose where a new editor opens (newEditor)
	// placesOf is what the places listed were made of, to list them again
	// when it changes, as a server connects (listPlaces).
	placesOf string
	// urls is Open URL (openURLPalette): its rows are made from what is
	// typed, under heading, or message says why there are none.
	urls             bool
	heading, message string
	// label and hint name a picker whose rows are given, as the
	// connections an import can go into (importURL), "" for the palette's.
	label, hint string
}

type paletteRow struct {
	idx  int
	item paletteItem
}

func newPaletteState() *paletteState {
	return &paletteState{
		open:   ui.NewSignal(true),
		query:  ui.NewSignal(""),
		shownQ: "\x00",
		index:  ui.NewSignal(0),
		ver:    ui.NewSignal[uint64](0),
	}
}

func (p *paletteState) ensure() {
	if p.open == nil {
		p.open = ui.NewSignal(true)
	}
	if p.query == nil {
		p.query = ui.NewSignal("")
	}
	if p.index == nil {
		p.index = ui.NewSignal(0)
	}
	if p.ver == nil {
		p.ver = ui.NewSignal[uint64](0)
	}
}

func (a *App) openPalette(tables bool) {
	p := newPaletteState()
	p.tables = tables
	p.items = a.paletteItems(tables)
	a.dialogSlots.palette.Set(p)
	for _, pr := range a.projects {
		a.ScanQueries(pr, false)
	}
}

func (a *App) openURLsInPalette() {
	p := newPaletteState()
	p.urls = true
	a.dialogSlots.palette.Set(p)
}

func (a *App) openPalettePicker(label, hint string, items []paletteItem) {
	p := newPaletteState()
	p.label, p.hint, p.items = label, hint, items
	a.dialogSlots.palette.Set(p)
}

func (p *paletteState) refreshFiles(a *App) {
	p.ensure()
	if p.places || p.urls || p.label != "" {
		return
	}
	p.items = a.paletteItems(p.tables)
	p.shownQ = "\x00"
	p.ver.Set(p.ver.Peek() + 1)
}

// paletteItems lists the commands, the tables of the connections and the
// query files of the projects.
func (a *App) paletteItems(tablesFirst bool) []paletteItem {
	cmds := a.commandItems()
	conns, tables := a.connectionItems()
	snippets := a.snippetItems()
	if q, ok := a.ActiveTab().(*query.Tab); ok {
		cmds = append(cmds, paletteItem{title: "Save As…", detail: "a copy of the editor under another name", key: keymap.SaveAs, group: "Command", icon: widgets.IconSave, run: func() { a.SaveSQLFile(q, true) }},
			paletteItem{title: "Save as Snippet…", group: "Command", icon: widgets.IconSave, run: func() { a.AskSnippet(q) }},
			paletteItem{title: "Add to Dashboard…", detail: "the statement at the caret, as a panel", group: "Command", icon: widgets.IconLayers, run: func() { a.openAddToDashboard(q) }})
	}
	cmds = append(cmds, a.commandRows(tourCommand, customizeKeysCommand, keymap.OpenKeymap)...)
	projectCmds, files := a.projectItems()
	cmds = append(cmds, projectCmds...)
	if tablesFirst {
		return slices.Concat(tables, files, conns, snippets, cmds)
	}
	return slices.Concat(cmds, snippets, conns, tables, files)
}

// commandItems are the palette's commands up to the active tab's: the
// tab's own first, as they are the ones at hand, then the app's, those of
// the active connection, and those of the tabs.
func (a *App) commandItems() []paletteItem {
	var cmds []paletteItem
	if t, ok := a.ActiveTab().(widgets.Commander); ok {
		for _, cmd := range t.Commands() {
			cmds = append(cmds, paletteItem{title: cmd.Title, detail: cmd.Detail, key: cmd.Key, group: "Command", icon: cmd.Icon, run: cmd.Run})
		}
	}
	cmds = append(cmds, a.commandRows(keymap.NewConnection, findLocalCommand, importDBeaverCommand, keymap.History, keymap.AuditLog, keymap.PendingTransactions,
		keymap.ShowLatestError, keymap.ToggleNotifications, keymap.Settings, keymap.ToggleSidebar)...)
	pct := a.zoom() * 100
	zoomNow := fmt.Sprintf("window zoom, now at %.0f%%", pct)
	resetDetail := fmt.Sprintf("actual size (100%%), now at %.0f%%", pct)
	for _, row := range a.commandRows(keymap.ZoomIn, keymap.ZoomOut, keymap.ZoomReset) {
		if row.key == keymap.ZoomReset {
			row.detail = resetDetail
		} else {
			row.detail = zoomNow
		}
		cmds = append(cmds, row)
	}
	cmds = append(cmds, a.commandRows(keymap.ShortcutsList, whatsNewCommand, newProjectCommand, keymap.ToggleChat, keymap.AddFolder,
		keymap.OpenURL, storageCredentialCommand)...)
	// A dashboard's and a data model's headings show once there is one:
	// the first is made from here, or from the sidebar's +.
	if p := a.currentProject(); p != nil && p.Err == "" {
		for _, kind := range []nodeKind{nodeDashboards, nodeModels} {
			if label, run := a.sectionNew(p, kind); label != "" {
				cmds = append(cmds, paletteItem{title: label, detail: p.Name, group: "Command", icon: widgets.IconPlus, run: run})
			}
		}
	}
	cmds = append(cmds, a.commandRows(keymap.NewEditor)...)
	if active := a.activeConn(); active != nil {
		cmds = append(cmds, a.connectionRows(active, keymap.NewNotebook, keymap.OpenScript, runSQLFileCommand, searchCommand)...)
		if active.Status == connection.StatusConnected {
			cmds = append(cmds, a.connectionRows(active, activityCommand, usersCommand, catalogQueriesCommand, refreshCommand, disconnectCommand)...)
		}
		// The palette offers Connect only while no connecting has started.
		if _, connecting := a.connectStarted(active); active.Status != connection.StatusConnected && !connecting {
			cmds = append(cmds, a.connectionRows(active, connectCommand)...)
		}
		cmds = append(cmds, a.connectionRows(active, editConnCommand, duplicateConnCommand, deleteConnCommand, backUpCommand, restoreCommand, importFileCommand)...)
	}
	return append(cmds, a.tabItems()...)
}

// tabItems are the palette's commands on the tabs and their groups.
func (a *App) tabItems() []paletteItem {
	var cmds []paletteItem
	w := a.focusedWindow()
	tab := a.ActiveTab()
	if tab != nil {
		g := w.panes.Focused()
		for _, bulk := range bulkCloses(tab, w.tabs().ActiveIndex()) {
			if anyUnpinned(g, bulk.which) {
				cmds = append(cmds, paletteItem{title: bulk.command, group: "Command", icon: widgets.IconX,
					run: func() { a.closeTabs(g, bulk.which) }})
			}
		}
		for _, s := range []struct {
			title, id string
			d         panes.Direction
		}{{"Split Right", keymap.SplitRight, panes.Right}, {"Split Down", keymap.SplitDown, panes.Down}, {"Split Left", keymap.SplitLeft, panes.Left}, {"Split Up", keymap.SplitUp, panes.Up}} {
			cmds = append(cmds, paletteItem{title: s.title, detail: "the tab in a new group", key: s.id, group: "Command", icon: widgets.IconColumns,
				run: func() { a.splitTab(w, g, s.d) }})
		}
		if w.panes.Len() > 1 {
			cmds = append(cmds,
				paletteItem{title: "Close Group", detail: "its tabs move to the group beside", key: keymap.ClosePane, group: "Command", icon: widgets.IconX, run: func() { w.closeGroup(g) }},
				paletteItem{title: "Join All Groups", detail: "every tab in this group", key: keymap.JoinPanes, group: "Command", icon: widgets.IconColumns, run: func() { a.joinGroups(w) }},
				paletteItem{title: "Focus Next Group", key: keymap.NextPane, group: "Command", icon: widgets.IconColumns, run: func() { w.focusGroup(w.panes.Next(g)) }})
		}
		pinned := w.tabs().Pinned(tab)
		title := "Pin Tab"
		if pinned {
			title = "Unpin Tab"
		}
		cmds = append(cmds, paletteItem{title: title, group: "Command", icon: widgets.IconPin, run: func() { w.tabs().SetPinned(tab, !pinned) }})
	}
	cmds = append(cmds, a.commandRows(keymap.ReopenTab)...)
	if tab != nil && (w == a.main || w.tabCount() > 1) {
		cmds = append(cmds, paletteItem{title: "Move Tab to New Window", group: "Command", icon: widgets.IconLayers, run: func() { a.Post(func() { a.moveToWindow(tab, nil) }) }})
	}
	if q, ok := tab.(*query.Tab); ok {
		cmds = append(cmds, paletteItem{title: "Duplicate Editor", group: "Command", icon: widgets.IconFile, run: func() { a.Post(func() { a.duplicateQuery(q) }) }})
		title, detail := "Show as Notebook", "cells, each with its own results"
		if q.Notebook() {
			title, detail = "Show as Script", "one editor of the whole file"
		}
		cmds = append(cmds, paletteItem{title: title, detail: detail, key: keymap.ToggleNotebook, group: "Command", icon: widgets.IconNotebook, run: q.ToggleNotebook})
	}
	return append(cmds, a.commandRows(keymap.CloseTab)...)
}

// connectionItems are the palette's rows opening each connection, and its
// tables, views, functions and procedures: the recent tables first, the
// latest at the top, the rest by name.
func (a *App) connectionItems() (conns, tables []paletteItem) {
	recent := a.recentTableRanks()
	// ranked is a table, function or procedure, with what orders it.
	type ranked struct {
		item  paletteItem
		rank  int    // place among the recent tables, len for one not recent
		title string // lower case
	}
	var places []ranked
	for _, cn := range a.conns {
		detail := cn.Config.Engine.Label() + " · " + cn.Config.Env.Label()
		title := "Open " + cn.Config.Name
		run := func() { a.NewQueryTab(cn, "", "") }
		switch {
		case cn.Config.Engine.IsKeyValue():
			run = func() { a.openRedis(cn) }
		case cn.Config.Engine.IsDocument():
			run = func() { a.openMongoConsole(cn, "") }
		}
		conns = append(conns, paletteItem{title: title, detail: detail, group: "Connection", icon: widgets.IconDatabase, run: run})
		for key, objs := range cn.Objects {
			for _, o := range objs {
				detail := cn.Config.Name + " · " + o.Schema
				ic := widgets.IconTable
				if o.Kind != db.KindTable {
					ic = widgets.IconView
				}
				item := paletteItem{title: o.Name, detail: detail, group: "Table", icon: ic, run: func() { a.OpenTable(cn, key.Database, o, dataview.PageData) }}
				rank, ok := 0, false
				if cn.Project != nil {
					rank, ok = recent[cn.Project][recentTableKey(cn, key.Database, o.Schema, o.Name)]
				}
				if !ok {
					rank = recentTablesKept
				}
				places = append(places, ranked{item, rank, strings.ToLower(o.Name)})
			}
		}
		for key, items := range cn.Items {
			for _, it := range items {
				if it.Kind != db.ItemFunction && it.Kind != db.ItemProcedure {
					continue
				}
				group := "Function"
				if it.Kind == db.ItemProcedure {
					group = "Procedure"
				}
				item := paletteItem{title: it.Label(), detail: cn.Config.Name + " · " + it.Schema, group: group, icon: itemIcon(it.Kind),
					run: func() { dataview.OpenItemDefinition(a, cn, key.Database, it) }}
				places = append(places, ranked{item, recentTablesKept, strings.ToLower(it.Label())})
			}
		}
	}
	slices.SortStableFunc(places, func(x, y ranked) int {
		return cmp.Or(cmp.Compare(x.rank, y.rank), strings.Compare(x.title, y.title))
	})
	return conns, lists.Map(places, func(r ranked) paletteItem { return r.item })
}

// projectItems are the palette's rows of the projects' dashboards and
// data models, and of their query files.
func (a *App) projectItems() (cmds, files []paletteItem) {
	for _, p := range a.projects {
		// Each item keeps its own path: the closures outlive the loop.
		names, paths := a.dashboardNames(p)
		for i, name := range names {
			path := paths[i]
			cmds = append(cmds, paletteItem{title: name, detail: p.Name, group: "Dashboard", icon: widgets.IconLayers, run: func() { a.openDashboard(p, path) }})
		}
		names, paths = a.modelNames(p)
		for i, name := range names {
			path := paths[i]
			cmds = append(cmds, paletteItem{title: name, detail: p.Name, group: "Data Model", icon: widgets.IconSchema, run: func() { a.openModel(p, path) }})
		}
		for _, rel := range p.Files {
			files = append(files, paletteItem{title: rel, detail: p.Name, group: "Query", icon: widgets.IconFile, run: func() { a.openQueryFile(p, rel, nil) }})
		}
	}
	return cmds, files
}

// fuzzyScore scores how well a query matches a text, -1 for not at all:
// the letters of the query must come in order; matches at the start of
// words and runs of letters score higher.
func fuzzyScore(query, text string) int {
	if query == "" {
		return 0
	}
	q := []rune(strings.ToLower(query))
	t := []rune(strings.ToLower(text))
	score, qi, run := 0, 0, 0
	for i := 0; i < len(t) && qi < len(q); i++ {
		if t[i] != q[qi] {
			run = 0
			continue
		}
		s := 1
		if i == 0 || !unicode.IsLetter(t[i-1]) && !unicode.IsDigit(t[i-1]) {
			s += 8
		}
		run++
		s += run * 2
		score += s
		qi++
	}
	if qi < len(q) {
		return -1
	}
	if strings.HasPrefix(string(t), string(q)) {
		score += 20
	}
	return score - len(t)/8
}

func (p *paletteState) syncShown(a *App, q string) {
	if p.urls {
		if q != p.shownQ {
			p.shownQ = q
			p.shown, p.heading, p.message = a.urlRows(a.currentProject(), strings.TrimSpace(q))
			p.index.Set(0)
		}
		return
	}
	if q != p.shownQ {
		p.shownQ = q
		p.shown = p.shown[:0]
		for _, it := range p.items {
			s := fuzzyScore(q, it.title+" "+it.detail)
			if s >= 0 {
				it.score = s
				p.shown = append(p.shown, it)
			}
		}
		if q != "" {
			sort.SliceStable(p.shown, func(i, j int) bool { return p.shown[i].score > p.shown[j].score })
		}
		if len(p.shown) > 200 {
			p.shown = p.shown[:200]
		}
		p.index.Set(0)
	}
}

func (p *paletteState) view(a *App) *ui.Signal[bool] {
	p.ensure()
	c := ui.Current()
	if p.places {
		ui.WatchFunc(func() uint64 {
			v := a.connsVer.Get() + a.projectsVer.Get()
			for _, cn := range a.conns {
				v += a.TrackConn(cn)
			}
			return v
		}, func(_, _ uint64) {
			a.listPlaces(p)
			if p.shownQ == "\x00" {
				p.ver.Set(p.ver.Peek() + 1)
			}
		}, nil)
	}
	ui.Watch(func() struct {
		q string
		v uint64
	} {
		return struct {
			q string
			v uint64
		}{p.query.Get(), p.ver.Get()}
	}, func(st, _ struct {
		q string
		v uint64
	}) {
		p.syncShown(a, st.q)
	})
	p.syncShown(a, p.query.Peek())

	run := func(i int) {
		if i >= 0 && i < len(p.shown) {
			p.open.Set(p.shown[i].stay)
			a.disableAnimations() // a picker's choice shows at once, as a key's
			p.shown[i].run()
		}
	}
	var list *ui.ListElement[paletteRow, int]
	widgets.Picker(p.open, func(panel ui.Element) {
		label := "Command palette"
		switch {
		case p.places:
			label = "New SQL editor"
		case p.urls:
			label = "Open URL"
		case p.label != "":
			label = p.label
		}
		panel.Label(label)
		ui.Row().Style(style.Padding(widgets.PadSectionY, widgets.PadSectionX), style.Gap(widgets.Space(widgets.SpaceSM)), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
			ui.Icon(widgets.IconSearch).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconLarge))
			placeholder := "Search commands, connections and tables"
			switch {
			case p.tables:
				placeholder = "Open a table, a routine or a query file"
			case p.places:
				placeholder = "New SQL editor on…"
			case p.urls:
				placeholder = "Paste or type a URL: s3://, gs://, r2://, az://, https://"
			case p.hint != "":
				placeholder = p.hint
			}
			in := ui.TextInputBase(p.query).Placeholder(placeholder)
			in.AutoFocus().Style(style.Grow(1), widgets.FontSize(widgets.TextTitle)).Label("Search")
			// Alt+Enter imports the URL: Open URL's second row.
			if p.urls {
				in.OnShortcut(ui.Alt, ui.KeyEnter, func() {
					if p.query.Peek() != "" && len(p.shown) >= 2 {
						run(1)
					}
				})
			}
			widgets.ListKeys(in, p.index, func() int { return len(p.shown) }, func(i int) {
				if list != nil {
					list.ScrollTo(i, style.Center)
				}
			}, paletteRows, func() {
				if p.urls && c.Modifiers()&ui.Alt != 0 {
					if p.query.Peek() != "" && len(p.shown) >= 2 {
						run(1)
					}
					return
				}
				run(p.index.Peek())
			})
		})
		widgets.ChosenRows(func() { list = p.paletteList(a, run) })
	})
	return p.open
}

func (*paletteState) onClose(*App) {}

// paletteList is the palette's commands, the chosen one tinted.
func (p *paletteState) paletteList(a *App, run func(int)) *ui.ListElement[paletteRow, int] {
	ui.DynamicOn(func() string {
		p.query.Get()
		p.ver.Get()
		return p.heading
	}, func(heading string) {
		if heading != "" {
			ui.Text(heading).Style(widgets.FontSize(widgets.TextMeta), style.FontWeight(style.Bold), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceXL, 0)))
		}
	})
	rows := func() []paletteRow {
		p.query.Get()
		p.ver.Get()
		out := make([]paletteRow, len(p.shown))
		for i, it := range p.shown {
			out[i] = paletteRow{idx: i, item: it}
		}
		return out
	}
	list := ui.List(rows, func(r paletteRow) int { return r.idx }, func(r paletteRow, _ ui.ListRow) {
		it := r.item
		row := ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceLG)), style.Gap(widgets.Space(widgets.SpaceMD)))
		row.Children(func() {
			switch {
			case it.conn != nil:
				cn := it.conn
				widgets.ConnBadge(cn, func() connection.Status {
					a.TrackConn(cn)
					return cn.Status
				}, style.Palette.Background)
			case it.engine != "":
				widgets.EngineBadge(it.engine, true)
			case it.icon != nil:
				ui.Icon(it.icon).Style(style.FontSize(widgets.IconMedium), style.TextColor(widgets.MutedColor()))
			}
			ui.Text(it.title).Style(style.SingleLine(true), style.Shrink(1))
			ui.Text(it.detail).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Grow(1), style.Shrink(1))
			ui.DynamicOn(keymap.Version, func(uint64) {
				if k := cmp.Or(keymap.First(it.key), it.keys); k != "" {
					widgets.Keycap(k)
				}
			})
			// Commands are most of the list: only the other kinds say
			// what they are.
			if it.group != "Command" {
				ui.Text(it.group).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
			}
		})
		row.OnClick(func() {
			run(r.idx)
		})
	}).Select(p.index).OnActivate(func(r paletteRow) {
		run(r.idx)
	}).Style(style.MaxHeight(380), style.Padding(widgets.Pad(widgets.SpaceSM)))
	list.Children(func() {
		ui.DynamicOn(func() struct {
			msg   string
			empty bool
		} {
			p.query.Get()
			p.ver.Get()
			return struct {
				msg   string
				empty bool
			}{p.message, len(p.shown) == 0}
		}, func(st struct {
			msg   string
			empty bool
		}) {
			switch {
			case st.msg != "":
				ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceSM)), style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
					ui.Icon(widgets.IconInfo).Style(style.FontSize(widgets.IconMedium), style.TextColor(widgets.MutedColor()))
					ui.Text(st.msg).Style(style.TextColor(widgets.MutedColor()), style.Shrink(1))
				})
			case st.empty:
				ui.Text("Nothing matches.").Style(style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceSM)))
			}
		})
	})
	return list
}
