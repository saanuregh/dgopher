package query

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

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

// toggleResults hides the results down to their bar, or shows them; the
// keys go back to the editor from results going out of sight.
func (q *Tab) toggleResults() {
	l := q.a.Layout()
	if l.Results.Peek() == widgets.ResultsHidden {
		l.Results.Set(widgets.ResultsShown)
		return
	}
	l.Results.Set(widgets.ResultsHidden)
	if !q.Editor.HasFocus() {
		q.a.RequestFocus(host.FocusEditor)
	}
}

// showResults shows the results hidden, as they were before; maximized,
// they stay so.
func (q *Tab) showResults() {
	if l := q.a.Layout(); l.Results.Peek() == widgets.ResultsHidden {
		l.Results.Set(widgets.ResultsShown)
	}
}

// hideResultsAction is the icon and title of what hides the results, or
// shows them hidden; maximizeResultsAction of what maximizes them, or
// restores them maximized.
func hideResultsAction(state widgets.ResultsState) (*ui.SVG, string) {
	if state == widgets.ResultsHidden {
		return widgets.IconPanelOpen, "Show Results"
	}
	return widgets.IconPanelClose, "Hide Results"
}

func maximizeResultsAction(state widgets.ResultsState) (*ui.SVG, string) {
	if state == widgets.ResultsMaximized {
		return widgets.IconMinimize, "Restore Results"
	}
	return widgets.IconMaximize, "Maximize Results"
}

// maximizeResults has the results fill the tab instead of the editor, or
// gives the editor its place back.
func (q *Tab) maximizeResults() {
	l := q.a.Layout()
	if l.Results.Peek() == widgets.ResultsMaximized {
		l.Results.Set(widgets.ResultsShown)
		return
	}
	l.Results.Set(widgets.ResultsMaximized)
	if q.Editor.HasFocus() && q.current() != nil {
		q.a.RequestFocus(host.FocusResults)
	}
}

// autocommitBar says that MySQL's autocommit is off with no transaction
// open: nothing waits to be committed yet, so it offers nothing to end.
func (q *Tab) autocommitBar() {
	widgets.AppearBar(ui.Row().Key("autocommit-bar").Style(s.Padding(widgets.PadBarY, widgets.PadBarX), s.Gap(widgets.Space(widgets.SpaceMD)), s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0))).Children(func() {
		ui.Icon(widgets.IconClock).Style(s.TextColor(widgets.MutedColor()), s.FontSize(widgets.IconMedium))
		ui.Text("Autocommit is off: the next statement that reads or writes a table begins a transaction.").Style(s.Grow(1), s.Shrink(1))
	})
}

type shownResultKey struct {
	r       *result
	waiting bool
}

