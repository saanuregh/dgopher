package chat

import (
	"cmp"
	"strings"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// smallButton is a button of a reply, of an icon and a label.
func smallButton[V ui.StringValue](icon *ui.SVG, label V) ui.Element {
	c := ui.Current()
	return ui.ButtonBase().Style(
		s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM)), s.Radius(widgets.RadiusMedium),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Background(s.Palette.Background),
		s.Dynamic(func() s.Attr { return s.Hover(s.Background(widgets.PaletteFor(c).Hover)) }),
	).Label(label).Children(func() {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceXS)), s.Align(s.Center)).Children(func() {
			ui.Icon(icon).Style(s.FontSize(widgets.IconSmall), s.TextColor(s.Palette.Accent))
			ui.Text(label).Style(widgets.FontSize(widgets.TextSmall))
		})
	})
}

// requestCard asks the user about a request: to allow a tool or a read,
// or to answer a question. All fields of r are immutable once queued.
func (t *Chat) requestCard(r *request) {
	widgets.Appear(ui.Column().Style(
		s.Gap(widgets.Space(widgets.SpaceSM)), s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), s.Radius(widgets.RadiusLarge),
		s.BorderWidth(1), s.BorderColor(s.Palette.Warning),
		s.Background(widgets.TintSubtle(s.Palette.Warning)),
	)).Children(func() {
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			ui.Icon(widgets.IconShield).Style(s.TextColor(s.Palette.Warning), s.FontSize(widgets.IconMedium))
			ui.Text(r.title).Style(s.FontWeight(s.Bold), s.Grow(1), s.Shrink(1))
		})
		if r.sql != "" {
			// Formatted when asked, highlighted as a reply's SQL is.
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				fence := codeFence(r.sql, 4)
				markdown.View(fence+"sql\n"+strings.TrimRight(r.sql, "\n")+"\n"+fence, &markdown.Options{WrapCode: true}).Style(s.Width(s.Fill))
			})
		}
		if r.detail != "" {
			ui.Text(clip(r.detail)).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor())).Selectable()
		}
		if q := r.question; q != nil {
			for _, question := range q.Questions {
				question := question
				ui.Text(cmp.Or(question.Text, question.Header)).Selectable()
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Wrap(true)).Children(func() {
					for _, o := range question.Options {
						o := o
						ui.Button(o.Label).Tooltip(o.Description).OnClick(func() {
							t.answerQuestion(r, question, o.Label)
							t.focusInput()
						})
					}
				})
			}
			ui.Button("Skip").OnClick(func() {
				t.answer(r, deny, "")
				t.focusInput()
			})
			return
		}
		ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Wrap(true)).Children(func() {
			if r.connect {
				ui.PrimaryButton("Connect").OnClick(func() {
					t.answer(r, allow, "")
					t.focusInput()
				})
				ui.Button("Not Now").OnClick(func() {
					t.answer(r, deny, "")
					t.focusInput()
				})
				return
			}
			ui.PrimaryButton("Allow").Tooltip(func() string {
				_ = keymap.Version()
				return keymap.Hint("Allow it this once", keymap.ChatAllow)
			}).OnClick(func() {
				t.answer(r, allow, "")
				t.focusInput()
			})
			if r.always {
				ui.Button("Allow for This Chat").Tooltip("Allow its reads of " + r.connName + " without asking again, until the chat starts over").OnClick(func() {
					t.answer(r, allowAlways, "")
					t.focusInput()
				})
			}
			ui.Button("Deny").Tooltip(func() string {
				_ = keymap.Version()
				return keymap.Hint("Refuse it; the agent is told", keymap.ChatDeny)
			}).OnClick(func() {
				t.answer(r, deny, "")
				t.focusInput()
			})
		})
	})
}

