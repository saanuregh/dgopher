package app

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// connectSurfaceWidth is the connecting surface's content width.
const connectSurfaceWidth = 560

// rowStages are the hops the agreement's rows belong to, by label; a row
// not here, or of a hop the route has not, belongs to the server's.
var rowStages = map[string]db.ConnectStage{"Proxy": db.StageProxy, "SSH": db.StageSSH, "Jump hosts": db.StageSSH, "SSH secret": db.StageSSH,
	"Run before": db.StageCommand, "Run after": db.StageCommand, "Statements": db.StageStatements}

// flowTitle is the surface's title for fl.
func flowTitle(fl *connectFlow) string {
	switch fl.step {
	case stepAgree:
		return "Connect to " + fl.cfg.Name + "?"
	case stepFailed, stepHostKeyChanged:
		return "Could not connect to " + fl.cfg.Name
	}
	return "Connecting to " + fl.cfg.Name
}

// run is how fl's connect went along the route.
func (fl *connectFlow) run() routeRun {
	switch fl.step {
	case stepConnecting, stepChallenge:
		return routeRun{running: true, reached: fl.stage, started: fl.started}
	case stepHostKey, stepHostKeyChanged:
		return routeRun{failed: true, failedAt: db.StageSSH, started: fl.started, ended: fl.ended}
	case stepFailed:
		return routeRun{failed: true, failedAt: fl.hop, started: fl.started, ended: fl.ended}
	}
	return routeRun{}
}

// askedHop is the hop of the route that holds fl's question or failure:
// the last for the password, which the sign-in uses, else the one that
// stopped.
func askedHop(states []hopShown, fl *connectFlow) int {
	if fl.step != stepPassword {
		if i := slices.IndexFunc(states, func(s hopShown) bool { return s.state == hopFailed || s.state == hopRunning }); i >= 0 {
			return i
		}
	}
	return len(states) - 1
}

// agreementRows places the agreement's rows on the route's hops, and
// returns apart the rows of the care taken with the connection, which is
// no hop.
func agreementRows(route []routeHop, fl *connectFlow) (byHop [][]agreementRow, care []agreementRow) {
	n := min(fl.routeRows, len(fl.details))
	byHop = make([][]agreementRow, len(route))
	server := slices.IndexFunc(route, func(h routeHop) bool { return h.stage == db.StageServer })
	if server < 0 {
		server = len(route) - 1
	}
	for _, d := range fl.details[:n] {
		i := server
		if s, ok := rowStages[d.Label]; ok {
			if j := slices.IndexFunc(route, func(h routeHop) bool { return h.stage == s }); j >= 0 {
				i = j
			}
		}
		byHop[i] = append(byHop[i], d)
	}
	return byHop, fl.details[n:]
}

// connectSurface mounts the first connect that needs the user: its
// question on the hop it is about, then the hops ticking once answered,
// or why it failed. It closes by itself once connected; Escape answers
// Cancel, and hides a connect under way.
func (a *App) connectSurface() {
	front := func() *connectFlow {
		_ = a.connectVer.Get()
		if f := a.dialogSlots.connForm.Get(); f != nil {
			_ = f.open.Get()
			_ = f.verSig().Get()
		}
		for _, fl := range a.flows {
			if fl.conn != nil {
				_ = a.TrackConn(fl.conn)
			}
		}
		a.followFlows()
		flows := a.surfaceFlows()
		if len(flows) == 0 {
			return nil
		}
		return flows[0]
	}
	ui.DynamicOn(front, func(fl *connectFlow) {
		if fl == nil {
			return
		}
		open := ui.NewSignal(true)
		ui.Watch(open.Get, func(on, prev bool) {
			if prev && !on && a.flowOf(fl.conn) == fl {
				if fl.step == stepConnecting {
					a.dropFlow(fl) // hidden: the connect goes on
					if fl.prompt != nil {
						// What the server asks still needs you: a notification keeps it.
						a.promptNotice(fl.cfg.Name, fl.prompt)
					}
				} else {
					a.cancelFlow(fl)
				}
			}
		})
		a.connectSurfaceDialog(open, fl)
	})
}

