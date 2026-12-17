// Package query is the query tab: the SQL editor of a file, the statements
// it runs, their results, and its parameters, completion and find.
package query

import (
	"context"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/project"
	"dgopher/internal/safety"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/chat"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// result is the outcome of one statement.
type result struct {
	sql  string
	verb string
	// stmt is the statement as run, which a refresh runs again.
	stmt safety.Statement
	// table is the one table the rows are read from, as written, else
	// tableWhy says why there is none; schema is where the editor's
	// session found an unqualified table, as the statement ran.
	table     sqltext.TableRef
	tableWhy  string
	schema    string
	schemaErr error
	// view shows the rows of a statement that returned some; nil for
	// none.
	view     *dataview.Viewer
	affected int64
	elapsed  time.Duration
	err      string
	rowsMode bool // returned rows, rather than a count
	// errInfo is what the database said of a failed statement, and start
	// where the statement starts in the editor (-1 when unknown).
	errInfo db.ErrorInfo
	errHint string // the hint of a connection error, "" for others
	start   int
	// skip counts the bytes the app put before the editor's text.
	skip int
	// pinned keeps the result when the next run replaces the others.
	pinned bool
	// name and tip are its tab's name before numbering and its tooltip,
	// made once from the statement (resultNames, resultTip).
	name, tip string
	// plan is what an explain's rows tell, nil for other rows, with the
	// advice about it; planMode is how it shows, planSel the step chosen.
	plan     *db.Plan
	advice   []db.Advice
	planMode *ui.Signal[int]
	planSel  *ui.Signal[*db.PlanNode]
	// compareWith is the plan it is compared with (compareOptions), and
	// compareSel the step chosen of that plan.
	compareWith *ui.Signal[*db.Plan]
	compareSel  *ui.Signal[*db.PlanNode]
	// preview is what Preview Changes read the rows for, nil for another
	// result.
	preview *writePreview
	// missing is the DuckDB extension the statement failed without, nil
	// for none.
	missing *missingExtension
	// cloudOff is where a DuckDB file without cloud access was refused
	// reading from, as "S3"; "" for another error (cloudOffOf).
	cloudOff string
}

func (r *result) modeSig() *ui.Signal[int] {
	if r.planMode == nil {
		r.planMode = ui.NewSignal(planTree)
	}
	return r.planMode
}

func (r *result) selSig() *ui.Signal[*db.PlanNode] {
	if r.planSel == nil {
		r.planSel = ui.NewSignal[*db.PlanNode](nil)
	}
	return r.planSel
}

func (r *result) compareWithSig() *ui.Signal[*db.Plan] {
	if r.compareWith == nil {
		r.compareWith = ui.NewSignal[*db.Plan](nil)
	}
	return r.compareWith
}

func (r *result) compareSelSig() *ui.Signal[*db.PlanNode] {
	if r.compareSel == nil {
		r.compareSel = ui.NewSignal[*db.PlanNode](nil)
	}
	return r.compareSel
}

// resultSet is what runs brought: their results, the one in front, and
// the messages.
type resultSet struct {
	results   []*result
	resultIdx int // len(results) for the messages
	messages  []message
}

type message struct {
	at   time.Time
	text string
	// detail is more of what text says, shown on hover.
	detail string
	sql    string
	err    bool
	// head is what a statement did, as "3 rows affected", and meta its
	// verb and time: the Output's headline while it is the last to have
	// ended; "" for what is not a statement's outcome.
	head, meta string
}

// Tab is a SQL editor with its results, on a session of its own.
type Tab struct {
	a         Host
	Conn      *connection.Conn
	Database  string
	Name      string
	closed    bool
	closeDone chan struct{}
	fileFields
	statementFields
	runFields
	sessionFields
	dockFields
	chatFields
	analysisFields
	// scan is what the tab knows of its statements' cloud files
	// (scanCheck.check).
	scan           scanCheck
	paramsBarState paramsBarState

	// Editor is the editor the keys go to: the script's, or in the
	// notebook view the focused cell's. script holds the file's text, in
	// either view (FileText).
	Editor        *editor.Editor
	script        *editor.Editor
	editorPercent *ui.Signal[float32]
	// nb is the notebook view, nil for the script.
	nb             *notebook
	syncedSettings uint64
	ac             completion
	// snippet is the fields of a snippet being filled in, nil for none.
	snippet *snippetSession

	// Reactive version counters and state signals driving mounted views.
	runVer     *ui.Signal[uint64]
	resultsVer *ui.Signal[uint64]
	fileVer    *ui.Signal[uint64]
	envVer     *ui.Signal[uint64]
	nbVer      *ui.Signal[uint64]
	dockNarrow *ui.Signal[bool]
	flashVer   *ui.Signal[uint64]
	problemSig *ui.Signal[problemState]
	vimStatus  *ui.Signal[string]

	host.SessionTxState
	// resultSet is what the dock shows and a run adds to: the script's,
	// or in the notebook the bound cell's.
	*resultSet
}

// problemState is the diagnostic at the caret, tracked reactively for problemBar.
type problemState struct {
	ok   bool
	prob editor.Problem
}

func bumpVer(sig *ui.Signal[uint64]) {
	if sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

func (q *Tab) bumpRun() { bumpVer(q.runVer) }
func (q *Tab) bumpResults() {
	bumpVer(q.resultsVer)
	if q.nb != nil {
		q.nb.bumpBound()
	}
}
func (q *Tab) bumpFile() { bumpVer(q.fileVer) }
func (q *Tab) bumpEnv()  { bumpVer(q.envVer) }
func (q *Tab) bumpNB()   { bumpVer(q.nbVer) }

func (q *Tab) trackRun() {
	if q.runVer != nil {
		q.runVer.Get()
	}
}

func (q *Tab) trackResults() {
	if q.resultsVer != nil {
		q.resultsVer.Get()
	}
}

func (q *Tab) trackFile() {
	if q.fileVer != nil {
		q.fileVer.Get()
	}
}

func (q *Tab) trackEnv() {
	if q.envVer != nil {
		q.envVer.Get()
	}
}

func (q *Tab) trackNB() {
	if q.nbVer != nil {
		q.nbVer.Get()
	}
}

// fileFields are the tab's file: where it is, its text as read and as
// typed, and the connection its header names.
type fileFields struct {
	Path  string // the file the SQL was opened from or saved to
	Saved string // the text as last read from or written to path
	// Created is what the app first wrote in a new query file: closed
	// with only that, the file goes, as a look that kept nothing. For an
	// editor of no file, it is the text it opened with: closing it with
	// other text asks first (Mark).
	Created string
	// NoFileWhy says why an editor keeps no file; its tab shows it
	// (TabNote).
	NoFileWhy string
	// Typed and typedAt are the text as last seen changing, and when:
	// the file is saved once typing stops.
	Typed   string
	typedAt time.Time
	// DiskConflict says why the file is not saved as typed: it changed or
	// went on disk since the editor read it, as by a git pull.
	DiskConflict string
	// diskReadable caches whether Path can be read for conflictBar's Reload
	// button, refreshed off the main thread so drawing never hits the disk.
	diskReadable      bool
	diskCheckPath     string
	diskCheckConflict string
	diskCheckAt       time.Time
	diskChecking      bool
	diskCheckGen      int
	watch             FileWatch
	watchedPath       string
	// named is the connection the file's header names, as namedConnection last
	// read it from namedText.
	named, namedText string
}

// statementFields are the editor's statements and parameters, as last
// read from its text.
type statementFields struct {
	// The statements' starts, their first lines and their texts, in
	// linesText.
	linesText  string
	stmtStarts []int
	stmtLines  []int
	stmtTexts  []string
	// The statement under the caret, as currentStatement last found it.
	stmtText  string
	stmtKey   [2]int
	stmtRange [2]int
	stmtOK    bool
	// paramKeys are the parameters of paramKeysText, the text as last
	// read for them.
	paramKeysText string
	paramKeys     []string
}

// runFields are the tab's run: the one going on, and what the next asks
// or keeps.
type runFields struct {
	Running      bool
	cancel       context.CancelFunc
	StartedAt    time.Time
	runWallStart time.Time
	// ongoing is the statements' run going on, nil for none; stopping is
	// set once Stop or Cancel Query asked it to end.
	ongoing  *runState
	stopping bool
	// lastRunFailed is whether the run that ended last had an error of its
	// own, which stops Run All.
	lastRunFailed bool
	// runReads is whether the run reads rows, which a skeleton stands for
	// while it lasts.
	runReads bool
	// readingPlan is set while a run reads a statement's plan before it
	// runs, which Stop's tooltip says.
	readingPlan bool
	// newTab keeps the results of earlier runs for the next one.
	newTab bool
	// previousPlan is the plan of the explain a run last replaced, to
	// compare the next with; nil before one.
	previousPlan *planSide
	// askInRun makes the next run ask inside itself, before each
	// statement that needs it (askStep); nil for a run that asked before
	// it, or asks nothing.
	askInRun *inRunAsk
	// extensionsAsked makes the next run one that runs again after a
	// download of DuckDB extensions, which asks for none (extensionRerun).
	// A run the user starts clears it.
	extensionsAsked bool
	// toRun is the statement a preview's Run runs next (runPreviewed).
	toRun *writePreview
}

// sessionFields is what was last read of the tab's database session
// (the session itself lives on embedded host.SessionTxState).
type sessionFields struct {
	// schema is the schema the session finds names in, as last read,
	// "" before it is.
	schema string
	// movedTo is the database a USE moved the session to, away from the
	// editor's, as last read (db.Session.SessionDatabase); "" for none.
	movedTo string
	// uncommitted counts the rows a change made that wait for the user to
	// say whether they commit, 0 for none.
	uncommitted int64
	// exports counts the exports reading on the session.
	exports int
	// sessionLost is set when the session closed with its connection, left
	// unused (ConnectionClosed): the next run is refused once.
	sessionLost bool
}

// dockFields are how the results dock showed.
type dockFields struct {
	// stale are the results a run replaced, shown dimmed and inert, at
	// staleIdx, until one of its own comes (past staleFrom) or it ends.
	stale     []*result
	staleIdx  int
	staleFrom int
	// dockW is how wide the results showed in the last frame, 0 before
	// the first.
	dockW float32
	// runsShown counts the runs whose results showed, which bring them up;
	// runsFaded, those brought up so far.
	runsShown, runsFaded uint64
}

// chatFields are the editor's AI chat and what it left in the editor.
type chatFields struct {
	// chat is the editor's AI chat; chartAsk the chart it asked for on
	// the next run's rows.
	chat     editorChat
	chartAsk *chartAsk
	// flash tints a moment the lines where the chat's SQL landed: lines
	// landedLines of the editor landedIn, the script's or a cell's.
	flash       widgets.Flash
	landedIn    *editor.Editor
	landedLines [2]int
	// chartRun is set while ChartSQL starts the chart's run.
	chartRun bool
}

// analysisFields are what the editor's text was last checked or lexed for:
// problems, hovers and links.
type analysisFields struct {
	// checkedText and checkedCatalog are what the editor's problems were
	// found for: its text, and how much of the catalog was read.
	checkedText, checkedCatalog string
	// lexedText is the editor's text read for hovers and links.
	lexedText lexedText
	lastLink  linkAsked
}

// canTakeKeys reports whether a shortcut for id should act on this tab.
func (q *Tab) canTakeKeys(id string) bool {
	return !q.closed && q.a.KeysTo(q) && (!q.chatHasFocus() || id == keymap.Save)
}

func New(a Host, cn *connection.Conn, database, name, text string) *Tab {
	q := &Tab{
		a:              a,
		Conn:           cn,
		Database:       database,
		Name:           name,
		editorPercent:  ui.NewSignal(a.Layout().EditorPercent.Peek()),
		runVer:         ui.NewSignal[uint64](0),
		resultsVer:     ui.NewSignal[uint64](0),
		fileVer:        ui.NewSignal[uint64](0),
		envVer:         ui.NewSignal[uint64](0),
		nbVer:          ui.NewSignal[uint64](0),
		dockNarrow:     ui.NewSignal(false),
		flashVer:       ui.NewSignal[uint64](0),
		problemSig:     ui.NewSignal(problemState{}),
		vimStatus:      ui.NewSignal(""),
		resultSet:      &resultSet{},
		syncedSettings: host.SettingsVersion(a),
	}
	q.chat.open = ui.NewSignal(false)
	q.chat.inst = ui.NewSignal[*chat.Chat](nil)
	q.ac.q, q.scan.q = q, q
	q.script = q.newEditor(text)
	q.Editor = q.script
	q.Editor.WantFocus = true
	if text != "" {
		n := len(q.Editor.Text())
		q.Editor.Select(n, n)
	}
	if project.HeaderView(text) == project.NotebookView {
		q.ToggleNotebook() // as the file's header asks
	}
	return q
}

// newEditor is an editor of text with the tab's completion, cards, links
// and menu, which act on the editor the keys go to: the script's, or a
// notebook's focused cell's.
func (q *Tab) newEditor(text string) *editor.Editor {
	e := editor.New(text, db.LexDialect(q.Conn.Config.Engine))
	e.SplitOptions = SplitOptions(q.a.Settings())
	e.KeyHook = q.editorInput
	e.State.OnCompletion = func(r code.CompletionRequest) { q.ac.suggest(r.Offset, r.Explicit) }
	e.State.OnAcceptCompletion = q.ac.accept
	e.State.RenderCompletions = q.ac.render
	e.State.ContextMenu = q.editorMenu
	e.State.OnHover = q.hover
	e.State.LinkAt = q.linkAt
	e.State.OnLink = q.openLink
	return e
}

// editorInput takes an editor's input before it so an active snippet
// handles its keys first.
func (q *Tab) editorInput(ev code.InputEvent) bool {
	if q.snippet == nil {
		return false
	}
	handled, keep := q.snippet.key(q.Editor, ev)
	if !keep {
		q.snippet = nil
	}
	return handled
}

// Text is the editor's text, its lines ending in \n: the script's, which
// in the notebook view the cells are joined into.
func (q *Tab) Text() string { return q.script.Text() }

// FileText is the text of the editor's file, with its line endings: the
// script's, which in the notebook view the cells are joined into.
func (q *Tab) FileText() string { return q.script.FileText() }

// setFileText puts the text of the file, as read, in place of the
// editor's: in the notebook view, its cells are read from it again.
func (q *Tab) setFileText(text string) {
	q.script.SetFileText(text)
	if q.nb != nil {
		q.nb.readAgain()
	}
}

// SetText puts text in place of the editor's, as a change the user can
// undo: in the notebook view, its cells are read from it again.
func (q *Tab) SetText(text string) {
	q.script.ChangeTo(text)
	if q.nb != nil {
		q.nb.readAgain()
	}
}

func (q *Tab) Title() string {
	q.trackFile()
	return q.Name
}

func (q *Tab) Connection() *connection.Conn { return q.Conn }

// RowsHeld is the rows of the editor's results, and in a notebook of
// every cell's: each result once, the bound cell's being the tab's own.
func (q *Tab) RowsHeld() int {
	seen := map[*result]bool{}
	rows := 0
	count := func(results []*result) {
		for _, r := range results {
			if !seen[r] {
				seen[r] = true
				rows += r.view.RowsHeld()
			}
		}
	}
	count(q.results)
	if q.nb != nil {
		for _, cl := range q.nb.cells {
			count(cl.set.results)
		}
	}
	return rows
}

func (q *Tab) Places() []connection.Place {
	q.trackEnv()
	return []connection.Place{q.Conn.PlaceOf(q.Database)}
}

// Shown connects the editor's connection as the editor comes into view,
// when it is set to auto-connect; the others wait for Connect or a run.
func (q *Tab) Shown() {
	if q.Conn.Status == connection.StatusIdle && q.Conn.Config.AutoConnect {
		q.a.Connect(q.Conn, nil)
	}
}

// SyncSettings applies updated user settings (editor font size/family, Vim
// mode, statement split rules, grid font/masking) to the tab, its editors,
// and its result grids.
func (q *Tab) SyncSettings() {
	set := q.a.Settings()
	size := set.EditorFont
	split := SplitOptions(set)
	q.script.SetFontSize(size)
	if q.script.SplitOptions != split {
		q.script.SplitOptions = split
		q.script.Refresh()
	}
	syncResults := func(rs []*result) {
		for _, r := range rs {
			if r.view != nil {
				r.view.SyncSettings()
			}
		}
	}
	syncResults(q.results)
	if q.nb != nil {
		for _, cl := range q.nb.cells {
			if cl.ed != nil {
				cl.ed.SetFontSize(size)
				if cl.ed.SplitOptions != split {
					cl.ed.SplitOptions = split
					cl.ed.Refresh()
				}
			}
			if cl.set != nil {
				syncResults(cl.set.results)
			}
		}
	}
	q.bumpEnv()
}

// connID is the editor's connection's ID in its project's file.
func (q *Tab) connID() string { return strings.TrimPrefix(q.Conn.Config.ID, q.Conn.Project.Prefix) }
