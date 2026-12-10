package app

import (
	"errors"
	"fmt"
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
func (a *App) confirmStatements(f *connForm, cfg db.Config, then func()) bool {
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
func (a *App) onConnectSection(c *ui.Context, f *connForm, engine db.Engine) {
	sectionHeading(c, "On connect", nil)
	o := &f.cfg.OnConnect
	ui.Column(c).Children(func() {
		if !engine.IsFile() {
			sheetRow(c, rowOf{name: "Run before", tip: "A command run before connecting, as a VPN or a port forward.",
				note: shownWhen(f.runBefore, o.Before), mono: true, control: func() {
					ui.Switch(c, &f.runBefore).Label("Run before")
				}})
			if f.runBefore {
				a.beforeFields(c, f)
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
func (a *App) beforeFields(c *ui.Context, f *connForm) {
	o := &f.cfg.OnConnect
	fieldsUnder(c, func() {
		sheetField(c, "Command", "", func() {
			ui.Row(c).Gap(4).Children(func() {
				a.kubectlLink(c, f)
				a.teleportLink(c, f)
			})
		}, func() {
			f.focusIf(fieldBefore, monoInput(c, &o.Before, "a command, as wg-quick up corp", "Run before command"))
		}).Description("Started without a shell; for pipes, write sh -c '…'.").Error(f.fieldError(fieldBefore))
		if note := a.teleportLoginNote(f); note != "" {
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
