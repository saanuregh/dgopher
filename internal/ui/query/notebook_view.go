package query

import (
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/editor"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func (nb *notebook) bump() { bumpVer(nb.ver) }

func (nb *notebook) track() {
	if nb.ver != nil {
		nb.ver.Get()
	}
}

func (nb *notebook) syncCells() {
	if nb.cellsSig != nil {
		nb.cellsSig.Set(slices.Clone(nb.cells))
	}
	nb.bump()
}

func (nb *notebook) bumpBound() {
	if nb.bound != nil {
		bumpVer(nb.bound.resVer)
	}
}

// wireKeys registers the notebook's cell shortcuts while the notebook is mounted.
func (nb *notebook) wireKeys() {
	q := nb.q
	on := func(id string, fn func()) {
		keymap.OnWhen(id, func() bool { return q.nb == nb && q.canTakeKeys(id) }, fn)
	}
	keymap.OnWhen(keymap.RunCellAdvance, func() bool {
		return q.nb == nb && q.canTakeKeys(keymap.RunCellAdvance) && q.Editor.HasFocus()
	}, func() {
		cl := nb.focused
		nb.runCell(cl)
		if i := nb.index(cl); i == len(nb.cells)-1 {
			nb.addCell(i+1, false, "")
		} else if i >= 0 {
			nb.focusCell(nb.cells[i+1])
		}
	})
	on(keymap.RunCell, func() { nb.runCell(nb.focused) })
	on(keymap.RunAllCells, func() { nb.runCells(nb.cells) })
	on(keymap.RunCellsAbove, func() {
		if at := nb.index(nb.focused); at >= 0 {
			nb.runCells(nb.cells[:at])
		}
	})
	on(keymap.RunCellsBelow, func() {
		if at := nb.index(nb.focused); at >= 0 {
			nb.runCells(nb.cells[at:])
		}
	})
	on(keymap.AddCellAbove, func() {
		nb.addCell(max(nb.index(nb.focused), 0), false, "")
	})
	on(keymap.AddCellBelow, func() {
		nb.addCell(nb.index(nb.focused)+1, false, "")
	})
	on(keymap.DeleteCell, func() { nb.deleteCell(nb.focused) })
	on(keymap.MoveCellUp, func() { nb.moveCell(-1) })
	on(keymap.MoveCellDown, func() { nb.moveCell(1) })
	on(keymap.CellToSQL, func() { nb.changeCell(nb.focused, false) })
	on(keymap.CellToMarkdown, func() { nb.changeCell(nb.focused, true) })
	on(keymap.ClearOutputs, nb.clearOutputs)
	on(keymap.PreviousCell, func() {
		if at := nb.index(nb.focused); at > 0 {
			nb.focusCell(nb.cells[at-1])
		}
	})
	on(keymap.NextCell, func() {
		if at := nb.index(nb.focused); at >= 0 && at < len(nb.cells)-1 {
			nb.focusCell(nb.cells[at+1])
		}
	})
}

// bar is the notebook's toolbar.
func (nb *notebook) bar() {
	q := nb.q
	q.runControl("Run Cell", keymap.HintFn("Run the cell", keymap.RunCellAdvance), func() {
		nb.runCell(nb.focused)
	}, "Stop the running cell; the cells after it do not run")
	widgets.ToolButton(widgets.IconLayers, "Run All", "").Key("run-all").Tooltip(func() string {
		keymap.Version()
		return keymap.Hint("Run every cell, from the first", keymap.RunAllCells)
	}).OnClick(func() {
		nb.runCells(nb.cells)
	})
	widgets.ToolButton(widgets.IconPlus, "SQL", "").Key("add-sql").Tooltip(func() string {
		keymap.Version()
		return keymap.Hint("Add a SQL cell below", keymap.AddCellBelow)
	}).OnClick(func() {
		nb.addCell(nb.index(nb.focused)+1, false, "")
	})
	widgets.ToolButton(widgets.IconText, "Markdown", "Add a Markdown cell below").Key("add-md").OnClick(func() {
		nb.addCell(nb.index(nb.focused)+1, true, "")
	})
	widgets.ToolButton(widgets.IconTrash, "Clear", "").Key("clear").Tooltip(func() string {
		keymap.Version()
		return keymap.Hint("Clear every cell's results", keymap.ClearOutputs)
	}).OnClick(nb.clearOutputs)
}

// view shows the cells, one under the other.
func (nb *notebook) view() {
	q := nb.q
	nb.wireKeys()
	ui.WatchFunc(func() uint64 {
		nb.track()
		return q.script.State.Version()
	}, func(_, _ uint64) {
		if q.nb == nb {
			nb.sync()
		}
	}, nil)
	scroll := ui.ScrollView().Key("cells").Style(s.Grow(1))
	keymap.ScopeElement(scroll, keymap.Notebook)
	scroll.Children(func() {
		ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG, widgets.SpaceXXL, widgets.SpaceSM)), s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			ui.For(nb.cellsSig, func(cl *cell) int { return cl.id }, func(cl *cell) {
				nb.cellView(cl)
			})
			const addBarIndent = 52 // aligns with cell body past the run gutter
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.PaddingStart(addBarIndent)).Children(func() {
				ui.Button("+ SQL").Tooltip("Add a SQL cell at the end").OnClick(func() {
					nb.addCell(len(nb.cells), false, "")
				})
				ui.Button("+ Markdown").Tooltip("Add a Markdown cell at the end").OnClick(func() {
					nb.addCell(len(nb.cells), true, "")
				})
				ui.Spacer()
				ui.Text(func() string {
					keymap.Version()
					return keymap.Hint("Run a cell and go on", keymap.RunCellAdvance)
				}).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
			})
		})
	})
}