func (q *Tab) resultsView(a Host) {
	c := ui.Current()
	l := a.Layout()
	hidden := func() bool { return l.Results.Get() == widgets.ResultsHidden }
	stale := func() bool {
		q.trackResults()
		return q.stale != nil
	}
	staleLasted := widgets.Lasted(func() time.Time {
		q.trackResults()
		q.trackRun()
		if q.stale != nil && q.Running {
			return q.StartedAt
		}
		return time.Time{}
	})
	// The old results fade once the run has lasted: a quick run swaps
	// them without a flicker.
	panel := ui.Column().Disabled(stale).Style(
		s.Dynamic(func() s.Attr {
			if hidden() {
				return s.Attr{}
			}
			return s.Of(s.Width(s.Fill), s.Height(s.Fill))
		}),
		ui.LiveOpacity(func() float32 {
			if stale() && staleLasted.Get() {
				return 0.55
			}
			return 1
		}),
	).Draw(func(_ *ui.Painter, r ui.Rect) {
		q.dockW = r.W
		narrow := r.W > 0 && r.W < mergedStripWidth
		if narrow != q.dockNarrow.Peek() {
			c.Post(func() { q.dockNarrow.Set(narrow) })
		}
	})
	panel.Children(func() {
		ui.Show(func() bool { return !q.stripMerged() }, func() {
			ui.Row().Style(s.Padding(widgets.PadToolbarY, widgets.PadToolbarX), s.Gap(widgets.Space(widgets.SpaceXS)), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceXXS)), s.Grow(1), s.Shrink(1), s.Overflow(s.ClipX)).Children(func() {
					ui.Dynamic(func() {
						q.trackResults()
						results, idx := q.shownResults()
						q.resultTabs(results, idx)
						q.outputTab(results, idx, false)
					})
				})
				// Every result by name, those the row has no room for too.
				ui.Show(func() bool {
					q.trackResults()
					results, _ := q.shownResults()
					return len(results) > 1
				}, func() {
					widgets.IconButton(widgets.IconDropdown, "All Results").Key("all-results").
						Tooltip(func() string {
							keymap.Version()
							return keymap.Hint("Every result, by name", keymap.NextResult)
						}).Menu(q.resultsMenu)
				})
				q.dockButtons()
			})
		})
		ui.Show(func() bool { return !hidden() }, func() {
			// What a run brought comes up out of a faint copy, so that a run
			// whose rows look as before still shows it ran; choosing another
			// result shows it at once.
			runAnim := ui.NewAnimated(1, runShown)
			ui.Watch(func() uint64 {
				q.trackResults()
				return q.runsShown
			}, func(n, _ uint64) {
				if q.runsFaded != n {
					q.runsFaded = n
					runAnim.Jump(runFaint)
					runAnim.Set(1)
				}
			})
			body := ui.Column().Style(s.Grow(1), ui.LiveOpacity(runAnim))
			body.Children(func() {
				// Nothing to show yet while waiting: where the rows will be.
				ui.DynamicOn(func() shownResultKey {
					q.trackResults()
					q.trackRun()
					results, idx := q.shownResults()
					r := resultAt(results, idx)
					waiting := len(results) == 0 && q.Running && q.runReads
					return shownResultKey{r: r, waiting: waiting}
				}, func(k shownResultKey) {
					q.showResult(k.r, k.waiting, false, func() { q.messagesView() })
				})
			})
		})
	})
}

