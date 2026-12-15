package chat

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// smallButton is a button of a reply, of an icon and a label.
func smallButton(c *ui.Context, icon *ui.SVG, label string) ui.Element {
	th := c.Theme()
	b := ui.ButtonBase(c.Key("small-"+label)).Padding(3, 8).Radius(widgets.RadiusMedium).Border(1, th.Border).Background(th.Background).Label(label)
	if b.Hovered() {
		b.Background(widgets.PaletteOf(c).Hover)
	}
	return b.Children(func() {
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon).FontSize(widgets.IconSmall).TextColor(th.Accent)
			ui.Text(c, label).FontSize(widgets.TextSmall)
		})
	})
}

// requestCard asks the user about a request: to allow a tool or a read,
// or to answer a question.
func (t *Chat) requestCard(c *ui.Context, r *request) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	widgets.Appear(ui.Column(c.Key("request-"+r.id)).Gap(8).Padding(10, 12).Radius(widgets.RadiusLarge).Border(1, th.Warning).Background(widgets.TintSubtle(th.Warning))).Children(func() {
		ui.Row(c).Gap(8).Children(func() {
			ui.Icon(c, widgets.IconShield).TextColor(th.Warning).FontSize(widgets.IconMedium)
			ui.Text(c, r.title).Bold().Grow(1).Shrink(1)
		})
		if r.sql != "" {
			// Formatted when asked, highlighted as a reply's SQL is.
			ui.Column(c).FillWidth().Children(func() {
				fence := codeFence(r.sql, 4)
				markdown.View(c, fence+"sql\n"+strings.TrimRight(r.sql, "\n")+"\n"+fence, &markdown.Options{WrapCode: true}).FillWidth()
			})
		}
		if r.detail != "" {
			ui.Text(c, clip(r.detail)).FontSize(widgets.TextSmall).TextColor(pal.Muted).Selectable()
		}
		if q := r.question; q != nil {
			for _, question := range q.Questions {
				ui.Text(c, cmp.Or(question.Text, question.Header)).Selectable()
				ui.Row(c).Gap(6).Wrap().Children(func() {
					for _, o := range question.Options {
						if ui.Button(c, o.Label).Tooltip(o.Description).Clicked() {
							t.answerQuestion(r, question, o.Label)
						}
					}
				})
			}
			if ui.Button(c, "Skip").Clicked() {
				t.answer(r, deny, "")
			}
			return
		}
		ui.Row(c).Gap(6).Wrap().Children(func() {
			if r.connect {
				if ui.PrimaryButton(c, "Connect").Clicked() {
					t.answer(r, allow, "")
				}
				if ui.Button(c, "Not Now").Clicked() {
					t.answer(r, deny, "")
				}
				return
			}
			if ui.PrimaryButton(c, "Allow").Tooltip(keymap.Hint("Allow it this once", keymap.ChatAllow)).Clicked() {
				t.answer(r, allow, "")
			}
			if r.always && ui.Button(c, "Allow for This Chat").Tooltip("Allow its reads of "+r.connName+" without asking again, until the chat starts over").Clicked() {
				t.answer(r, allowAlways, "")
			}
			if ui.Button(c, "Deny").Tooltip(keymap.Hint("Refuse it; the agent is told", keymap.ChatDeny)).Clicked() {
				t.answer(r, deny, "")
			}
		})
	})
}

// inputView is where the user writes, in a ring that glows with the
// focus and flows while the agent works: what the message will carry of
// the editor above the field, the agent, model and effort under it. ↵
// sends, ⇧↵ starts a new line.
func (t *Chat) inputView(c *ui.Context) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	ring := ui.Column(c.Key("composer")).Padding(ringPadding).Draw(t.fx.drawRing())
	ring.Children(func() {
		box := ui.Column(c).Radius(fieldRadius).Border(1, th.Border).Background(th.Background).Padding(6, 6, 5, 6).Gap(2).
			Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, 0.06))
		box.Children(func() {
			if summary := t.contextSummary(); summary != "" {
				ui.Row(c).Gap(5).Padding(1, 4).AlignItems(ui.Center).Tooltip("What the next message carries of the editor").Children(func() {
					ui.Icon(c, widgets.IconCode).FontSize(widgets.IconSmall).TextColor(th.Accent)
					ui.Text(c, summary).FontSize(widgets.TextMeta).TextColor(pal.Muted).SingleLine().Shrink(1)
				})
			}
			area := ui.TextArea(c.Key(fmt.Sprintf("input-%d", t.inputKey)), &t.input).Label("Message").
				Placeholder("Ask about the query, or for SQL").MinHeight(44).MaxHeight(220).FillWidth().
				BorderWidth(0).Background(th.Background)
			area.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEnter && ev.Mods == 0 {
					t.sendInput()
					return true
				}
				return false
			})
			if t.wantFocus && area.Focus().Focused() {
				t.wantFocus = false
			}
			ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
				t.pickers(c)
				ui.Spacer(c)
				t.sendButton(c)
			})
		})
		t.fieldFocused = box.FocusWithin()
		if t.fieldFocused {
			box.Border(1, th.Accent.Alpha(0.55))
		}
	})
}

// sendButton sends what was typed, round, in the accent once there is
// something to send; while the agent works, it stops it.
func (t *Chat) sendButton(c *ui.Context) {
	th := c.Theme()
	ready := strings.TrimSpace(t.input) != ""
	label, tip := "Send", "Send (↵); ⇧↵ for a new line"
	if t.running {
		label, tip = "Stop", keymap.Hint("Stop the reply", keymap.ChatStop)
	}
	b := ui.ButtonBase(c.Key("send")).Size(28, 28).Radius(widgets.RadiusRound).Label(label).Tooltip(tip).Center()
	fill, ink := th.Border.Alpha(0.6), widgets.PaletteOf(c).Muted
	if t.running || ready {
		fill, ink = th.Accent, th.AccentText
	} else {
		// Unavailable in its own gray, which dimming further would lose;
		// sendInput sends nothing of nothing typed.
		b.AccessDisabled(true).Tooltip("Type a message first")
	}
	b.Background(fill).Transition(ui.ElementTransition{Colors: true, Duration: 150 * time.Millisecond})
	scale := b.Animate("press", map[bool]float32{true: 0.92, false: 1}[b.Pressed()], 90*time.Millisecond)
	if b.Hovered() && !b.Pressed() && (t.running || ready) {
		scale = b.Animate("hover", 1.06, 120*time.Millisecond)
	}
	b.Scale(scale, scale)
	b.Children(func() {
		icon := widgets.IconArrowUp
		if t.running {
			icon = widgets.IconStop
		}
		ui.Icon(c, icon).FontSize(widgets.IconMedium).TextColor(ink)
	})
	if b.Clicked() {
		if t.running {
			t.Stop()
		} else {
			t.sendInput()
		}
	}
}

// sendInput sends what was typed, and empties the field.
func (t *Chat) sendInput() {
	text := t.input
	if strings.TrimSpace(text) == "" {
		return
	}
	t.input = ""
	t.Send(text)
}
