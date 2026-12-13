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
	"dgopher/internal/safety"
	"dgopher/internal/sqltext"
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

// onConnectForm is the On connect section's state: which of its rows are
// switched on, the ready wait as typed, and the statements a save on
// production was agreed to.
type onConnectForm struct {
	runBefore, runAfter, runStatements bool
	readyWithinText                    string
	agreedStatements                   string
	// selectStatement is the statement Show Field selects next, 0 for none.
	selectStatement int
}

// initOnConnect switches on the On connect rows the connection uses.
func (f *connForm) initOnConnect() {
	o := f.cfg.OnConnect
	f.runBefore = strings.TrimSpace(o.Before) != ""
	f.runAfter = strings.TrimSpace(o.After) != ""
	f.runStatements = strings.TrimSpace(o.Statements) != ""
	f.readyWithinText = ""
	if o.ReadyWithin != 0 {
		f.readyWithinText = strconv.Itoa(o.ReadyWithin)
	}
}

// onConnectConfig keeps of cfg's On connect what the section shows: the
// rows switched on, for an engine that has them, and the ready address
// and wait only for a command kept running.
func (f *connForm) onConnectConfig(cfg *db.Config) {
	o := &cfg.OnConnect
	o.Before, o.After, o.ReadyAt = strings.TrimSpace(o.Before), strings.TrimSpace(o.After), strings.TrimSpace(o.ReadyAt)
	o.Statements = strings.TrimSpace(o.Statements)
	o.ReadyWithin, _ = strconv.Atoi(strings.TrimSpace(f.readyWithinText))
	if !f.runBefore || cfg.Engine.IsFile() {
		o.Before, o.KeepRunning = "", false
	}
	if !o.KeepRunning {
		o.ReadyAt, o.ReadyWithin = "", 0
	}
	if !f.runAfter || cfg.Engine.IsFile() {
		o.After = ""
	}
	if !f.runStatements || !cfg.Engine.IsSQL() {
		o.Statements = ""
	}
}

// onConnectProblem is why the section's values are refused: a wait that
// is not a number, or a statement that writes on a read-only connection.
func (f *connForm) onConnectProblem(cfg *db.Config) error {
	if cfg.OnConnect.KeepRunning && f.runBefore {
		if t := strings.TrimSpace(f.readyWithinText); t != "" {
			if n, err := strconv.Atoi(t); err != nil || n < 0 {
				return formError{fieldReadyWithin, errors.New("the ready wait must be a number of seconds")}
			}
		}
	}
	for i, s := range safety.Analyze(cfg, cfg.OnConnectStatements()) {
		if v := safety.ReviewSQL(cfg, []safety.Statement{s}); v.Blocked != "" {
			if writes(s) {
				return formError{fieldStatements, fmt.Errorf("Statement %d writes, and this connection is read-only.", i+1)}
			}
			return formError{fieldStatements, fmt.Errorf("Statement %d would turn the session's read-only setting off, and this connection is read-only.", i+1)}
		}
	}
	return nil
}

// writes reports whether s changes data or the schema.
func writes(s safety.Statement) bool {
	return s.Analysis.Class == sqltext.Write || s.Analysis.Class == sqltext.DDL
}

// confirmStatements asks, before the connection is saved with statements
// the safety policy confirms, as writes on production or a DELETE without
// WHERE anywhere, once for all of them; then is the save. It reports
// whether it asked: a save of the statements and environment agreed to,
// or loaded unchanged, does not ask again.
func (f *connForm) confirmStatements(a *App, cfg db.Config, then func()) bool {
	key := string(cfg.Env) + "\x00" + cfg.OnConnect.Statements
	if key == f.agreedStatements || f.editing != nil && cfg.OnConnect.Statements == f.loaded.OnConnect.Statements && cfg.Env == f.loaded.Env {
		return false
	}
	var numbers, shown, reasons []string
	verdict := safety.Verdict{Confirm: true}
	allWrites := true
	for i, s := range safety.Analyze(&cfg, cfg.OnConnectStatements()) {
		v := safety.ReviewSQL(&cfg, []safety.Statement{s})
		if !v.Confirm {
			continue
		}
		numbers = append(numbers, strconv.Itoa(i+1))
		shown = append(shown, s.SQL+";")
		reasons = append(reasons, v.Reasons...)
		verdict.TypeName = verdict.TypeName || v.TypeName
		allWrites = allWrites && cfg.Env == db.Production && writes(s) && !s.Analysis.Dangerous
	}
	if len(numbers) == 0 {
		return false
	}
	which, verb := "Statement "+numbers[0], "writes"
	if len(numbers) > 1 {
		which, verb = "Statements "+strings.Join(numbers[:len(numbers)-1], ", ")+" and "+numbers[len(numbers)-1], "write"
	}
	reason := which + " " + verb + ", and will run on every new session of this production connection."
	if !allWrites {
		reason = which + " will run on every new session: " + strings.Join(slices.Compact(reasons), "; ") + "."
	}
	verdict.Reasons = []string{reason}
	cn := f.editing
	if cn == nil {
		cn = &connection.Conn{Config: cfg}
	}
	a.AskConfirm(cn, verdict, "Save "+cfg.Name+"?", "Save", strings.Join(shown, "\n"), func() {
		f.agreedStatements = key
		then()
	})
	return true
}

