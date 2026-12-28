package chat

import (
	"errors"
	"log"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"

	"dgopher/internal/settings"
	agent "github.com/saanuregh/agent-cli-connector/bindings/go"
)

// ACP agents talk the Agent Client Protocol. Unlike Claude Code, pi and
// Codex they keep their own tools: DGopher refuses what they ask to run,
// but cannot switch off what they do without asking.

// acpPresets are the ACP agents the picker offers when their command is
// on the PATH, in its order.
var acpPresets = []ProviderInfo{
	// NO_BROWSER keeps Gemini from opening a sign-in page.
	{Name: "acp:gemini", Label: "Gemini CLI", Command: "gemini", Argv: []string{"gemini", "--acp"}, Env: map[string]string{"NO_BROWSER": "true"}},
	{Name: "acp:copilot", Label: "GitHub Copilot", Command: "copilot", Argv: []string{"copilot", "--acp"}},
	{Name: "acp:cursor", Label: "Cursor", Command: "cursor-agent", Argv: []string{"cursor-agent", "acp"}},
	{Name: "acp:goose", Label: "Goose", Command: "goose", Argv: []string{"goose", "acp"}},
}

// instructionsBlock carries the system prompt in front of a message, for
// an ACP agent that takes none; splitContext takes it off again.
func instructionsBlock(prompt string) string {
	return "<instructions>\n" + prompt + "\n</instructions>\n"
}

// isACP says whether an agent's name is an ACP agent's.
func isACP(name string) bool { return strings.HasPrefix(name, "acp:") }

// KnownAgent is the agent of a name: Claude Code, pi or Codex, an ACP
// preset, or an ACP agent the user added.
func KnownAgent(s *settings.Settings, name string) (ProviderInfo, bool) {
	for _, list := range [][]ProviderInfo{Providers, acpPresets} {
		if i := slices.IndexFunc(list, func(p ProviderInfo) bool { return p.Name == name }); i >= 0 {
			return list[i], true
		}
	}
	for _, a := range s.ChatAgents {
		if a.Name == name && len(a.Command) > 0 {
			return ProviderInfo{Name: a.Name, Label: a.Label, Command: a.Command[0], Argv: a.Command}, true
		}
	}
	return ProviderInfo{}, false
}

// presetsOnPath are the ACP presets whose command is on the PATH, looked
// for once.
var presetsOnPath = sync.OnceValue(func() []ProviderInfo {
	var out []ProviderInfo
	for _, p := range acpPresets {
		if _, err := exec.LookPath(p.Command); err == nil {
			out = append(out, p)
		}
	}
	return out
})

// providerInfo is the agent of a name; an unknown one is named as it is,
// and run as it is unless it is an ACP agent's (agentFor).
func (t *Chat) providerInfo(name string) ProviderInfo {
	if p, ok := KnownAgent(t.a.Settings(), name); ok {
		return p
	}
	if isACP(name) {
		return ProviderInfo{Name: name, Label: name}
	}
	return ProviderInfo{Name: name, Label: name, Command: name}
}

func (t *Chat) providerLabel(name string) string { return t.providerInfo(name).Label }

// isACP says whether the chat talks to an ACP agent.
func (t *Chat) isACP() bool { return isACP(t.provider.Peek()) }

// errACPNotAllowed is why an ACP agent does not run: the user did not
// allow it, or DGopher does not know it.
var errACPNotAllowed = errors.New("not allowed")

// Available says whether a chat may start on the agent of a name without
// the user choosing it now, as a workspace or the last agent chosen
// brings it back: Claude Code, pi or Codex, or an ACP agent known and
// allowed.
func Available(s *settings.Settings, name string) bool {
	if !isACP(name) {
		return slices.ContainsFunc(Providers, func(p ProviderInfo) bool { return p.Name == name })
	}
	return acpAllowed(s, name)
}

// acpAllowed says whether an ACP agent may run: one DGopher knows, which
// the user allowed.
func acpAllowed(s *settings.Settings, name string) bool {
	_, known := KnownAgent(s, name)
	return known && s.ChatAgentAllowed(name)
}

// agentFor is the agent of a name, which every run of an agent goes
// through first, on the UI thread: an ACP agent runs only once known and
// allowed, as a project's workspace may name any.
func (t *Chat) agentFor(name string) (ProviderInfo, error) {
	p := t.providerInfo(name)
	if isACP(name) && !acpAllowed(t.a.Settings(), name) {
		return p, errACPNotAllowed
	}
	return p, nil
}

// acpOptions run an ACP agent's command line without DGOPHER_* variables,
// for every run of it, and leave off the client's file system and
// terminals, which would hand it DGopher's.
func acpOptions(p ProviderInfo) agent.AcpOptions {
	return agent.AcpOptions{Command: p.Argv, Env: p.Env, UnsetEnv: dgopherEnvNames(), ToolRelay: toolRelay()}
}

// toolRelay is the command an ACP agent runs for DGopher's tools when the
// dynamic loader started DGopher, as the NixOS package does; nil otherwise.
// The connector's own is the running executable, which is then the loader
// without a program to run.
func toolRelay() []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	data, err := os.ReadFile("/proc/self/cmdline")
	if err != nil {
		log.Println("ACP tool relay:", err)
		return nil
	}
	// The kernel has the loader's command line; os.Args is what the loader
	// passed on, with the program's name in place of its path.
	line := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
	program := len(line) - len(os.Args)
	if program <= 0 {
		return nil
	}
	return line[:program+1]
}

// hostToolCall says whether a permission request asks to run one of
// DGopher's own tools, which an ACP agent may ask before each call.
func (t *Chat) hostToolCall(r *agent.PermissionRequest) bool {
	return r.HostTool != "" && t.isACP()
}

// checkHostTools says so when the ACP agent started cannot reach
// DGopher's tools: an agent that takes no stdio MCP server.
func (t *Chat) checkHostTools(caps agent.Capabilities) {
	if t.isACP() && !caps.HostTools {
		t.addNotice(t.providerLabel(t.provider.Peek())+" cannot reach DGopher's tools; it answers from what each message carries.", false)
	}
}
