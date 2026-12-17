package app

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/redact"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// routePanel is the sheet's right part: the connection as the navigator
// will show it, the route it takes as the last test or connect left it,
// and Test Connection under it.
func (f *connForm) routePanel(a *App) {
	ui.Column().Style(style.Width(routePanelWidth), style.NoShrink(true), style.Background(widgets.SidebarColor()), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 0, 1)).Children(func() {
		ui.ScrollView().Style(style.Grow(1), style.Shrink(1)).Children(func() {
			ui.Column().Style(style.Padding(sheetPadY, sheetPadX), style.Gap(10)).Children(func() {
				ui.Dynamic(func() {
					_ = f.verSig().Get()
					_ = a.connectVer.Get()
					if f.editing != nil {
						_ = a.TrackConn(f.editing)
					}
					if f.connecting != nil {
						_ = a.TrackConn(f.connecting)
					}
					cfg := f.config()
					sectionHeading("In the navigator", nil)
					f.navigatorCard(&cfg)
					ui.Box().Style(style.Height(4))
					sectionHeading("Route", nil)
					route := shownRoute(f, &cfg)
					q := f.sheetQuestion(a)
					if q != nil {
						_ = q.verSig().Get()
					}
					states := askedStates(f.routeStates(route), q)
					var facts [][]agreementRow
					var care []agreementRow
					if q != nil && q.step == stepAgree {
						facts, care = shownAgreement(route, q)
					}
					ui.Column().Children(func() {
						for i, h := range route {
							mark, col := f.tlsMark(h, states[i].state)
							var hopFacts []agreementRow
							if facts != nil {
								hopFacts = facts[i]
							}
							below := f.panelAsk(a, q, states, i, hopFacts, care)
							if len(hopFacts) > 0 {
								h.detail, h.more = "", ""
							} else {
								h.more = f.hopMore(h, states[i].state)
							}
							switch {
							case below != nil:
							case states[i].state == hopFailed:
								below = func() { failureBlock(f, f.runError(), withReason(f.testReason, failureHint(f.runError()))) }
							case i == len(route)-1 && f.passed() && f.testServer.mismatches(cfg.Engine):
								below = func() { mismatchBlock(f) }
							}
							hopView(h, states[i], mark, col, i == len(route)-1, hopTitleRoom, below)
						}
					})
					if q == nil || q.step != stepAgree {
						runAfterHop(f, &cfg)
					}
					ui.Box().Style(style.Height(4))
					routeResult(f, q, &cfg)
				})
				f.testButton(a).Style(style.Width(style.Fill))
			})
		})
	})
}

// shownRoute is the route of cfg as the panel shows it: an empty host
// reads as the one its field suggests.
func shownRoute(f *connForm, cfg *db.Config) []routeHop {
	shown := *cfg
	switch {
	case hostHoldsURL(shown.Host):
		shown.Host = "the host" // never the URL, nor its password
	case strings.TrimSpace(shown.Host) == "":
		shown.Host = f.hostPlaceholder()
	}
	return formRoute(withAlias(shown))
}

// failureBlock holds, under the hop that failed, why: in plain words
// (hint) when the cause is known, as the error said it, and the buttons to
// go to the field and to copy it.
func failureBlock(f *connForm, err error, hint string) {
	text := redact.Secrets(err.Error())
	ui.Column().Style(style.Margin(6, 0, 0, 0), style.Padding(8, 10), style.Gap(4), style.Radius(widgets.RadiusMedium), style.Background(widgets.TintNotice(style.Palette.Danger))).Children(func() {
		if hint != "" {
			ui.Text(hint).Style(style.FontSize(widgets.TextSmall), style.FontWeight(600))
		}
		ui.Text(text).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor())).Selectable()
		failureButtons(f, text)
	})
}

// failureButtons are Show Field and Copy, of a failure whose text is
// text.
func failureButtons(f *connForm, text string) {
	c := ui.Current()
	ui.Row().Style(style.Gap(6), style.Margin(2, 0, 0, 0)).Children(func() {
		widgets.StatusButton("Show Field").Key("show-field").Tooltip(keyHint("Go to the field the failure is about", showFieldKey)).OnClick(func() {
			f.showFailedField()
		})
		widgets.StatusButton("Copy").Key("copy").Tooltip("Copy the error").OnClick(func() {
			c.WriteClipboard(text)
		})
	})
}

