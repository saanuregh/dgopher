package query

import (
	"slices"
	"strings"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// View builds the tab.
func (q *Tab) View() {
	c := ui.Current()
	a := q.a

	ui.Watch(q.fileVer.Get, func(_, _ uint64) {
		if !q.closed {
			q.watchFile()
		}
	})

	host.OnSettingsChange(a, &q.syncedSettings, func() {
		if !q.closed {
			q.SyncSettings()
		}
	})

	// A screen reader hears a run end, as a sighted user sees its result.
	ui.Watch(func() bool {
		q.trackRun()
		return q.Running
	}, func(running, prev bool) {
		if prev && !running && len(q.messages) > 0 {
			c.Announce(q.messages[len(q.messages)-1].text)
		}
	})

	q.wireShortcuts()

	host.OnFocusTarget(a, host.FocusEditor, func() bool {
		if !a.KeysTo(q) {
			return false
		}
		q.Editor.Focus()
		return true
	})

	// What is typed goes to the file once typing stops for a second.
	var cancelSave func()
	stopSave := func() {
		if cancelSave != nil {
			cancelSave()
			cancelSave = nil
		}
	}
	ui.OnCleanup(stopSave)
	ui.Watch(func() [2]uint64 {
		return [2]uint64{q.fileVer.Get(), q.script.State.Version()}
	}, func(_, _ [2]uint64) {
		stopSave()
		if q.closed || q.Path == "" || q.DiskConflict != "" {
			return
		}
		text := q.FileText()
		if text == q.Saved {
			return
		}
		if text != q.Typed {
			q.Typed, q.typedAt = text, a.Now()
		}
		wait := time.Second - a.Now().Sub(q.typedAt)
		if wait <= 0 {
			q.Flush(false)
			return
		}
		cancelSave = c.After(wait, func() {
			cancelSave = nil
			if !q.closed {
				q.Flush(false)
			}
		})
	})

	q.chatPanel(func() { q.body() })
}

// wireShortcuts registers the editor's keyboard shortcuts for the mounted tab.
func (q *Tab) wireShortcuts() {
	a := q.a
	on := func(id string, fn func()) {
		keymap.OnWhen(id, func() bool { return q.canTakeKeys(id) }, fn)
	}
	onFocused := func(id string, fn func()) {
		keymap.OnWhen(id, func() bool { return q.canTakeKeys(id) && q.Editor.HasFocus() }, fn)
	}

	on(keymap.ToggleNotebook, q.ToggleNotebook)
	// Shortcuts of the editor: by default, those of DataGrip and DBeaver.
	on(keymap.Run, func() { q.Run(RunStatement) })
	on(keymap.RunInNewTab, func() { q.Run(RunNewTab) })
	on(keymap.RunScript, func() { q.Run(RunScript) })
	on(keymap.ToggleResults, q.toggleResults)
	on(keymap.MaximizeResults, q.maximizeResults)
	on(keymap.NextResult, func() { q.stepResult(1) })
	on(keymap.PreviousResult, func() { q.stepResult(-1) })
	on(keymap.GoToError, q.goToLatestError)
	on(keymap.FocusResults, func() {
		// Between the editor and its results, without the pointer, showing
		// the one it goes to.
		l := a.Layout()
		if (q.Editor.HasFocus() || l.Results.Peek() == widgets.ResultsHidden) && q.current() != nil {
			q.showResults()
			a.RequestFocus(host.FocusResults)
		} else {
			if l.Results.Peek() == widgets.ResultsMaximized {
				l.Results.Set(widgets.ResultsShown)
			}
			a.RequestFocus(host.FocusEditor)
		}
	})
	on(keymap.Format, q.format)
	on(keymap.GoToStatement, q.openOutline)
	onFocused(keymap.QuickFix, q.fixProblem)
	onFocused(keymap.GoToDefinition, q.goToDefinition)
	onFocused(keymap.FindUsages, q.findUsages)
	onFocused(keymap.Rename, q.askRename)
	onFocused(keymap.Complete, func() { q.Editor.State.Run(code.ShowCompletions) })
	on(keymap.ExplainAnalyze, func() { q.Run(RunExplainAnalyze) })
	on(keymap.Explain, func() { q.Run(RunExplain) })
	on(keymap.PreviewChanges, func() { q.Run(RunPreview) })
	keymap.OnWhenWith(keymap.CancelQuery, func() bool {
		return (q.Running || q.scan.sizing) && q.canTakeKeys(keymap.CancelQuery)
	}, q.handleCancelQuery)
	on(keymap.Save, q.save)
	on(keymap.SaveAs, func() { a.SaveSQLFile(q, true) })
	on(keymap.Commit, func() { q.endOpenTx(true) })
	on(keymap.Rollback, func() { q.endOpenTx(false) })
}

type headerKey struct {
	id     string
	exists bool
}

type bodyMode struct {
	notebook bool
	results  widgets.ResultsState
}

// body is the editor's bar, the editor and its results.
func (q *Tab) body() {
	a := q.a
	l := a.Layout()
	root := ui.Column().Style(s.Grow(1))
	keymap.OnElementWhen(root, keymap.Apply, func() bool { return q.canTakeKeys(keymap.Save) }, q.save)
	root.Children(func() {
		q.toolbar()
		// The bars come and go, as one while a header is typed: in a
		// column always there, the editor keeps its place, and the focus.
		ui.Column().Children(func() {
			q.Notice(q.Conn.Config.Name)
			ui.Show(func() bool {
				return !q.InTx() && q.AutocommitOff && q.Session() != nil
			}, q.autocommitBar)
			ui.Show(func() bool {
				q.trackFile()
				return q.DiskConflict != ""
			}, q.conflictBar)
			ui.DynamicOn(func() headerKey {
				q.script.State.Version()
				a.TrackConn(q.Conn)
				id, exists := q.namesAnother()
				return headerKey{id: id, exists: exists}
			}, func(k headerKey) {
				if k.id != "" {
					q.headerBar(k.id, k.exists)
				}
			})
			ui.DynamicOn(func() string {
				q.trackNB()
				q.Editor.State.Version()
				return strings.Join(q.textParams(), "\x00")
			}, func(joined string) {
				if joined != "" {
					q.paramsBar(strings.Split(joined, "\x00"))
				}
			})
		})
		editorPane := func() {
			col := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill))
			col.Children(func() {
				q.mountEditor(q.Editor, true)
				q.problemBar()
				q.vimBar()
			})
		}
		ui.DynamicOn(func() bodyMode {
			return bodyMode{notebook: q.Notebook(), results: l.Results.Get()}
		}, func(m bodyMode) {
			switch {
			case m.notebook:
				q.nb.view()
			case m.results == widgets.ResultsHidden:
				ui.Column().Style(s.Grow(1)).Children(editorPane)
				q.resultsView(a)
			case m.results == widgets.ResultsMaximized:
				q.resultsView(a)
			default:
				var inited bool
				ui.Watch(q.editorPercent.Get, func(pct, prev float32) {
					if inited && pct != prev {
						l.EditorPercent.Set(pct) // where the next editor starts
					}
					inited = true
				})
				ui.SplitVerticalPercent(q.editorPercent, editorPane, func() {
					q.resultsView(a)
				}).Style(s.Grow(1))
			}
		})
	})
}

