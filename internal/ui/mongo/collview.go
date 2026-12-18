package mongo

import (
	"fmt"
	"slices"
	"strconv"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// View builds the tab: the find's bar, the documents' tools, the
// documents and the one chosen beside them, and the status of both.
func (t *CollectionTab) View() {
	a := t.a
	keys := func() bool { return a.KeysTo(t) }
	keymap.OnWhen(keymap.Apply, keys, t.Save)
	keymap.OnWhen(keymap.Discard, func() bool { return keys() && t.edits.count() > 0 }, t.Discard)
	keymap.OnWhen(keymap.Refresh, keys, t.Find)

	// Activating a cell (Enter or double-click) opens the chosen scalar for
	// editing or the document beside the rows instead of the grid's panel.
	ui.Watch(t.view.grid.ShowValue.Get, func(show, _ bool) {
		if show {
			t.view.grid.ShowValue.Set(false)
			t.openChosen()
		}
	})

	onGrid := func(gridEl ui.Element) {
		keymap.OnElement(gridEl, keymap.FetchNext, t.LoadMore)
		keymap.OnElement(gridEl, keymap.FetchAll, t.FetchAll)
		editable := func() bool { return t.readOnly() == "" }
		keymap.OnElementWhen(gridEl, keymap.AddRow, editable, func() { t.openInsert(nil) })
		keymap.OnElementWhen(gridEl, keymap.DuplicateRow, editable, t.duplicate)
		keymap.OnElementWhen(gridEl, keymap.DeleteRows, editable, t.deleteChosen)
		ui.DynamicOn(t.view.schemaVer.Get, func(uint64) {
			if rows := t.view.grid.RowsElement(); rows.Valid() {
				keymap.OnElement(rows, keymap.EditValue, t.openChosen)
				keymap.OnElement(rows, keymap.ValuePanel, func() { t.showDetail(t.view.chosen()) })
			}
		})
	}
	body := func() {
		t.view.body(a, t.treeRoots, onGrid)
	}
	hasDetail := func() bool {
		t.ver.Get()
		p := t.detail.Get()
		return p >= 0 && p < len(t.shownDocs())
	}

	ui.Column().Style(style.Grow(1)).Children(func() {
		t.findBar()
		ui.Show(func() bool {
			t.ver.Get()
			return t.inputErr != ""
		}, func() {
			widgets.NoticeBar(style.Palette.Danger, func() {
				ui.Text(func() string {
					t.ver.Get()
					return t.inputErr
				}).Style(widgets.FontSize(widgets.TextSmall), style.Shrink(1)).Selectable()
			}).Label("The find does not read")
		})
		t.toolsBar()
		ui.DynamicOn(func() string {
			t.ver.Get()
			return t.loadErr
		}, func(msg string) {
			if msg != "" {
				widgets.ErrorBanner(widgets.ErrorReport{Title: "Could not read the documents", Detail: msg}, a.ShowReport)
			}
		})
		ui.Show(hasDetail, func() {
			ui.SplitPercent(t.split, func() {
				ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(body)
			}, func() {
				t.detailView()
			}).Style(style.Grow(1))
		}, func() {
			ui.Column().Style(style.Grow(1)).Children(body)
		})
		t.statusBar()
	})
	t.dialogs()
}

// findBar is the filter, sort and projection, and Find.
func (t *CollectionTab) findBar() {
	c := ui.Current()
	field := func(key, label, placeholder string, value *ui.Signal[string], width float32) {
		sizeAttr := style.Grow(1)
		if width > 0 {
			sizeAttr = style.Of(style.Width(width), style.Shrink(1))
		}
		box := ui.Row().Key(key).Style(
			style.Gap(widgets.Space(widgets.SpaceSM)), style.Padding(widgets.Pad(0, widgets.SpaceSM)),
			style.Radius(func() float32 { return c.Theme().Radius }),
			style.Background(style.Palette.Surface),
			style.BorderWidth(1), style.BorderColor(style.Palette.Border),
			style.FocusWithin(style.BorderColor(style.Palette.Accent)),
			style.Align(style.Center),
			sizeAttr,
		)
		box.Children(func() {
			ui.Text(label).Style(widgets.FontSize(widgets.TextMeta), style.FontWeight(style.Bold), style.TextColor(widgets.MutedColor()), style.NoShrink(true))
			in := ui.TextInputBase(value).Placeholder(placeholder).OnSubmit(t.Find)
			in.Style(style.Font(widgets.MonoFont), style.Grow(1), style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceXXS))).Label(label)
			keymap.InterceptPending(in.Element)
			if key == "filter" {
				host.OnFocusTarget(t.a, host.FocusFilter, func() bool {
					if !t.a.KeysTo(t) {
						return false
					}
					in.Focus()
					return true
				})
			}
		})
	}
	savingWhy := func() string {
		t.ver.Get()
		return t.savingWhy()
	}
	widgets.Bar("Find", func() {
		widgets.EnvBadgeForSafety(host.ConnConfig(t.a, t.conn))
		field("filter", "FILTER", `{ status: "paid" }`, t.FilterIn, 0)
		field("sort", "SORT", "{ _id: -1 }", t.SortIn, 190)
		field("fields", "FIELDS", "{ name: 1 }", t.FieldsIn, 150)
		widgets.OnClick(
			widgets.LeadToolButton(widgets.IconPlay, "Find", "Find the documents matching the filter (Enter)", style.Palette.Success).Key("find"),
			savingWhy,
			t.Find,
		)
		widgets.OnClickTip(
			widgets.IconButton(widgets.IconRefresh, "Refresh").Key("refresh"),
			func() string {
				keymap.Version()
				return widgets.KeyLabel(keymap.Hint("Read the documents again", keymap.Refresh))
			},
			savingWhy,
			t.Find,
		)
	}).Style(style.Gap(widgets.Space(widgets.SpaceSM)))
}

