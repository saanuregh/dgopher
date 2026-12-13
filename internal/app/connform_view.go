package app

import (
	"cmp"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/redact"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// The connection sheet's parts: the engine list at its left, the route
// panel at its right, and the room around their content.
const (
	engineListWidth = 216
	routePanelWidth = 308
	sheetPadX       = widgets.DialogPad
	sheetPadY       = widgets.PadSectionY + 2
	// sheetMaxHeight is the sheet's height in a window that has the room.
	sheetMaxHeight = 780
	// Under these window widths the route panel, then the engine list,
	// are not built: the form keeps its room.
	sheetPanelMinWindow = 1000
	sheetListMinWindow  = 760
)

// The sheet's own keys. The sheet handles them itself, not the keymap:
// every context of the keymap overlaps its Workspace's, so a default ⌘T
// there clashes with New SQL editor's, and ⌘K with the first key of the
// Workspace's two-key shortcuts (keymap.Allowed). The sheet, being
// modal, keeps them from what is behind it.
var (
	searchKey    = keymap.Chord{Mods: ui.Cmd, Key: ui.KeyK}
	testKey      = keymap.Chord{Mods: ui.Cmd, Key: ui.KeyT}
	saveKey      = keymap.Chord{Mods: ui.Cmd, Key: ui.KeyS}
	showFieldKey = keymap.Chord{Key: ui.KeyF6}
)

// keyHint is a tooltip with a key after it, as "Save (Ctrl+S)".
func keyHint(text string, k keymap.Chord) string { return text + " (" + k.Label() + ")" }

// pressed reports whether k was pressed with the focus in e.
func pressed(e ui.Element, k keymap.Chord) bool { return e.Shortcut(k.Mods, k.Key) }

// draw builds the connection sheet: the engine list at its left, the
// form, and the route panel at its right, under a band of the
// connection's color; a narrower window drops the panel, then the list.
func (f *connForm) draw(a *App, c *ui.Context) bool {
	f.adoptAddedProject(a)
	f.followInputs()
	f.followConnect()
	asked := f.focus
	engine := engineByLabel(f.engine)
	cfg := f.config()
	winW, winH := c.Size()
	panel := winW >= sheetPanelMinWindow
	listRoom := winW >= sheetListMinWindow
	list := f.showList || f.editing == nil && listRoom
	f.errShown = false
	dlg := widgets.Dialog(c, &f.open, widgets.DialogWide, func(p ui.Element) {
		// The whole panel, not its content, is DialogWide: the sheet lays
		// its parts out edge to edge.
		p.Width(min(widgets.DialogWide, winW-2*widgets.DialogPad)).Height(min(sheetMaxHeight, winH-2*widgets.DialogPad)).
			Role(ui.RoleDialog).Label("Connection")
		list = f.sheetKeys(a, p, list)
		f.formWidth = float32(min(widgets.DialogWide, winW-2*widgets.DialogPad)) - 2*sheetPadX - 2 // the panel's border
		if list {
			f.formWidth -= engineListWidth
		}
		if panel {
			f.formWidth -= routePanelWidth
		}
		// Built, if clear, while the environment is to be chosen: what
		// comes and goes before the form would move the focus out of it.
		band := ui.Box(c).Height(3).Shrink(0)
		if !f.environmentUnchosen(&cfg) {
			band.Background(widgets.EnvColor(&cfg))
		}
		ui.Row(c).Grow(1).Shrink(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			if list {
				f.engineList(a, c)
			}
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				f.sheetHeader(a, c, &cfg, list, listRoom)
				ui.Row(c).Grow(1).Shrink(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
					ui.Scroll(c).Grow(1).Shrink(1).Children(func() { f.formSections(a, c, engine, &cfg) })
					if panel {
						f.routePanel(a, c, &cfg)
					}
				})
				f.resultLine(a, c, panel, &cfg)
				f.sheetFooter(a, c, panel, list)
			})
		})
	})
	if f.focus == asked {
		f.focus = fieldNone // asked for a field not shown
	}
	f.dismiss.Keep(c, dlg, &f.open, f.inputs(), f.testing)
	return f.open
}