func (a *App) connectSurfaceDialog(open *ui.Signal[bool], fl *connectFlow) {
	titleFn := func() string {
		_ = fl.verSig().Get()
		return flowTitle(fl)
	}
	widgets.Dialog(open, connectSurfaceWidth, func(panel ui.Element) {
		panel.Role(ui.RoleAlertDialog).Label(titleFn)
		ui.Box().Style(style.Width(style.Fill), style.Height(3), style.NoShrink(true), style.Background(func() style.Color {
			_ = fl.verSig().Get()
			return widgets.EnvColor(&fl.cfg)
		}))
		widgets.DialogHeader(func() {
			ui.DynamicOn(func() db.Engine {
				_ = fl.verSig().Get()
				return fl.cfg.Engine
			}, func(e db.Engine) {
				widgets.EngineBadge(e, true).Style(style.Width(28), style.Height(20))
			})
			ui.Text(titleFn).Style(style.FontSize(widgets.TextTitle), style.FontWeight(style.Bold), style.SingleLine(true), style.Shrink(1)).Tooltip(titleFn)
			ui.Spacer()
			ui.DynamicOn(func() int {
				_ = a.connectVer.Get()
				return len(a.surfaceFlows())
			}, func(n int) {
				if n > 1 {
					ui.Textf("1 of %d", n).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.NoShrink(true))
				}
			})
			ui.DynamicOn(func() db.Environment {
				_ = fl.verSig().Get()
				return fl.cfg.Env
			}, func(db.Environment) {
				envChip(&fl.cfg)
			})
		})
		ui.Dynamic(func() {
			_ = fl.verSig().Get()
			if fl.step == stepFailed && fl.teleport != nil {
				_ = a.connectVer.Get()
			}
			route := formRoute(withAlias(fl.cfg))
			states := askedStates(fl.run().states(route), fl)
			if fl.step == stepAgree {
				agreementNotice(fl)
			}
			ui.ScrollView().Style(style.Shrink(1)).Children(func() {
				ui.Column().Style(style.Padding(16, widgets.DialogPad)).Children(func() { a.surfaceRoute(fl, route, states) })
			})
			a.surfaceFooter(fl)
		})
	})
}

// envChip names the environment of cfg in its color.
func envChip(cfg *db.Config) {
	c := ui.Current()
	env := cfg.Env
	col := widgets.SafetyColor(cfg)
	fill := func() style.Color {
		f, _ := widgets.EnvironmentLabel(env, col, c.Theme().Background)
		return f
	}
	ink := func() style.Color {
		_, k := widgets.EnvironmentLabel(env, col, c.Theme().Background)
		return k
	}
	ui.Row().Style(style.Gap(5), style.Padding(2, 8), style.Radius(widgets.RadiusRound), style.Background(fill), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Box().Style(style.Width(6), style.Height(6), style.Radius(widgets.RadiusRound), style.Background(ink))
		ui.Text(env.Label()).Style(style.FontSize(widgets.TextMeta), style.FontWeight(600), style.TextColor(ink))
	})
}

// agreementNotice says, over the route, that the project's file chose
// it, and what changed since the user last agreed.
func agreementNotice(fl *connectFlow) {
	what, sets, ask := "where this connection sends your password", "sets", "Agree to the route below, or cancel and ask whoever set it."
	if fl.cfg.Engine.IsFile() {
		what = "the file this connection opens"
	} else if runsCommand(&fl.cfg) {
		what += ", and a command it runs on this computer"
	}
	if fl.changed() {
		sets, ask = "changed", "Agree to the route below, or cancel and ask whoever changed it."
	}
	ui.Row().Style(style.Padding(10, widgets.DialogPad), style.Gap(8), style.Align(style.Start), style.Background(widgets.TintNotice(style.Palette.Warning)), style.BorderColor(style.Palette.
		Warning.Alpha(0.25)), style.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Icon(widgets.IconAlert).Style(style.TextColor(style.Palette.Warning), style.FontSize(widgets.IconMedium), style.Margin(2, 0, 0, 0))
		ui.Column().Style(style.Gap(2), style.Grow(1), style.Shrink(1)).Children(func() {
			ui.Text(fl.project + "’s project file " + sets + " " + what + ".").Style(style.FontWeight(600))
			ui.Text(ask).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		})
	})
}

