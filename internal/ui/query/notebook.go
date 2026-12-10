package query

import (
	"slices"
	"strings"
	"time"

	"dgopher/internal/project"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"
)

// cell is a cell of the notebook view: SQL with its editor, or Markdown.
type cell struct {
	id       int
	markdown bool
	// tag is what follows its marker (cellSource.Tag).
	tag string
	// ed is a SQL cell's editor; md a Markdown cell's text, editing
	// whether it shows as text to edit rather than as it reads.
	ed      *editor.Editor
	md      string
	editing bool
	// hadFocus is whether its editor had the focus in the last frame: a
	// cell the focus comes to takes the keys, not one keeping it as
	// another asks for it.
	hadFocus bool
	// results, resultIdx and messages are what the cell's last run
	// brought, kept here while another cell's are the tab's (bindCell).
	results   []*result
	resultIdx int
	messages  []message
	// count is its last run's number among the notebook's runs, 0
	// before it ran; took how long that run took.
	count int
	took  time.Duration
}

// text is the cell's text, as the file holds it.
func (cl *cell) text() string {
	if cl.markdown {
		return cl.md
	}
	return cl.ed.Text()
}

// notebook is the state of the notebook view.
type notebook struct {
	preamble string
	cells    []*cell
	// focused is the cell the keys act on; bound the cell whose results
	// are the tab's; running the cell of the run going on.
	focused, bound, running *cell
	nextID                  int
	// runs counts the runs, numbering each cell's.
	runs int
	// joined is the text the cells last made, and scriptText the
	// script's as it was then: the script changing otherwise, as the
	// file did on disk, the cells are read from it again.
	joined, scriptText string
	// made are the cells' sources the joined text was made of.
	made []cellSource
	// queue are the cells left to run of Run All, the next once the
	// one running ends.
	queue []*cell
	// startedAt is when the cell running began; fromQueue says the run
	// asked is Run All's next, which leaves the rest to run.
	startedAt time.Time
	fromQueue bool
	// fromRunAll says the last run asked was Run All's.
	fromRunAll bool
	// allStartedAt is when Run All began, zero when none goes on: its end
	// is told once, for every cell; allCells counts the cells it ran, and
	// allFailed says one failed.
	allStartedAt time.Time
	allCells     int
	allFailed    bool
}

// Notebook reports whether the editor shows as a notebook.
func (q *Tab) Notebook() bool { return q.nb != nil }

// ToggleNotebook shows the editor as a notebook of cells, or as one
// script; its text, session and results stay.
func (q *Tab) ToggleNotebook() {
	if q.nb != nil {
		q.closeNotebook()
		return
	}
	if q.Running {
		q.note("The view changes once the run ends.", "", true)
		return
	}
	q.setHeaderView(true)
	nb := &notebook{}
	q.nb = nb
	nb.readAgain(q)
	// The results of the script go with the first cell.
	nb.bound = nb.firstSQL()
	if nb.bound == nil {
		nb.bound = q.addCell(len(nb.cells), false, "")
	}
	q.focusCell(nb.bound)
}

// closeNotebook shows the editor as one script again: the results of the
// cells but the one whose results are the tab's go.
func (q *Tab) closeNotebook() {
	nb := q.nb
	q.syncNotebook()
	var closers []func()
	for _, cl := range nb.cells {
		if cl != nb.bound {
			closers = append(closers, releaseResults(cl.results)...)
		}
	}
	q.nb = nil
	q.Editor = q.script
	q.setHeaderView(false)
	q.Editor.WantFocus = true
	q.closeLater(closers)
}

// setHeaderView has the file's header name the view it shows in, as one
// change undo takes back, the caret staying where it was in the rest.
func (q *Tab) setHeaderView(notebook bool) {
	old := q.script.Text()
	text := project.SetHeaderView(old, notebook)
	if text == old {
		return
	}
	pre := 0
	for pre < len(old) && pre < len(text) && old[pre] == text[pre] {
		pre++
	}
	suf := 0
	for suf < len(old)-pre && suf < len(text)-pre && old[len(old)-1-suf] == text[len(text)-1-suf] {
		suf++
	}
	start, end := q.script.Selection()
	q.script.Replace(pre, len(old)-suf, text[pre:len(text)-suf])
	shift := func(at int) int {
		if at >= len(old)-suf {
			return at + len(text) - len(old)
		}
		return at
	}
	q.script.Select(shift(start), shift(end))
}

