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
func optionsSection(c *ui.Context, f *connForm, engine db.Engine) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	heading := ui.ButtonBase(c).Label("Options").Padding(0).Expanded(f.optionsOpen).Children(func() {
		sectionHeading(c, "Options", func() {
			if n := f.optionsChanged(); n > 0 {
				ui.Text(c, strconv.Itoa(n)+" changed").FontSize(widgets.TextMeta).FontWeight(500).TextColor(t.Accent).
					Padding(1, 8).Radius(widgets.RadiusRound).Background(widgets.TintNotice(t.Accent))
			} else if !f.optionsOpen {
				ui.Text(c, "Auto-connect, commit, idle limits, keep-alive, timeout").FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine()
			}
			chevron := ui.Icon(c, widgets.IconDropdown).FontSize(widgets.IconMedium).TextColor(pal.Muted)
			if f.optionsOpen {
				chevron.Rotate(180)
			}
		}).Grow(1)
	})
	opened := heading.Clicked() && !f.optionsOpen
	if heading.Clicked() {
		f.optionsOpen = !f.optionsOpen
	}
	if !f.optionsOpen {
		return
	}
	env := db.Environments()[f.env]
	settings := ui.Column(c)
	if opened {
		settings.ScrollIntoView()
	}
	settings.Children(func() {
		optionRow(c, "Connect as DGopher starts", "Connect as DGopher starts, and when its editors are shown. Off, the connection opens when you open it, or run a statement in one of its editors.", "", func(name ui.Element) {
			ui.Switch(c, &f.cfg.AutoConnect).Label("Connect as DGopher starts").LabelledBy(name)
		})
		if engine.Transactions() {
			optionRow(c, "Commit", "How statements commit: by default, manual on production and automatic elsewhere.", "", func(ui.Element) {
				mode := max(0, slices.Index(commitLabels, f.commit))
				byDefault := "Default: auto"
				if env == db.Production {
					byDefault = "Default: manual"
				}
				if ui.Segmented(c, &mode, byDefault, "Auto", "Manual").Label("Commit mode").Changed() {
					f.commit = commitLabels[mode]
				}
			})
			tx := int(connection.DefaultIdleTx(env).Minutes())
			why := f.showError(fieldIdleTx, idleLimitProblem(f.idleText, "idle transaction"))
			optionRow(c, "Roll back when idle for", fmt.Sprintf("A transaction left idle this long is rolled back, after a warning you can cancel. Empty takes the environment's default: %d minutes on %s.",
				tx, env.Label()), why, func(ui.Element) {
				f.optionBox(c, "Roll back when idle for", &f.idleText, "min", strconv.Itoa(tx), fieldIdleTx, why, &f.idleTxMenu)
			})
		}
		if !engine.IsFile() {
			conn := connection.DefaultIdleConnection(env)
			why := f.showError(fieldIdleConn, idleLimitProblem(f.idleConnText, "idle connection"))
			optionRow(c, "Disconnect when idle for", fmt.Sprintf("A connection unused this long disconnects; its editors stay, and connect it again when you run. Empty takes the environment's default: %s on %s.",
				idleSpan(conn), env.Label()), why, func(ui.Element) {
				f.optionBox(c, "Disconnect when idle for", &f.idleConnText, "min", strconv.Itoa(int(conn.Minutes())), fieldIdleConn, why, &f.idleConnMenu)
			})
		}
		if engine.IsSQL() && !engine.IsFile() && !connectionFields(engine).KeepsAlive {
			why := f.showError(fieldKeepAlive, secondsProblem(f.keepAliveText, "keep-alive"))
			optionRow(c, "Keep-alive", "Pings each idle tab's connection this often, so that firewalls and proxies do not drop it. Pings do not count as use for the idle limits. Empty is off.", why, func(ui.Element) {
				f.optionBox(c, "Keep-alive", &f.keepAliveText, "sec", "off", fieldKeepAlive, why, nil)
			})
		}
		if engine.OffersCancelChoice() {
			optionRow(c, "Cancel with", "How Esc, Stop and the statement timeout stop a query. Cancel request asks the server on a new connection. "+
				"pg_cancel_backend runs from a separate connection, as gateways such as Warpgate need. Behind pgbouncer or pgcat in transaction mode, keep Cancel request.", "", func(ui.Element) {
				method := 0
				if f.cfg.CancelWith == db.CancelByStatement {
					method = 1
				}
				if ui.Segmented(c, &method, "Cancel request", "pg_cancel_backend").Label("Cancel with").Changed() {
					f.cfg.CancelWith = []db.CancelMethod{db.CancelByRequest, db.CancelByStatement}[method]
				}
			})
		}
		if engine.IsSQL() {
			why := f.showError(fieldTimeout, secondsProblem(f.timeoutText, "statement timeout"))
			optionRow(c, "Statement timeout", "A statement running this long is cancelled. Empty is no timeout.", why, func(ui.Element) {
				f.optionBox(c, "Statement timeout", &f.timeoutText, "sec", "none", fieldTimeout, why, nil)
			})
		}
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
func (f *connForm) optionBox(c *ui.Context, name string, text *string, unit, placeholder string, field formField, problem string, menu *bool) {
	word := map[string]string{"min": "minutes", "sec": "seconds"}[unit]
	never := strings.EqualFold(strings.TrimSpace(*text), "never")
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Width(optionBoxWidth).Shrink(0).Children(func() {
			in := ui.TextInput(c, text).Placeholder(placeholder).TextAlign(ui.End).Width(optionBoxWidth).Label(name + ", " + word)
			if problem != "" {
				in.Invalid(true)
			}
			f.focusIf(field, in)
			if menu == nil {
				return
			}
			in.PaddingEnd(24)
			if in.Shortcut(ui.Alt, ui.KeyDown) {
				*menu = true
			}
			ui.Row(c).Absolute().Top(0).Bottom(0).Right(3).AlignItems(ui.Center).Children(func() {
				arrow := widgets.SmallIconButton(c, widgets.IconDropdown, name+": the default or never")
				arrow.PopoverMenuButton(func(m *ui.Menu) {
					if m.Item("Default: " + placeholder + " min").Checked(strings.TrimSpace(*text) == "").Chosen() {
						*text = ""
					}
					if m.Item("Never").Checked(never).Chosen() {
						*text = "never"
					}
				}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd, Open: menu})
			})
		})
		u := ui.Text(c, unit).FontSize(widgets.TextSmall).TextColor(widgets.PaletteOf(c).Muted).Width(optionUnitWidth).SingleLine()
		if never {
			u.Invisible()
		}
	})
}

// optionRow is a setting of the Options section on one line: its name,
// which tip explains, and its control at the end, which the name may
// label; problem, why its value is refused, shows under the control.
func optionRow(c *ui.Context, name, tip, problem string, control func(name ui.Element)) {
	pal := widgets.PaletteOf(c)
	ui.Column(c).PaddingY(4).BorderWidth(0, 0, 1, 0).BorderColor(c.Theme().Border).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).MinHeight(30).Children(func() {
			var label ui.Element
			ui.Row(c).Gap(5).AlignItems(ui.Center).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				label = ui.Text(c, name).FontWeight(500).SingleLine().Shrink(1).Tooltip(tip)
				ui.Icon(c, widgets.IconInfo).FontSize(widgets.IconSmall).TextColor(pal.Muted).Tooltip(tip)
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() { control(label) })
		})
		if problem != "" {
			widgets.FormError(c, problem).AlignSelf(ui.End)
		}
	})
}