// cellView shows a cell: its run's number and button, its SQL or
// Markdown, its actions, and under it what its last run brought.
func (nb *notebook) cellView(cl *cell) {
	q := nb.q
	focused := func() bool {
		nb.track()
		return nb.focused == cl
	}
	running := func() bool {
		q.trackRun()
		nb.track()
		return q.Running && nb.running == cl
	}
	queued := func() bool {
		nb.track()
		return slices.Contains(nb.queue, cl)
	}
	hovered := ui.NewSignal(false)
	row := ui.Row().Key(fmt.Sprintf("cell-%d", cl.id)).Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Start)).OnHover(hovered.Set)
	row.Children(func() {
		// The gutter: the run's number, as Jupyter's [n], and Run.
		ui.Column().Style(s.Width(44), s.Gap(widgets.Space(widgets.SpaceXS)), s.Align(s.End), s.PaddingTop(widgets.Space(widgets.SpaceSM))).Children(func() {
			if cl.markdown {
				return
			}
			label := func() string {
				cl.resVer.Get()
				switch {
				case running():
					return "[*]"
				case queued():
					return "[…]"
				case cl.count > 0:
					return fmt.Sprintf("[%d]", cl.count)
				default:
					return "[ ]"
				}
			}
			tip := func() string {
				cl.resVer.Get()
				if cl.count > 0 && !running() {
					// On the run's number, not a line of its own under the
					// results, which say their own time.
					return fmt.Sprintf("Run %d took %s", cl.count, widgets.FormatDuration(cl.took))
				}
				return ""
			}
			ui.Text(label).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor())).Tooltip(tip)
			ui.Show(running, func() {
				widgets.OnClick(widgets.IconButton(widgets.IconStop, "Stop the cell").Key("stop"), func() string {
					q.trackRun()
					return widgets.When(q.stopping, "Asked to stop: the run ends once the server stops it")
				}, q.stop)
			}, func() {
				widgets.OnClick(widgets.IconButton(widgets.IconPlay, "Run the cell").Key("run"), func() string {
					q.trackRun()
					return widgets.When(q.Running, "Another cell is running")
				}, func() {
					nb.runCell(cl)
				})
			})
		})
		body := ui.Column().Style(
			s.Grow(1), s.Shrink(1), s.MinWidth(0),
			s.Radius(widgets.RadiusLarge),
			s.BorderWidth(1),
			s.BorderColor(func() s.Color {
				if focused() {
					return s.Palette.Accent
				}
				return s.Palette.Border
			}),
			s.Overflow(s.Clip),
		)
		// A line along its top, light sweeping on it: Run All is
		// followed from cell to cell.
		body.DrawOver(func(p *ui.Painter, r ui.Rect) {
			if !q.Running || nb.running != cl {
				return
			}
			if !p.Preferences().ReduceMotion {
				p.RepaintNext()
			}
			widgets.GlowLine(p, ui.Rect{X: r.X + 1, Y: r.Y + 1, W: r.W - 2, H: 2}, widgets.GlowTimeAt(p.Now())) // under the border
		})
		ui.Watch(running, func(_, _ bool) {
			body.Repaint()
		})
		body.Children(func() {
			if cl.markdown {
				nb.markdownCell(cl)
			} else {
				nb.sqlCell(cl)
			}
			ui.Show(func() bool { return focused() || hovered.Get() }, func() {
				nb.cellActions(cl)
			})
		})
	})
}

