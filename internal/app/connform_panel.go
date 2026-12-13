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

	"github.com/egoist/mygo/ui"
)

// hopWords say a hop's state, for assistive technology and the tests.
var hopWords = map[hopState]string{hopIdle: "not tested", hopRunning: "running", hopPassed: "passed", hopFailed: "failed", hopWaiting: "not run"}

// hopTitleRoom is the width a hop's title line has in the route panel:
// its content's, less the circle and its gap.
const hopTitleRoom = routePanelWidth - 2*sheetPadX - 20 - 10

// hopView draws a hop of the route: its circle, in its state, a line on
// to the next unless it is the last, its title with its TLS mark and the
// time it took, its detail, and below, what the test says of it. The
// title is never cut: a mark that does not fit beside it starts the
// detail's line instead. room is the width of the title's line.
func hopView(c *ui.Context, h routeHop, shown hopShown, mark string, markColor ui.Color, last bool, room float32, below func()) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	took := ""
	if shown.took > 0 {
		took = hopDuration(shown.took)
	}
	if took != "" {
		// The time, and the gaps on both sides of the spacer before it.
		w, _ := c.MeasureText(0, ui.Span{Text: took, Size: widgets.TextMeta})
		room -= w + 12
	}
	titleW, _ := c.MeasureText(0, ui.Span{Text: h.title, Size: widgets.TextBody, Weight: 600})
	markW, _ := c.MeasureText(0, ui.Span{Text: mark, Size: widgets.TextMeta})
	markBeside := mark == "" || titleW+6+widgets.TextMeta+3+markW <= room
	tlsMark := func() {
		if mark == "" {
			return
		}
		ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, widgets.IconLock).FontSize(widgets.TextMeta).TextColor(markColor)
			ui.Text(c, mark).FontSize(widgets.TextMeta).TextColor(markColor).SingleLine()
		})
	}
	row := ui.Row(c).Gap(10).AlignItems(ui.Stretch).Label(h.title + ": " + hopWords[shown.state])
	if shown.state == hopWaiting {
		row.Opacity(0.5)
	}
	row.Children(func() {
		ui.Column(c).Width(20).Shrink(0).AlignItems(ui.Center).Children(func() {
			circle := ui.Box(c).Size(20, 20).Radius(widgets.RadiusRound).Center().Shrink(0)
			switch shown.state {
			case hopPassed:
				circle.Background(t.Success).Children(func() {
					ui.Icon(c, widgets.IconCheck).FontSize(widgets.IconSmall).TextColor(ui.RGB(255, 255, 255))
				})
			case hopFailed:
				circle.Background(t.Danger).Children(func() {
					ui.Text(c, "!").FontSize(widgets.TextSmall).Bold().TextColor(widgets.OnDanger(t))
				})
			case hopRunning:
				circle.Children(func() { ui.Spinner(c).FontSize(widgets.TextTitle).TextColor(t.Accent) })
			default:
				circle.Border(1.5, t.Border.Mix(t.Text, 0.25))
			}
			if !last {
				line := ui.Box(c).Width(1.5).Grow(1).MinHeight(8).Background(t.Border)
				if shown.state == hopPassed {
					line.Background(t.Success)
				}
			}
		})
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).PaddingY(1).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, h.title).FontSize(widgets.TextBody).FontWeight(600).Shrink(1)
				if markBeside {
					tlsMark()
				}
				ui.Spacer(c)
				if took != "" {
					ui.Text(c, took).FontSize(widgets.TextMeta).FontFeatures("tnum").TextColor(pal.Muted).Shrink(0)
				}
			})
			// A hop listing its facts, as an agreement's, has no detail: its
			// address is among them.
			if h.detail != "" || !markBeside {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if !markBeside {
						tlsMark()
					}
					if h.detail != "" {
						d := ui.Text(c, h.detail).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(1).Tooltip(cmp.Or(h.tip, h.detail))
						if h.mono {
							d.Font(widgets.MonoFont)
						}
					}
				})
			}
			if h.more != "" {
				ui.Text(c, h.more).FontSize(widgets.TextSmall).TextColor(pal.Muted).SingleLine().Shrink(1).Tooltip(h.more)
			}
			if below != nil {
				below()
			}
			if !last {
				ui.Box(c).Height(10)
			}
		})
	})
}

