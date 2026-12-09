// Package app is the DGopher window: the navigator, the tabs, and the
// dialogs that act across them.
package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connectcmd"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/project"
	"dgopher/internal/redact"
	"dgopher/internal/secretcmd"
	"dgopher/internal/settings"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/state"
	"dgopher/internal/store"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/redis"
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
		defer dataview.RecoverBackground(a.Post, a.ShowReport, nil)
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

// job is work running on a connection, as Run SQL File or an import:
// quitting, disconnecting and deleting the connection list it with what
// stopping it loses, then stop it. done closes once it ended.
type job struct {
	conn   *connection.Conn
	title  string
	cancel context.CancelFunc
	done   chan struct{}
	// stopWait is how much longer than jobStopWait it may take to end
	// once stopped.
	stopWait time.Duration
}

// jobStopWait is how long disconnecting and quitting wait for the jobs
// they stop to end, rolling back what they left open, before the
// connections close. A variable so tests can shorten it.
var jobStopWait = 10 * time.Second

// StartJob registers a job, as dataview.Host says.
func (a *App) StartJob(cn *connection.Conn, title string, cancel context.CancelFunc) (finish func()) {
	return a.startJobWaiting(cn, title, cancel, 0)
}

// startJobWaiting is StartJob for a job that may take stopWait more than
// jobStopWait to end once stopped, as a restore running steps after.
func (a *App) startJobWaiting(cn *connection.Conn, title string, cancel context.CancelFunc, stopWait time.Duration) (finish func()) {
	j := &job{conn: cn, title: title, cancel: cancel, done: make(chan struct{}), stopWait: stopWait}
	a.jobsMu.Lock()
	a.jobs = append(a.jobs, j)
	a.jobsMu.Unlock()
	go a.followJobs()
	var once sync.Once
	return func() {
		once.Do(func() {
			a.jobsMu.Lock()
			a.jobs = slices.DeleteFunc(a.jobs, func(x *job) bool { return x == j })
			a.jobsMu.Unlock()
			go a.followJobs()
			close(j.done)
		})
	}
}

// followJobs holds keepRunning while any job runs and releases it after
// the last one ends, so a long import runs at full speed with the window
// hidden. It runs in its own goroutine: keepRunning waits for the main
// thread, which may be waiting for jobsMu, and a.Post would not do, as
// frames stop while the window is hidden. runningMu makes the calls take
// turns, and each acts on the job list as it is then.
func (a *App) followJobs() {
	if a.keepRunning == nil {
		return
	}
	a.runningMu.Lock()
	defer a.runningMu.Unlock()
	running := len(a.runningJobs()) > 0
	switch {
	case running && a.releaseRunning == nil:
		a.releaseRunning = a.keepRunning("Running a job")
	case !running && a.releaseRunning != nil:
		a.releaseRunning()
		a.releaseRunning = nil
	}
}

// runningJobs lists the jobs running, on every connection.
func (a *App) runningJobs() []*job {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	return slices.Clone(a.jobs)
}

// jobsOf lists the jobs running on the connections given.
func (a *App) jobsOf(conns ...*connection.Conn) []*job {
	var out []*job
	for _, j := range a.runningJobs() {
		if slices.Contains(conns, j.conn) {
			out = append(out, j)
		}
	}
	return out
}

// stopJobs cancels jobs, then waits for them to end, up to jobStopWait in
// all, and the longest stopWait of theirs more.
func stopJobs(jobs []*job) {
	wait := jobStopWait
	for _, j := range jobs {
		j.cancel()
		wait = max(wait, jobStopWait+j.stopWait)
	}
	timeout := time.After(wait)
	for _, j := range jobs {
		select {
		case <-j.done:
		case <-timeout:
			return
		}
	}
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

// Secrets are kept in the system keychain under the connection's ID and
// where they go: a password typed for one host is never sent to another,
// as when a shared project file changes the host of a connection, nor
// through a proxy, with a client certificate, through jump hosts or with
// a cloud identity it was not typed for.
func secretKey(cfg *db.Config, what string) string {
	// A cluster's nodes, the sentinels, a MongoDB deployment's hosts, the
	// client certificate, the jump hosts, the proxy and the identity are
	// where a password goes too.
	// They join only when set, for the keys of the passwords kept before
	// they existed to stay as they were.
	return keyOf(cfg, what, serverWhere(cfg)+clientCertWhere(cfg)+jumpWhere(cfg)+proxyWhere(cfg)+identityWhere(cfg))
}

// legacySecretKey is the key a secret was kept under before the client
// certificate, the jump hosts, the proxy and the identity joined it: the
// same as secretKey for a connection without them.
func legacySecretKey(cfg *db.Config, what string) string {
	return keyOf(cfg, what, serverWhere(cfg))
}

// keyOf is the keychain key of a secret of a connection that goes where
// says; an SSH secret goes to the SSH host alone.
func keyOf(cfg *db.Config, what, where string) string {
	if strings.HasPrefix(what, "ssh-") {
		where = fmt.Sprintf("ssh|%s|%d|%s|%s", cfg.SSH.Host, cfg.SSH.Port, cfg.SSH.User, cfg.SSH.KeyPath)
	}
	sum := sha256.Sum256([]byte(where))
	return "conn/" + cfg.ID + "/" + hex.EncodeToString(sum[:6]) + "/" + what
}

// serverWhere is the server a connection's password goes to, and its SSH
// tunnel.
func serverWhere(cfg *db.Config) string {
	return fmt.Sprintf("%s|%s|%d|%s|%s|%v|%s|%d|%s%s", cfg.Engine, cfg.Host, cfg.Port, cfg.User, cfg.Database,
		cfg.SSH.Enabled, cfg.SSH.Host, cfg.SSH.Port, cfg.SSH.User, redisWhere(cfg)+mongoWhere(cfg))
}

// redisWhere is where a Redis connection's passwords go besides its host,
// "" for one server.
func redisWhere(cfg *db.Config) string {
	if cfg.Redis == (db.RedisConfig{}) {
		return ""
	}
	return fmt.Sprintf("|redis|%s|%s|%s|%s", cfg.Redis.Mode, cfg.Redis.Nodes, cfg.Redis.Master, cfg.Redis.SentinelUser)
}

// clientCertWhere is the client certificate a connection logs in with,
// "" for none, which keeps the fingerprints of connections without one.
func clientCertWhere(cfg *db.Config) string {
	if cfg.CertFile == "" {
		return ""
	}
	return fmt.Sprintf("|cert|%q|%q", cfg.CertFile, cfg.KeyFile)
}

// jumpWhere is the SSH servers a connection goes through before its SSH
// host, "" for none, which keeps the fingerprints of connections without.
func jumpWhere(cfg *db.Config) string {
	if !cfg.SSH.Enabled || cfg.SSH.Jump == "" {
		return ""
	}
	return fmt.Sprintf("|jump|%q", cfg.SSH.Jump)
}

// proxyWhere is the proxy a connection goes through, "" for none, which
// keeps the fingerprints of connections without one.
func proxyWhere(cfg *db.Config) string {
	if cfg.Proxy.Kind == "" {
		return ""
	}
	p := cfg.Proxy
	return fmt.Sprintf("|proxy|%s|%s|%d|%s", p.Kind, p.Host, p.Port, p.User)
}

// identityWhere is the cloud identity a connection logs in with, and
// whether it sends its password as clear text, "" for neither, which
// keeps the fingerprints of connections without them.
func identityWhere(cfg *db.Config) string {
	if cfg.Identity == "" && !cfg.ClearTextPassword {
		return ""
	}
	return fmt.Sprintf("|identity|%s|%s|%s|%v", cfg.Identity, cfg.IdentityRegion, cfg.IdentityProfile, cfg.ClearTextPassword)
}

// projectEnvPrefix is what the environment variables named by a project
// file must start with: a cloned repository may not have the app send
// GITHUB_TOKEN, or any other variable, to a host of its choice.
const projectEnvPrefix = "DGOPHER_"

// envAllowed says why a connection may not read its password from its
// environment variable, "" when it may.
func envAllowed(cfg *db.Config) string {
	if cfg.PasswordEnv == "" || strings.HasPrefix(cfg.PasswordEnv, projectEnvPrefix) {
		return ""
	}
	return fmt.Sprintf("A connection may only read its password from a variable whose name starts with %s, not %s.", projectEnvPrefix, cfg.PasswordEnv)
}

// loadSecrets fills cfg's secrets from its variable and the keychain. It
// returns, by secretNames name, why a keychain read failed for another
// reason than absence; that secret is left empty, and what was read is
// filled all the same.
func (a *App) loadSecrets(cfg *db.Config) map[string]error {
	if cfg.Password == "" && cfg.PasswordEnv != "" && envAllowed(cfg) == "" {
		cfg.Password = os.Getenv(cfg.PasswordEnv)
	}
	sec := a.st.Secrets()
	if !sec.Available() {
		return nil
	}
	var unread map[string]error
	get := func(v *string, what string) {
		if *v != "" {
			return
		}
		got, err := sec.Get(secretKey(cfg, what))
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			if unread == nil {
				unread = map[string]error{}
			}
			unread[what] = err
		}
		*v = got
	}
	if passwordInKeychain(cfg) {
		get(&cfg.Password, "password")
	} else if cfg.Password == "" {
		// Not the password's source: a read that fails here costs nothing.
		cfg.Password, _ = sec.Get(secretKey(cfg, "password"))
	}
	if cfg.Redis.Mode == db.RedisSentinel {
		get(&cfg.Redis.SentinelPassword, "sentinel-password")
	}
	if cfg.Proxy.Kind != "" {
		get(&cfg.Proxy.Password, "proxy-password")
	}
	if cfg.SSH.Enabled {
		get(&cfg.SSH.Password, "ssh-password")
		get(&cfg.SSH.KeyPassphrase, "ssh-passphrase")
	}
	return unread
}

