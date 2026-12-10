package app

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/settings"
	"dgopher/internal/state"
	"dgopher/internal/store"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/plugins/updater/native"
	"github.com/egoist/mygo/ui"
)

// keychainService is the service the app's secrets are kept under in the
// system keychain.
const keychainService = "DGopher"

// showWithin is how long a window made Hidden waits for its first frame
// before it shows anyway.
const showWithin = 2 * time.Second

// showWhenDrawn shows a window made Hidden once its first frame is drawn,
// so it opens drawn rather than blank, or after showWithin if that never
// comes, so a first frame that fails does not leave the app looking as if
// it never started.
func showWhenDrawn(w *mygo.Window) {
	var once sync.Once
	show := func() { once.Do(w.Show) }
	w.OnReadyToShow(show)
	time.AfterFunc(showWithin, show)
}

// Run opens the app window and runs until it quits. args are the
// command-line arguments after the program name.
func Run(args []string) error {
	mygo.App.SetName("DGopher")
	if !mygo.App.RequestSingleInstanceLock() {
		return nil // the running app comes to the front
	}
	mygo.Use(native.Plugin)
	availableUpdate = updater.AvailableVersion
	appVersion = mygo.App.Version
	dir, err := store.DefaultDir()
	if err != nil {
		return err
	}
	st, err := store.Open(dir, store.MygoSecrets(keychainService))
	if err != nil {
		return err
	}
	// The layout without a file of its own lasts the run: never a reason
	// not to start.
	var uiState *state.DB
	if dir, err := store.DefaultDataDir(); err != nil {
		log.Println("ui state:", err)
	} else if uiState, err = state.OpenUI(dir); err != nil {
		log.Println("ui state:", err)
	}
	a := newApp(st, uiState)
	a.keepRunning = mygo.Power.KeepRunning
	a.setMenu = mygo.App.SetMenu
	defer a.captureLog()()
	// The windows' places are kept with the layout, and without it last
	// the run too: never in a file of MyGo's own.
	if uiState != nil {
		mygo.App.SetWindowStateStore(windowStates{uiState})
	} else {
		mygo.App.SetWindowStateStore(noWindowStates{})
	}
	// dgopher <folder> opens a project folder, as a repository's.
	if dir, ok := projectFolderArg(args); ok {
		if _, err := a.addProject(dir); err != nil {
			fmt.Fprintln(os.Stderr, "dgopher:", err)
		}
	}
	a.loadThemes()
	a.applyTheme()
	setMenuBar(a)
	mygo.App.OnOpenFile(func(path string) { a.Post(func() { a.openDropped([]string{path}) }) })
	mygo.App.WhenReady(func() {
		a.watchProjects()
		a.setOnline(mygo.Network.Status().Online)
		mygo.Network.OnChanged(func(s mygo.NetworkStatus) { a.Post(func() { a.setOnline(s.Online) }) })
		// Posted: the listener may run off the main thread.
		mygo.Power.OnResume(func() { a.Post(a.checkConnectionsAfterWake) })
		// The title bar's menu names an update a check found.
		updater.OnChange(func() { a.Post(a.invalidate) })
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:             "DGopher",
			TitleBarStyle:     mygo.TitleBarHidden,
			TitleBarHeight:    titleBarHeight,
			HideWindowButtons: drawsWindowButtons,
			Width:             1280,
			Height:            820,
			MinWidth:          760,
			MinHeight:         480,
			StateKey:          "main",
			Content:           ui.View(a.windowView(a.main)),
			Hidden:            true,
		})
		a.main.native = win
		a.followMaximized(a.main)
		a.windowFocused = func(w *window) bool { return w.native != nil && w.native.IsFocused() }
		// The dialogs move to the window gaining the focus, which a notice
		// no longer needs to flash.
		win.OnFocus(func() { a.lastFocused = a.main; win.FlashFrame(false); a.invalidate() })
		showWhenDrawn(win)
		a.makeWindow = func(w *window) {
			w.native = mygo.NewWindow(mygo.WindowOptions{
				Title:             "DGopher",
				TitleBarStyle:     mygo.TitleBarHidden,
				TitleBarHeight:    titleBarHeight,
				HideWindowButtons: drawsWindowButtons,
				Width:             1000,
				Height:            720,
				MinWidth:          560,
				MinHeight:         360,
				Content:           ui.View(a.windowView(w)),
				Hidden:            true,
			})
			native := w.native
			native.OnFocus(func() { a.lastFocused = w; native.FlashFrame(false); a.invalidate() })
			a.followMaximized(w)
			// Closed, its tabs go back to the main window.
			w.native.OnClose(func(*mygo.CloseEvent) {
				if !a.quitting {
					w.native = nil // closing already
					a.closeWindow(w)
				}
			})
			showWhenDrawn(w.native)
		}
		a.deliverNotice = func(x alerting) {
			if x.window != nil && x.window.native != nil {
				x.window.native.FlashFrame(true)
			}
			if x.sound {
				mygo.Shell.Beep()
			}
			if !x.desktop || !mygo.NotificationsSupported() {
				return
			}
			// Silent: the sound is the setting's, played above.
			n := mygo.NewNotification(mygo.NotificationOptions{ID: x.ID, Title: x.Title, Body: x.Body, Silent: true})
			n.OnClick(func() { a.Post(x.onClick) })
			// On macOS the first one waits for the user to allow them.
			go func() {
				if err := n.Show(); err != nil && !errors.Is(err, mygo.ErrNotificationsDenied) {
					log.Println("notification:", err)
				}
			}()
		}
		// Grids in regional formats write numbers and dates as the user's
		// regional settings do, in the app's language.
		setRegion := func(r mygo.Region) { settings.RegionLocale = r.FormatLocale(mygo.App.Locale()) }
		setRegion(mygo.App.Region())
		mygo.App.OnRegionChanged(setRegion)
		mygo.App.OnLocaleChanged(func(string) { setRegion(mygo.App.Region()) })
		// What the window shows needs no notification left behind.
		mygo.App.OnDidBecomeActive(mygo.ClearNotifications)
		// Quitting asks first about what it would lose, as an open
		// transaction: the quit waits for the answer, shown in the window.
		// Listeners run on the main thread, as the app's frames do.
		mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
			if !a.quitAllowed(e.SessionEnding) {
				e.PreventDefault()
				win.Show()
				win.Focus()
				win.Invalidate()
			}
		})
		win.OnClose(func(e *mygo.CloseEvent) {
			switch {
			case a.quitting:
			case runtime.GOOS == "darwin":
				// A Mac app outlives its window: hiding it keeps the tabs,
				// connections and transactions, and the Dock icon shows it
				// again.
				e.PreventDefault()
				win.Hide()
			default:
				// Closing the main window quits, the other windows with it:
				// quitting asks first about what it would lose, in every
				// window.
				e.PreventDefault()
				mygo.App.Quit()
			}
		})
		mygo.App.OnActivate(func(hasVisibleWindows bool) {
			if !hasVisibleWindows {
				win.Show()
				win.Focus()
			}
		})
		mygo.App.OnSecondInstance(func(args []string, wd string) {
			win.Show()
			win.Focus()
			if dir, ok := secondInstanceFolder(args, wd); ok {
				a.Post(func() {
					if _, err := a.addProject(dir); err != nil {
						a.ShowReport(widgets.ErrorReportOf("Could not add the project", err))
					}
				})
			}
		})
	})
	mygo.App.OnQuit(a.shutdown)
	return mygo.App.Run()
}

