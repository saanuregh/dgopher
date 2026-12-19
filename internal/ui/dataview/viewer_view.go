package dataview

import (
	"strconv"
	"unicode/utf8"

	"dgopher/internal/keymap"
	"dgopher/internal/sqltext"
	"dgopher/internal/ui/chart"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// BarsHeight is the room a Viewer's toolbar, header and edit bar take
// above and below its rows, for an owner that makes it as tall as they
// are, as a notebook's cell does.
const BarsHeight = 96

// View draws the rows with their toolbar, bars and edit bar.
func (v *Viewer) View() {
	c := ui.Current()
	a := v.a

	// Self-subscribe to live settings and connection config changes (including
	// changes that happened while this view was unmounted in a background tab).
	host.OnSettingsChange(a, &v.syncedSettings, v.SyncSettings)
	ui.Watch(func() uint64 { return a.TrackConn(v.source.Conn) }, func(ver, _ uint64) {
		if ver == v.syncedConn {
			return
		}
		v.syncedConn = ver
		v.bump()
	})

	keymap.OnWhen(keymap.Apply, v.keysActive, func() {
		v.Review(nil)
	})
	keymap.OnWhen(keymap.Discard, v.keysActive, func() {
		if v.grid.edits.count() > 0 {
			// DBeaver's Cancel: the pending changes go; without any, a refresh.
			if !v.applying {
				v.discard()
			}
			return
		}
		v.RequestReload()
	})
	keymap.OnWhen(keymap.Refresh, v.keysActive, func() {
		v.RequestReload()
	})
	keymap.OnWhen(keymap.ToggleChart, v.keysActive, func() {
		v.showChart.Set(!v.showChart.Peek())
	})

	// Check for near-end pagination when rows land or pending edits clear.
	type pageKey struct {
		rows, pending int
		loading, done bool
	}
	ui.Watch(func() pageKey {
		v.ver.Get()
		v.grid.editVer.Get()
		return pageKey{rows: len(v.src.Rows), pending: v.grid.edits.count(), loading: v.loading, done: v.done}
	}, func(next, _ pageKey) {
		if !next.done && !next.loading && v.src.Cols != nil {
			c.Post(v.checkNearEnd)
		}
	})

	host.OnFocusTarget(a, host.FocusResults, func() bool {
		return v.focusResults()
	})
	if req := ui.Untrack(a.FocusRequest); req.Seq != 0 && req.Target == host.FocusResults {
		c.Post(func() {
			if cur := ui.Untrack(a.FocusRequest); cur.Seq == req.Seq && v.focusResults() {
				a.ClearFocus(req.Seq)
			}
		})
	}

	v.toolbar()
	type builderKey struct {
		b       *filterBuilder
		hasCols bool
	}
	ui.DynamicOn(func() builderKey {
		v.ver.Get()
		return builderKey{b: v.builder.Get(), hasCols: v.source.Reads && len(v.src.Cols) > 0}
	}, func(k builderKey) {
		if k.b != nil && k.hasCols {
			v.builderView(k.b)
		}
	})
	if v.source.Bars != nil {
		v.source.Bars()
	}

	hasCols := func() bool {
		v.ver.Get()
		return v.src.Cols != nil
	}
	ui.Show(hasCols, func() {
		ui.Show(func() bool {
			v.ver.Get()
			return v.err != ""
		}, func() {
			// The rows below are those of before: the read that failed, as
			// with a mistyped filter, changed nothing.
			widgets.NoticeBar(style.Palette.Danger, func() {
				ui.Text(func() string {
					v.ver.Get()
					return "Could not read the rows: " + widgets.FirstLine(v.err) + ". The rows shown are those read before."
				}).Style(style.Grow(1), style.Shrink(1)).Selectable().Tooltip(func() string {
					v.ver.Get()
					return v.err
				})
				ui.Button("Details").OnClick(func() {
					v.a.ShowReport(widgets.ErrorReport{Title: "Could not read the rows", Hint: v.errHint, Detail: v.err})
				})
			})
		})
		v.body()
		v.statusBar()
	}, func() {
		v.emptyState()
	})
}

func (v *Viewer) focusResults() bool {
	if !v.keysActive() {
		return false
	}
	if v.src.Cols == nil || v.showChart.Peek() {
		// Drop the wish while no grid is drawn so another tab's grid cannot
		// take it later.
		return true
	}
	if v.grid.selRowPeek() < 0 && len(v.src.Rows) > 0 {
		v.grid.SetSelRow(&v.src, 0)
	}
	return v.grid.FocusRows()
}

// attachGridKeys attaches Viewer-level shortcuts that fire when the grid rows
// hold keyboard focus.
func (v *Viewer) attachGridKeys(rows ui.Element) {
	keymap.OnElementWhen(rows, keymap.FetchNext, func() bool { return !v.done }, func() {
		// A page may not come between pending changes and their rows:
		// asked, the rows are read again after the changes go.
		if v.grid.edits.count() == 0 {
			v.fetchMore()
		} else {
			v.CheckPending(v.reload, nil)
		}
	})
	keymap.OnElementWhen(rows, keymap.FetchAll, func() bool { return !v.done }, func() {
		v.FetchAll()
	})
	keymap.OnElement(rows, keymap.FollowKey, func() {
		v.followKey()
	})
	keymap.OnElement(rows, keymap.PickReference, func() {
		v.pickRef()
	})
	keymap.OnElement(rows, keymap.Export, func() {
		OpenExport(v.a, v.exportSource())
	})
}

// toolbar is the row above the rows: the WHERE box, the quick filter and
// the buttons on the rows.
func (v *Viewer) toolbar() {
	c := ui.Current()
	a := v.a
	var whereIn, quick *ui.TextInputElement

	ui.Row().Style(style.NoShrink(true), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		if v.source.Lead != nil {
			v.source.Lead()
		}
		widgets.Bar("Data", func() {
			divider := func() { ui.Divider().Style(style.Margin(0, 4)) }
			whereIn = v.whereBox()
			quick = widgets.SearchBox(v.grid.Filter, "Filter rows", 150)
			keymap.InterceptPending(quick.Element)
			quick.Tooltip("Filter the rows already read, without asking the server")
			divider()
			v.presentationButtons()
			divider()
			widgets.IconButton(widgets.IconDownload, "Export…").
				Tooltip(func() string {
					keymap.Version()
					return widgets.KeyLabel(keymap.Hint("Export the rows", keymap.Export))
				}).
				OnClick(func() { OpenExport(a, v.exportSource()) })
			widgets.IconButton(widgets.IconCompare, "Compare").
				Tooltip("Compare these rows with another result's or another table's").
				Menu(v.compareMenu)
			divider()
			// The panels open at the right: their switch is there too.
			widgets.ToggleIconButton(widgets.IconSidebar, "Value Panel", v.grid.ShowValue).
				Tooltip(keymap.HintFn("Show the chosen value, and more of the rows, in a panel at the right", keymap.ValuePanel)).
				OnClick(func() { v.grid.ShowValue.Set(!v.grid.ShowValue.Peek()) })
		}).Style(style.Grow(1), style.BorderWidth(0, 0, 0, 0))
		if v.source.Trail != nil {
			v.source.Trail()
		}
	})

	focusFilter := func() bool {
		if !v.keysActive() {
			return false
		}
		// ⌘L focuses the WHERE, then, pressed there, the quick filter.
		if v.source.Reads && whereIn != nil && !whereIn.Focused() {
			whereIn.Focus()
			return true
		}
		if quick != nil {
			quick.Focus()
			return true
		}
		return false
	}
	host.OnFocusTarget(a, host.FocusFilter, focusFilter)
	if req := ui.Untrack(a.FocusRequest); req.Seq != 0 && req.Target == host.FocusFilter {
		c.Post(func() {
			if cur := ui.Untrack(a.FocusRequest); cur.Seq == req.Seq && focusFilter() {
				a.ClearFocus(req.Seq)
			}
		})
	}
}