// passwordInKeychain reports whether cfg's password is the keychain's to
// give, so that one it cannot read leaves the connection without it.
func passwordInKeychain(cfg *db.Config) bool {
	return sourceOf(cfg) == sourceKeychain && !cfg.Engine.IsFile()
}

// saveSecrets keeps cfg's secrets in the keychain, and removes those left
// empty, but for a name in keep: a secret the keychain could not read, so
// that an empty field there is not a choice to remove it.
func (a *App) saveSecrets(cfg *db.Config, savePassword bool, keep map[string]error) error {
	sec := a.st.Secrets()
	if !sec.Available() {
		return nil
	}
	set := func(what, v string) error {
		if v == "" && keep[what] != nil {
			return nil
		}
		if v == "" || !savePassword {
			return sec.Delete(secretKey(cfg, what))
		}
		return sec.Set(secretKey(cfg, what), v)
	}
	return errors.Join(set("password", cfg.Password), set("ssh-password", cfg.SSH.Password), set("ssh-passphrase", cfg.SSH.KeyPassphrase),
		set("sentinel-password", cfg.Redis.SentinelPassword), set("proxy-password", cfg.Proxy.Password))
}

// withoutSecrets is cfg without the secrets secretNames names, as a
// connection keeps it in memory once they are in the keychain.
func withoutSecrets(cfg db.Config) db.Config {
	cfg.Password, cfg.SSH.Password, cfg.SSH.KeyPassphrase, cfg.Redis.SentinelPassword, cfg.Proxy.Password = "", "", "", "", ""
	return cfg
}

// secretNames are what a connection keeps in the keychain, as secretKey
// names them.
var secretNames = []string{"password", "ssh-password", "ssh-passphrase", "sentinel-password", "proxy-password"}

// secretValue is the secret of cfg that secretNames calls what.
func secretValue(cfg *db.Config, what string) string {
	switch what {
	case "password":
		return cfg.Password
	case "ssh-password":
		return cfg.SSH.Password
	case "ssh-passphrase":
		return cfg.SSH.KeyPassphrase
	case "sentinel-password":
		return cfg.Redis.SentinelPassword
	case "proxy-password":
		return cfg.Proxy.Password
	}
	return ""
}

func (a *App) deleteSecrets(cfg *db.Config) {
	sec := a.st.Secrets()
	for _, what := range secretNames {
		sec.Delete(secretKey(cfg, what))
		if old := legacySecretKey(cfg, what); old != secretKey(cfg, what) {
			sec.Delete(old)
		}
	}
}

// passwordLost reports whether a connection whose password is kept in the
// keychain had one under the key of before (legacySecretKey) and has none
// under its own: as after the proxy, the certificate, the jump hosts or the
// identity joined its key, or a pull added one of them. The old password is
// not for where it goes now, so it is asked for again.
func (a *App) passwordLost(cfg *db.Config) bool {
	if cfg.Password != "" || sourceOf(cfg) != sourceKeychain || cfg.Engine.IsFile() {
		return false
	}
	old := legacySecretKey(cfg, "password")
	if old == secretKey(cfg, "password") {
		return false
	}
	sec := a.st.Secrets()
	if !sec.Available() {
		return false
	}
	_, err := sec.Get(old)
	return err == nil
}

// keepPassword keeps a password typed again for a connection whose
// keychain lost it, and forgets the one kept under the key of before.
func (a *App) keepPassword(cfg *db.Config, pw string) {
	sec := a.st.Secrets()
	if err := sec.Set(secretKey(cfg, "password"), pw); err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not save the password in the keychain", err))
		return
	}
	sec.Delete(legacySecretKey(cfg, "password"))
}