// surfaceRoute draws fl's route: each hop with what fl asks or says of
// it, and the care taken under the agreement.
func (a *App) surfaceRoute(fl *connectFlow, route []routeHop, states []hopShown) {
	var rows [][]agreementRow
	var care []agreementRow
	if fl.step == stepAgree {
		rows, care = agreementRows(route, fl)
	}
	at := askedHop(states, fl)
	ui.Column().Children(func() {
		for i, h := range route {
			var below func()
			switch {
			case fl.step == stepAgree && len(rows[i]) > 0:
				r := rows[i]
				below = func() { factRows(r, fl.changed()) }
				h.detail, h.more = "", "" // its address is among its facts
			case i != at:
			case fl.prompt != nil:
				below = func() {
					a.promptAsk(fl, func() {
						if fl.step == stepChallenge {
							fl.answerPrompt()
						}
					})
				}
			case fl.step == stepPassword:
				below = func() {
					passwordAsk(fl, "", func() { a.answerFlow(fl) })
				}
			case fl.step == stepHostKey:
				below = func() { hostKeyAsk(fl, false, nil) }
			case fl.step == stepHostKeyChanged:
				below = func() { refusalBlock("The SSH host key changed.", fl.report.Detail, fl.fingerprint) }
			case fl.step == stepFailed && fl.teleport != nil:
				below = func() { a.teleportAsk(fl) }
			case fl.step == stepFailed:
				hint := fl.kind.Hint()
				if fl.reason != "" {
					hint = fl.reason
				}
				below = func() { refusalBlock(hint, fl.report.Detail, "") }
			}
			hopView(h, states[i], tlsNote(h), widgets.MutedColor(), i == len(route)-1, connectSurfaceWidth-30, below)
		}
	})
	if len(care) > 0 {
		ui.Box().Style(style.Height(14))
		sectionHeading("Care taken", nil)
		ui.Column().Style(style.PaddingStart(30)).Children(func() { factRows(care, fl.changed()) })
	}
}

// waitingClock ticks "Waiting 0:42" once a second on the UI clock.
func waitingClock(since time.Time) {
	c := ui.Current()
	elapsed := func() time.Duration { return max(0, c.Now().Sub(since)) }
	d := elapsed()
	label := ui.NewSignal("Waiting " + waitedText(d))
	var cancel func()
	var tick func()
	tick = func() {
		d := elapsed()
		label.Set("Waiting " + waitedText(d))
		cancel = c.After(time.Second-d%time.Second, tick)
	}
	cancel = c.After(time.Second-d%time.Second, tick)
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	})
	ui.Text(label).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.NoShrink(true))
}

