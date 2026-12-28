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
	"dgopher/internal/settings"
	"dgopher/internal/state"
	"dgopher/internal/store"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
)

// keychainService is the service the app's secrets are kept under in the
// system keychain.
const keychainService = "DGopher"

// showWithin is how long a window made Hidden waits for its first frame
// before it shows anyway.
const showWithin = 2 * time.Second

// systemHooks are what the app asks of the system, set by Run: nil
// without the system's windows, as in tests.
type systemHooks struct {
	// makeWindow makes the system's window of a window.
	makeWindow func(*window)
	// windowFocused reports whether a window has the keyboard focus, and
	// deliverNotice tells of a notice by the system (Notify).
	windowFocused func(*window) bool
	deliverNotice func(alerting)
	// keepRunning keeps the system from slowing the app down while its
	// windows are out of sight, as macOS's App Nap does, until release is
	// called.
	keepRunning func(reason string) (release func())
	// setMenu sets the system's menu bar; nil also where the menu's
	// plugins, such as the updater's, are not set up.
	setMenu func(*mygo.Menu)
	// clipboard and readClip write and read the system's clipboard, set
	// by the first frame.
	clipboard func(string)
	readClip  func() string
	// openURL opens a link in the browser, set by the first frame.
	openURL func(string)
}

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
	mygo.Use(updater.Plugin)
	availableUpdate = updater.AvailableVersion
	appVersion = mygo.App.Version
	st, uiState, err := openStores()
	if err != nil {
		return err
	}
	a := newApp(st, uiState)
	a.system.keepRunning = mygo.Power.KeepRunning
	a.system.setMenu = mygo.App.SetMenu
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
		win := a.newNativeWindow(a.main, mygo.WindowOptions{
			Width:     1280,
			Height:    820,
			MinWidth:  760,
			MinHeight: 480,
			StateKey:  "main",
		})
		a.system.windowFocused = func(w *window) bool { return w.native != nil && w.native.IsFocused() }
		showWhenDrawn(win)
		a.system.makeWindow = a.openOtherWindow
		a.system.deliverNotice = a.deliverNoticeNatively
		wireSystemEvents(a, win)
	})
	mygo.App.OnQuit(a.shutdown)
	// Not fatal: without GLib, Run fails with its own error.
	if err := setProgramName(); err != nil {
		log.Println("window app id:", err)
	}
	return mygo.App.Run()
}

// openStores opens the app's store, and the layout's state, which without
// a file of its own lasts the run: never a reason not to start.
func openStores() (*store.Store, *state.DB, error) {
	dir, err := store.DefaultDir()
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(dir, store.MygoSecrets(keychainService))
	if err != nil {
		return nil, nil, err
	}
	var uiState *state.DB
	if dir, err := store.DefaultDataDir(); err != nil {
		log.Println("ui state:", err)
	} else if uiState, err = state.OpenUI(dir); err != nil {
		log.Println("ui state:", err)
	}
	return st, uiState, nil
}

// newNativeWindow opens w's native window, hidden until drawn, with the
// size opts gives. The dialogs move to the window gaining the focus, which
// a notice no longer needs to flash.
func (a *App) newNativeWindow(w *window, opts mygo.WindowOptions) *mygo.Window {
	opts.Title = "DGopher"
	opts.TitleBarStyle = mygo.TitleBarHidden
	opts.TitleBarHeight = titleBarHeight
	opts.HideWindowButtons = drawsWindowButtons
	opts.Content = ui.View(a.windowView(w))
	opts.Hidden = true
	native := mygo.NewWindow(opts)
	w.native = native
	native.OnFocus(func() { a.Post(func() { a.setFocusedWindow(w); native.FlashFrame(false) }) })
	a.followMaximized(w)
	return native
}

// openOtherWindow opens the native window of a window other than the main
// one.
func (a *App) openOtherWindow(w *window) {
	a.newNativeWindow(w, mygo.WindowOptions{
		Width:     1000,
		Height:    720,
		MinWidth:  560,
		MinHeight: 360,
	})
	// Closed, its tabs go back to the main window.
	w.native.OnClose(func(*mygo.CloseEvent) {
		if !a.quitting {
			w.native = nil // closing already
			a.closeWindow(w)
		}
	})
	showWhenDrawn(w.native)
}