func (a *App) knownHosts() []string {
	var files []string
	if home, err := os.UserHomeDir(); err == nil {
		files = append(files, filepath.Join(home, ".ssh", "known_hosts"))
	}
	return append(files, a.appKnownHosts)
}

// resolveCommandSecrets runs the commands that print a connection's
// secrets, for those not known yet. It runs off the main thread: a
// password manager may wait for a fingerprint.
func resolveCommandSecrets(ctx context.Context, cfg *db.Config) error {
	if runsServerPasswordCommand(cfg) {
		pw, err := secretcmd.Run(ctx, cfg.PasswordCommand)
		if err != nil {
			return fmt.Errorf("the password command failed: %w", err)
		}
		cfg.Password = pw
	}
	if runsSSHPasswordCommand(cfg) {
		pw, err := secretcmd.Run(ctx, cfg.SSH.PasswordCommand)
		if err != nil {
			return fmt.Errorf("the SSH command failed: %w", err)
		}
		// Never both: a key's passphrase is not for the server to see.
		if cfg.SSH.KeyPath != "" {
			cfg.SSH.KeyPassphrase = pw
		} else {
			cfg.SSH.Password = pw
		}
	}
	return nil
}

// runsPasswordCommand reports whether connecting with cfg runs a command
// for a secret (resolveCommandSecrets), which may ask the user, as a
// password manager does.
func runsPasswordCommand(cfg *db.Config) bool {
	return runsServerPasswordCommand(cfg) || runsSSHPasswordCommand(cfg)
}

func runsServerPasswordCommand(cfg *db.Config) bool {
	return cfg.PasswordCommand != "" && cfg.Password == ""
}

func runsSSHPasswordCommand(cfg *db.Config) bool {
	return cfg.SSH.Enabled && cfg.SSH.PasswordCommand != "" && cfg.SSH.Password == "" && cfg.SSH.KeyPassphrase == ""
}

// connectAttempt is a connect under way since started: its context,
// which cancel ends.
type connectAttempt struct {
	ctx     context.Context
	cancel  context.CancelFunc
	started time.Time
	// alert has a failure show on the connecting surface: unset while
	// only views that show it themselves asked (ConnectInline).
	alert bool
	// quiet has the attempt ask nothing, as a reconnect after a wake:
	// what would prompt leaves the connection failed, with a notification
	// (reconnectNeeds). Connect asking for the same attempt unsets it.
	quiet bool
	// progress, when set, hears each stage of the route as the connect
	// reaches it, on the connect's goroutine (db.WithConnectProgress).
	progress func(db.ConnectStage)
}

// startAttempt begins a connect attempt of cn, in place of any before;
// alert is whether its failure raises its error, quiet whether it asks
// nothing.
func (a *App) startAttempt(cn *connection.Conn, alert, quiet bool) *connectAttempt {
	a.endAttempt(cn, nil)
	ctx, cancel := context.WithCancel(context.Background())
	at := &connectAttempt{ctx: ctx, cancel: cancel, started: time.Now(), alert: alert, quiet: quiet}
	switch fl := a.flowOf(cn); {
	case fl == nil:
	case fl.step == stepFailed || fl.step == stepHostKeyChanged:
		a.dropFlow(fl) // what it says is the attempt's before
	default:
		at.progress = fl.progress // heard before a question came between
	}
	if a.connecting == nil {
		a.connecting = map[*connection.Conn]*connectAttempt{}
	}
	a.connecting[cn] = at
	a.invalidate()
	return at
}

// endAttempt stops and forgets cn's connect attempt: only at when it is
// not nil, as a late result must not end the attempt after it.
func (a *App) endAttempt(cn *connection.Conn, at *connectAttempt) {
	cur := a.connecting[cn]
	if cur == nil || at != nil && cur != at {
		return
	}
	cur.cancel()
	delete(a.connecting, cn)
}

// connectStarted is when connecting cn began, and whether it is under way
// and not waiting for the user, as for a password: what Cancel stops.
func (a *App) connectStarted(cn *connection.Conn) (time.Time, bool) {
	at := a.connecting[cn]
	if cn.Status != connection.StatusConnecting || at == nil {
		return time.Time{}, false
	}
	return at.started, true
}

// CancelConnect stops connecting cn, as the user asked: what it opens
// late is closed (Generation), and nothing waiting for it runs.
func (a *App) CancelConnect(cn *connection.Conn) {
	if cn.Status != connection.StatusConnecting {
		return
	}
	const why = "you cancelled connecting"
	cn.Generation++
	// Not idle: what connects as it comes into view would connect again
	// at once.
	cn.Fail(errors.New(why))
	cn.Waiters = nil
	a.endAttempt(cn, nil)
	a.Record(&cn.Config, audit.Event{Kind: audit.KindConnect, Detail: connectionSummary(&cn.Config), Err: errors.New(why)})
}

// Connect opens a connection, then runs then on the main thread; a
// failure shows on the connecting surface.
func (a *App) Connect(cn *connection.Conn, then func()) { a.connect(cn, then, true, false) }

// ConnectInline is Connect for a view that shows a failure itself, as a
// dashboard's panel or a tab waiting for its connection: the connecting
// surface does not say it again, unless something else asks for the same
// attempt with Connect, or the user answered a question of it there.
func (a *App) ConnectInline(cn *connection.Conn, then func()) { a.connect(cn, then, false, false) }

// connect connects cn, then runs then; alert is whether a failure raises
// its error, quiet whether the connect asks nothing (connectAttempt.quiet).
func (a *App) connect(cn *connection.Conn, then func(), alert, quiet bool) {
	switch cn.Status {
	case connection.StatusConnected:
		if then != nil {
			then()
		}
		return
	case connection.StatusConnecting:
		if then != nil {
			cn.Waiters = append(cn.Waiters, then)
		}
		if at := a.connecting[cn]; at != nil && alert {
			at.alert, at.quiet = true, false
		}
		return
	}
	if then != nil {
		cn.Waiters = append(cn.Waiters, then)
	}
	cfg := cn.Config
	if ask, details := a.trustCheck(cn); ask {
		// A file from a repository chose this destination: the user says
		// whether a password may go there, once per destination.
		cn.Waiters = nil
		if quiet {
			a.reconnectNeeds(cn, "its destination needs your agreement")
			return
		}
		a.askTrust(cn, &cfg, details, func() {
			a.trust(cn)
			a.connect(cn, then, alert, false)
		}, func() {
			// Not idle: what connects as it comes into view, as an
			// editor, would ask again each time.
			cn.Fail(errors.New("not connected: you did not agree to its destination"))
		})
		return
	}
	// What a later pull is compared with: the connection as it was when
	// trusted before the details were kept, or with its care raised since.
	a.trust(cn)
	if why := envAllowed(&cfg); why != "" {
		err := errors.New(why)
		cn.Fail(err)
		cn.Waiters = nil
		a.connectFailed(cn, alert, time.Now())
		return
	}
	cn.Status, cn.Err, cn.ErrKind, cn.Cause = connection.StatusConnecting, "", db.ProblemUnknown, nil
	gen := cn.Generation
	at := a.startAttempt(cn, alert, quiet)
	dataview.BackgroundResetOnPanic(a, func() {
		a.endAttempt(cn, at)
		if gen == cn.Generation {
			cn.Fail(errors.New("stopped on an internal error"))
			cn.Waiters = nil
		}
	}, func() func() {
		// The keychain can take a while to answer.
		// Only the password has a source that says the keychain keeps it;
		// the others may not exist, and the server says if one was needed.
		if why := a.loadSecrets(&cfg)["password"]; why != nil {
			// A password it could not give would reach the server as none.
			err := &db.SecretReadError{Name: "password", Err: why}
			return func() {
				a.endAttempt(cn, at)
				if gen != cn.Generation {
					return
				}
				a.Record(&cfg, audit.Event{Kind: audit.KindConnect, Detail: connectionSummary(&cfg), Err: err})
				cn.Fail(err)
				cn.Waiters = nil
				a.connectFailed(cn, at.alert, at.started)
			}
		}
		lost := a.passwordLost(&cfg)
		return func() {
			if gen != cn.Generation {
				return // disconnected meanwhile
			}
			a.askPasswordOrOpen(cn, cfg, lost, at.alert)
		}
	})
}