// surfaceFooter is the surface's last bar: what its keys do, or a note,
// at the left, and the buttons of fl's step.
func (a *App) surfaceFooter(fl *connectFlow) {
	note := func(text string) {
		ui.Text(text).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1))
	}
	hint := func(keys, what string) {
		widgets.Keycap(keys)
		ui.Text(what).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.NoShrink(true), style.MarginEnd(6))
	}
	widgets.DialogActions(func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Shrink(1), style.MinWidth(0), style.Overflow(style.Clip)).Children(func() {
			switch fl.step {
			case stepAgree:
				hint(keymap.First(keymap.ConfirmDialog), "connect")
				hint("Esc", "cancel")
			case stepPassword:
				hint("↵", "connect")
				hint("Esc", "cancel")
			case stepHostKey:
				note("Saved to DGopher’s known_hosts")
			case stepChallenge:
				hint("↵", "continue")
				hint("Esc", "cancel")
			case stepConnecting:
				if fl.prompt != nil && widgets.FirstLink(fl.prompt.Instruction) != "" {
					hint("↵", "open page")
				}
				note("Closes when connected")
			case stepFailed:
				note("Also in the notifications")
			}
		})
		ui.Spacer()
		switch fl.step {
		case stepAgree, stepPassword, stepHostKey:
			ui.Button("Cancel").OnClick(func() {
				a.cancelFlow(fl)
			})
			action := "Connect"
			if fl.step == stepHostKey {
				ui.Button("Copy Key").Tooltip("Copy the server’s key, to compare it").OnClick(func() {
					a.WriteClipboard(fl.fingerprint)
				})
				action = "Trust and Connect"
			}
			widgets.OnConfirm(ui.PrimaryButton(action), func() {
				a.answerFlow(fl)
			})
		case stepHostKeyChanged:
			ui.Button("Copy").Tooltip("Copy what happened").OnClick(func() {
				a.WriteClipboard(fl.report.Detail)
			})
			widgets.OnConfirm(ui.PrimaryButton("Close"), func() {
				a.dropFlow(fl)
			})
		case stepChallenge:
			ui.Button("Cancel").OnClick(func() {
				a.cancelFlow(fl)
			})
			widgets.OnConfirm(ui.PrimaryButton("Continue"), func() {
				fl.answerPrompt()
			})
		case stepConnecting:
			if fl.prompt != nil {
				waitingClock(fl.prompt.since)
			}
			link := ""
			if fl.prompt != nil {
				link = widgets.FirstLink(fl.prompt.Instruction)
			}
			ui.Button("Stop").Tooltip("Stop connecting").OnClick(func() {
				a.cancelFlow(fl)
			})
			if link != "" {
				widgets.OnConfirm(ui.PrimaryButton("Open Page").Tooltip(link), func() {
					a.openLink(link)
				})
			}
		case stepFailed:
			if fl.teleport != nil {
				a.teleportButtons(fl)
				break
			}
			ui.Button("Copy").Tooltip("Copy the error").OnClick(func() {
				a.WriteClipboard(fl.report.Detail)
			})
			edit, retry := func() { a.editFlow(fl) }, func() { a.retryFlow(fl) }
			main, mainDo, other, otherDo := "Edit Connection", edit, "Retry", retry
			if retryFirst(fl.kind) {
				main, mainDo, other, otherDo = other, otherDo, main, mainDo
			}
			ui.Button(other).OnClick(func() {
				otherDo()
			})
			widgets.OnConfirm(ui.PrimaryButton(main), mainDo)
		}
	})
}

// factRows lists rows of what the user agrees to, a label and a value
// each.
func factRows(rows []agreementRow, quiet bool) {
	ui.Column().Style(style.Gap(3), style.Margin(6, 0, 0, 0)).Children(func() {
		for _, d := range rows {
			ui.Row().Style(style.Gap(10), style.Align(style.Start)).Children(func() {
				ui.Text(d.Label).Style(style.FontSize(widgets.TextSmall), style.Width(130), style.NoShrink(true), style.TextColor(widgets.MutedColor()))
				ui.Row().Style(style.Gap(6), style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Align(style.Start)).Children(func() { factValue(d, quiet) })
			})
		}
	})
}

