package chat

import (
	"context"
	"debug/elf"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	agent "github.com/saanuregh/agent-cli-connector/bindings/go"

	"dgopher/internal/settings"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host/hosttest"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// acpChat is chatWith on an ACP agent the user added, "acp:test", which
// the user allowed when allowed is set. Its agent is still the library's
// fake; opened records each agent a client was opened for.
func acpChat(t *testing.T, allowed bool) (*hosttest.FakeHost, *ui.Tester, *Chat, func() []ProviderInfo) {
	t.Helper()
	h, tt, _, tab := chatWith(t)
	s := h.Settings()
	s.AddChatAgent("Test", []string{"test-agent", "--acp"}, func(string) bool { return false })
	if allowed {
		s.AllowChatAgent("acp:test")
	}
	var mu sync.Mutex
	var opened []ProviderInfo
	tab.openClient = func(ctx context.Context, p ProviderInfo) (*agent.Client, string, error) {
		mu.Lock()
		opened = append(opened, p)
		mu.Unlock()
		client, err := agent.Open(ctx, agent.WithProviders(map[string]any{"fake": nil}))
		return client, "fake", err
	}
	tab.Restart("acp:test")
	return h, tt, tab, func() []ProviderInfo {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(opened)
	}
}

// No ACP agent runs before the user allowed it, nor one DGopher does not
// know: not to start, list its models or read its history.
func TestACPNeedsConsent(t *testing.T) {
	h, tt, tab, opened := acpChat(t, false)
	tab.models()
	tab.Resume("earlier")
	tab.Send("hi")
	testutil.WaitFor(t, tt, "the refusal", func() bool { return tab.startErr.Peek() != "" })
	if !strings.Contains(tab.startErr.Peek(), "Test") || !strings.Contains(tab.startErr.Peek(), "allow") {
		t.Fatalf("start error %q", tab.startErr.Peek())
	}

	tab.Restart("acp:unknown")
	tab.Send("hi")
	testutil.WaitFor(t, tt, "the refusal", func() bool { return tab.startErr.Peek() != "" })
	if got := opened(); len(got) != 0 {
		t.Fatalf("opened %+v before consent", got)
	}

	h.Settings().AllowChatAgent("acp:test")
	tab.Restart("acp:test")
	tab.Send("hi")
	testutil.WaitFor(t, tt, "the reply", func() bool { return len(replies(tab)) == 1 && !tab.Busy() })
	got := opened()
	if len(got) == 0 || got[0].Name != "acp:test" || !slices.Equal(got[0].Argv, []string{"test-agent", "--acp"}) {
		t.Fatalf("opened %+v", got)
	}

	// Removed and added again, with the same name and another command, it
	// runs the command the user allowed this time, not the client kept.
	s := h.Settings()
	s.RemoveChatAgent("acp:test")
	s.AddChatAgent("Test", []string{"fixed-agent"}, func(string) bool { return false })
	s.AllowChatAgent("acp:test")
	tab.Restart("acp:test")
	tab.Send("hi")
	testutil.WaitFor(t, tt, "the reply", func() bool { return len(replies(tab)) == 1 && !tab.Busy() })
	got = opened()
	if last := got[len(got)-1]; !slices.Equal(last.Argv, []string{"fixed-agent"}) {
		t.Fatalf("ran %q", last.Argv)
	}
}

// An ACP agent starts with no permission mode, which ACP has none of, no
// DGOPHER_* variables, and none of the client's file system or terminals.
func TestACPLockDown(t *testing.T) {
	t.Setenv("DGOPHER_TEST_SECRET", "x")
	var cfg agent.Config
	lockDown("acp:gemini", &cfg)
	if cfg.PermissionMode != "" || cfg.ProviderOptions != nil || !slices.Contains(cfg.UnsetEnv, "DGOPHER_TEST_SECRET") {
		t.Fatalf("config %+v", cfg)
	}
	gemini, ok := KnownAgent(&settings.Settings{}, "acp:gemini")
	if !ok {
		t.Fatal("no Gemini preset")
	}
	o := acpOptions(gemini)
	if !slices.Equal(o.Command, []string{"gemini", "--acp"}) || o.Env["NO_BROWSER"] != "true" ||
		o.ClientFs || o.ClientTerminal || !slices.Contains(o.UnsetEnv, "DGOPHER_TEST_SECRET") {
		t.Fatalf("options %+v", o)
	}
	// Claude Code's lockdown is as it was.
	cfg = agent.Config{}
	lockDown("claude", &cfg)
	if cfg.PermissionMode != agent.PermissionModeDontAsk {
		t.Fatalf("claude: %+v", cfg)
	}
}

// The command an ACP agent runs for DGopher's tools starts DGopher again,
// also when the dynamic loader started it, as the NixOS package does: the
// running executable is then the loader. A normal start leaves the command
// to the connector.
func TestACPToolRelayThroughLoader(t *testing.T) {
	const child = "RELAY_TEST_CHILD"
	const prefix = "relay: "
	if os.Getenv(child) != "" {
		line, err := json.Marshal(acpOptions(ProviderInfo{}).ToolRelay)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println(prefix + string(line))
		return
	}
	if relay := acpOptions(ProviderInfo{}).ToolRelay; relay != nil {
		t.Fatalf("started normally, the relay is %q, want the connector's own", relay)
	}
	if runtime.GOOS != "linux" {
		t.Skip("only Linux runs a program through its loader")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	loader := elfLoader(t, self)
	relayOf := func(command []string) []string {
		t.Helper()
		cmd := exec.Command(command[0], append(slices.Clone(command[1:]), "-test.run=^"+t.Name()+"$", "")...)
		cmd.Env = append(os.Environ(), child+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%q: %v\n%s", command, err, out)
		}
		_, rest, _ := strings.Cut(string(out), prefix)
		line, _, _ := strings.Cut(rest, "\n")
		var relay []string
		if err := json.Unmarshal([]byte(line), &relay); err != nil {
			t.Fatalf("%q printed %q: %v", command, out, err)
		}
		return relay
	}
	started := []string{loader, "--argv0", "dgopher", self}
	relay := relayOf(started)
	if !slices.Equal(relay, started) {
		t.Fatalf("started by %q, the relay is %q", started, relay)
	}
	if again := relayOf(relay); !slices.Equal(again, relay) {
		t.Fatalf("the relay started a program whose relay is %q, want %q", again, relay)
	}
}

// elfLoader is the dynamic loader the program at path names.
func elfLoader(t *testing.T, path string) string {
	t.Helper()
	f, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	interp := f.Section(".interp")
	if interp == nil {
		t.Skip("the test binary is linked statically")
	}
	data, err := interp.Data()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimRight(string(data), "\x00")
}

// An ACP agent asks before each call of DGopher's own tools: that is
// allowed, unasked and unsaid; what its own tools ask is refused, as for
// every agent.
func TestACPPermissions(t *testing.T) {
	_, tt, tab, _ := acpChat(t, true)
	tab.Send("needs permission") // the fake asks to run a command
	testutil.WaitFor(t, tt, "the reply", func() bool { return tt.HasText("permission denied") && !tab.Busy() })
	if !testutil.HasTextContaining(tt, "Refused: Run a command") {
		t.Fatalf("texts %q", tt.Texts())
	}
	before := len(tab.notices.Peek())
	req := agent.PermissionRequest{ID: "p1", ToolName: "mcp__host__list_tables", HostTool: "list_tables"}
	if !tab.hostToolCall(&req) {
		t.Fatal("a call of DGopher's tool is not allowed")
	}
	tab.apply(tab.sess, event(req))
	tt.Frame()
	if len(tab.notices.Peek()) != before || len(tab.requests.Peek()) != 0 {
		t.Fatalf("notices %v, %d cards", tab.notices.Peek(), len(tab.requests.Peek()))
	}
	if tab.hostToolCall(&agent.PermissionRequest{ID: "p2", ToolName: "shell"}) {
		t.Fatal("the agent's own tool is allowed")
	}
}

// On an ACP agent, the library's notice of settings the agent ignores
// does not show: the chat says what matters itself, which is an agent
// that cannot reach DGopher's tools.
func TestACPNotices(t *testing.T) {
	_, tt, tab, _ := acpChat(t, true)
	tab.Send("hi")
	testutil.WaitFor(t, tt, "the reply", func() bool { return len(replies(tab)) == 1 && !tab.Busy() })
	ignored := agent.Notice{Level: agent.NoticeLevelWarning, Code: "config_ignored", Message: "the agent ignores title"}
	tab.apply(tab.sess, event(ignored))
	tt.Frame()
	if testutil.HasTextContaining(tt, "ignores title") || testutil.HasTextContaining(tt, "cannot reach") {
		t.Fatalf("texts %q", tt.Texts()) // the fake serves host tools
	}
	tab.checkHostTools(agent.Capabilities{})
	tt.Frame()
	if !testutil.HasTextContaining(tt, "Test cannot reach DGopher's tools") {
		t.Fatalf("texts %q", tt.Texts())
	}

	tab.Restart("claude")
	tab.apply(nil, event(ignored))
	tt.Frame()
	if !testutil.HasTextContaining(tt, "ignores title") {
		t.Fatalf("claude: texts %q", tt.Texts())
	}
}

// An ACP agent that takes no system prompt, as the fake, gets it in the
// first message of each session, in a block the user's bubble leaves out.
func TestACPInstructions(t *testing.T) {
	_, tt, tab, _ := acpChat(t, true)
	tab.Send("hi")
	testutil.WaitFor(t, tt, "the reply", func() bool { return len(replies(tab)) == 1 && !tab.Busy() })
	tab.Send("again")
	testutil.WaitFor(t, tt, "the reply", func() bool { return len(replies(tab)) == 2 && !tab.Busy() })
	first, second := replies(tab)[0], replies(tab)[1] // the fake's reply is the message
	if !strings.HasPrefix(first, "<instructions>\n"+systemPromptFor(true)) || !strings.Contains(first, "</instructions>\n<editor ") {
		t.Fatalf("first message:\n%s", first)
	}
	if strings.Contains(second, "<instructions>") {
		t.Fatalf("second message:\n%s", second)
	}
	// The user's bubble shows a message through splitContext, live and
	// after Load.
	if msg, summary := splitContext(first); msg != "hi" || summary != "lite" {
		t.Fatalf("split: %q, %q", msg, summary)
	}

	tab.Restart("acp:test")
	tab.Send("anew")
	testutil.WaitFor(t, tt, "the reply", func() bool { return len(replies(tab)) == 1 && !tab.Busy() })
	if !strings.HasPrefix(replies(tab)[0], "<instructions>\n") {
		t.Fatalf("after a restart:\n%s", replies(tab)[0])
	}

	// Claude Code, pi and Codex take it as a system prompt, as before.
	tab.Restart("claude")
	tab.Send("hi")
	testutil.WaitFor(t, tt, "the reply", func() bool { return len(replies(tab)) == 1 && !tab.Busy() })
	if strings.Contains(replies(tab)[0], "<instructions>") {
		t.Fatalf("claude:\n%s", replies(tab)[0])
	}
	own, acp := systemPromptFor(false), systemPromptFor(true)
	if !strings.Contains(own, "You cannot read or change files, or run commands") || strings.Contains(own, "tools of your own") ||
		!strings.Contains(acp, "tools of your own") || strings.Contains(acp, "You cannot read") {
		t.Fatalf("prompts:\n%s\n\n%s", own, acp)
	}
}

// withPresets has the picker find the ACP presets named on the PATH.
func withPresets(t *testing.T, names ...string) {
	saved := presetsOnPath
	t.Cleanup(func() { presetsOnPath = saved })
	presetsOnPath = func() []ProviderInfo {
		var out []ProviderInfo
		for _, p := range acpPresets {
			if slices.Contains(names, p.Name) {
				out = append(out, p)
			}
		}
		return out
	}
}

// menuLabels are the labels of the menu showing.
func menuLabels(tt *ui.Tester) []string {
	var out []string
	if m := tt.SystemMenu(); m != nil {
		for _, it := range m.Items {
			out = append(out, it.Label)
		}
	}
	return out
}

// The picker lists the ACP presets on the PATH and the agents added;
// picking one asks first, once.
func TestACPPicker(t *testing.T) {
	withPresets(t, "acp:gemini")
	h, tt, _, tab := chatWith(t)
	h.Settings().AddChatAgent("Mine", []string{"mine", "acp"}, func(string) bool { return false })
	tt.Frame()
	if err := tt.Click("Claude Code"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	got := menuLabels(tt)
	for _, want := range []string{"Claude Code", "pi", "Codex", "Gemini CLI", "Mine", "Add ACP Agent…", "Remove ACP Agent"} {
		if !slices.Contains(got, want) {
			t.Fatalf("menu %q lacks %q", got, want)
		}
	}
	if slices.Contains(got, "GitHub Copilot") {
		t.Fatalf("menu %q lists a preset not on the PATH", got)
	}
	if err := tt.ChooseMenuItem("Gemini CLI"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Chat with Gemini CLI?") || !testutil.HasTextContaining(tt, "gemini --acp") {
		t.Fatalf("no consent prompt: %q", tt.Texts())
	}
	widgets.ShadersWithoutGPU = true
	t.Cleanup(func() { widgets.ShadersWithoutGPU = false })
	tt.Advance(time.Second) // past the prompt's fade
	tt.Frame()
	testutil.Snapshot(t, tt, "acp-consent-light")
	tt.SetDark(true)
	tt.Frame()
	testutil.Snapshot(t, tt, "acp-consent-dark")
	tt.SetDark(false)
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tab.Provider() != "claude" || h.Settings().ChatAgentAllowed("acp:gemini") {
		t.Fatalf("cancelled, yet on %q, allowed %v", tab.Provider(), h.Settings().ChatAgentsAllowed)
	}

	if err := tt.Click("Claude Code"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Gemini CLI"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Allow"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	s := h.Settings()
	if tab.Provider() != "acp:gemini" || !s.ChatAgentAllowed("acp:gemini") || s.ChatProvider != "acp:gemini" {
		t.Fatalf("on %q, allowed %v, saved %q", tab.Provider(), s.ChatAgentsAllowed, s.ChatProvider)
	}
	if !tt.HasText("Own tools") {
		t.Fatalf("no marker: %q", tt.Texts())
	}
	tt.Frame()
	testutil.Snapshot(t, tt, "acp-header-light")
	tt.SetDark(true)
	tt.Frame()
	testutil.Snapshot(t, tt, "acp-header-dark")
	tt.SetDark(false)

	// Picked again, it does not ask again.
	tab.Restart("claude")
	tt.Frame()
	if err := tt.Click("Claude Code"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Gemini CLI"); err != nil {
		t.Fatal(err)
	}
	if tab.Provider() != "acp:gemini" || tt.HasText("Chat with Gemini CLI?") {
		t.Fatalf("asked again, or not picked: %q", tab.Provider())
	}
}

// An agent added is saved and asked about; one removed goes, and the
// chat on it starts over with Claude Code.
func TestACPAddRemoveAgent(t *testing.T) {
	withPresets(t)
	h, tt, _, tab := chatWith(t)
	widgets.ShadersWithoutGPU = true
	t.Cleanup(func() { widgets.ShadersWithoutGPU = false })
	tt.Frame()
	if err := tt.Click("Claude Code"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := menuLabels(tt); slices.Contains(got, "Remove ACP Agent") {
		t.Fatalf("menu %q offers to remove with none added", got)
	}
	if err := tt.ChooseMenuItem("Add ACP Agent…"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Add"); err != nil { // nothing typed
		t.Fatal(err)
	}
	tt.Frame()
	if len(h.Settings().ChatAgents) != 0 || !testutil.HasTextContaining(tt, "command") {
		t.Fatalf("added %+v, texts %q", h.Settings().ChatAgents, tt.Texts())
	}
	if err := tt.Click("Name"); err != nil {
		t.Fatal(err)
	}
	tt.Type("My Agent")
	if err := tt.Click("Command"); err != nil {
		t.Fatal(err)
	}
	tt.Type(`"/opt/my agent/run" --acp`)
	tt.Frame()
	if testutil.HasTextContaining(tt, "Type the agent's command") {
		t.Fatal("the error stays as the command is typed")
	}
	tt.Advance(time.Second)
	tt.Frame()
	testutil.Snapshot(t, tt, "acp-add-light")
	tt.SetDark(true)
	tt.Frame()
	testutil.Snapshot(t, tt, "acp-add-dark")
	tt.SetDark(false)
	if err := tt.Click("Add"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	agents := h.Settings().ChatAgents
	if len(agents) != 1 || agents[0].Name != "acp:my-agent" || !slices.Equal(agents[0].Command, []string{"/opt/my agent/run", "--acp"}) {
		t.Fatalf("added %+v", agents)
	}
	if !tt.HasText("Chat with My Agent?") {
		t.Fatalf("no consent prompt: %q", tt.Texts())
	}
	if err := tt.Click("Allow"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tab.Provider() != "acp:my-agent" {
		t.Fatalf("on %q", tab.Provider())
	}

	remove := func() {
		t.Helper()
		if err := tt.Click("My Agent"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.ChooseMenuItem("Remove ACP Agent", "My Agent"); err != nil {
			t.Fatal(err)
		}
		if !tt.HasText("Remove My Agent?") {
			t.Fatalf("no confirmation: %q", tt.Texts())
		}
		if err := tt.Click("Remove"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}

	// Removed while it answers, Keep Waiting keeps the agent too.
	tab.running.Set(true)
	tt.Frame()
	remove()
	if err := tt.Click("Keep Waiting"); err != nil {
		t.Fatalf("no Start a new chat? prompt: %v; texts %q", err, tt.Texts())
	}
	tt.Frame()
	if s := h.Settings(); len(s.ChatAgents) != 1 || !s.ChatAgentAllowed("acp:my-agent") || tab.Provider() != "acp:my-agent" {
		t.Fatalf("Keep Waiting: agents %+v, allowed %v, on %q", s.ChatAgents, s.ChatAgentsAllowed, tab.Provider())
	}

	tab.running.Set(false)
	tt.Frame()
	remove()
	if s := h.Settings(); len(s.ChatAgents) != 0 || s.ChatAgentAllowed("acp:my-agent") || tab.Provider() != "claude" {
		t.Fatalf("agents %+v, allowed %v, on %q", s.ChatAgents, s.ChatAgentsAllowed, tab.Provider())
	}
}

// A command line splits as a shell's would, without its expansions:
// quotes keep spaces, backslashes stay.
func TestSplitCommandLine(t *testing.T) {
	for in, want := range map[string][]string{
		`gemini --acp`:                    {"gemini", "--acp"},
		`  "C:\Program Files\a.exe"  acp`: {`C:\Program Files\a.exe`, "acp"},
		`run 'a "b"' c`:                   {"run", `a "b"`, "c"},
		`x ""`:                            {"x", ""},
	} {
		got, err := splitCommandLine(in)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := splitCommandLine(`a "b`); err == nil {
		t.Error("an unclosed quote passed")
	}
}