// askPasswordOrOpen opens a connection, once asked for its password when
// it is asked every time, or when the keychain lost it (passwordLost),
// which the user may then keep; alert is whether a failure shows on the
// connecting surface, past the question.
func (a *App) askPasswordOrOpen(cn *connection.Conn, cfg db.Config, lost, alert bool) {
	if (cfg.AskPassword || lost) && cfg.Password == "" && !cfg.Engine.IsFile() {
		at := a.connecting[cn]
		if at != nil && at.quiet {
			a.reconnectNeeds(cn, "a password is needed")
			return
		}
		var progress func(db.ConnectStage)
		if at != nil {
			progress = at.progress
		}
		// The question is the user's to cancel; its time is not connecting's.
		a.endAttempt(cn, nil)
		a.askPassword(cn, cfg, lost, alert, progress)
		return
	}
	if at := a.connecting[cn]; at != nil && at.quiet && runsPasswordCommand(&cfg) {
		a.reconnectNeeds(cn, "its password command may ask you")
		return
	}
	if at := a.connecting[cn]; at != nil && at.quiet && cfg.RunsBefore() {
		// A VPN or a cloud login may open a browser, or ask for a code.
		a.reconnectNeeds(cn, "its Run before command may ask you")
		return
	}
	a.open(cn, cfg, alert)
}

// open connects cn with cfg; alert is whether a failure shows on the
// connecting surface when no attempt runs already, as after a question.
func (a *App) open(cn *connection.Conn, cfg db.Config, alert bool) {
	cn.Status, cn.Err, cn.ErrKind, cn.Cause = connection.StatusConnecting, "", db.ProblemUnknown, nil
	known := a.knownHosts()
	// Every open, a reconnect too, takes up the opt-ins and credentials as
	// they are now; the pool's later connections keep what it opened with.
	cloud := a.cloudAccessFor(cn)
	gen := cn.Generation
	// Connect's, from the keychain on, unless a question came between.
	at := a.connecting[cn]
	if at == nil {
		at = a.startAttempt(cn, alert, false)
	}
	progress := at.progress
	if fl := a.flowOf(cn); fl != nil && fl.step == stepConnecting {
		progress = a.flowProgress(fl, progress)
	}
	// What the work opened, which the reset closes, tunnel and all, when
	// the work stops on a panic before the main thread takes it, with the
	// Run before command kept running.
	var opened db.Store
	var proc *connectcmd.Process
	beforeRan := false
	// This session's ending, which a connect after it waits for, follows
	// the last session's: it closes once the commands it started ended.
	prior, ending := a.nextEnding(cn)
	dataview.BackgroundResetOnPanic(a, func() {
		go closeStore(opened)
		a.endInBackground(ending, cfg, proc, beforeRan || opened != nil)
		a.endAttempt(cn, at)
		if gen == cn.Generation {
			cn.Fail(errors.New("stopped on an internal error"))
			cn.Waiters = nil
		}
	}, func() func() {
		ctx, cancel := context.WithTimeout(at.ctx, 45*time.Second+secretcmd.Timeout+readyWait(&cfg))
		defer cancel()
		ctx = db.WithConnectProgress(ctx, progress)
		var version, cloudNote string
		var server identifiedServer
		var cloudNames map[string]string
		err := prepareConnect(ctx, &cfg, prior)
		if err == nil {
			proc, err = startBefore(ctx, &cfg, progress)
			beforeRan = err == nil && cfg.RunsBefore()
		}
		if err == nil {
			cfg.Cloud, cloudNames = cloud.access(a.st.Secrets())
			opened, err = db.OpenStore(ctx, cfg, known)
		}
		if err == nil {
			if d, ok := opened.(*db.DB); ok {
				cloudNote = credentialsLoaded(ctx, d.SQL, cloudNames)
			}
			server = identifyStore(ctx, opened)
			version = server.shownVersion(cfg.Engine, opened.ServerVersion(ctx))
		}
		return func() {
			a.endAttempt(cn, at)
			if gen != cn.Generation {
				// Disconnected, or edited, meanwhile: this pool is not the
				// connection's any more.
				go closeStore(opened)
				a.endInBackground(ending, cfg, proc, beforeRan || opened != nil)
				return
			}
			ev := audit.Event{Kind: audit.KindConnect, Detail: connectionSummary(&cfg)}
			if err != nil {
				// Without what a password command printed: it may hold a
				// secret, which the live error below shows.
				ev.Err = err
			} else {
				if version != "" {
					ev.Detail += ", server " + widgets.FirstLine(version)
				}
				if s := tlsStateOf(opened); s != "" {
					ev.Detail += ", " + s
				}
				ev.Detail += cloudNote
			}
			a.Record(&cfg, ev)
			if err != nil {
				// What it started is ended, and Run after cleans up after
				// it, while the failure shows.
				a.endInBackground(ending, cfg, proc, beforeRan)
				cn.Fail(err)
				cn.Waiters = nil
				var hk *sshtunnel.HostKeyError
				if errors.As(err, &hk) && at.quiet {
					a.reconnectNeeds(cn, "its SSH server's host key needs checking")
					return
				}
				if errors.As(err, &hk) {
					a.askHostKey(cn, cfg, hk, at.alert, at.progress)
					return
				}
				a.connectFailed(cn, at.alert, at.started)
				return
			}
			// Its commands now end with the connection, as dropConnection ends them.
			close(ending)
			cn.Reset()
			cn.Status, cn.Store, cn.Version, cn.Command = connection.StatusConnected, opened, version, proc
			if beforeRan {
				a.Record(&cfg, beforeAudit(&cfg))
			}
			a.watchCommand(cn, cn.Generation, cfg, proc)
			cn.HeldAt = time.Now()
			// A pool every session shares is a local file's: no tunnel
			// to watch, and none to lose its transaction under.
			if d := cn.DB(); d == nil || !d.Single() {
				a.watchRoute(cn, cn.Generation, opened.RouteDone(), opened.RouteErr)
			}
			waiters := cn.Waiters
			cn.Waiters = nil
			if cn.DB() != nil {
				a.loadSchemas(cn, "")
			}
			for _, w := range waiters {
				w()
			}
			// Queued: offering here is an initialization cycle (savedKinds, open, saveConnForm).
			if server.mismatches(cfg.Engine) {
				a.identified = append(a.identified, identifiedConn{cn, server})
			}
		}
	})
}