// deliverNoticeNatively flashes the window, beeps and shows a desktop
// notification, as the notice asks.
func (a *App) deliverNoticeNatively(x alerting) {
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
	host.Go(a.Post, a.ShowReport, func() {
		if err := n.Show(); err != nil && !errors.Is(err, mygo.ErrNotificationsDenied) {
			log.Println("notification:", err)
		}
	})
}

// wireSystemEvents follows the system's region, activation, quit and
// second launches, and the main window win's close.
func wireSystemEvents(a *App, win *mygo.Window) {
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
}

// shutdown ends what the app holds as it quits, once the user agreed to
// what quitting loses: it saves the settings and the workspace, closes the
// tabs, stops the work running and waits for it to roll back what it left
// open, then closes the connections, query watchers, project state files,
// and UI state file.
func (a *App) shutdown() {
	a.shuttingDown.Store(true)
	if a.cancelSettingsSave != nil {
		a.cancelSettingsSave()
		a.cancelSettingsSave = nil
	}
	if a.cancelLayoutSave != nil {
		a.cancelLayoutSave()
		a.cancelLayoutSave = nil
	}
	if a.cancelWorkspaceSave != nil {
		a.cancelWorkspaceSave()
		a.cancelWorkspaceSave = nil
	}
	a.SaveSettings()
	a.saveLayout()
	a.saveWorkspace(true)
	closingTabs := a.closeAllTabs()
	stopJobs(a.runningJobs())
	waitTabClose(closingTabs)
	// What connecting started on this computer ends with the app: connects
	// and tests under way stop, kept commands stop and Run after commands
	// run, for a while at most; how each went is recorded here, on the
	// main thread.
	for cn := range a.connecting {
		a.endAttempt(cn, nil)
	}
	if f := a.dialogSlots.connForm.Peek(); f != nil && f.testCancel != nil {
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
	ends.Go(a.draining.Wait)
	ends.Go(a.storeOps.Wait)
	ended := make(chan struct{})
	go func() { ends.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-time.After(quitCommandsWait):
	}
	a.closeUnclaimedOpens()
	for len(results) > 0 {
		r := <-results
		a.commandsEnded(r.cfg, r.end, false)
	}
	a.audit.mu.Lock()
	clear(a.audit.projects)
	a.audit.mu.Unlock()
	for p, w := range a.projectFiles.queryWatches {
		if w != nil {
			w.Close()
		}
		delete(a.projectFiles.queryWatches, p)
	}
	// Wait for any in-flight ScanQueries / offerLocalDatabases reads to release
	// project folder handles before closing projects and returning.
	a.projectFiles.scanMu.Lock()
	clear(a.projectFiles.queryWatchAt)
	a.projectFiles.scanMu.Unlock()
	for _, p := range a.projects {
		p.Close()
	}
	if a.ui != nil {
		a.ui.Close()
	}
}

// closeAllTabs closes every tab and returns the completion channels of any
// background session or cursor cleanup so shutdown can wait for them after
// running jobs stop and before closeStore closes the pools.
func (a *App) closeAllTabs() []<-chan struct{} {
	var closing []<-chan struct{}
	for _, t := range a.everyTab() {
		t.Close()
		if done := closeDoneOf(t); done != nil {
			closing = append(closing, done)
		}
	}
	return closing
}

func (a *App) closeAndRemoveTab(t widgets.Tab) <-chan struct{} {
	a.removeTab(t)
	t.Close()
	return closeDoneOf(t)
}

func closeDoneOf(t widgets.Tab) <-chan struct{} {
	if ac, ok := t.(interface{ CloseDone() <-chan struct{} }); ok {
		return ac.CloseDone()
	}
	return nil
}

func waitTabClose(closing []<-chan struct{}) {
	if len(closing) == 0 {
		return
	}
	timeout := time.After(quitCommandsWait)
	for _, done := range closing {
		select {
		case <-done:
		case <-timeout:
			return
		}
	}
}

// quitCommandsWait is how long quitting waits for closing tabs and for
// Run after commands.
const quitCommandsWait = 5 * time.Second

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