// cellActions are a cell's actions, at its top right while it is focused
// or pointed at.
func (nb *notebook) cellActions(cl *cell) {
	ui.Row().Key("actions").Style(s.Position(s.Absolute), s.Top(3), s.Right(6), s.Gap(widgets.Space(widgets.SpaceXXS)), s.Padding(widgets.Pad(widgets.SpaceXXS)), s.Radius(widgets.RadiusMedium), s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		widgets.IconButton(widgets.IconArrowUp, "Move Cell Up").Key("up").Tooltip(func() string {
			keymap.Version()
			return keymap.Hint("Move up", keymap.MoveCellUp)
		}).OnClick(func() {
			nb.focusCell(cl)
			nb.moveCell(-1)
		})
		widgets.IconButton(widgets.IconArrowDown, "Move Cell Down").Key("down").Tooltip(func() string {
			keymap.Version()
			return keymap.Hint("Move down", keymap.MoveCellDown)
		}).OnClick(func() {
			nb.focusCell(cl)
			nb.moveCell(1)
		})
		kind := widgets.IconText
		if cl.markdown {
			kind = widgets.IconCode
		}
		widgets.IconButton(kind, "Change Cell Kind").Key("kind").Tooltip(func() string {
			keymap.Version()
			if cl.markdown {
				return keymap.Hint("Change to SQL", keymap.CellToSQL)
			}
			return keymap.Hint("Change to Markdown", keymap.CellToMarkdown)
		}).OnClick(func() {
			nb.changeCell(cl, !cl.markdown)
		})
		widgets.IconButton(widgets.IconTrash, "Delete Cell").Key("delete").Tooltip(func() string {
			keymap.Version()
			return keymap.Hint("Delete the cell", keymap.DeleteCell)
		}).OnClick(func() {
			nb.deleteCell(cl)
		})
	})
}

// sqlCell shows a SQL cell's editor, as tall as its lines, and its
// results.
func (nb *notebook) sqlCell(cl *cell) {
	c := ui.Current()
	q := nb.q
	a := q.a
	ed := cl.ed
	height := func() float32 {
		ed.State.Version()
		a.TrackSettings()
		q.trackEnv()
		font := widgets.ScaleDIP(c.Theme(), a.Settings().EditorFont)
		lines := strings.Count(ed.Text(), "\n") + 1
		return float32(lines)*font*editor.LineHeight + 14
	}
	var edEl ui.Element
	box := ui.Column().Style(s.Height(height))
	box.Children(func() {
		edEl = q.mountEditor(ed, false)
		keymap.ScopeElement(edEl, keymap.Notebook)
	})
	ui.Watch(ed.State.Version, func(_, _ uint64) {
		if q.nb == nb {
			nb.sync()
		}
	})
	ui.Watch(edEl.Focused, func(in, prev bool) {
		if in && !prev && nb.focused != cl {
			nb.focusCell(cl)
		}
	})
	ui.Show(func() bool {
		nb.track()
		return nb.focused == cl && q.Editor == ed
	}, func() {
		q.problemBar()
		q.vimBar()
	})
	nb.cellResultsView(cl)
}

