package app

import (
	"runtime"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
)

// accelerator is a command's first key as the menu bar takes it, "" for
// none.
func accelerator(id string) string {
	if ch, ok := keymap.Primary(id); ok {
		return ch.Accelerator()
	}
	return ""
}

// menuCommands are the commands of the menus that have keys: the system's
// menu bar takes the first key of each, where there is one, and the window
// the others.
var menuCommands = []string{keymap.Settings, keymap.NewConnection, keymap.NewEditor, keymap.OpenScript, keymap.OpenURL, keymap.AddFolder,
	keymap.CloseTab, keymap.CloseAllTabs, keymap.ReopenTab, keymap.Palette, keymap.OpenTable, keymap.History, keymap.AuditLog, keymap.ToggleSidebar, keymap.FullScreen, keymap.Quit, keymap.OpenKeymap, keymap.NewNotebook, keymap.ToggleChat, keymap.ShowLatestError, keymap.PendingTransactions, keymap.ToggleNotifications,
	keymap.ZoomIn, keymap.ZoomOut, keymap.ZoomReset}

// menuAction is what a command of the menu bar does.
func (a *App) menuAction(id string) func() {
	if zoom := a.zoomAction(id); zoom != nil {
		return zoom
	}
	switch id {
	case keymap.Settings:
		return a.openSettings
	case keymap.FullScreen:
		return func() {
			if w := a.window.native; w != nil {
				w.SetFullScreen(!w.IsFullScreen())
			}
		}
	case keymap.Quit:
		return mygo.App.Quit // which asks first, in OnBeforeQuit
	case keymap.NewConnection:
		return func() { a.openConnForm(nil) }
	case keymap.NewEditor:
		return a.newEditor
	case keymap.OpenScript:
		return func() {
			if cn := a.activeConn(); cn != nil && cn.Config.Engine.IsSQL() {
				a.openSQLFile(cn)
			} else {
				a.ShowError("Choose a connection first", "A script opens in an editor of the connection chosen in the navigator.")
			}
		}
	case keymap.OpenURL:
		return a.openURLPalette
	case keymap.AddFolder:
		return a.addExistingProject
	case keymap.CloseTab:
		return a.closeActive
	case keymap.CloseAllTabs:
		return func() {
			all := func(int, widgets.Tab) bool { return true }
			a.closeTabs(a.focusedWindow().panes.Focused(), all)
		}
	case keymap.ReopenTab:
		return a.reopenTab
	case keymap.Palette:
		return func() { a.openPalette(false) }
	case keymap.OpenTable:
		return func() { a.openPalette(true) }
	case keymap.History:
		return a.openHistory
	case keymap.AuditLog:
		return a.openAudit
	case keymap.ShowLatestError:
		return a.showLatestError
	case keymap.PendingTransactions:
		return a.openPendingTx
	case keymap.ToggleNotifications:
		return a.toggleNotificationsByKey
	case keymap.ToggleSidebar:
		return func() { a.layout.SidebarHidden = !a.layout.SidebarHidden }
	case keymap.OpenKeymap:
		return a.openKeymap
	case keymap.ToggleChat:
		return a.toggleChat
	case keymap.NewNotebook:
		return func() {
			if cn := a.activeConn(); cn != nil && cn.Config.Engine.IsSQL() {
				a.newNotebook(cn)
			} else {
				a.openPalette(false)
			}
		}
	}
	panic("no menu command " + id)
}

// nativeMenuBar is whether the app has the system's menu bar: on macOS,
// at the top of the screen, where its apps keep one. Elsewhere the menu is
// the title bar's (titleBar), drawn by the app as on macOS.
const nativeMenuBar = runtime.GOOS == "darwin"

// hasMenuBar is whether the app shows the system's menu bar: only where
// the system has one, and with its windows, not in headless tests.
func (a *App) hasMenuBar() bool { return nativeMenuBar && a.setMenu != nil }

// setMenuBar gives the app the system's menu bar where it has one, with the
// commands' keys as they are set.
func setMenuBar(a *App) {
	if a.hasMenuBar() {
		a.setMenu(buildMenu(a))
	}
}

// menuGroup is a menu of the app's, which the menu bar and the title
// bar's menu both show.
type menuGroup struct {
	label string
	items []menuEntry
}