type editorSyncKey struct {
	ver      uint64
	sel      code.Selection
	focused  bool
	conn     uint64
	env      uint64
	settings uint64
	results  uint64
	layout   widgets.ResultsState
	keys     uint64
	path     uint64
}

// mountEditor mounts ed with its drag-drop, completion/problem/vim/highlight
// watches, and flash animation, returning the mounted editor element.
func (q *Tab) mountEditor(ed *editor.Editor, isScript bool) ui.Element {
	c := ui.Current()
	a := q.a
	l := a.Layout()

	// The focus asked while the tab was not in front waits for it
	// to be: taken from beside the one in front, it would bring
	// the tab in front.
	waits := ed.WantFocus && !ui.Untrack(func() bool { return a.KeysTo(q) })
	ed.WantFocus = ed.WantFocus && !waits
	el := ed.View(a.Settings().EditorFont)
	ed.WantFocus = ed.WantFocus || waits
	q.takeName(el, ed)

	// Update Vim status after keystrokes when Vim mode is active.
	el.ObserveInput(func(ui.InputEvent) {
		if ed.Vim != nil {
			c.Post(func() {
				if !q.closed && q.Editor == ed {
					q.syncVim()
				}
			})
		}
	})

	// Follow text, selection, focus, catalog, results, and keymap changes
	// without remaking the editor subtree.
	ui.Watch(func() editorSyncKey {
		k := editorSyncKey{
			ver:      ed.State.Version(),
			sel:      ed.State.Selection(),
			focused:  el.Focused(),
			conn:     a.TrackConn(q.Conn),
			env:      q.envVer.Get(),
			settings: a.TrackSettings(),
			path:     q.ac.pathTickSig().Get(),
		}
		if isScript {
			k.results = q.resultsVer.Get()
			k.layout = l.Results.Get()
			k.keys = keymap.Version()
		}
		return k
	}, func(k, _ editorSyncKey) {
		if q.closed {
			return
		}
		changed := q.syncEditorOptions(ed, isScript, k.focused)
		if q.Editor == ed {
			if q.snippet != nil && !q.snippet.track(ed) {
				q.snippet = nil
			}
			q.ac.sync(c, ed, k.focused)
			q.updateProblem(ed, k.focused)
		}
		if changed {
			ed.Refresh()
		}
	})

	// Fade the highlight where AI chat SQL landed, only while active.
	var cancelFlash func()
	stopFlash := func() {
		if cancelFlash != nil {
			cancelFlash()
			cancelFlash = nil
		}
	}
	ui.OnCleanup(stopFlash)
	var stepFlash func()
	stepFlash = func() {
		cancelFlash = nil
		if q.closed || q.landedIn != ed {
			return
		}
		str, active := q.flash.StrengthAt(c.Now(), c.Preferences().ReduceMotion)
		ed.Landed, ed.LandedStrength = q.landedLines, str
		ed.Refresh()
		if active {
			cancelFlash = c.After(16*time.Millisecond, stepFlash)
		}
	}
	ui.Watch(q.flashVer.Get, func(_, _ uint64) {
		stopFlash()
		if q.landedIn == ed && q.flash.Active() {
			stepFlash()
		}
	})

	return el
}