// disconnect closes a connection the user disconnected, keeping its tabs:
// editors connect again at their next run, and the tabs showing what the
// connection holds wait for it, as at start, where they were. The table
// designer, with nothing to wait with, closes.
func (a *App) disconnect(cn *connection.Conn) {
	a.releaseTabs(cn)
	a.dropConnection(cn, "")
}

// releaseTabs lets the tabs of a connection that closes give up their
// sessions, as disconnect says; an open transaction's rollback is audited.
func (a *App) releaseTabs(cn *connection.Conn) { a.releaseTabsAs(cn, (*query.Tab).Disconnected) }

// releaseTabsAs is releaseTabs, whose editors give their session up with
// editor.
func (a *App) releaseTabsAs(cn *connection.Conn, editor func(*query.Tab)) {
	for _, t := range a.everyTab() {
		if t.Connection() != cn {
			continue
		}
		switch t := t.(type) {
		case *query.Tab:
			editor(t)
		case *waitingTab:
		default:
			s, ok := savedTabOf(t)
			if !ok {
				a.removeTab(t)
				t.Close()
				continue
			}
			a.ReplaceTab(t, &waitingTab{a: a, conn: cn, saved: s})
		}
	}
}

// closeConnection closes a connection with its tabs, as when it goes.
func (a *App) closeConnection(cn *connection.Conn) {
	for _, t := range a.everyTab() {
		if t.Connection() == cn {
			a.removeTab(t)
			t.Close()
		}
	}
	a.dropConnection(cn, "")
}

// dropConnection closes a connection whose tabs let it go: its jobs stop,
// its pools close, and what is known of its schema goes. detail, in the
// audit log, says why when it is not asked.
func (a *App) dropConnection(cn *connection.Conn, detail string) {
	jobs := a.jobsOf(cn)
	cn.Generation++
	// A connect under way stops, and what waited for it never runs.
	a.endAttempt(cn, nil)
	cn.Waiters = nil
	opened, proc, cfg := cn.Store, cn.Command, cn.Config
	if opened != nil {
		a.Record(&cn.Config, audit.Event{Kind: audit.KindDisconnect, Detail: detail})
	}
	cn.Store, cn.Command, cn.Status, cn.Err, cn.ErrKind, cn.Cause = nil, nil, connection.StatusIdle, "", db.ProblemUnknown, nil
	cn.Reset()
	// The work running on the pool ends first, rolling back what it left
	// open there; then what connecting started on this computer, which a
	// connect after this one waits for.
	ended := a.endingOf(cn, cfg, proc, opened != nil)
	go func() {
		defer ended()
		defer dataview.RecoverBackground(a.Post, a.ShowReport, nil)
		stopJobs(jobs)
		closeStore(opened)
	}()
}

// closeStore closes a connection's store, if one opened.
func closeStore(s db.Store) {
	if s != nil {
		s.Close()
	}
}

// loadSchemas reads the schemas of a connection's database, and opens its
// default schema in the navigator when it was asked to.
func (a *App) loadSchemas(cn *connection.Conn, database string) {
	connection.LoadSchemas(a, cn, database, func() {
		if database == "" && cn.ExpandWhenLoaded {
			cn.ExpandWhenLoaded = false
			a.expandDefaults(cn)
		}
	})
}

// refresh forgets what is known of a connection's schema.
func (a *App) refresh(cn *connection.Conn) {
	if cn.Status != connection.StatusConnected {
		return
	}
	cn.Reset()
	delete(a.nav.docs, cn.Config.ID)
	if cn.DB() != nil {
		a.loadSchemas(cn, "")
	}
}

// Tabs.

// AddTab puts a tab last, in front; one a restored tab waits to be takes
// that tab's place instead, in front only when that tab was not in view.
func (a *App) AddTab(t widgets.Tab) {
	if s, ok := savedTabOf(t); ok {
		for win, o := range a.everyTab() {
			w, ok := o.(*waitingTab)
			if !ok {
				continue
			}
			if waits, _ := savedTabOf(w); waits.same(s) {
				inView := win.panes.GroupOf(w).Tabs.Active() == w
				a.ReplaceTab(w, t)
				if !inView {
					a.findTab(func(o widgets.Tab) bool { return o == t })
				}
				return
			}
		}
	}
	a.tabs().Add(t)
}

// ReplaceTab puts a tab in the place of another, which closes. In view
// where the other was, it does not come into view (widgets.ShownNotifier),
// which would connect a waiting tab again just disconnected.
func (a *App) ReplaceTab(old, next widgets.Tab) {
	for _, w := range a.windows {
		if g := w.panes.GroupOf(old); g != nil && g.Tabs.Replace(old, next) {
			if g.InView == old {
				g.InView = next
			}
			old.Close()
			return
		}
	}
}

// KeysTo reports whether a tab takes the shortcuts pressed: the one in
// front of the focused group.
func (a *App) KeysTo(t widgets.Tab) bool { return t != nil && t == a.ActiveTab() }

func (a *App) ActiveTab() widgets.Tab { return a.window.ActiveTab() }

func (a *App) closeTab(i int) {
	if i < 0 || i >= a.tabs().Len() {
		return
	}
	a.closeTabOf(a.tabs().At(i))
}

// closeTabOf closes a tab of any window, once the user agrees to what
// closing it loses; Reopen Closed Tab opens it again.
func (a *App) closeTabOf(t widgets.Tab) { a.closeTogether([]widgets.Tab{t}) }

// closeActive closes the tab in front, as its key does: a pinned one
// stays, closed from its menu.
func (a *App) closeActive() {
	t := a.ActiveTab()
	switch {
	case t == nil:
	case a.tabs().Pinned(t):
		a.sayPinned(t)
	default:
		a.closeTabOf(t)
	}
}

