package hosttest

import (
	"testing"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Work still going on as a test ends is waited for, and what it posts is
// run, as the app runs it before it quits: left unrun, a session the work
// brought stayed open, and its file with it, past the end of the tests.
func TestFakeHostSettlesBackgroundWorkAtCleanup(t *testing.T) {
	ran := false
	t.Run("a test that ends with work going on", func(t *testing.T) {
		h := NewFakeHost(t)
		h.Background(func() func() {
			time.Sleep(100 * time.Millisecond)
			return func() { ran = true }
		})
	})
	if !ran {
		t.Error("the work's result, posted after the test ended, was never run")
	}
}

type focusTab struct {
	name    string
	h       *FakeHost
	target  host.FocusTarget
	focused int
	status  func() connection.Status
}

func (ft *focusTab) Title() string                { return ft.name }
func (ft *focusTab) Connection() *connection.Conn { return nil }
func (ft *focusTab) CloseReason() string          { return "" }
func (ft *focusTab) Close()                       {}
func (ft *focusTab) View() {
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill))
	host.AttachZoom(ft.h, root)
	root.Children(func() {
		ui.Text(ft.name)
		if ft.status != nil {
			ui.Text(func() string {
				if ft.status() == connection.StatusConnected {
					return "conn:connected"
				}
				return "conn:other"
			})
		}
		if ft.target != "" {
			host.OnFocusTarget(ft.h, ft.target, func() bool {
				ft.focused++
				return true
			})
		}
	})
}

func TestFakeHostViewContract(t *testing.T) {
	t.Parallel()
	h := NewFakeHost(t)

	// Pre-mount Post must flush via c.Post on mount without triggering OwnedWrites.
	preMount := ui.NewSignal(false)
	h.Post(func() { preMount.Set(true) })

	cn := h.AddConn(db.Config{ID: "pg", Name: "pg", Engine: db.Postgres})
	priorChanged := 0
	prevOnChange := cn.OnChange
	cn.OnChange = func() {
		priorChanged++
		if prevOnChange != nil {
			prevOnChange()
		}
	}

	// Synthetic connection with a pre-existing OnChange verifies TrackConn preserves it.
	synth := &connection.Conn{Config: db.Config{Name: "synth", Engine: db.Postgres}}
	synthPrior := 0
	synth.OnChange = func() { synthPrior++ }

	tab1 := &focusTab{name: "Tab One", h: h, target: host.FocusFilter, status: host.ConnStatus(h, synth)}
	tab2 := &focusTab{name: "Tab Two", h: h, target: host.FocusEditor}
	h.AddTab(tab1)

	tt := testutil.NewTester(t, h.View, 600, 400)
	tt.Frame()

	if !preMount.Peek() {
		t.Fatal("pre-mount Post did not flush on mount")
	}
	if !tt.HasText("Tab One") {
		t.Fatalf("active tab not rendered: %q", tt.Texts())
	}

	// Now() tracks the tester's virtual clock while mounted.
	t0 := h.Now()
	tt.Advance(2 * time.Second)
	if dt := h.Now().Sub(t0); dt < 2*time.Second {
		t.Fatalf("Now() did not advance with tester clock: delta=%v", dt)
	}

	// Background Post wakes the mounted tester via c.Post.
	bgDone := ui.NewSignal(false)
	h.Background(func() func() {
		return func() { bgDone.Set(true) }
	})
	testutil.WaitFor(t, tt, "background post", bgDone.Peek)

	// TrackConn updates reactively and preserves prior OnChange.
	synth.Status = connection.StatusConnected
	synth.Changed()
	tt.Frame()
	if synthPrior != 1 || !tt.HasText("conn:connected") {
		t.Fatalf("TrackConn: synthPrior=%d texts=%q", synthPrior, tt.Texts())
	}
	cn.Changed()
	if priorChanged != 1 {
		t.Fatalf("cn prior OnChange not preserved: %d", priorChanged)
	}

	// RequestFocus consumed immediately by mounted tab.
	h.RequestFocus(host.FocusFilter)
	if tab1.focused != 1 || h.focusWant.Peek().Seq != 0 {
		t.Fatalf("mounted RequestFocus: focused=%d req=%+v", tab1.focused, h.focusWant.Peek())
	}

	// Unconsumed RequestFocus drops after one frame turn.
	h.RequestFocus(host.FocusResults)
	if h.focusWant.Peek().Target != host.FocusResults {
		t.Fatalf("expected pending FocusResults, got %+v", h.focusWant.Peek())
	}
	tt.Frame()
	if h.focusWant.Peek().Seq != 0 {
		t.Fatalf("unconsumed RequestFocus did not drop after one frame: %+v", h.focusWant.Peek())
	}

	// RequestFocus + mounting a new tab consumes focus on mount.
	h.RequestFocus(host.FocusEditor)
	h.AddTab(tab2)
	tt.Frame()
	if tab2.focused != 1 || !tt.HasText("Tab Two") || h.focusWant.Peek().Seq != 0 {
		t.Fatalf("new-tab RequestFocus: focused=%d req=%+v texts=%q", tab2.focused, h.focusWant.Peek(), tt.Texts())
	}

	// ZoomPinch and ZoomScroll accumulate Zoomed.
	tt.Pinch(ui.Point{X: 100, Y: 100}, 1.2)
	tt.SendScroll(ui.Point{X: 100, Y: 100}, ui.ScrollEvent{DY: -50, Mods: ui.Cmd, Precise: true})
	if h.Zoomed != 2 {
		t.Fatalf("Zoomed = %d, want 2", h.Zoomed)
	}

	// AskConfirm mounts ConfirmView and Cancel clears h.Confirm and runs OnCancel.
	cancelled := false
	r := h.AskConfirm(cn, safety.Verdict{Reasons: []string{"test reason"}}, "Confirm?", "Run", "SELECT 1", nil)
	r.OnCancel = func() { cancelled = true }
	tt.Frame()
	if !tt.HasText("Confirm?") {
		t.Fatalf("confirm dialog not shown: %q", tt.Texts())
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !cancelled || h.Confirm != nil {
		t.Fatalf("after Cancel: cancelled=%v confirm=%v", cancelled, h.Confirm)
	}
}