// onClose cancels what its route asked of the connect the sheet began,
// which is not asked elsewhere once the sheet is closed.
func (f *connForm) onClose(a *App) {
	if fl := a.flowOf(f.connecting); f.connecting != nil && fl != nil && fl.asking() {
		a.cancelFlow(fl)
	}
}

// sheetKeys does what the sheet's keys ask, from anywhere in it: the
// search box, which brings the engine list, the test, Save, and the field
// of a failure. It reports whether the engine list is to show.
func (f *connForm) sheetKeys(a *App, panel ui.Element, list bool) bool {
	switch {
	case pressed(panel, searchKey):
		f.focusSearch, f.showList = true, f.showList || !list
		return true
	case pressed(panel, testKey):
		f.testOrStop(a)
	case pressed(panel, saveKey):
		if !f.running() {
			f.saveConnForm(a, false)
		}
	case pressed(panel, showFieldKey):
		f.showFailedField()
	}
	return list
}

// sheetHeader names the connection over the form: its engine's badge, its
// name, or what it will be, and Change engine where the list is not shown.
func (f *connForm) sheetHeader(a *App, c *ui.Context, cfg *db.Config, list, listRoom bool) {
	pal := widgets.PaletteOf(c)
	widgets.DialogHeader(c, func() {
		widgets.EngineBadge(c, cfg.Engine, true).Size(28, 20)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
			name := strings.TrimSpace(f.cfg.Name)
			title, after := "New "+cfg.Engine.Label()+" Connection", ""
			switch {
			case f.editing != nil:
				title, after = cmp.Or(name, f.editing.Config.Name), "· edit"
			case name != "":
				title = name
			}
			if f.preset != nil {
				after = "· " + f.preset.label
			}
			widgets.DialogTitle(c, title).SingleLine().Shrink(1).Tooltip(title)
			if after != "" {
				ui.Text(c, after).FontSize(widgets.TextTitle).TextColor(pal.Muted).SingleLine().Shrink(0)
			}
			if f.foundIn != "" && f.editing == nil {
				// Every source, wrapping: none is reachable only by hover.
				ui.Text(c, "· found in "+f.foundIn).TextColor(pal.Muted).Shrink(1).MinWidth(0)
			}
		})
		ui.Spacer(c)
		if f.editing != nil && f.project != nil {
			ui.Text(c, "in "+a.projectLabel(f.project)).TextColor(pal.Muted).SingleLine().Shrink(1).Tooltip(f.project.Dir)
		}
		if list && listRoom {
			return
		}
		label := "Change engine"
		if list {
			label = "Hide engines"
		}
		b := widgets.RowButton(c, label, false)
		b.Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, widgets.IconCompare).FontSize(widgets.IconMedium).TextColor(pal.Muted)
				ui.Text(c, label).TextColor(pal.Muted)
			})
		})
		if b.Clicked() {
			f.showList = !list
			f.focusSearch = f.showList
		}
	})
}

// sheetFooter is the sheet's last bar: the keys at its left, or Test
// Connection where the route panel is not shown, and its buttons. While
// Save and Connect connects, it says so; Cancel reads Close once saved.
func (f *connForm) sheetFooter(a *App, c *ui.Context, panel, list bool) {
	pal := widgets.PaletteOf(c)
	connecting := f.connecting != nil && f.running()
	widgets.DialogActions(c, func() {
		if panel {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).Clip().Children(func() {
				hint := func(keys, what string) {
					widgets.Keycap(c, keys)
					ui.Text(c, what).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(0).MarginEnd(6)
				}
				if list {
					hint("↑↓", "engine")
					hint("Tab", "form")
				}
				hint(testKey.Label(), "test")
				hint(keymap.First(keymap.ConfirmDialog), "save and connect")
			})
		} else {
			f.testButton(a, c)
		}
		ui.Spacer(c)
		if widgets.MorphButton(c.Key("dismiss"), map[bool]string{true: "Close", false: "Cancel"}[f.saved]).Clicked() {
			f.open = false
		}
		if connecting {
			widgets.ActivatedUnless(c, widgets.MorphPrimaryButton(c.Key("connect"), "Connecting…"), "Connecting to "+f.connecting.Config.Name+": wait, or stop it on the route")
			return
		}
		if ui.Button(c, "Save").Tooltip(keyHint("Save", saveKey)).Clicked() {
			f.saveConnForm(a, false)
		}
		if widgets.Activated(c, widgets.MorphPrimaryButton(c.Key("connect"), "Save and Connect")) {
			f.saveConnForm(a, true)
		}
	})
}