// mismatchBlock says, at the last hop, that the server is another engine
// than the form's, with the change one click away.
func mismatchBlock(f *connForm) {
	s := f.testServer
	ui.Column().Style(style.Margin(6, 0, 0, 0), style.Padding(8, 10), style.Gap(6), style.Radius(widgets.RadiusMedium), style.Background(widgets.TintNotice(style.Palette.Warning))).Children(func() {
		ui.Text("It is " + s.label() + ", not " + f.engine + ".").Style(style.FontSize(widgets.TextSmall))
		ui.Row().Children(func() {
			widgets.StatusButton("Use " + s.engine.Label()).OnClick(func() {
				useServerEngine(f)
			})
		})
	})
}

// useServerEngine sets the form to the engine the test found.
func useServerEngine(f *connForm) {
	s := f.testServer
	setFormEngine(f, s.engine)
	f.followInputs() // the change is the test's own
	f.testServer, f.testResult, f.testOK, f.testStale = identifiedServer{}, "Set to "+s.engine.Label()+", as the server is: save to keep it.", true, false
	f.sync()
}

// routeResult says, under the route, where the test or the connect
// stands.
func routeResult(f *connForm, q *connectFlow, cfg *db.Config) {
	var icon *ui.SVG
	text := "Not tested yet"
	col := widgets.MutedColor()
	switch {
	case q != nil && q.step == stepAgree && q.reads:
		text = "Agree to this route to read its certificate"
	case q != nil && q.step == stepAgree:
		text = "Agree to this route to " + map[bool]string{true: "test", false: "connect"}[q == f.question] + " it"
	case q != nil && q.step == stepPassword:
		text = "Waiting for the password"
	case q != nil:
		text = "Waiting for your answer"
	case f.running() && f.connecting != nil:
		text = "Saved. Connecting…"
	case f.running() && f.testStage == db.StageSecrets:
		text = "Reading the saved passwords…"
	case f.running() && f.testStage == db.StageCommand:
		text = "Starting the command…"
	case f.running() && f.testStage == db.StageStatements:
		text = "Running the statements…"
	case f.running():
		text = "Reaching " + hopName(f.testStage, cfg.Engine.IsFile()) + "…"
	case f.runError() != nil && f.connecting != nil:
		icon, text, col = widgets.IconAlert, "Saved, but not connected", func() style.Color { return style.Palette.Danger }
	case f.runError() != nil:
		_, hop := failureOf(f.runError())
		icon, text, col = widgets.IconAlert, "Stopped at "+hopName(hop, cfg.Engine.IsFile()), func() style.Color { return style.Palette.Danger }
	case f.testStopped:
		text = "Stopped"
	case f.passed() && f.testAfterErr != nil:
		icon, text, col = widgets.IconAlert, f.passedText(cfg)+", but Run after failed", func() style.Color { return style.Palette.Warning }
	case f.passed():
		icon, text, col = widgets.IconCheck, f.passedText(cfg), func() style.Color { return style.Palette.Text }
	case f.testStale:
		text = "Not tested since the last change"
	}
	ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
		if icon != nil {
			iconCol := col
			if icon == widgets.IconCheck {
				iconCol = func() style.Color { return style.Palette.Success }
			}
			ui.Icon(icon).Style(style.FontSize(widgets.IconMedium), style.TextColor(iconCol))
		}
		ui.Text(text).Style(style.FontSize(widgets.TextSmall), style.TextColor(col), style.Shrink(1)).Tooltip(text)
	})
}

// passedText says a passed test: how long it took, and the server.
func (f *connForm) passedText(cfg *db.Config) string {
	verb := "Connected"
	if cfg.Engine.IsFile() {
		verb = "Opened"
	}
	if start, ok := f.testStarted[db.StageSecrets]; ok && !f.testEnded.IsZero() {
		verb += " in " + hopDuration(f.testEnded.Sub(start))
	}
	if f.testVersion != "" {
		verb += " · " + f.testVersion
	}
	return verb
}

// testButton runs the test, or stops it, or the connect, while it runs.
func (f *connForm) testButton(a *App) ui.Element {
	labelFn := func() string {
		_ = f.verSig().Get()
		_ = a.connectVer.Get()
		if f.connecting != nil {
			_ = a.TrackConn(f.connecting)
		}
		q := f.sheetQuestion(a)
		if q != nil {
			_ = q.verSig().Get()
		}
		switch {
		case q != nil && q.step == stepAgree && q.reads:
			return "Agree and Read"
		case q != nil && q.step == stepAgree && q == f.question:
			return "Agree and Test"
		case q != nil && q.step == stepAgree:
			return "Agree and Connect"
		case q != nil, f.running():
			return "Stop"
		case f.passed() || f.runError() != nil || f.testStopped:
			return "Test Again"
		}
		return "Test Connection"
	}
	return widgets.MorphButton(labelFn).Key("test").Tooltip(func() string {
		return keyHint(labelFn(), testKey)
	}).OnClick(func() {
		f.testOrStop(a)
	})
}

