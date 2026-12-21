package chat

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// acpAsk is a question about an ACP agent, as a prompt: Cancel, or an
// action, which runs yes.
type acpAsk struct {
	open           *ui.Signal[bool]
	title, message string
	action         string
	tone           widgets.PromptTone
	yes            func()
}

// acpForm is the Add ACP Agent form.
type acpForm struct {
	open          *ui.Signal[bool]
	name, command *ui.Signal[string]
	err           *ui.Signal[string]
	// askReset asks before the agent added replaces a reply being written.
	askReset func(func())
}

// acpDialogs mounts the chat's questions about ACP agents and its Add
// ACP Agent form.
func (t *Chat) acpDialogs() {
	ui.DynamicOn(t.asking.Get, func(q *acpAsk) {
		if q == nil {
			return
		}
		widgets.Prompt(q.open, q.title, q.message, func(ans int) {
			if t.asking.Peek() == q {
				t.asking.Set(nil)
			}
			if ans == 1 {
				q.yes()
			}
		},
			widgets.PromptButton{Label: "Cancel", Focus: true},
			widgets.PromptButton{Label: q.action, Tone: q.tone},
		)
	})
	ui.DynamicOn(t.adding.Get, func(f *acpForm) {
		if f == nil {
			return
		}
		submit := func() { t.addAgent(f) }
		widgets.Modal(f.open, widgets.DialogSmall, func() {
			ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
				widgets.DialogTitle("Add ACP Agent")
				ui.Text("An agent's command line that speaks the Agent Client Protocol on its standard input and output.").
					Style(style.TextColor(widgets.MutedColor()))
				ui.TextInput(f.name).Placeholder("Name").OnSubmit(submit).AutoFocus().Label("Name")
				ui.TextInput(f.command).Placeholder("Command, as gemini --acp").OnSubmit(submit).Label("Command").
					Style(style.Font(widgets.MonoFont))
				ui.DynamicOn(f.err.Get, func(msg string) {
					if msg != "" {
						widgets.FormError(msg)
					}
				})
				widgets.DialogFooter(f.open, "Add", submit)
			})
		})
		clearErr := func(string, string) { f.err.Set("") }
		ui.Watch(f.name.Get, clearErr)
		ui.Watch(f.command.Get, clearErr)
		ui.Watch(f.open.Get, func(open, _ bool) {
			if !open && t.adding.Peek() == f {
				t.adding.Set(nil)
			}
		})
	})
}

// acpMenu adds the ACP agents to the agent picker's menu: those on the
// PATH and those added, then adding and removing them.
func (t *Chat) acpMenu(m *ui.Menu, cur string, askReset func(func())) {
	pick := func(name string) { t.chooseAgent(name, askReset) }
	added := t.a.Settings().ChatAgents
	presets := presetsOnPath()
	if len(presets)+len(added) > 0 {
		m.Separator()
	}
	for _, p := range presets {
		m.Item(p.Label).Checked(p.Name == cur).OnClick(func() { pick(p.Name) })
	}
	for _, a := range added {
		m.Item(a.Label).Checked(a.Name == cur).OnClick(func() { pick(a.Name) })
	}
	m.Separator()
	m.Item("Add ACP Agent…").OnClick(func() {
		t.adding.Set(&acpForm{open: ui.NewSignal(true), name: ui.NewSignal(""), command: ui.NewSignal(""), err: ui.NewSignal(""), askReset: askReset})
	})
	if len(added) > 0 {
		m.Submenu("Remove ACP Agent", func(sm *ui.Menu) {
			for _, a := range added {
				sm.Item(a.Label).OnClick(func() { t.askRemoveAgent(a.Name, a.Label, askReset) })
			}
		})
	}
}

// chooseAgent has the chat talk to the agent of a name, starting over:
// an ACP agent not allowed yet, once the user allows it, even the chat's
// own, which then did not start.
func (t *Chat) chooseAgent(name string, askReset func(func())) {
	allowed := !isACP(name) || t.a.Settings().ChatAgentAllowed(name)
	if name == t.provider.Peek() && allowed {
		return
	}
	pick := func() {
		askReset(func() {
			t.Restart(name)
			t.a.Settings().ChatProvider = name
			t.a.SaveSettings()
		})
	}
	if allowed {
		pick()
		return
	}
	p := t.providerInfo(name)
	t.asking.Set(&acpAsk{
		open:  ui.NewSignal(true),
		title: "Chat with " + p.Label + "?",
		message: ownToolsText(p.Label) + " It also gets DGopher's tools, and runs as \"" +
			strings.Join(p.Argv, " ") + "\" in DGopher's chat folder.",
		action: "Allow",
		tone:   widgets.PromptPrimary,
		yes: func() {
			t.a.Settings().AllowChatAgent(name)
			t.a.SaveSettings()
			pick()
		},
	})
}

// addAgent adds the form's agent, then asks to allow it.
func (t *Chat) addAgent(f *acpForm) {
	command, err := splitCommandLine(f.command.Peek())
	switch {
	case err != nil:
		f.err.Set("The command " + err.Error() + ".")
		return
	case len(command) == 0 || command[0] == "":
		f.err.Set("Type the agent's command.")
		return
	}
	label := strings.TrimSpace(f.name.Peek())
	if label == "" {
		label = command[0]
	}
	a := t.a.Settings().AddChatAgent(label, command, func(name string) bool {
		return slices.ContainsFunc(acpPresets, func(p ProviderInfo) bool { return p.Name == name })
	})
	t.a.SaveSettings()
	f.open.Set(false)
	t.chooseAgent(a.Name, f.askReset)
}

// askRemoveAgent removes an added agent once the user confirms; this chat,
// on it, starts over with the first agent.
func (t *Chat) askRemoveAgent(name, label string, askReset func(func())) {
	t.asking.Set(&acpAsk{
		open:    ui.NewSignal(true),
		title:   "Remove " + label + "?",
		message: "It goes from the agent menu, with its permission to run, and a chat on it starts over. Adding it again asks again.",
		action:  "Remove",
		tone:    widgets.PromptDanger,
		yes: func() {
			remove := func() {
				t.a.Settings().RemoveChatAgent(name)
				t.a.SaveSettings()
				forgetModels(name)
			}
			if t.provider.Peek() != name {
				remove()
				return
			}
			// Keep Waiting keeps the agent too, so this chat is never left on one removed.
			askReset(func() {
				remove()
				t.Restart(Providers[0].Name)
			})
		},
	})
}

// ownToolsTag marks a chat on an ACP agent, which keeps its own tools.
func (t *Chat) ownToolsTag() {
	ui.Show(func() bool { return isACP(t.provider.Get()) }, func() {
		ui.Text("Own tools").Style(
			widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()),
			style.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceXS)), style.Radius(widgets.RadiusSmall), style.Background(widgets.HoverColor()),
			style.SingleLine(true), style.NoShrink(true),
		).Tooltip(func() string { return ownToolsText(t.providerLabel(t.provider.Get())) })
	})
}

// ownToolsText says what an ACP agent of a label can do, as its consent
// and its header's tag tell.
func ownToolsText(label string) string {
	return label + " keeps its own tools: it can read files and run commands it does not ask about. DGopher refuses what it asks to do."
}

// splitCommandLine splits a command line into its words as a shell does,
// without expanding anything: 'single' and "double" quotes keep spaces,
// and a backslash stays, as in a Windows path.
func splitCommandLine(line string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	var quote rune
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, inWord = r, true
		case unicode.IsSpace(r):
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, errors.New("has a quote that does not close")
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}
