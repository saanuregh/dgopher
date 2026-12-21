package app

import (
	"cmp"

	"dgopher/internal/connection"
	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// command is a command of the whole app, defined once for the places that
// offer it: the palette, the menu bar and the title bar's menu (appMenus),
// and the window's keys (menuCommands). Each place lists the ids it offers,
// in its own order.
type command struct {
	id    string
	title string
	// key is the keymap command whose keys it shows, "" for none.
	key string
	// detail is what the palette shows after the title.
	detail string
	icon   *ui.SVG
	// inPalette is whether the palette lists it now, nil for always. The
	// menu bar and the keys offer it whatever the state.
	inPalette func(a *App) bool
	run       func(a *App)
}

// The ids of the commands without a keymap command; the others go by
// theirs.
const (
	importDBeaverCommand     = "import-dbeaver"
	findLocalCommand         = "find-local-databases"
	whatsNewCommand          = "whats-new"
	newProjectCommand        = "new-project"
	storageCredentialCommand = "new-storage-credential"
	tourCommand              = "take-the-tour"
	customizeKeysCommand     = "customize-keys"
)

// The command tables, built once in init: a package-level initializer
// would be an initialization cycle, since the commands' closures reach,
// through the App's methods, the lookups that read the tables. Nothing
// changes them after.
var (
	appCommandTable        []command
	appCommandIndex        map[string]int
	connectionCommandTable []connectionCommand
	connectionCommandIndex map[string]int
)

func init() {
	appCommandTable = buildAppCommands()
	appCommandIndex = indexByID(appCommandTable, func(c command) string { return c.id })
	connectionCommandTable = buildConnectionCommands()
	connectionCommandIndex = indexByID(connectionCommandTable, func(c connectionCommand) string { return c.id })
}

func indexByID[T any](cmds []T, id func(T) string) map[string]int {
	index := make(map[string]int, len(cmds))
	for i, c := range cmds {
		if _, dup := index[id(c)]; dup {
			panic("two commands " + id(c))
		}
		index[id(c)] = i
	}
	return index
}

func buildAppCommands() []command {
	return []command{
		{id: keymap.NewConnection, title: "New Connection…", key: keymap.NewConnection, icon: widgets.IconPlus, run: func(a *App) { a.openConnForm(nil) }},
		{id: findLocalCommand, title: "Find Local Databases…", detail: "in the project's compose and .env files, and running containers", icon: widgets.IconSearch,
			run: func(a *App) { a.openLocalDatabases(a.localProject()) }},
		{id: importDBeaverCommand, title: "Import from DBeaver…", detail: "its saved connections", icon: widgets.IconPlug, run: func(a *App) { a.openDBeaverImport(nil) }},
		{id: keymap.History, title: "Query History", key: keymap.History, icon: widgets.IconHistory, run: (*App).openHistory},
		{id: keymap.AuditLog, title: "Audit Log", key: keymap.AuditLog, detail: "who did what, verifiable", icon: widgets.IconShield, run: (*App).openAudit},
		{id: keymap.PendingTransactions, title: "Pending Transactions", key: keymap.PendingTransactions, detail: "every open transaction, to commit or roll back", icon: widgets.IconLayers, run: (*App).openPendingTx},
		{id: keymap.ShowLatestError, title: "Show Latest Error", key: keymap.ShowLatestError, icon: widgets.IconAlert, run: (*App).showLatestError},
		{id: keymap.ToggleNotifications, title: "Notifications", key: keymap.ToggleNotifications, detail: "every error and message of this session", icon: widgets.IconBell, run: (*App).toggleNotificationsByKey},
		{id: keymap.Settings, title: "Settings…", key: keymap.Settings, icon: widgets.IconSettings, run: (*App).openSettings},
		{id: keymap.ToggleSidebar, title: "Toggle Sidebar", key: keymap.ToggleSidebar, icon: widgets.IconColumns, run: func(a *App) { a.layout.SidebarHidden.Set(!a.layout.SidebarHidden.Peek()) }},
		{id: keymap.ZoomIn, title: "Zoom In", key: keymap.ZoomIn, icon: widgets.IconMaximize, run: func(a *App) { a.stepZoom(1) }},
		{id: keymap.ZoomOut, title: "Zoom Out", key: keymap.ZoomOut, icon: widgets.IconMinimize, run: func(a *App) { a.stepZoom(-1) }},
		{id: keymap.ZoomReset, title: "Reset Zoom", key: keymap.ZoomReset, icon: widgets.IconRotateCcw, run: func(a *App) { a.stepZoom(0) }},
		{id: keymap.ShortcutsList, title: "Keyboard Shortcuts", key: keymap.ShortcutsList, icon: widgets.IconCode, run: (*App).openShortcuts},
		{id: whatsNewCommand, title: "What's New in DGopher", detail: "this version's release notes", icon: widgets.IconWand, run: (*App).openWhatsNew},
		{id: newProjectCommand, title: "New Project…", icon: widgets.IconFolder, run: func(a *App) { a.openNewProject(nil) }},
		{id: keymap.ToggleChat, title: "AI Chat", key: keymap.ToggleChat, detail: "Claude Code, Codex, pi or an ACP agent, beside the editor", icon: widgets.IconSparkles, run: (*App).toggleChat},
		{id: keymap.AddFolder, title: "Add Existing Folder…", key: keymap.AddFolder, detail: "list a project folder", icon: widgets.IconFolder, run: (*App).addExistingProject},
		{id: keymap.OpenURL, title: "Open URL…", key: keymap.OpenURL, detail: "a file of s3://, gs://, r2://, az:// or https://", icon: widgets.IconTable, run: (*App).openURLPalette},
		{id: storageCredentialCommand, title: "New Storage Credential…", detail: "signs reads of s3://, gs://, r2:// or az://", icon: widgets.IconKey, run: func(a *App) {
			a.withProject(func(p *project.Project) { a.openStorageSheet(p, "") })
		}},
		{id: keymap.NewEditor, title: "New SQL Editor", key: keymap.NewEditor, detail: "on a connection and database you choose", icon: widgets.IconCode,
			inPalette: func(a *App) bool { return len(a.conns) > 0 }, run: (*App).newEditor},
		{id: keymap.ReopenTab, title: "Reopen Closed Tab", key: keymap.ReopenTab, icon: widgets.IconUndo,
			inPalette: func(a *App) bool { return len(a.closedTabs) > 0 }, run: (*App).reopenTab},
		{id: keymap.CloseTab, title: "Close Tab", key: keymap.CloseTab, icon: widgets.IconX,
			inPalette: func(a *App) bool { return a.focusedWindow().tabs().Len() > 0 }, run: (*App).closeActive},
		{id: keymap.CloseAllTabs, title: "Close All Tabs", key: keymap.CloseAllTabs, run: func(a *App) {
			all := func(int, widgets.Tab) bool { return true }
			a.closeTabs(a.focusedWindow().panes.Focused(), all)
		}},
		{id: keymap.Palette, title: "Command Palette", key: keymap.Palette, run: func(a *App) { a.openPalette(false) }},
		{id: keymap.OpenTable, title: "Open Table…", key: keymap.OpenTable, run: func(a *App) { a.openPalette(true) }},
		{id: keymap.FullScreen, title: "Toggle Full Screen", key: keymap.FullScreen, run: func(a *App) {
			if w := a.focusedWindow().native; w != nil {
				w.SetFullScreen(!w.IsFullScreen())
			}
		}},
		{id: keymap.Quit, title: "Quit", key: keymap.Quit, run: func(*App) { mygo.App.Quit() }}, // which asks first, in OnBeforeQuit
		{id: tourCommand, title: "Take the Tour", detail: "a minute on how DGopher works", icon: widgets.IconWand, run: (*App).startTour},
		{id: customizeKeysCommand, title: "Customize Keyboard Shortcuts…", detail: "change the keys of the commands", icon: widgets.IconSettings,
			run: func(a *App) { a.dialogSlots.keys.Set(newKeysEditor()) }},
		{id: keymap.OpenKeymap, title: "Open keymap.json", key: keymap.OpenKeymap, detail: "the keys you set, as Zed keeps them", icon: widgets.IconFile, run: (*App).openKeymap},
	}
}

// appCommand is the app's command id.
func appCommand(id string) command {
	if i, ok := appCommandIndex[id]; ok {
		return appCommandTable[i]
	}
	panic("no command " + id)
}

// connectionCommand is a command on a connection, defined once for the
// palette, the navigator's menu of the connection and, for those on the
// active connection, the menu bar and the keys.
type connectionCommand struct {
	id    string
	title string
	// navTitle is the navigator's title, where it differs from title.
	navTitle string
	// about follows the connection's name in the palette's detail.
	about string
	// key is the keymap command the palette and the menu bar show;
	// navKey the navigator's, which its menu shows.
	key, navKey string
	icon        *ui.SVG
	// applies is whether a connection has the command, nil for every one.
	applies func(cn *connection.Conn) bool
	// writes marks a command a read-only connection cannot run: the
	// palette leaves it out and the navigator disables it.
	writes bool
	run    func(a *App, cn *connection.Conn)
	// otherwise is what the menu bar and the keys do when the active
	// connection does not have the command; nil for one they do not offer.
	otherwise func(a *App)
}

// The ids of the commands on a connection without a keymap command; the
// others go by theirs.
const (
	connectCommand        = "connect"
	disconnectCommand     = "disconnect"
	refreshCommand        = "refresh-schema"
	runSQLFileCommand     = "run-sql-file"
	searchCommand         = "search-objects"
	activityCommand       = "server-activity"
	usersCommand          = "users"
	catalogQueriesCommand = "catalog-queries"
	backUpCommand         = "back-up"
	restoreCommand        = "restore"
	editConnCommand       = "edit-connection"
	duplicateConnCommand  = "duplicate-connection"
	deleteConnCommand     = "delete-connection"
	importFileCommand     = "import-file"
)

func isSQL(cn *connection.Conn) bool { return cn.Config.Engine.IsSQL() }

func buildConnectionCommands() []connectionCommand {
	return []connectionCommand{
		{id: keymap.NewNotebook, title: "New SQL Notebook", key: keymap.NewNotebook, about: ", cells with their own results", icon: widgets.IconNotebook,
			applies: isSQL, run: (*App).newNotebook, otherwise: func(a *App) { a.openPalette(false) }},
		{id: keymap.OpenScript, title: "Open SQL Script…", key: keymap.OpenScript, icon: widgets.IconFile, applies: isSQL, run: (*App).openSQLFile,
			otherwise: func(a *App) {
				a.ShowError("Choose a connection first", "A script opens in an editor of the connection chosen in the navigator.")
			}},
		{id: runSQLFileCommand, title: "Run SQL File…", about: ", without opening it", icon: widgets.IconFile, applies: isSQL,
			run: func(a *App, cn *connection.Conn) { a.openSQLFileRun(cn, "") },
			otherwise: func(a *App) {
				a.ShowError("Choose a connection first", "A file runs on the connection chosen in the navigator.")
			}},
		{id: searchCommand, title: "Search Objects…", about: ", by name or definition", icon: widgets.IconSearch, applies: isSQL,
			run: func(a *App, cn *connection.Conn) { a.openSearch(cn, "") }},
		{id: activityCommand, title: "Server Activity", icon: widgets.IconClock,
			applies: func(cn *connection.Conn) bool { return activitySupported(cn.Config.Engine) }, run: (*App).openActivity},
		{id: usersCommand, title: "Users and Privileges", icon: widgets.IconUsers,
			applies: func(cn *connection.Conn) bool { return usersSupported(cn.Config.Engine) }, run: (*App).openUsers},
		{id: catalogQueriesCommand, title: "Catalog Queries", about: ", what the app reads on its own", icon: widgets.IconHistory,
			applies: isSQL, run: (*App).openCatalogQueries},
		{id: refreshCommand, title: "Refresh Schema", navTitle: "Refresh", navKey: keymap.NavigatorRefresh, icon: widgets.IconRefresh, run: (*App).refresh},
		{id: disconnectCommand, title: "Disconnect", icon: widgets.IconUnplug, run: (*App).askDisconnect},
		{id: connectCommand, title: "Connect", icon: widgets.IconPlug, run: func(a *App, cn *connection.Conn) { a.Connect(cn, nil) }},
		{id: editConnCommand, title: "Edit Connection…", icon: widgets.IconPencil, run: (*App).openConnForm},
		{id: duplicateConnCommand, title: "Duplicate Connection", navTitle: "Duplicate", icon: widgets.IconCopy, run: (*App).duplicateConn},
		{id: deleteConnCommand, title: "Delete Connection…", about: ", once you agree", icon: widgets.IconTrash, run: (*App).askDeleteConn},
		{id: backUpCommand, title: "Back Up…", icon: widgets.IconDownload,
			applies: func(cn *connection.Conn) bool { return backupSupported(cn.Config.Engine) },
			run:     func(a *App, cn *connection.Conn) { a.Connect(cn, func() { a.openBackup(cn, "", false) }) }},
		{id: restoreCommand, title: "Restore…", icon: widgets.IconUndo, writes: true,
			applies: func(cn *connection.Conn) bool { return backupSupported(cn.Config.Engine) },
			run:     func(a *App, cn *connection.Conn) { a.Connect(cn, func() { a.openBackup(cn, "", true) }) }},
		{id: importFileCommand, title: "Import File as New Table…", icon: widgets.IconTable, writes: true, applies: isSQL,
			run: func(a *App, cn *connection.Conn) {
				schema := cn.Config.Engine.DefaultSchemaName()
				a.Connect(cn, func() { a.openImport(cn, "", schema, nil) })
			}},
	}
}

// connectionCommandOf is the command on a connection id.
func connectionCommandOf(id string) connectionCommand {
	if i, ok := connectionCommandIndex[id]; ok {
		return connectionCommandTable[i]
	}
	panic("no connection command " + id)
}

// has is whether cn has the command.
func (c connectionCommand) has(cn *connection.Conn) bool { return c.applies == nil || c.applies(cn) }

// onActive runs the command on the active connection, as the menu bar and
// the keys do, or else what it does without one.
func (a *App) onActive(c connectionCommand) func() {
	return func() {
		if cn := a.activeConn(); cn != nil && c.has(cn) {
			c.run(a, cn)
		} else {
			c.otherwise(a)
		}
	}
}

// commandRows are the palette's rows of the app's commands ids that it
// lists now, in that order.
func (a *App) commandRows(ids ...string) []paletteItem {
	var rows []paletteItem
	for _, id := range ids {
		c := appCommand(id)
		if c.inPalette == nil || c.inPalette(a) {
			rows = append(rows, paletteItem{title: c.title, detail: c.detail, key: c.key, group: "Command", icon: c.icon, run: func() { c.run(a) }})
		}
	}
	return rows
}

// connectionRows are the palette's rows of the commands ids on cn that it
// has, in that order.
func (a *App) connectionRows(cn *connection.Conn, ids ...string) []paletteItem {
	var rows []paletteItem
	for _, id := range ids {
		c := connectionCommandOf(id)
		if c.has(cn) && !(c.writes && cn.Config.ReadOnly) {
			rows = append(rows, paletteItem{title: c.title, detail: cn.Config.Name + c.about, key: c.key, group: "Command", icon: c.icon, run: func() { c.run(a, cn) }})
		}
	}
	return rows
}

// navCommandItem adds the command id on cn to the navigator's menu, if cn
// has it, disabled with a tooltip when whyDisabled is set or when it
// writes to a read-only connection, and runs it when chosen.
func (a *App) navCommandItem(m *ui.Menu, cn *connection.Conn, id, whyDisabled string) {
	c := connectionCommandOf(id)
	if !c.has(cn) {
		return
	}
	it := m.Item(cmp.Or(c.navTitle, c.title))
	if c.navKey != "" {
		keymap.Item(it, c.navKey)
	}
	why := cmp.Or(whyDisabled, widgets.When(c.writes && cn.Config.ReadOnly, "The connection is read-only"))
	widgets.MenuItem(it, why).OnClick(func() {
		c.run(a, cn)
	})
}
