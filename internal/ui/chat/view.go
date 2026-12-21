package chat

import (
	"fmt"
	"math"
	"strings"
	"time"

	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	agent "github.com/saanuregh/agent-cli-connector/bindings/go"
)

// maxToolOutput is how much of a tool's output an expanded call shows.
const maxToolOutput = 6000

// entering is how the transcript's items come in: rising a little as
// they fade in.
var entering = style.Of(
	ui.Animate(&ui.Transition{
		Opacity:   true,
		Pose:      true,
		Position:  true,
		Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: ui.EaseOut},
	}),
	style.Enter(style.Opacity(0), style.Y(8)),
)

var userEntering = style.Of(
	ui.Animate(&ui.Transition{
		Opacity:   true,
		Pose:      true,
		Position:  true,
		Animation: ui.Animation{Duration: 240 * time.Millisecond, Ease: ui.EaseOut},
	}),
	style.Enter(style.Opacity(0), style.X(16), style.Scale(0.97)),
)

// View mounts the chat.
func (t *Chat) View() {
	edCtx := ui.NewMemo(t.ed.EditorContext)
	mdOpts := &markdown.Options{
		CodeBlock: func(b *markdown.CodeBlockView) { t.codeBlock(edCtx, b) },
		WrapCode:  true, // the panel is narrow
	}
	root := ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinHeight(0))
	t.rootEl = root
	ui.OnCleanup(func() {
		if t.rootEl == root {
			t.rootEl = ui.Element{}
		}
	})
	keymap.ScopeElement(root, keymap.Chat)
	keymap.OnElementWhen(root, keymap.ChatStop, func() bool { return t.running.Peek() }, t.Stop)
	// The first request that asks to allow or deny answers to the keys,
	// as to its buttons; a question's choices are pressed.
	keymap.OnElementWhen(root, keymap.ChatAllow, func() bool { return t.firstPrompt() != nil }, func() {
		if r := t.firstPrompt(); r != nil {
			t.answer(r, allow, "")
		}
	})
	keymap.OnElementWhen(root, keymap.ChatDeny, func() bool { return t.firstPrompt() != nil }, func() {
		if r := t.firstPrompt(); r != nil {
			t.answer(r, deny, "")
		}
	})
	keymap.InterceptPending(root)

	confirmReset := ui.NewSignal(false)
	var pendingReset func()
	widgets.Prompt(
		confirmReset,
		"Start a new chat?",
		"The AI chat is still answering. Starting over stops and clears the current conversation.",
		func(ans int) {
			fn := pendingReset
			pendingReset = nil
			if ans == 0 && fn != nil {
				fn()
			}
		},
		widgets.PromptButton{Label: "Start Over", Tone: widgets.PromptDanger},
		widgets.PromptButton{Label: "Keep Waiting", Tone: widgets.PromptPrimary, Focus: true},
	)
	askReset := func(fn func()) {
		if t.running.Peek() || t.starting.Peek() {
			pendingReset = fn
			confirmReset.Set(true)
			return
		}
		fn()
	}

	t.acpDialogs()

	var box ui.Element
	root.Children(func() {
		t.header(askReset)
		ui.ScrollView().TrackScroll(t.scroll).Style(style.Grow(1), style.Shrink(1)).Children(func() {
			ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceLG)), style.Gap(widgets.Space(widgets.SpaceMD)), style.Width(style.Fill)).Children(func() {
				t.transcriptView(edCtx, mdOpts)
			})
		})
		t.followEnd()
		ui.Column().Style(style.Padding(0, 12-ringPadding, 10-ringPadding, 12-ringPadding), style.Gap(widgets.Space(widgets.SpaceSM)), style.Width(style.Fill)).Children(func() {
			ui.Show(func() bool { return len(t.requests.Get()) > 0 }, func() {
				ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Padding(0, ringPadding)).Children(func() {
					ui.For(t.requests, func(r *request) string { return r.id }, t.requestCard)
				})
			})
			box = t.inputView(edCtx, askReset)
		})
	})
	t.fx.attach(t.Busy, box.FocusWithin)
}

