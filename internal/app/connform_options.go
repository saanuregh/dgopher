package app

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// optionsChanged counts the options set otherwise than by default; a box
// holding what is not a value counts too.
func (f *connForm) optionsChanged() int {
	idle := func(text string) bool { s, ok := idleLimitValue(text); return !ok || s != 0 }
	secs := func(text string) bool { n, ok := secondsValue(text); return !ok || n != 0 }
	n := 0
	for _, changed := range []bool{
		f.cfg.AutoConnect,
		f.commit != commitLabels[0],
		idle(f.idleText),
		idle(f.idleConnText),
		secs(f.timeoutText),
		secs(f.keepAliveText),
		f.cfg.CancelWith != db.CancelByRequest && engineByLabel(f.engine).OffersCancelChoice(),
	} {
		if changed {
			n++
		}
	}
	return n
}

// optionsSection holds how the app behaves with the connection: when it
// connects, commits, and gives up on idle transactions and slow
// statements. Its heading opens and closes it; closed, it says what it
// holds, or how many are changed.
func optionsSection(f *connForm, engine db.Engine) {
	openSig := bindValue(&f.bind, &f.optionsOpen, nil)
	scrollPending := false
	heading := ui.ButtonBase().Label("Options").Style(style.Padding(0)).Expanded(openSig).Children(func() {
		sectionHeading("Options", func() {
			ui.Dynamic(func() {
				_ = f.verSig().Get()
				if n := f.optionsChanged(); n > 0 {
					ui.Text(strconv.Itoa(n)+" changed").Style(widgets.FontSize(widgets.TextMeta), style.FontWeight(500), style.TextColor(style.Palette.Accent), style.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceSM)), style.Radius(widgets.RadiusRound), style.Background(widgets.TintNotice(style.Palette.
						Accent)))
				} else if !f.optionsOpen {
					ui.Text("Auto-connect, commit, idle limits, keep-alive, timeout").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
				}
			})
			ui.Icon(widgets.IconDropdown).Style(
				style.FontSize(widgets.IconMedium), style.TextColor(widgets.MutedColor()),
				style.Dynamic(func() style.Attr {
					if openSig.Get() {
						return style.Rotate(180)
					}
					return style.Rotate(0)
				}),
			)
		}).Style(style.Grow(1))
	})
	heading.OnClick(func() {
		opening := !openSig.Peek()
		if opening {
			scrollPending = true
		}
		openSig.Set(opening)
	})
	ui.Show(openSig.Get, func() {
		envFn := func() db.Environment {
			_ = f.verSig().Get()
			return db.Environments()[f.env]
		}
		settings := ui.Column()
		if scrollPending {
			scrollPending = false
			settings.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
		settings.Children(func() {
			optionRow("Connect as DGopher starts", "Connect as DGopher starts, and when its editors are shown. Off, the connection opens when you open it, or run a statement in one of its editors.", nil, func(name ui.Element) {
				ui.Switch(bindValue(&f.bind, &f.cfg.AutoConnect, nil), "").Label("Connect as DGopher starts").LabelledBy(name)
			})
			if engine.Transactions() {
				optionRow("Commit", "How statements commit: by default, manual on production and automatic elsewhere.", nil, func(ui.Element) {
					ui.DynamicOn(envFn, func(env db.Environment) {
						modeSig := ui.NewSignal(max(0, slices.Index(commitLabels, f.commit)))
						ui.Watch(modeSig.Get, func(m, _ int) {
							if m >= 0 && m < len(commitLabels) && f.commit != commitLabels[m] {
								f.commit = commitLabels[m]
								f.onFieldChange()
							}
						})
						ui.Watch(f.verSig().Get, func(_, _ uint64) {
							if m := slices.Index(commitLabels, f.commit); m >= 0 && modeSig.Peek() != m {
								modeSig.Set(m)
							}
						})
						byDefault := "Default: auto"
						if env == db.Production {
							byDefault = "Default: manual"
						}
						ui.Segmented(modeSig, byDefault, "Auto", "Manual").Label("Commit mode")
					})
				})
				txWhy := f.showErrorFn(fieldIdleTx, func() string { return idleLimitProblem(f.idleText, "idle transaction") })
				optionRow("Roll back when idle for", func() string {
					env := envFn()
					return fmt.Sprintf("A transaction left idle this long is rolled back, after a warning you can cancel. Empty takes the environment's default: %d minutes on %s.",
						int(connection.DefaultIdleTx(env).Minutes()), env.Label())
				}, txWhy, func(ui.Element) {
					f.optionBox("Roll back when idle for", &f.idleText, "min", func() string {
						return strconv.Itoa(int(connection.DefaultIdleTx(envFn()).Minutes()))
					}, fieldIdleTx, txWhy, &f.idleTxMenu)
				})
			}
			if !engine.IsFile() {
				connWhy := f.showErrorFn(fieldIdleConn, func() string { return idleLimitProblem(f.idleConnText, "idle connection") })
				optionRow("Disconnect when idle for", func() string {
					env := envFn()
					return fmt.Sprintf("A connection unused this long disconnects; its editors stay, and connect it again when you run. Empty takes the environment's default: %s on %s.",
						idleSpan(connection.DefaultIdleConnection(env)), env.Label())
				}, connWhy, func(ui.Element) {
					f.optionBox("Disconnect when idle for", &f.idleConnText, "min", func() string {
						return strconv.Itoa(int(connection.DefaultIdleConnection(envFn()).Minutes()))
					}, fieldIdleConn, connWhy, &f.idleConnMenu)
				})
			}
			if engine.IsSQL() && !engine.IsFile() && !connectionFields(engine).KeepsAlive {
				kaWhy := f.showErrorFn(fieldKeepAlive, func() string { return secondsProblem(f.keepAliveText, "keep-alive") })
				optionRow("Keep-alive", "Pings each idle tab's connection this often, so that firewalls and proxies do not drop it. Pings do not count as use for the idle limits. Empty is off.", kaWhy, func(ui.Element) {
					f.optionBox("Keep-alive", &f.keepAliveText, "sec", func() string { return "off" }, fieldKeepAlive, kaWhy, nil)
				})
			}
			if engine.OffersCancelChoice() {
				optionRow("Cancel with", "How Esc, Stop and the statement timeout stop a query. Cancel request asks the server on a new connection. "+
					"pg_cancel_backend runs from a separate connection, as gateways such as Warpgate need. Behind pgbouncer or pgcat in transaction mode, keep Cancel request.", nil, func(ui.Element) {
					initial := 0
					if f.cfg.CancelWith == db.CancelByStatement {
						initial = 1
					}
					methodSig := ui.NewSignal(initial)
					ui.Watch(methodSig.Get, func(m, _ int) {
						want := []db.CancelMethod{db.CancelByRequest, db.CancelByStatement}[m]
						if f.cfg.CancelWith != want {
							f.cfg.CancelWith = want
							f.onFieldChange()
						}
					})
					ui.Watch(f.verSig().Get, func(_, _ uint64) {
						m := 0
						if f.cfg.CancelWith == db.CancelByStatement {
							m = 1
						}
						if methodSig.Peek() != m {
							methodSig.Set(m)
						}
					})
					ui.Segmented(methodSig, "Cancel request", "pg_cancel_backend").Label("Cancel with")
				})
			}
			if engine.IsSQL() {
				toWhy := f.showErrorFn(fieldTimeout, func() string { return secondsProblem(f.timeoutText, "statement timeout") })
				optionRow("Statement timeout", "A statement running this long is cancelled. Empty is no timeout.", toWhy, func(ui.Element) {
					f.optionBox("Statement timeout", &f.timeoutText, "sec", func() string { return "none" }, fieldTimeout, toWhy, nil)
				})
			}
		})
	})
}

