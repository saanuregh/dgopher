// Package chattest holds the chats' fakes for other packages' tests.
package chattest

import (
	"context"

	agent "github.com/saanuregh/agent-cli-connector/bindings/go"

	"dgopher/internal/ui/chat"
	"dgopher/internal/ui/host"
)

// FakeAgent has the chats talk to the agent library's fake, which replies
// with the message it was sent, until the test ends. Because it replaces
// package-level chat.OpenClient, callers must not call t.Parallel().
func FakeAgent(t host.TB) {
	saved := chat.OpenClient
	t.Cleanup(func() { chat.OpenClient = saved })
	chat.OpenClient = func(ctx context.Context, _ chat.ProviderInfo) (*agent.Client, string, error) {
		client, err := agent.Open(ctx, agent.WithProviders(map[string]any{"fake": nil}))
		return client, "fake", err
	}
}
