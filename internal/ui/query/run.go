package query

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/params"
	"dgopher/internal/project"
	"dgopher/internal/safety"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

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
// the statement is not a read that safety.CheckRead lets run unasked.
func (q *Tab) analyzeRefusal() string {
	e := q.Conn.Config.Engine
	if _, ok := db.Explain(e, "", true); !ok {
		return e.Label() + " explains a statement without running it: Explain shows its plan."
	}
	stmts, _ := q.statements(RunStatement)
	if len(stmts) != 1 {
		return "Put the caret in one statement, or select it, to explain it."
	}
	return q.analyzeStatementRefusal(stmts[0])
}

// analyzeStatementRefusal says why stmt's plan cannot be measured by
// running it, "" when it can: stmt is not a read that safety.CheckRead
// lets run unasked.
func (q *Tab) analyzeStatementRefusal(stmt string) string {
	err := safety.CheckRead(&q.Conn.Config, stmt)
	if err == nil {
		return ""
	}
	var r *safety.ReadRefusal
	if errors.As(err, &r) && r.Kind == safety.PolicyBlocks {
		return r.Verdict.Blocked
	}
	return "Explain Analyze runs the statement: only one that reads is explained so."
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
	if q.closed {
		return
	}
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
			if q.closed {
				return
			}
			if cl != nil {
				if q.nb == nil || q.nb.index(cl) < 0 {
					return // the cell, or the notebook view, went meanwhile
				}
				q.nb.focusCell(cl)
			}
			q.chartRun = chart
			q.Run(mode)
			q.chartRun = false
		})
		return
	}
	if nb := q.nb; nb != nil {
		nb.focusCell(cl)
		nb.bindCell(cl)
		nb.running, nb.startedAt = cl, time.Now()
		nb.bump()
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
		q.runBound(stmts, starts, values, skip, explain, mode)
	})
}

// withParams runs then with the values of the statements' parameters:
// those kept for the connection, and the others asked in the parameter
// form, then kept for the next run; with none, it runs then(nil) at once.
func (q *Tab) withParams(stmts []string, then func(map[string]params.Input)) {
	if q.closed {
		return
	}
	keys := params.Keys(stmts, q.Editor.Dialect)
	if len(keys) == 0 {
		then(nil)
		return
	}
	q.keepParamEdits()
	id := q.connID()
	kept := dataview.ParamValues(q.Conn.Project, id)
	values := map[string]params.Input{}
	f := &paramForm{open: ui.NewSignal(true)}
	for _, k := range keys {
		if kept[k].IsSet() {
			values[k] = kept[k]
		} else {
			f.fields = append(f.fields, paramField{
				key:   k,
				value: ui.NewSignal(""),
				kind:  ui.NewSignal(max(slices.Index(params.Kinds, kept[k].Kind), 0)),
			})
		}
	}
	if len(f.fields) == 0 {
		then(values)
		return
	}
	f.run = func(given map[string]params.Input) {
		if q.closed {
			return
		}
		for k, in := range given {
			q.keepParam(id, k, in)
			values[k] = in
		}
		then(values)
	}
	q.a.QueryDialogs().params.set(f)
}

// keepParam keeps a parameter's value for a connection's editors.
func (q *Tab) keepParam(connID, key string, in params.Input) {
	if err := dataview.SaveParamValue(q.Conn.Project, connID, key, in); err != nil {
		q.a.ShowReport(widgets.ErrorReportOf("Could not keep the parameter's value", err))
		return
	}
	bumpKeptParams()
}

// runBound reviews statements whose parameters have their values, then
// runs them. The policy reads them as they will run: a ${var} that holds
// a DELETE is a DELETE. explain is Explain's run, whose rows are a plan,
// nil for another run.
func (q *Tab) runBound(stmts []string, starts []int, values map[string]params.Input, skip int, explain *db.ExplainRun, mode RunMode) {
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
	// Explain Analyze runs the statement without manual-commit wrapping or
	// production write confirmation, so re-check the bound statement after
	// ${var} substitution before it reaches review or execution.
	if mode == RunExplainAnalyze {
		why := "Put the caret in one statement, or select it, to explain it."
		blockedSQL := ""
		if len(sqls) == 1 && skip <= len(sqls[0]) {
			blockedSQL = sqls[0]
			why = q.analyzeStatementRefusal(sqls[0][skip:])
		}
		if why != "" {
			q.note(why, blockedSQL, true)
			if blockedSQL != "" {
				q.a.RecordBlocked(q.Conn, why, blockedSQL)
			}
			q.cellSkipped()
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
	if explain == nil && q.scan.check(reviewed, func() { q.runReviewed(v, reviewed, run, starts, explain, prev) }) {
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

// rerun runs a result's statement again, for a refresh of a statement
// that writes: always once confirmed, as DBeaver does, since it writes
// again.
func (q *Tab) rerun(res *result) {
	if res == nil || q.closed || q.Running || q.refuseWhileSizing() || q.refuseWhileResultsWork() || q.refuseAnotherConnection() {
		return
	}
	q.extensionsAsked = false
	q.chartSkipped()
	var cl *cell
	if nb := q.nb; nb != nil {
		cl = nb.cellOf(res)
		if cl == nil {
			return
		}
		nb.queue, nb.allStartedAt = nil, time.Time{}
		nb.focusCell(cl)
		nb.bindCell(cl)
	}
	q.settlePending(q.replaced(RunStatement), func() {
		if q.closed || q.Running || q.refuseWhileSizing() || q.refuseWhileResultsWork() || q.refuseAnotherConnection() {
			return
		}
		if cl == nil && q.nb != nil || !q.resumeCell(cl) {
			return
		}
		s := res.stmt
		s.Start = -1 // the editor's text may have moved since the run
		stmts := []safety.Statement{s}
		v, ok := q.review(stmts)
		if !ok {
			if q.nb != nil && q.nb.running == cl {
				q.nb.running = nil
			}
			return
		}
		v.Confirm = true
		v.Reasons = append(v.Reasons, "Refreshing runs the statement again: "+verbLabel(s.Analysis.Verb)+" changes the database again.")
		q.newTab = false
		q.runReviewed(v, stmts, stmts, []int{-1}, nil, nil)
	})
}
