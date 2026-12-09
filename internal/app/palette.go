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
	"dgopher/internal/project"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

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
	open   bool
	query  string
	items  []paletteItem
	shown  []paletteItem
	shownQ string
	index  int
	row    int
	list   ui.ListState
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

func (a *App) openPalette(tables bool) {
	p := &paletteState{open: true, tables: tables, shownQ: "\x00"}
	p.items = a.paletteItems(tables)
	a.palette = p
	for _, pr := range a.projects {
		a.ScanQueries(pr, false)
	}
}

// paletteItems lists the commands, the tables of the connections and the
// query files of the projects.
func (a *App) paletteItems(tablesFirst bool) []paletteItem {
	var cmds, conns, tables, files []paletteItem
	active := a.activeConn()
	recent := a.recentTableRanks()
	// ranked is a table, function or procedure, with what orders it.
	type ranked struct {
		item  paletteItem
		rank  int    // place among the recent tables, len for one not recent
		title string // lower case
	}
	var places []ranked
	// The tab's own commands first: they are the ones at hand.
	if t, ok := a.ActiveTab().(widgets.Commander); ok {
		for _, cmd := range t.Commands() {
			cmds = append(cmds, paletteItem{title: cmd.Title, detail: cmd.Detail, key: cmd.Key, group: "Command", icon: cmd.Icon, run: cmd.Run})
		}
	}
	zoomNow := fmt.Sprintf("the window, now at %.0f%%", a.zoom()*100)
	cmds = append(cmds,
		paletteItem{title: "New Connection…", key: keymap.NewConnection, group: "Command", icon: widgets.IconPlus, run: func() { a.openConnForm(nil) }},
		paletteItem{title: "Import from DBeaver…", detail: "its saved connections", group: "Command", icon: widgets.IconPlug, run: func() { a.openDBeaverImport(nil) }},
		paletteItem{title: "Query History", key: keymap.History, group: "Command", icon: widgets.IconHistory, run: func() { a.openHistory() }},
		paletteItem{title: "Audit Log", detail: "who did what, verifiable", key: keymap.AuditLog, group: "Command", icon: widgets.IconShield, run: a.openAudit},
		paletteItem{title: "Pending Transactions", detail: "every open transaction, to commit or roll back", key: keymap.PendingTransactions, group: "Command", icon: widgets.IconLayers, run: a.openPendingTx},
		paletteItem{title: "Show Latest Error", key: keymap.ShowLatestError, group: "Command", icon: widgets.IconAlert, run: a.showLatestError},
		paletteItem{title: "Notifications", detail: "every error and message of this session", key: keymap.ToggleNotifications, group: "Command", icon: widgets.IconBell, run: a.toggleNotificationsByKey},
		paletteItem{title: "Settings…", key: keymap.Settings, group: "Command", icon: widgets.IconSettings, run: a.openSettings},
		paletteItem{title: "Toggle Sidebar", key: keymap.ToggleSidebar, group: "Command", icon: widgets.IconColumns, run: func() { a.layout.SidebarHidden = !a.layout.SidebarHidden }},
		paletteItem{title: "Zoom In", detail: zoomNow, key: keymap.ZoomIn, group: "Command", icon: widgets.IconMaximize, run: func() { a.stepZoom(1) }},
		paletteItem{title: "Zoom Out", detail: zoomNow, key: keymap.ZoomOut, group: "Command", icon: widgets.IconMinimize, run: func() { a.stepZoom(-1) }},
		paletteItem{title: "Actual Size", detail: zoomNow, key: keymap.ZoomReset, group: "Command", icon: widgets.IconMaximize, run: func() { a.stepZoom(0) }},
		paletteItem{title: "Keyboard Shortcuts", key: keymap.ShortcutsList, group: "Command", icon: widgets.IconCode, run: func() { a.shortcutsOpen = true }},
		paletteItem{title: "What's New in DGopher", detail: "this version's release notes", group: "Command", icon: widgets.IconWand, run: a.openWhatsNew},
		paletteItem{title: "New Project…", group: "Command", icon: widgets.IconFolder, run: func() { a.openNewProject(nil) }},
		paletteItem{title: "AI Chat", detail: "Claude Code, Codex or pi, beside the editor", key: keymap.ToggleChat, group: "Command", icon: widgets.IconSparkles, run: a.toggleChat},
		paletteItem{title: "Add Existing Folder…", detail: "list a project folder", key: keymap.AddFolder, group: "Command", icon: widgets.IconFolder, run: a.addExistingProject},
		paletteItem{title: "Open URL…", detail: "a file of s3://, gs://, r2://, az:// or https://", key: keymap.OpenURL, group: "Command", icon: widgets.IconTable, run: a.openURLPalette},
		paletteItem{title: "New Storage Credential…", detail: "signs reads of s3://, gs://, r2:// or az://", group: "Command", icon: widgets.IconKey, run: func() {
			a.withProject(func(p *project.Project) { a.openStorageSheet(p, "") })
		}},
	)
	// A dashboard's and a data model's headings show once there is one:
	// the first is made from here, or from the sidebar's +.
	if p := a.currentProject(); p != nil && p.Err == "" {
		for _, kind := range []nodeKind{nodeDashboards, nodeModels} {
			if label, run := a.sectionNew(p, kind); label != "" {
				cmds = append(cmds, paletteItem{title: label, detail: p.Name, group: "Command", icon: widgets.IconPlus, run: run})
			}
		}
	}
	if len(a.conns) > 0 {
		cmds = append(cmds, paletteItem{title: "New SQL Editor", detail: "on a connection and database you choose", key: keymap.NewEditor, group: "Command", icon: widgets.IconCode, run: a.newEditor})
	}
	if active != nil {
		if active.Config.Engine.IsSQL() {
			cmds = append(cmds, paletteItem{title: "New SQL Notebook", detail: active.Config.Name + ", cells with their own results", key: keymap.NewNotebook, group: "Command", icon: widgets.IconNotebook,
				run: func() { a.newNotebook(active) }})
			cmds = append(cmds, paletteItem{title: "Open SQL Script…", detail: active.Config.Name, key: keymap.OpenScript, group: "Command", icon: widgets.IconFile,
				run: func() { a.openSQLFile(active) }})
			cmds = append(cmds, paletteItem{title: "Run SQL File…", detail: active.Config.Name + ", without opening it", group: "Command", icon: widgets.IconFile,
				run: func() { a.openSQLFileRun(active, "") }})
			cmds = append(cmds, paletteItem{title: "Search Objects…", detail: active.Config.Name + ", by name or definition", group: "Command", icon: widgets.IconSearch,
				run: func() { a.openSearch(active, "") }})
		}
		if active.Status == connection.StatusConnected {
			if activitySupported(active.Config.Engine) {
				cmds = append(cmds, paletteItem{title: "Server Activity", detail: active.Config.Name, group: "Command", icon: widgets.IconClock, run: func() { a.openActivity(active) }})
			}
			if usersSupported(active.Config.Engine) {
				cmds = append(cmds, paletteItem{title: "Users and Privileges", detail: active.Config.Name, group: "Command", icon: widgets.IconUsers, run: func() { a.openUsers(active) }})
			}
			if active.Config.Engine.IsSQL() {
				cmds = append(cmds, paletteItem{title: "Catalog Queries", detail: active.Config.Name + ", what the app reads on its own", group: "Command", icon: widgets.IconHistory,
					run: func() { a.openCatalogQueries(active) }})
			}
			cmds = append(cmds, paletteItem{title: "Refresh Schema", detail: active.Config.Name, group: "Command", icon: widgets.IconRefresh, run: func() { a.refresh(active) }},
				paletteItem{title: "Disconnect", detail: active.Config.Name, group: "Command", icon: widgets.IconUnplug, run: func() {
					a.askDisconnect(active)
				}})
		}
	}
	if active != nil {
		cmds = append(cmds, a.connectionCommands(active)...)
	}
	if tab := a.ActiveTab(); tab != nil {
		g := a.window.panes.Focused()
		for _, bulk := range bulkCloses(tab, a.tabs().ActiveIndex()) {
			if anyUnpinned(g, bulk.which) {
				cmds = append(cmds, paletteItem{title: bulk.command, group: "Command", icon: widgets.IconX,
					run: func() { a.closeTabs(g, bulk.which) }})
			}
		}
		w := a.window
		for _, s := range []struct {
			title, id string
			d         panes.Direction
		}{{"Split Right", keymap.SplitRight, panes.Right}, {"Split Down", keymap.SplitDown, panes.Down}, {"Split Left", keymap.SplitLeft, panes.Left}, {"Split Up", keymap.SplitUp, panes.Up}} {
			cmds = append(cmds, paletteItem{title: s.title, detail: "the tab in a new group", key: s.id, group: "Command", icon: widgets.IconColumns,
				run: func() { a.splitTab(w, g, s.d) }})
		}
		if w.panes.Len() > 1 {
			cmds = append(cmds,
				paletteItem{title: "Close Group", detail: "its tabs move to the group beside", key: keymap.ClosePane, group: "Command", icon: widgets.IconX, run: func() { a.closeGroup(w, g) }},
				paletteItem{title: "Join All Groups", detail: "every tab in this group", key: keymap.JoinPanes, group: "Command", icon: widgets.IconColumns, run: func() { a.joinGroups(w) }},
				paletteItem{title: "Focus Next Group", key: keymap.NextPane, group: "Command", icon: widgets.IconColumns, run: func() { a.focusGroup(w, w.panes.Next(g)) }})
		}
	}
	if tab := a.ActiveTab(); tab != nil {
		w, pinned := a.window, a.tabs().Pinned(tab)
		title := "Pin Tab"
		if pinned {
			title = "Unpin Tab"
		}
		cmds = append(cmds, paletteItem{title: title, group: "Command", icon: widgets.IconPin, run: func() { w.tabs().SetPinned(tab, !pinned) }})
	}
	if len(a.closedTabs) > 0 {
		cmds = append(cmds, paletteItem{title: "Reopen Closed Tab", key: keymap.ReopenTab, group: "Command", icon: widgets.IconUndo, run: a.reopenTab})
	}
	if tab := a.ActiveTab(); tab != nil && (a.window == a.main || a.window.tabCount() > 1) {
		cmds = append(cmds, paletteItem{title: "Move Tab to New Window", group: "Command", icon: widgets.IconLayers, run: func() { a.Post(func() { a.moveToWindow(tab, nil) }) }})
	}
	if q, ok := a.ActiveTab().(*query.Tab); ok {
		cmds = append(cmds, paletteItem{title: "Duplicate Editor", group: "Command", icon: widgets.IconFile, run: func() { a.Post(func() { a.duplicateQuery(q) }) }})
		title, detail := "Show as Notebook", "cells, each with its own results"
		if q.Notebook() {
			title, detail = "Show as Script", "one editor of the whole file"
		}
		cmds = append(cmds, paletteItem{title: title, detail: detail, key: keymap.ToggleNotebook, group: "Command", icon: widgets.IconNotebook, run: q.ToggleNotebook})
	}
	if a.tabs().Len() > 0 {
		cmds = append(cmds, paletteItem{title: "Close Tab", key: keymap.CloseTab, group: "Command", icon: widgets.IconX, run: a.closeActive})
	}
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
	// Recent tables first, the latest at the top; the rest, functions and
	// procedures among them, by name.
	slices.SortStableFunc(places, func(x, y ranked) int {
		return cmp.Or(cmp.Compare(x.rank, y.rank), strings.Compare(x.title, y.title))
	})
	tables = lists.Map(places, func(r ranked) paletteItem { return r.item })
	snippets := a.snippetItems()
	if q, ok := a.ActiveTab().(*query.Tab); ok {
		cmds = append(cmds, paletteItem{title: "Save As…", detail: "a copy of the editor under another name", key: keymap.SaveAs, group: "Command", icon: widgets.IconSave, run: func() { a.SaveSQLFile(q, true) }},
			paletteItem{title: "Save as Snippet…", group: "Command", icon: widgets.IconSave, run: func() { a.AskSnippet(q) }},
			paletteItem{title: "Add to Dashboard…", detail: "the statement at the caret, as a panel", group: "Command", icon: widgets.IconLayers, run: func() { a.openAddToDashboard(q) }})
	}
	cmds = append(cmds, paletteItem{title: "Take the Tour", detail: "a minute on how DGopher works", group: "Command", icon: widgets.IconWand, run: a.startTour})
	cmds = append(cmds, paletteItem{title: "Customize Keyboard Shortcuts…", detail: "change the keys of the commands", group: "Command", icon: widgets.IconSettings,
		run: func() { a.keys = &keysEditor{open: true} }},
		paletteItem{title: "Open keymap.json", detail: "the keys you set, as Zed keeps them", key: keymap.OpenKeymap, group: "Command", icon: widgets.IconFile, run: a.openKeymap})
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
	if tablesFirst {
		return slices.Concat(tables, files, conns, snippets, cmds)
	}
	return slices.Concat(cmds, snippets, conns, tables, files)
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

func (a *App) paletteView(c *ui.Context) {
	p := a.palette
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	if p.places {
		a.listPlaces(p)
	}
	if p.urls && p.query != p.shownQ {
		p.shownQ = p.query
		p.shown, p.heading, p.message = a.urlRows(a.currentProject(), strings.TrimSpace(p.query))
		p.index = 0
	}
	if p.query != p.shownQ {
		p.shownQ = p.query
		p.shown = p.shown[:0]
		for _, it := range p.items {
			s := fuzzyScore(p.query, it.title+" "+it.detail)
			if s >= 0 {
				it.score = s
				p.shown = append(p.shown, it)
			}
		}
		if p.query != "" {
			sort.SliceStable(p.shown, func(i, j int) bool { return p.shown[i].score > p.shown[j].score })
		}
		if len(p.shown) > 200 {
			p.shown = p.shown[:200]
		}
		p.index = 0
	}
	run := func(i int) {
		if i >= 0 && i < len(p.shown) {
			p.open = p.shown[i].stay
			a.instant = true // a picker's choice shows at once, as a key's
			p.shown[i].run()
		}
	}
	widgets.Picker(c, &p.open, func(panel ui.Element) {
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
		ui.Row(c).Padding(widgets.PadSectionY, widgets.PadSectionX).Gap(8).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
			ui.Icon(c, widgets.IconSearch).TextColor(pal.Muted).FontSize(widgets.IconLarge)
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
			in := ui.TextInputBase(c, &p.query).Placeholder(placeholder).AutoFocus().Grow(1).FontSize(widgets.TextTitle).Label("Search")
			// Alt+Enter imports the URL: Open URL's second row.
			alt := p.urls && in.Shortcut(ui.Alt, ui.KeyEnter)
			submitted := widgets.ListKeys(in, &p.index, len(p.shown), &p.list, paletteRows)
			switch {
			case alt || submitted && p.urls && c.Modifiers()&ui.Alt != 0:
				if p.query != "" && len(p.shown) >= 2 {
					run(1)
				}
			case submitted:
				run(p.index)
			}
		})
		p.row = p.index
		p.list.Selected = &p.row
		widgets.ChosenRows(c, func() { a.paletteList(c, p, run) })
	})
	// Unless the row chosen opened another, as New SQL Editor's picker.
	if !p.open && a.palette == p {
		a.palette = nil
	}
}

