package dataview

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// statusBar is the bar below the rows: the edit buttons, the pending
// changes or why the rows are read-only, and the count of rows.
func (v *Viewer) statusBar() {
	c := ui.Current()
	a := v.a

	fetchLasted := widgets.Lasted(v.fetchStarted)
	countLasted := widgets.Lasted(v.countStarted)
	applyLasted := widgets.Lasted(v.applyStarted)

	bar := ui.Row().Style(
		style.Padding(widgets.PadStatusY, widgets.PadStatusX),
		style.Gap(widgets.Space(widgets.SpaceSM)),
		style.NoShrink(true),
		style.Align(style.Center),
		style.BorderColor(style.Palette.Border),
		style.BorderWidth(1, 0, 0, 0),
		style.Background(func() style.Color {
			v.grid.editVer.Get()
			if v.grid.edits.count() > 0 {
				// As the cells changed are: what is not written yet shows.
				return widgets.PaletteFor(c).Modified
			}
			return style.Color{}
		}),
	)
	bar.Children(func() {
		if v.source.Note != nil {
			v.source.Note()
		}
		v.editButtons()
		hasPendingOrApplying := func() bool {
			v.ver.Get()
			v.grid.editVer.Get()
			return v.grid.edits.count() > 0 || v.applying
		}
		ui.Show(hasPendingOrApplying, func() {
			v.pendingButtons(applyLasted)
		}, func() {
			readOnly := func() string {
				v.ver.Get()
				v.grid.editVer.Get()
				ro := v.grid.readOnly
				if ro == "" {
					ro = v.grid.readOnlyCols[v.grid.selCol()]
				}
				return ro
			}
			ui.Show(func() bool {
				ro := readOnly()
				return ro != "" && !passing(ro)
			}, func() {
				ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center), style.Shrink(1), style.MinWidth(0)).Children(func() {
					ui.Icon(widgets.IconLock).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconSmall))
					ui.Text(func() string { return widgets.FirstLine(readOnly()) }).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1)).Tooltip(readOnly)
					ui.Show(func() bool { return strings.Contains(readOnly(), "virtual key") }, func() {
						ui.Link("Define a Virtual Key…", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(func() {
							openKeyForm(a, v)
						})
					})
				})
			})
		})
		ui.Spacer()
		ui.Show(func() bool {
			return v.grid.SelectionStats(&v.src) != ""
		}, func() {
			ui.Text(func() string {
				return v.grid.SelectionStats(&v.src)
			}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1)).Selectable()
		})
		// The phrase, then what more there is to do with the rows.
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.Shrink(1), style.MinWidth(0)).Children(func() {
			// The time ends the phrase, a word's space after it.
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center), style.Shrink(1), style.MinWidth(0)).Children(func() {
				ui.Text(func() string {
					v.ver.Get()
					v.grid.rowsVer.Get()
					tableRows := int64(-1)
					if v.source.Table != nil {
						tableRows = v.source.Table.Rows
					}
					return rowCountPhrase(rowCountFacts{
						Rows: len(v.src.Rows), Reads: v.source.Reads, Count: v.count, Counting: v.counting,
						Wrap: v.source.Wrap, TableRows: tableRows, Where: v.where,
						Truncated: v.truncated, HeldBack: v.heldBack.Get(), Done: v.done,
						Filter: v.grid.Filter.Get(), Matching: len(v.grid.ViewOrder(&v.src)),
					})
				}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1)).TooltipTruncated()
				ui.Show(func() bool {
					v.ver.Get()
					return !v.truncated
				}, func() {
					ui.Text(func() string {
						v.ver.Get()
						return "in " + widgets.FormatDuration(v.elapsed)
					}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.NoShrink(true)).Tooltip("The time the rows took to read")
				})
			})
			// One button for Fetch All, there while pages are read, turning
			// to Stop once fetching every row lasts.
			ui.Show(func() bool {
				v.ver.Get()
				return !v.done || v.fetchingAll
			}, func() {
				stopping := func() bool {
					v.ver.Get()
					return v.fetchingAll && fetchLasted.Get()
				}
				label := func() string {
					if stopping() {
						return "Stop"
					}
					return "Fetch All"
				}
				why := func() string {
					if stopping() {
						return ""
					}
					v.ver.Get()
					return widgets.When(v.loading || v.fetchingAll, "The rows are being read")
				}
				b := widgets.Appear(widgets.StatusButton(label).Key("fetch-all"))
				widgets.OnClickTip(b, func() string {
					if stopping() {
						return "Stop after the page being read; Fetch All goes on from there"
					}
					keymap.Version()
					return keymap.Hint("Fetch every row", keymap.FetchAll)
				}, why, func() {
					if ui.Untrack(stopping) {
						v.stopFetchAll()
					} else {
						v.FetchAll()
					}
				})
			})
			ui.Show(func() bool {
				v.ver.Get()
				// A query's result has no table whose rows a count would add to.
				return v.source.Reads && v.count < 0 && !v.source.CountOnSession
			}, func() {
				stopping := func() bool {
					v.ver.Get()
					return v.counting && countLasted.Get()
				}
				label := func() string {
					if stopping() {
						return "Stop"
					}
					return "Count"
				}
				why := func() string {
					v.ver.Get()
					if !v.counting {
						return ""
					}
					if !countLasted.Get() {
						return "The rows are being counted"
					}
					return v.countStopRefusal()
				}
				b := widgets.Appear(widgets.StatusButton(label).Key("count"))
				widgets.OnClickTip(b, func() string {
					if stopping() {
						return "Stop the count"
					}
					return "Count every row on the server"
				}, why, func() {
					if ui.Untrack(stopping) {
						if v.countStop != nil {
							v.countStop()
						}
					} else {
						v.countRows()
					}
				})
			})
		})
	})
}

