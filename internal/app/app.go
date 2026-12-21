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

	"github.com/egoist/mygo/ui"
)

// App is the state of the app and its windows.
type App struct {
	main        *window
	windows     []*window
	windowsVer  *ui.Signal[uint64]
	lastFocused *ui.Signal[*window]
	system      systemHooks
	st          *store.Store

	settings    settings.Settings
	settingsVer *ui.Signal[uint64]
	conns       []*connection.Conn
	connsVer    *ui.Signal[uint64]
	connVer     map[*connection.Conn]*ui.Signal[uint64]
	// connLastUsed tracks the last observed wall-clock db.DB.LastUsed per
	// connection so idle-connection checks stay on the UI clock.
	connLastUsed map[*connection.Conn]time.Time
	// offline is set while the system says the computer is offline.
	offline *ui.Signal[bool]
	// idleClocksAfterWake has housekeeping restart the idle limits' clocks
	// (restartIdleClocksAfterWake).
	idleClocksAfterWake bool
	wakeVer             *ui.Signal[uint64]
	txKick              *ui.Signal[uint64]
	keepAliveKick       *ui.Signal[uint64]
	// connecting are the connects under way, by connection, past their
	// prompts: how far each is, and how to stop it.
	connecting map[*connection.Conn]*connectAttempt
	connectVer *ui.Signal[uint64]

	// Work finished on other goroutines, applied on the UI thread via c.Post.
	queueMu sync.Mutex
	queue   []func()
	wakeCtx *ui.Context
	waking  bool

	jobs jobTracker

	nav          navState
	dialogSlots  dialogSlots
	data         dataview.Dialogs
	queries      query.Dialogs
	queryBuilder overlaySlot[*querybuilder.Dialog]
	confirm      overlaySlot[*widgets.ConfirmRequest]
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
	alertsVer    *ui.Signal[uint64]
	closing      overlaySlot[*closeRequest]
	pending      overlaySlot[*pendingAsk]
	projects     []*project.Project
	projectsVer  *ui.Signal[uint64]
	revealVer    *ui.Signal[uint64]
	projectFiles projectFiles
	// closedTabs are the tabs the user closed, the latest last (rememberClosed).
	closedTabs []closedTab
	keymapFile keymapFile
	themes     []widgets.Theme // the built-in and the user's
	tour       tourState
	quitting   bool // the user agreed to what quitting loses
	idleWarn   overlaySlot[*idleWarning]
	// idleRolledBack is the transaction the idle limit rolled back last.
	idleRolledBack idleRollback
	toasts         []pendingToast // pre-mount queue flushed to c.AddToast on mount
	// identified are the servers found on connect to be other engines
	// than their connections are set to, offered via onIdentified.
	identified []identifiedConn
	notes      notificationList

	// settingsPage is the Settings tab last shown (an index of settingsPages).
	settingsPage int
	// layout is the windows' reactive layout, which ui keeps, when there is
	// one, as layoutSaved was last written to it.
	layout      *widgets.Layout
	layoutSaved widgets.LayoutData
	// zoomSteps adds the gestures that zoom the window up into steps.
	zoomSteps widgets.ZoomSteps
	ui        *state.DB

	// Debounced persistence timers, cancelled and flushed synchronously in shutdown.
	cancelWorkspaceSave func()
	cancelLayoutSave    func()
	cancelSettingsSave  func()

	audit        auditRouting
	draining     sync.WaitGroup // removed projects finishing background teardown before closing
	shuttingDown atomic.Bool
	storeOps     sync.WaitGroup // in-flight store opens and async closes finishing before shutdown returns
	openMu       sync.Mutex
	openStores   map[db.Store]struct{} // stores opened in background not yet taken onto cn.Store or closed

	appKnownHosts  string
	workspaceSaved time.Time
}

// onIdentified breaks the package initialization cycle between savedKinds,
// open, and offerIdentifiedEngine.
var onIdentified func(*App)

func init() {
	onIdentified = (*App).drainIdentified
}

