package editor

import (
	"slices"
	"testing"

	"dgopher/internal/keymap"

	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// Two-chord sequences starting with Cmd+K (SplitRight, MoveTabRight, ClosePane)
// and Esc cancellation must bubble out of a focused SQL editor rather than
// being swallowed by ui/editor's built-in Cmd+K folding chords, across plain
// editing, Vim normal mode, and Vim insert mode.
func TestKeymapTwoChordEscapesEditor(t *testing.T) {
	modes := []struct {
		name  string
		setup func(et *editorTest)
		check func(t *testing.T, e *Editor)
	}{
		{
			name:  "plain",
			setup: func(*editorTest) {},
			check: func(t *testing.T, e *Editor) {
				if e.Text() != "select 1;\nselect 2;\n" {
					t.Fatalf("text mutated: %q", e.Text())
				}
			},
		},
		{
			name: "vim-normal",
			setup: func(et *editorTest) {
				et.e.Vim = NewVim()
				et.e.Select(0, 0)
				et.e.Refresh()
				et.frames()
			},
			check: func(t *testing.T, e *Editor) {
				if e.Vim.Mode != VimNormal || e.Text() != "select 1;\nselect 2;\n" {
					t.Fatalf("vim normal state corrupted: mode=%v text=%q", e.Vim.Mode, e.Text())
				}
			},
		},
		{
			name: "vim-insert",
			setup: func(et *editorTest) {
				et.e.Vim = NewVim()
				et.e.Select(0, 0)
				et.e.Refresh()
				et.frames()
				et.tt.Type("i")
				et.frames()
				if et.e.Vim.Mode != VimInsert {
					t.Fatalf("expected VimInsert, got %v", et.e.Vim.Mode)
				}
			},
			check: func(t *testing.T, e *Editor) {
				if e.Vim.Mode != VimInsert || e.Text() != "select 1;\nselect 2;\n" {
					t.Fatalf("vim insert state corrupted: mode=%v text=%q", e.Vim.Mode, e.Text())
				}
			},
		},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			var fired []string
			et := newEditorTestWith(t, "select 1;\nselect 2;\n", nil, nil, func() {
				keymap.On(keymap.SplitRight, func() { fired = append(fired, "split-right") })
				keymap.On(keymap.MoveTabRight, func() { fired = append(fired, "move-right") })
				keymap.On(keymap.ClosePane, func() { fired = append(fired, "close-pane") })
			})
			tc.setup(et)

			// Cmd+K Right -> SplitRight
			et.tt.Key(ui.Cmd, ui.KeyK)
			et.tt.Key(0, ui.KeyRight)
			et.frames()
			// Cmd+K Shift+Right -> MoveTabRight
			et.tt.Key(ui.Cmd, ui.KeyK)
			et.tt.Key(ui.Shift, ui.KeyRight)
			et.frames()
			// Cmd+K Cmd+W -> ClosePane
			et.tt.Key(ui.Cmd, ui.KeyK)
			et.tt.Key(ui.Cmd, ui.KeyW)
			et.frames()
			// Cmd+K Esc -> cancels pending sequence without leaving Vim insert mode
			et.tt.Key(ui.Cmd, ui.KeyK)
			et.tt.Key(0, ui.KeyEscape)
			et.frames()

			want := []string{"split-right", "move-right", "close-pane"}
			if !slices.Equal(fired, want) {
				t.Fatalf("fired %v, want %v", fired, want)
			}
			tc.check(t, et.e)
		})
	}
}

// CancelQuery receives Escape when the editor has nothing to close (leaving
// selections intact), while Vim insert mode and open find bars consume Escape
// first.
func TestEscapeCancelQueryGuard(t *testing.T) {
	cancelled := 0
	var ed *Editor
	et := newEditorTestWith(t, "select 1;\nselect 2;\n", func(e *Editor) {
		ed = e
	}, nil, func() {
		keymap.On(keymap.CancelQuery, func() {
			if ed.Escape() {
				return
			}
			cancelled++
		})
	})

	// Multi-character selection is preserved and CancelQuery still fires.
	et.e.Select(0, 6)
	et.frames()
	et.tt.Key(0, ui.KeyEscape)
	et.frames()
	if cancelled != 1 {
		t.Fatalf("CancelQuery with selection: cancelled=%d, want 1", cancelled)
	}
	if start, end := et.e.Selection(); start != 0 || end != 6 {
		t.Fatalf("selection changed on Esc: %d-%d", start, end)
	}

	// Open find bar consumes Esc before CancelQuery.
	et.e.State.Run(code.Find)
	et.frames()
	et.tt.Key(0, ui.KeyEscape)
	et.frames()
	if cancelled != 1 {
		t.Fatalf("find bar did not consume Esc: cancelled=%d", cancelled)
	}

	// Vim insert mode consumes Esc before CancelQuery.
	et.e.Vim = NewVim()
	et.e.Refresh()
	et.frames()
	et.tt.Type("i")
	et.frames()
	et.tt.Key(0, ui.KeyEscape)
	et.frames()
	if et.e.Vim.Mode != VimNormal || cancelled != 1 {
		t.Fatalf("Vim insert Esc: mode=%v cancelled=%d", et.e.Vim.Mode, cancelled)
	}
}

// Typing into a focused SQL editor must not cause unexpected subtree remakes.
func TestEditorTypingRemakesBudget(t *testing.T) {
	et := newEditorTest(t, "")
	et.frames()
	before := len(et.tt.Remakes())
	for _, r := range "SELECT * FROM users;" {
		et.tt.Type(string(r))
		et.tt.Frame()
	}
	if got := et.e.Text(); got != "SELECT * FROM users;" {
		t.Fatalf("typed %q", got)
	}
	if remakes := et.tt.Remakes()[before:]; len(remakes) > 0 {
		t.Fatalf("typing caused %d unexpected remakes: %+v", len(remakes), remakes)
	}
}

// cardHover renders both diagnostics and hover text cleanly without reactivity
// errors.
func TestCardHover(t *testing.T) {
	et := newEditorTest(t, "select x from t")
	et.e.Problems = []Problem{{Start: 7, End: 8, Message: "unknown column x"}}
	et.e.Refresh()
	et.frames()
	et.e.State.ShowHover(7, 8, "column x int", nil)
	et.frames()
	if !et.tt.HasText("unknown column x") || !et.tt.HasText("column x int") {
		t.Fatalf("hover texts missing: %q", et.tt.Texts())
	}
}