// resultLine is the line over the buttons: a refusal no field shows,
// and, where the route panel is not shown, how the test or the connect
// went, its failure named by its hop.
func (f *connForm) resultLine(a *App, c *ui.Context, panel bool, cfg *db.Config) {
	t := c.Theme()
	band := func(tint ui.Color, fn func()) {
		// Over the buttons: under them it would read as outside the
		// sheet, and push them up as it came.
		ui.Scroll(c).MaxHeight(140).Shrink(0).Background(widgets.TintNotice(tint)).Children(func() {
			ui.Column(c).Padding(10, widgets.DialogPad).Gap(4).Children(fn)
		})
	}
	if why := widgets.When(!f.errShown, f.err); why != "" {
		band(t.Danger, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, widgets.IconAlert).TextColor(t.Danger).FontSize(widgets.IconMedium).Margin(2, 0, 0, 0)
				ui.Text(c, why).Selectable().Grow(1).Shrink(1)
			})
		})
		return
	}
	if panel {
		return
	}
	q := f.sheetQuestion(a)
	if q != nil {
		f.questionLine(a, c, q)
		return
	}
	switch err := f.runError(); {
	case err != nil, f.passed() && f.testAfterErr != nil:
		var title string
		if err == nil {
			err, title = f.testAfterErr, "Run after"
		} else {
			_, stage := failureOf(err)
			title = hopName(stage, cfg.Engine.IsFile())
			if h, ok := hopAt(shownRoute(f, cfg), stage); ok {
				title = h.title
			}
		}
		text := redact.Secrets(err.Error())
		band(t.Danger, func() {
			ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, widgets.IconAlert).TextColor(t.Danger).FontSize(widgets.IconMedium).Margin(2, 0, 0, 0)
				ui.Text(c, title+": "+cmp.Or(failureHint(err), widgets.FirstLine(text))).FontWeight(600).Grow(1).Shrink(1)
				failureButtons(c, f, text)
			})
			ui.Text(c, text).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(widgets.PaletteOf(c).Muted).Selectable().PaddingStart(widgets.IconMedium + 8)
		})
	case f.passed():
		ui.Row(c).Shrink(0).Padding(8, widgets.DialogPad).Gap(8).AlignItems(ui.Center).Background(widgets.TintNotice(t.Success)).Children(func() {
			ui.Icon(c, widgets.IconCheck).TextColor(t.Success).FontSize(widgets.IconMedium)
			ui.Text(c, widgets.FirstLine(f.testResult)).SingleLine().Grow(1).Shrink(1).Tooltip(f.testResult)
			if f.testServer.mismatches(engineByLabel(f.engine)) && ui.Button(c, "Use "+f.testServer.engine.Label()).Clicked() {
				useServerEngine(f)
			}
		})
	case f.running(), f.testStopped:
		ui.Row(c).Shrink(0).Padding(8, widgets.DialogPad).Children(func() { routeResult(c, f, nil, cfg) })
	}
}

// gridCell is a part of a fieldRow: span of its 12 columns, and what
// build puts there.
type gridCell struct {
	span  int
	build func()
}

// span is a cell of n of a fieldRow's 12 columns.
func span(n int, build func()) gridCell { return gridCell{n, build} }

// fieldRow lays fields out side by side on a row of 12 columns, each
// cell spanning its own; a cell of nil build leaves its columns empty.
func fieldRow(c *ui.Context, cells ...gridCell) {
	ui.Grid(c).Columns(12).GapX(12).AlignItems(ui.Start).Children(func() {
		for _, cell := range cells {
			col := ui.Column(c).ColumnSpan(cell.span).MinWidth(0)
			if cell.build != nil {
				col.Children(cell.build)
			}
		}
	})
}

