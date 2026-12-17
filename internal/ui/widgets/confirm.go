package widgets

import (
	"slices"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/db"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// OneRowEach is how grid edits guard against changing more than they
// say, which a request shows as a note rather than a risk.
const OneRowEach = "Each statement must change exactly one row, or every change is rolled back."

// ConfirmRequest asks before running something the safety policy flags.
type ConfirmRequest struct {
	Open     *ui.Signal[bool]
	Conn     *connection.Conn
	Title    string
	Reasons  []string
	Preview  string // the statements, as they will run
	TypeName bool
	// TypeWhat is the name TypeName asks for when it is not the
	// connection's, as a production storage credential's: the band names
	// it, as production. "" is the connection's.
	TypeWhat  string
	Typed     *ui.Signal[string]
	Action    string
	OnConfirm func()
	OnCancel  func()
	// OnSkip and OnRunAll, when set, offer to skip this statement of a
	// script, or to run the rest without asking again.
	OnSkip   func()
	OnRunAll func()
	// Notes say what the request knows besides its risks, as how many
	// rows a change makes, without the warning's color.
	Notes []string
	// Extra, when set, labels a button left of the others that answers
	// with OnExtra, as one to look before running.
	Extra   string
	OnExtra func()
	// Harmless marks a request by which nothing is lost, as watching a
	// server: its button is the accent's, not red, which stays
	// for what changes or deletes.
	Harmless bool
	// NoBand leaves out the band naming the connection, for a question
	// about what a run reads rather than where it runs.
	NoBand bool
	// Answered is set by the buttons: closed otherwise, the request was
	// cancelled.
	Answered bool
}

// ConfigValue is a connection config or a reactive source of one.
type ConfigValue interface {
	*db.Config | func() *db.Config
}

func readConfig[V ConfigValue](v V) func() *db.Config {
	switch x := any(v).(type) {
	case *db.Config:
		return func() *db.Config { return x }
	case func() *db.Config:
		if x != nil {
			return x
		}
	}
	return func() *db.Config { return nil }
}

// EnvBand is the band across the top of a dialog that names the
// connection it acts on, in the colors of its environment. It sits flush
// at the top of a panel without padding that clips its corners. When cfg
// is nil (or evaluates to nil), nothing shows.
func EnvBand[V ConfigValue](cfg V) {
	if p, ok := any(cfg).(*db.Config); ok && p == nil {
		return
	}
	c := ui.Current()
	read := readConfig(cfg)
	ui.Show(func() bool { return read() != nil }, func() {
		envCol := func() s.Color {
			cur := read()
			if cur == nil {
				return s.Transparent
			}
			return SafetyColor(cur)
		}
		fill := func() s.Color {
			cur := read()
			if cur == nil {
				return s.Transparent
			}
			f, _ := EnvironmentLabel(cur.Env, SafetyColor(cur), c.Theme().Background)
			return f
		}
		ink := func() s.Color {
			cur := read()
			if cur == nil {
				return s.Palette.Text
			}
			_, i := EnvironmentLabel(cur.Env, SafetyColor(cur), c.Theme().Background)
			return i
		}
		label := func() string {
			cur := read()
			if cur == nil {
				return ""
			}
			return cur.Name + " · " + cur.Env.Label()
		}
		readOnly := func() bool {
			cur := read()
			return cur != nil && cur.ReadOnly
		}
		ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.NoShrink(true), s.Background(fill), s.BorderColor(envCol), s.BorderWidth(3, 0, 0, 0)).Children(func() {
			ui.Icon(IconShield).Style(s.TextColor(ink), s.FontSize(IconMedium))
			ui.Text(label).Style(s.FontWeight(s.Bold), s.TextColor(ink))
			ui.Show(readOnly, func() {
				ui.Text("read-only").Style(s.TextColor(ink))
			})
		})
	})
}