// shutdown ends what the app holds as it quits, once the user agreed to
// what quitting loses: it saves the settings and the workspace, closes the
// tabs, stops the work running and waits for it to roll back what it left
// open, then closes the connections and the projects' state files.
func (a *App) shutdown() {
	a.SaveSettings()
	a.saveWorkspace(true)
	for _, t := range a.everyTab() {
		t.Close()
	}
	stopJobs(a.runningJobs())
	// What connecting started on this computer ends with the app: connects
	// and tests under way stop, kept commands stop and Run after commands
	// run, for a while at most; how each went is recorded here, on the
	// main thread.
	for cn := range a.connecting {
		a.endAttempt(cn, nil)
	}
	if f := a.connForm; f != nil && f.testCancel != nil {
		f.testCancel()
	}
	type ending struct {
		cfg db.Config
		end commandsEnd
	}
	results := make(chan ending, len(a.conns))
	var ends sync.WaitGroup
	for _, cn := range a.conns {
		closeStore(cn.Store)
		if cn.Store != nil || cn.Command != nil {
			cfg, proc, ran := cn.Config, cn.Command, cn.Store != nil
			ends.Go(func() { results <- ending{cfg, endCommands(cfg, proc, ran)} })
		}
	}
	ends.Go(stopLiveCommands)
	ended := make(chan struct{})
	go func() { ends.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(quitCommandsWait):
	}
	for len(results) > 0 {
		r := <-results
		a.commandsEnded(r.cfg, r.end, false)
	}
	for _, p := range a.projects {
		p.Close()
	}
}

// quitCommandsWait is how long quitting waits for Run after commands.
const quitCommandsWait = 5 * time.Second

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

// quitAllowed tells whether a quit the system started may go on, and
// marks the app quitting if so. When the session ends, at logout or
// shutdown, the system quits whatever is answered, so nothing is asked:
// shutdown rolls back the open transactions, as the prompt's Roll Back.
func (a *App) quitAllowed(sessionEnding bool) bool {
	if !sessionEnding && !a.requestQuit(mygo.App.Quit) {
		return false
	}
	a.quitting = true
	return true
}

// projectFolderArg returns the project folder the app was started with.
// Files and file:// URLs are left to mygo.App.OnOpenFile, which receives
// them when the system opens a file with the app.
func projectFolderArg(args []string) (string, bool) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") || strings.Contains(args[0], "://") {
		return "", false
	}
	if info, err := os.Stat(args[0]); err == nil && !info.IsDir() {
		return "", false
	}
	return args[0], true
}

// secondInstanceFolder is projectFolderArg for the arguments of a second
// launch, whose relative paths are from its own working folder wd.
func secondInstanceFolder(args []string, wd string) (string, bool) {
	if len(args) > 0 && !filepath.IsAbs(args[0]) && !strings.HasPrefix(args[0], "-") && !strings.Contains(args[0], "://") {
		args = append([]string{filepath.Join(wd, args[0])}, args[1:]...)
	}
	return projectFolderArg(args)
}
