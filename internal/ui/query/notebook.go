package query

import (
	"slices"
	"strings"
	"time"

	"dgopher/internal/project"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/host"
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
	// set is what the cell's last run brought, the tab's while the cell
	// is bound (notebook.bindCell).
	set *resultSet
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
	q        *Tab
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
	if q.closed {
		return
	}
	if q.Running {
		q.note("The view changes once the run ends.", "", true)
		return
	}
	if q.refuseWhileSizing() || q.refuseWhileResultsWork() {
		return
	}
	if q.nb != nil {
		q.nb.close()
		return
	}
	setHeaderView(q.script, true)
	nb := &notebook{q: q}
	q.nb = nb
	nb.readAgain()
	// The results of the script go with the first cell.
	nb.bound = nb.firstSQL()
	if nb.bound == nil {
		nb.bound = nb.addCell(len(nb.cells), false, "")
	}
	nb.bound.set = q.resultSet
	nb.focusCell(nb.bound)
}

// close shows the editor as one script again: the results of the cells
// but the one whose results are the tab's go, once their changes are
// settled.
func (nb *notebook) close() {
	q := nb.q
	q.settlePending(q.otherResults(), func() {
		if q.closed || q.nb != nb || q.Running || q.scan.sizing || q.resultsBusy() || q.exports > 0 {
			return
		}
		nb.sync()
		var closers []func()
		for _, cl := range nb.cells {
			if cl != nb.bound {
				closers = append(closers, releaseResults(cl.set.results)...)
			}
		}
		q.nb = nil
		q.Editor = q.script
		setHeaderView(q.script, false)
		q.Editor.WantFocus = true
		q.closeLater(closers)
	})
}

// setHeaderView has the file's header name the view it shows in, as one
// change undo takes back, the caret staying where it was in the rest.
func setHeaderView(ed *editor.Editor, notebook bool) {
	old := ed.Text()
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
	start, end := ed.Selection()
	ed.Replace(pre, len(old)-suf, text[pre:len(text)-suf])
	shift := func(at int) int {
		if at >= len(old)-suf {
			return at + len(text) - len(old)
		}
		return at
	}
	ed.Select(shift(start), shift(end))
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
		defer host.RecoverBackground(q.a.Post, q.a.ShowReport, nil)
		for _, close := range closers {
			close()
		}
	}()
}

// readAgain reads the cells from the script's text, keeping the cells
// whose text and kind stayed, with their results.
func (nb *notebook) readAgain() {
	q := nb.q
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
			nb.cells = append(nb.cells, nb.newCell(src))
			continue
		}
		cl := old[i]
		old[i] = nil
		cl.tag = src.Tag
		nb.cells = append(nb.cells, cl)
	}
	for _, cl := range old {
		if cl != nil {
			closers = append(closers, nb.dropCell(cl)...) // none of them kept
		}
	}
	if len(nb.cells) == 0 {
		nb.cells = append(nb.cells, nb.newCell(cellSource{}))
	}
	if !slices.Contains(nb.cells, nb.focused) {
		nb.focused = nil
		if cl := nb.firstSQL(); cl != nil {
			nb.focusCell(cl)
		}
	}
	nb.made = nb.sources()
	nb.joined, nb.scriptText = joinCells(nb.preamble, nb.made), text
	q.closeLater(closers)
}

// dropCell lets a cell go: its results, and the tab's when they are its,
// with those its run going on has yet to bring.
func (nb *notebook) dropCell(cl *cell) []func() {
	q := nb.q
	if nb.running == cl {
		nb.running = nil
	}
	nb.queue = slices.DeleteFunc(nb.queue, func(o *cell) bool { return o == cl })
	if nb.bound == cl {
		q.dropRun()
		closers := releaseResults(q.results)
		q.resultSet, q.stale = &resultSet{}, nil
		nb.bound = nil
		return closers
	}
	return releaseResults(cl.set.results)
}

// newCell makes a cell of a source.
func (nb *notebook) newCell(src cellSource) *cell {
	nb.nextID++
	cl := &cell{id: nb.nextID, markdown: src.Markdown, tag: src.Tag, set: &resultSet{}}
	if src.Markdown {
		cl.md = src.Text
	} else {
		cl.ed = nb.q.newEditor(src.Text)
	}
	return cl
}