// onConnectSection is what runs as the connection connects and
// disconnects: commands for a server, statements for SQL.
func (f *connForm) onConnectSection(a *App, c *ui.Context, engine db.Engine) {
	sectionHeading(c, "On connect", nil)
	o := &f.cfg.OnConnect
	ui.Column(c).Children(func() {
		if !engine.IsFile() {
			sheetRow(c, rowOf{name: "Run before", tip: "A command run before connecting, as a VPN or a port forward.",
				note: shownWhen(f.runBefore, o.Before), mono: true, control: func() {
					ui.Switch(c, &f.runBefore).Label("Run before")
				}})
			if f.runBefore {
				f.beforeFields(a, c)
			}
			sheetRow(c, rowOf{name: "Run after", tip: "A command run after disconnecting.", note: shownWhen(f.runAfter, o.After), mono: true, control: func() {
				ui.Switch(c, &f.runAfter).Label("Run after")
			}})
			if f.runAfter {
				fieldsUnder(c, func() {
					sheetField(c, "Command", "", nil, func() {
						f.focusIf(fieldAfter, monoInput(c, &o.After, "a command, as wg-quick down corp", "Run after command"))
					}).Description("Runs after every disconnect, idle ones too, and as DGopher quits.").Error(f.fieldError(fieldAfter))
				})
			}
		}
		if engine.IsSQL() {
			sheetRow(c, rowOf{name: "Statements", tip: "SQL run on every new session.", note: statementsNote(f), control: func() {
				ui.Switch(c, &f.runStatements).Label("Statements")
			}})
			if f.runStatements {
				fieldsUnder(c, func() {
					ui.Column(c).Gap(5).Children(func() {
						area := ui.TextArea(c, &o.Statements).Font(widgets.MonoFont).FontSize(widgets.TextBody).MinHeight(56).
							Placeholder("SET search_path = app, public;").Label("Statements")
						f.focusIf(fieldStatements, area)
						if n := f.selectStatement; n > 0 {
							f.selectStatement = 0
							if start, end, ok := statementRange(engine, o.Statements, n); ok {
								area.SetTextSelection(start, end)
							}
						}
						if why := f.fieldError(fieldStatements); why != "" {
							widgets.FormError(c, why)
						} else {
							fieldNote(c, "Run on every new session, reconnects too. A failing one stops the connect.",
								"Run in order on each new session of the connection, the editors', the navigator's and the reads', so a reconnect gets them too. Checked by the safety policy when you save.",
								widgets.PaletteOf(c).Muted)
						}
					})
				})
			}
		}
	})
}

// beforeFields are the Run before command, and how the connect waits
// for it: its end, or its readiness while it keeps running.
func (f *connForm) beforeFields(a *App, c *ui.Context) {
	o := &f.cfg.OnConnect
	fieldsUnder(c, func() {
		sheetField(c, "Command", "", func() {
			ui.Row(c).Gap(4).Children(func() {
				f.kubectlLink(a, c)
				f.teleportLink(a, c)
			})
		}, func() {
			f.focusIf(fieldBefore, monoInput(c, &o.Before, "a command, as wg-quick up corp", "Run before command"))
		}).Description("Started without a shell; for pipes, write sh -c '…'.").Error(f.fieldError(fieldBefore))
		if note := f.teleportLoginNote(a); note != "" {
			fieldNote(c, note, "", widgets.PaletteOf(c).Muted)
		}
		off := widgets.When(!o.KeepRunning, "Only when the command keeps running.")
		fieldRow(c, span(6, func() {
			ui.Field(c, "After it starts", func() {
				mode := 0
				if o.KeepRunning {
					mode = 1
				}
				if ui.Segmented(c, &mode, "Wait for it to end", "Keep it running").Label("After it starts").Changed() {
					o.KeepRunning = mode == 1
				}
			})
		}), span(4, func() {
			ui.Field(c, "Ready when open", func() {
				f.focusIf(fieldReadyAt, widgets.Unavailable(monoInput(c, &o.ReadyAt, "none: ready after 1 s", "Ready when open"), off))
			}).Error(f.fieldError(fieldReadyAt))
		}), span(2, func() {
			ui.Field(c, "Within", func() {
				in := ui.TextInput(c, &f.readyWithinText).Placeholder(strconv.Itoa(db.DefaultReadyWithin) + " s").Label("Ready within, in seconds")
				f.focusIf(fieldReadyWithin, widgets.Unavailable(in, off))
			}).Error(f.fieldError(fieldReadyWithin))
		}))
	})
}

// monoInput is a text box in the code font, as for a command line.
func monoInput(c *ui.Context, value *string, placeholder, label string) ui.Element {
	return ui.TextInput(c, value).Placeholder(placeholder).Font(widgets.MonoFont).FontSize(widgets.TextBody).Label(label)
}

// shownWhen is text, trimmed, when on, else "".
func shownWhen(on bool, text string) string {
	if !on {
		return ""
	}
	return strings.TrimSpace(text)
}

// statementsNote is the Statements row's note: how many there are.
func statementsNote(f *connForm) string {
	if !f.runStatements {
		return ""
	}
	cfg := db.Config{Engine: engineByLabel(f.engine), OnConnect: f.cfg.OnConnect}
	switch n := len(cfg.OnConnectStatements()); n {
	case 0:
		return ""
	case 1:
		return "1 statement"
	default:
		return strconv.Itoa(n) + " statements"
	}
}
