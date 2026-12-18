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
			return s.Of(s.Width(w), s.Height(h))
		})).Role(ui.RoleDialog).Label("Connection")
		f.sheetKeys(a, listFn)
		// Built, if clear, while the environment is to be chosen: what
		// comes and goes before the form would move the focus out of it.
		widgets.EnvStripe(func() *db.Config {
			_ = f.verSig().Get()
			cfg := f.config()
			return &cfg
		}).Style(ui.LiveOpacity(func() float32 {
			_ = f.verSig().Get()
			cfg := f.config()
			if f.environmentUnchosen(&cfg) {
				return 0
			}
			return 1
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
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center), s.Shrink(1), s.MinWidth(0)).Children(func() {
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
			ui.Text(titleFn).Style(widgets.FontSize(widgets.TextTitle), s.FontWeight(s.Bold), s.SingleLine(true), s.Shrink(1)).TooltipTruncated()
			ui.Show(func() bool { return afterFn() != "" }, func() {
				ui.Text(afterFn).Style(widgets.FontSize(widgets.TextTitle), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.NoShrink(true))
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
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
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
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center), s.Shrink(1), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
					hint := func(keys, what string) {
						widgets.Keycap(keys)
						ui.Text(what).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.NoShrink(true), s.MarginEnd(6))
					}
					ui.Show(listFn, func() {
						hint("↑↓", "engine")
						hint("Tab", "form")
					})
					hint(testKey.Label(), "test")
					ui.DynamicOn(keymap.Version, func(uint64) {
						hint(keymap.First(keymap.ConfirmDialog), "save and connect")
					})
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
		ui.ScrollView().Style(s.MaxHeight(140), s.NoShrink(true)).Children(func() {
			widgets.NoticeBar(tint, fn)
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
				ui.Text(why).Selectable().Style(s.Grow(1), s.Shrink(1))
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
				ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceXS)), s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(func() {
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Start)).Children(func() {
						ui.Text(title+": "+cmp.Or(failureHint(err), widgets.FirstLine(text))).Style(s.FontWeight(600), s.Grow(1), s.Shrink(1))
						failureButtons(f, text)
					})
					ui.Text(text).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor())).Selectable()
				})
			})
		case f.passed():
			widgets.NoticeBar(s.Palette.Success, func() {
				ui.Text(widgets.FirstLine(f.testResult)).Style(s.SingleLine(true), s.Grow(1), s.Shrink(1)).Tooltip(f.testResult)
				if f.testServer.mismatches(engineByLabel(f.engine)) {
					ui.Button("Use " + f.testServer.engine.Label()).OnClick(func() {
						useServerEngine(f)
					})
				}
			})
		case f.running(), f.testStopped:
			ui.Row().Style(s.NoShrink(true), s.Padding(widgets.PadBarY, widgets.DialogPad)).Children(func() { routeResult(f, nil, &cfg) })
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
	ui.Box().Style(s.Columns(s.Repeat(12, s.Fr(1))), s.GapX(widgets.Space(widgets.SpaceMD)), s.Align(s.Start)).Children(func() {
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
func sectionHeading[V ui.StringValue](label V, trailing func()) ui.Element {
	return ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceMD)), s.Align(s.Center), s.MinHeight(22)).Children(func() {
		widgets.SectionHeading(label, widgets.HeadingOverline)
		ui.Box().Style(s.Height(1), s.Grow(1), s.Background(s.Palette.Border))
		if trailing != nil {
			trailing()
		}
	})
}

// sheetFieldBox is a flex field layout with an inline label, optional info
// icon, optional trailing control, and chainable Description/Error lines
// wired to the field's control for Invalid, ErrorMessage, and DescribedBy.
type sheetFieldBox struct {
	ui.Element
	control ui.Element
	desc    ui.Element
	errMsg  func() string
	errEl   ui.Element
}

func (b *sheetFieldBox) bind(el ui.Element) {
	b.control = el
	if !el.Valid() {
		return
	}
	if b.desc.Valid() {
		el.DescribedBy(b.desc)
	}
	if b.errMsg != nil {
		el.Invalid(ui.Untrack(func() bool { return b.errMsg() != "" }))
		if b.errEl.Valid() {
			el.ErrorMessage(b.errEl)
		}
	}
}

func (b *sheetFieldBox) Description(text string) *sheetFieldBox {
	if text != "" {
		b.Children(func() {
			b.desc = ui.Text(text).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
			if b.control.Valid() {
				b.control.DescribedBy(b.desc)
			}
		})
	}
	return b
}

func (b *sheetFieldBox) Error(msg func() string) *sheetFieldBox {
	if msg != nil {
		b.errMsg = msg
		ui.Watch(func() bool { return msg() != "" }, func(inv, _ bool) {
			if b.control.Valid() {
				b.control.Invalid(inv)
			}
		})
		b.Children(func() {
			ui.Show(func() bool { return msg() != "" }, func() {
				b.errEl = widgets.FormError(msg)
				if b.control.Valid() {
					b.control.ErrorMessage(b.errEl)
				}
			})
		})
	}
	return b
}

// sheetField is a flex field whose label has an inline info mark after it
// that shows tip, and trailing at the end of the label's line.
func sheetField(label, tip string, trailing func(), fn func()) *sheetFieldBox {
	return sheetFieldFor(label, tip, trailing, func(func(ui.Element)) { fn() })
}

// sheetFieldFor is sheetField with a bind callback that links the field's
// primary control to Invalid, ErrorMessage, and DescribedBy.
func sheetFieldFor(label, tip string, trailing func(), fn func(bind func(ui.Element))) *sheetFieldBox {
	col := ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceXS)))
	if tip != "" {
		col.Tooltip(tip)
	}
	box := &sheetFieldBox{Element: col}
	col.Children(func() {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceXS)), s.Align(s.Center)).Children(func() {
			lbl := ui.Text(label).Style(s.FontWeight(500), s.SingleLine(true))
			if tip != "" {
				lbl.Tooltip(tip)
				ui.Icon(widgets.IconInfo).Style(s.FontSize(widgets.IconSmall), s.TextColor(widgets.MutedColor())).Tooltip(tip)
			}
			ui.Spacer()
			if trailing != nil {
				ui.Row().Style(s.Align(s.Center), s.NoShrink(true)).Children(trailing)
			}
		})
		fn(box.bind)
	})
	return box
}

// fieldNote is a short line under a field, in col, saying more in its
// tooltip.
func fieldNote[C s.ColorValue](text, tip string, col C) ui.Element {
	n := ui.Text(text).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(col))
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
			w := c.ShapeText(m, s.FontSize(widgets.FontIn(ui.Untrack(c.Theme), widgets.TextSmall)), 0).Width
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
