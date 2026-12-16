package app

import (
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// safetySection is how carefully statements run: the environment, and
// what the connection refuses.
func safetySection(f *connForm, engine db.Engine) {
	sectionHeading("Safety", nil)
	unchosenFn := func() bool {
		_ = f.verSig().Get()
		cfg := f.config()
		return f.environmentUnchosen(&cfg)
	}
	whyFn := func() string {
		_ = f.verSig().Get()
		cfg := f.config()
		if !f.environmentUnchosen(&cfg) {
			return ""
		}
		return "Choose one. It sets how carefully statements run on " + unchosenWhere(&cfg) + "."
	}
	ui.Column().Children(func() {
		sheetRow(rowOf{
			name: "Environment", mark: true,
			extra: func() {
				ui.Show(unchosenFn, func() {
					ui.Text("choose one").Style(style.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Accent), style.SingleLine(true)).Tooltip(whyFn)
				})
			},
			problemFn: f.fieldErrorFn(fieldEnvironment),
			tip:       "How carefully statements run: what asks first before a write. On staging and production, the band and the questions before a write keep the environment's color.",
			control:   func() { environmentChoiceOf(f, unchosenFn, whyFn) },
		})
		sheetRow(rowOf{name: "Read-only", mark: true, tip: readOnlyLabel(engine), control: func() {
			ui.Switch(bindValue(&f.bind, &f.cfg.ReadOnly, nil), "").Label("Read-only")
		}})
		sheetRow(rowOf{name: "No rows to the AI chat", mark: true, tip: "No rows to the AI chat: its agent reads the schema and writes SQL, but sees no data", control: func() {
			ui.Switch(bindValue(&f.bind, &f.cfg.NoRowsToChat, nil), "").Label("No rows to the AI chat")
		}})
	})
}

// environmentChoice chooses the environment: one track, as the engine's,
// as wide as its names, the chosen in its color, the others with a dot of
// theirs; one weight, so nothing moves as the choice does.
func environmentChoice(f *connForm, unchosen bool, why string) {
	environmentChoiceOf(f, func() bool { return unchosen }, func() string { return why })
}

func environmentChoiceOf(f *connForm, unchosenFn func() bool, whyFn func() string) {
	c := ui.Current()
	initial := f.env
	if ui.Untrack(unchosenFn) {
		initial = -1
	}
	chosenSig := ui.NewSignal(initial)
	lastSynced := initial
	ui.Watch(chosenSig.Get, func(v, _ int) {
		if v < 0 || v == lastSynced {
			return
		}
		lastSynced = v
		if f.env != v || !f.envChosen {
			f.env = v
			f.envChosen = true
			if f.bind.onSet != nil {
				f.bind.onSet()
			}
		}
	})
	ui.Watch(func() int {
		_ = f.verSig().Get()
		if unchosenFn() {
			return -1
		}
		return f.env
	}, func(v, _ int) {
		lastSynced = v
		if chosenSig.Peek() != v {
			chosenSig.Set(v)
		}
	})
	track := ui.RadioGroup(func() {
		for i, e := range db.Environments() {
			idx, env := i, e
			col := widgets.EnvironmentColor(env)
			isOn := func() bool { return chosenSig.Get() == idx }
			fillFn := func() style.Color {
				fill, _ := widgets.EnvironmentLabel(env, col, c.Theme().Surface)
				return fill
			}
			inkFn := func() style.Color {
				_, ink := widgets.EnvironmentLabel(env, col, c.Theme().Surface)
				return ink
			}
			r := ui.RadioBase(chosenSig, idx).Style(
				style.Padding(4, 10), style.Radius(widgets.RadiusMedium), style.Align(style.Center), style.Justify(style.Center),
				style.Dynamic(func() style.Attr {
					if isOn() {
						return style.Background(fillFn())
					}
					return style.Hover(style.Background(style.Palette.SurfaceHover))
				}),
			).Tooltip(envHelp(env))
			r.OnClick(func() {
				if !f.envChosen {
					f.envChosen = true
					f.env = idx
					lastSynced = idx
					chosenSig.Set(idx)
					if f.bind.onSet != nil {
						f.bind.onSet()
					}
				}
			})
			r.Children(func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Box().Style(style.Width(8), style.Height(8), style.Radius(widgets.RadiusRound), style.Background(func() style.Color {
						// On a solid fill the dot would vanish in it.
						if isOn() && (env == db.Staging || env == db.Production) {
							return inkFn()
						}
						return col
					}))
					ui.Text(env.Label()).Style(style.FontWeight(500), style.SingleLine(true), style.TextColor(func() style.Color {
						if isOn() {
							return inkFn()
						}
						return style.Palette.Text
					}))
				})
			})
		}
	}).Style(
		style.Direction(style.Horizontal), style.Gap(2), style.Padding(2), style.Radius(widgets.RadiusLarge), style.Background(style.Palette.Surface),
		style.Dynamic(func() style.Attr {
			if unchosenFn() {
				return style.Of(style.BorderWidth(1), style.BorderColor(style.Palette.Accent))
			}
			return style.BorderWidth(0)
		}),
	).Label("Environment").Tooltip(whyFn)
	f.focusIf(fieldEnvironment, track)
}

// readOnlyLabel is the read-only checkbox's tooltip, saying whether the
// server refuses writes too.
func readOnlyLabel(e db.Engine) string {
	if since := e.ServerReadOnlySince(); e.ServerEnforcesReadOnly() && since != "" {
		return "Read-only: refuse every write (the server enforces it too from " + e.Label() + " " + since + "; before, the app's check alone)"
	}
	if e.ServerEnforcesReadOnly() {
		return "Read-only: refuse every write (the server enforces it too)"
	}
	return "Read-only: refuse every write (the app's check alone: " + e.Label() + " has no read-only session)"
}

func envHelp(e db.Environment) string {
	switch e {
	case db.Production:
		return "Every write asks first; destructive ones need the connection's name typed. Manual commit."
	case db.Staging:
		return "Schema changes and destructive statements ask first."
	}
	return "Destructive statements (DROP, TRUNCATE, DELETE without WHERE) ask first."
}

// unchosenWhere is where a connection whose environment is to be chosen
// runs its statements: its server, or these servers for several.
func unchosenWhere(cfg *db.Config) string {
	if hostHoldsURL(cfg.Host) {
		return "this server"
	}
	if hosts := serverHosts(cfg); !strings.Contains(hosts, ", ") {
		return hosts
	}
	return "these servers"
}