// whereBox draws the WHERE filter's box, which Refresh ends, and returns its
// input element when filtering on the server is enabled.
func (v *Viewer) whereBox() *ui.TextInputElement {
	c := ui.Current()
	refreshMsg := "Read the rows again"
	if !v.source.Reads {
		refreshMsg = "Run the statement again, once confirmed"
	}
	// Refresh reads the rows again under the WHERE: it ends its box.
	refresh := func() {
		widgets.IconButton(widgets.IconRefresh, "Refresh").
			Tooltip(func() string {
				keymap.Version()
				return widgets.KeyLabel(keymap.Hint(refreshMsg, keymap.Discard))
			}).
			OnClick(v.RequestReload)
	}

	var in *ui.TextInputElement
	box := ui.Row().Style(
		style.Gap(widgets.Space(widgets.SpaceSM)), style.Grow(1), style.Padding(widgets.Pad(0, widgets.SpaceSM)),
		style.Radius(func() float32 { return c.Theme().Radius }),
		style.Background(style.Palette.Surface),
		style.BorderWidth(1), style.BorderColor(style.Palette.Border),
		style.FocusWithin(style.BorderColor(style.Palette.Accent)),
	)
	box.Children(func() {
		ui.Icon(widgets.IconFilter).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconMedium))
		placeholder := writesNotReread
		if v.source.Reads {
			// The keyword the filter goes after, as the statement would
			// read, and an example in the place of the condition.
			// Muted while there is no filter so an empty box does not
			// read as one applied; accented once a filter is present.
			ui.Text("WHERE").Style(
				style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody),
				style.TextColor(func() style.Color {
					v.ver.Get()
					th := c.Theme()
					if v.whereIn.Get() != "" || v.where != "" {
						return widgets.LabelInk(widgets.PaletteFor(c).Syntax[sqltext.Keyword], th.Surface)
					}
					return th.TextMuted
				}),
			)
			placeholder = "e.g. status = 'active'"
		}
		cb := ui.ComboboxBase(v.whereIn)
		in = cb.Input
		in.Placeholder(placeholder).Label("Filter").Style(
			style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody),
			style.Grow(1), style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceXXS)),
		)
		keymap.InterceptPending(in.Element)
		if !v.source.Reads {
			in.ReadOnly(true).Tooltip(writesNotReread).Style(style.TextColor(widgets.MutedColor()), ui.LiveOpacity(0.75))
			refresh()
			return
		}
		cb.Popup(func(panel ui.Element) {
			panel.Style(
				style.Padding(widgets.Pad(widgets.SpaceXS)), style.Background(style.Palette.Background),
				style.BorderWidth(1), style.BorderColor(style.Palette.Border),
				style.Radius(widgets.RadiusMedium), style.MaxHeight(260),
			)
			widgets.ChosenRows(func() {
				ui.Dynamic(func() {
					v.ver.Get()
					text := v.whereIn.Get()
					_, caret := in.TextSelection()
					suggestions := filterSuggestions(v.dialect(), text, caret, v.src.Cols, filterHistory(v.source.Conn.Project, v.historyKey()))
					runes := []rune(text)
					for _, sug := range suggestions {
						start, end, ins := completeFilter(v.dialect(), text, caret, sug, v.src.Cols)
						spliced := string(runes[:start]) + ins + string(runes[end:])
						caretAfter := start + utf8.RuneCountInString(ins)
						item := cb.Item(spliced).Style(
							style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM)), style.Radius(widgets.RadiusSmall),
							style.Checked(style.Background(style.Palette.Accent)),
						)
						item.OnClick(func() {
							in.SetTextSelection(caretAfter, caretAfter)
						})
						item.Children(func() {
							ui.Text(sug).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), style.SingleLine(true))
						})
					}
				})
			})
		})
		in.OnSubmit(func() {
			typed := v.whereIn.Peek()
			if v.historyKey() != "" {
				rememberFilter(v.source.Conn.Project, v.historyKey(), typed)
			}
			// Typed, the filter is the user's: the menu's are in it.
			v.setFilter(func() {
				v.where, v.typedWhere, v.menuFilters = typed, typed, nil
				v.whereIn.Set(typed)
				v.count = -1
			})
		})
		ui.Show(func() bool {
			v.ver.Get()
			return v.where != ""
		}, func() {
			widgets.Appear(widgets.IconButton(widgets.IconX, "Clear the filter").Key("clear-filter")).OnClick(func() {
				v.clearFilters(-1)
			})
		})
		build := widgets.ToggleIconButton(widgets.IconListFilter, "Build a filter from conditions", func() bool {
			return v.builder.Get() != nil
		})
		widgets.OnClick(build, func() string {
			v.ver.Get()
			return widgets.When(len(v.src.Cols) == 0, "The columns are not read yet")
		}, func() {
			if v.builder.Peek() == nil {
				v.builder.Set(v.newFilterBuilder())
			} else {
				v.builder.Set(nil)
			}
		})
		refresh()
	})
	return in
}