// rowCountFacts are what the status bar's phrase on the rows says.
type rowCountFacts struct {
	Rows      int    // rows read
	Reads     bool   // the rows can be read again, as a statement that writes' cannot
	Count     int64  // the rows counted, -1 before a count
	Counting  bool   // a count is running
	Wrap      bool   // the statement is wrapped, so the table's estimate is not its total
	TableRows int64  // the server's estimate of the table's rows, -1 when unknown
	Where     string // the WHERE filter applied
	Truncated bool
	HeldBack  bool // pending changes hold the next page back
	Done      bool // every row is read
	Filter    string
	Matching  int // rows the quick filter keeps
}

// rowCountPhrase is one phrase: "500 of ≈2.5k rows loaded", the count or
// the estimate of the table's rows its total.
func rowCountPhrase(f rowCountFacts) string {
	total := ""
	switch {
	case !f.Reads:
	case f.Count >= 0:
		total = strconv.FormatInt(f.Count, 10)
	case f.Count < 0 && !f.Counting && !f.Wrap && f.TableRows >= 0 && f.Where == "":
		total = "≈" + widgets.HumanCount(f.TableRows)
	}
	status := widgets.Count(f.Rows, "row")
	if total != "" {
		status = fmt.Sprintf("%d of %s rows", f.Rows, total)
	}
	switch {
	case f.Truncated && f.Rows < db.MaxRows:
		status += ": the next statement closed this result; run it alone to read every row"
	case f.Truncated:
		status += " (limit reached: add a LIMIT or export)"
	case f.HeldBack:
		status += " loaded · " + pendingHoldsRows
	case !f.Done:
		status += " loaded"
	}
	if f.Filter != "" {
		status = fmt.Sprintf("%d matching · %s", f.Matching, status)
	}
	return status
}

// editButtons are the bar's buttons that add, duplicate and delete rows.
// They keep their place while the rows cannot be edited, as while they are
// read, and say why: shown only once they could, they would move the bar
// a moment after every run.
func (v *Viewer) editButtons() {
	readOnly := func() string {
		v.ver.Get()
		v.grid.editVer.Get()
		return v.grid.readOnly
	}
	rowWhy := func() string {
		if w := readOnly(); w != "" {
			return w
		}
		if v.grid.SelRow() < 0 {
			return "Choose a row first"
		}
		return ""
	}
	widgets.OnClickTip(widgets.IconButton(widgets.IconPlus, "Add Row"), keymap.HintFn("Add a row", keymap.AddRow), readOnly, func() {
		v.grid.addRow(&v.src)
	})
	widgets.OnClickTip(widgets.IconButton(widgets.IconCopy, "Duplicate the chosen row"), keymap.HintFn("Duplicate the chosen row", keymap.DuplicateRow), rowWhy, func() {
		if rows := v.grid.selectedRows(&v.src); len(rows) > 0 {
			v.grid.duplicateRow(&v.src, rows[0], v.grid.keyCols)
		}
	})
	widgets.OnClickTip(widgets.IconButton(widgets.IconTrash, "Delete"), keymap.HintFn("Mark the chosen rows for deletion", keymap.DeleteRows), rowWhy, func() {
		v.grid.deleteSelected(&v.src)
	})
}

// pendingButtons are the bar's count of the changes not applied yet and
// what is done with them. The keys are in the tooltips: labels short
// enough to scan.
func (v *Viewer) pendingButtons(applyLasted *ui.Signal[bool]) {
	applyWhy := func() string {
		v.ver.Get()
		return widgets.When(v.applying, "The changes are being applied")
	}
	ui.Show(func() bool {
		v.grid.editVer.Get()
		return v.grid.edits.count() > 0
	}, func() {
		ui.Text(func() string {
			v.grid.editVer.Get()
			n := v.grid.edits.count()
			return fmt.Sprintf("%d pending change%s", n, widgets.Plural(n))
		}).Style(style.FontWeight(style.Bold), widgets.FontSize(widgets.TextSmall), style.SingleLine(true), style.NoShrink(true)).
			Tooltip("Nothing is written until you review and apply.")
		undoWhy := func() string {
			v.grid.editVer.Get()
			return cmp.Or(applyWhy(), widgets.When(len(v.grid.undoStack) == 0, "Nothing to undo"))
		}
		widgets.OnClickTip(widgets.StatusButton("Undo"), keymap.HintFn("Undo the last change", keymap.Undo), undoWhy, func() {
			v.grid.undo()
		})
		widgets.OnClickTip(widgets.StatusButton("Discard All"), keymap.HintFn("Drop every pending change", keymap.Discard), applyWhy, v.discard)
	})
	ui.Show(func() bool {
		v.ver.Get()
		return v.applying && applyLasted.Get()
	}, func() {
		widgets.Appear(widgets.StatusButton("Stop").Key("stop-apply")).
			Tooltip("Stop before the next change: every change rolls back").
			OnClick(v.stopApply)
	})
	widgets.OnClickTip(widgets.StatusPrimaryButton("Review and Apply"), keymap.HintFn("Review the statements, then write them", keymap.Apply), applyWhy, func() {
		v.Review(nil)
	})
}
