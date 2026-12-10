// Package query is the query tab: the SQL editor of a file, the statements
// it runs, their results, and its parameters, completion and find.
package query

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/lists"
	"dgopher/internal/params"
	"dgopher/internal/project"
	"dgopher/internal/safety"
	"dgopher/internal/settings"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/editor"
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
	planMode int
	planSel  *db.PlanNode
	// compareWith is the plan it is compared with (compareOptions), and
	// compareSel the step chosen of that plan.
	compareWith *db.Plan
	compareSel  *db.PlanNode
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
	a        Host
	Conn     *connection.Conn
	Database string
	Name     string
	closed   bool
	Path     string // the file the SQL was opened from or saved to
	Saved    string // the text as last read from or written to path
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
	watch        FileWatch
	watchedPath  string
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
	// scan is what the tab knows of its statements' cloud files
	// (checkScanSize).
	scan scanCheck
	// toRun is the statement a preview's Run runs next (runPreviewed).
	toRun *writePreview
	// readingPlan is set while a run reads a statement's plan before it
	// runs, which Stop's tooltip says.
	readingPlan bool
	// paramKeys are the parameters of paramKeysText, the text as last
	// read for them.
	paramKeysText  string
	paramKeys      []string
	paramsBarState paramsBarState

	// Editor is the editor the keys go to: the script's, or in the
	// notebook view the focused cell's. script holds the file's text, in
	// either view (FileText).
	Editor        *editor.Editor
	script        *editor.Editor
	editorPercent float32
	// nb is the notebook view, nil for the script.
	nb *notebook
	ac completion
	// snippet is the fields of a snippet being filled in, nil for none.
	snippet *snippetSession
	// schema is the schema the session finds names in, as last read,
	// "" before it is.
	schema string
	// movedTo is the database a USE moved the session to, away from the
	// editor's, as last read (db.Session.SessionDatabase); "" for none.
	movedTo string
	// checkedText and checkedCatalog are what the editor's problems were
	// found for: its text, and how much of the catalog was read.
	checkedText, checkedCatalog string

	sess    *db.Session
	sessErr string
	Running bool
	// stale are the results a run replaced, shown dimmed and inert, at
	// staleIdx, until one of its own comes (past staleFrom) or it ends.
	stale     []*result
	staleIdx  int
	staleFrom int
	// dockW is how wide the results showed in the last frame, 0 before
	// the first.
	dockW     float32
	cancel    context.CancelFunc
	StartedAt time.Time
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
	dataview.SessionTxState
	// autocommitOff is MySQL's autocommit off on the session as its last
	// run left it (db.Session.AutocommitOff): with no transaction open,
	// the bar says so, and nothing asks before closing.
	autocommitOff bool

	results   []*result
	resultIdx int // len(results) for the messages
	// runsShown counts the runs whose results showed, which bring them up;
	// runsFaded, those brought up so far.
	runsShown, runsFaded uint64
	messages             []message
	// wasRunning is whether a run went on in the last frame, by which its
	// end is announced.
	wasRunning bool
	// uncommitted counts the rows a change made that wait for the user to
	// say whether they commit, 0 for none.
	uncommitted int64

	// named is the connection the file's header names, as namedConnection last
	// read it from namedText.
	named, namedText string
	// exports counts the exports reading on the session.
	exports int
	// sessionLost is set when the session closed with its connection, left
	// unused (ConnectionClosed): the next run is refused once.
	sessionLost bool
	// lexedText is the editor's text read for hovers and links;
	// hoverAsked is set while the card key asks for one.
	lexedText lexedText
	lastLink  linkAsked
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

// key reports whether mods+key was pressed for this editor: while its
// tab takes the shortcuts.
func (q *Tab) key(c *ui.Context, mods ui.Modifiers, key ui.Key) bool {
	return q.a.KeysTo(q) && !q.chat.focused && c.Shortcut(mods, key)
}

// pressed reports whether a key of a command was pressed, the keys going
// to the tab.
func (q *Tab) pressed(c *ui.Context, id string) bool {
	return q.a.KeysTo(q) && (!q.chat.focused || id == keymap.Save) && keymap.Pressed(c, id)
}

func New(a Host, cn *connection.Conn, database, name, text string) *Tab {
	q := &Tab{a: a, Conn: cn, Database: database, Name: name, editorPercent: a.Layout().EditorPercent}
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
	e := editor.New(text, safety.Dialect(q.Conn.Config.Engine))
	e.SplitOptions = SplitOptions(q.a.Settings())
	e.KeyHook = q.editorInput
	e.State.OnCompletion = q.complete
	e.State.OnAcceptCompletion = q.acceptCompletion
	e.State.RenderCompletions = q.renderCompletions
	e.State.ContextMenu = q.editorMenu
	e.State.OnHover = q.hover
	e.State.LinkAt = q.linkAt
	e.State.OnLink = q.openLink
	return e
}

// editorInput takes an editor's input before it: a pinch or the wheel
// with ⌘ held zooms the window, and a snippet takes its keys.
func (q *Tab) editorInput(ev ui.InputEvent) bool {
	return q.a.ZoomInput(ev) || q.snippetKey(ev)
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
		q.nb.readAgain(q)
	}
}

// SetText puts text in place of the editor's, as a change the user can
// undo: in the notebook view, its cells are read from it again.
func (q *Tab) SetText(text string) {
	q.script.ChangeTo(text)
	if q.nb != nil {
		q.nb.readAgain(q)
	}
}

func (q *Tab) Title() string { return q.Name }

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
			count(cl.results)
		}
	}
	return rows
}

func (q *Tab) Places() []connection.Place { return []connection.Place{q.Conn.PlaceOf(q.Database)} }

// Shown connects the editor's connection as the editor comes into view,
// when it is set to auto-connect; the others wait for Connect or a run.
func (q *Tab) Shown() {
	if q.Conn.Status == connection.StatusIdle && q.Conn.Config.AutoConnect {
		q.a.Connect(q.Conn, nil)
	}
}

// Unsaved reports text of the editor its file does not hold yet: typed
// in the last second, or not written for a conflict.
func (q *Tab) Unsaved() bool { return q.Path != "" && q.FileText() != q.Saved }

func (q *Tab) CloseReason() string {
	switch {
	case q.Mark() != "":
		return q.Mark()
	case q.Running:
		return "A statement is still running. Closing the editor cancels it."
	case q.exports > 0:
		return "An export is reading on this editor's session. Closing the editor stops it."
	case q.chat.Chat != nil:
		return q.chat.CloseReason()
	}
	return ""
}

// TabNote is why the editor keeps no file, "" once it has one.
func (q *Tab) TabNote() string {
	if q.Path != "" {
		return ""
	}
	return q.NoFileWhy
}

// Mark is what closing the editor loses that stays: its text, changes, a
// transaction.
func (q *Tab) Mark() string {
	switch {
	case q.Path != "" && q.DiskConflict != "" && q.FileText() != q.Saved:
		return q.Name + " " + q.DiskConflict + ". Closing the editor leaves the file as it is on disk, losing the editor's text."
	case q.Path == "" && q.Created != "" && q.FileText() != q.Created:
		return q.Name + "'s text is in no file. Closing the editor loses it: save it first to keep it."
	case q.pendingCount() > 0:
		return fmt.Sprintf("%s to %s in the results not applied. Closing discards them.", widgets.Count(q.pendingCount(), "change"), q.pendingTable())
	case q.Tx != db.TxNone:
		return "A transaction is open on this editor's session. Closing the editor rolls it back, losing its changes."
	case q.uncommitted > 0:
		return fmt.Sprintf("%d changed rows wait to be committed. Closing the editor rolls them back.", q.uncommitted)
	}
	return ""
}

// Close ends the tab's work: its fields are read here, on the main
// thread, and what may block runs on another goroutine.
func (q *Tab) Close() {
	q.closed = true
	q.stopPathListing()
	if q.chat.Chat != nil {
		q.chat.Close()
	}
	q.stopWatch()
	q.Flush(false)
	q.keepParamEdits()
	if q.Created != "" && q.DiskConflict == "" && q.Saved == q.Created && q.FileText() == q.Created {
		// Only what the app wrote goes: someone may have written there since.
		if disk, err := os.ReadFile(q.Path); err == nil && string(disk) == q.Created && os.Remove(q.Path) == nil {
			q.a.ScanQueries(q.Conn.Project, true)
		}
	}
	if q.Tx != db.TxNone {
		q.a.Record(&q.Conn.Config, audit.Event{Kind: audit.KindStatement, Database: q.Database, Statement: "ROLLBACK", Detail: "the tab closed with its transaction open"})
	}
	closers := releaseResults(q.allResults())
	cancel, sess, name := q.cancel, q.sess, q.Name
	go func() {
		defer dataview.RecoverBackground(q.a.Post, q.a.ShowReport, nil)
		for _, close := range closers {
			close()
		}
		connection.CloseThenCancel(nil, cancel)
		if sess != nil {
			dataview.CloseSession(q.a, name, sess)
		}
	}()
}

// pendingCount counts the changes of the results not applied yet.
func (q *Tab) pendingCount() int {
	n := 0
	for _, r := range q.allResults() {
		if r.view != nil {
			n += r.view.PendingCount()
		}
	}
	return n
}

// pendingTable names the table of the first result with changes pending.
func (q *Tab) pendingTable() string {
	all := q.allResults()
	if i := slices.IndexFunc(all, hasPending); i >= 0 {
		return all[i].view.TableName()
	}
	return ""
}

// hasPending says a result has changes not applied yet.
func hasPending(r *result) bool { return r.view != nil && r.view.PendingCount() > 0 }

// settlePending asks, result by result, what becomes of the changes
// pending in results, then runs then: after they are applied or
// discarded, never when the user cancels.
func (q *Tab) settlePending(results []*result, then func()) {
	if i := slices.IndexFunc(results, hasPending); i >= 0 {
		rest := results[i+1:]
		results[i].view.CheckPending(func() { q.settlePending(rest, then) }, nil)
		return
	}
	then()
}

// replaced lists the results a run replaces: all but those pinned, none
// for a run into a new tab.
func (q *Tab) replaced(mode RunMode) []*result {
	var out []*result
	// Only the bound cell's: a run replaces the results of its own cell.
	for _, r := range q.results {
		if mode != RunNewTab && !r.pinned {
			out = append(out, r)
		}
	}
	return out
}

// sessionBusy says why the session cannot take a statement of a result
// now: the editor runs one, or another result reads or applies.
func (q *Tab) sessionBusy(self *result) string {
	switch {
	case q.Running:
		return "A statement is running in the editor."
	case q.exports > 0:
		return "An export is reading on the editor's session."
	}
	for _, r := range q.allResults() {
		if r != self && r.view != nil && r.view.Busy() {
			return "Another result is being read, or its changes applied."
		}
	}
	return ""
}

// cursorOpen says which result still reads its rows, which a statement on
// the session would end; "" when none does.
func (q *Tab) cursorOpen() string {
	for i, r := range q.allResults() {
		if r.view != nil && r.view.HoldsCursor() {
			return fmt.Sprintf("result %d is still reading its rows: Fetch All first, or run the next statement.", i+1)
		}
	}
	return ""
}

// resultsBusy reports a result reading or applying on the session.
func (q *Tab) resultsBusy() bool {
	for _, r := range q.allResults() {
		if r.view != nil && r.view.Busy() {
			return true
		}
	}
	return false
}

// save applies the changes pending in results, reviewed one result after
// the other, then saves the file, as DBeaver's ⌘S does in an editor.
func (q *Tab) save() {
	all := q.allResults()
	if i := slices.IndexFunc(all, hasPending); i >= 0 {
		all[i].view.Review(q.save)
		return
	}
	q.a.SaveSQLFile(q, false)
}

// adoptSession keeps a session a goroutine started for the tab, on the
// main thread; a tab closed meanwhile closes it instead.
func (q *Tab) adoptSession(s *db.Session) {
	q.a.Post(func() {
		if q.closed || q.sess != nil {
			if q.sess != s {
				go s.Close()
			}
			return
		}
		q.sess, q.autocommitOff = s, false
	})
}

// RunMode is what a run takes from the editor.
type RunMode int

const (
	RunStatement      RunMode = iota // the selection, or the statement at the caret
	RunScript                        // every statement
	RunExplain                       // the plan of the statement at the caret
	RunNewTab                        // as RunStatement, keeping the results shown
	RunExplainAnalyze                // the plan of the statement at the caret, as it runs
	RunPreview                       // the rows the UPDATE or DELETE at the caret would change
)

// purposeManualCommit is why a manual-commit editor begins a transaction.
const purposeManualCommit = "for manual commit: a transaction begins before the editor's first change"

// purposeExplain is why Explain sends a statement of its own around the
// one explained.
const purposeExplain = "for Explain: a step that gets the statement's plan on the editor's session"

// statements returns what a run sends, and where each starts in the
// editor. Explaining, the statement is the selection, or the one at the
// caret, behind EXPLAIN, or as it is between the steps of the engine's
// ExplainRun, as SQL Server's SET SHOWPLAN_XML.
func (q *Tab) statements(mode RunMode) ([]string, []int) {
	d := q.Editor.Dialect
	text, base := q.Editor.Text(), 0
	selected := q.Editor.SelectedText() != ""
	if selected {
		text = q.Editor.SelectedText()
		base, _ = q.Editor.Selection()
	}
	var out []string
	var starts []int
	switch {
	case explaining(mode) && selected:
		stmts := sqltext.SplitWith(text, d, SplitOptions(q.a.Settings()))
		if len(stmts) != 1 {
			return nil, nil
		}
		out, starts = []string{stmts[0].Text}, []int{base + stmts[0].Start}
	case mode == RunScript || selected:
		for _, s := range sqltext.SplitWith(text, d, SplitOptions(q.a.Settings())) {
			out, starts = append(out, s.Text), append(starts, base+s.Start)
		}
		return out, starts
	default:
		if st, ok := sqltext.StatementAtWith(text, q.Editor.Caret(), d, SplitOptions(q.a.Settings())); ok {
			out, starts = append(out, st.Text), append(starts, st.Start)
		}
	}
	if explaining(mode) && len(out) == 1 {
		run, _ := db.Explain(q.Conn.Config.Engine, out[0], mode == RunExplainAnalyze)
		out[0] = run.Statement
	}
	return out, starts
}

func explaining(mode RunMode) bool { return mode == RunExplain || mode == RunExplainAnalyze }

// StatementToRun is the statement a run would send: the one selected, or
// the one at the caret; an error when that is not one statement.
func (q *Tab) StatementToRun() (string, error) {
	stmts, _ := q.statements(RunStatement)
	if len(stmts) != 1 {
		return "", fmt.Errorf("choose one statement, by the caret or a selection: %d are", len(stmts))
	}
	return stmts[0], nil
}