// header is the chat's bar: what it is, the cost so far, and what
// starts over or hides it. The agent, model and effort are chosen under
// the message field, where they apply.
func (t *Chat) header(askReset func(func())) {
	widgets.Bar("AI Chat", func() {
		t.fx.orbView(18, true)
		ui.Text("AI Chat").Style(style.FontWeight(style.Bold), style.SingleLine(true))
		t.ownToolsTag()
		ui.Spacer()
		ui.Show(func() bool { return t.cost.Get() > 0 }, func() {
			ui.Text(func() string { return fmt.Sprintf("$%.2f", t.cost.Get()) }).
				Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor())).
				Tooltip("What the replies cost so far, as the agent reports it")
		})
		newWhy := func() string {
			return widgets.When(!t.hasSess.Get() && !t.starting.Get() && t.transcriptEmpty(), "The conversation has not begun")
		}
		widgets.OnClickTip(
			widgets.IconButton(widgets.IconPlus, "New Chat"),
			"Start the conversation over",
			newWhy,
			func() {
				askReset(func() {
					t.Restart(t.provider.Peek())
				})
			},
		)
		if t.OnHide != nil {
			widgets.IconButton(widgets.IconX, "Hide Chat").Tooltip(func() string {
				_ = keymap.Version()
				return keymap.Hint("Hide the chat, which keeps the conversation", keymap.ToggleChat)
			}).OnClick(t.OnHide)
		}
	})
}

// pickers choose the agent, its model and its effort, small, under the
// message field.
func (t *Chat) pickers(askReset func(func())) {
	picker := func(label func() string, tip string) ui.Element {
		return ui.ButtonBase().Style(
			style.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceSM)), style.Radius(widgets.RadiusMedium),
			style.Shrink(1), style.MinWidth(0),
		).Label(label).Tooltip(tip).Children(func() {
			ui.Text(func() string { return label() + " ▾" }).Style(
				widgets.FontSize(widgets.TextMeta),
				style.TextColor(widgets.MutedColor()),
				style.SingleLine(true),
			)
		})
	}
	picker(func() string { return t.providerLabel(t.provider.Get()) }, "The agent the chat talks to; another starts over").Menu(func(m *ui.Menu) {
		cur := t.provider.Peek()
		for _, p := range Providers {
			m.Item(p.Label).Checked(p.Name == cur).OnClick(func() { t.chooseAgent(p.Name, askReset) })
		}
		t.acpMenu(m, cur, askReset)
	})
	t.modelPickerView(picker(func() string { return widgets.OneLine(t.modelLabel(), 28) }, "The model, from the next message on"))
	ui.Show(func() bool { return len(t.efforts()) > 0 }, func() {
		label := func() string {
			if e := t.effort.Get(); e != "" {
				return string(e) + " effort"
			}
			return "default effort"
		}
		picker(label, "How long the model reasons before it answers").Menu(func(m *ui.Menu) {
			curEffort := t.effort.Peek()
			m.Item("Default").Checked(curEffort == "").OnClick(func() {
				t.chooseModel(t.modelID.Peek(), "")
			})
			for _, e := range t.effortsPeek() {
				e := e
				m.Item(string(e)).Checked(e == curEffort).OnClick(func() {
					t.chooseModel(t.modelID.Peek(), e)
				})
			}
		})
	})
}

func (t *Chat) transcriptEmpty() bool {
	return len(t.rows.Get()) == 0
}

func (t *Chat) transcriptEmptyPeek() bool {
	return len(t.rows.Peek()) == 0
}

// followEnd keeps the transcript at its end as it grows, while the user
// has not scrolled up from it.
func (t *Chat) followEnd() {
	ui.Watch(func() [3]float32 {
		scrolling := float32(0)
		if t.scroll.Scrolling() {
			scrolling = 1
		}
		return [3]float32{t.scroll.Y(), t.scroll.MaxY(), scrolling}
	}, func(v, _ [3]float32) {
		y, maxY, scrolling := v[0], v[1], v[2] != 0
		if maxY-y > 24 && !scrolling {
			t.follow = false
		} else if maxY-y <= 4 {
			t.follow = true
		}
	})
	ui.Watch(t.contentVer.Get, func(_, _ uint64) {
		if t.follow {
			t.scroll.ScrollTo(0, math.MaxFloat32)
		}
	})
}

