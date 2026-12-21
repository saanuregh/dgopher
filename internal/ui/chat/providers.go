package chat

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"dgopher/internal/redact"
	"dgopher/internal/ui/host"
	agent "github.com/saanuregh/agent-cli-connector/bindings/go"
)

// Providers are the agents a chat can talk to, by name, in the order
// the picker shows them.
var Providers = []ProviderInfo{
	{Name: "claude", Label: "Claude Code", Command: "claude"},
	{Name: "pi", Label: "pi", Command: "pi"},
	{Name: "codex", Label: "Codex", Command: "codex"},
}

// ProviderInfo names an agent's command line.
type ProviderInfo struct {
	// Command is the executable, which "not installed" names.
	Name, Label, Command string
	// Argv is an ACP agent's command line, and Env what it adds to the
	// agent's environment, fixed by a preset.
	Argv []string
	Env  map[string]string
}

// same says whether p runs the same command line as o: an ACP agent
// removed and added again keeps its name, not its command.
func (o ProviderInfo) same(p ProviderInfo) bool {
	return o.Name == p.Name && o.Command == p.Command && slices.Equal(o.Argv, p.Argv) && maps.Equal(o.Env, p.Env)
}

// OpenClient opens a client of the agent library for a provider, and
// names the provider within it; tests open the library's fake in its
// place.
var OpenClient = func(ctx context.Context, p ProviderInfo) (*agent.Client, string, error) {
	var options any
	switch {
	case p.Name == "claude":
		options = agent.ClaudeOptions{ClientApp: "dgopher"}
	case p.Name == "codex":
		options = agent.CodexOptions{Disable: codexOff(codexKnown()), Config: codexConfig, UnsetEnv: dgopherEnvNames()}
	case isACP(p.Name):
		options = acpOptions(p)
	}
	client, err := agent.Open(ctx, agent.WithProviders(map[string]any{p.Name: options}))
	return client, p.Name, err
}

// agentProvider is the agent p in the chat's client, which is opened when
// the chat has none or one of another agent; p comes from agentFor. Off
// the UI thread: opening it may run the agent's command line.
func (t *Chat) agentProvider(ctx context.Context, p ProviderInfo) (*agent.Provider, error) {
	t.clientMu.Lock()
	defer t.clientMu.Unlock()
	if t.clientClosed.Load() {
		return nil, agent.ErrClosed
	}
	if t.client != nil && t.clientOpenedFor.same(p) {
		return t.clientProvider, nil
	}
	if old := t.client; old != nil {
		t.client = nil
		host.Go(t.a.Post, t.a.ShowReport, func() { old.Close() }) // the chat started over with another agent
	}
	client, name, err := t.openClient(ctx, p)
	if err != nil {
		return nil, err
	}
	t.client, t.clientOpenedFor, t.clientProvider = client, p, client.Provider(name)
	return t.clientProvider, nil
}

// Dir is the working directory the chat's agent runs in.
func (t *Chat) Dir() string { return t.dir }

// closeClient closes the chat's client, for good.
func (t *Chat) closeClient() {
	t.clientMu.Lock()
	client := t.client
	t.client = nil
	t.clientMu.Unlock()
	if client != nil {
		client.Close()
	}
}

// lockDown leaves the agent the app's tools alone: none of its own, which
// read and write files and run commands, nor what the user's or the
// project's settings add, as hooks, plugins, skills, extensions, context
// files and MCP servers, and strips DGOPHER_* environment variables.
// Whatever is left that is not the app's, it refuses without asking
// (dontAsk). An ACP agent keeps its own tools: it has no such switches,
// nor a permission mode to refuse with, so the chat refuses what it asks
// (apply), and its client has no file system or terminals (acpOptions).
func lockDown(provider string, cfg *agent.Config) {
	cfg.UnsetEnv = dgopherEnvNames()
	if isACP(provider) {
		return
	}
	cfg.PermissionMode = agent.PermissionModeDontAsk
	switch provider {
	case "codex":
		// Codex has no switch for all of its tools: its shell, patches,
		// web search and the rest go by feature (codexFeaturesOff) and
		// config (codexConfig), and its sandbox, read-only, holds what
		// would be left.
		cfg.PermissionMode = agent.PermissionModeReadOnly
	case "pi":
		no := false
		cfg.ProviderOptions = mustJSON(agent.PiSessionOptions{NoBuiltinTools: true, NoExtensions: true, NoSkills: true,
			NoPromptTemplates: true, NoContextFiles: true, NoMcp: true, TrustProject: &no})
	default:
		// Empty lists, not nil: none of Claude's tools, and none of the
		// user's or the project's settings.
		cfg.ProviderOptions = mustJSON(agent.ClaudeSessionOptions{BuiltinTools: []string{}, SettingSources: []string{}, StrictMcpConfig: true})
	}
}

// dgopherEnvNames returns the sorted names of all DGOPHER_* environment
// variables set in this process (matched case-insensitively for Windows) so
// locked-down agents cannot inherit database passwords or DGopher settings.
func dgopherEnvNames() []string {
	const prefix = "DGOPHER_"
	var names []string
	for _, entry := range os.Environ() {
		if k, _, ok := strings.Cut(entry, "="); ok && len(k) >= len(prefix) && strings.EqualFold(k[:len(prefix)], prefix) {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	return names
}

// codexFeaturesOff are Codex's features that give it tools of its own,
// or load what the user's config adds: off, the chat leaves it DGopher's.
// Those the installed Codex lacks are left out (codexOff).
var codexFeaturesOff = []string{
	"shell_tool", "unified_exec", "shell_snapshot", "view_image", "image_generation",
	"multi_agent", "multi_agent_v2", "plugins", "remote_plugin", "apps", "hooks",
	"browser_use", "browser_use_external", "in_app_browser", "computer_use",
	"skill_search", "skill_mcp_dependency_install", "tool_suggest",
	"memories", "worktrees", "workspace_dependencies",
}

// codexConfig turns off what Codex's features do not: web search,
// the MCP servers of the user's config, and project instruction docs.
// Its patch tool goes with its shell.
var codexConfig = map[string]string{
	"web_search":            `"disabled"`,
	"mcp_servers":           "{}",
	"project_doc_max_bytes": "0",
}

// startError says why the agent did not start, with what to do; installed
// is false where the agent's command line was not found.
func startError(p ProviderInfo, err error, installed bool) string {
	if errors.Is(err, errACPNotAllowed) {
		return fmt.Sprintf("%s has not been allowed, or was removed: choose it, or another agent, in the agent menu.", p.Label)
	}
	msg := redact.Secrets(err.Error())
	if !installed {
		command := p.Command
		if len(p.Argv) > 0 {
			command = strings.Join(p.Argv, " ")
		}
		return fmt.Sprintf("%s is not installed, or not on the PATH: the chat runs its command line, %s. Install it, sign in, then try again.", p.Label, command)
	}
	return p.Label + " did not start: " + msg
}