// explainRefusal says why a run of mode cannot explain the statement, ""
// when it can, or does not explain: the plan cannot be measured
// (analyzeRefusal).
func (q *Tab) explainRefusal(mode RunMode) string {
	if mode == RunExplainAnalyze {
		return q.analyzeRefusal()
	}
	return ""
}

// analyzeRefusal says why a statement's plan cannot be measured by
// running it, "" when it can: the engine explains without running, or
// the statement changes the database.
func (q *Tab) analyzeRefusal() string {
	e := q.Conn.Config.Engine
	if _, ok := db.Explain(e, "", true); !ok {
		return e.Label() + " explains a statement without running it: Explain shows its plan."
	}
	stmts, _ := q.statements(RunStatement)
	if len(stmts) != 1 {
		return "Put the caret in one statement, or select it, to explain it."
	}
	if sqltext.Classify(stmts[0], q.Editor.Dialect).Class != sqltext.Read {
		return "Explain Analyze runs the statement: only one that reads is explained so."
	}
	return ""
}

// namedConnection is the connection the file's header names, "" for
// none.
func (q *Tab) namedConnection() string {
	if text := q.script.Text(); text != q.namedText {
		q.named, q.namedText = project.HeaderConnection(text), text
	}
	return q.named
}

// namesAnother returns the connection the file's header names when it
// is not the editor's, "" when it is or it names none, and whether the
// project has that connection.
func (q *Tab) namesAnother() (id string, exists bool) {
	id = q.namedConnection()
	p := q.Conn.Project
	if id == "" || p.Prefix+id == q.Conn.Config.ID {
		return "", false
	}
	exists = slices.ContainsFunc(q.a.ProjectConfigs(p), func(cfg db.Config) bool {
		return cfg.ID == p.Prefix+id && cfg.Engine.IsSQL()
	})
	return id, exists
}

// refuseAnotherConnection says so and reports true when the file names
// another connection than the editor's: a file runs only on the one it
// names, as the next person to open it would run it.
func (q *Tab) refuseAnotherConnection() bool {
	why := q.anotherConnection()
	if why != "" {
		q.a.ShowError("Not run", why)
	}
	return why != ""
}

// anotherConnection says why the file runs nothing here: it names
// another connection; "" when it does not.
func (q *Tab) anotherConnection() string {
	id, _ := q.namesAnother()
	if id == "" {
		return ""
	}
	return fmt.Sprintf("%s names the connection %s on its first lines, and this editor is on %s. A file runs only on the connection it names: switch the editor to %s, or change the line.",
		q.Name, id, q.connID(), id)
}

// statementLines are the first lines of the text's statements, which
// have run buttons, found again as the text changes.
func (q *Tab) statementLines() []int {
	text := q.Editor.Text()
	if text == q.linesText && q.stmtStarts != nil {
		return q.stmtLines
	}
	q.linesText, q.stmtStarts, q.stmtLines, q.stmtTexts = text, []int{}, nil, nil
	line, at := 0, 0 // the line of byte at, counted once through the text
	for _, st := range sqltext.SplitWith(text, q.Editor.Dialect, SplitOptions(q.a.Settings())) {
		if to := min(st.Start, len(text)); to > at {
			line += strings.Count(text[at:to], "\n")
			at = to
		}
		q.stmtStarts = append(q.stmtStarts, st.Start)
		q.stmtLines = append(q.stmtLines, line)
		q.stmtTexts = append(q.stmtTexts, strings.TrimSpace(st.Text))
	}
	return q.stmtLines
}

// written is a result's statement as the editor had it: without what the
// app put before it, as EXPLAIN, and before its parameters were bound.
func (r *result) written() string {
	if r.stmt.Typed != "" {
		return strings.TrimSpace(r.stmt.Typed)
	}
	return strings.TrimSpace(r.sql[min(r.skip, len(r.sql)):])
}

// shownLine is the first line of the statement of r in the editor as it
// is now: the one at r's start while its text is the same, else the first
// with that text; none once it was edited.
func (q *Tab) shownLine(r *result) (int, bool) {
	q.statementLines()
	text := r.written()
	at := -1
	for i, t := range q.stmtTexts {
		if t != text {
			continue
		}
		if q.stmtStarts[i] == r.start {
			return q.stmtLines[i], true
		}
		if at < 0 {
			at = i
		}
	}
	if at < 0 {
		return 0, false
	}
	return q.stmtLines[at], true
}

// resultTip is the statement of a result's tab, on one line.
func resultTip(r *result) string {
	if r.tip == "" {
		r.tip = widgets.OneLine(r.written(), 300)
	}
	return r.tip
}

// resultNames are the names of the results' tabs: the one table a result
// reads, else its statement's first words; a name repeated is numbered
// from its second time.
func resultNames(results []*result) []string {
	names := make([]string, len(results))
	seen := map[string]int{}
	for i, r := range results {
		if r.name == "" {
			r.name = cmp.Or(r.table.Name, widgets.OneLine(r.written(), 24))
		}
		name := r.name
		if seen[name]++; seen[name] > 1 {
			name = fmt.Sprintf("%s %d", name, seen[name])
		}
		names[i] = name
	}
	return names
}

// runLine runs the statement starting on a line, as its run button does,
// with the caret put in it: the result is the one of the statement at
// the caret.
func (q *Tab) runLine(line int) {
	i := slices.Index(q.stmtLines, line)
	if i < 0 {
		return
	}
	at := q.stmtStarts[i]
	q.Editor.Select(at, at)
	q.Run(RunStatement)
}

// Run runs statements of the editor, through the safety policy, once
// the results it replaces have no changes pending.
func (q *Tab) Run(mode RunMode) {
	if q.nb != nil {
		q.nb.fromRunAll = q.nb.fromQueue
	}
	if q.Running || q.refuseWhileSizing() || q.refuseWhileResultsWork() || q.refuseAnotherConnection() {
		return // a chart's run going on stays the chart's
	}
	q.extensionsAsked = false
	if !q.chartRun {
		// A run of the user's own: a chart the chat asked for whose run
		// never started (a form cancelled, a run refused) goes, lest this
		// one be taken for it, audited as the app's and its rows sent.
		q.chartSkipped()
	}
	var cl *cell
	if nb := q.nb; nb != nil {
		// A notebook runs the focused cell's SQL, into its results; a run
		// the user starts ends what Run All had left.
		cl = nb.focused
		if cl == nil || cl.markdown {
			return
		}
		if !nb.fromQueue {
			nb.queue, nb.allStartedAt = nil, time.Time{}
		}
		nb.fromQueue = false
	}
	if q.Conn.Status != connection.StatusConnected {
		// A connection without auto-connect opens here; the run resumes
		// once it is open, in the cell it was asked in.
		chart := q.chartRun // the chart's run, once connected, is still its
		q.a.Connect(q.Conn, func() {
			if cl != nil {
				if q.nb == nil || q.nb.index(cl) < 0 {
					return // the cell, or the notebook view, went meanwhile
				}
				q.focusCell(cl)
			}
			q.chartRun = chart
			q.Run(mode)
			q.chartRun = false
		})
		return
	}
	if nb := q.nb; nb != nil {
		q.focusCell(cl)
		q.bindCell(cl)
		nb.running, nb.startedAt = cl, time.Now()
	}
	q.settlePending(q.replaced(mode), func() { q.run(mode) })
}

// refuseWhileResultsWork says so and reports true while a result writes
// its changes, whose transaction a statement would land in, or reads on
// the session, as a count or an export, which cancelled would abort the
// editor's transaction.
func (q *Tab) refuseWhileResultsWork() bool {
	why := q.resultsWork()
	if why != "" {
		q.refuse("Not run: " + why)
	}
	return why != ""
}

// resultsWork says what works on the editor's session that a run would
// disturb, "" for nothing.
func (q *Tab) resultsWork() string {
	if q.exports > 0 {
		return "An export is reading on the editor's session: run once it ends."
	}
	for _, r := range q.allResults() {
		switch {
		case r.view == nil:
		case r.view.Applying():
			return "The changes of a result are being applied: run once they are."
		case r.view.Counting():
			return "A result's values or an export are being read on the editor's session: run once that ends."
		}
	}
	return ""
}

func (q *Tab) run(mode RunMode) {
	if q.Running {
		return
	}
	if mode == RunPreview || mode == runPreviewed {
		q.runPreview(mode)
		return
	}
	if why := q.explainRefusal(mode); why != "" {
		q.note(why, "", true)
		q.cellSkipped()
		return
	}
	q.newTab = mode == RunNewTab
	stmts, starts := q.statements(mode)
	if len(stmts) == 0 {
		msg := "Nothing to run: the caret is not in a statement."
		if explaining(mode) && q.Editor.SelectedText() != "" {
			msg = "Select one statement to explain."
		}
		q.refuse(msg)
		q.cellSkipped()
		return
	}
	skip := 0
	var explain *db.ExplainRun
	if explaining(mode) {
		// Its steps; the statement is the one statements gave.
		run, _ := db.Explain(q.Conn.Config.Engine, "", mode == RunExplainAnalyze)
		skip, explain = run.Offset, &run
	}
	newTab := q.newTab
	q.withParams(stmts, func(values map[string]params.Input) {
		q.newTab = newTab
		q.runBound(stmts, starts, values, skip, explain)
	})
}

// withParams runs then with the values of the statements' parameters:
// those kept for the connection, and the others asked in the parameter
// form, then kept for the next run; with none, it runs then(nil) at once.
func (q *Tab) withParams(stmts []string, then func(map[string]params.Input)) {
	keys := params.Keys(stmts, q.Editor.Dialect)
	if len(keys) == 0 {
		then(nil)
		return
	}
	q.keepParamEdits()
	id := q.connID()
	kept := dataview.ParamValues(q.Conn.Project, id)
	values := map[string]params.Input{}
	f := &paramForm{open: true}
	for _, k := range keys {
		if kept[k].IsSet() {
			values[k] = kept[k]
		} else {
			f.fields = append(f.fields, paramField{key: k, kind: max(slices.Index(params.Kinds, kept[k].Kind), 0)})
		}
	}
	if len(f.fields) == 0 {
		then(values)
		return
	}
	f.run = func(given map[string]params.Input) {
		for k, in := range given {
			q.keepParam(id, k, in)
			values[k] = in
		}
		then(values)
	}
	q.a.QueryDialogs().params = f
}

// connID is the editor's connection's ID in its project's file.
func (q *Tab) connID() string { return strings.TrimPrefix(q.Conn.Config.ID, q.Conn.Project.Prefix) }

// keepParam keeps a parameter's value for a connection's editors.
func (q *Tab) keepParam(connID, key string, in params.Input) {
	if err := dataview.SaveParamValue(q.Conn.Project, connID, key, in); err != nil {
		q.a.ShowReport(widgets.ErrorReportOf("Could not keep the parameter's value", err))
	}
}

// runBound reviews statements whose parameters have their values, then
// runs them. The policy reads them as they will run: a ${var} that holds
// a DELETE is a DELETE. explain is Explain's run, whose rows are a plan,
// nil for another run.
func (q *Tab) runBound(stmts []string, starts []int, values map[string]params.Input, skip int, explain *db.ExplainRun) {
	cfg := &q.Conn.Config
	sqls := make([]string, len(stmts))
	args := make([][]any, len(stmts))
	shown := make([]string, len(stmts))
	for i, s := range stmts {
		sqls[i] = s
		if values != nil {
			var err error
			if sqls[i], args[i], shown[i], err = params.Bind(s, cfg.Engine, q.Editor.Dialect, values); err != nil {
				q.note(err.Error(), s, true)
				q.a.ShowReport(widgets.ErrorReportOf("Could not bind the parameters", err))
				return
			}
		}
	}
	// A value written into the SQL may hold more: what runs is reviewed,
	// and it must still be the one statement the editor showed.
	for i, s := range sqls {
		if s != stmts[i] && len(sqltext.SplitWith(s, q.Editor.Dialect, sqltext.SplitOptions{Mode: sqltext.SemicolonOnly})) != 1 {
			msg := "A ${…} value adds a statement to " + widgets.OneLine(stmts[i], 60) + ": it is not run."
			q.note(msg, s, true)
			q.a.RecordBlocked(q.Conn, msg, s)
			q.a.ShowError("Not allowed", msg)
			return
		}
	}
	an := safety.Analyze(cfg, sqls)
	for i := range an {
		if explain != nil && explain.ReviewsTyped && skip <= len(sqls[i]) {
			// The explain's own text around it writes nothing that lasts.
			an[i].Analysis = safety.Analyze(cfg, []string{sqls[i][skip:]})[0].Analysis
		}
		an[i].Start, an[i].Args, an[i].Shown = starts[i], args[i], shown[i]
		if sqls[i] != stmts[i] {
			an[i].Typed = stmts[i]
		}
		if sqls[i] != stmts[i] {
			an[i].Start = -1 // the text moved: an error's position no longer maps
		}
		an[i].Skip = skip
	}
	v, ok := q.review(an)
	if !ok {
		return
	}
	q.runReviewed(v, an, an, starts, explain, nil)
}

// review is the policy's verdict on statements about to run; false, said
// and audited, when they are not allowed.
func (q *Tab) review(an []safety.Statement) (safety.Verdict, bool) {
	cfg := &q.Conn.Config
	if q.refuseEndingOthersTx(an) {
		return safety.Verdict{}, false
	}
	v := reviewSQL(cfg, an, q.a.StorageSigner(q.Conn))
	q.warnImplicitCommits(&v, an)
	q.warnUncounted(&v, an)
	if v.Blocked != "" {
		sqls := make([]string, len(an))
		for i, s := range an {
			sqls[i] = s.SQL
		}
		q.a.RecordBlocked(q.Conn, v.Blocked, strings.Join(sqls, ";\n"))
		q.note(v.Blocked, "", true)
		q.a.ShowError("Not allowed", v.Blocked)
		return safety.Verdict{}, false
	}
	return v, true
}

// runReviewed runs statements as their verdict has it: asking first, or
// on production inside the run. reviewed are the statements the verdict
// is on, which the question shows; run are those it runs: the same, or
// a preview's rows without its count.
func (q *Tab) runReviewed(v safety.Verdict, reviewed, run []safety.Statement, starts []int, explain *db.ExplainRun, prev *writePreview) {
	if explain == nil && q.checkScanSize(reviewed, func() { q.runReviewed(v, reviewed, run, starts, explain, prev) }) {
		return
	}
	cfg := &q.Conn.Config
	if cfg.Env == db.Production && explain == nil && (v.Confirm || q.a.Settings().ScanLimit > 0) {
		// On production a run asks inside itself, before each statement
		// as it comes, once its plan is read: one question holds the
		// policy's reasons, the plan's large scans and the rows counted.
		q.askInRun = &inRunAsk{verdict: v, starts: starts, signer: q.a.StorageSigner(q.Conn)}
		q.execute(run, v.Writes, explain, prev)
		return
	}
	if v.Confirm {
		title := fmt.Sprintf("Run %d statement%s on %s?", len(reviewed), widgets.Plural(len(reviewed)), cfg.Name)
		q.a.AskConfirm(q.Conn, v, title, "Run", statementsPreview(reviewed), func() { q.execute(run, v.Writes, explain, prev) })
		return
	}
	q.execute(run, v.Writes, explain, prev)
}