// transcriptView shows the conversation.
func (t *Chat) transcriptView(edCtx *ui.Memo[EditorContext], mdOpts *markdown.Options) {
	ui.Show(func() bool {
		return t.transcriptEmpty() && !t.starting.Get() && t.startErr.Get() == ""
	}, func() {
		t.emptyView(edCtx)
	})
	ui.For(t.rows, func(r *transcriptRow) string { return r.key }, func(r *transcriptRow) {
		t.rowView(r, mdOpts)
	})
	ui.For(t.notices, func(n notice) int64 { return n.id }, func(n notice) {
		tone := widgets.CalloutWarning
		if n.err {
			tone = widgets.CalloutDanger
		}
		widgets.Callout(tone, func() {
			ui.Text(n.text).Selectable()
		}).Style(entering)
	})
	ui.Show(func() bool { return t.startErr.Get() != "" }, func() {
		widgets.Callout(widgets.CalloutDanger, func() {
			ui.Text(t.startErr).Selectable()
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Button("Try Again").OnClick(func() {
					t.start()
				})
			})
		})
	})
	ui.Show(func() bool { return t.startErr.Get() == "" && t.starting.Get() }, func() {
		t.status(func() string { return "Starting " + t.providerLabel(t.provider.Get()) + "…" })
	})
	ui.Show(func() bool {
		return t.startErr.Get() == "" && !t.starting.Get() && t.running.Get() && !t.writingSig.Get()
	}, func() {
		c := ui.Current()
		elapsed := ui.NewSignal(t.thinkingSeconds(c.Now()))
		var cancel func()
		var tick func()
		tick = func() {
			elapsed.Set(t.thinkingSeconds(c.Now()))
			cancel = c.After(time.Second, tick)
		}
		cancel = c.After(time.Second, tick)
		ui.OnCleanup(func() {
			if cancel != nil {
				cancel()
			}
		})
		t.status(func() string { return fmt.Sprintf("Thinking… %ds", elapsed.Get()) })
	})
}

// status is the agent at work: its orb, lively, and what it does,
// shimmering.
func (t *Chat) status(text func() string) {
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), entering).Children(func() {
		t.fx.orbView(16, true)
		shimmerText(&t.fx, text, widgets.TextBody)
	})
}

// emptyView is a new chat: what it sees and does, and a few questions
// to start with.
func (t *Chat) emptyView(edCtx *ui.Memo[EditorContext]) {
	ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceLG)), style.Padding(widgets.Pad(widgets.SpaceXXL, widgets.SpaceXS))).Children(func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			t.fx.orbView(48, true).Style(style.Margin(0, 0, 6, 0))
			ui.Text("Ask about this editor").Style(widgets.FontSize(widgets.TextTitle), style.FontWeight(style.Bold))
			ui.Text(func() string {
				limit := "it cannot change files or data."
				if isACP(t.provider.Get()) {
					limit = "it keeps its own tools, which DGopher cannot switch off."
				}
				return "Each message carries the editor's connection, the statement at the caret or the selection, and the last error. " +
					t.providerLabel(t.provider.Get()) + " reads the schema and runs only the reads you allow; " + limit
			}).Style(style.TextColor(widgets.MutedColor()))
		})
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			suggest := func(icon *ui.SVG, label, prompt string, send bool, n int) {
				b := ui.ButtonBase().Style(
					style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.Radius(widgets.RadiusRound),
					style.BorderWidth(1), style.BorderColor(style.Palette.Border),
					style.Background(style.Palette.Background), style.AlignSelf(style.Start),
					style.Hover(style.Background(widgets.TintSubtle(style.Palette.Accent)), style.BorderColor(style.Palette.Accent.Alpha(0.5))),
					ui.Animate(&ui.Transition{
						Opacity:   true,
						Pose:      true,
						Position:  true,
						Animation: ui.Animation{Duration: 260 * time.Millisecond, Delay: time.Duration(n) * 60 * time.Millisecond, Ease: ui.EaseOut},
					}),
					style.Enter(style.Opacity(0), style.Y(6)),
				).Label(label)
				b.Children(func() {
					ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
						ui.Icon(icon).Style(style.FontSize(widgets.IconMedium), style.TextColor(style.Palette.Accent))
						ui.Text(label).Style(style.SingleLine(true), style.Shrink(1))
					})
				})
				b.OnClick(func() {
					if send {
						t.Send(prompt)
					} else {
						t.input.Set(prompt)
						t.inputKey.Set(t.inputKey.Peek() + 1) // the field takes the text, the caret after it
						t.Focus()
					}
				})
			}
			ui.Show(func() bool { return edCtx.Get().LastError != "" }, func() {
				suggest(widgets.IconAlert, "Why did the last run fail?", "Why did the last run fail, and how do I fix it?", true, 0)
			})
			ui.Show(func() bool { ctx := edCtx.Get(); return ctx.Selection != "" || ctx.Statement != "" }, func() {
				suggest(widgets.IconInfo, "Explain this statement", "Explain what the statement does, step by step.", true, 1)
				suggest(widgets.IconClock, "Make it faster", "How could the statement run faster? Read the schema for the indexes it could use.", true, 2)
			})
			suggest(widgets.IconPencil, "Write a query that…", "Write a query that ", false, 3)
		})
	})
}