// toolsBar switches the presentation and adds, duplicates and deletes
// documents. The buttons keep their place while the documents cannot be
// edited, and say why.
func (t *CollectionTab) toolsBar() {
	readOnly := func() string {
		t.ver.Get()
		return t.readOnly()
	}
	rowWhy := func() string {
		if why := readOnly(); why != "" {
			return why
		}
		if t.view.chosen() < 0 {
			return "Choose a document first"
		}
		return ""
	}
	widgets.Bar("Documents", func() {
		t.view.modeButtons()
		ui.Show(func() bool { return t.view.mode.Get() == showGrid }, func() {
			ui.Text(func() string {
				keymap.Version()
				return keymap.Hint("Nested values show compact; a double click opens one beside the rows", keymap.EditValue)
			}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1))
		})
		ui.Spacer()
		tool := func(key string, ic *ui.SVG, label string, tip func() string, why func() string, run func()) {
			widgets.OnClick(widgets.ToolButton(ic, label, tip).Key(key), why, run)
		}
		tool("insert", widgets.IconPlus, "Insert…", keymap.HintFn("Insert a document", keymap.AddRow), readOnly, func() { t.openInsert(nil) })
		tool("duplicate", widgets.IconCopy, "Duplicate", keymap.HintFn("Insert a copy of the chosen document", keymap.DuplicateRow), rowWhy, t.duplicate)
		tool("delete", widgets.IconTrash, "Delete", keymap.HintFn("Mark the chosen documents for deletion", keymap.DeleteRows), rowWhy, t.deleteChosen)
	})
}

