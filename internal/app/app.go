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
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// App is the state of the app and its windows.
type App struct {
	// window is the window tabs open in and come forward in: the one
	// being drawn, and while posted work runs, the one the user last used.
	*window
	// drawing is the window a frame is drawing, nil between frames: a tab
	// brought forward then stays in its window, which comes to the front.
	drawing     *window
	main        *window
	windows     []*window
	lastFocused *window
	// makeWindow makes the system's window of a window, nil without the
	// system's windows, as in tests.
	makeWindow func(*window)
	// windowFocused reports whether a window has the keyboard focus, and
	// deliverNotice tells of a notice by the system (Notify). Both are the
	// system's, nil without its windows.
	windowFocused func(*window) bool
	deliverNotice func(alerting)
	// keepRunning keeps the system from slowing the app down while its
	// windows are out of sight, as macOS's App Nap does, until release is
	// called: the system's, nil without its windows.
	keepRunning func(reason string) (release func())
	// setMenu sets the system's menu bar: the system's, nil without its
	// windows, where the menu's plugins, such as the updater's, are not
	// set up.
	setMenu func(*mygo.Menu)
	// releaseRunning ends keepRunning's hold, nil while none is held;
	// runningMu guards it.
	runningMu      sync.Mutex
	releaseRunning func()
	st             *store.Store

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

	// jobs are the work running on connections (StartJob), which ends on
	// other goroutines.
	jobsMu sync.Mutex
	jobs   []*job
	// working counts the background work under way (Background), and
	// busySince is when the app last began to work: the status bar shows
	// work once it has gone on a moment.
	working   atomic.Int64
	busySince time.Time
	// busyShown is when the bar of the work last showed, which keeps it
	// up a moment.
	busyShown time.Time
	// instant has the next frame show what changed at once, as what a
	// picker chose by its keys.
	instant bool

	nav navState
	// cardWanted is the sidebar card a menu's Show Card or an Alt+click
	// asked for, shown as its row is next built.
	cardWanted string
	connForm   *connForm
	data       dataview.Dialogs
	queries    query.Dialogs
	confirm    *widgets.ConfirmRequest
	// endings close, by connection (trustKey), once what its last session
	// started on this computer has ended; a connect or a test waits for
	// it. Kept apart from the connection, which a project's reload makes
	// anew while its commands may still be ending.
	endings map[string]<-chan struct{}
	// confirmQueue are the requests asked while another was shown.
	confirmQueue []*widgets.ConfirmRequest
	// flows are the connects that need the user: the connecting surface
	// shows the first of those it shows (surfaceFlows), the others wait.
	flows     []*connectFlow
	alerts    []*alertRequest // the first is shown, the others wait
	palette   *paletteState
	closing   *closeRequest
	pending   *pendingAsk
	importing *importState
	sqlFile   *sqlFileRun
	projects  []*project.Project
	// queryWatches follow the projects' query folders; a project without
	// one has its folder walked every few seconds instead.
	queryWatches map[*project.Project]query.FileWatch
	// queryWatchAt is when to try watching a project's folder again after
	// it could not be: a folder too big to watch is not walked at each poll.
	queryWatchAt map[*project.Project]time.Time
	newProject   *newProjectForm
	// extensions is the question before DuckDB extensions download, nil
	// for none (askExtensions).
	extensions *extensionAsk
	// cloudOptIn asks to let a DuckDB file read cloud storage, nil when
	// closed (AskCloudAccess).
	cloudOptIn *cloudOptIn
	// storageSheet is the storage credential sheet, nil when closed.
	storageSheet *storageSheet
	schemaPicker *schemaPicker
	renaming     *renameForm
	generating   *generateState
	// closedTabs are the tabs the user closed, the latest last (rememberClosed).
	closedTabs []closedTab
	// catalogQueries shows the catalog queries of a connection.
	catalogQueries *catalogView
	backup         *backupDialog
	copying        *copyDialog
	rowCompare     *rowCompareDialog
	filling        *fillDialog
	addingPanel    *addToDashboard
	savingModel    *saveModelForm
	keys           *keysEditor
	keymapFile     keymapFile
	themes         []widgets.Theme // the built-in and the user's
	// The guided tour: whether it shows, its stop, and the bounds of the
	// parts of the window it shows, as the last frame laid them out.
	touring   bool
	tourStop  int
	tourParts map[string]ui.Rect
	newModel  *newModelForm
	// dbeaverImport is the dialog importing DBeaver's connections.
	dbeaverImport *dbeaverImport
	// fileLists are the projects' dashboards and models, by folder: a
	// menu asks for them each frame it shows.
	fileLists map[string]readFiles
	// bookmarkLists are the projects' bookmarks, by project folder.
	bookmarkLists map[string]bookmarkList
	quitting      bool // the user agreed to what quitting loses
	idleWarn      *idleWarning
	// idleRolledBack is the transaction the idle limit rolled back last.
	idleRolledBack idleRollback
	snippetForm    *snippetForm
	history        *historyState
	toasts         []pendingToast // shown in the next frame
	// identified are the servers found on connect to be other engines
	// than their connections are set to, told of in the next frame.
	identified []identifiedConn
	// notes are the session's notifications, oldest first.
	notes      []notification
	noteSeq    int
	notesShown bool
	noteOpen   int // the seq of the notification shown whole, 0 for none
	// noteDetails is whether that notification's full text is shown.
	noteDetails bool
	// notesByKey is whether the list was opened by its key, which moves
	// the focus into it; noteCursor is the seq of the row its arrows
	// highlight, 0 for none.
	notesByKey bool
	noteCursor int

	settingsOpen  bool
	settingsPage  int // an index of settingsPages
	shortcutsOpen bool
	whatsNewOpen  bool
	whatsNewNotes string // the open dialog's release notes
	// shortcutsFind filters the list of keys.
	shortcutsFind string
	settingsDirty bool
	// layout is the windows' layout, which ui keeps, when there is one,
	// as layoutSaved was last written to it.
	layout, layoutSaved widgets.Layout
	// zoomSteps adds the gestures that zoom the window up into steps.
	zoomSteps widgets.ZoomSteps
	ui        *state.DB
	clipboard func(string)
	readClip  func() string

	// recordProjects are the projects by the prefix of their
	// connections' IDs, for Record and RecordTyped, which may run on any
	// goroutine.
	auditMu        sync.Mutex
	recordProjects map[string]*project.Project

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
	a.window, a.windows = a.main, []*window{a.main}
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
	a.recordProjects = map[string]*project.Project{}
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
	a.queueMu.Lock()
	a.queue = append(a.queue, fn)
	a.queueMu.Unlock()
	a.invalidate()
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
			fn()
		}
	}
}

// Background runs work on another goroutine; the function it returns
// runs on the main thread. A panic of the work is shown, and the app goes
// on.
func (a *App) Background(work func() func()) {
	if a.working.Add(1) == 1 {
		a.invalidate() // started after the status bar was drawn, it shows next frame
	}
	go func() {
		var apply func()
		// It ends once its result is applied, or after a panic, which
		// RecoverBackground below reports first.
		defer a.Post(func() {
			a.working.Add(-1)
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
	if a.working.Load() > 0 || len(a.connecting) > 0 {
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