// userBubble is a message the user sent, with the editor's block it
// carried as a line under it.
func userBubble(text *ui.Signal[string]) {
	parsed := ui.NewMemo(func() [2]string {
		msg, summary := splitContext(text.Get())
		return [2]string{msg, summary}
	})
	ui.Column().Style(style.Align(style.End), style.Gap(widgets.Space(widgets.SpaceXS)), userEntering).Children(func() {
		ui.Text(func() string { return parsed.Get()[0] }).Style(
			style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.Radius(widgets.RadiusLarge),
			style.Background(widgets.TintNotice(style.Palette.Accent)), style.MaxWidth(620),
		).Selectable()
		ui.Show(func() bool { return parsed.Get()[1] != "" }, func() {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Align(style.Center)).Tooltip("What the message carried of the editor").Children(func() {
				ui.Icon(widgets.IconCode).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor()))
				ui.Text(func() string { return parsed.Get()[1] }).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true))
			})
		})
	})
}

// rowView mounts a transcript row once; streaming chunks and status changes
// flow through r's signals without remaking the row.
func (t *Chat) rowView(r *transcriptRow, mdOpts *markdown.Options) {
	switch r.kind {
	case agent.ItemKindUserMessage:
		userBubble(r.text)
	case agent.ItemKindAssistantMessage, agent.ItemKindPlan:
		ui.Column().Style(style.Width(style.Fill), entering).Children(func() {
			markdown.Stream(r.text, r.done, mdOpts).Style(style.Width(style.Fill))
		})
	case agent.ItemKindReasoning:
		open := t.expandedSig(r.itemID)
		ui.Show(func() bool { return strings.TrimSpace(r.text.Get()) != "" }, func() {
			ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.Grow(1), entering).Children(func() {
				b := ui.ButtonBase().Label("Thinking").Expanded(open).Style(style.AlignSelf(style.Start))
				b.Children(func() {
					ui.Text(func() string {
						if open.Get() {
							return "Thinking ▾"
						}
						return "Thinking ▸"
					}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
				})
				b.OnClick(func() {
					open.Set(!open.Peek())
				})
				ui.Show(open, func() {
					ui.Text(r.text).Style(style.TextColor(widgets.MutedColor())).Selectable()
				})
			})
		})
	case agent.ItemKindToolCall:
		t.toolView(r)
	case agent.ItemKindError:
		ui.Text(r.text).Style(style.TextColor(style.Palette.Danger)).Selectable()
	case agent.ItemKindCompaction:
		ui.Text("The conversation was summarized to make room.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
	}
}

type toolBadge uint8

const (
	badgeNone toolBadge = iota
	badgeRunning
	badgeStopped
	badgeFailed
	badgeWarn
	badgeDone
)

// toolView shows a tool call on a line, its input and output when
// opened.
func (t *Chat) toolView(r *transcriptRow) {
	call := func() *agent.ToolCall {
		if c := r.tool.Get(); c != nil {
			return c
		}
		return &agent.ToolCall{Name: "tool"}
	}
	open := t.expandedSig(r.itemID)
	// Running only while the agent works: a call the agent left
	// so, stopping, moves no more, nor asks for frames.
	running := func() bool { return r.status.Get() == agent.ItemStatusInProgress && t.Busy() }
	badge := func() toolBadge {
		st := r.status.Get()
		switch {
		case st == agent.ItemStatusInProgress && t.Busy():
			return badgeRunning
		case st == agent.ItemStatusInProgress:
			return badgeStopped
		case st == agent.ItemStatusFailed || st == agent.ItemStatusDeclined:
			return badgeFailed
		case st == agent.ItemStatusCompleted:
			if call().IsError {
				return badgeWarn
			}
			return badgeDone
		default:
			return badgeNone
		}
	}
	ui.Column().Style(
		style.Radius(widgets.RadiusLarge), style.BorderWidth(1),
		style.BorderColor(style.Palette.Border), style.Background(style.Palette.Background),
		style.Overflow(style.Clip), entering,
	).Children(func() {
		head := ui.ButtonBase().Style(style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD))).Label(func() string { return "Tool call " + toolName(call()) })
		head.Children(func() {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Grow(1), style.Align(style.Center)).Children(func() {
				ui.DynamicOn(func() agent.ToolKind { return call().Kind }, func(k agent.ToolKind) {
					ui.Icon(toolIcon(k)).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor()))
				})
				ui.Show(running, func() {
					shimmerText(&t.fx, func() string { return toolName(call()) }, widgets.TextBody)
				}, func() {
					ui.Text(func() string { return toolName(call()) }).Style(style.FontWeight(style.Bold))
				})
				ui.Text(func() string { return toolSummary(call()) }).Style(
					widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()),
					style.SingleLine(true), style.Shrink(1), style.Grow(1),
				)
				ui.DynamicOn(badge, func(b toolBadge) {
					switch b {
					case badgeRunning:
						t.fx.orbView(12, true)
					case badgeStopped:
						ui.Text("stopped").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
					case badgeFailed:
						ui.Icon(widgets.IconX).Style(style.FontSize(widgets.IconSmall), style.TextColor(style.Palette.Danger))
					case badgeWarn:
						ui.Icon(widgets.IconAlert).Style(style.FontSize(widgets.IconSmall), style.TextColor(style.Palette.Warning))
					case badgeDone:
						ui.Icon(widgets.IconCheck).Style(style.FontSize(widgets.IconSmall), style.TextColor(style.Palette.Success))
					}
				})
			})
		})
		head.OnClick(func() {
			open.Set(!open.Peek())
		})
		ui.Show(open, func() {
			ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
				ui.Show(func() bool { in := call().Input; return len(in) > 0 && string(in) != "{}" }, func() {
					ui.Text(func() string { return widgets.OneLine(string(call().Input), 2000) }).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall)).Selectable()
				})
				ui.For(func() []agent.FileChange { return call().Changes }, func(ch agent.FileChange) string { return string(ch.Kind) + "\x00" + ch.Path }, func(ch agent.FileChange) {
					ui.Text(string(ch.Kind) + " " + ch.Path).Style(widgets.FontSize(widgets.TextSmall)).Selectable()
					if ch.Diff != "" {
						ui.Text(clip(ch.Diff)).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall)).Selectable()
					}
				})
				ui.Show(func() bool { return call().Output != "" }, func() {
					ui.Text(func() string { return clip(call().Output) }).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor())).Selectable()
				})
			})
		})
	})
}