// testOrStop runs the test, or stops what runs: the test, or the
// connect Save and Connect began; while the route asks, it agrees, or
// cancels the question.
func (f *connForm) testOrStop(a *App) {
	switch q := f.sheetQuestion(a); {
	case q != nil && q.step == stepAgree:
		f.answerSheet(a, q)
	case q != nil:
		f.cancelSheet(a, q)
	case f.connecting != nil && f.running():
		a.CancelConnect(f.connecting)
	case f.testing:
		f.stopTest()
	default:
		f.testConnection(a)
	}
}

// navigatorCard is the connection as its row in the navigator will show
// it: its color, its engine's badge, its name, and how carefully it runs.
func (f *connForm) navigatorCard(cfg *db.Config) {
	unchosen := f.environmentUnchosen(cfg)
	card := ui.Column().Style(style.Radius(widgets.RadiusMedium), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Background), style.Overflow(style.Clip))
	card.Children(func() {
		band := ui.Box().Style(style.Width(style.Fill), style.Height(3), style.NoShrink(true))
		if !unchosen {
			band.Style(style.Background(widgets.EnvColor(cfg)))
		}
		ui.Column().Style(style.Padding(10, 12), style.Gap(4)).Children(func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				if f.editing != nil {
					widgets.ConnBadge(&connection.Conn{Config: *cfg, Status: f.editing.Status}, nil, style.Palette.Background)
				} else {
					widgets.EngineBadge(cfg.Engine, true)
				}
				name := ui.Text(cmp.Or(cfg.Name, "New connection")).Style(style.FontWeight(600), style.SingleLine(true), style.Shrink(1)).Tooltip(cfg.Name)
				if strings.TrimSpace(f.cfg.Name) == "" {
					name.Style(style.FontWeight(400), style.TextColor(widgets.MutedColor()))
				}
				ui.Spacer()
				if cfg.ReadOnly {
					ui.Icon(widgets.IconLock).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor())).Tooltip("Read-only")
				}
			})
			env := strings.ToLower(cfg.Env.Label())
			if unchosen {
				env = "environment not chosen"
			}
			line := cfg.Engine.Label() + " · " + env
			if cfg.ReadOnly {
				line += " · read-only"
			}
			if f.project == nil && f.saveIn != "" {
				line += " · " + filepath.Base(strings.TrimSpace(f.saveIn))
			}
			ui.Text(line).Style(style.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.PaddingStart(34))
		})
	})
}

// shownAgreement are the rows of the agreement q as the sheet shows
// them, by hop, then those of the care taken: every row, those that
// changed since the user last agreed first.
func shownAgreement(route []routeHop, q *connectFlow) ([][]agreementRow, []agreementRow) {
	rows, care := agreementRows(route, q)
	changedFirst := func(r []agreementRow) []agreementRow {
		r = slices.Clone(r)
		slices.SortStableFunc(r, func(x, y agreementRow) int {
			switch {
			case x.Changed == y.Changed:
				return 0
			case x.Changed:
				return -1
			}
			return 1
		})
		return r
	}
	for i := range rows {
		rows[i] = changedFirst(rows[i])
	}
	return rows, changedFirst(care)
}

// agreementSays says who set q's route and what agreeing sends along it.
func agreementSays(f *connForm, q *connectFlow) {
	verb := map[bool]string{true: "Testing", false: "Connecting"}[q == f.question]
	ui.Text(q.project+"’s project file set this route.").Style(style.FontSize(widgets.TextSmall), style.FontWeight(600))
	ui.Text(verb + " sends your password along it.").Style(style.FontSize(widgets.TextSmall))
}