// followingResult is a result after the first of one statement, read
// whole, with its first page.
type followingResult struct {
	cursor *db.Cursor
	first  [][]any
	done   bool
	// err is the error reading its first page, which the result shows.
	err    error
	plan   *db.Plan
	advice []db.Advice
}

// batchResultReason is why the rows of a statement returning several
// results are not edited.
const batchResultReason = "The statement returned several results, which its rows are one of: they are not edited."

// wantsRows reports whether a statement, in dialect d, is read with a
// cursor rather than executed for a count of rows.
func wantsRows(s safety.Statement, d sqltext.Dialect) bool {
	if s.Analysis.Class == sqltext.Read {
		return true
	}
	// A T-SQL batch that sets the session up, as USE or SET does, and
	// reads.
	if s.Analysis.Class == sqltext.Session {
		for _, part := range sqltext.BatchStatements(s.SQL, d) {
			if part != s.SQL && sqltext.Classify(part, d).Class == sqltext.Read {
				return true
			}
		}
	}
	switch s.Analysis.Verb {
	case "PRAGMA", "CALL", "EXEC", "EXECUTE", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "WITH",
		"SUMMARIZE", "PIVOT", "UNPIVOT", "FETCH":
		return true
	case "SELECT", "TABLE", "VALUES", "FROM":
		// A query writing INTO a table or file returns no rows.
		for _, t := range sqltext.Tokenize(s.SQL, d) {
			if t.Kind == sqltext.Keyword && strings.EqualFold(t.Text, "INTO") {
				return false
			}
		}
		return true
	}
	return strings.Contains(strings.ToUpper(s.SQL), "RETURNING")
}

// execute runs reviewed statements. explain, for Explain's run of one
// statement, holds the steps run around it, nil for another run; prev,
// for Preview Changes, the count read before its rows, nil for another.
func (q *Tab) execute(stmts []safety.Statement, writes bool, explain *db.ExplainRun, prev *writePreview) {
	if q.Conn.Status != connection.StatusConnected {
		// It closed while a confirmation or the parameters waited. The
		// question in the run goes with it, not to a run after a failed
		// connect.
		ask := q.askInRun
		q.askInRun = nil
		q.a.Connect(q.Conn, func() {
			q.askInRun = ask
			q.execute(stmts, writes, explain, prev)
		})
		return
	}
	again, extensionsAsked := q.extensionRerun(stmts, explain, prev)
	if q.sessionLost {
		q.sessionLost, q.askInRun = false, nil
		q.noteDetail("The connection was closed and opened again: run again to use it.",
			"The new session has none of what the old one had set: USE, search_path, role, variables and temporary tables.", "", true)
		return
	}
	// The context lives as long as the cursors of the results it reads:
	// the next run, or closing the tab, ends it.
	oldCancel, oldStartedAt := q.cancel, q.StartedAt
	ctx, cancel := context.WithCancel(context.Background())
	q.Running, q.cancel, q.StartedAt = true, cancel, time.Now()
	run := &runState{}
	q.ongoing, q.stopping = run, false
	newTab := q.newTab
	q.newTab = false
	ask := q.askInRun
	q.askInRun = nil
	// replaced is whether the run replaced the results: at once, or, for a
	// run that asks inside itself, once its first question is answered,
	// so that Cancel leaves the editor as it was. Until then only the rows
	// still read on the session end, as the plan's read and the count
	// need it.
	replaced := ask == nil
	var closers []func()
	if replaced {
		closers = q.replaceResults(stmts, newTab)
	} else {
		ask.sess, ask.database, ask.schema = q.sess, q.Database, q.schema
		ask.dialect, ask.scanLimit = q.Editor.Dialect, q.a.Settings().ScanLimit
		closers = q.cutHeldCursors()
	}
	timeout := time.Duration(q.Conn.Config.StatementTimeout) * time.Second
	continueOnError := q.a.Settings().ContinueOnError
	changeLimit := q.a.Settings().ChangeLimit
	manual := q.Conn.Config.ManualCommit()
	pageSize := q.a.Settings().PageSize
	cfg := q.Conn.Config
	sess, pool, database := q.sess, q.Conn.DB(), q.Database
	dialect := q.Editor.Dialect
	// A USE may move the session to another database; once moved, every
	// run reads where it is.
	readsDatabase := q.movedTo != "" || mayMoveDatabase(stmts, dialect)
	purpose := ""
	if q.chartAsk != nil {
		purpose = chartPurpose // the chart's run, as Run drops one left over
	}
	go func() {
		defer dataview.RecoverBackground(q.a.Post, q.a.ShowReport, q.runStopped)
		for _, close := range closers {
			close()
		}
		if replaced {
			connection.CloseThenCancel(nil, oldCancel)
		}
		var err error
		if sess == nil {
			if sess, err = connection.OpenSession(ctx, pool, database); err != nil {
				q.a.Post(func() {
					q.Running, q.ongoing, q.lastRunFailed = false, nil, true
					if !replaced {
						cancel()
						q.cancel = oldCancel // the results kept read on
					}
					q.note(err.Error(), "", true)
					q.notifyRunEnd(len(stmts), err.Error(), true)
					q.runEnded()
				})
				return
			}
			q.adoptSession(sess)
		}
		if ask != nil {
			ask.sess = sess
		}
		// afterRun is what an answer asked to do once the run ends.
		var afterRun func()
		// resetSchema is where a connection made again finds names, read
		// as a statement is refused on it (db.ErrSessionReset).
		resetSchema := ""
		// Manual commit runs every write in a transaction: the app's BEGIN
		// opens one before the first statement that runs while a write is
		// still to come, and again after a statement commits it, as MySQL's
		// DDL does without being asked. lastWrite is the last write's
		// index, -1 for none; fresh is whether the open transaction is the
		// app's with nothing written in it yet, which a commit keeps
		// nothing of; reopens, whether the note of an implicit commit said
		// that the next write opens one again.
		lastWrite := -1
		// Explain's statement opens none: it is explained, or, analyzed,
		// a read.
		if manual && writes && explain == nil {
			for i, s := range stmts {
				if safety.WritesInTransaction(cfg.Engine, s) {
					lastWrite = i
				}
			}
		}
		fresh, reopens := false, false
		// transactional keeps, by schema and name, whether a MySQL table
		// keeps transactions (mysqlTransactional), until a statement that
		// is no change of rows could alter its engine or the database.
		transactional := map[[2]string]bool{}
		for i, s := range stmts {
			if ask != nil {
				answer, after := q.askStep(ctx, ask, s, i, len(stmts), sess.Tx() != db.TxNone && !fresh)
				afterRun = after
				if !replaced && answer != "cancel" {
					swapped := make(chan []func(), 1)
					q.a.Post(func() { swapped <- q.replaceResults(stmts, newTab) })
					for _, close := range <-swapped {
						close()
					}
					connection.CloseThenCancel(nil, oldCancel)
					replaced = true
				}
				if answer == "skip" {
					q.a.Post(func() { q.note("Skipped: "+widgets.OneLine(s.SQL, 120), s.SQL, false) })
					continue
				}
				if answer == "cancel" {
					if len(stmts) > 1 {
						q.a.Post(func() { q.note(fmt.Sprintf("Stopped before statement %d of %d.", i+1, len(stmts)), "", true) })
					}
					break
				}
			}
			// Not before a statement that would commit it at once, that
			// cannot run in a transaction, or that takes effect at once,
			// which Roll Back would not undo, but for a T-SQL batch that
			// also writes in it.
			if i <= lastWrite && sess.Tx() == db.TxNone && !safety.CommitsImplicitly(cfg.Engine, s) &&
				!safety.OutsideTransaction(cfg.Engine, s.SQL) &&
				(safety.WritesInTransaction(cfg.Engine, s) || !safety.TakesEffectAtOnce(cfg.Engine, s)) {
				err := sess.Begin(ctx)
				q.a.Record(&cfg, audit.Event{Kind: audit.KindStatement, Database: database, Statement: beginStatement(cfg.Engine),
					Purpose: purposeManualCommit, Rows: -1, Err: err})
				if err != nil {
					if errors.Is(err, db.ErrSessionReset) {
						resetSchema, _ = sess.CurrentSchema(ctx)
					}
					msg := "Could not open a transaction: " + err.Error()
					if i > 0 {
						msg = fmt.Sprintf("Stopped before statement %d of %d: could not open a transaction for it: %s", i+1, len(stmts), err)
					}
					q.a.Post(func() { q.note(msg, "", true) })
					break
				}
				if !reopens {
					q.a.Post(func() {
						q.noteDetail("Manual commit: opened a transaction.", "Commit or roll back when done.", "", false)
					})
				}
				fresh, reopens = true, false
			}
			if !changesRows(s, dialect) {
				clear(transactional)
			}
			owned := manual && sess.OwnsTx()
			// The error of a statement before it, skipped as errors are,
			// is not this one's.
			err = nil
			res := &result{sql: s.SQL, verb: s.Analysis.Verb, stmt: s, start: s.Start, skip: s.Skip}
			res.table, res.tableWhy = sqltext.SingleTable(s.SQL, dialect)
			var cursor *db.Cursor
			var first [][]any
			var done bool
			// planRead: the plan's rows are all read, its cursor done with
			// the session.
			var planRead bool
			// following are the results after the first of a statement
			// that returns several, as a T-SQL batch.
			var following []followingResult
			var guard *changeGuard
			start := time.Now()
			var rows int64
			// The timeout bounds the statement and its first page, not the
			// cursor's later pages: a deadline on the context would end
			// them as the user scrolls, so a timer cancels it instead.
			sctx, scancel := context.WithCancel(ctx)
			var timedOut atomic.Bool
			var timer *time.Timer
			if timeout > 0 {
				timer = time.AfterFunc(timeout, func() { timedOut.Store(true); scancel() })
			}
			if prev != nil {
				q.countPreview(sctx, sess, cfg, database, prev, purpose)
				prev.dress(res)
			}
			if wantsRows(s, dialect) && res.tableWhy == "" && res.table.Schema == "" {
				// Where the session finds the table now, before the
				// statement: its own SET search_path or USE may have moved.
				if sess.Tx() == db.TxFailed {
					res.schemaErr = errors.New("the transaction failed")
				} else {
					res.schema, res.schemaErr = sess.CurrentSchema(sctx)
				}
			}
			// A statement that begins or ends a transaction goes where it is
			// checked, whatever its text holds (RETURNING in a comment).
			// Explain's is read for its plan, whatever it is: under SQL
			// Server's SHOWPLAN_XML an UPDATE returns its plan, not run.
			if explain != nil || wantsRows(s, dialect) && !safety.ControlsTransaction(cfg.Engine, s) {
				res.rowsMode = true
				var batchErr error
				query := func(ctx context.Context) error {
					sql, args := s.SQL, s.Args
					if explain != nil && explain.Read != "" {
						// The statement makes the plan, which Read's rows hold.
						if explain.RunsWhole {
							c, err := sess.Query(ctx, sql, args...)
							if err != nil {
								return err
							}
							if _, err := c.ReadAll(0); err != nil {
								return err
							}
						} else if _, err := sess.Exec(ctx, sql, args...); err != nil {
							return err
						}
						sql, args = explain.Read, nil
					}
					var err error
					sent := time.Now()
					cursor, err = sess.Query(ctx, sql, args...)
					if explain != nil && explain.Read != "" {
						q.recordExplainStep(&cfg, database, sql, time.Since(sent), err)
					}
					// Every result now, the statement run to its end: a
					// batch's later statements wait for the rows before
					// them, and an explain's Discard and After steps for
					// its end.
					if err == nil && (db.ReadsAllResults(cfg.Engine) || explain != nil && len(explain.After)+len(explain.Discard) > 0) {
						var more []*db.Cursor
						more, batchErr = cursor.ReadAll(db.MaxRows)
						for _, c := range more {
							f := followingResult{cursor: c}
							f.first, f.err = c.Fetch(pageSize)
							f.done = c.Done()
							following = append(following, f)
						}
						if len(following) > 0 {
							res.tableWhy = batchResultReason
						}
					}
					return err
				}
				if explain != nil {
					stepsErr := sess.RunExplain(sctx, *explain, func(sql string, took time.Duration, err error) {
						q.recordExplainStep(&cfg, database, sql, took, err)
					}, func(ctx context.Context) error { err = query(ctx); return err })
					switch {
					case cursor == nil:
						err = stepsErr
					case err == nil:
						// An After step failed: the plan shows, with why.
						batchErr = errors.Join(batchErr, stepsErr)
					}
				} else {
					err = query(sctx)
				}
				if err == nil {
					first, err = cursor.Fetch(pageSize)
					done = cursor.Done()
					rows = int64(len(first))
					if len(cursor.Columns) == 0 {
						res.rowsMode = false
						res.affected = -1
					}
					// MariaDB's Explain Analyze reads as the SELECT it runs.
					if explain != nil || strings.EqualFold(res.verb, "EXPLAIN") {
						first, following = readPlan(cfg.Engine, res, cursor, first, following)
						planRead = done
					}
				}
				if err == nil {
					err = batchErr
				}
			} else {
				if guarded(cfg, changeLimit, s, sess, dialect) {
					changed, _ := sqltext.ChangedTable(s.SQL, dialect)
					guard, err = q.beginGuard(sctx, sess, s, changed, changeLimit, database, transactional)
				}
				switch {
				case err != nil:
				case safety.ControlsTransaction(cfg.Engine, s):
					// Refused, should another session have begun a
					// transaction on a connection every session shares
					// since the run was reviewed (db.ErrNotOwner).
					res.affected, err = sess.ExecTransactionControl(sctx, s.SQL)
				default:
					res.affected, err = sess.Exec(sctx, s.SQL, s.Args...)
				}
				rows = res.affected
			}
			if timer != nil {
				timer.Stop()
			}
			if errors.Is(err, db.ErrNotOwner) {
				// Not sent: it is refused, as before the run, not audited.
				scancel()
				rest := make([]string, len(stmts)-i)
				for j, left := range stmts[i:] {
					rest[j] = left.SQL
				}
				q.a.Post(func() { q.refuseInsideRun(s, i, len(stmts), strings.Join(rest, ";\n")) })
				break
			}
			stop := context.CancelFunc(scancel) // with the cursor
			if !res.rowsMode || err != nil {
				scancel()
				stop = nil
			}
			if err != nil && timedOut.Load() {
				err = fmt.Errorf("stopped after the connection's statement timeout of %s: %w", timeout, err)
			}
			res.elapsed = time.Since(start)
			q.a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindStatement, Database: database, Sent: s.SQL, Typed: s.Typed, Params: s.Shown,
				Rows: rows, Took: res.elapsed, Err: err, History: true, Purpose: purpose})
			if planRead && err == nil {
				// After the statement's time and timeout: the app's own read.
				q.indexesOnParents(ctx, sess, &cfg, database, res, following)
			}
			if guard != nil {
				err = guard.finish(ctx, rows, err)
			}
			ran := connection.TxStatement{At: start, SQL: cmp.Or(s.Typed, s.SQL), Rows: rows, Writes: !res.rowsMode,
				Control: safety.ControlsTransaction(cfg.Engine, s), Took: res.elapsed}
			if err != nil {
				ran.Err = err.Error()
			}
			txOwn, txInside := dataview.SessionTx(sess)
			if err != nil {
				res.err = err.Error()
				res.errInfo = db.DescribeError(err)
				res.errHint = runErrorHint(err, timedOut.Load())
				res.missing = missingExtensionOf(err, i)
				res.cloudOff = cloudOffOf(err)
				if timedOut.Load() {
					res.errInfo.Message = fmt.Sprintf("Stopped after the connection's statement timeout of %s. %s", timeout, res.errInfo.Message)
				}
				if errors.Is(err, db.ErrSessionReset) {
					resetSchema, _ = sess.CurrentSchema(ctx)
				}
			}
			messages := sess.TakeMessages()
			q.a.Post(func() {
				// A statement may end the transaction and the next begin
				// another, within the run: each is followed as it ends, so
				// that the next has its own log and opening time.
				q.Log().Add(ran, cmp.Or(txOwn, txInside))
				q.Times().Set(txOwn, q.a.Now())
				for _, m := range messages {
					q.note(m, res.sql, false)
				}
				if res.rowsMode && cursor != nil {
					res.view = q.newView(res, cursor, first, done, stop)
				}
				q.addRunResults(run, res)
				for _, f := range following {
					more := &result{sql: res.sql, verb: res.verb, stmt: s, start: s.Start, skip: s.Skip, rowsMode: true,
						tableWhy: batchResultReason, elapsed: res.elapsed, plan: f.plan, advice: f.advice}
					if f.err != nil {
						more.err, more.errInfo = f.err.Error(), db.DescribeError(f.err)
					}
					more.view = q.newView(more, f.cursor, f.first, f.done, nil)
					q.addRunResults(run, more)
				}
				// The values it ran with: a run takes those kept without
				// asking.
				with := ""
				if s.Shown != "" {
					with = " · " + widgets.OneLine(s.Shown, 120)
				}
				if res.err != "" {
					q.note(res.err+with, res.sql, true)
					return
				}
				var head string
				if res.rowsMode {
					more := ""
					if !done {
						more = "+"
					}
					head = fmt.Sprintf("%d%s rows", len(first), more)
				} else {
					head = affectedLabel(res.affected)
				}
				took := widgets.FormatDuration(res.elapsed)
				q.note(fmt.Sprintf("%s · %s · %s", verbLabel(res.verb), head, took)+with, res.sql, false)
				m := &q.messages[len(q.messages)-1]
				m.head, m.meta = strings.ToUpper(head[:1])+head[1:], verbLabel(res.verb)+" · "+took+with
			})
			if manual {
				// A statement that ran in the session's transaction and left
				// none open, not one that ends transactions, committed it, as
				// MySQL's DDL does: what follows runs in a new one.
				if owned && !fresh && err == nil && s.Analysis.Class != sqltext.Transaction && sess.Tx() == db.TxNone {
					verb := s.Analysis.Verb
					if verb == "" {
						verb = "The statement"
					}
					q.a.Post(func() {
						q.noteDetail(verb+" committed the transaction.", "Roll Back will not undo what ran before it. A new one opens before the next write.", s.SQL, false)
					})
					reopens = true
				}
				if err == nil && safety.WritesInTransaction(cfg.Engine, s) {
					fresh = false
				}
			}
			// The rest of a script would run on a new connection, without
			// what this one had set or the transaction it had open.
			lost := errors.Is(err, db.ErrSessionReset) || errors.Is(err, db.ErrTxLost)
			if lost && continueOnError && i < len(stmts)-1 {
				q.a.Post(func() {
					q.noteDetail(fmt.Sprintf("Stopped after statement %d of %d: the connection was lost.", i+1, len(stmts)),
						"Errors are skipped, but the rest would run on a new connection, without what the lost one had set or its open transaction.", "", true)
				})
			}
			if err != nil && (!continueOnError || lost || errors.Is(err, errDeclined)) {
				break
			}
		}
		if !replaced {
			// Cancelled at its first question: the editor is as it was
			// before the run, the results' cursors read on as they did.
			q.a.Post(func() {
				cancel()
				q.Running, q.ongoing, q.cancel, q.StartedAt, q.stopping = false, nil, oldCancel, oldStartedAt, false
				if afterRun != nil {
					afterRun()
				}
			})
			return
		}
		own, inside := dataview.SessionTx(sess)
		autocommitOff := sess.AutocommitOff()
		sessionDB, tracked := "", false
		if readsDatabase {
			if name, ok, err := sess.SessionDatabase(ctx); ok && err == nil {
				sessionDB, tracked = name, true
			}
		}
		// A SET search_path or a USE may have moved where names are found.
		schema := resetSchema
		if own != db.TxFailed && inside != db.TxFailed && slices.ContainsFunc(stmts, func(s safety.Statement) bool { return s.Analysis.Verb == "SET" || s.Analysis.Verb == "USE" }) {
			if now, err := sess.CurrentSchema(ctx); err == nil {
				schema = now
			}
		}
		q.a.Post(func() {
			q.Running, q.ongoing, q.lastRunFailed = false, nil, run.failed()
			if schema != "" {
				q.schema = schema
			}
			q.setTx(own, inside)
			q.autocommitOff = autocommitOff
			if tracked {
				q.noteMoved(sessionDB, run.results)
			}
			q.runsShown++
			q.showRunResults(run, explain != nil)
			refreshAfterDDL(q.Conn, stmts)
			q.notifyRun(len(stmts), run.results)
			q.runEnded()
			if afterRun != nil {
				afterRun()
			}
			q.askMissingExtensions(run, extensionsAsked, again)
		})
	}()
}

