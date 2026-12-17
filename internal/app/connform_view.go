package app

import (
	"cmp"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/redact"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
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

// view mounts the connection sheet: the engine list at its left, the
// form, and the route panel at its right, under a band of the
// connection's color; a narrower window drops the panel, then the list.
func (f *connForm) view(a *App) *ui.Signal[bool] {
	c := ui.Current()
	size := c.Size()
	ui.Watch(a.projectsVer.Get, func(_, _ uint64) {
		if f.adoptAddedProject(a) {
			f.sync()
		}
	})
	ui.WatchFunc(func() uint64 {
		_ = f.verSig().Get()
		_ = a.connectVer.Get()
		if f.connecting != nil {
			return a.TrackConn(f.connecting)
		}
		return 0
	}, func(_, _ uint64) {
		if f.followConnect() {
			f.bump()
		}
	}, nil)
	panelFn := func() bool { return size.Get().Width >= sheetPanelMinWindow }
	listRoomFn := func() bool { return size.Get().Width >= sheetListMinWindow }
	listFn := func() bool {
		_ = f.verSig().Get()
		return f.showList || f.editing == nil && listRoomFn()
	}
	widgets.Dialog(f.open, widgets.DialogWide, func(p ui.Element) {
		// The whole panel, not its content, is DialogWide: the sheet lays
		// its parts out edge to edge.
		p.Style(s.Dynamic(func() s.Attr {
			sz := size.Get()
			w := min(widgets.DialogWide, sz.Width-2*widgets.DialogPad)
			h := min(sheetMaxHeight, sz.Height-2*widgets.DialogPad)
			fw := float32(w) - 2*sheetPadX - 2 // the panel's border
			if ui.Untrack(listFn) {
				fw -= engineListWidth
			}
			if sz.Width >= sheetPanelMinWindow {
				fw -= routePanelWidth
			}
			f.formWidth = fw
			return s.Of(s.Width(w), s.Height(h))
		})).Role(ui.RoleDialog).Label("Connection")
		f.sheetKeys(a, listFn)
		// Built, if clear, while the environment is to be chosen: what
		// comes and goes before the form would move the focus out of it.
		ui.Box().Style(s.Width(s.Fill), s.Height(3), s.NoShrink(true), s.Background(func() s.Color {
			_ = f.verSig().Get()
			cfg := f.config()
			if f.environmentUnchosen(&cfg) {
				return s.Transparent
			}
			return widgets.EnvColor(&cfg)
		}))
		ui.Row().Style(s.Grow(1), s.Shrink(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
			ui.Show(listFn, func() {
				f.engineList(a)
			})
			ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
				f.sheetHeader(a, listFn, listRoomFn)
				ui.Row().Style(s.Grow(1), s.Shrink(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
					ui.ScrollView().Style(s.Grow(1), s.Shrink(1)).Children(func() { f.formSections(a) })
					ui.Show(panelFn, func() {
						f.routePanel(a)
					})
				})
				f.resultLine(a, panelFn)
				f.sheetFooter(a, p, panelFn, listFn)
			})
		})
	})
	f.dismiss.Keep(f.open, f.inputs, func() bool { return f.testing })
	return f.open
}

// onClose cancels what its route asked of the connect the sheet began,
// which is not asked elsewhere once the sheet is closed.
func (f *connForm) onClose(a *App) {
	if fl := a.flowOf(f.connecting); f.connecting != nil && fl != nil && fl.asking() {
		a.cancelFlow(fl)
	}
}

// sheetKeys wires the sheet's keys from anywhere in the modal dialog:
// the search box, which brings the engine list, the test, Save, and the
// field of a failure.
func (f *connForm) sheetKeys(a *App, listFn func() bool) {
	ui.Shortcut(searchKey.Mods, searchKey.Key, func() {
		f.focusSearch = true
		if !ui.Untrack(listFn) {
			f.showList = true
			f.bump()
		}
		f.bumpFocus()
	})
	ui.Shortcut(testKey.Mods, testKey.Key, func() {
		f.testOrStop(a)
	})
	ui.Shortcut(saveKey.Mods, saveKey.Key, func() {
		if !f.running() {
			f.saveConnForm(a, false)
		}
	})
	ui.Shortcut(showFieldKey.Mods, showFieldKey.Key, func() {
		f.showFailedField()
	})
}