// panelAsk is what q, the sheet's question, shows under the route's hop
// i in the route panel: nil for nothing.
func (f *connForm) panelAsk(a *App, q *connectFlow, states []hopShown, i int, facts, care []agreementRow) func() {
	if q == nil {
		return nil
	}
	last := i == len(states)-1
	switch q.step {
	case stepAgree:
		if !last && len(facts) == 0 {
			return nil
		}
		return func() {
			if len(facts) > 0 {
				factRowsNarrow(facts, q.changed())
			}
			if !last {
				return
			}
			if len(care) > 0 {
				factRowsNarrow(care, q.changed())
			}
			askBox(func() { agreementSays(f, q) }).Style(style.Gap(2))
		}
	case stepPassword:
		if !last {
			return nil
		}
		note := widgets.When(q == f.question, "For this test only; not kept.")
		return func() {
			passwordAsk(q, note, func() { f.answerSheet(a, q) })
		}
	case stepConnecting, stepChallenge:
		if q.prompt == nil || i != askedHop(states, q) {
			return nil
		}
		return func() { a.panelPrompt(q) }
	case stepHostKey:
		if i != askedHop(states, q) {
			return nil
		}
		return func() {
			hostKeyAsk(q, true, func() {
				bg := style.Background(style.Palette.Background)
				widgets.StatusButton("Trust").Key("trust").Style(bg).Tooltip("Trust this key, keep it in DGopher’s known_hosts, and go on").OnClick(func() {
					f.answerSheet(a, q)
				})
				widgets.StatusButton("Copy Key").Key("copy-key").Style(bg).OnClick(func() {
					a.WriteClipboard(q.fingerprint)
				})
			})
			unrecorded(f)
		}
	}
	return nil
}

// questionLine asks q, the sheet's question, in the line over its
// buttons, where the route panel is not shown.
func (f *connForm) questionLine(a *App, q *connectFlow) {
	tone, icon := style.Palette.Accent, widgets.IconInfo
	if q.step == stepAgree {
		tone, icon = style.Palette.Warning, widgets.IconAlert
	}
	ui.Row().Style(style.NoShrink(true), style.Padding(10, widgets.DialogPad), style.Gap(8), style.Align(style.Start), style.Background(widgets.TintNotice(tone))).Children(func() {
		ui.Icon(icon).Style(style.TextColor(tone), style.FontSize(widgets.IconMedium), style.Margin(2, 0, 0, 0))
		ui.Column().Style(style.Gap(4), style.Grow(1), style.Shrink(1), style.MinWidth(0)).Children(func() {
			switch q.step {
			case stepPassword:
				passwordFields(q, 320, func(label string) {
					ui.Row().Style(style.Gap(4)).Children(func() {
						ui.Text(label).Style(style.FontWeight(600))
						if q == f.question {
							ui.Text("· for this test only; not kept").Style(style.TextColor(widgets.MutedColor()))
						}
					})
				}, func() { f.answerSheet(a, q) })
			case stepConnecting, stepChallenge:
				a.panelPrompt(q)
			case stepHostKey:
				ui.Text("First time connecting to " + q.host + ". Compare its key:").Style(style.FontWeight(600))
				ui.Text(q.fingerprint).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextSmall)).Selectable()
				unrecorded(f)
			case stepAgree:
				agreementSays(f, q)
				rows, care := shownAgreement(shownRoute(f, &q.cfg), q)
				ui.ScrollView().Style(style.MaxHeight(180)).Children(func() {
					ui.Column().Children(func() {
						for _, r := range append(rows, care) {
							if len(r) > 0 {
								factRowsNarrow(r, q.changed())
							}
						}
					})
				})
			}
		})
		ui.Row().Style(style.Gap(6), style.NoShrink(true)).Children(func() {
			bg := style.Background(style.Palette.Background)
			switch q.step {
			case stepPassword:
				widgets.StatusButton(map[bool]string{true: "Test", false: "Connect"}[q == f.question]).Key("answer").Style(bg).OnClick(func() {
					f.answerSheet(a, q)
				})
			case stepHostKey:
				widgets.StatusButton("Copy Key").Key("copy-key").Style(bg).OnClick(func() {
					a.WriteClipboard(q.fingerprint)
				})
				widgets.StatusButton("Trust").Key("trust").Style(bg).OnClick(func() {
					f.answerSheet(a, q)
				})
			}
		})
	})
}

// panelPrompt shows what the server asks a connect of the sheet, with
// its buttons, as the surface shows it with its footer's.
func (a *App) panelPrompt(q *connectFlow) {
	if q.prompt == nil {
		return
	}
	link := widgets.FirstLink(q.prompt.Instruction)
	a.promptAsk(q, func() {
		if q.step == stepChallenge {
			q.answerPrompt()
		}
	})
	ui.Row().Style(style.Gap(6)).Children(func() {
		bg := style.Background(style.Palette.Background)
		if q.step == stepChallenge {
			widgets.StatusButton("Continue").Key("continue").Style(bg).OnClick(func() {
				q.answerPrompt()
			})
		}
		if link != "" {
			widgets.StatusButton("Open Page").Key("open-page").Style(bg).OnClick(func() {
				a.openLink(link)
			})
		}
	})
}

// unrecorded says, under a host key to trust, that no audit log records
// the trust while the form has no project yet.
func unrecorded(f *connForm) {
	if f.project == nil {
		ui.Text("No project yet: this is not recorded in an audit log.").Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
	}
}