// mayMoveDatabase reports whether a statement may move the session to
// another database: it has the word USE, anywhere, as a T-SQL batch or a
// procedure's body may, but in a name, a string or a comment.
func mayMoveDatabase(stmts []safety.Statement, d sqltext.Dialect) bool {
	return slices.ContainsFunc(stmts, func(s safety.Statement) bool {
		// Only text holding the letters is lexed; ToUpper folds as EqualFold does.
		if !strings.Contains(strings.ToUpper(s.SQL), "USE") {
			return false
		}
		return slices.ContainsFunc(sqltext.Tokenize(s.SQL, d), func(t sqltext.Token) bool {
			return (t.Kind == sqltext.Keyword || t.Kind == sqltext.Identifier) && strings.EqualFold(t.Text, "USE")
		})
	})
}

// noteMoved follows the database the session works in, read after a run:
// moved away from the editor's, it says so once, and the run's rows,
// read there, are not edited as the editor's database's tables.
func (q *Tab) noteMoved(sessionDB string, results []*result) {
	database := q.currentDatabase()
	if strings.EqualFold(sessionDB, database) {
		q.movedTo = ""
		return
	}
	if !strings.EqualFold(sessionDB, q.movedTo) {
		q.noteDetail(fmt.Sprintf("The session works in %s now: rows read there are not edited.", sessionDB),
			fmt.Sprintf("The editor's database is %s. USE %s, or switch the editor's database, to edit them.", database, database), "", false)
	}
	q.movedTo = sessionDB
	for _, r := range results {
		if r.view != nil {
			r.view.Unbind(q.movedReason())
		}
	}
}

// movedReason says why rows read after a USE moved the session are not
// edited.
func (q *Tab) movedReason() string {
	return "The session works in " + q.movedTo + ", not in the editor's database " + q.currentDatabase() +
		" whose tables the rows would be edited as."
}

// recordExplainStep audits a step Explain sent around its statement.
func (q *Tab) recordExplainStep(cfg *db.Config, database, sql string, took time.Duration, err error) {
	q.a.Record(cfg, audit.Event{Kind: audit.KindStatement, Database: database, Statement: sql, Purpose: purposeExplain,
		Rows: -1, DurationMS: took.Milliseconds(), Err: err})
}

// The purposes of the change guard's own reads on the editor's session.
const (
	purposeGuardEngine      = "to tell whether the changed table keeps transactions, before the change's rows are counted"
	purposeGuardKeptChanges = "to tell whether the rollback of a change past the limit left rows changed"
)

// recordGuardRead audits a read the change guard sent on the editor's
// session, as its BEGIN, COMMIT and ROLLBACK are.
func (q *Tab) recordGuardRead(cfg *db.Config, database, purpose, sql, params string, took time.Duration, err error) {
	q.a.Record(cfg, audit.Event{Kind: audit.KindStatement, Database: database, Statement: sql, Params: params, Purpose: purpose,
		Rows: -1, DurationMS: took.Milliseconds(), Err: err})
}

// readPlan finds the plan in an explained statement's results, its first
// and those following it, and puts it, with its advice, on the result
// holding it, which then holds the rows of every result of the plan, as
// SQL Server's of each statement of a batch; the others of the plan go.
// It returns the first result's rows and the results following it.
func readPlan(e db.Engine, res *result, cursor *db.Cursor, first [][]any, following []followingResult) ([][]any, []followingResult) {
	columns := func(c *db.Cursor) []string {
		return lists.Map(c.Columns, func(col db.ColumnInfo) string { return col.Name })
	}
	names, rows := [][]string{columns(cursor)}, [][][]any{first}
	for _, f := range following {
		names, rows = append(names, columns(f.cursor)), append(rows, f.first)
	}
	plan, at := db.PlanResults(e, names, rows)
	if plan == nil {
		return first, following
	}
	advice := db.Advise(e, plan)
	var all [][]any
	for _, i := range at {
		all = append(all, rows[i]...)
	}
	if at[0] == 0 {
		res.plan, res.advice, first = plan, advice, all
	} else {
		f := &following[at[0]-1]
		f.plan, f.advice, f.first = plan, advice, all
	}
	kept := following[:0:0]
	for i, f := range following {
		if !slices.Contains(at[1:], i+1) {
			kept = append(kept, f)
		}
	}
	return first, kept
}

// indexesOnParents moves the indexes a statement's plans advise onto the
// tables their tables are part of, read from the catalog on sess. A failed read leaves them where they were:
// the audit log holds why.
func (q *Tab) indexesOnParents(ctx context.Context, sess *db.Session, cfg *db.Config, database string, res *result, following []followingResult) {
	ran := func(sql string, took time.Duration, err error) { q.recordExplainStep(cfg, database, sql, took, err) }
	_ = db.IndexesOnParents(ctx, sess, res.advice, ran)
	for _, f := range following {
		_ = db.IndexesOnParents(ctx, sess, f.advice, ran)
	}
}

// notifyRun tells of the end of a run by a system notification, when it
// took long and the window is in the background: what ran, where, and
// the first error, without the SQL, which may hold what the screen of
// another app should not.
func (q *Tab) notifyRun(stmts int, results []*result) {
	errText := ""
	for _, r := range results {
		if r.err != "" {
			errText = r.err
			break
		}
	}
	q.notifyRunEnd(stmts, errText, errText != "")
}

// notifyRunEnd tells of the end of a run of stmts statements, failed
// with errText when it is not empty; Run All tells of its end once, for
// every cell.
func (q *Tab) notifyRunEnd(stmts int, errText string, failed bool) {
	if q.nb != nil && !q.nb.allStartedAt.IsZero() {
		return
	}
	what := "Query"
	if stmts > 1 {
		what = "Script"
	}
	title := what + " finished"
	switch {
	case q.stopping:
		title = what + " stopped"
	case failed:
		title = what + " failed"
	}
	q.notify(q.StartedAt, title, errText)
}

// notify tells of the tab's work begun at started: the tab and where it
// ran, how long it took, and the first line of errText, never the SQL.
func (q *Tab) notify(started time.Time, title, errText string) {
	body := dataview.NoticeBody(q.Name, q.Conn.Config.Name, started, "", errText)
	q.a.Notify(dataview.Notice{Started: started, Title: title, Body: body, Tab: q})
}

func verbLabel(v string) string {
	if v == "" {
		return "OK"
	}
	return v
}

func affectedLabel(n int64) string {
	if n < 0 {
		return "done"
	}
	return widgets.Count(n, "row") + " affected"
}

func (q *Tab) note(text, sql string, isErr bool) { q.noteDetail(text, "", sql, isErr) }

// noteDetail notes a short sentence, with more of it shown on hover.
func (q *Tab) noteDetail(text, detail, sql string, isErr bool) {
	q.messages = append(q.messages, message{at: time.Now(), text: text, detail: detail, sql: sql, err: isErr})
	if isErr {
		q.resultIdx = len(q.results)
	}
}

// refuse says why nothing ran: in Output, and where the user looks, as a
// toast; not for each cell Run All goes past.
func (q *Tab) refuse(why string) {
	q.note(why, "", true)
	if q.nb == nil || !q.nb.fromRunAll {
		q.a.Toast(why, "", nil)
	}
}

// endTx commits or rolls back the session's transaction; tell has its end
// told by a notice, which what the app ends itself (FinishTx) does not.
func (q *Tab) endTx(commit, tell bool) {
	if q.sess == nil || q.Busy() {
		return
	}
	q.Running = true
	sess, cfg, database := q.sess, q.Conn.Config, q.Database
	began := time.Now()
	go func() {
		defer dataview.RecoverBackground(q.a.Post, q.a.ShowReport, q.endTxStopped)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		word, stmt := "Committed", "COMMIT"
		start := time.Now()
		if commit {
			err = sess.Commit(ctx)
		} else {
			word, stmt = "Rolled back", "ROLLBACK"
			err = sess.Rollback(ctx)
		}
		// A stale tab's COMMIT or ROLLBACK the connection refused was never
		// sent: it is said, not audited.
		title, notEnded, refused := dataview.NotEnded(err, commit)
		if !refused {
			q.a.RecordRun(cfg, audit.KindStatement, database, stmt, -1, time.Since(start), err)
		}
		own, inside := dataview.SessionTx(sess)
		q.a.Post(func() {
			q.Running = false
			q.setTx(own, inside)
			q.TellFinishTx(err)
			var closers []func()
			for _, r := range q.allResults() {
				if r.view != nil {
					closers = append(closers, r.view.CutShort())
				}
			}
			q.closeLater(closers)
			if tell {
				switch {
				case err == nil:
					q.notify(began, word, "")
				case commit:
					q.notify(began, "Commit failed", err.Error())
				default:
					q.notify(began, "Rollback failed", err.Error())
				}
			}
			switch {
			case refused:
				q.note(title+": "+notEnded, "", true)
				return
			case err != nil:
				q.note(widgets.ErrorText(err), "", true)
				return
			}
			q.note(word+".", "", false)
			refreshAfterDDL(q.Conn, nil)
		})
	}()
}

