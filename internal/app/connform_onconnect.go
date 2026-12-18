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

	"github.com/egoist/mygo/style"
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
func (f *connForm) onConnectSection(a *App, engine db.Engine) {
	sectionHeading("On connect", nil)
	o := &f.cfg.OnConnect
	ui.Column().Children(func() {
		if !engine.IsFile() {
			sheetRow(rowOf{
				name: "Run before", tip: "A command run before connecting, as a VPN or a port forward.",
				noteFn: func() string { _ = f.verSig().Get(); return shownWhen(f.runBefore, o.Before) }, mono: true,
				control: func() {
					ui.Switch(bindValue(&f.bind, &f.runBefore, nil), "").Label("Run before")
				},
			})
			ui.Show(func() bool { _ = f.verSig().Get(); return f.runBefore }, func() {
				f.beforeFields(a)
			})
			sheetRow(rowOf{
				name: "Run after", tip: "A command run after disconnecting.",
				noteFn: func() string { _ = f.verSig().Get(); return shownWhen(f.runAfter, o.After) }, mono: true,
				control: func() {
					ui.Switch(bindValue(&f.bind, &f.runAfter, nil), "").Label("Run after")
				},
			})
			ui.Show(func() bool { _ = f.verSig().Get(); return f.runAfter }, func() {
				fieldsUnder(func() {
					sheetFieldFor("Command", "", nil, func(bind func(ui.Element)) {
						bind(f.focusIf(fieldAfter, f.monoInput(&o.After, "a command, as wg-quick down corp", "Run after command")))
					}).Description("Runs after every disconnect, idle ones too, and as DGopher quits.").Error(f.fieldErrorFn(fieldAfter))
				})
			})
		}
		if engine.IsSQL() {
			sheetRow(rowOf{
				name: "Statements", tip: "SQL run on every new session.",
				noteFn: func() string { _ = f.verSig().Get(); return statementsNote(f) },
				control: func() {
					ui.Switch(bindValue(&f.bind, &f.runStatements, nil), "").Label("Statements")
				},
			})
			ui.Show(func() bool { _ = f.verSig().Get(); return f.runStatements }, func() {
				fieldsUnder(func() {
					ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
						buf := ui.NewTextBuffer(o.Statements)
						ui.Watch(buf.Edits, func(_, _ uint64) {
							if v := buf.String(); o.Statements != v {
								o.Statements = v
								f.onFieldChange()
							}
						})
						f.bind.addSync(func() {
							if buf.String() != o.Statements {
								buf.Set(o.Statements)
							}
						})
						area := ui.TextAreaBuffer(buf).Placeholder("SET search_path = app, public;")
						area.Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody), style.MinHeight(56)).Label("Statements")
						f.focusIf(fieldStatements, area.Element)
						selectStmt := func() {
							if n := f.selectStatement; n > 0 {
								f.selectStatement = 0
								if start, end, ok := statementRange(engineByLabel(f.engine), o.Statements, n); ok {
									area.SetTextSelection(start, end)
								}
							}
						}
						selectStmt()
						ui.Watch(f.focusVerSig().Get, func(_, _ uint64) { selectStmt() })
						errFn := f.fieldErrorFn(fieldStatements)
						ui.Dynamic(func() {
							if why := errFn(); why != "" {
								widgets.FormError(why)
							} else {
								fieldNote("Run on every new session, reconnects too. A failing one stops the connect.",
									"Run in order on each new session of the connection, the editors', the navigator's and the reads', so a reconnect gets them too. Checked by the safety policy when you save.",
									widgets.MutedColor())
							}
						})
					})
				})
			})
		}
	})
}

// beforeFields are the Run before command, and how the connect waits
// for it: its end, or its readiness while it keeps running.
func (f *connForm) beforeFields(a *App) {
	o := &f.cfg.OnConnect
	fieldsUnder(func() {
		sheetFieldFor("Command", "", func() {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
				f.kubectlLink(a)
				f.teleportLink(a)
			})
		}, func(bind func(ui.Element)) {
			bind(f.focusIf(fieldBefore, f.monoInput(&o.Before, "a command, as wg-quick up corp", "Run before command")))
		}).Description("Started without a shell; for pipes, write sh -c '…'.").Error(f.fieldErrorFn(fieldBefore))
		ui.Dynamic(func() {
			_ = f.verSig().Get()
			if note := f.teleportLoginNote(a); note != "" {
				fieldNote(note, "", widgets.MutedColor())
			}
		})
		offFn := func() string {
			_ = f.verSig().Get()
			return widgets.When(!o.KeepRunning, "Only when the command keeps running.")
		}
		fieldRow(span(6, func() {
			ui.Field("After it starts", func() {
				initial := 0
				if o.KeepRunning {
					initial = 1
				}
				modeSig := ui.NewSignal(initial)
				ui.Watch(modeSig.Get, func(m, _ int) {
					keep := m == 1
					if o.KeepRunning != keep {
						o.KeepRunning = keep
						f.onFieldChange()
					}
				})
				ui.Watch(f.verSig().Get, func(_, _ uint64) {
					want := 0
					if o.KeepRunning {
						want = 1
					}
					if modeSig.Peek() != want {
						modeSig.Set(want)
					}
				})
				ui.Segmented(modeSig, "Wait for it to end", "Keep it running").Label("After it starts")
			})
		}), span(4, func() {
			ui.Field("Ready when open", func() {
				f.focusIf(fieldReadyAt, widgets.Unavailable(f.monoInput(&o.ReadyAt, "none: ready after 1 s", "Ready when open"), offFn))
			}).Error(f.fieldErrorFn(fieldReadyAt))
		}), span(2, func() {
			ui.Field("Within", func() {
				in := ui.TextInput(bindValue(&f.bind, &f.readyWithinText, nil)).Placeholder(strconv.Itoa(db.DefaultReadyWithin) + " s").Label("Ready within, in seconds")
				f.focusIf(fieldReadyWithin, widgets.Unavailable(in, offFn))
			}).Error(f.fieldErrorFn(fieldReadyWithin))
		}))
	})
}

// monoInput is a text box in the code font, as for a command line.
func (f *connForm) monoInput(value *string, placeholder, label string) ui.Element {
	return ui.TextInput(bindValue(&f.bind, value, nil)).Placeholder(placeholder).Label(label).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextBody))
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
