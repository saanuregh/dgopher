package app

import (
	"runtime"

	"dgopher/internal/keymap"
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

// menuAction is what a command of the menu bar, or its key, does: one on
// the active connection runs on it, or says why it cannot.
func (a *App) menuAction(id string) func() {
	if i, ok := appCommandIndex[id]; ok {
		c := appCommandTable[i]
		return func() { c.run(a) }
	}
	if i, ok := connectionCommandIndex[id]; ok && connectionCommandTable[i].otherwise != nil {
		return a.onActive(connectionCommandTable[i])
	}
	panic("no menu command " + id)
}

// nativeMenuBar is whether the app has the system's menu bar: on macOS,
// at the top of the screen, where its apps keep one. Elsewhere the menu is
// the title bar's (titleBar), drawn by the app as on macOS.
const nativeMenuBar = runtime.GOOS == "darwin"

// hasMenuBar is whether the app shows the system's menu bar: only where
// the system has one, and with its windows, not in headless tests.
func (a *App) hasMenuBar() bool { return nativeMenuBar && a.system.setMenu != nil }

// setMenuBar gives the app the system's menu bar where it has one, with the
// commands' keys as they are set.
func setMenuBar(a *App) {
	if a.hasMenuBar() {
		a.system.setMenu(buildMenu(a))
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
	cmd := func(id string) menuEntry {
		c := appCommand(id)
		return menuEntry{label: c.title, id: c.key, run: func() { c.run(a) }}
	}
	onActive := func(id string) menuEntry {
		c := connectionCommandOf(id)
		return menuEntry{label: c.title, id: c.key, run: a.onActive(c)}
	}
	// The list of keys shows no key: its key toggles it, which the window
	// handles, Escape closing it as well.
	keyless := func(id string) menuEntry {
		e := cmd(id)
		e.id = ""
		return e
	}
	return []menuGroup{
		{"File", []menuEntry{
			cmd(keymap.NewConnection),
			cmd(keymap.NewEditor),
			onActive(keymap.NewNotebook),
			onActive(keymap.OpenScript),
			{label: "Open Recent", openRecent: true},
			cmd(keymap.OpenURL),
			onActive(runSQLFileCommand),
			{},
			cmd(newProjectCommand),
			cmd(keymap.AddFolder),
			{},
			cmd(keymap.CloseTab),
			cmd(keymap.CloseAllTabs),
			cmd(keymap.ReopenTab),
		}},
		{"View", []menuEntry{
			cmd(keymap.Palette),
			cmd(keymap.OpenTable),
			cmd(keymap.History),
			cmd(keymap.AuditLog),
			cmd(keymap.PendingTransactions),
			cmd(keymap.ToggleSidebar),
			cmd(keymap.ToggleChat),
			{},
			cmd(keymap.ZoomIn),
			cmd(keymap.ZoomOut),
			cmd(keymap.ZoomReset),
			cmd(keymap.FullScreen),
		}},
		{"Help", []menuEntry{
			keyless(keymap.ShortcutsList),
			cmd(customizeKeysCommand),
			cmd(keymap.OpenKeymap),
			{},
			cmd(tourCommand),
			cmd(whatsNewCommand),
		}},
	}
}

// postForWindow posts run on the main thread with win's window current,
// updating lastFocused when win matches an open window.
func (a *App) postForWindow(win *mygo.Window, run func()) {
	a.Post(func() {
		target := a.windowOf(win)
		if win != nil && target.native == win {
			a.lastFocused = target
		}
		a.withCurrent(target, run)
	})
}

// nativeMenuItems turns a menuGroup into macOS menu bar items whose clicks
// route to the window the menu was invoked on.
func (a *App) nativeMenuItems(g menuGroup) []*mygo.MenuItem {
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
			Click: func(_ *mygo.MenuItem, win *mygo.Window) { a.postForWindow(win, run) }})
	}
	return out
}

// buildMenu builds the system's menu bar of macOS, whose items act on the
// window's app: the commands' keys as they are set, built again once they
// change.
func buildMenu(a *App) *mygo.Menu {
	menus := a.appMenus()
	file, view, help := menus[0], menus[1], menus[2]
	open := appCommand(keymap.Settings)
	settings := &mygo.MenuItem{Label: open.title, Accelerator: accelerator(open.key),
		Click: func(_ *mygo.MenuItem, win *mygo.Window) { a.postForWindow(win, func() { open.run(a) }) }}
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
		{Label: file.label, Submenu: a.nativeMenuItems(file)},
		{Role: mygo.RoleEditMenu},
		{Label: view.label, Submenu: a.nativeMenuItems(view)},
		{Role: mygo.RoleWindowMenu},
		{Label: help.label, Submenu: a.nativeMenuItems(help)},
	})
}