// format formats the selected statements, or all of them.
func (q *Tab) format() {
	d := q.Editor.Dialect
	if start, end := q.Editor.Selection(); start != end {
		text, from, to := sqltext.FormatRange(q.Editor.Text(), start, end, d, SplitOptions(q.a.Settings()))
		q.Editor.SetText(text)
		q.Editor.Select(from, to)
		return
	}
	q.Editor.SetText(sqltext.FormatWith(q.Editor.Text(), d, SplitOptions(q.a.Settings())))
}

// currentStatement is the range of the statement a run would send, for
// the editor to show it; cached until the text or the caret moves.
func (q *Tab) currentStatement() (int, int, bool) {
	start, end := q.Editor.Selection()
	if start != end {
		return 0, 0, false
	}
	text := q.Editor.Text()
	key := [2]int{len(text), end}
	if q.stmtText != text || q.stmtKey != key {
		q.stmtText, q.stmtKey = text, key
		st, ok := sqltext.StatementAtWith(text, end, q.Editor.Dialect, SplitOptions(q.a.Settings()))
		q.stmtRange = [2]int{st.Start, st.End}
		q.stmtOK = ok
		if ok {
			first, _ := q.Editor.LineCol(st.Start)
			last, _ := q.Editor.LineCol(max(st.Start, st.End-1))
			q.Editor.CurrentLines = [2]int{first, last}
		}
	}
	return q.stmtRange[0], q.stmtRange[1], q.stmtOK
}

// ResultEditable reports whether the result in front takes edits now.
func (q *Tab) ResultEditable() bool {
	return q.resultIdx < len(q.results) && q.results[q.resultIdx].view != nil && q.results[q.resultIdx].view.ReadOnly() == ""
}

// View builds the tab.
func (q *Tab) View(c *ui.Context) {
	a := q.a
	if !q.closed {
		q.watchFile()
	}
	// A screen reader hears a run end, as a sighted user sees its result.
	if q.wasRunning && !q.Running && len(q.messages) > 0 {
		c.Announce(q.messages[len(q.messages)-1].text)
	}
	q.wasRunning = q.Running
	if !q.Running {
		q.stopping = false
	}
	if q.pressed(c, keymap.ToggleNotebook) {
		q.ToggleNotebook()
	}
	if q.nb != nil {
		q.notebookKeys(c)
	}
	// Shortcuts of the editor: by default, those of DataGrip and DBeaver.
	if q.pressed(c, keymap.Run) {
		q.Run(RunStatement)
	}
	if q.pressed(c, keymap.RunInNewTab) {
		q.Run(RunNewTab)
	}
	if q.pressed(c, keymap.RunScript) {
		q.Run(RunScript)
	}
	if q.pressed(c, keymap.ToggleResults) {
		q.toggleResults()
	}
	if q.pressed(c, keymap.MaximizeResults) {
		q.maximizeResults()
	}
	switch {
	case q.pressed(c, keymap.NextResult):
		q.stepResult(1)
	case q.pressed(c, keymap.PreviousResult):
		q.stepResult(-1)
	case q.pressed(c, keymap.GoToError):
		q.goToLatestError()
	}
	if q.pressed(c, keymap.FocusResults) {
		// Between the editor and its results, without the pointer, showing
		// the one it goes to.
		l := a.Layout()
		if (q.Editor.HasFocus() || l.Results == widgets.ResultsHidden) && q.current() != nil {
			q.showResults()
			*a.FocusWant() = "results"
		} else {
			if l.Results == widgets.ResultsMaximized {
				l.Results = widgets.ResultsShown
			}
			*a.FocusWant() = "editor"
		}
	}
	if *a.FocusWant() == "editor" && a.KeysTo(q) {
		q.Editor.WantFocus = true
		*a.FocusWant() = ""
	}
	if q.pressed(c, keymap.Format) {
		q.format()
	}
	if q.pressed(c, keymap.GoToStatement) {
		q.openOutline()
	}
	if q.Editor.HasFocus() {
		switch {
		case q.pressed(c, keymap.QuickFix):
			q.fixProblem()
		case q.pressed(c, keymap.GoToDefinition):
			q.goToDefinition()
		case q.pressed(c, keymap.FindUsages):
			q.findUsages()
		case q.pressed(c, keymap.Rename):
			q.askRename()
		}
	}
	if q.pressed(c, keymap.ExplainAnalyze) {
		q.Run(RunExplainAnalyze)
	}
	if q.pressed(c, keymap.Explain) {
		q.Run(RunExplain)
	}
	if q.pressed(c, keymap.PreviewChanges) {
		q.Run(RunPreview)
	}
	if q.Running || q.scan.sizing {
		q.cancelQueryKey(c)
	}
	if q.pressed(c, keymap.Save) {
		q.save()
	}
	// What is typed goes to the file once typing stops for a second.
	if text := q.FileText(); q.Path != "" && q.DiskConflict == "" && text != q.Saved {
		if text != q.Typed {
			q.Typed, q.typedAt = text, a.Now()
		}
		if wait := time.Second - a.Now().Sub(q.typedAt); wait > 0 {
			c.After(wait)
		} else {
			q.Flush(false)
		}
	}
	if q.pressed(c, keymap.SaveAs) {
		a.SaveSQLFile(q, true)
	}
	if q.pressed(c, keymap.Commit) {
		q.endOpenTx(true)
	}
	if q.pressed(c, keymap.Rollback) {
		q.endOpenTx(false)
	}
	q.chatPanel(c, func() { q.body(c) })
}

// body is the editor's bar, the editor and its results.
func (q *Tab) body(c *ui.Context) {
	a := q.a
	ui.Column(c).Grow(1).Children(func() {
		q.toolbar(c)
		// The bars come and go, as one while a header is typed: in a
		// column always there, the editor keeps its place, and the focus.
		ui.Column(c).Children(func() {
			q.Notice(c, q.Conn.Config.Name)
			if !q.InTx() && q.autocommitOff && q.sess != nil {
				q.autocommitBar(c)
			}
			if q.DiskConflict != "" {
				q.conflictBar(c)
			}
			if id, exists := q.namesAnother(); id != "" {
				q.headerBar(c, id, exists)
			}
			if keys := q.textParams(); len(keys) > 0 {
				q.paramsBar(c, keys)
			}
		})
		editor := func() {
			ui.Column(c).Fill().Children(func() {
				q.Editor.SplitOptions = SplitOptions(a.Settings())
				q.tintLanded(c, q.Editor)
				_, _, ok := q.currentStatement()
				q.Editor.HasCurrent = ok && q.Editor.HasFocus()
				q.Editor.Run, q.Editor.RunTip = q.runLine, keymap.Hint("Run the statement", keymap.Run)
				q.Editor.RunLines = q.statementLines()
				q.Editor.HasShown = false
				if r := q.current(); r != nil && a.Layout().Results != widgets.ResultsHidden {
					q.Editor.ShownLine, q.Editor.HasShown = q.shownLine(r)
				}
				q.checkProblems()
				q.syncVim()
				// The focus asked while the tab was not in front waits for it
				// to be: taken from beside the one in front, it would bring
				// the tab in front.
				waits := q.Editor.WantFocus && !a.KeysTo(q)
				q.Editor.WantFocus = q.Editor.WantFocus && !waits
				q.takeName(c, q.Editor.View(c, a.Settings().EditorFont), q.Editor)
				q.Editor.WantFocus = q.Editor.WantFocus || waits
				q.trackSnippet()
				q.completionKeys(c)
				q.problemBar(c)
				q.vimBar(c)
			})
		}
		l := a.Layout()
		switch {
		case q.nb != nil:
			q.notebookView(c)
		case l.Results == widgets.ResultsHidden:
			ui.Column(c).Grow(1).Children(editor)
			q.resultsView(c, a)
		case l.Results == widgets.ResultsMaximized:
			q.resultsView(c, a)
		default:
			split := ui.SplitVerticalPercent(c, &q.editorPercent, editor, func() {
				q.resultsView(c, a)
			}).Grow(1)
			if split.Changed() {
				l.EditorPercent = q.editorPercent // where the next editor starts
			}
		}
	})
}

// toggleResults hides the results down to their bar, or shows them; the
// keys go back to the editor from results going out of sight.
func (q *Tab) toggleResults() {
	l := q.a.Layout()
	if l.Results == widgets.ResultsHidden {
		l.Results = widgets.ResultsShown
		return
	}
	l.Results = widgets.ResultsHidden
	if !q.Editor.HasFocus() {
		*q.a.FocusWant() = "editor"
	}
}

// showResults shows the results hidden, as they were before; maximized,
// they stay so.
func (q *Tab) showResults() {
	if l := q.a.Layout(); l.Results == widgets.ResultsHidden {
		l.Results = widgets.ResultsShown
	}
}

// hideResultsAction is the icon and title of what hides the results, or
// shows them hidden; maximizeResultsAction of what maximizes them, or
// restores them maximized.
func hideResultsAction(l *widgets.Layout) (*ui.SVG, string) {
	if l.Results == widgets.ResultsHidden {
		return widgets.IconPanelOpen, "Show Results"
	}
	return widgets.IconPanelClose, "Hide Results"
}

func maximizeResultsAction(l *widgets.Layout) (*ui.SVG, string) {
	if l.Results == widgets.ResultsMaximized {
		return widgets.IconMinimize, "Restore Results"
	}
	return widgets.IconMaximize, "Maximize Results"
}

// maximizeResults has the results fill the tab instead of the editor, or
// gives the editor its place back.
func (q *Tab) maximizeResults() {
	l := q.a.Layout()
	if l.Results == widgets.ResultsMaximized {
		l.Results = widgets.ResultsShown
		return
	}
	l.Results = widgets.ResultsMaximized
	if q.Editor.HasFocus() && q.current() != nil {
		*q.a.FocusWant() = "results"
	}
}

// autocommitBar says that MySQL's autocommit is off with no transaction
// open: nothing waits to be committed yet, so it offers nothing to end.
func (q *Tab) autocommitBar(c *ui.Context) {
	t := c.Theme()
	widgets.AppearBar(ui.Row(c.Key("autocommit-bar")).Padding(widgets.PadBarY, widgets.PadBarX).Gap(10).Background(t.Surface).BorderWidth(0, 0, 1, 0).BorderColor(t.Border)).Children(func() {
		ui.Icon(c, widgets.IconClock).TextColor(widgets.PaletteOf(c).Muted).FontSize(widgets.IconMedium)
		ui.Text(c, "Autocommit is off: the next statement that reads or writes a table begins a transaction.").Grow(1).Shrink(1)
	})
}

func (q *Tab) resultsView(c *ui.Context, a Host) {
	t := c.Theme()
	if q.stale != nil && (!q.Running || len(q.results) > q.staleFrom) {
		q.stale = nil
	}
	results, idx := q.shownResults()
	stale := q.stale != nil
	l := a.Layout()
	hidden := l.Results == widgets.ResultsHidden
	panel := ui.Column(c).Disabled(stale).Draw(func(_ *ui.Painter, r ui.Rect) { q.dockW = r.W })
	if !hidden {
		panel.Fill()
	}
	// The old results fade once the run has lasted: a quick run swaps
	// them without a flicker.
	if stale && widgets.Lasted(c, q.StartedAt) {
		panel.Opacity(0.55)
	}
	panel.Children(func() {
		if !q.stripMerged() {
			ui.Row(c).Padding(widgets.PadToolbarY, widgets.PadToolbarX).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
				ui.Row(c).Gap(2).Grow(1).Shrink(1).ClipX().Children(func() {
					q.resultTabs(c, results, idx)
					q.outputTab(c, results, idx, false)
				})
				// Every result by name, those the row has no room for too.
				if len(results) > 1 {
					widgets.IconButton(c.Key("all-results"), widgets.IconDropdown, "All Results").
						Tooltip(keymap.Hint("Every result, by name", keymap.NextResult)).Menu(q.resultsMenu)
				}
				q.dockButtons(c)
			})
		}
		if hidden {
			return
		}
		// What a run brought comes up out of a faint copy, so that a run
		// whose rows look as before still shows it ran; choosing another
		// result shows it at once.
		body := ui.Column(c).Grow(1)
		if q.runsFaded != q.runsShown {
			q.runsFaded = q.runsShown
			body.Jump("run", runFaint)
		}
		body.Opacity(body.AnimateTo("run", 1, runShown))
		body.Children(func() {
			r := resultAt(results, idx)
			switch {
			case r == nil && len(results) == 0 && q.Running && q.runReads:
				// Nothing to show yet: where the rows will be.
				widgets.Skeleton(c, q.StartedAt)
			case r == nil:
				q.messagesView(c)
			case r.view == nil:
				q.errorPanel(c, r)
			case r.plan != nil:
				q.planView(c, r)
			default:
				r.view.View(c)
			}
		})
	})
}

// shownResults are the results the dock shows and the one in front: those
// of the run before while a run replaces them.
func (q *Tab) shownResults() ([]*result, int) {
	if q.stale != nil {
		return q.stale, q.staleIdx
	}
	return q.results, q.resultIdx
}

// mergedStripWidth is the least width of the results at which one
// result's tab shares its grid's toolbar: narrower, as in a split or
// beside the chat, the tab would leave the WHERE box and the quick filter
// no room there.
const mergedStripWidth = 820

// stripMerged reports whether the one result's tab and the dock's buttons
// show in its grid's toolbar, in place of a row of their own: the rows
// take the room. Several results, one that shows no grid, as an error or a
// plan, and results too narrow keep the row, which hidden results are
// left with.
func (q *Tab) stripMerged() bool {
	if q.nb != nil || q.a.Layout().Results == widgets.ResultsHidden || q.dockW > 0 && q.dockW < mergedStripWidth {
		return false
	}
	results, idx := q.shownResults()
	tabs := 0
	for _, r := range results {
		if r.rowsMode || r.err != "" {
			tabs++
		}
	}
	r := resultAt(results, idx)
	return tabs == 1 && r != nil && r.view != nil && r.plan == nil
}