// sectionHeading is a section's name in small capitals, over a rule to
// its end, with trailing after the rule: a choice of the section's, as a
// topology, or a summary.
func sectionHeading(c *ui.Context, label string, trailing func()) ui.Element {
	return ui.Row(c).Gap(10).AlignItems(ui.Center).MinHeight(22).Children(func() {
		ui.Text(c, strings.ToUpper(label)).Label(label).SingleLine().Shrink(0).
			FontSize(widgets.TextMeta).FontWeight(600).LetterSpacing(0.6).TextColor(widgets.PaletteOf(c).Muted)
		ui.Box(c).Height(1).Grow(1).Background(c.Theme().Border)
		if trailing != nil {
			trailing()
		}
	})
}

// sheetField is a ui.Field whose label has an info mark after it that
// shows tip, and trailing at the end of the label's line, as the menu of
// where a password comes from. It returns the field, for its Error and
// Description.
func sheetField(c *ui.Context, label, tip string, trailing func(), fn func()) ui.Element {
	var field ui.Element
	ui.Column(c).Children(func() {
		field = ui.Field(c, label, fn)
		if tip != "" {
			field.Tooltip(tip)
			w, _ := c.MeasureText(0, ui.Span{Text: label, Size: c.Theme().FontSize, Weight: 500})
			ui.Icon(c, widgets.IconInfo).FontSize(widgets.IconSmall).TextColor(widgets.PaletteOf(c).Muted).
				Absolute().Left(w + 5).Top(3).Tooltip(tip)
		}
		if trailing != nil {
			ui.Row(c).Absolute().Right(0).Top(-1).AlignItems(ui.Center).Children(trailing)
		}
	})
	return field
}

// fieldNote is a short line under a field, in col, saying more in its
// tooltip.
func fieldNote(c *ui.Context, text, tip string, col ui.Color) ui.Element {
	n := ui.Text(c, text).FontSize(widgets.TextSmall).TextColor(col)
	if tip != "" {
		n.Tooltip(tip)
	}
	return n
}

// cellError shows msg, why in's value is refused, under it on one line
// that may run past a narrow cell, as a port's does under its neighbour,
// rather than wrapping in it.
func cellError(c *ui.Context, in ui.Element, msg string) {
	if msg == "" {
		return
	}
	in.Invalid(true)
	var text ui.Element
	// The line keeps its height in the cell; the text, placed on it, takes
	// the width it needs.
	ui.Box(c).Height(16).Children(func() {
		w, _ := c.MeasureText(0, ui.Span{Text: msg, Size: widgets.TextSmall})
		text = widgets.FormError(c, msg).SingleLine().Absolute().Left(0).Top(0).Width(w + 1)
	})
	in.ErrorMessage(text)
}

// portCell is the Port field of a fieldRow cell, typed in port, with why
// it is refused, as what, under it; label names it for a screen reader
// where "Port" alone does not.
func (f *connForm) portCell(c *ui.Context, field formField, port *string, placeholder, label, what string) {
	var in ui.Element
	ui.Field(c, "Port", func() {
		in = ui.TextInput(c, port).Placeholder(placeholder)
		if label != "" {
			in.Label(label)
		}
		f.focusIf(field, in)
	})
	cellError(c, in, f.showError(field, portProblem(*port, what)))
}

// focusIf gives in the focus when the form asks it for field, once.
func (f *connForm) focusIf(field formField, in ui.Element) ui.Element {
	if field != fieldNone && f.focus == field {
		in.Focus()
		f.focus = fieldNone
	}
	return in
}

// showError is the error a field shows: live, what its value says now,
// else the refusal about it.
func (f *connForm) showError(field formField, live string) string {
	if live != "" {
		if f.errField == field && f.err != "" {
			f.errShown = true
		}
		return sentence(live)
	}
	return f.fieldError(field)
}