// releaseResults lets results go, returning what closes their cursors.
func releaseResults(results []*result) []func() {
	var closers []func()
	for _, r := range results {
		if r.view != nil {
			closers = append(closers, r.view.Release())
		}
	}
	return closers
}

// closeLater closes cursors away from the main thread.
func (q *Tab) closeLater(closers []func()) {
	if len(closers) == 0 {
		return
	}
	go func() {
		defer dataview.RecoverBackground(q.a.Post, q.a.ShowReport, nil)
		for _, close := range closers {
			close()
		}
	}()
}

// readAgain reads the cells from the script's text, keeping the cells
// whose text and kind stayed, with their results.
func (nb *notebook) readAgain(q *Tab) {
	text := q.script.Text()
	pre, sources := parseCells(text, q.script.Dialect, SplitOptions(q.a.Settings()))
	nb.preamble = pre
	old := nb.cells
	nb.cells = nil
	var closers []func()
	for _, src := range sources {
		// The first of the old cells of its kind and text not taken yet:
		// results stay with the SQL they came from, wherever it moved.
		i := slices.IndexFunc(old, func(cl *cell) bool {
			return cl != nil && cl.markdown == src.Markdown && cl.text() == src.Text
		})
		if i < 0 {
			nb.cells = append(nb.cells, q.newCell(src))
			continue
		}
		cl := old[i]
		old[i] = nil
		cl.tag = src.Tag
		nb.cells = append(nb.cells, cl)
	}
	old = slices.DeleteFunc(old, func(cl *cell) bool { return cl == nil })
	for _, cl := range old {
		closers = append(closers, q.dropCell(cl)...) // none of them kept
	}
	if len(nb.cells) == 0 {
		nb.cells = append(nb.cells, q.newCell(cellSource{}))
	}
	if !slices.Contains(nb.cells, nb.focused) {
		nb.focused = nil
		if cl := nb.firstSQL(); cl != nil {
			q.focusCell(cl)
		}
	}
	nb.made = nb.sources()
	nb.joined, nb.scriptText = joinCells(nb.preamble, nb.made), text
	q.closeLater(closers)
}

// dropCell lets a cell go: its results, and the tab's when they are its,
// with those its run going on has yet to bring.
func (q *Tab) dropCell(cl *cell) []func() {
	nb := q.nb
	if nb.running == cl {
		nb.running = nil
	}
	nb.queue = slices.DeleteFunc(nb.queue, func(o *cell) bool { return o == cl })
	if nb.bound == cl {
		q.dropRun()
		closers := releaseResults(q.results)
		q.results, q.resultIdx, q.messages, q.stale = nil, 0, nil, nil
		nb.bound = nil
		return closers
	}
	return releaseResults(cl.results)
}

// newCell makes a cell of a source.
func (q *Tab) newCell(src cellSource) *cell {
	nb := q.nb
	nb.nextID++
	cl := &cell{id: nb.nextID, markdown: src.Markdown, tag: src.Tag}
	if src.Markdown {
		cl.md = src.Text
	} else {
		cl.ed = q.newEditor(src.Text)
	}
	return cl
}

// addCell puts a new cell at i, focused, and returns it.
func (q *Tab) addCell(i int, md bool, text string) *cell {
	nb := q.nb
	cl := q.newCell(cellSource{Markdown: md, Text: text})
	i = max(0, min(i, len(nb.cells)))
	nb.cells = slices.Insert(nb.cells, i, cl)
	q.focusCell(cl)
	if md {
		cl.editing = true
	}
	return cl
}

// firstSQL is the first SQL cell, nil for none.
func (nb *notebook) firstSQL() *cell {
	for _, cl := range nb.cells {
		if !cl.markdown {
			return cl
		}
	}
	return nil
}

// index is a cell's place, -1 for one gone.
func (nb *notebook) index(cl *cell) int { return slices.Index(nb.cells, cl) }

// sources are the cells as the file holds them.
func (nb *notebook) sources() []cellSource {
	out := make([]cellSource, len(nb.cells))
	for i, cl := range nb.cells {
		out[i] = cellSource{Markdown: cl.markdown, Text: cl.text(), Tag: cl.tag}
	}
	return out
}