// The limits of the Options section's numbers: the idle limits'
// minutes, and the keep-alive's and the statement timeout's seconds.
const (
	idleLimitMax = 1440
	secondsMax   = 86400
)

var (
	digits        = regexp.MustCompile(`^[0-9]+$`)
	digitsOrPoint = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
)

// idleLimitText writes an idle limit, in seconds, as its box shows it:
// minutes, "never" for -1, and empty for 0, the environment's default.
// One not of whole minutes, from a file, shows its fraction.
func idleLimitText(seconds int) string {
	switch {
	case seconds < 0:
		return "never"
	case seconds == 0:
		return ""
	case seconds%60 == 0:
		return strconv.Itoa(seconds / 60)
	}
	return strconv.FormatFloat(float64(seconds)/60, 'f', -1, 64)
}

// idleLimitSeconds reads an idle limit's box back into seconds, as
// idleLimitText wrote it, or says why it cannot.
func idleLimitSeconds(text string) (int, error) {
	s, ok := idleLimitValue(text)
	if !ok {
		return 0, errors.New("a number of minutes from 0 to " + strconv.Itoa(idleLimitMax) + ", or never")
	}
	return s, nil
}

// idleLimitValue is idleLimitSeconds' value, and whether text holds one.
func idleLimitValue(text string) (int, bool) {
	t := strings.TrimSpace(text)
	switch {
	case t == "":
		return 0, true
	case strings.EqualFold(t, "never"):
		return -1, true
	case !digitsOrPoint.MatchString(t):
		return 0, false
	}
	minutes, err := strconv.ParseFloat(t, 64)
	if err != nil || minutes > idleLimitMax {
		return 0, false
	}
	return int(minutes * 60), true
}