// inputView is where the user writes, in a ring that glows with the
// focus and flows while the agent works: what the message will carry of
// the editor above the field, the agent, model and effort under it. ↵
// sends, ⇧↵ starts a new line.
func (t *Chat) inputView(edCtx *ui.Memo[EditorContext], askReset func(func())) ui.Element {
	var box ui.Element
	ring := ui.Column().Style(s.Padding(ringPadding)).Draw(t.fx.drawRing())
	t.fx.track(ring)
	ring.Children(func() {
		box = ui.Column().Style(
			s.Radius(fieldRadius), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			s.FocusWithin(s.BorderColor(s.Palette.Accent.Alpha(0.55))),
			s.Background(s.Palette.Background), s.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceSM, widgets.SpaceXS)), s.Gap(widgets.Space(widgets.SpaceXXS)),
			widgets.ShadowCard,
		)
		box.Children(func() {
			summary := ui.NewMemo(func() string { return t.contextSummary(edCtx.Get()) })
			ui.Show(func() bool { return summary.Get() != "" }, func() {
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceXS)), s.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceXS)), s.Align(s.Center)).Tooltip("What the next message carries of the editor").Children(func() {
					ui.Icon(widgets.IconCode).Style(s.FontSize(widgets.IconSmall), s.TextColor(s.Palette.Accent))
					ui.Text(summary).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.Shrink(1))
				})
			})
			ui.DynamicOn(t.inputKey.Get, func(uint64) {
				area := ui.TextArea(t.input).Placeholder("Ask about the query, or for SQL").OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter && k.Mods == 0 {
						t.sendInput()
						return true
					}
					return false
				}).Label("Message").Style(s.MinHeight(44), s.MaxHeight(220), s.Width(s.Fill), s.BorderWidth(0), s.Background(s.Palette.Background))
				keymap.ScopeElement(area, keymap.Chat)
				keymap.InterceptPending(area)
				t.field = area
				ui.OnCleanup(func() {
					if t.field == area {
						t.field = ui.Element{}
					}
				})
				ui.Watch(t.focusSeq.Get, func(seq, _ uint64) {
					if seq != 0 && seq != t.focusedSeq {
						t.focusedSeq = seq
						area.Focus()
					}
				})
			})
			ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceXXS)), s.Align(s.Center)).Children(func() {
				t.pickers(askReset)
				ui.Spacer()
				t.sendButton()
			})
		})
	})
	return box
}

// sendButton sends what was typed, round, in the accent once there is
// something to send; while the agent works, it stops it.
func (t *Chat) sendButton() {
	c := ui.Current()
	ready := func() bool { return strings.TrimSpace(t.input.Get()) != "" }
	active := func() bool { return t.running.Get() || ready() }
	label := func() string {
		if t.running.Get() {
			return "Stop"
		}
		return "Send"
	}
	tip := func() string {
		if t.running.Get() {
			_ = keymap.Version()
			return keymap.Hint("Stop the reply", keymap.ChatStop)
		}
		if !ready() {
			return "Type a message first"
		}
		return widgets.KeyLabel("Send (↵); ⇧↵ for a new line")
	}
	b := ui.ButtonBase().Style(
		s.Width(28), s.Height(28), s.Radius(widgets.RadiusRound),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(func() s.Color {
			if active() {
				return s.Palette.Accent
			}
			return s.Palette.Border.Alpha(0.6)
		}),
		s.Dynamic(func() s.Attr {
			if active() {
				return s.Of(s.Hover(s.Scale(1.06)), s.Pressed(s.Scale(0.92)))
			}
			return s.Pressed(s.Scale(0.92))
		}),
		ui.Animate(&ui.Transition{
			Colors:    true,
			Pose:      true,
			Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut},
		}),
	).Label(label).Tooltip(tip).AccessDisabled(func() bool { return !active() })
	b.Children(func() {
		ui.Show(t.running, func() {
			ui.Icon(widgets.IconStop).Style(s.FontSize(widgets.IconMedium), s.TextColor(s.Palette.AccentText))
		}, func() {
			ui.Icon(widgets.IconArrowUp).Style(s.FontSize(widgets.IconMedium), s.TextColor(func() s.Color {
				if active() {
					return s.Palette.AccentText
				}
				return widgets.PaletteFor(c).Muted
			}))
		})
	})
	b.OnClick(func() {
		if t.running.Peek() {
			t.Stop()
		} else {
			t.sendInput()
		}
	})
}

// sendInput sends what was typed, and empties the field.
func (t *Chat) sendInput() {
	text := t.input.Peek()
	if strings.TrimSpace(text) == "" {
		return
	}
	t.input.Set("")
	t.Send(text)
}
