package query

import (
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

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
		q.nb.keys(c)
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
			*a.FocusWant() = host.FocusResults
		} else {
			if l.Results == widgets.ResultsMaximized {
				l.Results = widgets.ResultsShown
			}
			*a.FocusWant() = host.FocusEditor
		}
	}
	if *a.FocusWant() == host.FocusEditor && a.KeysTo(q) {
		q.Editor.WantFocus = true
		*a.FocusWant() = host.FocusNone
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
			if !q.InTx() && q.AutocommitOff && q.Session() != nil {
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
				if q.snippet != nil && !q.snippet.track(q.Editor) {
					q.snippet = nil
				}
				q.ac.keys(c)
				q.problemBar(c)
				q.vimBar(c)
			})
		}
		l := a.Layout()
		switch {
		case q.nb != nil:
			q.nb.view(c)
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