// addCell puts a new cell at i, focused, and returns it.
func (nb *notebook) addCell(i int, md bool, text string) *cell {
	cl := nb.newCell(cellSource{Markdown: md, Text: text})
	i = max(0, min(i, len(nb.cells)))
	nb.cells = slices.Insert(nb.cells, i, cl)
	nb.focusCell(cl)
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

// sync keeps the script's text, which is the file's, as the cells make
// it, and the cells as the script's when it changed otherwise.
func (nb *notebook) sync() {
	q := nb.q
	if q.script.Text() != nb.scriptText {
		nb.readAgain()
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
func (nb *notebook) focusCell(cl *cell) {
	q := nb.q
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
	nb.focusCell(cl)
	nb.bindCell(cl)
	nb.running, nb.startedAt = cl, time.Now()
	return true
}

// bindCell makes a cell's results the tab's, which a run replaces and
// adds to, the other cells keeping theirs. Never during a run, whose
// results come to the tab's as it goes.
func (nb *notebook) bindCell(cl *cell) {
	q := nb.q
	if nb.bound == cl || q.Running {
		return
	}
	q.resultSet, q.stale = cl.set, nil
	nb.bound = cl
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
			out = append(out, cl.set.results...)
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
func (nb *notebook) cellOf(r *result) *cell {
	for _, cl := range nb.cells {
		if results := cl.set.results; slices.Contains(results, r) {
			return cl
		}
	}
	return nil
}

// runCell runs a SQL cell, all of it, as the tab's run, in place of what
// Run All had left to run.
func (nb *notebook) runCell(cl *cell) {
	if cl == nil || cl.markdown || nb.q.Running {
		return
	}
	nb.queue = nil
	nb.startCell(cl)
}

func (nb *notebook) startCell(cl *cell) {
	nb.focusCell(cl)
	nb.q.Run(RunScript)
}

// cellSkipped goes on to Run All's next cell after one with nothing to
// run, as a cell of comments alone.
func (q *Tab) cellSkipped() {
	q.chartSkipped()
	if nb := q.nb; nb != nil && nb.running != nil {
		nb.running = nil
		nb.runNextCell()
	}
}

// runCells runs cells one after the other, each once the one before
// ended, stopping at an error unless errors are skipped.
func (nb *notebook) runCells(cells []*cell) {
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
	nb.runNextCell()
}

// runNextCell runs the next cell of the queue.
func (nb *notebook) runNextCell() {
	if nb.q.Running {
		return
	}
	if len(nb.queue) == 0 {
		nb.runAllEnded()
		return
	}
	next := nb.queue[0]
	nb.queue = nb.queue[1:]
	nb.fromQueue = true
	nb.startCell(next)
	nb.fromQueue = false // read by Run, which may have returned before
}

// runEnded takes what a run's end brings: the chart the AI chat asked
// for, and the notebook's next cell.
func (q *Tab) runEnded() {
	q.chartRunEnded()
	if q.nb != nil {
		q.nb.runEnded()
	}
}

// runEnded numbers the cell whose run ended, then runs the next of Run
// All: not after an error, unless errors are skipped. A cell dropped
// while it ran is not numbered, and Run All goes on.
func (nb *notebook) runEnded() {
	q := nb.q
	cl := nb.running
	nb.running = nil
	if cl == nil {
		nb.runNextCell()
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
		nb.runAllEnded()
		return
	}
	nb.runNextCell()
}

// runAllEnded tells of the end of Run All, once, when one went on.
func (nb *notebook) runAllEnded() {
	q := nb.q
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
	body := host.NoticeBody(q.Name, q.Conn.Config.Name, started, widgets.Count(nb.allCells, "cell"), "")
	q.a.Notify(host.Notice{Started: started, Title: title, Body: body, Tab: q})
}

// moveCell moves the focused cell by d places.
func (nb *notebook) moveCell(d int) {
	i := nb.index(nb.focused)
	j := i + d
	if i < 0 || j < 0 || j >= len(nb.cells) {
		return
	}
	nb.cells[i], nb.cells[j] = nb.cells[j], nb.cells[i]
	nb.focusCell(nb.focused)
}

// deleteCell takes a cell away, once its results' changes are settled;
// not while it runs. The last cell stays, emptied.
func (nb *notebook) deleteCell(cl *cell) {
	q := nb.q
	if cl == nil || q.Running && nb.running == cl {
		return
	}
	results := cl.set.results
	q.settlePending(results, func() {
		if q.closed || q.nb != nb {
			return
		}
		i := nb.index(cl)
		if i < 0 {
			return
		}
		q.closeLater(nb.dropCell(cl))
		nb.cells = slices.Delete(nb.cells, i, i+1)
		if len(nb.cells) == 0 {
			nb.cells = append(nb.cells, nb.newCell(cellSource{}))
		}
		nb.focusCell(nb.cells[min(i, len(nb.cells)-1)])
	})
}

// changeCell makes a cell SQL or Markdown, keeping its text, once its
// results' changes are settled; not while it runs.
func (nb *notebook) changeCell(cl *cell, md bool) {
	q := nb.q
	if cl == nil || cl.markdown == md || q.Running && nb.running == cl {
		return
	}
	q.settlePending(cl.set.results, func() {
		if q.closed || q.nb != nb || cl.markdown == md || q.Running && nb.running == cl {
			return
		}
		i := nb.index(cl)
		if i < 0 {
			return
		}
		text := cl.text()
		q.closeLater(nb.dropCell(cl))
		next := nb.newCell(cellSource{Markdown: md, Text: text})
		nb.cells[i] = next
		nb.focusCell(next)
	})
}

// clearOutputs lets every cell's results go, once their changes are
// settled.
func (nb *notebook) clearOutputs() {
	q := nb.q
	if q.Running {
		return
	}
	q.settlePending(q.allResults(), func() {
		if q.closed || q.nb != nb {
			return
		}
		var closers []func()
		for _, cl := range nb.cells {
			closers = append(closers, releaseResults(cl.set.results)...)
			*cl.set, cl.count = resultSet{}, 0
		}
		// The tab's are a cell's but once that cell went (notebook.dropCell).
		if nb.bound == nil {
			closers = append(closers, releaseResults(q.results)...)
			*q.resultSet = resultSet{}
		}
		q.stale = nil
		nb.runs = 0
		q.closeLater(closers)
	})
}
