package keymap

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestElementKeyHookNoStackingAndScopeCleanup(t *testing.T) {
	t.Cleanup(func() {
		Use(nil)
		NotifyReload()
	})
	Use(nil)

	var (
		ctx             *ui.Context
		elBox           ui.Element
		scopeBox        ui.Element
		interceptBox    ui.Element
		ephemeralEl     ui.Element
		showEl          = ui.NewSignal(true)
		showScope       = ui.NewSignal(true)
		showIntercept   = ui.NewSignal(true)
		showEphemeral   = ui.NewSignal(true)
		ephemeralBatch  = ui.NewSignal(0)
		allowCopy       = ui.NewSignal(true)
		allowFormat     = ui.NewSignal(true)
		copyWhenChecks  int
		copyFired       int
		formatWhenCheck int
		formatFired     int
		scopeFallback   int
		widgetRight     int
		splitRight      int
		multiScopeBox   ui.Element
		showInnerScope  = ui.NewSignal(true)
		editorRun       int
		notebookRun     int
	)

	// Bind alt-f to Format in Editor, and bind alt-r to both Editor (Explain)
	// and Notebook (RunCell) to test LIFO precedence when two scopes share one
	// element.
	overrides, errs := Parse([]byte(`[
		{"context": "Editor", "bindings": {"alt-f": "editor::Format", "alt-r": "editor::Explain"}},
		{"context": "Notebook", "bindings": {"alt-r": "notebook::RunCell"}}
	]`))
	if len(errs) > 0 {
		t.Fatalf("Parse errors: %v", errs)
	}
	Use(overrides)

	tt := newKeymapTester(t, func() {
		ctx = ui.Current()
		AttachWindow(ctx.Root())
		On(SplitRight, func() { splitRight++ })

		// 1. Persistent element with OnElementWhen toggled inside ui.Show.
		elBox = ui.Box().Label("ElBox").Focusable().Style(s.Width(60), s.Height(24))
		ui.Show(showEl.Get, func() {
			OnElementWhen(elBox, Copy, func() bool {
				copyWhenChecks++
				return allowCopy.Peek()
			}, func() {
				copyFired++
			})
		})

		// 2. Persistent element with ScopeElement toggled inside ui.Show.
		// Base OnKey catches alt-f when ScopeElement is unmounted.
		scopeBox = ui.Box().Label("ScopeBox").Focusable().Style(s.Width(60), s.Height(24)).
			OnKey(func(k ui.KeyEvent) bool {
				if k.Mods == ui.Alt && k.Key == ui.KeyF {
					scopeFallback++
					return true
				}
				return false
			})
		OnWhen(Format, func() bool {
			formatWhenCheck++
			return allowFormat.Peek()
		}, func() {
			formatFired++
		})
		ui.Show(showScope.Get, func() {
			ScopeElement(scopeBox, Editor)
		})

		// 3. Persistent element with InterceptPending toggled inside ui.Show.
		interceptBox = ui.Box().Label("InterceptBox").Focusable().Style(s.Width(60), s.Height(24)).
			OnKey(func(k ui.KeyEvent) bool {
				if k.Mods == 0 && k.Key == ui.KeyRight {
					widgetRight++
					return true
				}
				return false
			})
		ui.Show(showIntercept.Get, func() {
			InterceptPending(interceptBox)
		})

		// 4. Ephemeral element destroyed on hide to verify !el.Valid() pruning
		// (when hooks live inside el.Children, retire marks !el.Valid() before
		// disposing el's owner).
		ui.Show(showEphemeral.Get, func() {
			ephemeralEl = ui.Box().Label("Ephemeral").Focusable().Style(s.Width(40), s.Height(20))
			ephemeralEl.Children(func() {
				ScopeElement(ephemeralEl, Grid)
				InterceptPending(ephemeralEl)
				OnElement(ephemeralEl, Copy, func() {})
			})
		})

		// 4b. Ephemeral sibling batch to verify lazy >64 sweep in ensureElementHook
		// (when hooks are siblings inside DynamicOn, OnCleanup runs before clearGroup).
		ui.DynamicOn(ephemeralBatch.Get, func(n int) {
			for range n {
				b := ui.Box().Style(s.Width(10), s.Height(10))
				InterceptPending(b)
			}
		})

		// 5. Two scopes on the same element: outer Editor + toggleable inner Notebook.
		multiScopeBox = ui.Box().Label("MultiScope").Focusable().Style(s.Width(60), s.Height(24))
		ScopeElement(multiScopeBox, Editor)
		On(Explain, func() { editorRun++ })
		ui.Show(showInnerScope.Get, func() {
			ScopeElement(multiScopeBox, Notebook)
			On(RunCell, func() { notebookRun++ })
		})
	})
	tt.Frame()

	// Toggle all three persistent-element mounts 5 times (ending mounted).
	for range 5 {
		showEl.Set(false)
		showScope.Set(false)
		showIntercept.Set(false)
		tt.Frame()
		showEl.Set(true)
		showScope.Set(true)
		showIntercept.Set(true)
		tt.Frame()
	}

	// --- OnElementWhen: no stacking when mounted, inert when unmounted ---
	elBox.Focus()
	allowCopy.Set(false)
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if copyWhenChecks != 1 || copyFired != 0 {
		t.Fatalf("after 5 toggles (when=false): copyWhenChecks=%d copyFired=%d, want 1, 0", copyWhenChecks, copyFired)
	}
	allowCopy.Set(true)
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if copyWhenChecks != 2 || copyFired != 1 {
		t.Fatalf("after 5 toggles (when=true): copyWhenChecks=%d copyFired=%d, want 2, 1", copyWhenChecks, copyFired)
	}

	showEl.Set(false)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if copyWhenChecks != 2 || copyFired != 1 {
		t.Fatalf("while hidden: copyWhenChecks=%d copyFired=%d, want 2, 1", copyWhenChecks, copyFired)
	}

	// --- ScopeElement: no stacking when mounted, zero ghost firing when unmounted ---
	scopeBox.Focus()
	allowFormat.Set(false)
	tt.Key(ui.Alt, ui.KeyF)
	tt.Frame()
	if formatWhenCheck != 1 || formatFired != 0 {
		t.Fatalf("scope after 5 toggles (when=false): formatWhenCheck=%d formatFired=%d, want 1, 0", formatWhenCheck, formatFired)
	}
	allowFormat.Set(true)
	tt.Key(ui.Alt, ui.KeyF)
	tt.Frame()
	if formatFired != 1 || scopeFallback != 1 {
		// scopeFallback was 1 from the when=false keystroke above; must remain 1.
		t.Fatalf("scope after 5 toggles (when=true): formatFired=%d scopeFallback=%d, want 1, 1", formatFired, scopeFallback)
	}

	// Hide ScopeElement: must NOT ghost-fire Format; scopeBox's own OnKey catches alt-f.
	showScope.Set(false)
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyF)
	tt.Frame()
	if formatFired != 1 || scopeFallback != 2 {
		t.Fatalf("scope while hidden (ghost firing check): formatFired=%d scopeFallback=%d, want 1, 2", formatFired, scopeFallback)
	}

	// --- InterceptPending: no stacking when mounted, inert when unmounted ---
	interceptBox.Focus()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if splitRight != 1 || widgetRight != 0 {
		t.Fatalf("intercept after 5 toggles (mounted): splitRight=%d widgetRight=%d, want 1, 0", splitRight, widgetRight)
	}

	showIntercept.Set(false)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if splitRight != 1 || widgetRight != 1 {
		t.Fatalf("intercept while hidden: splitRight=%d widgetRight=%d, want 1, 1", splitRight, widgetRight)
	}
	// Clear pending cmd-k left over since interceptBox consumed Right.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// --- Ephemeral element pruned from elState when destroyed ---
	w := lookupWindow(ctx)
	if w == nil {
		t.Fatal("window not found")
	}
	if _, ok := w.elState[ephemeralEl]; !ok {
		t.Fatal("ephemeralEl missing from elState while mounted")
	}
	showEphemeral.Set(false)
	tt.Frame()
	if ephemeralEl.Valid() {
		t.Fatal("ephemeralEl still valid after hide")
	}
	if st := w.elState[ephemeralEl]; st != nil {
		if st.intercepts != 0 || st.handlers != 0 {
			t.Fatalf("ephemeralEl retained active mounts after hide: %+v", st)
		}
		for sc, n := range st.scopes {
			if n != 0 {
				t.Fatalf("ephemeralEl retained active scope %v=%d after hide: %+v", sc, n, st)
			}
		}
	}

	// --- Lazy sweep prunes retired elements once len(w.elState) exceeds sweepAt ---
	// Mount 50 elements (staying under initial sweepAt=64 with persistent boxes),
	// retire them all, then mount 15 more to cross 64 and trigger pruning.
	ephemeralBatch.Set(50)
	tt.Frame()
	if len(w.elState) < 50 {
		t.Fatalf("expected >=50 elState entries, got %d", len(w.elState))
	}
	ephemeralBatch.Set(0)
	tt.Frame()
	ephemeralBatch.Set(15)
	tt.Frame()
	if _, ok := w.elState[ephemeralEl]; ok {
		t.Fatal("destroyed ephemeralEl was not pruned by lazy sweep")
	}
	if len(w.elState) > 25 {
		t.Fatalf("lazy sweep did not prune retired entries: len(elState)=%d", len(w.elState))
	}

	// --- Persistent elements remain hooked in elState with zero active mounts ---
	if st := w.elState[elBox]; st == nil || !st.handlerHooked || st.handlers != 0 {
		t.Fatalf("elBox state while hidden = %+v", st)
	}
	if st := w.elState[scopeBox]; st == nil || st.scopes == nil || st.scopes[Editor] != 0 {
		t.Fatalf("scopeBox state while hidden = %+v", st)
	}
	if st := w.elState[interceptBox]; st == nil || !st.interceptHooked || st.intercepts != 0 {
		t.Fatalf("interceptBox state while hidden = %+v", st)
	}

	// --- Multi-scope LIFO on one element: inner Notebook shadows Editor, cleanup restores Editor ---
	multiScopeBox.Focus()
	tt.Key(ui.Alt, ui.KeyR)
	tt.Frame()
	if notebookRun != 1 || editorRun != 0 {
		t.Fatalf("multi-scope with inner active: notebookRun=%d editorRun=%d, want 1, 0", notebookRun, editorRun)
	}
	showInnerScope.Set(false)
	tt.Frame()
	tt.Key(ui.Alt, ui.KeyR)
	tt.Frame()
	if notebookRun != 1 || editorRun != 1 {
		t.Fatalf("multi-scope after inner unmounted: notebookRun=%d editorRun=%d, want 1, 1", notebookRun, editorRun)
	}
}

