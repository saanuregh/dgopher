package query

import (
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// keys handles the keys of the notebook's cells.
func (nb *notebook) keys(c *ui.Context) {
	q := nb.q
	at := nb.index(nb.focused)
	switch {
	case q.Editor.HasFocus() && q.pressed(c, keymap.RunCellAdvance):
		cl := nb.focused
		nb.runCell(cl)
		if i := nb.index(cl); i == len(nb.cells)-1 {
			nb.addCell(i+1, false, "")
		} else if i >= 0 {
			nb.focusCell(nb.cells[i+1])
		}
	case q.pressed(c, keymap.RunCell):
		nb.runCell(nb.focused)
	case q.pressed(c, keymap.RunAllCells):
		nb.runCells(nb.cells)
	case q.pressed(c, keymap.RunCellsAbove) && at >= 0:
		nb.runCells(nb.cells[:at])
	case q.pressed(c, keymap.RunCellsBelow) && at >= 0:
		nb.runCells(nb.cells[at:])
	case q.pressed(c, keymap.AddCellAbove):
		nb.addCell(max(at, 0), false, "")
	case q.pressed(c, keymap.AddCellBelow):
		nb.addCell(at+1, false, "")
	case q.pressed(c, keymap.DeleteCell):
		nb.deleteCell(nb.focused)
	case q.pressed(c, keymap.MoveCellUp):
		nb.moveCell(-1)
	case q.pressed(c, keymap.MoveCellDown):
		nb.moveCell(1)
	case q.pressed(c, keymap.CellToSQL):
		nb.changeCell(nb.focused, false)
	case q.pressed(c, keymap.CellToMarkdown):
		nb.changeCell(nb.focused, true)
	case q.pressed(c, keymap.ClearOutputs):
		nb.clearOutputs()
	case q.pressed(c, keymap.PreviousCell) && at > 0:
		nb.focusCell(nb.cells[at-1])
	case q.pressed(c, keymap.NextCell) && at >= 0 && at < len(nb.cells)-1:
		nb.focusCell(nb.cells[at+1])
	}
}

// bar is the notebook's toolbar.
func (nb *notebook) bar(c *ui.Context) {
	q := nb.q
	if q.Running && widgets.Lasted(c, q.StartedAt) {
		q.stopButton(c, "Stop the running cell; the cells after it do not run")
	} else if q.runButton(c, "Run Cell", keymap.Hint("Run the cell", keymap.RunCellAdvance)) {
		nb.runCell(nb.focused)
	}
	if widgets.ToolButton(c.Key("run-all"), widgets.IconLayers, "Run All", keymap.Hint("Run every cell, from the first", keymap.RunAllCells)).Clicked() {
		nb.runCells(nb.cells)
	}
	if widgets.ToolButton(c.Key("add-sql"), widgets.IconPlus, "SQL", keymap.Hint("Add a SQL cell below", keymap.AddCellBelow)).Clicked() {
		nb.addCell(nb.index(nb.focused)+1, false, "")
	}
	if widgets.ToolButton(c.Key("add-md"), widgets.IconText, "Markdown", "Add a Markdown cell below").Clicked() {
		nb.addCell(nb.index(nb.focused)+1, true, "")
	}
	if widgets.ToolButton(c.Key("clear"), widgets.IconTrash, "Clear", keymap.Hint("Clear every cell's results", keymap.ClearOutputs)).Clicked() {
		nb.clearOutputs()
	}
}

// view shows the cells, one under the other.
func (nb *notebook) view(c *ui.Context) {
	nb.sync()
	pal := widgets.PaletteOf(c)
	ui.Scroll(c.Key("cells")).Grow(1).Children(func() {
		ui.Column(c).Padding(12, 16, 24, 8).Gap(10).Children(func() {
			for _, cl := range slices.Clone(nb.cells) {
				nb.cellView(c, cl)
			}
			ui.Row(c).Gap(8).Padding(0, 0, 0, 52).Children(func() {
				if ui.Button(c, "+ SQL").Tooltip("Add a SQL cell at the end").Clicked() {
					nb.addCell(len(nb.cells), false, "")
				}
				if ui.Button(c, "+ Markdown").Tooltip("Add a Markdown cell at the end").Clicked() {
					nb.addCell(len(nb.cells), true, "")
				}
				ui.Spacer(c)
				ui.Text(c, keymap.Hint("Run a cell and go on", keymap.RunCellAdvance)).FontSize(widgets.TextSmall).TextColor(pal.Muted)
			})
		})
	})
}

// cellView shows a cell: its run's number and button, its SQL or
// Markdown, its actions, and under it what its last run brought.
func (nb *notebook) cellView(c *ui.Context, cl *cell) {
	q := nb.q
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	focused := nb.focused == cl
	running := q.Running && nb.running == cl
	queued := slices.Contains(nb.queue, cl)
	row := ui.Row(c.Key(fmt.Sprintf("cell-%d", cl.id))).Gap(8).AlignItems(ui.Start)
	row.Children(func() {
		// The gutter: the run's number, as Jupyter's [n], and Run.
		ui.Column(c).Width(44).Gap(4).AlignItems(ui.End).Padding(6, 0, 0, 0).Children(func() {
			label := "[ ]"
			switch {
			case running:
				label = "[*]"
			case queued:
				label = "[…]"
			case cl.count > 0:
				label = fmt.Sprintf("[%d]", cl.count)
			}
			if !cl.markdown {
				num := ui.Text(c, label).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(pal.Muted)
				if cl.count > 0 && !running {
					// On the run's number, not a line of its own under the
					// results, which say their own time.
					num.Tooltip(fmt.Sprintf("Run %d took %s", cl.count, widgets.FormatDuration(cl.took)))
				}
				if running {
					if widgets.Clicked(widgets.IconButton(c.Key("stop"), widgets.IconStop, "Stop the cell"), widgets.When(q.stopping, "Asked to stop: the run ends once the server stops it")) {
						q.stop()
					}
				} else if widgets.Clicked(widgets.IconButton(c.Key("run"), widgets.IconPlay, "Run the cell"), widgets.When(q.Running, "Another cell is running")) {
					nb.runCell(cl)
				}
			}
		})
		body := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Radius(widgets.RadiusLarge).Border(1, th.Border).Clip()
		if focused {
			body.Border(1, th.Accent)
		}
		if running {
			// A line along its top, light sweeping on it: Run All is
			// followed from cell to cell.
			if !c.Preferences().ReduceMotion {
				c.AnimationFrame()
			}
			body.DrawOver(func(p *ui.Painter, r ui.Rect) {
				widgets.GlowLine(c, p, ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: 2}, widgets.GlowTime(c)) // under the border
			})
		}
		body.Children(func() {
			if cl.markdown {
				nb.markdownCell(c, cl)
			} else {
				nb.sqlCell(c, cl)
			}
			if focused || row.Hovered() {
				nb.cellActions(c, cl)
			}
		})
	})
}