// syncNotebook keeps the script's text, which is the file's, as the cells
// make it, and the cells as the script's when it changed otherwise.
func (q *Tab) syncNotebook() {
	nb := q.nb
	if q.script.Text() != nb.scriptText {
		nb.readAgain(q)
		return
	}
	// The cells' texts are their editors' own, the same strings while
	// unchanged, which compare at once: the file's text is made again only
	// once a cell changed, not in every frame.
	src := nb.sources()
	if slices.Equal(src, nb.made) {
		return
	}
	nb.made = src
	if joined := joinCells(nb.preamble, src); joined != nb.joined {
		q.script.ChangeTo(joined)
		nb.joined, nb.scriptText = joined, q.script.Text()
	}
}

// focusCell gives a cell the keys: a SQL cell's editor becomes the tab's.
func (q *Tab) focusCell(cl *cell) {
	nb := q.nb
	nb.focused = cl
	if !cl.markdown {
		if q.Editor != cl.ed {
			q.Editor = cl.ed
			q.syncVim()
		}
		cl.ed.WantFocus = true
	}
}

// resumeCell makes cl the running cell again, for a run that goes on
// after waiting, as for a download or a sizing: false when the cell, or
// the notebook view, went meanwhile. A nil cl, of a script, goes on.
func (q *Tab) resumeCell(cl *cell) bool {
	if cl == nil {
		return true
	}
	nb := q.nb
	if nb == nil || nb.index(cl) < 0 {
		return false
	}
	q.focusCell(cl)
	q.bindCell(cl)
	nb.running, nb.startedAt = cl, time.Now()
	return true
}

// bindCell makes a cell's results the tab's, which a run replaces and
// adds to, keeping the cell's that were. Never during a run, whose
// results come to the tab's as it goes.
func (q *Tab) bindCell(cl *cell) {
	nb := q.nb
	if nb == nil || nb.bound == cl || q.Running {
		return
	}
	if b := nb.bound; b != nil {
		b.results, b.resultIdx, b.messages = q.results, q.resultIdx, q.messages
	}
	q.results, q.resultIdx, q.messages, q.stale = cl.results, cl.resultIdx, cl.messages, nil
	cl.results, cl.messages = nil, nil
	nb.bound = cl
}

// cellResults are a cell's results and the one shown.
func (q *Tab) cellResults(cl *cell) ([]*result, int, []message) {
	if q.nb.bound == cl {
		return q.results, q.resultIdx, q.messages
	}
	return cl.results, cl.resultIdx, cl.messages
}

// otherResults are the results of the cells but the one whose results
// are the tab's: none in the script view.
func (q *Tab) otherResults() []*result {
	if q.nb == nil {
		return nil
	}
	var out []*result
	for _, cl := range q.nb.cells {
		if cl != q.nb.bound {
			out = append(out, cl.results...)
		}
	}
	return out
}

// allResults are the tab's results and every cell's.
func (q *Tab) allResults() []*result {
	if q.nb == nil {
		return q.results
	}
	return append(slices.Clone(q.results), q.otherResults()...)
}

// cellOf is the cell a result is of, nil for none.
func (q *Tab) cellOf(r *result) *cell {
	if q.nb == nil {
		return nil
	}
	for _, cl := range q.nb.cells {
		if results, _, _ := q.cellResults(cl); slices.Contains(results, r) {
			return cl
		}
	}
	return nil
}

// runCell runs a SQL cell, all of it, as the tab's run, in place of what
// Run All had left to run.
func (q *Tab) runCell(cl *cell) {
	if cl == nil || cl.markdown || q.Running {
		return
	}
	q.nb.queue = nil
	q.startCell(cl)
}

func (q *Tab) startCell(cl *cell) {
	q.focusCell(cl)
	q.Run(RunScript)
}

// cellSkipped goes on to Run All's next cell after one with nothing to
// run, as a cell of comments alone.
func (q *Tab) cellSkipped() {
	q.chartSkipped()
	if nb := q.nb; nb != nil && nb.running != nil {
		nb.running = nil
		q.runNextCell()
	}
}

// runCells runs cells one after the other, each once the one before
// ended, stopping at an error unless errors are skipped.
func (q *Tab) runCells(cells []*cell) {
	nb := q.nb
	nb.queue = nil
	for _, cl := range cells {
		if !cl.markdown && strings.TrimSpace(cl.ed.Text()) != "" {
			nb.queue = append(nb.queue, cl)
		}
	}
	nb.allStartedAt, nb.allCells, nb.allFailed = time.Time{}, 0, false
	if len(nb.queue) > 0 {
		nb.allStartedAt = time.Now()
	}
	q.runNextCell()
}