// ConfirmView draws a request as a dialog, in the colors of the
// connection's environment; its buttons answer it and close it.
func ConfirmView(r *ConfirmRequest) {
	if r.Open == nil {
		r.Open = ui.NewSignal(true)
	}
	if r.Typed == nil {
		r.Typed = ui.NewSignal("")
	}
	Dialog(r.Open, DialogMedium, func(panel ui.Element) {
		panel.Style(s.MaxHeight(s.Percent(90))).Role(ui.RoleAlertDialog).Label(r.Title)
		switch {
		case r.TypeName && r.TypeWhat != "":
			band := db.Config{Name: r.TypeWhat, Env: db.Production}
			EnvBand(&band)
		case !r.NoBand:
			EnvBand(&r.Conn.Config)
		}
		DialogBody(func() {
			DialogTitle(r.Title)
			// What could go wrong in one callout; how the app guards
			// against it, a note under it, without the warning's color.
			var risks []string
			notes := slices.Clip(r.Notes) // an append copies: the request keeps its own
			for _, reason := range r.Reasons {
				if reason == OneRowEach {
					notes = append(notes, reason)
				} else {
					risks = append(risks, reason)
				}
			}
			if len(risks) > 0 {
				Callout(CalloutWarning, func() {
					for _, reason := range risks {
						ui.Text(reason)
					}
				})
			}
			for _, note := range notes {
				ui.Row().Style(s.Gap(8), s.Align(s.Start)).Children(func() {
					ui.Icon(IconInfo).Style(s.TextColor(MutedColor()), s.FontSize(IconMedium))
					ui.Text(note).Style(s.TextColor(MutedColor()), s.Grow(1), s.Shrink(1))
				})
			}
			if r.Preview != "" {
				ui.ScrollView().Style(s.MaxHeight(220), s.Radius(RadiusLarge), s.Background(EditorBgColor()), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
					ui.Text(r.Preview).Style(s.Font(MonoFont), FontSize(TextSmall), s.Padding(10)).Selectable()
				})
			}
			name, what, whose := r.Conn.Config.Name, "Connection name", "the connection's name"
			if r.TypeWhat != "" {
				name, what, whose = r.TypeWhat, "Storage credential name", "the storage credential's name"
			}
			ready := func() bool {
				return !r.TypeName || strings.TrimSpace(r.Typed.Get()) == name
			}
			if r.TypeName {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Text("Type").Style(s.TextColor(MutedColor()))
					// Not selectable: copied and pasted, it would not be typed.
					ui.Text(name).Style(s.Font(MonoFont), FontSize(TextBody), s.Padding(1, 6), s.Radius(RadiusSmall), s.Background(HoverColor()))
					ui.Text("to confirm.").Style(s.TextColor(MutedColor()))
				})
				// No placeholder: the name in it would look typed already.
				// The check says it matches before the button does.
				in := ui.TextInput(r.Typed).OnSubmit(func() {
					if strings.TrimSpace(r.Typed.Peek()) == name {
						r.Answered = true
						r.Open.Set(false)
						if r.OnConfirm != nil {
							r.OnConfirm()
						}
					}
				}).AutoFocus().Label(what)
				in.DrawOver(func(p *ui.Painter, rect ui.Rect) {
					if strings.TrimSpace(r.Typed.Peek()) == name {
						p.Icon(IconCheck, ui.Rect{X: rect.X + rect.W - 26, Y: rect.Y + (rect.H-14)/2, W: 14, H: 14}, s.Palette.Success)
					}
				})
				ui.Watch(ready, func(_, _ bool) { in.Repaint() })
			}
			ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
				if r.Extra != "" {
					ui.Button(r.Extra).OnClick(func() {
						r.Answered = true
						r.Open.Set(false)
						if r.OnExtra != nil {
							r.OnExtra()
						}
					})
					ui.Spacer()
				}
				ui.Button("Cancel").OnClick(func() {
					r.Answered = true
					r.Open.Set(false)
					if r.OnCancel != nil {
						r.OnCancel()
					}
				})
				if r.OnSkip != nil {
					ui.Button("Skip").OnClick(func() {
						r.Answered = true
						r.Open.Set(false)
						r.OnSkip()
					})
				}
				if r.OnRunAll != nil {
					ui.Button("Run All").Tooltip("Run this and the script's other writes without asking; destructive statements, and those that commit the open transaction, still ask").OnClick(func() {
						r.Answered = true
						r.Open.Set(false)
						r.OnRunAll()
					})
				}
				why := func() string { return When(!ready(), "Type "+whose+" first") }
				var confirm ui.Element
				if r.Harmless {
					confirm = ui.PrimaryButton(r.Action)
				} else {
					confirm = DangerButton(r.Action, "")
				}
				OnClick(confirm, why, func() {
					r.Answered = true
					r.Open.Set(false)
					if r.OnConfirm != nil {
						r.OnConfirm()
					}
				})
			})
		})
	})
}