// cellActions are a cell's actions, at its top right while it is focused
// or pointed at.
func (nb *notebook) cellActions(c *ui.Context, cl *cell) {
	th := c.Theme()
	ui.Row(c.Key("actions")).Absolute().Top(3).Right(6).Gap(1).Padding(1, 2).Radius(widgets.RadiusMedium).Background(th.Background).Border(1, th.Border).Children(func() {
		if widgets.IconButton(c.Key("up"), widgets.IconArrowUp, "Move Cell Up").Tooltip(keymap.Hint("Move up", keymap.MoveCellUp)).Clicked() {
			nb.focusCell(cl)
			nb.moveCell(-1)
		}
		if widgets.IconButton(c.Key("down"), widgets.IconArrowDown, "Move Cell Down").Tooltip(keymap.Hint("Move down", keymap.MoveCellDown)).Clicked() {
			nb.focusCell(cl)
			nb.moveCell(1)
		}
		kind, tip := widgets.IconText, keymap.Hint("Change to Markdown", keymap.CellToMarkdown)
		if cl.markdown {
			kind, tip = widgets.IconCode, keymap.Hint("Change to SQL", keymap.CellToSQL)
		}
		if widgets.IconButton(c.Key("kind"), kind, "Change Cell Kind").Tooltip(tip).Clicked() {
			nb.changeCell(cl, !cl.markdown)
		}
		if widgets.IconButton(c.Key("delete"), widgets.IconTrash, "Delete Cell").Tooltip(keymap.Hint("Delete the cell", keymap.DeleteCell)).Clicked() {
			nb.deleteCell(cl)
		}
	})
}

// sqlCell shows a SQL cell's editor, as tall as its lines, and its
// results.
func (nb *notebook) sqlCell(c *ui.Context, cl *cell) {
	q := nb.q
	a := q.a
	ed := cl.ed
	font := a.Settings().EditorFont
	lines := strings.Count(ed.Text(), "\n") + 1
	height := float32(lines)*font*editor.LineHeight + 14
	focused := nb.focused == cl
	ed.SplitOptions = SplitOptions(a.Settings())
	q.tintLanded(c, ed)
	ed.Run = nil // the cell's own button runs it: no ▶ by each statement
	ed.HasShown = false
	ui.Column(c).Height(height).Children(func() {
		if focused && q.Editor == ed {
			_, _, ok := q.currentStatement()
			ed.HasCurrent = ok && ed.HasFocus()
			q.checkProblems()
			q.syncVim()
		} else {
			ed.HasCurrent = false
		}
		waits := ed.WantFocus && !a.KeysTo(q)
		ed.WantFocus = ed.WantFocus && !waits
		q.takeName(c, ed.View(c, font), ed)
		ed.WantFocus = ed.WantFocus || waits
	})
	if ed.HasFocus() && !cl.hadFocus && nb.focused != cl {
		nb.focusCell(cl)
	}
	cl.hadFocus = ed.HasFocus()
	if focused && q.Editor == ed {
		if q.snippet != nil && !q.snippet.track(ed) {
			q.snippet = nil
		}
		q.ac.keys(c)
		q.problemBar(c)
		q.vimBar(c)
	}
	nb.cellResultsView(c, cl)
}