// sheetHeader names the connection over the form: its engine's badge, its
// name, or what it will be, and Change engine where the list is not shown.
func (f *connForm) sheetHeader(a *App, listFn, listRoomFn func() bool) {
	widgets.DialogHeader(func() {
		ui.DynamicOn(func() db.Engine {
			_ = f.verSig().Get()
			return engineByLabel(f.engine)
		}, func(e db.Engine) {
			widgets.EngineBadge(e, true).Style(s.Width(28), s.Height(20))
		})
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Shrink(1), s.MinWidth(0)).Children(func() {
			titleFn := func() string {
				_ = f.verSig().Get()
				engine := engineByLabel(f.engine)
				name := strings.TrimSpace(f.cfg.Name)
				switch {
				case f.editing != nil:
					return cmp.Or(name, f.editing.Config.Name)
				case name != "":
					return name
				}
				return "New " + engine.Label() + " Connection"
			}
			afterFn := func() string {
				_ = f.verSig().Get()
				after := ""
				if f.editing != nil {
					after = "· edit"
				}
				if f.preset != nil {
					after = "· " + f.preset.label
				}
				return after
			}
			ui.Text(titleFn).Style(s.FontSize(widgets.TextTitle), s.FontWeight(s.Bold), s.SingleLine(true), s.Shrink(1)).Tooltip(titleFn)
			ui.Show(func() bool { return afterFn() != "" }, func() {
				ui.Text(afterFn).Style(s.FontSize(widgets.TextTitle), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.NoShrink(true))
			})
			ui.Show(func() bool {
				_ = f.verSig().Get()
				return f.foundIn != "" && f.editing == nil
			}, func() {
				// Every source, wrapping: none is reachable only by hover.
				ui.Text(func() string {
					_ = f.verSig().Get()
					return "· found in " + f.foundIn
				}).Style(s.TextColor(widgets.MutedColor()), s.Shrink(1), s.MinWidth(0))
			})
		})
		ui.Spacer()
		ui.Show(func() bool {
			_ = f.verSig().Get()
			return f.editing != nil && f.project != nil
		}, func() {
			ui.Text(func() string {
				_ = f.verSig().Get()
				_ = a.projectsVer.Get()
				return "in " + a.projectLabel(f.project)
			}).Style(s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Shrink(1)).Tooltip(func() string {
				_ = f.verSig().Get()
				if f.project == nil {
					return ""
				}
				return f.project.Dir
			})
		})
		ui.Show(func() bool { return !(listFn() && listRoomFn()) }, func() {
			labelFn := func() string {
				if listFn() {
					return "Hide engines"
				}
				return "Change engine"
			}
			b := widgets.RowButton("", false).Label(labelFn)
			b.Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Icon(widgets.IconCompare).Style(s.FontSize(widgets.IconMedium), s.TextColor(widgets.MutedColor()))
					ui.Text(labelFn).Style(s.TextColor(widgets.MutedColor()))
				})
			})
			b.OnClick(func() {
				f.showList = !ui.Untrack(listFn)
				f.focusSearch = f.showList
				f.bump()
				if f.focusSearch {
					f.bumpFocus()
				}
			})
		})
	})
}

// sheetFooter is the sheet's last bar: the keys at its left, or Test
// Connection where the route panel is not shown, and its buttons. While
// Save and Connect connects, it says so; Cancel reads Close once saved.
func (f *connForm) sheetFooter(a *App, p ui.Element, panelFn, listFn func() bool) {
	connectingFn := func() bool {
		_ = f.verSig().Get()
		if f.connecting != nil {
			_ = a.TrackConn(f.connecting)
		}
		return f.connecting != nil && f.running()
	}
	widgets.DialogActions(func() {
		ui.DynamicOn(panelFn, func(panel bool) {
			if panel {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Shrink(1), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
					hint := func(keys, what string) {
						widgets.Keycap(keys)
						ui.Text(what).Style(s.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.NoShrink(true), s.MarginEnd(6))
					}
					ui.Show(listFn, func() {
						hint("↑↓", "engine")
						hint("Tab", "form")
					})
					hint(testKey.Label(), "test")
					hint(keymap.First(keymap.ConfirmDialog), "save and connect")
				})
			} else {
				f.testButton(a)
			}
		})
		ui.Spacer()
		widgets.MorphButton(func() string {
			_ = f.verSig().Get()
			if f.saved {
				return "Close"
			}
			return "Cancel"
		}).Key("dismiss").OnClick(func() {
			f.dismiss.AllowClose()
			f.open.Set(false)
		})
		ui.Show(func() bool { return !connectingFn() }, func() {
			ui.Button("Save").Tooltip(keyHint("Save", saveKey)).OnClick(func() {
				f.saveConnForm(a, false)
			})
		})
		whyFn := func() string {
			if connectingFn() {
				return "Connecting to " + f.connecting.Config.Name + ": wait, or stop it on the route"
			}
			return ""
		}
		canRun := func() bool { return ui.Untrack(whyFn) == "" }
		connectBtn := widgets.MorphPrimaryButton(func() string {
			if connectingFn() {
				return "Connecting…"
			}
			return "Save and Connect"
		}).Key("connect")
		widgets.Unavailable(connectBtn, whyFn)
		connectBtn.OnClick(func() {
			if canRun() {
				f.saveConnForm(a, true)
			}
		})
		keymap.OnElementWhen(p, keymap.ConfirmDialog, canRun, func() {
			f.saveConnForm(a, true)
		})
	})
}