// codeBlock shows a code block of a reply, with Insert under a SQL one:
// the SQL goes in the editor, in place of its selection, never run.
func (t *Chat) codeBlock(edCtx *ui.Memo[EditorContext], b *markdown.CodeBlockView) {
	markdown.DefaultCodeBlock(b)
	lang := strings.ToLower(b.Language)
	if lang != "sql" && lang != "" && !strings.HasSuffix(lang, "sql") {
		return
	}
	ui.Show(func() bool { return !b.Open() }, func() {
		ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceXS)), style.PaddingTop(widgets.Space(widgets.SpaceXS))).Children(func() {
			label := func() string {
				if edCtx.Get().Selection != "" {
					return "Replace Selection"
				}
				return "Insert"
			}
			tip := func() string {
				if edCtx.Get().Selection != "" {
					return "Put the SQL in the editor in place of the selection; nothing runs"
				}
				return "Put the SQL in the editor at the caret; nothing runs"
			}
			smallButton(widgets.IconPlus, label).Tooltip(tip).OnClick(func() {
				t.ed.InsertSQL(strings.TrimRight(ui.Untrack(b.Code), "\n"))
			})
			ui.Show(func() bool { return t.conn() != nil }, func() {
				smallButton(widgets.IconFile, "New Editor").Tooltip(func() string {
					if cn := t.conn(); cn != nil {
						t.a.TrackConn(cn)
						return "A new editor on " + cn.Config.Name + " with this SQL"
					}
					return ""
				}).OnClick(func() {
					if cn := t.conn(); cn != nil {
						t.a.NewQueryTab(cn, "", strings.TrimRight(ui.Untrack(b.Code), "\n")+"\n")
					}
				})
			})
		})
	})
}