// emptyState draws the error that replaces the rows, or what stands in for
// rows not read yet.
func (v *Viewer) emptyState() {
	a := v.a
	ui.Dynamic(func() {
		v.ver.Get()
		if v.err != "" {
			r := widgets.ErrorReport{Title: "Could not read the rows", Hint: v.errHint, Detail: v.err}
			if v.where != "" {
				r.Actions = []widgets.ErrorAction{
					{Label: "Edit Filter", Run: func() { a.RequestFocus(host.FocusFilter) }},
					{Label: "Clear Filter", Run: func() { v.clearFilters(-1) }},
				}
			}
			widgets.ErrorBanner(r, v.a.ShowReport)
			ui.Spacer()
			return
		}
		if v.loading {
			widgets.Skeleton(v.loadStarted)
			return
		}
		ui.Spacer()
	})
}

// body draws the rows, as a grid or a chart.
func (v *Viewer) body() {
	a := v.a
	ui.Show(v.showChart, func() {
		chart.View(&v.chart, &v.src)
	}, func() {
		v.grid.View(a, &v.src)
	})
}

// sortsSharedName reports whether the order chosen sorts by a column
// whose name another column shares.
func (v *Viewer) sortsSharedName() bool {
	for _, k := range sortKeys(v.grid.sortSig.Peek(), len(v.src.Cols)) {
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
