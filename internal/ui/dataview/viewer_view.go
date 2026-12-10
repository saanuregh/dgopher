package dataview

import (
	"fmt"
	"strconv"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// BarsHeight is the room a Viewer's toolbar, header and edit bar take
// above and below its rows, for an owner that makes it as tall as they
// are, as a notebook's cell does.
const BarsHeight = 96

// View draws the rows with their toolbar, bars and edit bar.
func (v *Viewer) View(c *ui.Context) {
	a := v.a
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	readOnly := v.readOnlyReason()
	if v.loading && readOnly == "" {
		// A page landing would number a row added meanwhile as a read
		// one, and a reload drops the edits.
		readOnly = readingRows
	}
	v.grid.readOnly = readOnly
	v.maskColumns()
	if v.applying {
		v.grid.readOnly = applyingChanges // no edit may slip in between
	}
	// Released, as a result a run replaces shown until the new one comes,
	// it takes no key.
	keys := !v.released && (v.source.Keys == nil || v.source.Keys())
	v.grid.keys = keys
	pressed := func(id string) bool { return keys && keymap.Pressed(c, id) }
	listed := func(id string) bool { return keymap.ListPressed(c, &v.grid.List, id) }
	if pressed(keymap.Apply) {
		v.Review(nil)
	}
	switch {
	case pressed(keymap.Discard) && v.grid.edits.count() > 0:
		// DBeaver's Cancel: the pending changes go; without any, a refresh.
		v.discard()
	case pressed(keymap.Discard) || pressed(keymap.Refresh):
		v.RequestReload()
	case listed(keymap.FetchNext) && !v.done:
		// A page may not come between pending changes and their rows:
		// asked, the rows are read again after the changes go.
		if v.grid.edits.count() == 0 {
			v.fetchMore()
		} else {
			v.CheckPending(v.reload, nil)
		}
	case listed(keymap.FetchAll) && !v.done:
		v.FetchAll()
	case listed(keymap.FollowKey):
		v.followKey()
	case listed(keymap.PickReference):
		v.pickRef()
	case listed(keymap.Export):
		OpenExport(a, v.exportSource())
	case pressed(keymap.ToggleChart):
		v.showChart = !v.showChart
	}
	ui.Row(c).BorderWidth(0, 0, 1, 0).BorderColor(th.Border).Children(func() {
		if v.source.Lead != nil {
			v.source.Lead(c)
		}
		widgets.Bar(c, "Data", func() {
			divider := func() { ui.Divider(c).Margin(0, 4) }
			refreshTip := keymap.Hint("Read the rows again", keymap.Discard)
			if !v.source.Reads {
				refreshTip = keymap.Hint("Run the statement again, once confirmed", keymap.Discard)
			}
			// Refresh reads the rows again under the WHERE: it ends its box.
			refresh := func() {
				if widgets.IconButton(c, widgets.IconRefresh, "Refresh").Tooltip(widgets.KeyLabel(refreshTip)).Clicked() {
					v.RequestReload()
				}
			}
			// ⌘L focuses the WHERE, then, pressed there, the quick filter.
			whereFocused := false
			box := ui.Row(c).Gap(6).Grow(1).Padding(0, 6).Radius(th.Radius).Background(th.Surface).Border(1, th.Border)
			box.Children(func() {
				ui.Icon(c, widgets.IconFilter).TextColor(pal.Muted).FontSize(widgets.IconMedium)
				placeholder := writesNotReread
				if v.source.Reads {
					// The keyword the filter goes after, as the statement would
					// read, and an example in the place of the condition.
					// Faint while there is no filter, so that an empty box does
					// not read as one applied.
					kw := pal.Syntax[sqltext.Keyword].Alpha(0.4)
					if v.whereIn != "" || v.where != "" {
						kw = kw.Alpha(0.8)
					}
					ui.Text(c, "WHERE").Font(widgets.MonoFont).FontSize(widgets.TextBody).TextColor(kw)
					placeholder = "e.g. status = 'active'"
				}
				cb := ui.ComboboxBase(c, &v.whereIn)
				in := cb.Input.Font(widgets.MonoFont).FontSize(widgets.TextBody).Placeholder(placeholder).Grow(1).Padding(4, 2).Label("Filter")
				if !v.source.Reads {
					in.Disabled(true).Tooltip(writesNotReread)
					refresh()
					return
				}
				_, caret := in.TextAnchorCaret()
				suggestions := filterSuggestions(v.dialect(), v.whereIn, caret, v.src.Cols, filterHistory(v.source.Conn.Project, v.historyKey()))
				cb.Popup(func(panel ui.Element) {
					panel.Padding(4).Background(th.Background).Border(1, th.Border).Radius(widgets.RadiusMedium).MaxHeight(260)
					for _, s := range suggestions {
						item := cb.Item(s).Padding(4, 8).Radius(widgets.RadiusSmall)
						if item.Highlighted() {
							item.Background(widgets.ChosenRow(c))
						}
						item.Children(func() { ui.Text(c, s).Font(widgets.MonoFont).FontSize(widgets.TextBody).SingleLine() })
					}
				})
				if s, ok := cb.Chosen(); ok {
					// As an edit, which puts the caret after the name.
					in.ReplaceText(completeFilter(v.dialect(), v.whereIn, caret, s, v.src.Cols))
				}
				if in.Submitted() {
					if v.historyKey() != "" {
						rememberFilter(v.source.Conn.Project, v.historyKey(), v.whereIn)
					}
					// Typed, the filter is the user's: the menu's are in it.
					typed := v.whereIn
					v.setFilter(func() {
						v.where, v.typedWhere, v.menuFilters = typed, typed, nil
						v.whereIn, v.count = typed, -1
					})
				}
				whereFocused = in.Focused()
				if whereFocused {
					box.Border(1, th.Accent)
				}
				if want := a.FocusWant(); *want == "filter" && keys && !whereFocused && in.Focus().Focused() {
					*want = ""
				}
				if v.where != "" && widgets.Appear(widgets.IconButton(c.Key("clear-filter"), widgets.IconX, "Clear the filter")).Clicked() {
					v.clearFilters(-1)
				}
				build := widgets.ToggleIconButton(c, widgets.IconListFilter, "Build a filter from conditions", v.builder != nil)
				if widgets.Clicked(build, widgets.When(len(v.src.Cols) == 0, "The columns are not read yet")) {
					if v.builder == nil {
						v.builder = v.newFilterBuilder()
					} else {
						v.builder = nil
					}
				}
				refresh()
			})
			quick := widgets.SearchBox(c, &v.grid.Filter, "Filter rows", 150)
			quick.Tooltip("Filter the rows already read, without asking the server")
			if want := a.FocusWant(); *want == "filter" && keys && (!v.source.Reads || whereFocused) && quick.Focus().Focused() {
				*want = ""
			}
			divider()
			v.presentationButtons(c)
			divider()
			if widgets.IconButton(c, widgets.IconDownload, "Export…").Tooltip(widgets.KeyLabel(keymap.Hint("Export the rows", keymap.Export))).Clicked() {
				OpenExport(a, v.exportSource())
			}
			widgets.IconButton(c, widgets.IconCompare, "Compare").Tooltip("Compare these rows with another result's or another table's").Menu(v.compareMenu)
			divider()
			// The panels open at the right: their switch is there too.
			if widgets.ToggleIconButton(c, widgets.IconSidebar, "Value Panel", v.grid.ShowValue).Tooltip(keymap.Hint("Show the chosen value, and more of the rows, in a panel at the right", keymap.ValuePanel)).Clicked() {
				v.grid.ShowValue = !v.grid.ShowValue
			}
		}).Grow(1).BorderWidth(0, 0, 0, 0)
		if v.source.Trail != nil {
			v.source.Trail(c)
		}
	})
	if v.builder != nil && v.source.Reads && len(v.src.Cols) > 0 {
		v.builderView(c)
	}
	if v.source.Bars != nil {
		v.source.Bars(c)
	}
	// Without a grid drawn, a wish to focus it goes: left, another tab's
	// grid would take it later.
	noGrid := func() {
		if *a.FocusWant() == "results" && keys {
			*a.FocusWant() = ""
		}
	}
	if v.err != "" && v.src.Cols == nil {
		r := widgets.ErrorReport{Title: "Could not read the rows", Hint: v.errHint, Detail: v.err}
		if v.where != "" {
			r.Actions = []widgets.ErrorAction{
				{Label: "Edit Filter", Run: func() { *a.FocusWant() = "filter" }},
				{Label: "Clear Filter", Run: func() { v.clearFilters(-1) }},
			}
		}
		widgets.ErrorBanner(c, r, v.a.ShowReport)
		ui.Spacer(c)
		noGrid()
		return
	}
	if v.err != "" {
		// The rows below are those of before: the read that failed, as
		// with a mistyped filter, changed nothing.
		widgets.NoticeBar(c, th.Danger, func() {
			ui.Text(c, "Could not read the rows: "+widgets.FirstLine(v.err)+". The rows shown are those read before.").Grow(1).Shrink(1).Selectable().Tooltip(v.err)
			if ui.Button(c, "Details").Clicked() {
				v.a.ShowReport(widgets.ErrorReport{Title: "Could not read the rows", Hint: v.errHint, Detail: v.err})
			}
		})
	}
	if v.src.Cols == nil {
		if v.loading {
			widgets.Skeleton(c, v.loadStarted)
		} else {
			ui.Spacer(c)
		}
		noGrid()
		return
	}
	// DBeaver's smart order: the server sorts while rows remain to be
	// read, or were left unread, the grid once all are. The rows of a
	// statement that writes are not read again.
	v.grid.serverSort = (!v.done || v.truncated) && v.source.Reads
	if v.showChart {
		if s := v.chartAsked; s != nil && len(v.src.Cols) > 0 {
			v.chart.Use(*s, &v.src)
			v.chartAsked = nil
		}
		ChartView(c, &v.chart, &v.src)
		noGrid()
	} else {
		v.grid.reading = v.loading
		v.grid.View(c, a, &v.src)
		if *a.FocusWant() == "results" && keys {
			if v.grid.SelRow < 0 && len(v.src.Rows) > 0 {
				v.grid.SelRow = 0
			}
			if v.grid.List.Focus(c) {
				*a.FocusWant() = ""
			}
		}
	}
	if v.grid.sortChanged {
		v.grid.sortChanged = false
		restore := func() {
			v.grid.sort = v.sortRead
			v.grid.orderKey = ""
		}
		switch {
		case !v.grid.serverSort:
		case v.sortsSharedName():
			restore()
			v.a.ShowError("Cannot sort on the server", "Another column of the result has the same name, which the server cannot tell apart. Read every row (Fetch All) to sort them here.")
		default:
			v.CheckPending(v.reload, restore)
		}
	}
	// Rows past those read wait for the pending changes: scrolled to
	// them, the status says so.
	heldBack := false
	if !v.done && !v.loading {
		if _, last := v.grid.List.Visible(); last >= len(v.src.Rows)-50 {
			heldBack = v.grid.pendingCount() > 0
			v.fetchMore()
		}
	}
	pending := v.grid.edits.count()
	bar := ui.Row(c).Padding(widgets.PadStatusY, widgets.PadStatusX).Gap(8).BorderWidth(1, 0, 0, 0).BorderColor(th.Border)
	if pending > 0 {
		// As the cells changed are: what is not written yet shows.
		bar.Background(pal.Modified)
	}
	bar.Children(func() {
		if v.source.Note != nil {
			v.source.Note(c)
		}
		v.editButtons(c, readOnly)
		if readOnly == "" {
			readOnly = v.grid.readOnlyCols[v.grid.selCol]
		}
		switch {
		case pending > 0:
			v.pendingButtons(c, pending)
		case readOnly != "" && !passing(readOnly):
			ui.Row(c).Gap(4).Shrink(1).MinWidth(0).Children(func() {
				ui.Icon(c, widgets.IconLock).TextColor(pal.Muted).FontSize(widgets.IconSmall)
				ui.Text(c, widgets.FirstLine(readOnly)).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(1).Tooltip(readOnly)
				if strings.Contains(readOnly, "virtual key") && ui.Link(c, "Define a Virtual Key…", "").FontSize(widgets.TextSmall).Clicked() {
					openKeyForm(a, v)
				}
			})
		}
		ui.Spacer(c)
		if stats := v.grid.SelectionStats(&v.src); stats != "" {
			ui.Text(c, stats).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(1).Selectable()
		}
		// One phrase: "500 of ≈2.5k rows loaded", the count or the
		// estimate of the table's rows its total.
		n := len(v.src.Rows)
		total := ""
		switch {
		case !v.source.Reads:
		case v.count >= 0:
			total = strconv.FormatInt(v.count, 10)
		case v.count < 0 && !v.counting && !v.source.Wrap && v.source.Table.Rows >= 0 && v.where == "":
			total = "≈" + widgets.HumanCount(v.source.Table.Rows)
		}
		status := widgets.Count(n, "row")
		if total != "" {
			status = fmt.Sprintf("%d of %s rows", n, total)
		}
		switch {
		case v.truncated && n < db.MaxRows:
			status += ": the next statement closed this result; run it alone to read every row"
		case v.truncated:
			status += " (limit reached: add a LIMIT or export)"
		case heldBack:
			status += " loaded · " + pendingHoldsRows
		case !v.done:
			status += " loaded"
		}
		if v.grid.Filter != "" {
			status = fmt.Sprintf("%d matching · %s", len(v.grid.Order), status)
		}
		// The phrase, then what more there is to do with the rows.
		ui.Row(c).Gap(6).Children(func() {
			muted := func(s string) ui.Element { return ui.Text(c, s).FontSize(widgets.TextSmall).TextColor(pal.Muted) }
			// The time ends the phrase, a word's space after it.
			ui.Row(c).Gap(4).Children(func() {
				muted(status)
				if !v.truncated {
					muted("in " + widgets.FormatDuration(v.elapsed)).Tooltip("The time the rows took to read")
				}
			})
			// One button for Fetch All, there while pages are read, turning
			// to Stop once fetching every row lasts.
			switch {
			case v.fetchingAll && widgets.Lasted(c, v.fetchStarted):
				if widgets.Appear(widgets.StatusButton(c.Key("fetch-all"), "Stop")).Tooltip("Stop after the page being read; Fetch All goes on from there").Clicked() {
					v.stopFetchAll()
				}
			case !v.done || v.fetchingAll:
				fetch := widgets.Appear(widgets.StatusButton(c.Key("fetch-all"), "Fetch All")).Tooltip(keymap.Hint("Fetch every row", keymap.FetchAll))
				if widgets.Clicked(fetch, widgets.When(v.loading || v.fetchingAll, "The rows are being read")) {
					v.FetchAll()
				}
			}
			switch {
			// A query's result has no table whose rows a count would add to.
			case !v.source.Reads || v.count >= 0 || v.source.CountOnSession:
			case v.counting:
				// Count turns to Stop, in place, once the count lasts.
				if !widgets.Lasted(c, v.countStarted) {
					widgets.Unavailable(widgets.Appear(widgets.StatusButton(c.Key("count"), "Count")), "The rows are being counted")
					break
				}
				stop := widgets.Appear(widgets.StatusButton(c.Key("count"), "Stop"))
				why := v.countStopRefusal()
				if widgets.Unavailable(stop.Tooltip("Stop the count"), why).Clicked() && why == "" && v.countStop != nil {
					v.countStop()
				}
			default:
				if widgets.Appear(widgets.StatusButton(c.Key("count"), "Count")).Tooltip("Count every row on the server").Clicked() {
					v.countRows()
				}
			}
		})
	})
}

// editButtons are the bar's buttons that add, duplicate and delete rows.
// They keep their place while the rows cannot be edited, as while they are
// read, and say why: shown only once they could, they would move the bar
// a moment after every run.
func (v *Viewer) editButtons(c *ui.Context, readOnly string) {
	rowWhy := readOnly
	if rowWhy == "" && v.grid.SelRow < 0 {
		rowWhy = "Choose a row first"
	}
	pressed := func(b ui.Element, hint, why string) bool {
		return widgets.Unavailable(b.Tooltip(hint), why).Clicked() && why == ""
	}
	if pressed(widgets.IconButton(c, widgets.IconPlus, "Add Row"), keymap.Hint("Add a row", keymap.AddRow), readOnly) {
		v.grid.addRow(&v.src)
	}
	duplicate := keymap.Hint("Duplicate the chosen row", keymap.DuplicateRow)
	if pressed(widgets.IconButton(c, widgets.IconCopy, duplicate), duplicate, rowWhy) {
		if rows := v.grid.selectedRows(&v.src); len(rows) > 0 {
			v.grid.duplicateRow(&v.src, rows[0], v.grid.keyCols)
		}
	}
	if pressed(widgets.IconButton(c, widgets.IconTrash, "Delete"), keymap.Hint("Mark the chosen rows for deletion", keymap.DeleteRows), rowWhy) {
		v.grid.deleteSelected(&v.src)
	}
}

// pendingButtons are the bar's count of the n changes not applied yet and
// what is done with them. The keys are in the tooltips: labels short
// enough to scan.
func (v *Viewer) pendingButtons(c *ui.Context, n int) {
	ui.Text(c, fmt.Sprintf("%d pending change%s", n, widgets.Plural(n))).Bold().FontSize(widgets.TextSmall).SingleLine().Shrink(0).
		Tooltip("Nothing is written until you review and apply.")
	undoWhy := ""
	if len(v.grid.undoStack) == 0 {
		undoWhy = "Nothing to undo"
	}
	undo := widgets.StatusButton(c, "Undo").Tooltip(keymap.Hint("Undo the last change", keymap.Undo))
	if widgets.Unavailable(undo, undoWhy).Clicked() && undoWhy == "" {
		v.grid.undo()
	}
	if widgets.StatusButton(c, "Discard All").Tooltip(keymap.Hint("Drop every pending change", keymap.Discard)).Clicked() {
		v.discard()
	}
	if v.applying && widgets.Lasted(c, v.applyStarted) &&
		widgets.Appear(widgets.StatusButton(c.Key("stop-apply"), "Stop")).Tooltip("Stop before the next change: every change rolls back").Clicked() {
		v.stopApply()
	}
	applyWhy := ""
	if v.applying {
		applyWhy = "The changes are being applied"
	}
	apply := widgets.StatusPrimaryButton(c, "Review and Apply").Tooltip(keymap.Hint("Review the statements, then write them", keymap.Apply))
	if widgets.Unavailable(apply, applyWhy).Clicked() && applyWhy == "" {
		v.Review(nil)
	}
}

// sortsSharedName reports whether the order chosen sorts by a column
// whose name another column shares.
func (v *Viewer) sortsSharedName() bool {
	for _, k := range sortKeys(v.grid.sort, len(v.src.Cols)) {
		if idx, _ := strconv.Atoi(k.Column); v.sharedName(idx) {
			return true
		}
	}
	return false
}

// writesNotReread says why the rows of a statement that writes are not
// filtered, counted or sorted on the server.
const writesNotReread = "The statement changes the database: its rows are not read again to filter, count or sort them"

// rowsReadShown are the rows read, in the grid's order and through its
// filters, as an export of the rows read writes them.
func (v *Viewer) rowsReadShown() [][]any {
	var rows [][]any
	for _, r := range v.grid.ViewOrder(&v.src) {
		if r < len(v.src.Rows) {
			rows = append(rows, v.src.Rows[r])
		}
	}
	return rows
}

// rowsReadShownCount counts rowsReadShown without building it.
func (v *Viewer) rowsReadShownCount() int {
	n := 0
	for _, r := range v.grid.ViewOrder(&v.src) {
		if r < len(v.src.Rows) {
			n++
		}
	}
	return n
}
