// Package app is the DGopher window: the navigator, the tabs, and the
// dialogs that act across them.
package app

import (
	"errors"
	"log"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/settings"
	"dgopher/internal/state"
	"dgopher/internal/store"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/querybuilder"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
)

// App is the state of the app and its windows.
type App struct {
	// current is the window tabs open in and come forward in: the one
	// being drawn, and while posted work runs, the one the user last used.
	// It changes during a frame (drawing, lastFocused), so code acting on
	// one window says which: a.current, or the window it was given.
	current *window
	// drawing is the window a frame is drawing, nil between frames: a tab
	// brought forward then stays in its window, which comes to the front.
	drawing     *window
	main        *window
	windows     []*window
	lastFocused *window
	system      systemHooks
	st          *store.Store

	settings settings.Settings
	conns    []*connection.Conn
	// offline is set while the system says the computer is offline.
	offline bool
	// idleClocksAfterWake has the next frame restart the idle limits'
	// clocks (restartIdleClocksAfterWake).
	idleClocksAfterWake bool
	// connecting are the connects under way, by connection, past their
	// prompts: how far each is, and how to stop it.
	connecting map[*connection.Conn]*connectAttempt

	// Work finished on other goroutines, applied as the next frame starts.
	queueMu sync.Mutex
	queue   []func()
	// wake is the main window's system window once Run made it. Post,
	// called on any goroutine, wakes the main thread through it, since
	// only the main thread may read the windows to draw them again.
	wake atomic.Pointer[mygo.Window]
	// waking is set from a wake until the main thread takes it, so a
	// burst of posts wakes it once.
	waking atomic.Bool

	jobs jobTracker
	// instant has the next frame show what changed at once, as what a
	// picker chose by its keys.
	instant bool

	nav navState
	// cardWanted is the sidebar card a menu's Show Card or an Alt+click
	// asked for, shown as its row is next built.
	cardWanted   string
	dialogSlots  dialogSlots
	data         dataview.Dialogs
	queries      query.Dialogs
	queryBuilder *querybuilder.Dialog
	confirm      *widgets.ConfirmRequest
	// endings close, by connection (trustKey), once what its last session
	// started on this computer has ended; a connect or a test waits for
	// it. Kept apart from the connection, which a project's reload makes
	// anew while its commands may still be ending.
	endings map[string]<-chan struct{}
	// confirmQueue are the requests asked while another was shown.
	confirmQueue []*widgets.ConfirmRequest
	// flows are the connects that need the user: the connecting surface
	// shows the first of those it shows (surfaceFlows), the others wait.
	flows        []*connectFlow
	alerts       []*alertRequest // the first is shown, the others wait
	closing      *closeRequest
	pending      *pendingAsk
	projects     []*project.Project
	projectFiles projectFiles
	// closedTabs are the tabs the user closed, the latest last (rememberClosed).
	closedTabs []closedTab
	keymapFile keymapFile
	themes     []widgets.Theme // the built-in and the user's
	tour       tourState
	quitting   bool // the user agreed to what quitting loses
	idleWarn   *idleWarning
	// idleRolledBack is the transaction the idle limit rolled back last.
	idleRolledBack idleRollback
	toasts         []pendingToast // shown in the next frame
	// identified are the servers found on connect to be other engines
	// than their connections are set to, told of in the next frame.
	identified []identifiedConn
	notes      notificationList

	// settingsPage is the Settings tab last shown (an index of settingsPages).
	settingsPage int
	// layout is the windows' layout, which ui keeps, when there is one,
	// as layoutSaved was last written to it.
	layout, layoutSaved widgets.Layout
	// zoomSteps adds the gestures that zoom the window up into steps.
	zoomSteps widgets.ZoomSteps
	ui        *state.DB

	audit    auditRouting
	draining sync.WaitGroup // removed projects finishing background teardown before closing

	appKnownHosts  string
	now            time.Time
	workspaceSaved time.Time
}

