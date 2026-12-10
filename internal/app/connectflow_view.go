package app

import (
	"cmp"
	"fmt"
	"slices"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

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

// connectSurface shows the first connect that needs the user: its
// question on the hop it is about, then the hops ticking once answered,
// or why it failed. It closes by itself once connected; Escape answers
// Cancel, and hides a connect under way.
func (a *App) connectSurface(c *ui.Context) {
	a.followFlows()
	flows := a.surfaceFlows()
	if len(flows) == 0 {
		return
	}
	fl := flows[0]
	cfg := &fl.cfg
	title := flowTitle(fl)
	route := formRoute(withAlias(fl.cfg))
	states := askedStates(fl.run().states(route), fl)
	open := true
	widgets.Dialog(c, &open, connectSurfaceWidth, func(panel ui.Element) {
		panel.Role(ui.RoleAlertDialog).Label(title)
		ui.Box(c).Height(3).Shrink(0).Background(widgets.EnvColor(cfg))
		widgets.DialogHeader(c, func() {
			widgets.EngineBadge(c, cfg.Engine, true).Size(28, 20)
			widgets.DialogTitle(c, title).SingleLine().Shrink(1).Tooltip(title)
			ui.Spacer(c)
			if len(flows) > 1 {
				ui.Text(c, fmt.Sprintf("1 of %d", len(flows))).FontSize(widgets.TextSmall).TextColor(widgets.PaletteOf(c).Muted).Shrink(0)
			}
			envChip(c, cfg)
		})
		if fl.step == stepAgree {
			agreementNotice(c, fl)
		}
		ui.Scroll(c).Shrink(1).Children(func() {
			ui.Column(c).Padding(16, widgets.DialogPad).Children(func() { a.surfaceRoute(c, fl, route, states) })
		})
		a.surfaceFooter(c, fl)
	})
	if !open && a.flowOf(fl.conn) == fl {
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
}

// envChip names the environment of cfg in its color.
func envChip(c *ui.Context, cfg *db.Config) {
	fill, ink := widgets.EnvironmentLabel(cfg.Env, widgets.SafetyColor(cfg), c.Theme().Background)
	ui.Row(c).Gap(5).Padding(2, 8).Radius(widgets.RadiusRound).Background(fill).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Box(c).Size(6, 6).Radius(widgets.RadiusRound).Background(ink)
		ui.Text(c, cfg.Env.Label()).FontSize(widgets.TextMeta).FontWeight(600).TextColor(ink)
	})
}

// agreementNotice says, over the route, that the project's file chose
// it, and what changed since the user last agreed.
func agreementNotice(c *ui.Context, fl *connectFlow) {
	t := c.Theme()
	what, sets, ask := "where this connection sends your password", "sets", "Agree to the route below, or cancel and ask whoever set it."
	if fl.cfg.Engine.IsFile() {
		what = "the file this connection opens"
	} else if runsCommand(&fl.cfg) {
		what += ", and a command it runs on this computer"
	}
	if fl.changed() {
		sets, ask = "changed", "Agree to the route below, or cancel and ask whoever changed it."
	}
	ui.Row(c).Padding(10, widgets.DialogPad).Gap(8).AlignItems(ui.Start).Background(widgets.TintNotice(t.Warning)).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Warning.Alpha(0.25)).Children(func() {
		ui.Icon(c, widgets.IconAlert).TextColor(t.Warning).FontSize(widgets.IconMedium).Margin(2, 0, 0, 0)
		ui.Column(c).Gap(2).Grow(1).Shrink(1).Children(func() {
			ui.Text(c, fl.project+"’s project file "+sets+" "+what+".").FontWeight(600)
			ui.Text(c, ask).FontSize(widgets.TextSmall).TextColor(widgets.PaletteOf(c).Muted)
		})
	})
}

// surfaceRoute draws fl's route: each hop with what fl asks or says of
// it, and the care taken under the agreement.
func (a *App) surfaceRoute(c *ui.Context, fl *connectFlow, route []routeHop, states []hopShown) {
	pal := widgets.PaletteOf(c)
	var rows [][]agreementRow
	var care []agreementRow
	if fl.step == stepAgree {
		rows, care = agreementRows(route, fl)
	}
	at := askedHop(states, fl)
	ui.Column(c).Children(func() {
		for i, h := range route {
			var below func()
			switch {
			case fl.step == stepAgree && len(rows[i]) > 0:
				below = func() { factRows(c, rows[i], fl.changed()) }
				h.detail, h.more = "", "" // its address is among its facts
			case i != at:
			case fl.prompt != nil:
				below = func() {
					if a.promptAsk(c, fl) && fl.step == stepChallenge {
						fl.answerPrompt()
					}
				}
			case fl.step == stepPassword:
				below = func() {
					if passwordAsk(c, fl, "") {
						a.answerFlow(fl)
					}
				}
			case fl.step == stepHostKey:
				below = func() { hostKeyAsk(c, fl, false, nil) }
			case fl.step == stepHostKeyChanged:
				below = func() { refusalBlock(c, "The SSH host key changed.", fl.report.Detail, fl.fingerprint) }
			case fl.step == stepFailed && fl.teleport != nil:
				below = func() { a.teleportAsk(c, fl) }
			case fl.step == stepFailed:
				hint := fl.kind.Hint()
				if fl.reason != "" {
					hint = fl.reason
				}
				below = func() { refusalBlock(c, hint, fl.report.Detail, "") }
			}
			hopView(c, h, states[i], tlsNote(h.tls), pal.Muted, i == len(route)-1, connectSurfaceWidth-30, below)
		}
	})
	if len(care) > 0 {
		ui.Box(c).Height(14)
		sectionHeading(c, "Care taken", nil)
		ui.Column(c).PaddingStart(30).Children(func() { factRows(c, care, fl.changed()) })
	}
}