// statusBar is the pending changes and what is done with them, and how
// many documents are read.
func (t *CollectionTab) statusBar() {
	c := ui.Current()
	hasPending := func() bool {
		t.ver.Get()
		return t.edits.count() > 0
	}
	// The status says the documents are being read already.
	readOnlyNote := func() string {
		t.ver.Get()
		ro := t.readOnly()
		return widgets.When(ro != beingRead, ro)
	}
	savingWhy := func() string {
		t.ver.Get()
		return t.savingWhy()
	}
	busyWhy := func() string {
		t.ver.Get()
		return t.busyWhy()
	}
	saveLasted := widgets.Lasted(func() time.Time {
		t.ver.Get()
		if t.saving {
			return t.saveStart
		}
		return time.Time{}
	})
	bar := ui.Row().Key("status").Style(
		style.Padding(widgets.PadStatusY, widgets.PadStatusX),
		style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.NoShrink(true),
		style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0),
		style.Dynamic(func() style.Attr {
			if hasPending() {
				return style.Background(widgets.PaletteFor(c).Modified)
			}
			return style.Attr{}
		}),
	)
	bar.Children(func() {
		ui.Show(hasPending, func() {
			ui.Text(func() string {
				t.ver.Get()
				return t.edits.summary()
			}).Style(style.FontWeight(style.Bold), widgets.FontSize(widgets.TextSmall), style.SingleLine(true), style.NoShrink(true)).
				Tooltip("Nothing is written until you save.")
			widgets.OnClickTip(
				widgets.StatusPrimaryButton("Save…").Key("save"),
				keymap.HintFn("Review the statements, then save them", keymap.Apply),
				busyWhy,
				t.Save,
			)
			widgets.OnClickTip(
				widgets.StatusButton("Discard").Key("discard"),
				keymap.HintFn("Drop every pending change", keymap.Discard),
				savingWhy,
				t.Discard,
			)
			widgets.StatusButton("Show Statements").Key("statements").Tooltip("The statements Save runs").OnClick(t.openStatements)
			ui.Show(saveLasted, func() {
				widgets.Appear(widgets.StatusButton("Stop").Key("stop-save")).Tooltip("Stop before the next change").OnClick(t.StopSave)
			})
		}, func() {
			ui.Show(func() bool { return readOnlyNote() != "" }, func() {
				ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Shrink(1), style.MinWidth(0)).Children(func() {
					ui.Icon(widgets.IconLock).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconSmall))
					ui.Text(func() string { return widgets.FirstLine(readOnlyNote()) }).
						Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1)).
						Tooltip(readOnlyNote)
				})
			})
		})
		ui.Spacer()
		statusText := func() string {
			t.ver.Get()
			n := len(t.read)
			status := widgets.Count(n, "document")
			switch {
			case t.loading && n == 0:
				status = "Reading the documents…"
			case t.total >= 0 && !t.done:
				status = fmt.Sprintf("%s of %s documents", strconv.Itoa(n), widgets.HumanCount(t.total))
			case !t.done:
				status += " loaded"
			}
			return status
		}
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
			ui.Text(statusText).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
			ui.Show(func() bool {
				t.ver.Get()
				return len(t.read) > 0 || !t.loading
			}, func() {
				ui.Text(func() string {
					t.ver.Get()
					return "in " + widgets.FormatDuration(t.elapsed)
				}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true)).
					Tooltip("The time the documents took to read")
			})
			ui.Show(func() bool {
				t.ver.Get()
				return !t.done && t.cursor != nil
			}, func() {
				widgets.OnClickTip(
					widgets.Appear(widgets.StatusButton("Load More").Key("load-more")),
					keymap.HintFn("Read the next documents", keymap.FetchNext),
					busyWhy,
					t.LoadMore,
				)
				ui.Show(func() bool {
					t.ver.Get()
					return t.fetchingAll
				}, func() {
					widgets.Appear(widgets.StatusButton("Stop").Key("fetch-all")).Tooltip("Stop after the page being read").OnClick(t.StopFetchAll)
				}, func() {
					widgets.OnClickTip(
						widgets.Appear(widgets.StatusButton("Fetch All").Key("fetch-all")),
						keymap.HintFn("Read every document", keymap.FetchAll),
						busyWhy,
						t.FetchAll,
					)
				})
			})
		})
	})
}

// tint colours the cells of the pending changes: a new document's, a
// deleted one's, and a changed field's.
func (t *CollectionTab) tint(row, col int, pal *widgets.Palette) (style.Color, bool) {
	switch {
	case row >= len(t.read):
		return pal.Inserted, true
	case t.edits.deleted[row]:
		return pal.Deleted, true
	}
	d, ok := t.edits.changed[row]
	if !ok || col >= len(t.view.cols) {
		return style.Transparent, false
	}
	key := t.view.cols[col].name
	was, err1 := t.read[row].LookupErr(key)
	now, err2 := d.LookupErr(key)
	if (err1 != nil) != (err2 != nil) || err1 == nil && !sameValue(was, now) {
		return pal.Modified, true
	}
	return style.Transparent, false
}

