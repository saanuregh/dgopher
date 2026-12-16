package widgets

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// A prompt is answered by one of its buttons, the focused one with Enter,
// or dismissed by Esc; a click outside it answers nothing, and it stays. It
// is one of the app's dialogs, as wide as the small ones.
func TestPromptAnswers(t *testing.T) {
	ui.TakeTurn(t)
	open, answer := ui.NewSignal(true), -1
	tt := ui.NewTester(func() {
		ApplyTheme("")
		Prompt(open, "Discard your changes?", "What you entered here is lost.", func(got int) {
			answer = got
		},
			PromptButton{Label: "Discard"},
			PromptButton{Label: "Keep Editing", Tone: PromptPrimary, Focus: true},
		)
	}, 900, 600)
	defer tt.Close()
	shown := func() {
		t.Helper()
		answer = -1
		open.Set(true)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
	}

	shown()
	panel, ok := tt.AccessNamed("Discard your changes?")
	if !ok || panel.Bounds.W != DialogSmall+2*(DialogPad+1) {
		t.Errorf("the prompt's panel is %v wide (found %v), want a small dialog's", panel.Bounds.W, ok)
	}
	if !tt.HasText("What you entered here is lost.") {
		t.Errorf("the prompt's message does not show: %q", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: 5, Y: 5})
	tt.Frame()
	if !open.Peek() || answer != -1 {
		t.Errorf("a click outside: open %v, answer %d; want it open and unanswered", open.Peek(), answer)
	}

	shown()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if open.Peek() || answer != PromptDismissed {
		t.Errorf("Esc: open %v, answer %d; want it closed and dismissed", open.Peek(), answer)
	}

	shown()
	if err := tt.Click("Discard"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if open.Peek() || answer != 0 {
		t.Errorf("Discard: open %v, answer %d; want it closed and 0", open.Peek(), answer)
	}

	shown()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if open.Peek() || answer != 1 {
		t.Errorf("Enter: open %v, answer %d; want it closed and the focused button (1)", open.Peek(), answer)
	}

	// Focusing button 0 keeps Enter off a destructive PromptDanger button.
	dangerOpen, dangerAnswer := ui.NewSignal(true), -1
	dtt := ui.NewTester(func() {
		ApplyTheme("")
		Prompt(dangerOpen, "Delete item?", "This cannot be undone.", func(got int) {
			dangerAnswer = got
		},
			PromptButton{Label: "Cancel", Focus: true},
			PromptButton{Label: "Delete", Tone: PromptDanger},
		)
	}, 900, 600)
	defer dtt.Close()
	showDanger := func() {
		t.Helper()
		dangerAnswer = -1
		dangerOpen.Set(true)
		dtt.Frame()
		dtt.Advance(time.Second)
		dtt.Frame()
	}

	showDanger()
	dtt.Key(0, ui.KeyEnter)
	dtt.Frame()
	if dangerOpen.Peek() || dangerAnswer != 0 {
		t.Errorf("Enter on Cancel-focused danger prompt: open %v, answer %d; want closed and 0", dangerOpen.Peek(), dangerAnswer)
	}

	showDanger()
	if err := dtt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	dtt.Frame()
	if dangerOpen.Peek() || dangerAnswer != 1 {
		t.Errorf("Click Delete: open %v, answer %d; want closed and 1", dangerOpen.Peek(), dangerAnswer)
	}
}