// TestElementHookLIFOAndInterceptOrder verifies two ordering invariants:
// (1) OnElement registered after a custom el.OnKey still runs before it even
// when ScopeElement ran earlier (matching gridkeys.go's ScopeElement ->
// rows.OnKey(Escape) -> OnElement order), and (2) calling InterceptPending
// before OnElement still lets a pending two-chord sequence preempt single-chord
// element bindings.
func TestElementHookLIFOAndInterceptOrder(t *testing.T) {
	t.Cleanup(func() {
		Use(nil)
		NotifyReload()
	})
	Use(nil)

	var ctx *ui.Context
	var gridBox, preBox ui.Element
	var customEsc, onElHits, secondHits int

	tt := newKeymapTester(t, func() {
		ctx = ui.Current()
		AttachWindow(ctx.Root())
		ui.Column().Style(s.Grow(1)).Children(func() {
			gridBox = ui.Box().Style(s.Width(40), s.Height(20)).Focusable()
			ScopeElement(gridBox, Grid)
			InterceptPending(gridBox)
			gridBox.OnKey(func(k ui.KeyEvent) bool {
				if k.Key == ui.KeyEscape {
					customEsc++
					return true
				}
				return false
			})
			OnElement(gridBox, Copy, func() { onElHits++ })

			preBox = ui.Box().Style(s.Width(40), s.Height(20)).Focusable()
			InterceptPending(preBox)
			OnElement(preBox, Run, func() { onElHits++ })
			On(FocusNavigator, func() { secondHits++ })
		})
	})
	tt.Frame()

	// Cmd+K then Esc on gridBox must cancel pending chord, NOT trigger customEsc.
	gridBox.Focus()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if PendingIn(ctx) == "" {
		t.Fatal("expected pending Cmd+K chord")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if customEsc != 0 {
		t.Fatalf("pending Escape leaked to custom el.OnKey: customEsc=%d", customEsc)
	}
	if PendingIn(ctx) != "" {
		t.Fatalf("expected pending chord cleared on Escape, got %q", PendingIn(ctx))
	}

	// InterceptPending registered before OnElement still preempts with Cmd+K Cmd+0.
	preBox.Focus()
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	if secondHits != 1 {
		t.Fatalf("FocusNavigator second chord hits = %d, want 1", secondHits)
	}

	// Narrower scope mounted after OnElement (Notebook cell over Editor) prepends
	// ahead of the element handler when overridden in the narrower scope.
	overrides, errs := Parse([]byte(`[{"context": "Notebook", "bindings": {"cmd-f": "notebook::RunCell"}}]`))
	if len(errs) > 0 {
		t.Fatalf("Parse errors: %v", errs)
	}
	Use(overrides)
	var nbBox ui.Element
	var findHits, cellHits int
	tt2 := newKeymapTester(t, func() {
		c := ui.Current()
		AttachWindow(c.Root())
		nbBox = ui.Box().Style(s.Width(40), s.Height(20)).Focusable()
		ScopeElement(nbBox, Editor)
		OnElement(nbBox, Find, func() { findHits++ })
		ScopeElement(nbBox, Notebook)
		On(RunCell, func() { cellHits++ })
	})
	tt2.Frame()
	nbBox.Focus()
	tt2.Key(ui.Cmd, ui.KeyF)
	tt2.Frame()
	if cellHits != 1 || findHits != 0 {
		t.Fatalf("narrower Notebook scope after OnElement: cellHits=%d findHits=%d, want 1, 0", cellHits, findHits)
	}
}

func TestKeymapHintFnReactive(t *testing.T) {
	t.Cleanup(func() {
		Use(nil)
		NotifyReload()
	})
	Use(nil)

	title := ui.NewSignal("Format SQL")
	tt := newKeymapTester(t, func() {
		ui.Column().Children(func() {
			ui.Text(HintFn("Format", Format))
			ui.Text(FirstFn(Format))
			ui.Text(HintDynamic(title.Get, Format))
		})
	})
	tt.Frame()

	defaultKey := First(Format)
	if defaultKey == "" {
		t.Fatal("expected default binding for Format")
	}
	if !tt.HasText("Format ("+defaultKey+")") || !tt.HasText(defaultKey) || !tt.HasText("Format SQL ("+defaultKey+")") {
		t.Fatalf("initial texts = %q, want default key %q", tt.Texts(), defaultKey)
	}

	// Dynamic text updates without reloading keymap.
	title.Set("Pretty Print")
	tt.Frame()
	if !tt.HasText("Pretty Print (" + defaultKey + ")") {
		t.Fatalf("after dynamic title change: texts = %q", tt.Texts())
	}

	// Keymap rebind updates HintFn, FirstFn, and HintDynamic reactively.
	newKS := Of(ui.Alt|ui.Shift, ui.KeyF)
	SetBindings(Format, []Binding{{Keys: newKS}})
	NotifyReload()
	tt.Frame()
	wantKey := newKS.Label()
	if !tt.HasText("Format ("+wantKey+")") || !tt.HasText(wantKey) || !tt.HasText("Pretty Print ("+wantKey+")") {
		t.Fatalf("after rebind: texts = %q, want key %q", tt.Texts(), wantKey)
	}

	// Unbinding Format removes the parenthetical key suffix and empties FirstFn.
	SetBindings(Format, nil)
	NotifyReload()
	tt.Frame()
	if !tt.HasText("Format") || tt.HasText("Format ("+wantKey+")") || !tt.HasText("Pretty Print") {
		t.Fatalf("after unbind: texts = %q", tt.Texts())
	}
}

func TestModalZoomShortcuts(t *testing.T) {
	t.Cleanup(func() {
		Use(nil)
		NotifyReload()
	})
	Use(nil)
	NotifyReload()

	var (
		open        = ui.NewSignal(true)
		recording   = ui.NewSignal(false)
		zoomIn      int
		zoomOut     int
		zoomReset   int
		sidebarHits int
		recordedKey int
		normalBtn   ui.Element
		recorderBox ui.Element
	)

	tt := newKeymapTester(t, func() {
		c := ui.Current()
		AttachWindow(c.Root())
		On(ZoomIn, func() { zoomIn++ })
		On(ZoomOut, func() { zoomOut++ })
		On(ZoomReset, func() { zoomReset++ })
		On(ToggleSidebar, func() { sidebarHits++ })

		ui.DialogBase(open, func(_, panel ui.Element) {
			ScopeElement(panel, Dialog)
			ui.Column().Children(func() {
				normalBtn = ui.Button("OK")
				recorderBox = ui.Box().Label("Shortcut recorder").Focusable().Style(s.Width(80), s.Height(24)).OnKey(func(k ui.KeyEvent) bool {
					if recording.Peek() && k.Mods == ui.Cmd && k.Key == ui.Key0 {
						recordedKey++
						return true
					}
					return false
				})
			})
		})
	})
	tt.Frame()

	// All zoom shortcuts work while a modal Dialog scope is open.
	normalBtn.Focus()
	tt.Key(ui.Cmd, ui.KeyEqual)
	tt.Key(ui.Cmd|ui.Shift, ui.KeyEqual)
	tt.Key(ui.Cmd, ui.KeyMinus)
	tt.Key(ui.Cmd, ui.Key0)
	tt.Key(ui.Cmd, ui.KeyB) // non-ModalSafe global command must remain blocked by modal
	tt.Frame()
	if zoomIn != 2 || zoomOut != 1 || zoomReset != 1 || sidebarHits != 0 {
		t.Fatalf("modal shortcuts: zoomIn=%d zoomOut=%d zoomReset=%d sidebar=%d, want 2, 1, 1, 0",
			zoomIn, zoomOut, zoomReset, sidebarHits)
	}

	// A focused OnKey handler (like ShortcutRecorder) still runs BEFORE OverlayShortcut.
	recording.Set(true)
	recorderBox.Focus()
	tt.Key(ui.Cmd, ui.Key0)
	tt.Frame()
	if recordedKey != 1 || zoomReset != 1 {
		t.Fatalf("ShortcutRecorder precedence: recordedKey=%d zoomReset=%d, want 1, 1", recordedKey, zoomReset)
	}
	recording.Set(false)

	// Rebinding ZoomReset updates modal OverlayShortcuts reactively via DynamicOn(Version).
	SetBindings(ZoomReset, []Binding{{Keys: Of(ui.Cmd|ui.Alt, ui.Key0)}})
	NotifyReload()
	tt.Frame()
	normalBtn.Focus()
	tt.Key(ui.Cmd, ui.Key0)
	tt.Key(ui.Cmd|ui.Alt, ui.Key0)
	tt.Frame()
	if zoomReset != 2 {
		t.Fatalf("after hot-reload rebind: zoomReset=%d, want 2", zoomReset)
	}

	// OnLater (macOS native menu bar dedup) still skips Primary binding inside modal,
	// while firing secondary binding (Cmd+Shift+=).
	Use(nil)
	NotifyReload()
	var laterIn, laterReset int
	open2 := ui.NewSignal(true)
	var btn2 ui.Element
	tt2 := newKeymapTester(t, func() {
		c := ui.Current()
		AttachWindow(c.Root())
		OnLater(ZoomIn, func() { laterIn++ })
		OnLater(ZoomReset, func() { laterReset++ })
		ui.DialogBase(open2, func(_, panel ui.Element) {
			ScopeElement(panel, Dialog)
			btn2 = ui.Button("OK")
		})
	})
	tt2.Frame()
	btn2.Focus()
	tt2.Key(ui.Cmd, ui.KeyEqual)          // primary -> skipped by OnLater
	tt2.Key(ui.Cmd|ui.Shift, ui.KeyEqual) // secondary -> fires OnLater
	tt2.Key(ui.Cmd, ui.Key0)              // primary -> skipped by OnLater
	tt2.Frame()
	if laterIn != 1 || laterReset != 0 {
		t.Fatalf("OnLater dedup in modal: laterIn=%d laterReset=%d, want 1, 0", laterIn, laterReset)
	}
}