// endTab closes a tab once the user agrees to what closing it loses, at
// once when it loses nothing, then runs then with the window and the
// place it had.
func (a *App) endTab(t widgets.Tab, title string, then func(w *window, g *panes.Group, at int)) {
	end := func() {
		if w, g, i, ok := a.removeTab(t); ok {
			t.Close()
			then(w, g, i)
		}
	}
	a.requestEnd(endClose, title, "", []widgets.Tab{t}, nil, end)
}

// NewQueryTab opens a SQL editor on a new query file of a connection, the
// key browser of a key-value engine's, or the console of a document
// engine's.
func (a *App) NewQueryTab(cn *connection.Conn, database, text string) {
	switch {
	case cn.Config.Engine.IsKeyValue():
		a.openRedis(cn)
		return
	case cn.Config.Engine.IsDocument():
		a.openMongoConsole(cn, database)
		return
	}
	a.newQueryFile(cn, database, text, nil)
}

// OpenTable opens a table's data, or brings its tab forward.
func (a *App) OpenTable(cn *connection.Conn, database string, obj db.Object, page int) {
	a.openTable(cn, database, obj, page, dataview.TableState{})
}

// openTableWith opens the table s keeps, showing its rows as s does; an
// open tab of it comes forward as it is.
func (a *App) openTableWith(cn *connection.Conn, s savedTab) {
	obj := db.Object{Schema: s.Schema, Name: s.Name, Kind: db.ObjectKind(s.ObjectKind), Rows: -1, Bytes: -1}
	a.openTable(cn, s.Database, obj, s.Page, s.tableState())
}

// openTable opens a table's data showing its rows as st does, or brings
// its tab forward, as it is.
func (a *App) openTable(cn *connection.Conn, database string, obj db.Object, page int, st dataview.TableState) {
	a.recordRecentTable(cn, database, obj)
	if t, ok := a.findTab(func(t widgets.Tab) bool {
		tt, ok := t.(*dataview.TableTab)
		return ok && tt.Conn == cn && tt.Database == database && tt.Object.Schema == obj.Schema && tt.Object.Name == obj.Name
	}); ok {
		t.(*dataview.TableTab).Page = page
		return
	}
	a.Connect(cn, func() {
		a.AddTab(dataview.NewTableTabWith(a, cn, database, obj, page, st))
	})
}

func (a *App) openRedis(cn *connection.Conn) {
	if a.ActivateTab(func(t widgets.Tab) bool { rt, ok := t.(*redis.Tab); return ok && rt.Connection() == cn }) {
		return
	}
	a.Connect(cn, func() {
		a.AddTab(redis.New(a, cn))
	})
}

// Dialogs.

type alertRequest struct {
	open   bool
	report widgets.ErrorReport
	// details is whether the report's full text is shown under its hint.
	details bool
}

func (a *App) ShowError(title, message string) {
	a.ShowReport(widgets.ErrorReport{Title: title, Detail: message})
}

// ShowReport shows an error, after those shown before it; one already
// waiting with the same title and text is not shown twice. The one shown
// does not count: its own action, as Retry, may raise it again.
func (a *App) ShowReport(r widgets.ErrorReport) {
	r.Detail = redact.Secrets(r.Detail)
	if a.showAlert(r) {
		a.noteReport(r)
	}
}

// showAlert queues r's dialog, unless the same one already waits, and
// reports whether it did.
func (a *App) showAlert(r widgets.ErrorReport) bool {
	if len(a.alerts) > 1 && slices.ContainsFunc(a.alerts[1:], func(al *alertRequest) bool {
		return al.report.Title == r.Title && al.report.Detail == r.Detail
	}) {
		return false
	}
	a.alerts = append(a.alerts, &alertRequest{open: true, report: r})
	return true
}

// noteReport records an error report in the notifications.
func (a *App) noteReport(r widgets.ErrorReport) {
	a.note(notification{isError: true, title: r.Title, hint: r.Hint, detail: redact.Secrets(r.Detail), actions: r.Actions})
}

// connectFailed reports cn's failed connect, begun at started:
// on the connecting surface when asked for an alert, or when the user
// answered a question of it there, else in the notifications alone, as
// the view that asked shows it; the sheet that connects cn in place
// shows it on its route.
func (a *App) connectFailed(cn *connection.Conn, alert bool, started time.Time) {
	r := a.connectionReport(cn, nil)
	a.Notify(dataview.Notice{Started: started, Title: "Could not connect " + cn.Config.Name, Body: dataview.NoticeError(cn.Err)})
	fl := a.flowOf(cn)
	if a.sheetConnects(cn) || !alert && (fl == nil || fl.inSheet) {
		a.dropFlow(fl)
		a.noteReport(r)
		return
	}
	a.showFailure(cn, r)
}

// ConnectionReport is a failed connection's report, for a view that shows
// it itself.
func (a *App) ConnectionReport(cn *connection.Conn) widgets.ErrorReport {
	return a.connectionReport(cn, nil)
}

// connectionReport is a failed connection's report, whose Retry (retry,
// or connecting, when nil) and Edit act only while the connection exists.
// A notification keeps them for the session, so they hold its project and
// ID rather than the connection and its catalog.
func (a *App) connectionReport(cn *connection.Conn, retry func(*connection.Conn)) widgets.ErrorReport {
	if retry == nil {
		retry = a.connectAgain
	}
	return widgets.ConnectionReport(cn, a.kept(cn, retry), a.kept(cn, a.openConnForm))
}

// connectAgain connects cn, as Retry of a failed connect does.
func (a *App) connectAgain(cn *connection.Conn) { a.Connect(cn, nil) }

// kept is run on cn, while a connection of cn's project and ID exists:
// it holds those, not the connection and its catalog, as a notification
// keeps it for the session.
func (a *App) kept(cn *connection.Conn, run func(*connection.Conn)) func() {
	p, id := cn.Project, cn.Config.ID
	return func() {
		if i := slices.IndexFunc(a.conns, func(x *connection.Conn) bool { return x.Project == p && x.Config.ID == id }); i >= 0 {
			run(a.conns[i])
		}
	}
}

// frontAlert is the error shown, nil when there is none.
func (a *App) frontAlert() *alertRequest {
	if len(a.alerts) == 0 {
		return nil
	}
	return a.alerts[0]
}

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

// sharedFingerprint identifies a connection by where it sends a
// password, how safely, and how it gets one: a change to any, as in a
// pull of the project, asks again.
func sharedFingerprint(cfg *db.Config, projectDir string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%s|%d|%s|%s|%s|%q|%v|%s|%d|%s|%q|%s|%q|%q%s", projectDir, cfg.ID, cfg.Engine, cfg.Host, cfg.Port,
		cfg.User, cfg.Database, cfg.TLS, cfg.CAFile, cfg.SSH.Enabled, cfg.SSH.Host, cfg.SSH.Port, cfg.SSH.User, cfg.SSH.KeyPath,
		cfg.PasswordEnv, cfg.PasswordCommand, cfg.SSH.PasswordCommand, redisWhere(cfg)+mongoWhere(cfg)+clientCertWhere(cfg)+jumpWhere(cfg)+proxyWhere(cfg)+identityWhere(cfg)+onConnectWhere(cfg))))
	return hex.EncodeToString(sum[:])
}