// factRowsNarrow lists rows as factRows does, for a narrow column: each
// label over its value.
func factRowsNarrow(rows []agreementRow, quiet bool) {
	ui.Column().Style(style.Gap(4), style.Margin(6, 0, 0, 0)).Children(func() {
		for _, d := range rows {
			ui.Column().Style(style.Gap(1)).Children(func() {
				ui.Text(d.Label).Style(style.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
				ui.Row().Style(style.Gap(6), style.Align(style.Start), style.Wrap(true)).Children(func() { factValue(d, quiet) })
			})
		}
	})
}

// factValue is a fact row's value: bold and said to be changed when it
// changed, which a color alone would not tell everyone; when quiet, muted.
func factValue(d agreementRow, quiet bool) {
	value := ui.Text(d.Value).Style(style.FontSize(widgets.TextSmall), style.Shrink(1)).Selectable()
	switch {
	case d.Changed:
		value.Style(style.FontWeight(600))
		ui.Text("changed").Style(style.FontSize(widgets.TextMeta), style.FontWeight(600), style.TextColor(style.Palette.Warning), style.Padding(0, 6), style.Radius(widgets.RadiusSmall), style.Background(widgets.TintNotice(style.Palette.
			Warning)), style.NoShrink(true))
	case quiet:
		value.Style(style.TextColor(widgets.MutedColor()))
	}
}

// askBox is the box a question sits in under its hop.
func askBox(fn func()) ui.Element {
	return ui.Column().Style(style.Margin(8, 0, 0, 0), style.Padding(10, 12), style.Gap(6), style.Radius(widgets.RadiusMedium), style.Background(widgets.TintNotice(style.Palette.
		Accent))).Children(fn)
}

// passwordAsk asks fl's password under its hop, note under the field;
// submitting with Enter runs onSubmit.
func passwordAsk(fl *connectFlow, note string, onSubmit func()) {
	askBox(func() {
		passwordFields(fl, 0, func(label string) {
			ui.Text(label).Style(style.FontSize(widgets.TextSmall), style.FontWeight(500))
		}, onSubmit)
		if note != "" {
			ui.Text(note).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		}
	})
}

// passwordFields asks fl's password wherever it is asked: that the
// keychain lost it, title drawn with the field's label, the field, at
// most maxWidth wide when not 0, and the offer to keep it, which shows
// whenever it would be kept. Submitting with Enter runs onSubmit.
func passwordFields(fl *connectFlow, maxWidth float32, title func(label string), onSubmit func()) {
	label := "Password for " + cmp.Or(fl.cfg.User, fl.cfg.Name)
	if fl.offerKeep {
		ui.Text("The keychain no longer has this password.").Style(style.FontSize(widgets.TextSmall), style.FontWeight(600))
	}
	title(label)
	in := ui.TextInput(bindValue(&fl.bind, &fl.password, nil)).Password(true).OnSubmit(func() {
		if onSubmit != nil {
			onSubmit()
		}
	}).Key(fmt.Sprintf("password-%p", fl)).AutoFocus().Label(label)
	if maxWidth > 0 {
		in.Style(style.MaxWidth(maxWidth))
	}
	if fl.offerKeep {
		ui.Checkbox(bindValue(&fl.bind, &fl.keep, nil), "Keep it in the system keychain")
	}
}

// hostKeyAsk shows the key of the SSH server fl met for the first time,
// to compare, short in the sheet's narrow panel, with buttons under it
// when buttons is set.
func hostKeyAsk(fl *connectFlow, short bool, buttons func()) {
	askBox(func() {
		if short {
			ui.Row().Style(style.Gap(4), style.Wrap(true)).Children(func() {
				ui.Text("First time here.").Style(style.FontSize(widgets.TextSmall), style.FontWeight(600))
				ui.Text("Compare its key:").Style(style.FontSize(widgets.TextSmall))
			})
		} else {
			ui.Text("First time connecting to this SSH server.").Style(style.FontWeight(600))
			ui.Text("Compare its key with one you got from its administrator:").Style(style.FontSize(widgets.TextSmall))
		}
		ui.Text(fl.fingerprint).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextSmall)).Selectable()
		if buttons != nil {
			ui.Row().Style(style.Gap(6), style.Margin(2, 0, 0, 0)).Children(buttons)
		}
	})
}

// refusalBlock says under a hop why it failed: hint in bold, then text,
// as the error or the refusal said it, and mono, a key to compare.
func refusalBlock(hint, text, mono string) {
	ui.Column().Style(style.Margin(8, 0, 0, 0), style.Padding(10, 12), style.Gap(4), style.Radius(widgets.RadiusMedium), style.Background(widgets.TintNotice(style.Palette.Danger))).Children(func() {
		if hint != "" {
			ui.Text(hint).Style(style.FontSize(widgets.TextSmall), style.FontWeight(600))
		}
		if mono != "" {
			ui.Text(text).Style(style.FontSize(widgets.TextSmall)).Selectable()
			ui.Text(mono).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextMeta), style.TextColor(style.Palette.Danger)).Selectable()
			return
		}
		ui.Text(text).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor())).Selectable()
	})
}
