package chat

import (
	"image"
	"runtime"
	"strings"
	"testing"
	"time"

	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
	agent "github.com/saanuregh/agent-cli-connector/bindings/go"
)

// TestChatThinkingContrastAndSelectable verifies:
//   - UI-10: Thinking toggle uses legible MutedColor contrast on light canvas
//   - UI-23: Thinking body is a sibling of the toggle button so clicking or
//     selecting inside the expanded thinking text never collapses it, and the
//     Send tooltip adapts to the platform via widgets.KeyLabel.
func TestChatThinkingContrastAndSelectable(t *testing.T) {
	_, tt, _, tab := chatWith(t)
	widgets.ShadersWithoutGPU = true
	t.Cleanup(func() { widgets.ShadersWithoutGPU = false })

	tab.apply(nil, event(agent.ItemCompleted{Item: agent.Item{
		ID:   "reason-1",
		Kind: agent.ItemKindReasoning,
		Text: "Inspecting indexes on orders before writing SQL.",
	}}))
	// Advance past the 220ms entering fade so Thinking renders at full opacity.
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	toggleRect, ok := tt.Find("Thinking ▸")
	if !ok {
		t.Fatalf("expected Thinking ▸ toggle, got texts %q", tt.Texts())
	}

	// Verify rendered pixels inside Thinking toggle are legible dark-on-light
	// (not faint unreadable light gray).
	img := tt.Image()
	darkest := uint8(255)
	for y := int(toggleRect.Y); y < int(toggleRect.Y+toggleRect.H); y++ {
		for x := int(toggleRect.X); x < int(toggleRect.X+toggleRect.W); x++ {
			if !image.Pt(x, y).In(img.Bounds()) {
				continue
			}
			r, g, b, _ := img.At(x, y).RGBA()
			lum := uint8((299*(r>>8) + 587*(g>>8) + 114*(b>>8)) / 1000)
			if lum < darkest {
				darkest = lum
			}
		}
	}
	if darkest > 150 {
		t.Fatalf("Thinking toggle darkest pixel luminance = %d, want <= 150 for readable contrast", darkest)
	}

	// Expand Thinking by clicking the header toggle.
	if err := tt.Click("Thinking ▸"); err != nil {
		t.Fatalf("click Thinking toggle: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Thinking ▾") || !tt.HasText("Inspecting indexes on orders before writing SQL.") {
		t.Fatalf("Thinking did not expand: %q", tt.Texts())
	}

	// Click and drag across the selectable thinking body text — must NOT collapse.
	bodyRect, ok := tt.Find("Inspecting indexes on orders before writing SQL.")
	if !ok {
		t.Fatal("expanded thinking body not found")
	}
	tt.Press(ui.Point{X: bodyRect.X + 4, Y: bodyRect.Y + bodyRect.H/2}, 0)
	tt.Frame()
	tt.MoveTo(ui.Point{X: bodyRect.X + min(bodyRect.W-4, 80), Y: bodyRect.Y + bodyRect.H/2})
	tt.Frame()
	tt.Release(ui.Point{X: bodyRect.X + min(bodyRect.W-4, 80), Y: bodyRect.Y + bodyRect.H/2})
	tt.Frame()
	if !tt.HasText("Thinking ▾") || !tt.HasText("Inspecting indexes on orders before writing SQL.") {
		t.Fatalf("selecting thinking body collapsed it: %q", tt.Texts())
	}

	// Clicking the header toggle collapses it back.
	if err := tt.Click("Thinking ▾"); err != nil {
		t.Fatalf("collapse Thinking: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Thinking ▸") {
		t.Fatalf("Thinking did not collapse: %q", tt.Texts())
	}

	// Platform-aware Send shortcut label (no macOS glyphs on Linux/Windows).
	got := widgets.KeyLabel("Send (↵); ⇧↵ for a new line")
	if runtime.GOOS != "darwin" {
		if strings.ContainsAny(got, "⌘⌥⇧↵") || !strings.Contains(got, "Enter") || !strings.Contains(got, "Shift+Enter") {
			t.Fatalf("non-darwin Send tooltip = %q, want Enter/Shift+Enter without macOS glyphs", got)
		}
	}
}

// TestChatNewChatConfirmsWhileStreaming verifies UI-13: clicking New Chat
// while a response is streaming prompts before discarding the active stream.
func TestChatNewChatConfirmsWhileStreaming(t *testing.T) {
	_, tt, _, tab := chatWith(t)
	widgets.ShadersWithoutGPU = true
	t.Cleanup(func() { widgets.ShadersWithoutGPU = false })

	tab.apply(nil, event(agent.ItemCompleted{Item: agent.Item{
		ID:   "u1",
		Kind: agent.ItemKindUserMessage,
		Text: "explain this query",
	}}))
	tab.running.Set(true)
	tt.Frame()

	// Clicking New Chat while streaming opens confirmation prompt and keeps the transcript.
	if err := tt.Click("New Chat"); err != nil {
		t.Fatalf("click New Chat: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Start a new chat?") {
		t.Fatalf("expected confirmation prompt while streaming, got %q", tt.Texts())
	}
	if tab.transcriptEmptyPeek() || !tab.running.Peek() {
		t.Fatal("New Chat discarded streaming conversation before confirmation")
	}

	// Choosing Keep Waiting dismisses the prompt and preserves the stream.
	if err := tt.Click("Keep Waiting"); err != nil {
		t.Fatalf("click Keep Waiting: %v", err)
	}
	tt.Frame()
	if tt.HasText("Start a new chat?") {
		t.Fatal("confirmation prompt remained open after Keep Waiting")
	}
	if tab.transcriptEmptyPeek() || !tab.running.Peek() {
		t.Fatal("Keep Waiting did not preserve streaming conversation")
	}

	// Switching provider while streaming also prompts before discarding.
	if len(Providers) >= 2 {
		curProv := tab.provider.Peek()
		other := Providers[0]
		if other.Name == curProv {
			other = Providers[1]
		}
		if err := tt.Click(tab.providerLabel(curProv)); err != nil {
			t.Fatalf("open provider menu: %v", err)
		}
		tt.Frame()
		if err := tt.ChooseMenuItem(other.Label); err != nil {
			t.Fatalf("choose provider %q: %v", other.Label, err)
		}
		tt.Frame()
		if !tt.HasText("Start a new chat?") {
			t.Fatalf("expected confirmation prompt on provider switch while streaming, got %q", tt.Texts())
		}
		if tab.provider.Peek() != curProv || !tab.running.Peek() {
			t.Fatalf("provider switched before confirmation: prov=%q running=%v", tab.provider.Peek(), tab.running.Peek())
		}
		if err := tt.Click("Keep Waiting"); err != nil {
			t.Fatalf("click Keep Waiting on provider switch: %v", err)
		}
		tt.Frame()
		if tab.provider.Peek() != curProv || !tab.running.Peek() {
			t.Fatalf("Keep Waiting did not preserve provider/stream: prov=%q running=%v", tab.provider.Peek(), tab.running.Peek())
		}
	}

	// Choosing Start Over restarts and clears the conversation.
	if err := tt.Click("New Chat"); err != nil {
		t.Fatalf("click New Chat again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Start Over"); err != nil {
		t.Fatalf("click Start Over: %v", err)
	}
	tt.Frame()
	if !tab.transcriptEmptyPeek() || tab.running.Peek() {
		t.Fatalf("Start Over did not reset chat: empty=%v running=%v", tab.transcriptEmptyPeek(), tab.running.Peek())
	}
}