// trusted reports whether a connection may connect without asking: the
// user agreed to it as it is (trustCheck).
func (a *App) trusted(cn *connection.Conn) bool {
	ask, _ := a.trustCheck(cn)
	return !ask
}

// trust records that the user agreed to the connection as it is: its
// fingerprint, and the details a later prompt compares with.
func (a *App) trust(cn *connection.Conn) {
	changed := false
	if fp := sharedFingerprint(&cn.Config, cn.Project.Dir); !slices.Contains(a.settings.TrustedShared, fp) {
		a.settings.TrustedShared = append(a.settings.TrustedShared, fp)
		changed = true
	}
	now := trustSnapshot(&cn.Config)
	key := trustKey(cn)
	if was, ok := a.settings.TrustedDetails[key]; !ok || !slices.Equal(was.Rows, now.Rows) || was.Env != now.Env ||
		was.ReadOnly != now.ReadOnly || was.ManualCommit != now.ManualCommit {
		if a.settings.TrustedDetails == nil {
			a.settings.TrustedDetails = map[string]settings.TrustedDetail{}
		}
		a.settings.TrustedDetails[key] = now
		changed = true
	}
	if changed {
		a.SaveSettings()
	}
}

// trustKey is what the details a user agreed to are kept by: the project
// folder and the connection's ID.
func trustKey(cn *connection.Conn) string { return trustKeyOf(cn.Project.Dir, cn.Config.ID) }

func trustKeyOf(projectDir, id string) string { return projectDir + "\x00" + id }

// trustSnapshot is a connection as the user agrees to it, without a
// secret.
func trustSnapshot(cfg *db.Config) settings.TrustedDetail {
	return settings.TrustedDetail{Rows: detailRows(secretDetails(cfg)), Env: cfg.Env, ReadOnly: cfg.ReadOnly, ManualCommit: cfg.ManualCommit(),
		NoRowsToChat: cfg.NoRowsToChat}
}

// detailRows are details as a snapshot keeps them, "Label: value".
func detailRows(details []agreementRow) []string {
	return lists.Map(details, func(d agreementRow) string { return d.Label + ": " + d.Value })
}

// trustCheck compares a connection with what the user last agreed to:
// whether to ask before it connects, and the details to show, those that
// changed since marked. It asks when its fingerprint is new, when where
// its secrets go or how safely changed, or when the care taken with it
// dropped. A connection trusted before the details were kept has none to
// compare with: it asks only for a new fingerprint, and trust keeps the
// values it has as the baseline.
func (a *App) trustCheck(cn *connection.Conn) (ask bool, details []agreementRow) {
	cfg := &cn.Config
	ask = !slices.Contains(a.settings.TrustedShared, sharedFingerprint(cfg, cn.Project.Dir))
	details = secretDetails(cfg)
	was, ok := a.settings.TrustedDetails[trustKey(cn)]
	if !ok {
		return ask, append(details, protectionDetails(cfg, nil)...)
	}
	now := detailRows(details)
	for i, row := range now {
		if !slices.Contains(was.Rows, row) {
			details[i].Changed, ask = true, true
		}
	}
	if slices.ContainsFunc(was.Rows, func(row string) bool { return !slices.Contains(now, row) }) {
		ask = true
	}
	return ask || protectionDropped(was, cfg), append(details, protectionDetails(cfg, &was)...)
}

// protectionDropped reports whether a connection is treated with less
// care than when the user agreed to it: a less careful environment,
// read-only no more, auto-commit where commits were manual, or its rows
// sent to the AI chat where they were kept from it. More care asks
// nothing.
func protectionDropped(was settings.TrustedDetail, cfg *db.Config) bool {
	rank := func(e db.Environment) int { return slices.Index(db.Environments(), db.NormalizeEnvironment(e)) }
	return rank(cfg.Env) < rank(was.Env) || was.ReadOnly && !cfg.ReadOnly || was.ManualCommit && !cfg.ManualCommit() ||
		was.NoRowsToChat && !cfg.NoRowsToChat
}

// secretDetails lists what decides where a connection sends its secrets,
// how safely, and what it runs to get them, a row each: what the user
// agrees to before a shared connection connects. None holds a secret.
func secretDetails(cfg *db.Config) []agreementRow {
	// An SSH host of ~/.ssh/config is agreed to as this computer's file
	// resolves it, so that a changed bastion asks again.
	typedJump := strings.TrimSpace(cfg.SSH.Jump)
	resolved := withAlias(*cfg)
	cfg = &resolved
	var out []agreementRow
	add := func(label, value string) { out = append(out, agreementRow{Label: label, Value: value}) }
	file := cfg.Engine.IsFile()
	if file {
		add("File", serverText(cfg))
	} else {
		add("Server", serverText(cfg))
		add("TLS", tlsText(cfg.TLS))
		add("CA file", cmp.Or(cfg.CAFile, "none: the system's"))
		cert := "none"
		if cfg.CertFile != "" {
			cert = cfg.CertFile + ", key " + cfg.KeyFile
		}
		add("Client certificate", cert)
		proxy := "none"
		if p := cfg.Proxy; p.Kind != "" {
			proxy = strings.ToUpper(p.Kind) + " " + net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
			if p.User != "" {
				proxy = strings.ToUpper(p.Kind) + " " + p.User + "@" + net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
			}
		}
		add("Proxy", proxy)
		ssh := "none"
		if s := cfg.SSH; s.Enabled {
			ssh = s.User + "@" + net.JoinHostPort(s.Host, strconv.Itoa(cmp.Or(s.Port, 22)))
			if s.KeyPath != "" {
				ssh += ", key " + s.KeyPath
			}
			if s.UseAgent {
				ssh += ", the SSH agent"
			}
			if s.Alias != "" {
				ssh = s.Alias + ", from ~/.ssh/config on this computer: " + ssh
			}
		}
		add("SSH", ssh)
		if cfg.SSH.Enabled {
			jumps := cmp.Or(cfg.SSH.Jump, "none")
			if cfg.SSH.Alias != "" && typedJump == "" && cfg.SSH.Jump != "" {
				jumps += ", from ~/.ssh/config"
			}
			add("Jump hosts", jumps)
		}
	}
	switch src := sourceOf(cfg); {
	case src == sourceCommand:
		add("Password", "printed by running "+cfg.PasswordCommand+" on this computer")
	case src == sourceEnv:
		add("Password", "the variable $"+cfg.PasswordEnv+" of this computer")
	case file:
	case src == sourceIdentity:
		add("Password", "none: the identity's token takes its place")
	case src == sourceAsk:
		add("Password", "asked for at each connect")
	default:
		add("Password", "the one kept for it in this computer's keychain, if any")
	}
	// A file may name a command or a variable beside the password's
	// source: they run, or are read, when the source gives nothing.
	if cfg.PasswordCommand != "" && sourceOf(cfg) != sourceCommand {
		add("Password command", "runs "+cfg.PasswordCommand+" on this computer")
	}
	if cfg.PasswordEnv != "" && sourceOf(cfg) != sourceEnv {
		add("Password variable", "$"+cfg.PasswordEnv)
	}
	switch {
	case cfg.SSH.Enabled && cfg.SSH.PasswordCommand != "":
		add("SSH secret", "printed by running "+cfg.SSH.PasswordCommand+" on this computer")
	case cfg.SSH.Enabled && !file:
		add("SSH secret", "the one kept for it in this computer's keychain, if any")
	}
	if cfg.Identity != "" {
		add("Identity", cfg.Identity.Label()+": runs "+commandText(db.IdentityCommand(cfg))+" on this computer, and sends the cloud token it prints")
	}
	if o := cfg.OnConnect; strings.TrimSpace(o.Before) != "" {
		add("Run before", beforeText(o))
		add("Run after", cmp.Or(commandRuns(o.After), "none"))
	} else if strings.TrimSpace(o.After) != "" {
		add("Run after", commandRuns(o.After))
	}
	if s := strings.TrimSpace(cfg.OnConnect.Statements); s != "" {
		add("Statements", s)
	}
	if cfg.Engine.ClearTextPassword() || cfg.ClearTextPassword {
		clear := "no"
		if cfg.ClearTextPassword {
			clear = "yes: the password goes as it is, as LDAP and PAM logins need"
		}
		add("Clear-text password", clear)
	}
	return out
}