// paletteList is the palette's commands, the chosen one tinted.
func (a *App) paletteList(c *ui.Context, p *paletteState, run func(int)) {
	pal := widgets.PaletteOf(c)
	if p.heading != "" {
		ui.Text(c, p.heading).FontSize(widgets.TextMeta).Bold().TextColor(pal.Muted).Padding(10, 20, 0, 20)
	}
	ui.List(c, &p.list, len(p.shown), func(i int) {
		it := p.shown[i]
		row := ui.Row(c).Padding(7, 14).Gap(10)
		row.Children(func() {
			col := pal.Muted
			switch {
			case it.conn != nil:
				widgets.ConnBadge(c, it.conn, c.Theme().Background)
			case it.icon != nil:
				ui.Icon(c, it.icon).FontSize(widgets.IconMedium).TextColor(col)
			}
			ui.Text(c, it.title).SingleLine().Shrink(1)
			ui.Text(c, it.detail).FontSize(widgets.TextSmall).TextColor(col).SingleLine().Grow(1).Shrink(1)
			if k := cmp.Or(keymap.First(it.key), it.keys); k != "" {
				widgets.Keycap(c, k)
			}
			// Commands are most of the list: only the other kinds say
			// what they are.
			if it.group != "Command" {
				ui.Text(c, it.group).FontSize(widgets.TextMeta).TextColor(col)
			}
		})
		if row.Clicked() {
			run(i)
		}
	}).MaxHeight(380).Padding(6).Children(func() {
		switch {
		case p.message != "":
			ui.Row(c).Padding(8).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, widgets.IconInfo).FontSize(widgets.IconMedium).TextColor(pal.Muted)
				ui.Text(c, p.message).TextColor(pal.Muted).Shrink(1)
			})
		case len(p.shown) == 0:
			ui.Text(c, "Nothing matches.").TextColor(pal.Muted).Padding(8)
		}
	})
}