// tlsMark is what a hop's TLS says: what it will do until the hop
// passes, then what it did, as the store opened says.
func (f *connForm) tlsMark(c *ui.Context, h routeHop, state hopState) (string, ui.Color) {
	t := c.Theme()
	switch {
	case h.tls == "":
		return "", ui.Color{}
	case state != hopPassed || f.testTLS == "":
		return tlsNote(h), widgets.PaletteOf(c).Muted
	case f.testTLS != "TLS":
		return "no TLS", t.Warning
	case h.pinned:
		return "TLS pinned", t.Success
	case h.tls == db.TLSVerifyFull:
		return "TLS verified", t.Success
	}
	return "TLS on", t.Success
}

// routePanel is the sheet's right part: the connection as the navigator
// will show it, the route it takes as the last test or connect left it,
// and Test Connection under it.
func (f *connForm) routePanel(a *App, c *ui.Context, cfg *db.Config) {
	pal := widgets.PaletteOf(c)
	ui.Column(c).Width(routePanelWidth).Shrink(0).Background(pal.Sidebar).BorderWidth(0, 0, 0, 1).BorderColor(c.Theme().Border).Children(func() {
		ui.Scroll(c).Grow(1).Shrink(1).Children(func() {
			ui.Column(c).Padding(sheetPadY, sheetPadX).Gap(10).Children(func() {
				sectionHeading(c, "In the navigator", nil)
				f.navigatorCard(c, cfg)
				ui.Box(c).Height(4)
				sectionHeading(c, "Route", nil)
				route := shownRoute(f, cfg)
				q := f.sheetQuestion(a)
				states := askedStates(f.routeStates(route), q)
				var facts [][]agreementRow
				var care []agreementRow
				if q != nil && q.step == stepAgree {
					facts, care = shownAgreement(route, q)
				}
				ui.Column(c).Children(func() {
					for i, h := range route {
						mark, col := f.tlsMark(c, h, states[i].state)
						var hopFacts []agreementRow
						if facts != nil {
							hopFacts = facts[i]
						}
						below := f.panelAsk(a, c, q, states, i, hopFacts, care)
						if len(hopFacts) > 0 {
							h.detail, h.more = "", ""
						} else {
							h.more = f.hopMore(h, states[i].state)
						}
						switch {
						case below != nil:
						case states[i].state == hopFailed:
							below = func() { failureBlock(c, f, f.runError(), withReason(f.testReason, failureHint(f.runError()))) }
						case i == len(route)-1 && f.passed() && f.testServer.mismatches(cfg.Engine):
							below = func() { mismatchBlock(c, f) }
						}
						hopView(c, h, states[i], mark, col, i == len(route)-1, hopTitleRoom, below)
					}
				})
				if q == nil || q.step != stepAgree {
					runAfterHop(c, f, cfg)
				}
				ui.Box(c).Height(4)
				routeResult(c, f, q, cfg)
				f.testButton(a, c).FillWidth()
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
func failureBlock(c *ui.Context, f *connForm, err error, hint string) {
	t := c.Theme()
	text := redact.Secrets(err.Error())
	ui.Column(c).Margin(6, 0, 0, 0).Padding(8, 10).Gap(4).Radius(widgets.RadiusMedium).Background(widgets.TintNotice(t.Danger)).Children(func() {
		if hint != "" {
			ui.Text(c, hint).FontSize(widgets.TextSmall).FontWeight(600)
		}
		ui.Text(c, text).Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(widgets.PaletteOf(c).Muted).Selectable()
		failureButtons(c, f, text)
	})
}

// failureButtons are Show Field and Copy, of a failure whose text is
// text.
func failureButtons(c *ui.Context, f *connForm, text string) {
	ui.Row(c).Gap(6).Margin(2, 0, 0, 0).Children(func() {
		if widgets.StatusButton(c.Key("show-field"), "Show Field").Tooltip(keyHint("Go to the field the failure is about", showFieldKey)).Clicked() {
			f.showFailedField()
		}
		if widgets.StatusButton(c.Key("copy"), "Copy").Tooltip("Copy the error").Clicked() {
			c.WriteClipboard(text)
		}
	})
}

// mismatchBlock says, at the last hop, that the server is another engine
// than the form's, with the change one click away.
func mismatchBlock(c *ui.Context, f *connForm) {
	s := f.testServer
	ui.Column(c).Margin(6, 0, 0, 0).Padding(8, 10).Gap(6).Radius(widgets.RadiusMedium).Background(widgets.TintNotice(c.Theme().Warning)).Children(func() {
		ui.Text(c, "It is "+s.label()+", not "+f.engine+".").FontSize(widgets.TextSmall)
		ui.Row(c).Children(func() {
			if widgets.StatusButton(c, "Use "+s.engine.Label()).Clicked() {
				useServerEngine(f)
			}
		})
	})
}

// useServerEngine sets the form to the engine the test found.
func useServerEngine(f *connForm) {
	s := f.testServer
	setFormEngine(f, s.engine)
	f.followInputs() // the change is the test's own
	f.testServer, f.testResult, f.testOK, f.testStale = identifiedServer{}, "Set to "+s.engine.Label()+", as the server is: save to keep it.", true, false
}

// routeResult says, under the route, where the test or the connect
// stands.
func routeResult(c *ui.Context, f *connForm, q *connectFlow, cfg *db.Config) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	var icon *ui.SVG
	text, col := "Not tested yet", pal.Muted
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
		icon, text, col = widgets.IconAlert, "Saved, but not connected", t.Danger
	case f.runError() != nil:
		_, hop := failureOf(f.runError())
		icon, text, col = widgets.IconAlert, "Stopped at "+hopName(hop, cfg.Engine.IsFile()), t.Danger
	case f.testStopped:
		text = "Stopped"
	case f.passed() && f.testAfterErr != nil:
		icon, text, col = widgets.IconAlert, f.passedText(cfg)+", but Run after failed", t.Warning
	case f.passed():
		icon, text, col = widgets.IconCheck, f.passedText(cfg), t.Text
	case f.testStale:
		text = "Not tested since the last change"
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		if icon != nil {
			ic := ui.Icon(c, icon).FontSize(widgets.IconMedium).TextColor(col)
			if icon == widgets.IconCheck {
				ic.TextColor(t.Success)
			}
		}
		ui.Text(c, text).FontSize(widgets.TextSmall).TextColor(col).Shrink(1).Tooltip(text)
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
func (f *connForm) testButton(a *App, c *ui.Context) ui.Element {
	label := "Test Connection"
	q := f.sheetQuestion(a)
	switch {
	case q != nil && q.step == stepAgree && q.reads:
		label = "Agree and Read"
	case q != nil && q.step == stepAgree && q == f.question:
		label = "Agree and Test"
	case q != nil && q.step == stepAgree:
		label = "Agree and Connect"
	case q != nil, f.running():
		label = "Stop"
	case f.passed() || f.runError() != nil || f.testStopped:
		label = "Test Again"
	}
	b := widgets.MorphButton(c.Key("test"), label).Tooltip(keyHint(label, testKey))
	if b.Clicked() {
		f.testOrStop(a)
	}
	return b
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
func (f *connForm) navigatorCard(c *ui.Context, cfg *db.Config) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	unchosen := f.environmentUnchosen(cfg)
	card := ui.Column(c).Radius(widgets.RadiusMedium).Border(1, t.Border).Background(t.Background).Clip()
	card.Children(func() {
		band := ui.Box(c).Height(3)
		if !unchosen {
			band.Background(widgets.EnvColor(cfg))
		}
		ui.Column(c).Padding(10, 12).Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if f.editing != nil {
					widgets.ConnBadge(c, &connection.Conn{Config: *cfg, Status: f.editing.Status}, t.Background)
				} else {
					widgets.EngineBadge(c, cfg.Engine, true)
				}
				name := ui.Text(c, cmp.Or(cfg.Name, "New connection")).FontWeight(600).SingleLine().Shrink(1).Tooltip(cfg.Name)
				if strings.TrimSpace(f.cfg.Name) == "" {
					name.FontWeight(400).TextColor(pal.Muted)
				}
				ui.Spacer(c)
				if cfg.ReadOnly {
					ui.Icon(c, widgets.IconLock).FontSize(widgets.IconSmall).TextColor(pal.Muted).Tooltip("Read-only")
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
			ui.Text(c, line).FontSize(widgets.TextMeta).TextColor(pal.Muted).SingleLine().PaddingStart(34)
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
func agreementSays(c *ui.Context, f *connForm, q *connectFlow) {
	verb := map[bool]string{true: "Testing", false: "Connecting"}[q == f.question]
	ui.Text(c, q.project+"’s project file set this route.").FontSize(widgets.TextSmall).FontWeight(600)
	ui.Text(c, verb+" sends your password along it.").FontSize(widgets.TextSmall)
}

// panelAsk is what q, the sheet's question, shows under the route's hop
// i in the route panel: nil for nothing.
func (f *connForm) panelAsk(a *App, c *ui.Context, q *connectFlow, states []hopShown, i int, facts, care []agreementRow) func() {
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
				factRowsNarrow(c, facts, q.changed())
			}
			if !last {
				return
			}
			if len(care) > 0 {
				factRowsNarrow(c, care, q.changed())
			}
			askBox(c, func() { agreementSays(c, f, q) }).Gap(2)
		}
	case stepPassword:
		if !last {
			return nil
		}
		note := widgets.When(q == f.question, "For this test only; not kept.")
		return func() {
			if passwordAsk(c, q, note) {
				f.answerSheet(a, q)
			}
		}
	case stepConnecting, stepChallenge:
		if q.prompt == nil || i != askedHop(states, q) {
			return nil
		}
		return func() { a.panelPrompt(c, q) }
	case stepHostKey:
		if i != askedHop(states, q) {
			return nil
		}
		return func() {
			hostKeyAsk(c, q, true, func() {
				bg := c.Theme().Background
				if widgets.StatusButton(c.Key("trust"), "Trust").Background(bg).Tooltip("Trust this key, keep it in DGopher’s known_hosts, and go on").Clicked() {
					f.answerSheet(a, q)
				}
				if widgets.StatusButton(c.Key("copy-key"), "Copy Key").Background(bg).Clicked() {
					a.WriteClipboard(q.fingerprint)
				}
			})
			unrecorded(c, f)
		}
	}
	return nil
}

// questionLine asks q, the sheet's question, in the line over its
// buttons, where the route panel is not shown.
func (f *connForm) questionLine(a *App, c *ui.Context, q *connectFlow) {
	t := c.Theme()
	pal := widgets.PaletteOf(c)
	tone, icon := t.Accent, widgets.IconInfo
	if q.step == stepAgree {
		tone, icon = t.Warning, widgets.IconAlert
	}
	ui.Row(c).Shrink(0).Padding(10, widgets.DialogPad).Gap(8).AlignItems(ui.Start).Background(widgets.TintNotice(tone)).Children(func() {
		ui.Icon(c, icon).TextColor(tone).FontSize(widgets.IconMedium).Margin(2, 0, 0, 0)
		ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			switch q.step {
			case stepPassword:
				if passwordFields(c, q, 320, func(label string) {
					ui.Row(c).Gap(4).Children(func() {
						ui.Text(c, label).FontWeight(600)
						if q == f.question {
							ui.Text(c, "· for this test only; not kept").TextColor(pal.Muted)
						}
					})
				}) {
					f.answerSheet(a, q)
				}
			case stepConnecting, stepChallenge:
				a.panelPrompt(c, q)
			case stepHostKey:
				ui.Text(c, "First time connecting to "+q.host+". Compare its key:").FontWeight(600)
				ui.Text(c, q.fingerprint).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Selectable()
				unrecorded(c, f)
			case stepAgree:
				agreementSays(c, f, q)
				rows, care := shownAgreement(shownRoute(f, &q.cfg), q)
				ui.Scroll(c).MaxHeight(180).Children(func() {
					ui.Column(c).Children(func() {
						for _, r := range append(rows, care) {
							if len(r) > 0 {
								factRowsNarrow(c, r, q.changed())
							}
						}
					})
				})
			}
		})
		ui.Row(c).Gap(6).Shrink(0).Children(func() {
			bg := t.Background
			switch q.step {
			case stepPassword:
				if widgets.StatusButton(c.Key("answer"), map[bool]string{true: "Test", false: "Connect"}[q == f.question]).Background(bg).Clicked() {
					f.answerSheet(a, q)
				}
			case stepHostKey:
				if widgets.StatusButton(c.Key("copy-key"), "Copy Key").Background(bg).Clicked() {
					a.WriteClipboard(q.fingerprint)
				}
				if widgets.StatusButton(c.Key("trust"), "Trust").Background(bg).Clicked() {
					f.answerSheet(a, q)
				}
			}
		})
	})
}

// panelPrompt shows what the server asks a connect of the sheet, with
// its buttons, as the surface shows it with its footer's.
func (a *App) panelPrompt(c *ui.Context, q *connectFlow) {
	if q.prompt == nil {
		return
	}
	link := widgets.FirstLink(q.prompt.Instruction)
	if a.promptAsk(c, q) && q.step == stepChallenge {
		q.answerPrompt()
		return
	}
	ui.Row(c).Gap(6).Children(func() {
		bg := c.Theme().Background
		if q.step == stepChallenge && widgets.StatusButton(c.Key("continue"), "Continue").Background(bg).Clicked() {
			q.answerPrompt()
		}
		if link != "" && widgets.StatusButton(c.Key("open-page"), "Open Page").Background(bg).Clicked() {
			a.openLink(link)
		}
	})
}

// unrecorded says, under a host key to trust, that no audit log records
// the trust while the form has no project yet.
func unrecorded(c *ui.Context, f *connForm) {
	if f.project == nil {
		ui.Text(c, "No project yet: this is not recorded in an audit log.").FontSize(widgets.TextSmall).TextColor(widgets.PaletteOf(c).Muted)
	}
}