// resultLine is the line over the buttons: a refusal no field shows,
// and, where the route panel is not shown, how the test or the connect
// went, its failure named by its hop.
func (f *connForm) resultLine(a *App, panelFn func() bool) {
	band := func(tint s.Color, fn func()) {
		// Over the buttons: under them it would read as outside the
		// sheet, and push them up as it came.
		ui.ScrollView().Style(s.MaxHeight(140), s.NoShrink(true), s.Background(widgets.TintNotice(tint))).Children(func() {
			ui.Column().Style(s.Padding(10, widgets.DialogPad), s.Gap(4)).Children(fn)
		})
	}
	ui.Dynamic(func() {
		_ = f.verSig().Get()
		_ = a.connectVer.Get()
		if f.connecting != nil {
			_ = a.TrackConn(f.connecting)
		}
		panel := panelFn()
		f.updateErrShown()
		if why := widgets.When(!f.errShown, f.err); why != "" {
			band(s.Palette.Danger, func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Start)).Children(func() {
					ui.Icon(widgets.IconAlert).Style(s.TextColor(s.Palette.Danger), s.FontSize(widgets.IconMedium), s.Margin(2, 0, 0, 0))
					ui.Text(why).Selectable().Style(s.Grow(1), s.Shrink(1))
				})
			})
			return
		}
		if panel {
			return
		}
		cfg := f.config()
		q := f.sheetQuestion(a)
		if q != nil {
			_ = q.verSig().Get()
			f.questionLine(a, q)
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
				if h, ok := hopAt(shownRoute(f, &cfg), stage); ok {
					title = h.title
				}
			}
			text := redact.Secrets(err.Error())
			band(s.Palette.Danger, func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Start)).Children(func() {
					ui.Icon(widgets.IconAlert).Style(s.TextColor(s.Palette.Danger), s.FontSize(widgets.IconMedium), s.Margin(2, 0, 0, 0))
					ui.Text(title+": "+cmp.Or(failureHint(err), widgets.FirstLine(text))).Style(s.FontWeight(600), s.Grow(1), s.Shrink(1))
					failureButtons(f, text)
				})
				ui.Text(text).Style(s.Font(widgets.MonoFont), s.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.PaddingStart(widgets.IconMedium+8)).Selectable()
			})
		case f.passed():
			ui.Row().Style(s.NoShrink(true), s.Padding(8, widgets.DialogPad), s.Gap(8), s.Align(s.Center), s.Background(widgets.TintNotice(s.Palette.Success))).Children(func() {
				ui.Icon(widgets.IconCheck).Style(s.TextColor(s.Palette.Success), s.FontSize(widgets.IconMedium))
				ui.Text(widgets.FirstLine(f.testResult)).Style(s.SingleLine(true), s.Grow(1), s.Shrink(1)).Tooltip(f.testResult)
				if f.testServer.mismatches(engineByLabel(f.engine)) {
					ui.Button("Use " + f.testServer.engine.Label()).OnClick(func() {
						useServerEngine(f)
					})
				}
			})
		case f.running(), f.testStopped:
			ui.Row().Style(s.NoShrink(true), s.Padding(8, widgets.DialogPad)).Children(func() { routeResult(f, nil, &cfg) })
		}
	})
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
func fieldRow(cells ...gridCell) {
	ui.Box().Style(s.Columns(s.Repeat(12, s.Fr(1))), s.GapX(12), s.Align(s.Start)).Children(func() {
		for _, cell := range cells {
			col := ui.Column().Style(s.ColumnSpan(int16(cell.span)), s.MinWidth(0))
			if cell.build != nil {
				col.Children(cell.build)
			}
		}
	})
}