// runNextCell runs the next cell of the queue.
func (q *Tab) runNextCell() {
	nb := q.nb
	if q.Running {
		return
	}
	if len(nb.queue) == 0 {
		q.runAllEnded()
		return
	}
	next := nb.queue[0]
	nb.queue = nb.queue[1:]
	nb.fromQueue = true
	q.startCell(next)
	nb.fromQueue = false // read by Run, which may have returned before
}

// runEnded takes what a run's end brings: the chart the AI chat asked
// for, and the notebook's next cell.
func (q *Tab) runEnded() {
	q.chartRunEnded()
	q.cellRunEnded()
}

// cellRunEnded numbers the cell whose run ended, then runs the next of
// Run All: not after an error, unless errors are skipped. A cell dropped
// while it ran is not numbered, and Run All goes on.
func (q *Tab) cellRunEnded() {
	nb := q.nb
	if nb == nil {
		return
	}
	cl := nb.running
	nb.running = nil
	if cl == nil {
		q.runNextCell()
		return
	}
	nb.runs++
	cl.count, cl.took = nb.runs, time.Since(nb.startedAt)
	if !nb.allStartedAt.IsZero() {
		nb.allCells++
		nb.allFailed = nb.allFailed || q.lastRunFailed
	}
	if q.lastRunFailed && !q.a.Settings().ContinueOnError {
		nb.queue = nil
		q.runAllEnded()
		return
	}
	q.runNextCell()
}

// runAllEnded tells of the end of Run All, once, when one went on.
func (q *Tab) runAllEnded() {
	nb := q.nb
	started := nb.allStartedAt
	if started.IsZero() {
		return
	}
	nb.allStartedAt = time.Time{}
	title := "Notebook finished"
	switch {
	case q.stopping:
		title = "Notebook stopped"
	case nb.allFailed:
		title = "Notebook failed"
	}
	body := dataview.NoticeBody(q.Name, q.Conn.Config.Name, started, widgets.Count(nb.allCells, "cell"), "")
	q.a.Notify(dataview.Notice{Started: started, Title: title, Body: body, Tab: q})
}

// moveCell moves the focused cell by d places.
func (q *Tab) moveCell(d int) {
	nb := q.nb
	i := nb.index(nb.focused)
	j := i + d
	if i < 0 || j < 0 || j >= len(nb.cells) {
		return
	}
	nb.cells[i], nb.cells[j] = nb.cells[j], nb.cells[i]
	q.focusCell(nb.focused)
}

// deleteCell takes a cell away, once its results' changes are settled;
// not while it runs. The last cell stays, emptied.
func (q *Tab) deleteCell(cl *cell) {
	nb := q.nb
	if cl == nil || q.Running && nb.running == cl {
		return
	}
	results, _, _ := q.cellResults(cl)
	q.settlePending(results, func() {
		i := nb.index(cl)
		if i < 0 {
			return
		}
		q.closeLater(q.dropCell(cl))
		nb.cells = slices.Delete(nb.cells, i, i+1)
		if len(nb.cells) == 0 {
			nb.cells = append(nb.cells, q.newCell(cellSource{}))
		}
		q.focusCell(nb.cells[min(i, len(nb.cells)-1)])
	})
}

// changeCell makes a cell SQL or Markdown, keeping its text.
func (q *Tab) changeCell(cl *cell, md bool) {
	nb := q.nb
	if cl == nil || cl.markdown == md || q.Running && nb.running == cl {
		return
	}
	i := nb.index(cl)
	if i < 0 {
		return
	}
	text := cl.text()
	q.closeLater(q.dropCell(cl))
	next := q.newCell(cellSource{Markdown: md, Text: text})
	nb.cells[i] = next
	q.focusCell(next)
}

// clearOutputs lets every cell's results go, once their changes are
// settled.
func (q *Tab) clearOutputs() {
	if q.Running {
		return
	}
	q.settlePending(q.allResults(), func() {
		var closers []func()
		for _, cl := range q.nb.cells {
			closers = append(closers, releaseResults(cl.results)...)
			cl.results, cl.messages, cl.resultIdx, cl.count = nil, nil, 0, 0
		}
		closers = append(closers, releaseResults(q.results)...)
		q.results, q.messages, q.resultIdx, q.stale = nil, nil, 0, nil
		q.nb.runs = 0
		q.closeLater(closers)
	})
}