// newApp starts the app on st, with the windows' layout of uiState when
// it has one.
func newApp(st *store.Store, uiState *state.DB) *App {
	a := &App{st: st, settings: settings.Default(), layout: widgets.DefaultLayout()}
	a.layoutSaved = a.layout
	a.main = newWindow()
	a.current, a.windows = a.main, []*window{a.main}
	err := st.LoadJSON("settings.json", &a.settings)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Println("settings:", err)
	}
	firstInstall := errors.Is(err, store.ErrNotFound)
	a.loadKeymap()
	if a.settings.PageSize <= 0 {
		a.settings.PageSize = 500
	}
	if a.settings.EditorFont <= 0 {
		a.settings.EditorFont = 13
	}
	if a.settings.NotifyAfter <= 0 {
		a.settings.NotifyLongWork, a.settings.NotifyAfter = settings.AlertOff, 10 // an older DGopher saved 0 for never
	}
	a.appKnownHosts = filepath.Join(st.Dir(), "known_hosts")
	a.audit.projects = map[string]*project.Project{}
	db.SetOnSend(a.recordSent)
	a.nav.init()
	a.nav.tree.List.DragRows = a.navDragRows
	a.nav.files.tree.List.DragRows = a.fileDragRows
	// Before the editors are restored, which take its height above their
	// results.
	if uiState != nil {
		a.useUIState(uiState)
	}
	a.loadProjects()
	for _, p := range a.projects {
		if p.Err == "" {
			a.restoreWorkspace(p)
		}
	}
	// After the restore, which decides whether the start page shows.
	a.checkWhatsNew(firstInstall)
	for _, cn := range a.conns {
		if cn.Config.AutoConnect && cn.Project.Err == "" {
			// Not asked for now: a failure is marked and noted, not raised.
			a.ConnectInline(cn, nil)
		}
	}
	return a
}

// Post runs fn on the main thread before the next frame.
func (a *App) Post(fn func()) {
	if fn == nil {
		return
	}
	a.queueMu.Lock()
	a.queue = append(a.queue, fn)
	a.queueMu.Unlock()
	if w := a.wake.Load(); w != nil && a.waking.CompareAndSwap(false, true) {
		w.Update(func() {
			a.waking.Store(false)
			a.invalidate()
		})
	}
}

// drain applies the work posted since the last frame.
func (a *App) drain() {
	for {
		a.queueMu.Lock()
		q := a.queue
		a.queue = nil
		a.queueMu.Unlock()
		if len(q) == 0 {
			return
		}
		for _, fn := range q {
			if fn != nil {
				fn()
			}
		}
	}
}

// Background runs work on another goroutine; the function it returns
// runs on the main thread. A panic of the work is shown, and the app goes
// on.
func (a *App) Background(work func() func()) {
	if a.jobs.working.Add(1) == 1 {
		a.invalidate() // started after the status bar was drawn, it shows next frame
	}
	go func() {
		var apply func()
		// It ends once its result is applied, or after a panic, which
		// RecoverBackground below reports first.
		defer a.Post(func() {
			a.jobs.working.Add(-1)
			if apply != nil {
				apply()
			}
		})
		defer host.RecoverBackground(a.Post, a.ShowReport, nil)
		apply = work()
	}()
}

// busy reports whether the app works: background work, a connect under
// way, or a tab that says it works.
func (a *App) busy() bool {
	if a.jobs.working.Load() > 0 || len(a.connecting) > 0 {
		return true
	}
	for _, t := range a.everyTab() {
		if w, ok := t.(widgets.Worker); ok && w.Busy() {
			return true
		}
	}
	return false
}

func (a *App) SaveSettings() {
	if err := a.st.SaveJSON("settings.json", a.settings); err != nil {
		log.Println("settings:", err)
	}
}

func (a *App) connByID(id string) *connection.Conn {
	for _, cn := range a.conns {
		if cn.Config.ID == id {
			return cn
		}
	}
	return nil
}

// Dialogs.

// pendingAsk asks what becomes of changes not applied yet before their
// rows are read again.
type pendingAsk struct {
	open                   bool
	n                      int
	apply, discard, cancel func()
}

type closeRequest struct {
	open          bool
	title, reason string
	// quit marks the quit prompt, which a second quit keeps.
	quit bool
	// action is the button that agrees, "Close" when empty; with txs, the
	// buttons roll back or commit and then do it.
	action  string
	onClose func()
	// txs are the open transactions closing would end: the dialog offers
	// to commit them first, else onClose rolls them back.
	txs []txHolder
}