// surfaceFooter is the surface's last bar: what its keys do, or a note,
// at the left, and the buttons of fl's step.
func (a *App) surfaceFooter(c *ui.Context, fl *connectFlow) {
	pal := widgets.PaletteOf(c)
	note := func(text string) {
		ui.Text(c, text).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(1)
	}
	hint := func(keys, what string) {
		widgets.Keycap(c, keys)
		ui.Text(c, what).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(0).MarginEnd(6)
	}
	widgets.DialogActions(c, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).Clip().Children(func() {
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
		ui.Spacer(c)
		switch fl.step {
		case stepAgree, stepPassword, stepHostKey:
			if ui.Button(c, "Cancel").Clicked() {
				a.cancelFlow(fl)
			}
			action := "Connect"
			if fl.step == stepHostKey {
				if ui.Button(c, "Copy Key").Tooltip("Copy the server’s key, to compare it").Clicked() {
					a.WriteClipboard(fl.fingerprint)
				}
				action = "Trust and Connect"
			}
			if widgets.Activated(c, ui.PrimaryButton(c, action)) {
				a.answerFlow(fl)
			}
		case stepHostKeyChanged:
			if ui.Button(c, "Copy").Tooltip("Copy what happened").Clicked() {
				a.WriteClipboard(fl.report.Detail)
			}
			if widgets.Activated(c, ui.PrimaryButton(c, "Close")) {
				a.dropFlow(fl)
			}
		case stepChallenge:
			if ui.Button(c, "Cancel").Clicked() {
				a.cancelFlow(fl)
			}
			if widgets.Activated(c, ui.PrimaryButton(c, "Continue")) {
				fl.answerPrompt()
			}
		case stepConnecting:
			if fl.prompt != nil {
				ui.Text(c, "Waiting "+waitedText(a.now.Sub(fl.prompt.since))).FontSize(widgets.TextSmall).TextColor(pal.Muted).Shrink(0)
			}
			link := ""
			if fl.prompt != nil {
				link = widgets.FirstLink(fl.prompt.Instruction)
			}
			if ui.Button(c, "Stop").Tooltip("Stop connecting").Clicked() {
				a.cancelFlow(fl)
			}
			if link != "" && widgets.Activated(c, ui.PrimaryButton(c, "Open Page").Tooltip(link)) {
				a.openLink(link)
			}
		case stepFailed:
			if fl.teleport != nil {
				a.teleportButtons(c, fl)
				break
			}
			if ui.Button(c, "Copy").Tooltip("Copy the error").Clicked() {
				a.WriteClipboard(fl.report.Detail)
			}
			edit, retry := func() { a.editFlow(fl) }, func() { a.retryFlow(fl) }
			main, mainDo, other, otherDo := "Edit Connection", edit, "Retry", retry
			if retryFirst(fl.kind) {
				main, mainDo, other, otherDo = other, otherDo, main, mainDo
			}
			if ui.Button(c, other).Clicked() {
				otherDo()
			}
			if widgets.Activated(c, ui.PrimaryButton(c, main)) {
				mainDo()
			}
		}
	})
}

// factRows lists rows of what the user agrees to, a label and a value
// each.
func factRows(c *ui.Context, rows []agreementRow, quiet bool) {
	pal := widgets.PaletteOf(c)
	ui.Column(c).Gap(3).Margin(6, 0, 0, 0).Children(func() {
		for _, d := range rows {
			ui.Row(c).Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Text(c, d.Label).FontSize(widgets.TextSmall).Width(130).Shrink(0).TextColor(pal.Muted)
				ui.Row(c).Gap(6).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Start).Children(func() { factValue(c, d, quiet) })
			})
		}
	})
}