// showResult shows r, the result in front: its error, its plan or its
// rows; with none, a skeleton while waiting for a run's rows, or else
// what none shows. In a cell (inCell) each is as tall as it needs, where
// the dock's fill the dock.
func (q *Tab) showResult(r *result, waiting, inCell bool, none func()) {
	sized := func(height float32, show func()) {
		if inCell {
			ui.Column().Style(s.Height(height)).Children(show)
			return
		}
		show()
	}
	switch {
	case r == nil && waiting:
		sized(120, func() { widgets.Skeleton(q.StartedAt) })
	case r == nil:
		none()
	case r.view == nil:
		q.errorPanel(r)
	case r.plan != nil:
		sized(360, func() { q.planView(r) })
	default:
		if inCell {
			c := ui.Current()
			ui.Column().Style(s.Height(func() float32 { return q.resultHeight(c, r) })).Children(func() { r.view.View() })
			return
		}
		r.view.View()
	}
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
	q.trackNB()
	q.trackResults()
	if q.nb != nil || q.a.Layout().Results.Get() == widgets.ResultsHidden || q.dockNarrow.Get() {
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
func (q *Tab) resultTabs(results []*result, idx int) {
	names := resultNames(results)
	for i, r := range results {
		if !r.rowsMode && r.err == "" {
			continue
		}
		i, r := i, r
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
		p := widgets.IconPill(pin, label, idx == i).Label(named).Tooltip(resultTip(r))
		p.OnClick(func() {
			q.resultIdx = i
			q.bumpResults()
			q.showResults()
		})
		p.ContextMenu(func(m *ui.Menu) {
			q.resultMenuItems(m, r)
		})
	}
}

func (q *Tab) resultMenuItems(m *ui.Menu, r *result) {
	title := "Pin"
	if r.pinned {
		title = "Unpin"
	}
	m.Item(title).OnClick(func() {
		r.pinned = !r.pinned
		q.bumpResults()
	})
	why := cmp.Or(
		widgets.When(q.Running, "Wait for the query to finish"),
		widgets.When(r.view != nil && r.view.Applying(), "Wait for pending edits to finish"),
		widgets.When(r.view != nil && r.view.Counting(), "Wait for the result read to finish"),
	)
	widgets.MenuItem(m.Item("Close Result"), why).OnClick(func() {
		q.requestCloseResult(r)
	})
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
	q.bumpResults()
	q.showResults()
}

// resultsMenu lists every result by name, and the Output, to bring in
// front: those the row of tabs has no room for are reached here. Then
// what a tab's own menu offers of the one in front.
func (q *Tab) resultsMenu(m *ui.Menu) {
	names := resultNames(q.results)
	for _, i := range resultTabIndexes(q.results) {
		i := i
		name := "Output"
		if i < len(q.results) {
			name = names[i]
			if q.results[i].err != "" && q.results[i].view == nil {
				name = "Error: " + widgets.OneLine(q.results[i].sql, 40)
			}
		}
		on := i == q.resultIdx || i == len(q.results) && q.current() == nil
		m.Item(name).Radio(on).OnClick(func() {
			q.resultIdx = i
			q.bumpResults()
			q.showResults()
		})
	}
	r := q.current()
	if r == nil {
		return
	}
	m.Separator()
	q.resultMenuItems(m, r)
}

// outputTab is the Output's tab, after the results': one more view of
// the same pane, as they are. Beside one result in its grid's toolbar it
// is its icon alone, where a label would take the tools' room.
func (q *Tab) outputTab(results []*result, idx int, compact bool) {
	on := idx >= len(results) || resultAt(results, idx) == nil
	tip := "What ran, and what it did: every statement's outcome and the server's messages"
	var tab ui.Element
	if compact {
		tab = widgets.ToggleIconButton(widgets.IconTerminal, "Output", on).Key("output").Tooltip(tip)
	} else {
		tab = widgets.Pill("Output", on).Key("output").Tooltip(tip)
	}
	tab.OnClick(func() {
		q.resultIdx = len(q.results)
		q.bumpResults()
		q.showResults()
	})
}

// dockButtons draws the dock's buttons: the results maximized over the
// editor or hidden under it.
func (q *Tab) dockButtons() {
	l := q.a.Layout()
	ui.DynamicOn(l.Results.Get, func(state widgets.ResultsState) {
		if state != widgets.ResultsHidden {
			icon, label := maximizeResultsAction(state)
			widgets.IconButton(icon, label).Tooltip(func() string {
				keymap.Version()
				return keymap.Hint(label, keymap.MaximizeResults)
			}).OnClick(q.maximizeResults)
		}
		icon, label := hideResultsAction(state)
		widgets.IconButton(icon, label).Tooltip(func() string {
			keymap.Version()
			return keymap.Hint(label, keymap.ToggleResults)
		}).OnClick(q.toggleResults)
	})
}

// toolbarTabs starts a result's toolbar with its tab, while it is the one
// result (stripMerged).
func (q *Tab) toolbarTabs() {
	ui.Show(q.stripMerged, func() {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceXXS)), s.NoShrink(true), s.PaddingStart(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
			ui.Dynamic(func() {
				q.trackResults()
				results, idx := q.shownResults()
				q.resultTabs(results, idx)
				q.outputTab(results, idx, true)
			})
		})
	})
}

// toolbarDock ends it with the dock's buttons.
func (q *Tab) toolbarDock() {
	ui.Show(q.stripMerged, func() {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceXS)), s.NoShrink(true), s.PaddingEnd(widgets.Space(widgets.SpaceSM))).Children(func() {
			// Apart from the grid's own: these are the dock's.
			ui.Divider().Style(s.Margin(0, 4, 0, 0))
			q.dockButtons()
		})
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

// closeResult drops a result, closing its cursor.
func (q *Tab) closeResult(r *result) {
	i := slices.Index(q.results, r)
	if i < 0 {
		return
	}
	q.results = slices.Delete(q.results, i, i+1)
	if r.view != nil {
		host.Go(q.a.Post, q.a.ShowReport, r.view.Release())
	}
	if q.resultIdx > i || q.resultIdx >= len(q.results) {
		q.resultIdx = max(0, q.resultIdx-1)
	}
	q.bumpResults()
}