// newApp starts the app on st, with the windows' layout of uiState when
// it has one.
func newApp(st *store.Store, uiState *state.DB) *App {
	defLayout := widgets.DefaultLayout()
	mainWin := newWindow()
	a := &App{
		st:            st,
		settings:      settings.Default(),
		settingsVer:   ui.NewSignal[uint64](0),
		main:          mainWin,
		windows:       []*window{mainWin},
		windowsVer:    ui.NewSignal[uint64](0),
		lastFocused:   ui.NewSignal(mainWin),
		connsVer:      ui.NewSignal[uint64](0),
		connVer:       map[*connection.Conn]*ui.Signal[uint64]{},
		connLastUsed:  map[*connection.Conn]time.Time{},
		offline:       ui.NewSignal(false),
		wakeVer:       ui.NewSignal[uint64](0),
		txKick:        ui.NewSignal[uint64](0),
		keepAliveKick: ui.NewSignal[uint64](0),
		connectVer:    ui.NewSignal[uint64](0),
		alertsVer:     ui.NewSignal[uint64](0),
		projectsVer:   ui.NewSignal[uint64](0),
		revealVer:     ui.NewSignal[uint64](0),
		layout:        widgets.NewLayout(defLayout),
		layoutSaved:   defLayout,
	}
	a.jobs.workingSig = ui.NewSignal[int64](0)
	a.notes.init()
	a.tour.init()
	a.keymapFile.init()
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

// takeWakeLocked claims the wake context to drain a non-empty queue.
// Caller must hold a.queueMu.
func (a *App) takeWakeLocked() *ui.Context {
	if len(a.queue) > 0 && !a.waking && a.wakeCtx != nil {
		a.waking = true
		return a.wakeCtx
	}
	return nil
}

// Post runs fn on the main thread via c.Post.
func (a *App) Post(fn func()) {
	if fn == nil {
		return
	}
	a.queueMu.Lock()
	a.queue = append(a.queue, fn)
	c := a.takeWakeLocked()
	a.queueMu.Unlock()
	if c != nil {
		c.Post(a.drainMain)
	}
}

// drainMain runs every queued Post callback on the UI thread, looping until
// the queue is empty under queueMu so no wakeup can be lost.
func (a *App) drainMain() {
	for {
		a.queueMu.Lock()
		if len(a.queue) == 0 {
			a.waking = false
			a.queueMu.Unlock()
			return
		}
		batch := a.queue
		a.queue = nil
		a.queueMu.Unlock()
		for _, fn := range batch {
			if fn != nil {
				fn()
			}
		}
	}
}

// drain applies any queued Post callbacks synchronously, for tests or
// teardown without a mounted window.
func (a *App) drain() {
	a.drainMain()
}

// Background runs work on another goroutine; the function it returns
// runs on the main thread. A panic of the work is shown, and the app goes
// on.
func (a *App) Background(work func() func()) {
	if a.jobs.working.Add(1) == 1 {
		a.Post(a.syncWorking)
	}
	go func() {
		var apply func()
		// It ends once its result is applied, or after a panic, which
		// RecoverBackground below reports first.
		defer a.Post(func() {
			a.jobs.working.Add(-1)
			a.syncWorking()
			if apply != nil {
				apply()
			}
		})
		defer host.RecoverBackground(a.Post, a.ShowReport, nil)
		apply = work()
	}()
}

func (a *App) syncWorking() {
	if a.jobs.workingSig != nil {
		a.jobs.workingSig.Set(a.jobs.working.Load())
	}
}

// busy reports whether the app works: background work, a connect under
// way, or a tab that says it works.
func (a *App) busy() bool {
	if a.jobs.workingSig.Get() > 0 || a.jobs.working.Load() > 0 {
		return true
	}
	a.connectVer.Get()
	if len(a.connecting) > 0 {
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
	if a.cancelSettingsSave != nil {
		a.cancelSettingsSave()
		a.cancelSettingsSave = nil
	}
	if err := a.st.SaveJSON("settings.json", a.settings); err != nil {
		log.Println("settings:", err)
	}
	if a.activeWakeCtx() != nil {
		a.notifySettingsChanged()
	}
}

// notifySettingsChanged updates reactive theme, hover-card, and tab readers
// after a.settings changes live.
func (a *App) notifySettingsChanged() {
	a.applyEditorLook()
	a.settingsVer.Set(a.settingsVer.Peek() + 1)
}

// applyEditorLook hands the code editors' settings to the values every
// editor and code area reads.
func (a *App) applyEditorLook() {
	widgets.SetMonoFont(a.settings.EditorFontFamily)
	widgets.SetEditorFontSize(a.settings.EditorFont)
	widgets.SetStickyScroll(!a.settings.NoStickyScroll)
}

// markSettingsDirty schedules a debounced SaveSettings on the UI thread,
// cancelled and flushed synchronously in shutdown.
func (a *App) markSettingsDirty() {
	if a.cancelSettingsSave != nil {
		a.cancelSettingsSave()
		a.cancelSettingsSave = nil
	}
	if c := a.activeWakeCtx(); c != nil {
		a.cancelSettingsSave = c.After(300*time.Millisecond, func() {
			a.cancelSettingsSave = nil
			a.SaveSettings()
		})
		return
	}
	a.SaveSettings()
}

func (a *App) activeWakeCtx() *ui.Context {
	a.queueMu.Lock()
	c := a.wakeCtx
	a.queueMu.Unlock()
	return c
}

func (a *App) bumpConns() {
	a.connsVer.Set(a.connsVer.Peek() + 1)
}

func (a *App) bumpProjects() {
	a.projectsVer.Set(a.projectsVer.Peek() + 1)
}

func (a *App) bumpReveal() {
	a.revealVer.Set(a.revealVer.Peek() + 1)
}

func (a *App) ensureConnSig(cn *connection.Conn) *ui.Signal[uint64] {
	if cn == nil {
		return nil
	}
	if a.connVer == nil {
		a.connVer = map[*connection.Conn]*ui.Signal[uint64]{}
	}
	sig, ok := a.connVer[cn]
	if !ok {
		sig = ui.NewSignal[uint64](0)
		a.connVer[cn] = sig
		prev := cn.OnChange
		cn.OnChange = func() {
			if prev != nil {
				prev()
			}
			sig.Set(sig.Peek() + 1)
		}
	}
	return sig
}

func (a *App) forgetConnSig(cn *connection.Conn) {
	delete(a.connVer, cn)
	delete(a.connLastUsed, cn)
}

func (a *App) drainIdentified() {
	list := a.identified
	a.identified = nil
	for _, ic := range list {
		a.offerIdentifiedEngine(ic.conn, ic.server)
	}
	a.flushToasts()
}

// disableAnimations disables transitions for the upcoming change in the
// focused window, as when a shortcut or palette chooses a tab.
func (a *App) disableAnimations() {
	if w := a.focusedWindow(); w != nil {
		w.disableAnimations()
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
	open                   *ui.Signal[bool]
	n                      int
	apply, discard, cancel func()
}

type closeRequest struct {
	open          *ui.Signal[bool]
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