// menuEntry is an item of a menuGroup; one without a label separates
// groups of items.
type menuEntry struct {
	label string
	// id is the keymap command it runs, whose key it shows; "" for none.
	id  string
	run func()
	// openRecent makes it the Open Recent submenu.
	openRecent bool
}

// appMenus are the app's menus: what File, View and Help hold.
func (a *App) appMenus() []menuGroup {
	cmd := func(label, id string) menuEntry { return menuEntry{label: label, id: id, run: a.menuAction(id)} }
	return []menuGroup{
		{"File", []menuEntry{
			cmd("New Connection…", keymap.NewConnection),
			cmd("New SQL Editor", keymap.NewEditor),
			cmd("New SQL Notebook", keymap.NewNotebook),
			cmd("Open SQL Script…", keymap.OpenScript),
			{label: "Open Recent", openRecent: true},
			cmd("Open URL…", keymap.OpenURL),
			{label: "Run SQL File…", run: func() {
				if cn := a.activeConn(); cn != nil && cn.Config.Engine.IsSQL() {
					a.openSQLFileRun(cn, "")
				} else {
					a.ShowError("Choose a connection first", "A file runs on the connection chosen in the navigator.")
				}
			}},
			{},
			{label: "New Project…", run: func() { a.openNewProject(nil) }},
			cmd("Add Existing Folder…", keymap.AddFolder),
			{},
			cmd("Close Tab", keymap.CloseTab),
			cmd("Close All Tabs", keymap.CloseAllTabs),
			cmd("Reopen Closed Tab", keymap.ReopenTab),
		}},
		{"View", []menuEntry{
			cmd("Command Palette", keymap.Palette),
			cmd("Open Table…", keymap.OpenTable),
			cmd("Query History", keymap.History),
			cmd("Audit Log", keymap.AuditLog),
			cmd("Pending Transactions", keymap.PendingTransactions),
			cmd("Toggle Sidebar", keymap.ToggleSidebar),
			cmd("AI Chat", keymap.ToggleChat),
			{},
			cmd("Zoom In", keymap.ZoomIn),
			cmd("Zoom Out", keymap.ZoomOut),
			cmd("Actual Size", keymap.ZoomReset),
			cmd("Toggle Full Screen", keymap.FullScreen),
		}},
		// The list of keys shows no key: its key toggles it, which the
		// window handles, Escape closing it as well.
		{"Help", []menuEntry{
			{label: "Keyboard Shortcuts", run: func() { a.shortcutsOpen = true }},
			{label: "Customize Keyboard Shortcuts…", run: func() { a.keys = &keysEditor{open: true} }},
			cmd("Open keymap.json", keymap.OpenKeymap),
			{},
			{label: "Take the Tour", run: a.startTour},
			{label: "What's New in DGopher", run: a.openWhatsNew},
		}},
	}
}

// buildMenu builds the system's menu bar of macOS, whose items act on the
// window's app: the commands' keys as they are set, built again once they
// change.
func buildMenu(a *App) *mygo.Menu {
	native := func(g menuGroup) []*mygo.MenuItem {
		var out []*mygo.MenuItem
		for _, e := range g.items {
			if e.label == "" {
				out = append(out, mygo.Separator())
				continue
			}
			if e.openRecent {
				out = append(out, &mygo.MenuItem{Role: mygo.RoleOpenRecent})
				continue
			}
			run := e.run
			out = append(out, &mygo.MenuItem{Label: e.label, Accelerator: accelerator(e.id),
				Click: func(*mygo.MenuItem, *mygo.Window) { a.Post(run) }})
		}
		return out
	}
	menus := a.appMenus()
	file, view, help := menus[0], menus[1], menus[2]
	settings := &mygo.MenuItem{Label: "Settings…", Accelerator: accelerator(keymap.Settings),
		Click: func(*mygo.MenuItem, *mygo.Window) { a.Post(a.openSettings) }}
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu, Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			updater.MenuItem(),
			mygo.Separator(),
			settings,
			mygo.Separator(),
			{Role: mygo.RoleHide},
			{Role: mygo.RoleHideOthers},
			{Role: mygo.RoleUnhide},
			mygo.Separator(),
			{Role: mygo.RoleQuit, Accelerator: accelerator(keymap.Quit)},
		}},
		{Label: file.label, Submenu: native(file)},
		{Role: mygo.RoleEditMenu},
		{Label: view.label, Submenu: native(view)},
		{Role: mygo.RoleWindowMenu},
		{Label: help.label, Submenu: native(help)},
	})
}
