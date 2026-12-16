package keymap

import (
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func newKeymapTester(t *testing.T, view func()) *ui.Tester {
	t.Helper()
	ui.TakeTurn(t)
	tt := ui.NewTester(view, 600, 400)
	t.Cleanup(func() {
		defer tt.Close()
		if t.Failed() {
			return
		}
		if got := tt.Untracked(); len(got) > 0 {
			t.Errorf("Untracked reads: %v", got)
		}
		if got := tt.OwnedWrites(); len(got) > 0 {
			t.Errorf("OwnedWrites: %v", got)
		}
		if got := tt.StaticEffects(); len(got) > 0 {
			t.Errorf("StaticEffects: %v", got)
		}
		if got := tt.StoreWrites(); len(got) > 0 {
			t.Errorf("StoreWrites: %v", got)
		}
		if got := tt.DisposedMemos(); len(got) > 0 {
			t.Errorf("DisposedMemos: %v", got)
		}
	})
	return tt
}

// Two-chord sequences complete both with focus=0 and with focus inside the
// window, Esc cancels a pending chord, and 1500ms timeout clears it.
func TestDispatchTwoChordCancelAndTimeout(t *testing.T) {
	Use(nil)
	var (
		ctx        *ui.Context
		splitRight int
		closePane  int
		closeTab   int
	)
	tt := newKeymapTester(t, func() {
		ctx = ui.Current()
		AttachWindow(ctx.Root())
		On(SplitRight, func() { splitRight++ })
		On(ClosePane, func() { closePane++ })
		On(CloseTab, func() { closeTab++ })
		ui.Show(Waiting, func() {
			ui.Text(func() string { return "Pending: " + Pending() })
		})
	})
	tt.Frame()

	// Unfocused completion: cmd-k right -> SplitRight.
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	wantLabel := (Chord{ui.Cmd, ui.KeyK}).Label()
	if got := PendingIn(ctx); got != wantLabel {
		t.Fatalf("PendingIn after cmd-k = %q, want %q", got, wantLabel)
	}
	if !tt.HasText("Pending: " + wantLabel) {
		t.Fatalf("reactive Pending view did not render: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if splitRight != 1 {
		t.Fatalf("SplitRight count = %d, want 1", splitRight)
	}
	if got := PendingIn(ctx); got != "" {
		t.Fatalf("PendingIn after completion = %q, want empty", got)
	}

	// Unfocused completion: cmd-k cmd-w -> ClosePane (must NOT fire CloseTab).
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
	if closePane != 1 || closeTab != 0 {
		t.Fatalf("cmd-k cmd-w: closePane=%d closeTab=%d, want 1, 0", closePane, closeTab)
	}

	// Single chord cmd-w still fires CloseTab when not pending.
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
	if closeTab != 1 {
		t.Fatalf("cmd-w: closeTab=%d, want 1", closeTab)
	}

	// Esc cancels pending chord.
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if PendingIn(ctx) == "" {
		t.Fatal("pending not set before Esc")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if got := PendingIn(ctx); got != "" {
		t.Fatalf("PendingIn after Esc = %q, want empty", got)
	}

	// 1500ms timeout cancels pending chord.
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if PendingIn(ctx) == "" {
		t.Fatal("pending not set before timeout")
	}
	tt.Advance(1400 * time.Millisecond)
	if PendingIn(ctx) == "" {
		t.Fatal("pending cleared too early at 1400ms")
	}
	tt.Advance(100 * time.Millisecond)
	if got := PendingIn(ctx); got != "" {
		t.Fatalf("PendingIn after 1500ms = %q, want empty", got)
	}

	// Window deactivation cancels pending chord.
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if PendingIn(ctx) == "" {
		t.Fatal("pending not set before deactivate")
	}
	tt.SetWindowActive(false)
	tt.Frame()
	if got := PendingIn(ctx); got != "" {
		t.Fatalf("PendingIn after SetWindowActive(false) = %q, want empty", got)
	}
	tt.SetWindowActive(true)
	tt.Frame()
}

// A modal dialog blocks root Cmd+K so Pending stays empty and the dialog's
// own Cmd+K shortcut runs instead; ConfirmDialog works inside the modal
// without leaking to Editor Run behind the modal.
func TestDispatchModalIsolation(t *testing.T) {
	Use(nil)
	var (
		ctx           *ui.Context
		modalOpen     = ui.NewSignal(true)
		confirmActive = ui.NewSignal(true)
		dialogSearch  int
		dialogConfirm int
		editorRun     int
	)
	tt := newKeymapTester(t, func() {
		ctx = ui.Current()
		AttachWindow(ctx.Root())
		On(Run, func() { editorRun++ })
		ui.Dialog(modalOpen, func(panel ui.Element) {
			ScopeElement(panel, Dialog)
			ui.Shortcut(ui.Cmd, ui.KeyK, func() { dialogSearch++ })
			OnWhen(ConfirmDialog, confirmActive.Peek, func() { dialogConfirm++ })
			ui.Box().Label("ModalField").Focusable().Style(s.Width(100), s.Height(24))
		})
	})
	tt.Frame()

	// Cmd+K inside modal must run dialogSearch and NOT start pending sequence.
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if dialogSearch != 1 {
		t.Fatalf("dialogSearch = %d, want 1", dialogSearch)
	}
	if got := PendingIn(ctx); got != "" {
		t.Fatalf("PendingIn behind modal = %q, want empty", got)
	}

	// Cmd+Enter inside modal runs ConfirmDialog, not Editor Run.
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if dialogConfirm != 1 || editorRun != 0 {
		t.Fatalf("Cmd+Enter in modal: dialogConfirm=%d editorRun=%d, want 1, 0", dialogConfirm, editorRun)
	}

	// Even when ConfirmDialog is disabled, Cmd+Enter must NOT leak to Editor Run behind modal.
	confirmActive.Set(false)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if dialogConfirm != 1 || editorRun != 0 {
		t.Fatalf("disabled ConfirmDialog leaked: dialogConfirm=%d editorRun=%d, want 1, 0", dialogConfirm, editorRun)
	}

	// Closing modal restores root Cmd+K and Editor Run.
	modalOpen.Set(false)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if PendingIn(ctx) == "" {
		t.Fatal("root Cmd+K did not start pending after modal closed")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if editorRun != 1 {
		t.Fatalf("editorRun after modal closed = %d, want 1", editorRun)
	}
}

// InterceptPending preempts a focused widget that consumes Right so
// cmd-k right runs SplitRight instead of moving inside the widget.
func TestDispatchSecondChordPreemptsFocusedWidget(t *testing.T) {
	Use(nil)
	var (
		ctx         *ui.Context
		widgetRight int
		splitRight  int
		splitLeft   int
	)
	tt := newKeymapTester(t, func() {
		ctx = ui.Current()
		AttachWindow(ctx.Root())
		On(SplitRight, func() { splitRight++ })
		On(SplitLeft, func() { splitLeft++ })
		el := ui.Box().Label("ConsumingWidget").Focusable().AutoFocus().
			Style(s.Width(100), s.Height(24)).
			OnKey(func(k ui.KeyEvent) bool {
				if k.Key == ui.KeyRight && k.Mods == 0 {
					widgetRight++
					return true
				}
				return false
			})
		InterceptPending(el)
	})
	tt.Frame()

	// Normal Right goes to widget.
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if widgetRight != 1 || splitRight != 0 {
		t.Fatalf("plain Right: widgetRight=%d splitRight=%d, want 1, 0", widgetRight, splitRight)
	}

	// cmd-k right must preempt widget and fire SplitRight.
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if PendingIn(ctx) == "" {
		t.Fatal("cmd-k did not start pending")
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if widgetRight != 1 || splitRight != 1 {
		t.Fatalf("cmd-k right: widgetRight=%d splitRight=%d, want 1, 1", widgetRight, splitRight)
	}
	if PendingIn(ctx) != "" {
		t.Fatalf("pending remained after cmd-k right: %q", PendingIn(ctx))
	}

	// HandleSecond also works when invoked directly from a custom input hook.
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if !lookupWindow(ctx).HandleSecond(ui.KeyEvent{Key: ui.KeyLeft}) {
		t.Fatal("HandleSecond(Left) returned false")
	}
	tt.Frame()
	if splitLeft != 1 || PendingIn(ctx) != "" {
		t.Fatalf("HandleSecond(Left): splitLeft=%d pending=%q", splitLeft, PendingIn(ctx))
	}
}

// Hot-reload via Use + NotifyReload inside ui.DynamicOn(Version, ...) disposes
// old shortcuts cleanly, activates new single- and two-chord bindings, and
// never panics with madeOutside().
func TestDispatchHotReload(t *testing.T) {
	t.Cleanup(func() { Use(nil) })
	Use(nil)
	var (
		ctx       *ui.Context
		history   int
		openTable int
	)
	tt := newKeymapTester(t, func() {
		ctx = ui.Current()
		AttachWindow(ctx.Root())
		On(History, func() { history++ })
		On(OpenTable, func() { openTable++ })
	})
	tt.Frame()

	// Default: History is cmd-y, OpenTable is cmd-p.
	tt.Key(ui.Cmd, ui.KeyY)
	tt.Frame()
	if history != 1 {
		t.Fatalf("default cmd-y: history=%d, want 1", history)
	}

	// Rebind History to two-chord ctrl-g ctrl-h and OpenTable to alt-p,
	// removing cmd-y and cmd-p.
	overrides, errs := Parse([]byte(`[
		{"bindings": {
			"cmd-y": null,
			"ctrl-g ctrl-h": "workspace::QueryHistory",
			"cmd-p": null,
			"alt-p": "file_finder::Toggle"
		}}
	]`))
	if len(errs) > 0 {
		t.Fatalf("Parse errors: %v", errs)
	}
	Use(overrides)
	NotifyReload()
	tt.Frame()

	if !slices.Contains(Firsts(), Chord{ui.Ctrl, ui.KeyG}) {
		t.Fatalf("Firsts() missing ctrl-g: %v", Firsts())
	}

	// Old bindings must be disposed.
	tt.Key(ui.Cmd, ui.KeyY)
	tt.Key(ui.Cmd, ui.KeyP)
	tt.Frame()
	if history != 1 || openTable != 0 {
		t.Fatalf("old shortcuts still fired: history=%d openTable=%d", history, openTable)
	}

	// New single-chord binding works.
	tt.Key(ui.Alt, ui.KeyP)
	tt.Frame()
	if openTable != 1 {
		t.Fatalf("rebound alt-p: openTable=%d, want 1", openTable)
	}

	// New two-chord binding works.
	tt.Key(ui.Ctrl, ui.KeyG)
	tt.Frame()
	if got := PendingIn(ctx); got == "" {
		t.Fatal("rebound ctrl-g did not start pending")
	}
	tt.Key(ui.Ctrl, ui.KeyH)
	tt.Frame()
	if history != 2 || PendingIn(ctx) != "" {
		t.Fatalf("rebound ctrl-g ctrl-h: history=%d pending=%q", history, PendingIn(ctx))
	}
}

// Live scope resolution via FocusWithin(): an Editor override of cmd-p shadows
// Global OpenTable immediately while focus is in Editor, and yields back to
// OpenTable immediately when focus moves to Grid (zero 1-frame lag).
func TestDispatchShadowedLiveScope(t *testing.T) {
	t.Cleanup(func() { Use(nil) })
	overrides, errs := Parse([]byte(`[{"context": "Editor", "bindings": {"cmd-p": "editor::Format"}}]`))
	if len(errs) > 0 {
		t.Fatalf("Parse errors: %v", errs)
	}
	Use(overrides)

	var (
		editorEl   ui.Element
		gridEl     ui.Element
		openTable  int
		format     int
		gridCopy   int
		gridExport int
	)
	tt := newKeymapTester(t, func() {
		AttachWindow(ui.Current().Root())
		On(OpenTable, func() { openTable++ })

		editorEl = ui.Box().Label("EditorBox").Focusable().Style(s.Width(100), s.Height(40))
		ScopeElement(editorEl, Editor)
		On(Format, func() { format++ })

		gridEl = ui.Box().Label("GridBox").Focusable().Style(s.Width(100), s.Height(40))
		ScopeElement(gridEl, Grid)
		OnElement(gridEl, Copy, func() { gridCopy++ })
		OnElement(gridEl, Export, func() { gridExport++ })
	})
	tt.Frame()

	// Unfocused: Global OpenTable wins.
	tt.Key(ui.Cmd, ui.KeyP)
	tt.Frame()
	if openTable != 1 || format != 0 {
		t.Fatalf("unfocused cmd-p: openTable=%d format=%d, want 1, 0", openTable, format)
	}

	// Focus Editor: Editor Format wins immediately on the very next key.
	editorEl.Focus()
	tt.Key(ui.Cmd, ui.KeyP)
	tt.Frame()
	if format != 1 || openTable != 1 {
		t.Fatalf("editor cmd-p: format=%d openTable=%d, want 1, 1", format, openTable)
	}

	// Move focus to Grid: Global OpenTable wins immediately, and Grid Copy and
	// two-chord Export (cmd-k cmd-x) both work on the focused element.
	gridEl.Focus()
	tt.Key(ui.Cmd, ui.KeyP)
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Key(ui.Cmd, ui.KeyX)
	tt.Frame()
	if openTable != 2 || format != 1 || gridCopy != 1 || gridExport != 1 {
		t.Fatalf("grid keys: openTable=%d format=%d gridCopy=%d gridExport=%d, want 2, 1, 1, 1", openTable, format, gridCopy, gridExport)
	}

	// Move focus back to Editor: Grid OnElement Export must not fire without focus.
	editorEl.Focus()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Key(ui.Cmd, ui.KeyX)
	tt.Frame()
	if gridExport != 1 {
		t.Fatalf("grid Export fired while Editor had focus: gridExport=%d", gridExport)
	}
}

// OnLater skips the primary single-chord binding (owned by the macOS menu bar)
// while still firing secondary and two-chord bindings; OnArg passes the binding
// argument; standalone tests without AttachWindow still work via lazy fallback
// and clean up byCtx on Close.
func TestDispatchOnLaterOnArgAndCleanup(t *testing.T) {
	t.Cleanup(func() { Use(nil) })
	overrides, errs := Parse([]byte(`[{"bindings": {"alt-w": "pane::CloseActiveItem", "cmd-k w": "pane::CloseActiveItem"}}]`))
	if len(errs) > 0 {
		t.Fatalf("Parse errors: %v", errs)
	}
	Use(overrides)

	var (
		ctx       *ui.Context
		closed    int
		activated []int
	)
	ui.TakeTurn(t)
	tt := ui.NewTester(func() {
		ctx = ui.Current()
		// Deliberately no AttachWindow: verifies lazy fallback + cleanup.
		OnLater(CloseTab, func() { closed++ })
		OnArg(ActivateTab, func(n int) { activated = append(activated, n) })
	}, 400, 300)
	tt.Frame()

	// Primary cmd-w is skipped by OnLater.
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
	if closed != 0 {
		t.Fatalf("OnLater fired for primary cmd-w: closed=%d", closed)
	}

	// Secondary single-chord alt-w and two-chord cmd-k w both fire.
	tt.Key(ui.Alt, ui.KeyW)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Key(0, ui.KeyW)
	tt.Frame()
	if closed != 2 {
		t.Fatalf("OnLater secondary/sequence: closed=%d, want 2", closed)
	}

	// OnArg receives binding argument.
	tt.Key(ui.Cmd, ui.Key3)
	tt.Frame()
	if !slices.Equal(activated, []int{3}) {
		t.Fatalf("OnArg ActivateTab: got %v, want [3]", activated)
	}

	if got := tt.Untracked(); len(got) > 0 {
		t.Errorf("Untracked: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Errorf("OwnedWrites: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Errorf("StaticEffects: %v", got)
	}
	if got := tt.StoreWrites(); len(got) > 0 {
		t.Errorf("StoreWrites: %v", got)
	}
	if got := tt.DisposedMemos(); len(got) > 0 {
		t.Errorf("DisposedMemos: %v", got)
	}

	// Closing tester auto-removes ctx from byCtx via ui.OnCleanup.
	tt.Close()
	if lookupWindow(ctx) != nil {
		t.Fatal("byCtx retained window after tt.Close()")
	}
}