// connectionCommands are the palette's commands on a connection, as its
// menu in the navigator has them.
func (a *App) connectionCommands(cn *connection.Conn) []paletteItem {
	name := cn.Config.Name
	var cmds []paletteItem
	if _, connecting := a.connectStarted(cn); cn.Status != connection.StatusConnected && !connecting {
		cmds = append(cmds, paletteItem{title: "Connect", detail: name, group: "Command", icon: widgets.IconPlug, run: func() { a.Connect(cn, nil) }})
	}
	cmds = append(cmds,
		paletteItem{title: "Edit Connection…", detail: name, group: "Command", icon: widgets.IconPencil, run: func() { a.openConnForm(cn) }},
		paletteItem{title: "Duplicate Connection", detail: name, group: "Command", icon: widgets.IconCopy, run: func() { a.duplicateConn(cn) }},
		paletteItem{title: "Delete Connection…", detail: name + ", once you agree", group: "Command", icon: widgets.IconTrash, run: func() { a.askDeleteConn(cn) }})
	if backupSupported(cn.Config.Engine) {
		cmds = append(cmds, paletteItem{title: "Back Up…", detail: name, group: "Command", icon: widgets.IconDownload,
			run: func() { a.Connect(cn, func() { a.openBackup(cn, "", false) }) }})
		if !cn.Config.ReadOnly {
			cmds = append(cmds, paletteItem{title: "Restore…", detail: name, group: "Command", icon: widgets.IconUndo,
				run: func() { a.Connect(cn, func() { a.openBackup(cn, "", true) }) }})
		}
	}
	if cn.Config.Engine.IsSQL() && !cn.Config.ReadOnly {
		schema := cn.Config.Engine.DefaultSchemaName()
		cmds = append(cmds, paletteItem{title: "Import File as New Table…", detail: name, group: "Command", icon: widgets.IconTable,
			run: func() { a.Connect(cn, func() { a.openImport(cn, "", schema, nil) }) }})
	}
	return cmds
}