// resultTabs draws a tab for each result that shows rows or an error.
func (q *Tab) resultTabs(c *ui.Context, results []*result, idx int) {
	names := resultNames(results)
	for i, r := range results {
		if !r.rowsMode && r.err == "" {
			continue
		}
		label := names[i]
		switch {
		case r.err != "" && r.view == nil:
			label = "Error"
		case r.err != "":
			label += " ⚠"
		}
		var pin *ui.SVG
		named := label
		if r.pinned {
			pin, named = widgets.IconPin, label+", pinned"
		}
		p := widgets.IconPill(c, pin, label, idx == i).Label(named).Tooltip(resultTip(r))
		if p.Clicked() {
			q.resultIdx = i
			q.showResults()
		}
		p.ContextMenu(func(m *ui.Menu) {
			title := "Pin"
			if r.pinned {
				title = "Unpin"
			}
			if m.Item(title).Chosen() {
				r.pinned = !r.pinned
			}
			if m.Item("Close Result").Disabled(q.Running || r.view != nil && (r.view.Applying() || r.view.Counting())).Chosen() {
				q.a.Post(func() { q.settlePending([]*result{r}, func() { q.closeResult(r) }) })
			}
		})
	}
}

// resultTabIndexes are the places of the results that show as tabs, in
// their order, then the Output's, which is past the last result.
func resultTabIndexes(results []*result) []int {
	var tabs []int
	for i := range results {
		if resultAt(results, i) != nil {
			tabs = append(tabs, i)
		}
	}
	return append(tabs, len(results))
}

// stepResult shows the result by places after the one in front, around
// past the Output to the first.
func (q *Tab) stepResult(by int) {
	tabs := resultTabIndexes(q.results)
	at := len(tabs) - 1 // the Output, which shows when no result does
	if i := slices.Index(tabs, q.resultIdx); i >= 0 {
		at = i
	}
	q.resultIdx = tabs[((at+by)%len(tabs)+len(tabs))%len(tabs)]
	q.showResults()
}

// goToLatestError puts the caret where the statement of the error in
// front failed, else that of the last result that failed.
func (q *Tab) goToLatestError() {
	if r := q.current(); r != nil && r.err != "" {
		q.goToFailed(r)
		return
	}
	for i := len(q.results) - 1; i >= 0; i-- {
		if r := q.results[i]; r.err != "" {
			q.resultIdx = i
			q.showResults()
			q.goToFailed(r)
			return
		}
	}
}

// goToFailed puts the caret where r's statement failed, or at its start
// when the server did not say where, as SQLite does not.
func (q *Tab) goToFailed(r *result) {
	if errorOffset(r.sql, r.start, r.skip, r.errInfo) >= 0 || q.nb != nil {
		q.goToError(r)
		return
	}
	q.Editor.Select(r.start, r.start)
	q.Editor.WantFocus = true
}

// resultsMenu lists every result by name, and the Output, to bring in
// front: those the row of tabs has no room for are reached here. Then
// what a tab's own menu offers of the one in front.
func (q *Tab) resultsMenu(m *ui.Menu) {
	names := resultNames(q.results)
	for _, i := range resultTabIndexes(q.results) {
		name := "Output"
		if i < len(q.results) {
			name = names[i]
			if q.results[i].err != "" && q.results[i].view == nil {
				name = "Error: " + widgets.OneLine(q.results[i].sql, 40)
			}
		}
		on := i == q.resultIdx || i == len(q.results) && q.current() == nil
		if m.Item(name).Radio(on).Chosen() {
			q.resultIdx = i
			q.showResults()
		}
	}
	r := q.current()
	if r == nil {
		return
	}
	m.Separator()
	title := "Pin"
	if r.pinned {
		title = "Unpin"
	}
	if m.Item(title).Chosen() {
		r.pinned = !r.pinned
	}
	if m.Item("Close Result").Disabled(q.Running || r.view != nil && (r.view.Applying() || r.view.Counting())).Chosen() {
		q.a.Post(func() { q.settlePending([]*result{r}, func() { q.closeResult(r) }) })
	}
}

// outputTab is the Output's tab, after the results': one more view of
// the same pane, as they are. Beside one result in its grid's toolbar it
// is its icon alone, where a label would take the tools' room.
func (q *Tab) outputTab(c *ui.Context, results []*result, idx int, compact bool) {
	on := idx >= len(results) || resultAt(results, idx) == nil
	tip := "What ran, and what it did: every statement's outcome and the server's messages"
	var tab ui.Element
	if compact {
		tab = widgets.ToggleIconButton(c.Key("output"), widgets.IconTerminal, "Output", on).Tooltip(tip)
	} else {
		tab = widgets.Pill(c.Key("output"), "Output", on).Tooltip(tip)
	}
	if tab.Clicked() {
		q.resultIdx = len(q.results)
		q.showResults()
	}
}

// dockButtons draws the dock's buttons: the results maximized over the
// editor or hidden under it.
func (q *Tab) dockButtons(c *ui.Context) {
	l := q.a.Layout()
	hidden := l.Results == widgets.ResultsHidden
	if !hidden {
		icon, label := maximizeResultsAction(l)
		if widgets.IconButton(c, icon, label).Tooltip(keymap.Hint(label, keymap.MaximizeResults)).Clicked() {
			q.maximizeResults()
		}
	}
	icon, label := hideResultsAction(l)
	if widgets.IconButton(c, icon, label).Tooltip(keymap.Hint(label, keymap.ToggleResults)).Clicked() {
		q.toggleResults()
	}
}

// toolbarTabs starts a result's toolbar with its tab, while it is the one
// result (stripMerged).
func (q *Tab) toolbarTabs(c *ui.Context) {
	if !q.stripMerged() {
		return
	}
	results, idx := q.shownResults()
	ui.Row(c).Gap(2).Shrink(0).Padding(0, 0, 0, 8).AlignItems(ui.Center).Children(func() {
		q.resultTabs(c, results, idx)
		q.outputTab(c, results, idx, true)
	})
}

// toolbarDock ends it with the dock's buttons.
func (q *Tab) toolbarDock(c *ui.Context) {
	if !q.stripMerged() {
		return
	}
	ui.Row(c).Gap(4).Shrink(0).Padding(0, 8, 0, 0).Children(func() {
		// Apart from the grid's own: these are the dock's.
		ui.Divider(c).Margin(0, 4, 0, 0)
		q.dockButtons(c)
	})
}

// runShown is how the results of a run come up.
var runShown = ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}

// runFaint is where they come up from.
const runFaint = 0.6

func (q *Tab) current() *result { return resultAt(q.results, q.resultIdx) }

// resultAt is the result at i that shows as one, nil for none.
func resultAt(results []*result, i int) *result {
	if i >= 0 && i < len(results) && (results[i].rowsMode || results[i].err != "") {
		return results[i]
	}
	return nil
}

// newView shows a result's rows from the first page the run read. A
// filter, a count or an order wraps the statement, run again on the
// editor's session with its parameters; the rows edit when they are one
// table's.
func (q *Tab) newView(res *result, c *db.Cursor, rows [][]any, done bool, stop context.CancelFunc) *dataview.Viewer {
	s := res.stmt
	reads := s.Analysis.Class == sqltext.Read
	why := res.tableWhy
	switch {
	case why != "":
	case !reads:
		why = notReadReason(s.Analysis)
	case res.schemaErr != nil:
		why = "Could not read the editor's schema: " + res.schemaErr.Error()
	default:
		why = dataview.ReadingColumns
	}
	v := dataview.NewViewer(q.a, dataview.ViewerSource{
		Lead:           q.toolbarTabs,
		Trail:          q.toolbarDock,
		Keys:           func() bool { return q.a.KeysTo(q) },
		Conn:           q.Conn,
		Database:       q.Database,
		Statement:      s.SQL,
		Args:           s.Args,
		Wrap:           true,
		Reads:          reads,
		ReadOnly:       why,
		CountOnSession: true,
		CursorOpen:     q.cursorOpen,
		Session:        func() *db.Session { return q.sess },
		AdoptSession:   q.adoptSession,
		SessionBusy:    func() string { return q.sessionBusy(res) },
		TxChanged:      q.setTx,
		Logged:         q.LogRan,
		TxOwner:        q.TxOwner,
		SessionReset:   q.rereadSchema,
		Rerun:          func() { q.rerun(s) },
		Bars:           q.previewBar(res),
		Note:           q.cloudNote(s.SQL),
	})
	if res.preview != nil {
		v.SetTint(res.preview.tint)
	}
	v.Adopt(c, rows, done, res.elapsed, stop)
	if res.tableWhy == "" && reads && res.schemaErr == nil {
		schema := cmp.Or(res.table.Schema, res.schema)
		q.bindTable(v, res.table, schema)
	}
	return v
}

// notReadReason says why the rows of a statement that does more than read,
// as one calling nextval or locking its rows, are not edited.
func notReadReason(a sqltext.Analysis) string {
	why := "The statement does more than read"
	if a.Reason != "" {
		why += ": it " + a.Reason
	}
	return why + ". Its rows are not edited: applying changes reads them again, which would run it again."
}

// bindTable finds, off the main thread, the table a result's rows are
// read from, with its columns and foreign keys, for the rows to edit as
// its own. An unqualified name is in schema, where the editor's session
// found it.
func (q *Tab) bindTable(v *dataview.Viewer, ref sqltext.TableRef, schema string) {
	cn, database, engine := q.Conn, q.Database, q.Conn.Config.Engine
	if ref.Schema != "" {
		if i := matchName(cn.Schemas[database], ref.Schema, ref.SchemaQuoted, engine); i >= 0 {
			schema = cn.Schemas[database][i]
		}
	}
	cached := cn.Objects[connection.SchemaKey{Database: database, Schema: schema}]
	poolOf := cn.PoolFor(database) // read on the main thread
	q.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		obj, found := findObject(cached, ref.Name, ref.Quoted, engine)
		d, err := poolOf(ctx)
		if err == nil && !found {
			// The schema's list may be older than the table.
			var objs []db.Object
			if objs, err = d.Dialect.Objects(ctx, d.Catalog(), schema); err == nil {
				obj, found = findObject(objs, ref.Name, ref.Quoted, engine)
			}
		}
		var cols []db.Column
		var fks []db.ForeignKey
		if err == nil && found {
			if obj.Schema == "" {
				obj.Schema = schema
			}
			if cols, err = d.Dialect.Columns(ctx, d.Catalog(), obj.Schema, obj.Name); err == nil {
				fks, _ = d.Dialect.ForeignKeys(ctx, d.Catalog(), obj.Schema, obj.Name)
			}
		}
		return func() {
			switch {
			case q.movedTo != "":
				v.SetReadOnly(q.movedReason())
			case err != nil:
				v.SetReadOnly("Could not read the table's columns: " + err.Error())
			case !found:
				v.SetReadOnly("The table " + ref.Name + " is not among the tables of " + schema + ".")
			default:
				cn.Columns[connection.ObjectKey{Database: database, Schema: obj.Schema, Name: obj.Name}] = cols
				v.BindTable(obj, cols, fks)
			}
		}
	})
}

// findObject finds a table by its name, as matchName does.
func findObject(objs []db.Object, name string, quoted bool, engine db.Engine) (db.Object, bool) {
	names := lists.Map(objs, func(o db.Object) string { return o.Name })
	if i := matchName(names, name, quoted, engine); i >= 0 {
		return objs[i], true
	}
	return db.Object{}, false
}

// matchName finds a name among names as the engine folds it, -1 when
// none: PostgreSQL folds an unquoted name to lower case, Oracle to upper
// case, ClickHouse folds none, and the others find names whatever the
// case, the exact one first.
func matchName(names []string, name string, quoted bool, engine db.Engine) int {
	folding := db.NamesIgnoreCase
	if r, ok := db.SQL(engine); ok {
		folding = r.NameFolding()
	}
	switch {
	case folding == db.NamesFoldToLower && !quoted:
		return slices.Index(names, strings.ToLower(name))
	case folding == db.NamesFoldToUpper && !quoted:
		return slices.Index(names, sqltext.FoldUnquoted(name, db.LexDialect(engine)))
	case folding == db.NamesFoldToLower || folding == db.NamesFoldToUpper || folding == db.NamesKeepCase:
		return slices.Index(names, name)
	}
	if i := slices.Index(names, name); i >= 0 {
		return i
	}
	found := -1
	for i, n := range names {
		if strings.EqualFold(n, name) {
			if found >= 0 {
				return -1
			}
			found = i
		}
	}
	return found
}

// rerun runs a result's statement again, for a refresh of a statement
// that writes: always once confirmed, as DBeaver does, since it writes
// again.
func (q *Tab) rerun(s safety.Statement) {
	if q.Running || q.refuseWhileSizing() || q.refuseWhileResultsWork() {
		return
	}
	q.extensionsAsked = false
	q.settlePending(q.replaced(RunStatement), func() {
		cfg := &q.Conn.Config
		s.Start = -1 // the editor's text may have moved since the run
		if q.refuseEndingOthersTx([]safety.Statement{s}) {
			return
		}
		v := reviewSQL(cfg, []safety.Statement{s}, q.a.StorageSigner(q.Conn))
		q.warnImplicitCommits(&v, []safety.Statement{s})
		q.warnUncounted(&v, []safety.Statement{s})
		if v.Blocked != "" {
			q.a.RecordBlocked(q.Conn, v.Blocked, s.SQL)
			q.note(v.Blocked, "", true)
			q.a.ShowError("Not allowed", v.Blocked)
			return
		}
		v.Reasons = append(v.Reasons, "Refreshing runs the statement again: "+verbLabel(s.Analysis.Verb)+" changes the database again.")
		preview := s.SQL + ";"
		if s.Shown != "" {
			preview += "\n-- " + s.Shown
		}
		title := fmt.Sprintf("Run the statement again on %s?", cfg.Name)
		q.a.AskConfirm(q.Conn, v, title, "Run", preview, func() { q.execute([]safety.Statement{s}, v.Writes, nil, nil) })
	})
}