// protectionDetails says how carefully the app treats a connection, each
// row marked when it differs from was, when the user agreed to one.
func protectionDetails(cfg *db.Config, was *settings.TrustedDetail) []agreementRow {
	readOnly := "no"
	if cfg.ReadOnly {
		readOnly = "yes: the app refuses writes"
	}
	out := []agreementRow{
		{Label: "Environment", Value: cfg.Env.Label(), Changed: was != nil && db.NormalizeEnvironment(was.Env) != db.NormalizeEnvironment(cfg.Env)},
		{Label: "Read-only", Value: readOnly, Changed: was != nil && was.ReadOnly != cfg.ReadOnly},
	}
	chatRows := "yes: reads the AI chat runs send rows to its agent"
	if cfg.NoRowsToChat {
		chatRows = "no: the AI chat's agent sees the schema, no data"
	}
	out = append(out, agreementRow{Label: "Rows to the AI chat", Value: chatRows, Changed: was != nil && was.NoRowsToChat != cfg.NoRowsToChat})
	if cfg.Engine.Transactions() {
		commit := "automatic: each statement commits"
		if cfg.ManualCommit() {
			commit = "manual: writes wait for Commit"
		}
		out = append(out, agreementRow{Label: "Commit", Value: commit, Changed: was != nil && was.ManualCommit != cfg.ManualCommit()})
	}
	return out
}

// tlsText says how safely a TLS mode sends the password.
func tlsText(m db.TLSMode) string {
	switch m {
	case db.TLSPrefer:
		return "prefer, unverified: TLS if the server offers it, its certificate not checked; else none"
	case db.TLSRequire:
		return "require, unverified: TLS, the server's certificate not checked"
	case db.TLSVerifyFull:
		return "verify-full: TLS, the server's certificate and host name checked"
	}
	return "off: no TLS, the password and the data go as they are"
}

// commandText writes a command's words as a shell would read them back,
// quoting a word with a space, a quote or another such character.
func commandText(argv []string) string {
	words := make([]string, len(argv))
	for i, w := range argv {
		plain := w != "" && !strings.ContainsFunc(w, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@,+%", r))
		})
		if plain {
			words[i] = w
		} else {
			words[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
}

// serverText says which server a connection goes to: the engine, the user
// and the address, and the database; a file's path.
func serverText(cfg *db.Config) string {
	if cfg.Engine.IsFile() {
		return cfg.Engine.Label() + " file " + cfg.Database
	}
	where := cfg.Engine.Label() + " at " + cfg.User + "@" + cfg.Host
	if cfg.Port > 0 {
		where += fmt.Sprintf(":%d", cfg.Port)
	}
	switch cfg.Redis.Mode {
	case db.RedisCluster:
		where += " and the nodes of its cluster"
		if cfg.Redis.Nodes != "" {
			where += ", " + cfg.Redis.Nodes + " among them"
		}
	case db.RedisSentinel:
		where = "the Redis master " + cfg.Redis.Master + " that the sentinels at " + cfg.Host + ":" + strconv.Itoa(cfg.Port)
		if cfg.Redis.Nodes != "" {
			where += ", " + cfg.Redis.Nodes
		}
		where += " name"
		if cfg.Redis.SentinelUser != "" {
			where += ", logging in to them as " + cfg.Redis.SentinelUser
		}
	}
	if cfg.Database != "" {
		where += ", database " + cfg.Database
	}
	return where
}

// sharedDestination says where a shared connection would send what.
func sharedDestination(cfg *db.Config, projectName string) string {
	where := serverText(cfg)
	if cfg.SSH.Enabled {
		where += ", through SSH " + cfg.SSH.User + "@" + cfg.SSH.Host
	}
	if cfg.Engine.IsFile() {
		return "The project " + projectName + " (" + project.File + ") asks to open the " + where + ". Open it only if you expect this file."
	}
	if cfg.Proxy.Kind != "" {
		where += ", through the proxy " + cfg.Proxy.Host
	}
	secret := "the password you type or keep for it"
	switch {
	case cfg.Identity != "":
		secret = "a token of your cloud login, printed by running the command " + commandText(db.IdentityCommand(cfg)) + " on this computer"
	case cfg.PasswordCommand != "":
		secret = "the password printed by running the command " + cfg.PasswordCommand + " on this computer"
	case cfg.PasswordEnv != "":
		secret = "the password in $" + cfg.PasswordEnv
	}
	if cfg.ClearTextPassword && cfg.Identity == "" {
		secret += " as clear text"
	}
	if cfg.SSH.Enabled && cfg.SSH.PasswordCommand != "" {
		secret += ", and the SSH secret printed by running the command " + cfg.SSH.PasswordCommand
	}
	return "The project " + projectName + " (" + project.File + ") asks to connect to " + where + ", sending " + secret + ". Connect only if you expect this destination and these commands."
}