// secondsText writes seconds as their box shows them, empty for 0.
func secondsText(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// secondsValue reads a box of seconds, empty for 0, and whether it holds
// a number of them in range.
func secondsValue(text string) (int, bool) {
	t := strings.TrimSpace(text)
	if t == "" {
		return 0, true
	}
	n, err := strconv.Atoi(t)
	if !digits.MatchString(t) || err != nil || n > secondsMax {
		return 0, false
	}
	return n, true
}

// idleLimitProblem is why an idle limit's box, of what, is refused, "".
func idleLimitProblem(text, what string) string {
	if _, err := idleLimitSeconds(text); err != nil {
		return "the " + what + " limit must be " + err.Error()
	}
	return ""
}

// secondsProblem is why a box of seconds, of what, is refused, "".
func secondsProblem(text, what string) string {
	if _, ok := secondsValue(text); !ok {
		return "the " + what + " must be a number of seconds from 0 to " + strconv.Itoa(secondsMax)
	}
	return ""
}

// optionsProblem is why an option the engine shows is refused, nil for
// none.
func (f *connForm) optionsProblem(e db.Engine) error {
	for _, o := range []struct {
		shown bool
		field formField
		why   string
	}{
		{e.Transactions(), fieldIdleTx, idleLimitProblem(f.idleText, "idle transaction")},
		{!e.IsFile(), fieldIdleConn, idleLimitProblem(f.idleConnText, "idle connection")},
		{e.IsSQL() && !e.IsFile() && !connectionFields(e).KeepsAlive, fieldKeepAlive, secondsProblem(f.keepAliveText, "keep-alive")},
		{e.IsSQL(), fieldTimeout, secondsProblem(f.timeoutText, "statement timeout")},
	} {
		if o.shown && o.why != "" {
			return formError{o.field, errors.New(o.why)}
		}
	}
	return nil
}

// The Options section's boxes and their units stand in two columns.
const (
	optionBoxWidth  = 78
	optionUnitWidth = 26
)

// optionBox is a setting's box of text, right-aligned, empty for what
// placeholder says, and its unit after it. With menu, it offers its
// default and Never in a menu at its end, which Alt+Down opens too; never
// in it hides the unit, which keeps its room.
func (f *connForm) optionBox(name string, text *string, unit string, placeholder func() string, field formField, problem func() string, menu *bool) {
	word := map[string]string{"min": "minutes", "sec": "seconds"}[unit]
	neverFn := func() bool {
		_ = f.verSig().Get()
		return strings.EqualFold(strings.TrimSpace(*text), "never")
	}
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
		ui.Box().Style(style.Width(optionBoxWidth), style.NoShrink(true)).Children(func() {
			in := ui.TextInput(bindValue(&f.bind, text, nil)).Placeholder(placeholder).Label(name + ", " + word)
			in.Style(style.TextAlign(style.End), style.Width(optionBoxWidth))
			if problem != nil {
				in.Invalid(func() bool { return problem() != "" })
			}
			f.focusIf(field, in)
			if menu == nil {
				return
			}
			in.Style(style.PaddingEnd(widgets.Space(widgets.SpaceXXL)))
			menuSig := ui.NewSignal(false)
			in.OnShortcut(ui.Alt, ui.KeyDown, func() {
				menuSig.Set(true)
			})
			ui.Row().Style(style.Position(style.Absolute), style.Top(0), style.Bottom(0), style.Right(3), style.Align(style.Center)).Children(func() {
				arrow := widgets.SmallIconButton(widgets.IconDropdown, name+": the default or never")
				arrow.PopoverMenuButton(func(m *ui.Menu) {
					m.Item("Default: " + ui.Untrack(placeholder) + " min").Checked(strings.TrimSpace(*text) == "").OnClick(func() {
						*text = ""
						f.sync()
					})
					m.Item("Never").Checked(strings.EqualFold(strings.TrimSpace(*text), "never")).OnClick(func() {
						*text = "never"
						f.sync()
					})
				}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: style.End}, Open: menuSig})
			})
		})
		ui.Text(func() string {
			if neverFn() {
				return ""
			}
			return unit
		}).Style(
			widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()),
			style.Width(optionUnitWidth), style.SingleLine(true),
		)
	})
}

// optionRow is a setting of the Options section on one line: its name,
// which tip explains, and its control at the end, which the name may
// label; problem, why its value is refused, shows under the control.
func optionRow[T ui.StringValue](name string, tip T, problem func() string, control func(name ui.Element)) {
	ui.Column().Style(style.Padding(widgets.PadToolbarY, 0), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Center), style.MinHeight(30)).Children(func() {
			var label ui.Element
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center), style.Grow(1), style.Shrink(1), style.MinWidth(0)).Children(func() {
				label = ui.Text(name).Style(style.FontWeight(500), style.SingleLine(true), style.Shrink(1)).Tooltip(tip)
				ui.Icon(widgets.IconInfo).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor())).Tooltip(tip)
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.NoShrink(true)).Children(func() { control(label) })
		})
		if problem != nil {
			ui.Show(func() bool { return problem() != "" }, func() {
				widgets.FormError(problem).Style(style.AlignSelf(style.End))
			})
		}
	})
}
