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

// draw builds the connection sheet: the engine list at its left, the
// form, and the route panel at its right, under a band of the
// connection's color; a narrower window drops the panel, then the list.
func (f *connForm) draw(a *App, c *ui.Context) bool {
	a.adoptAddedProject(f)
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
		list = a.sheetKeys(p, f, list)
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
				a.engineList(c, f)
			}
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				a.sheetHeader(c, f, &cfg, list, listRoom)
				ui.Row(c).Grow(1).Shrink(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
					ui.Scroll(c).Grow(1).Shrink(1).Children(func() { a.formSections(c, f, engine, &cfg) })
					if panel {
						a.routePanel(c, f, &cfg)
					}
				})
				a.resultLine(c, f, panel, &cfg)
				a.sheetFooter(c, f, panel, list)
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

// sheetHeader names the connection over the form: its engine's badge, its
// name, or what it will be, and Change engine where the list is not shown.
func (a *App) sheetHeader(c *ui.Context, f *connForm, cfg *db.Config, list, listRoom bool) {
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
func (a *App) sheetFooter(c *ui.Context, f *connForm, panel, list bool) {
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
			a.testButton(c, f)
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
			a.saveConnForm(f, false)
		}
		if widgets.Activated(c, widgets.MorphPrimaryButton(c.Key("connect"), "Save and Connect")) {
			a.saveConnForm(f, true)
		}
	})
}

// resultLine is the line over the buttons: a refusal no field shows,
// and, where the route panel is not shown, how the test or the connect
// went, its failure named by its hop.
func (a *App) resultLine(c *ui.Context, f *connForm, panel bool, cfg *db.Config) {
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
	q := a.sheetQuestion(f)
	if q != nil {
		a.questionLine(c, f, q)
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