// factRowsNarrow lists rows as factRows does, for a narrow column: each
// label over its value.
func factRowsNarrow(c *ui.Context, rows []agreementRow, quiet bool) {
	pal := widgets.PaletteOf(c)
	ui.Column(c).Gap(4).Margin(6, 0, 0, 0).Children(func() {
		for _, d := range rows {
			ui.Column(c).Gap(1).Children(func() {
				ui.Text(c, d.Label).FontSize(widgets.TextMeta).TextColor(pal.Muted)
				ui.Row(c).Gap(6).AlignItems(ui.Start).Wrap().Children(func() { factValue(c, d, quiet) })
			})
		}
	})
}

// factValue is a fact row's value: bold and said to be changed when it
// changed, which a color alone would not tell everyone; when quiet, muted.
func factValue(c *ui.Context, d agreementRow, quiet bool) {
	t := c.Theme()
	value := ui.Text(c, d.Value).FontSize(widgets.TextSmall).Shrink(1).Selectable()
	switch {
	case d.Changed:
		value.FontWeight(600)
		ui.Text(c, "changed").FontSize(widgets.TextMeta).FontWeight(600).TextColor(t.Warning).
			Padding(0, 6).Radius(widgets.RadiusSmall).Background(widgets.TintNotice(t.Warning)).Shrink(0)
	case quiet:
		value.TextColor(widgets.PaletteOf(c).Muted)
	}
}

// askBox is the box a question sits in under its hop.
func askBox(c *ui.Context, fn func()) ui.Element {
	return ui.Column(c).Margin(8, 0, 0, 0).Padding(10, 12).Gap(6).Radius(widgets.RadiusMedium).
		Background(widgets.TintNotice(c.Theme().Accent)).Children(fn)
}

// passwordAsk asks fl's password under its hop, note under the field;
// it reports whether it was submitted.
func passwordAsk(c *ui.Context, fl *connectFlow, note string) bool {
	submitted := false
	askBox(c, func() {
		submitted = passwordFields(c, fl, 0, func(label string) {
			ui.Text(c, label).FontSize(widgets.TextSmall).FontWeight(500)
		})
		if note != "" {
			ui.Text(c, note).FontSize(widgets.TextSmall).TextColor(widgets.PaletteOf(c).Muted)
		}
	})
	return submitted
}

// passwordFields asks fl's password wherever it is asked: that the
// keychain lost it, title drawn with the field's label, the field, at
// most maxWidth wide when not 0, and the offer to keep it, which shows
// whenever it would be kept. It reports whether it was submitted.
func passwordFields(c *ui.Context, fl *connectFlow, maxWidth float32, title func(label string)) bool {
	label := "Password for " + cmp.Or(fl.cfg.User, fl.cfg.Name)
	if fl.offerKeep {
		ui.Text(c, "The keychain no longer has this password.").FontSize(widgets.TextSmall).FontWeight(600)
	}
	title(label)
	in := ui.TextInput(c.Key(fmt.Sprintf("password-%p", fl)), &fl.password).Password().AutoFocus().Label(label)
	if maxWidth > 0 {
		in.MaxWidth(maxWidth)
	}
	if fl.offerKeep {
		ui.Checkbox(c, &fl.keep, "Keep it in the system keychain")
	}
	return in.Submitted()
}

// hostKeyAsk shows the key of the SSH server fl met for the first time,
// to compare, short in the sheet's narrow panel, with buttons under it
// when buttons is set.
func hostKeyAsk(c *ui.Context, fl *connectFlow, short bool, buttons func()) {
	askBox(c, func() {
		if short {
			ui.Row(c).Gap(4).Wrap().Children(func() {
				ui.Text(c, "First time here.").FontSize(widgets.TextSmall).FontWeight(600)
				ui.Text(c, "Compare its key:").FontSize(widgets.TextSmall)
			})
		} else {
			ui.Text(c, "First time connecting to this SSH server.").FontWeight(600)
			ui.Text(c, "Compare its key with one you got from its administrator:").FontSize(widgets.TextSmall)
		}
		ui.Text(c, fl.fingerprint).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Selectable()
		if buttons != nil {
			ui.Row(c).Gap(6).Margin(2, 0, 0, 0).Children(buttons)
		}
	})
}

// refusalBlock says under a hop why it failed: hint in bold, then text,
// as the error or the refusal said it, and mono, a key to compare.
func refusalBlock(c *ui.Context, hint, text, mono string) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	ui.Column(c).Margin(8, 0, 0, 0).Padding(10, 12).Gap(4).Radius(widgets.RadiusMedium).Background(widgets.TintNotice(t.Danger)).Children(func() {
		if hint != "" {
			ui.Text(c, hint).FontSize(widgets.TextSmall).FontWeight(600)
		}
		if mono != "" {
			ui.Text(c, text).FontSize(widgets.TextSmall).Selectable()
			ui.Text(c, mono).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(t.Danger).Selectable()
			return
		}
		ui.Text(c, text).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(pal.Muted).Selectable()
	})
}