// cellResultsView shows what a SQL cell's last run brought: its results,
// a result tab for each when there are several, and what ran without
// rows.
func (nb *notebook) cellResultsView(c *ui.Context, cl *cell) {
	q := nb.q
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	results, idx, messages := cl.set.results, cl.set.resultIdx, cl.set.messages
	running := q.Running && nb.running == cl
	if len(results) == 0 && len(messages) == 0 && !running {
		return
	}
	ui.Column(c).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
		shown := 0
		for _, r := range results {
			if r.rowsMode || r.err != "" {
				shown++
			}
		}
		if shown > 1 {
			ui.Row(c).Padding(4, 8).Gap(2).ClipX().Children(func() {
				names := resultNames(results)
				for i, r := range results {
					if !r.rowsMode && r.err == "" {
						continue
					}
					label := names[i]
					if r.err != "" {
						label += " ⚠"
					}
					if widgets.IconPill(c, nil, label, i == idx).Tooltip(resultTip(r)).Clicked() {
						cl.set.resultIdx = i
					}
				}
			})
		}
		// What ran without rows, a line each.
		for _, r := range results {
			if r.rowsMode || r.err != "" {
				continue
			}
			ui.Text(c, verbLabel(r.verb)+" · "+affectedLabel(r.affected)+" · "+widgets.FormatDuration(r.elapsed)).
				FontSize(widgets.TextSmall).TextColor(pal.Muted).Padding(4, 10)
		}
		q.showResult(c, resultAt(results, idx), running && q.runReads, true, func() {
			if n := len(messages); n > 0 && (messages[n-1].err || len(results) == 0) {
				m := messages[n-1]
				col := pal.Muted
				if m.err {
					col = th.Danger
				}
				ui.Text(c, m.text).FontSize(widgets.TextSmall).TextColor(col).Padding(4, 10)
			}
		})
	})
}

// resultHeight is how tall a cell's rows show: as many as there are, up
// to a screenful, under the viewer's bars.
func (q *Tab) resultHeight(r *result) float32 {
	rows := len(r.view.Rows())
	return float32(min(max(rows, 3), 12))*widgets.RowHeight(q.a.Settings().GridFontSize()) + dataview.BarsHeight
}

// markdownCell shows a Markdown cell as it reads; focused and clicked, or
// new, as text to edit.
func (nb *notebook) markdownCell(c *ui.Context, cl *cell) {
	pal := widgets.PaletteOf(c)
	if cl.editing {
		ui.Column(c).Padding(6).Gap(6).Children(func() {
			area := ui.TextArea(c.Key("md"), &cl.md).Label("Markdown").Font(widgets.MonoFont).MinHeight(64).FillWidth()
			if nb.focused == cl && !area.Focused() && cl.md == "" {
				area.Focus()
			}
			if area.Focused() && !cl.hadFocus && nb.focused != cl {
				nb.focused = cl
			}
			cl.hadFocus = area.Focused()
			ui.Row(c).Gap(8).Children(func() {
				ui.Text(c, "Markdown").FontSize(widgets.TextMeta).TextColor(pal.Muted)
				ui.Spacer(c)
				if ui.Button(c, "Done").Tooltip("Show it as it reads").Clicked() {
					cl.editing = false
				}
			})
		})
		return
	}
	view := ui.ButtonBase(c.Key("md-view")).Padding(8, 12).Label("Markdown cell: click to edit").AlignItems(ui.Stretch)
	view.Children(func() {
		ui.Column(c).Grow(1).AlignItems(ui.Start).Children(func() {
			if strings.TrimSpace(cl.md) == "" {
				ui.Text(c, "Empty Markdown cell: click to write").TextColor(pal.Muted).FontSize(widgets.TextBody)
				return
			}
			markdown.View(c, cl.md, nil).FillWidth()
		})
	})
	if view.Clicked() {
		if nb.focused == cl {
			cl.editing = true
		}
		nb.focused = cl
	}
}