// sectionHeading is a section's name in small capitals, over a rule to
// its end, with trailing after the rule: a choice of the section's, as a
// topology, or a summary.
func sectionHeading(label string, trailing func()) ui.Element {
	return ui.Row().Style(s.Gap(10), s.Align(s.Center), s.MinHeight(22)).Children(func() {
		ui.Text(strings.ToUpper(label)).Label(label).Style(s.SingleLine(true), s.NoShrink(true), s.FontSize(widgets.TextMeta), s.FontWeight(600), s.LetterSpacing(0.6), s.TextColor(widgets.MutedColor()))
		ui.Box().Style(s.Height(1), s.Grow(1), s.Background(s.Palette.Border))
		if trailing != nil {
			trailing()
		}
	})
}

// sheetField is a ui.Field whose label has an info mark after it that
// shows tip, and trailing at the end of the label's line, as the menu of
// where a password comes from. It returns the field, for its Error and
// Description.
func sheetField(label, tip string, trailing func(), fn func()) *ui.FieldElement {
	c := ui.Current()
	var field *ui.FieldElement
	ui.Column().Children(func() {
		field = ui.Field(label, fn)
		if tip != "" {
			field.Tooltip(tip)
			ui.Icon(widgets.IconInfo).Style(
				s.FontSize(widgets.IconSmall),
				s.TextColor(widgets.MutedColor()),
				s.Position(s.Absolute),
				s.Left(func() float32 {
					return c.ShapeText(label, s.Of(s.FontSize(c.Theme().FontSize), s.FontWeight(500)), 0).Width + 5
				}),
				s.Top(3),
			).Tooltip(tip)
		}
		if trailing != nil {
			ui.Row().Style(s.Position(s.Absolute), s.Right(0), s.Top(-1), s.Align(s.Center)).Children(trailing)
		}
	})
	return field
}

// fieldNote is a short line under a field, in col, saying more in its
// tooltip.
func fieldNote[C s.ColorValue](text, tip string, col C) ui.Element {
	n := ui.Text(text).Style(s.FontSize(widgets.TextSmall), s.TextColor(col))
	if tip != "" {
		n.Tooltip(tip)
	}
	return n
}

// cellError shows msg, why in's value is refused, under it on one line
// that may run past a narrow cell, as a port's does under its neighbour,
// rather than wrapping in it.
func cellError(in ui.Element, msg func() string) {
	c := ui.Current()
	in.Invalid(func() bool { return msg() != "" })
	ui.Dynamic(func() {
		m := msg()
		if m == "" {
			return
		}
		var text ui.Element
		// The line keeps its height in the cell; the text, placed on it, takes
		// the width it needs.
		ui.Box().Style(s.Height(16)).Children(func() {
			w := c.ShapeText(m, s.FontSize(widgets.TextSmall), 0).Width
			text = widgets.FormError(m).Style(s.SingleLine(true), s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(w+1))
		})
		in.ErrorMessage(text)
	})
}

// portCell is the Port field of a fieldRow cell, typed in port, with why
// it is refused, as what, under it; label names it for a screen reader
// where "Port" alone does not.
func (f *connForm) portCell(field formField, port *string, placeholder func() string, label, what string) {
	var in ui.Element
	ui.Field("Port", func() {
		ti := ui.TextInput(bindValue(&f.bind, port, nil)).Placeholder(placeholder)
		if label != "" {
			ti.Label(label)
		} else {
			ti.Label("Port")
		}
		in = ti.Element
		f.focusIf(field, in)
	})
	cellError(in, f.showErrorFn(field, func() string { return portProblem(*port, what) }))
}

// focusIf gives in the focus when the form asks it for field, once.
func (f *connForm) focusIf(field formField, in ui.Element) ui.Element {
	if field == fieldNone {
		return in
	}
	if f.focus == field {
		in.AutoFocus()
		f.focus = fieldNone
	}
	ui.Watch(f.focusVerSig().Get, func(_, _ uint64) {
		if f.focus == field {
			f.focus = fieldNone
			in.Focus()
		}
	})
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