func (q *Tab) messagesView(c *ui.Context) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	if len(q.messages) == 0 {
		// Nothing ran yet: what to press, in the middle of where its
		// results will show.
		ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
			for _, k := range []struct{ what, id string }{{"Run a statement", keymap.Run}, {"Run the script", keymap.RunScript}} {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, k.what).FontSize(widgets.TextBody).TextColor(pal.Muted)
					if key := keymap.First(k.id); key != "" {
						widgets.Keycap(c, key)
					}
				})
			}
		})
		return
	}
	lead := q.outcome()
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(8, 12).Gap(8).Children(func() {
			if lead >= 0 {
				q.outcomeView(c, q.messages[lead])
			}
			for i := len(q.messages) - 1; i >= 0; i-- {
				if i == lead {
					continue
				}
				m := q.messages[i]
				ui.Column(c).Gap(2).Children(func() {
					ui.Row(c).Gap(8).Children(func() {
						ui.Text(c, m.at.Format("15:04:05")).FontSize(widgets.TextMeta).TextColor(pal.Muted).Font(widgets.MonoFont)
						txt := ui.Text(c, m.text).Selectable().Grow(1).Shrink(1)
						if m.err {
							txt.TextColor(t.Danger)
						}
						if m.detail != "" {
							txt.Tooltip(m.detail)
						}
					})
					if m.sql != "" {
						ui.Text(c, widgets.OneLine(m.sql, 160)).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(pal.Muted).SingleLine()
					}
				})
			}
		})
	})
}

// outcome is the message the Output leads with: what the last statement
// to end did, unless an error came after it, which is then the news; -1
// for none.
func (q *Tab) outcome() int {
	for i := len(q.messages) - 1; i >= 0; i-- {
		switch m := q.messages[i]; {
		case m.err:
			return -1
		case m.head != "":
			return i
		}
	}
	return -1
}

// outcomeView is the Output's headline: what a statement did, to read at
// a glance, as a statement that returns no rows shows nothing else.
func (q *Tab) outcomeView(c *ui.Context, m message) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	ui.Row(c).Gap(10).Padding(6, 0, 10, 0).AlignItems(ui.Start).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, widgets.IconCheck).FontSize(widgets.IconLarge).TextColor(t.Success).Margin(3, 0, 0, 0)
		ui.Column(c).Gap(2).Grow(1).Shrink(1).Children(func() {
			ui.Text(c, m.head).FontSize(widgets.TextTitle).Bold().Selectable()
			ui.Text(c, m.meta+" · "+m.at.Format("15:04:05")).FontSize(widgets.TextSmall).TextColor(pal.Muted).Selectable()
			if m.sql != "" {
				ui.Text(c, widgets.OneLine(m.sql, 160)).Font(widgets.MonoFont).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine()
			}
		})
	})
}

// refreshAfterDDL forgets the schema a statement may have changed.
func refreshAfterDDL(cn *connection.Conn, stmts []safety.Statement) {
	for _, s := range stmts {
		if s.Analysis.Class == sqltext.DDL {
			cn.ForgetCatalog()
			return
		}
	}
}

// Moved follows the editor's file, renamed or moved to path, which it
// saves to from then on. Filed away, it is kept even holding only what
// the app first wrote (Created).
func (q *Tab) Moved(path string) {
	q.Path, q.Name, q.Created = path, filepath.Base(path), ""
}

// Flush writes the editor's text to its file. Unless force is set, it
// first checks that the file is still as the editor last read or wrote
// it: a file changed by someone else, as by a git pull, is not
// overwritten, and the editor shows why.
func (q *Tab) Flush(force bool) {
	text := q.FileText()
	if q.Path == "" || text == q.Saved || q.DiskConflict != "" && !force {
		return
	}
	if !force {
		disk, err := os.ReadFile(q.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			q.DiskConflict = "was deleted on disk"
			return
		case err != nil:
			q.DiskConflict = "could not be read: " + err.Error()
			return
		case string(disk) != q.Saved:
			q.DiskConflict = "changed on disk"
			return
		}
	}
	if err := os.WriteFile(q.Path, []byte(text), 0o644); err != nil {
		q.DiskConflict = "could not be saved: " + err.Error()
		return
	}
	q.Saved, q.DiskConflict = text, ""
}

// conflictBar says why the file is not saved, and offers the ways out.
func (q *Tab) conflictBar(c *ui.Context) {
	t := c.Theme()
	widgets.AppearBar(widgets.NoticeBar(c.Key("conflict-bar"), t.Warning, func() {
		ui.Text(c, filepath.Base(q.Path)+" "+q.DiskConflict+": the editor's text is not saved.").Grow(1).Shrink(1).SingleLine().Tooltip(q.Path)
		if disk, err := os.ReadFile(q.Path); err == nil {
			if ui.Button(c, "Reload").Tooltip("Replace the editor's text with the file's").Clicked() {
				q.setFileText(string(disk))
				q.Saved, q.Typed, q.DiskConflict = string(disk), string(disk), ""
			}
		}
		if ui.Button(c, "Keep Mine").Tooltip("Write the editor's text over the file").Clicked() {
			q.keepMine()
		}
	}))
}

// keepMine writes the editor's text over its file: at once inside the
// project, and once confirmed, with the full path and a symlink's
// target, outside it, since a cloned workspace may have named that file.
func (q *Tab) keepMine() {
	if q.Conn.Project != nil && project.Contains(q.Conn.Project.Dir, q.Path) {
		q.Flush(true)
		return
	}
	v := safety.Verdict{Confirm: true, Reasons: []string{"The file is outside the project folder."}}
	if target, err := os.Readlink(q.Path); err == nil {
		v.Reasons = []string{"The file is a symlink to " + target + ", which is missing or outside the project folder: the text is written there."}
	}
	q.a.AskConfirm(q.Conn, v, "Write over "+filepath.Base(q.Path)+"?", "Write", q.Path, func() { q.Flush(true) })
}

// headerBar says that the file names another connection than the
// editor's, so it runs nothing, and offers the way out.
func (q *Tab) headerBar(c *ui.Context, id string, exists bool) {
	t := c.Theme()
	col := t.Warning
	msg := fmt.Sprintf("This file names the connection %s, not this editor's %s: it runs nothing here.", id, q.Conn.Config.Name)
	if !exists {
		col = t.Danger
		msg = fmt.Sprintf("This file names the connection %s, which is not a SQL connection of %s: fix its first lines to run it.", id, q.Conn.Project.Name)
	}
	widgets.AppearBar(widgets.NoticeBar(c.Key("header-bar"), col, func() {
		ui.Text(c, msg).Grow(1).Shrink(1)
		if exists && widgets.Clicked(ui.Button(c, "Switch to "+id), q.busyWhy()) {
			q.a.SwitchConnection(q, id)
		}
	}))
}

// errorOffset is where in the editor an error points: from the
// statement's start, by the position the database gave, else by its line
// and column, else by the line and the text it quoted. skip is the length
// in bytes of what the app put before the editor's text, which the
// database counts too. It returns -1 when the error says nothing of where.
func errorOffset(stmt string, start, skip int, info db.ErrorInfo) int {
	if start < 0 {
		return -1
	}
	skip = min(skip, len(stmt))
	skipped := skip
	if !info.Bytes {
		skipped = utf8.RuneCountInString(stmt[:skip])
	}
	body := stmt[skip:]
	// past is the byte offset n of the database's units of body after from.
	past := func(from, n int) int {
		if info.Bytes {
			return min(from+max(n, 0), len(body))
		}
		for ; n > 0 && from < len(body); n-- {
			_, size := utf8.DecodeRuneInString(body[from:])
			from += size
		}
		return min(from, len(body))
	}
	switch {
	case info.Position > 0:
		return start + past(0, info.Position-1-skipped)
	case info.Line > 0:
		line := 1
		i := 0
		for ; i < len(body) && line < info.Line; i++ {
			if body[i] == '\n' {
				line++
			}
		}
		if line < info.Line {
			return -1
		}
		switch {
		case info.Column > 0 && info.Line == 1:
			i = past(i, info.Column-1-skipped)
		case info.Column > 0:
			i = past(i, info.Column-1)
		case info.Near != "":
			if at := strings.Index(body[i:], info.Near); at >= 0 {
				i += at
			}
		}
		return start + min(i, len(body))
	}
	return -1
}

// goToError puts the caret where the error points, and selects the word
// there.
func (q *Tab) goToError(r *result) {
	at := errorOffset(r.sql, r.start, r.skip, r.errInfo)
	if at < 0 {
		return
	}
	if cl := q.cellOf(r); cl != nil && !cl.markdown {
		q.focusCell(cl) // its start is in its cell's text
	}
	text := q.Editor.Text()
	end := at
	for end < len(text) {
		ch, size := utf8.DecodeRuneInString(text[end:])
		if !unicode.IsLetter(ch) && !unicode.IsDigit(ch) && ch != '_' {
			break
		}
		end += size
	}
	if end == at && end < len(text) {
		_, size := utf8.DecodeRuneInString(text[end:])
		end += size
	}
	q.Editor.Select(at, end)
	q.Editor.WantFocus = true
}

// errorPanel shows what the database said of a failed statement.
// runErrorHint is the hint of a run's error when the connection failed, ""
// otherwise; a statement timeout is not the connect timeout it would read as.
func runErrorHint(err error, timedOut bool) string {
	if timedOut {
		return ""
	}
	return db.ClassifyConnectError(err).Hint()
}

func (q *Tab) errorPanel(c *ui.Context, r *result) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	info := r.errInfo
	if info.Message == "" {
		info.Message = r.err
	}
	hint := q.cloudOffCard(r, &info)
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(16, 20).Gap(12).MaxWidth(900).Children(func() {
			ui.Row(c).Gap(10).Children(func() {
				ui.Icon(c, widgets.IconAlert).TextColor(t.Danger).FontSize(widgets.IconLarge)
				ui.Text(c, info.Message).FontSize(widgets.TextTitle).Bold().Selectable().Grow(1).Shrink(1)
			})
			if hint != "" {
				ui.Text(c, hint).FontSize(widgets.TextBody).TextColor(pal.Muted).Selectable()
			}
			field := func(label, value string) {
				if value == "" {
					return
				}
				ui.Row(c).Gap(12).Children(func() {
					ui.Text(c, label).FontSize(widgets.TextSmall).TextColor(pal.Muted).Width(70)
					v := ui.Text(c, value).FontSize(widgets.TextBody).Selectable().Grow(1).Shrink(1)
					// A detail that points with a caret needs its columns.
					if strings.Contains(value, "\n") {
						v.Font(widgets.MonoFont).FontSize(widgets.TextSmall)
					}
				})
			}
			field("Code", info.Code)
			field("Detail", info.Detail)
			field("Hint", info.Hint)
			where := ""
			if at := errorOffset(r.sql, r.start, r.skip, info); at >= 0 {
				line, col := q.Editor.LineCol(at)
				where = fmt.Sprintf("line %d, column %d", line+1, col+1)
			}
			field("Where", where)
			ui.Text(c, r.sql).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Padding(10).Radius(widgets.RadiusMedium).Background(pal.EditorBg).Selectable()
			ui.Row(c).Gap(8).Children(func() {
				// One main button: the panel's own fix when it has one.
				fix, fixTip, fixRun := q.errorAction(r)
				goTo := ui.PrimaryButton
				if fixRun != nil {
					goTo = ui.Button
				}
				if where != "" && goTo(c, "Go to Error").Tooltip(keymap.Hint("Put the caret where the statement failed", keymap.GoToError)).Clicked() {
					q.goToError(r)
				}
				if ui.Button(c, "Copy Error").Clicked() {
					text := info.Message
					for _, f := range [][2]string{{"Code", info.Code}, {"Detail", info.Detail}, {"Hint", info.Hint}, {"Where", where}} {
						if f[1] != "" {
							text += "\n" + f[0] + ": " + f[1]
						}
					}
					q.a.WriteClipboard(text + "\n\n" + r.sql)
				}
				if fixRun != nil && ui.PrimaryButton(c, fix).Tooltip(fixTip).Clicked() {
					fixRun()
				}
			})
		})
	})
}

// closeResult drops a result, closing its cursor.
func (q *Tab) closeResult(r *result) {
	i := slices.Index(q.results, r)
	if i < 0 {
		return
	}
	q.results = slices.Delete(q.results, i, i+1)
	if r.view != nil {
		go r.view.Release()()
	}
	if q.resultIdx > i || q.resultIdx >= len(q.results) {
		q.resultIdx = max(0, q.resultIdx-1)
	}
}

// SplitOptions is how the user's settings split statements.
func SplitOptions(s *settings.Settings) sqltext.SplitOptions {
	if s.SemicolonOnly {
		return sqltext.SplitOptions{Mode: sqltext.SemicolonOnly}
	}
	return sqltext.SplitOptions{Mode: sqltext.BlankLineAndSemicolon}
}

// errDeclined is a change the user chose not to commit, which stops a
// script whatever it does on an error.
var errDeclined = errors.New("not committed")

// changeGuard holds a statement's changes in a transaction of its own
// until they are counted: more rows than the limit ask before they
// commit.
type changeGuard struct {
	q        *Tab
	sess     *db.Session
	s        safety.Statement
	limit    int
	database string
}

// guarded reports whether a statement's changes are counted before they
// commit: a change of rows already there (changesRows) run in
// auto-commit on staging or production, with a limit set, of an engine
// whose changes a transaction holds on a connection of its own, as
// DuckDB's and an in-memory SQLite's,
// which every session shares, are not. EXPLAIN ANALYZE, and MariaDB's
// ANALYZE of a statement, report no rows, and RETURNING and a WITH that
// changes rows read theirs: none is.
// Nor is a change under MySQL's autocommit off, which begins a
// transaction that holds it until the user commits or rolls back: the
// guard's COMMIT would commit it unasked.
func guarded(cfg db.Config, limit int, s safety.Statement, sess *db.Session, dialect sqltext.Dialect) bool {
	if !guardApplies(cfg, limit, s, dialect) || uncountedReason(cfg, limit, s, dialect) != "" || sess.Tx() != db.TxNone ||
		sess.DB().Single() || sess.AutocommitOff() {
		return false
	}
	for _, t := range sqltext.Tokenize(s.SQL, dialect) {
		if t.Kind != sqltext.Whitespace && t.Kind != sqltext.Comment {
			return !strings.EqualFold(t.Text, "EXPLAIN") && !strings.EqualFold(t.Text, "ANALYZE")
		}
	}
	return true
}

// guardApplies reports whether the change limit counts what a statement
// changes on the connection, but for the session's state.
func guardApplies(cfg db.Config, limit int, s safety.Statement, dialect sqltext.Dialect) bool {
	return limitCounts(cfg, limit) && changesRows(s, dialect)
}

// limitCounts reports whether the change limit counts changes on the
// connection.
func limitCounts(cfg db.Config, limit int) bool {
	return limit > 0 && (cfg.Env == db.Staging || cfg.Env == db.Production) && cfg.Engine.Transactions()
}

// warnUncounted makes a batch whose rows the change limit cannot count
// ask first where the limit would count them (uncountedReason).
func (q *Tab) warnUncounted(v *safety.Verdict, stmts []safety.Statement) {
	cfg := q.Conn.Config
	limit := q.a.Settings().ChangeLimit
	for _, s := range stmts {
		if why := uncountedReason(cfg, limit, s, q.Editor.Dialect); why != "" {
			v.Confirm = true
			v.Reasons = append(v.Reasons, why)
		}
	}
}