// cellResultsView shows what a SQL cell's last run brought: its results,
// a result tab for each when there are several, and what ran without
// rows.
func (nb *notebook) cellResultsView(cl *cell) {
	q := nb.q
	type cellResKey struct {
		resVer  uint64
		running bool
	}
	ui.DynamicOn(func() cellResKey {
		q.trackRun()
		nb.track()
		return cellResKey{
			resVer:  cl.resVer.Get(),
			running: q.Running && nb.running == cl,
		}
	}, func(k cellResKey) {
		results, idx, messages := cl.set.results, cl.set.resultIdx, cl.set.messages
		if len(results) == 0 && len(messages) == 0 && !k.running {
			return
		}
		ui.Column().Style(s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			shown := 0
			for _, r := range results {
				if r.rowsMode || r.err != "" {
					shown++
				}
			}
			if shown > 1 {
				ui.Row().Style(s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM)), s.Gap(widgets.Space(widgets.SpaceXXS)), s.Overflow(s.ClipX)).Children(func() {
					names := resultNames(results)
					for i, r := range results {
						if !r.rowsMode && r.err == "" {
							continue
						}
						i := i
						label := names[i]
						if r.err != "" {
							label += " ⚠"
						}
						widgets.IconPill(nil, label, i == idx).Tooltip(resultTip(r)).OnClick(func() {
							cl.set.resultIdx = i
							bumpVer(cl.resVer)
						})
					}
				})
			}
			// What ran without rows, a line each.
			for _, r := range results {
				if r.rowsMode || r.err != "" {
					continue
				}
				ui.Text(verbLabel(r.verb)+" · "+affectedLabel(r.affected)+" · "+widgets.FormatDuration(r.elapsed)).
					Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)))
			}
			q.showResult(resultAt(results, idx), k.running && q.runReads, true, func() {
				if n := len(messages); n > 0 && (messages[n-1].err || len(results) == 0) {
					m := messages[n-1]
					txt := ui.Text(m.text).Style(widgets.FontSize(widgets.TextSmall), s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)))
					if m.err {
						txt.Style(s.TextColor(s.Palette.Danger))
					} else {
						txt.Style(s.TextColor(widgets.MutedColor()))
					}
				}
			})
		})
	})
}

// resultHeight is how tall a cell's rows show: as many as there are, up
// to a screenful, under the viewer's bars.
func (q *Tab) resultHeight(c *ui.Context, r *result) float32 {
	q.a.TrackSettings()
	q.trackEnv()
	rows := len(r.view.Rows())
	return float32(min(max(rows, 3), 12))*widgets.RowHeight(widgets.ScaleDIP(c.Theme(), q.a.Settings().GridFontSize())) + dataview.BarsHeight
}

// markdownCell shows a Markdown cell as it reads; focused and clicked, or
// new, as text to edit.
func (nb *notebook) markdownCell(cl *cell) {
	c := ui.Current()
	q := nb.q
	a := q.a
	done := func() {
		cl.editing = false
		cl.editSig.Set(false)
		nb.bump()
	}
	fontSize := func() float32 {
		a.TrackSettings()
		q.trackEnv()
		return widgets.ScaleDIP(c.Theme(), a.Settings().EditorFont)
	}
	areaHeight := func() float32 {
		a.TrackSettings()
		q.trackEnv()
		font := widgets.ScaleDIP(c.Theme(), a.Settings().EditorFont)
		lines := max(strings.Count(cl.mdSig.Get(), "\n")+1, 2)
		return max(float32(lines)*font*editor.LineHeight+14, 48)
	}
	ui.Show(cl.editSig, func() {
		ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			area := ui.TextArea(cl.mdSig).OnChange(func() {
				cl.md = cl.mdSig.Peek()
				nb.sync()
			}).OnSubmit(done).OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape && k.Mods == 0 {
					done()
					return true
				}
				return false
			}).Key("md").Label("Markdown")
			area.Style(s.Font(widgets.MonoFont), s.FontSize(fontSize), s.MinHeight(0), s.Height(areaHeight), s.Width(s.Fill))
			if cl.wantFocus {
				cl.wantFocus = false
				area.AutoFocus()
			}
			ui.Watch(area.Focused, func(in, prev bool) {
				if in && !prev && nb.focused != cl {
					nb.focusCell(cl)
				}
			})
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Text("Markdown").Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()))
				ui.Spacer()
				ui.Button("Done").Tooltip("Show it as it reads").OnClick(done)
			})
		})
	}, func() {
		view := ui.ButtonBase().Key("md-view").Style(s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), s.Align(s.Stretch)).Label("Markdown cell: click to edit")
		view.Children(func() {
			ui.Column().Style(s.Grow(1), s.Align(s.Start)).Children(func() {
				ui.DynamicOn(cl.mdSig.Get, func(md string) {
					if strings.TrimSpace(md) == "" {
						ui.Text("Empty Markdown cell: click to write").Style(s.TextColor(widgets.MutedColor()), widgets.FontSize(widgets.TextBody))
						return
					}
					markdown.View(md, &markdown.Options{ShareSelection: true}).Style(s.Width(s.Fill)).PassThrough(true)
				})
			})
		})
		view.OnClick(func() {
			if nb.focused == cl {
				cl.editing = true
				cl.wantFocus = true
				cl.editSig.Set(true)
			} else {
				nb.focusCell(cl)
			}
		})
	})
}