// treeRoots are the documents shown as a tree, each with what it was
// before its edit.
func (t *CollectionTab) treeRoots() []treeRoot {
	shown := t.shownDocs()
	roots := plainRoots(shown)
	for i := range roots {
		if d, ok := t.edits.changed[i]; ok && i < len(t.read) {
			roots[i].doc, roots[i].was = d, t.read[i]
		}
	}
	return roots
}

// openChosen opens the chosen cell: a nested value beside the rows, a
// scalar in its editor, or the document when it cannot be edited.
func (t *CollectionTab) openChosen() {
	place := t.view.chosen()
	if place < 0 {
		return
	}
	col := t.chosenColumn()
	if col < 0 {
		t.showDetail(place)
		return
	}
	key := t.view.cols[col].name
	v, err := t.shownDocs()[place].LookupErr(key)
	nested := err == nil && (v.Type == bson.TypeEmbeddedDocument || v.Type == bson.TypeArray)
	if nested || t.readOnly() != "" || t.edits.deleted[place] {
		t.showDetail(place)
		return
	}
	t.openFieldEdit(place, key)
}

// chosenColumn is the chosen cell's column, -1 for none.
func (t *CollectionTab) chosenColumn() int {
	cols := t.view.grid.Cells().Peek().Cursor
	if i, err := strconv.Atoi(cols); err == nil && i >= 0 && i < len(t.view.cols) {
		return i
	}
	return -1
}

// showDetail shows the document at place beside the rows.
func (t *CollectionTab) showDetail(place int) {
	if place < 0 || place == t.detail.Peek() {
		return
	}
	t.confirmDiscardDetail(func() {
		t.resetDetailSync()
		t.detailErr.Set("")
		t.detail.Set(place)
	})
}

// deleteChosen marks the documents chosen for deletion, or keeps them
// when they all are; a new one chosen goes.
func (t *CollectionTab) deleteChosen() {
	if t.refused(t.readOnly()) {
		return
	}
	rows := t.view.grid.SelectedRows(&t.view.src)
	restore := true
	for _, r := range rows {
		if r < len(t.read) && !t.edits.deleted[r] {
			restore = false
		}
	}
	apply := func() {
		var gone []int
		for _, r := range rows {
			switch {
			case r >= len(t.read):
				gone = append(gone, r-len(t.read))
			case restore:
				delete(t.edits.deleted, r)
			default:
				t.edits.deleted[r] = true
			}
		}
		prevChosen := t.view.chosen()
		slices.Sort(gone)
		for _, j := range slices.Backward(gone) {
			t.edits.inserted = slices.Delete(t.edits.inserted, j, j+1)
		}
		t.edits.gen++
		if len(gone) > 0 {
			if d := t.detail.Peek(); d >= len(t.read) {
				removedBefore := 0
				removed := false
				for _, j := range gone {
					p := len(t.read) + j
					if p == d {
						removed = true
					} else if p < d {
						removedBefore++
					}
				}
				if removed {
					t.clearDetail()
				} else if removedBefore > 0 {
					t.detail.Set(d - removedBefore)
				}
			}
			if f := t.field.Peek(); f != nil && f.place >= len(t.read) {
				t.field.Set(nil)
			}
			t.syncViewSelection(prevChosen, len(t.read), 0)
		}
		t.bump()
	}
	d := t.detail.Peek()
	if d >= 0 && slices.Contains(rows, d) && (d >= len(t.read) || !restore) {
		t.confirmDiscardDetail(func() {
			t.resetDetailText()
			apply()
		})
		return
	}
	apply()
}

// duplicate opens the insert dialog on a copy of the chosen document,
// without its _id.
func (t *CollectionTab) duplicate() {
	place := t.view.chosen()
	if place < 0 {
		return
	}
	var doc bson.D
	for _, e := range elementsOf(t.shownDocs()[place]) {
		if e.Key != "_id" {
			doc = append(doc, e)
		}
	}
	t.openInsert(doc)
}