// uncountedReason says why the change limit cannot count the rows of a
// statement it would count, "" when it can or would not: a T-SQL batch
// that makes several changes, whose one count does not tell them apart,
// and one that changes rows and begins or ends its own transaction, which
// the count's would end inside it, the rows committed.
func uncountedReason(cfg db.Config, limit int, s safety.Statement, dialect sqltext.Dialect) string {
	switch {
	case limitCounts(cfg, limit) && safety.MakesSeveralChanges(cfg.Engine, s):
		return fmt.Sprintf("This batch makes several changes: their rows cannot be counted against the %d a change makes "+
			"without asking (Settings) before they run.", limit)
	case guardApplies(cfg, limit, s, dialect) && safety.ControlsOwnTransaction(cfg.Engine, s):
		return fmt.Sprintf("The batch begins or ends its own transaction, so the rows it changes are committed "+
			"before they are counted against the %d a change makes without asking (Settings).", limit)
	}
	return ""
}

// changesRows reports whether a statement changes rows already there:
// an UPDATE, a DELETE, a MERGE, a REPLACE or an upsert.
func changesRows(s safety.Statement, dialect sqltext.Dialect) bool {
	switch strings.ToUpper(s.Analysis.Verb) {
	case "UPDATE", "DELETE", "MERGE", "REPLACE":
		return true
	case "INSERT":
		return sqltext.Upserts(s.SQL, dialect)
	}
	return false
}

// beginGuard opens the guard's transaction, nil when the statement's table
// keeps none, as a MySQL MyISAM table: its changes cannot wait. known is
// what the run has learned of MySQL tables (mysqlTransactional).
func (q *Tab) beginGuard(ctx context.Context, sess *db.Session, s safety.Statement, table sqltext.TableRef, limit int, database string, known map[[2]string]bool) (*changeGuard, error) {
	cfg := q.Conn.Config
	if r, ok := db.SQL(cfg.Engine); ok && r.RollbackMayKeepChanges() && table.Name != "" {
		record := func(sql, params string, took time.Duration, err error) {
			q.recordGuardRead(&cfg, database, purposeGuardEngine, sql, params, took, err)
		}
		switch keeps, err := mysqlTransactional(ctx, sess, table, known, record); {
		case err != nil:
			return nil, err
		case !keeps:
			return nil, nil
		}
	}
	err := sess.Begin(ctx)
	q.a.Record(&cfg, audit.Event{Kind: audit.KindStatement, Database: database, Statement: beginStatement(cfg.Engine),
		Purpose: "to count the rows the change makes before it commits", Rows: -1, Err: err})
	if err != nil {
		return nil, err
	}
	return &changeGuard{q: q, sess: sess, s: s, limit: limit, database: database}, nil
}

// mysqlTransactionalSQL reads whether the engine of the table named by
// its two parameters, schema (empty for the session's) and name, keeps
// transactions.
const mysqlTransactionalSQL = `SELECT e.TRANSACTIONS FROM information_schema.TABLES t
JOIN information_schema.ENGINES e ON e.ENGINE = t.ENGINE
WHERE t.TABLE_SCHEMA = COALESCE(NULLIF(?, ''), DATABASE()) AND t.TABLE_NAME = ?`

// mysqlTransactional reports whether a MySQL table's engine keeps
// transactions; true when it cannot be told. Its error is the session's
// refusal after its connection was made again (db.ErrSessionReset), which
// the statement it was asked for must not run past. known keeps the
// answers the server gave, by schema and name, and answers from them;
// record audits the read sent, with its error.
func mysqlTransactional(ctx context.Context, sess *db.Session, table sqltext.TableRef, known map[[2]string]bool,
	record func(sql, params string, took time.Duration, err error)) (bool, error) {
	key := [2]string{table.Schema, table.Name}
	if keeps, ok := known[key]; ok {
		return keeps, nil
	}
	start := time.Now()
	params := fmt.Sprintf("schema %q, table %q", table.Schema, table.Name)
	cursor, err := sess.Query(ctx, mysqlTransactionalSQL, table.Schema, table.Name)
	if errors.Is(err, db.ErrSessionReset) {
		// Refused before it was sent: nothing to audit.
		return false, err
	}
	if err != nil {
		record(mysqlTransactionalSQL, params, time.Since(start), err)
		return true, nil
	}
	defer cursor.Close()
	rows, err := cursor.Fetch(1)
	record(mysqlTransactionalSQL, params, time.Since(start), err)
	if err != nil || len(rows) == 0 {
		return true, nil
	}
	keeps := !strings.EqualFold(db.Display(rows[0][0]), "NO")
	known[key] = keeps
	return keeps, nil
}

// finish ends the guard's transaction once the statement ran, n rows
// changed or err: past the limit, the user is asked, and it commits only
// if they agree. ctx is the run's, which a stop ends; the statement's
// timeout no longer runs.
func (g *changeGuard) finish(ctx context.Context, n int64, err error) error {
	switch {
	case err != nil:
		return errors.Join(err, g.end(ctx, false, n))
	case n > int64(g.limit) && !g.q.askCommit(ctx, g.s, n, g.limit):
		why := fmt.Errorf("%w: it %s %d rows, more than the %d a change makes without asking", errDeclined, changedWord(g.q.Conn.Config.Engine), n, g.limit)
		if ctx.Err() != nil {
			why = fmt.Errorf("%w: the run was stopped while asking", errDeclined)
		}
		if rerr := g.end(ctx, false, n); rerr != nil {
			return rerr
		}
		return fmt.Errorf("%w; rolled back", why)
	}
	return g.end(ctx, true, n)
}

// end commits or rolls back the guard's transaction, even when the run
// was stopped: the session must not stay in a transaction it did not ask
// for. A MySQL table that keeps no transactions, as a trigger's, keeps
// its rows changed, which a rollback says.
func (g *changeGuard) end(ctx context.Context, commit bool, n int64) error {
	cfg := g.q.Conn.Config
	ectx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if commit {
		err := g.sess.Commit(ectx)
		g.q.a.RecordRun(cfg, audit.KindStatement, g.database, "COMMIT", -1, 0, err)
		return err
	}
	err := g.sess.Rollback(ectx)
	g.q.a.RecordRun(cfg, audit.KindStatement, g.database, "ROLLBACK", -1, 0, err)
	if err != nil {
		return fmt.Errorf("could not roll back: %w", err)
	}
	record := func(sql string, took time.Duration, err error) {
		g.q.recordGuardRead(&cfg, g.database, purposeGuardKeptChanges, sql, "", took, err)
	}
	if r, ok := db.SQL(cfg.Engine); ok && r.RollbackMayKeepChanges() && mysqlKeptChanges(ectx, g.sess, record) {
		return fmt.Errorf("could not roll back all of it: a table it changed keeps no transactions, as MyISAM, and keeps its changes of the %d rows", n)
	}
	return nil
}

// mysqlKeptChanges reports whether MySQL warned that a rollback left
// changes to a table without transactions (warning 1196); record audits
// the read sent, with its error.
func mysqlKeptChanges(ctx context.Context, sess *db.Session, record func(sql string, took time.Duration, err error)) bool {
	const sql = "SHOW WARNINGS"
	start := time.Now()
	cursor, err := sess.Query(ctx, sql)
	if err != nil {
		record(sql, time.Since(start), err)
		return false
	}
	defer cursor.Close()
	rows, err := cursor.Fetch(100)
	record(sql, time.Since(start), err)
	return slices.ContainsFunc(rows, func(r []any) bool { return len(r) > 1 && db.Display(r[1]) == "1196" })
}

// changedWord is how an engine counts the rows a change makes: MySQL's
// the rows it matched, changed or not.
func changedWord(e db.Engine) string {
	if r, ok := db.SQL(e); ok {
		return r.RowCountWord()
	}
	return "changed"
}

// beginStatement is what a session's Begin sends.
func beginStatement(e db.Engine) string {
	if r, ok := db.SQL(e); ok {
		return r.BeginStatement()
	}
	return "BEGIN"
}

// askCommit asks whether a change of more rows than the limit commits.
// A run stopped while asking closes the question, which then answers no.
func (q *Tab) askCommit(ctx context.Context, s safety.Statement, n int64, limit int) bool {
	cfg := q.Conn.Config
	answer := make(chan bool, 1)
	asked := make(chan *widgets.ConfirmRequest, 1)
	q.a.Post(func() {
		q.uncommitted = n
		v := safety.Verdict{Confirm: true, Reasons: []string{fmt.Sprintf(
			"It %s %d rows, more than the %d a change makes without asking (Settings). Not committed yet: Cancel rolls it back.",
			changedWord(cfg.Engine), n, limit)}}
		r := q.a.AskConfirm(q.Conn, v, fmt.Sprintf("Commit %d changed rows on %s?", n, cfg.Name), "Commit", s.SQL, func() { answer <- true })
		r.OnCancel = func() { answer <- false }
		asked <- r
	})
	defer q.a.Post(func() { q.uncommitted = 0 })
	select {
	case ok := <-answer:
		return ok
	case <-ctx.Done():
		q.a.Post(func() {
			select {
			case r := <-asked:
				r.Open, r.Answered = false, true
			default:
			}
		})
		return false
	}
}

// target is the range the editor's menu acts on: the selection, else the
// statement at the caret.
func (q *Tab) target() (int, int, bool) {
	if start, end := q.Editor.Selection(); start != end {
		return start, end, true
	}
	return q.currentStatement()
}

// changeCase upper- or lower-cases the selection, or the statement at
// the caret.
func (q *Tab) changeCase(upper bool) {
	if start, end, ok := q.target(); ok {
		q.Editor.SetText(sqltext.ChangeCase(q.Editor.Text(), start, end, q.Editor.Dialect, upper))
		q.Editor.Select(start, end)
	}
}

// toggleComment comments out, or in, the lines of the selection or the
// caret.
func (q *Tab) toggleComment() {
	s, e := q.Editor.Selection()
	text, from, to := sqltext.ToggleComment(q.Editor.Text(), s, e)
	q.Editor.SetText(text)
	q.Editor.Select(from, to)
}

// editorMenu is the editor's context menu: running, editing, formatting.
func (q *Tab) editorMenu(m *ui.Menu) {
	m.Submenu("Run", func(m *ui.Menu) {
		if keymap.Item(m.Item("Run Statement"), keymap.Run).Chosen() {
			q.Run(RunStatement)
		}
		if keymap.Item(m.Item("Run in New Tab"), keymap.RunInNewTab).Chosen() {
			q.Run(RunNewTab)
		}
		if keymap.Item(m.Item("Run Script"), keymap.RunScript).Chosen() {
			q.Run(RunScript)
		}
		if keymap.Item(m.Item("Explain Plan"), keymap.Explain).Chosen() {
			q.Run(RunExplain)
		}
		if keymap.Item(m.Item("Explain Analyze"), keymap.ExplainAnalyze).Chosen() {
			q.Run(RunExplainAnalyze)
		}
		if keymap.Item(m.Item("Preview Changes"), keymap.PreviewChanges).Chosen() {
			q.Run(RunPreview)
		}
		m.Separator()
		if m.Item("Export from Query…").Chosen() {
			q.exportFromQuery()
		}
	})
	m.Separator()
	if keymap.Item(m.Item("Find…"), keymap.Find).Chosen() {
		q.Editor.State.Run(code.Find)
	}
	if keymap.Item(m.Item("Replace…"), keymap.Replace).Chosen() {
		q.Editor.State.Run(code.FindReplace)
	}
	if keymap.Item(m.Item("Go to Statement…"), keymap.GoToStatement).Chosen() {
		q.openOutline()
	}
	if keymap.Item(m.Item("Go to Definition"), keymap.GoToDefinition).Chosen() {
		q.goToDefinition()
	}
	if keymap.Item(m.Item("Find Usages"), keymap.FindUsages).Chosen() {
		q.findUsages()
	}
	if keymap.Item(m.Item("Rename in File…"), keymap.Rename).Chosen() {
		q.askRename()
	}
	m.Separator()
	if keymap.Item(m.Item("Save As…"), keymap.SaveAs).Chosen() {
		q.a.SaveSQLFile(q, true)
	}
	m.Submenu("Format", func(m *ui.Menu) {
		if keymap.Item(m.Item("Format SQL"), keymap.Format).Chosen() {
			q.format()
		}
		_, _, ok := q.target()
		if m.Item("To Upper Case").Disabled(!ok).Chosen() {
			q.changeCase(true)
		}
		if m.Item("To Lower Case").Disabled(!ok).Chosen() {
			q.changeCase(false)
		}
		if m.Item("Toggle Comment").Chosen() {
			q.toggleComment()
		}
	})
	start, end, ok := q.target()
	if m.Item("Copy Statement").Disabled(!ok).Chosen() {
		q.a.WriteClipboard(q.Editor.Text()[start:end])
	}
	if m.Item("Save as Snippet…").Disabled(!ok).Chosen() {
		q.a.AskSnippet(q)
	}
}

// lendSession lends the editor's session to an export of its statement,
// for it to see the editor's schema, temporary tables and transaction:
// once nothing runs there and no result reads rows from it. Without a
// session yet, the export opens its own, which knows as much.
func (q *Tab) lendSession() (sess *db.Session, done func(), why string) {
	if why = q.cursorOpen(); why == "" {
		why = q.sessionBusy(nil)
	}
	if sess = q.sess; why != "" || sess == nil {
		return nil, nil, why
	}
	q.exports++
	return sess, func() {
		own, inside := dataview.SessionTx(sess)
		q.a.Post(func() {
			q.exports--
			if !q.closed {
				q.setTx(own, inside)
			}
		})
	}, ""
}

// exportFromQuery exports the rows of the statement at the caret, or the
// one selected, without showing them first; its parameters are asked as
// a run asks them.
func (q *Tab) exportFromQuery() {
	if q.refuseAnotherConnection() {
		return
	}
	stmts, _ := q.statements(RunStatement)
	if len(stmts) != 1 {
		q.a.ShowError("Which statement?", "Put the caret in one statement, or select only one, to export its rows.")
		return
	}
	stmt := stmts[0]
	q.withParams(stmts, func(values map[string]params.Input) {
		sql, args, _, err := params.Bind(stmt, q.Conn.Config.Engine, q.Editor.Dialect, values)
		if err != nil {
			q.a.ShowReport(widgets.ErrorReportOf("Could not bind the parameters", err))
			return
		}
		dataview.OpenExport(q.a, dataview.ExportSource{Conn: q.Conn, Database: q.Database, Name: "query", SQL: sql, Args: args, OnSession: q.lendSession})
	})
}