// syncEditorOptions updates ed's derived options and reports whether any
// painted option changed and needs ed.Refresh().
func (q *Tab) syncEditorOptions(ed *editor.Editor, isScript, focused bool) bool {
	a := q.a
	oldSplit := ed.SplitOptions
	oldCurrent, oldHasCurrent := ed.CurrentLines, ed.HasCurrent
	oldRunTip := ed.RunTip
	oldRunLines := ed.RunLines
	oldShown, oldHasShown := ed.ShownLine, ed.HasShown
	oldProblems := ed.Problems

	ed.SetFontSize(a.Settings().EditorFont)
	ed.SplitOptions = SplitOptions(a.Settings())
	vimChanged := false
	if q.Editor == ed {
		_, _, ok := q.currentStatement()
		ed.HasCurrent = ok && focused
		q.checkProblems()
		vimChanged = q.syncVim()
	} else {
		ed.HasCurrent = false
		if !a.Settings().Vim && ed.Vim != nil {
			ed.Vim = nil
			vimChanged = true
		}
	}
	if isScript {
		ed.Run, ed.RunTip = q.runLine, keymap.Hint("Run the statement", keymap.Run)
		ed.RunLines = q.statementLines()
		ed.HasShown = false
		if r := q.current(); r != nil && a.Layout().Results.Peek() != widgets.ResultsHidden {
			ed.ShownLine, ed.HasShown = q.shownLine(r)
		}
	} else {
		ed.Run = nil
		ed.HasShown = false
	}
	return vimChanged ||
		ed.SplitOptions != oldSplit ||
		ed.HasCurrent != oldHasCurrent ||
		ed.CurrentLines != oldCurrent ||
		ed.RunTip != oldRunTip ||
		!slices.Equal(ed.RunLines, oldRunLines) ||
		ed.HasShown != oldHasShown ||
		ed.ShownLine != oldShown ||
		!slices.Equal(ed.Problems, oldProblems)
}
