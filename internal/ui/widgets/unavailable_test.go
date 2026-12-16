package widgets_test

import (
	"cmp"
	"regexp"
	"strings"
	"testing"
	"time"

	"dgopher/internal/testutil"
	"dgopher/internal/testutil/sourcetree"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// An unavailable button keeps the keyboard's focus, which shows why it is
// unavailable, and does nothing when clicked; once available, a click
// runs it.
func TestUnavailableShowsWhyToTheKeyboard(t *testing.T) {
	why := ui.NewSignal("Connect to a database first")
	ran := false
	tt := testutil.NewTester(t, func() {
		ui.Column().Style(s.Padding(10)).Children(func() {
			widgets.Unavailable(ui.Button("Run"), why).OnClick(func() {
				if why.Peek() == "" {
					ran = true
				}
			})
		})
	}, 400, 300)
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Advance(2 * time.Second)
	tt.Frame()
	if !tt.HasText(why.Peek()) {
		t.Fatalf("the focused button shows no reason: %q", tt.Texts())
	}
	if err := tt.Click("Run"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if ran {
		t.Fatal("an unavailable button ran")
	}
	why.Set("")
	tt.Frame()
	if err := tt.Click("Run"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !ran {
		t.Fatal("the available button did not run")
	}
}

// OnClick preserves a ToolButton's built-in tooltip once available, and
// OnClickTip swaps between the unavailable reason and an explicit fallback tip.
func TestUnavailableRestoresFallbackTooltip(t *testing.T) {
	why := ui.NewSignal("Busy")
	tt := testutil.NewTester(t, func() {
		ui.Row().Style(s.Padding(10), s.Gap(8)).Children(func() {
			widgets.OnClick(widgets.ToolButton(widgets.IconPlay, "Run", "Run the query"), why, func() {})
			widgets.OnClickTip(ui.Button("Save"), "Save changes", why, func() {})
		})
	}, 400, 300)
	tt.Frame()
	for _, want := range []struct {
		reason  string
		runTip  string
		saveTip string
	}{
		{"Busy", "Busy", "Busy"},
		{"", "Run the query", "Save changes"},
	} {
		why.Set(want.reason)
		tt.Frame()
		if info, _ := tt.AccessNamed("Run"); info.Description != want.runTip {
			t.Fatalf("reason=%q Run description=%q, want %q", want.reason, info.Description, want.runTip)
		}
		if info, _ := tt.AccessNamed("Save"); info.Description != want.saveTip {
			t.Fatalf("reason=%q Save description=%q, want %q", want.reason, info.Description, want.saveTip)
		}
	}
}

// A button that cannot be pressed says why: it is made unavailable with
// Unavailable, OnClick or OnConfirmUnless, which give it a reason as its
// tooltip and leave it to the keyboard's focus, not disabled, which
// tells the user nothing.
func TestUnavailableButtonsSayWhy(t *testing.T) {
	disabled := regexp.MustCompile(`Button\w*\(.*\.Disabled\(`)
	sourcetree.Lines(t, func(rel string, n int, line string) {
		if disabled.MatchString(line) {
			t.Errorf("%s:%d: a disabled button gives no reason: %s", rel, n, strings.TrimSpace(line))
		}
	})
}

// OnClick and When make a button unavailable in one line: the click is
// not reported while a reason holds, and the first reason that holds is
// the one shown.
func TestClickedIgnoresAnUnavailableButton(t *testing.T) {
	busy, empty, ran := ui.NewSignal(true), ui.NewSignal(true), 0
	tt := testutil.NewTester(t, func() {
		why := func() string {
			return cmp.Or(widgets.When(busy.Get(), "The copy is running"), widgets.When(empty.Get(), "Choose a table first"))
		}
		widgets.OnClick(ui.Button("Copy"), why, func() {
			ran++
		})
	}, 400, 300)
	tt.Frame()
	for _, step := range []struct {
		busy, empty bool
		want        int
	}{{true, true, 0}, {false, true, 0}, {false, false, 1}} {
		busy.Set(step.busy)
		empty.Set(step.empty)
		tt.Frame()
		if err := tt.Click("Copy"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if ran != step.want {
			t.Fatalf("busy %v, empty %v: ran %d times, want %d", step.busy, step.empty, ran, step.want)
		}
		info, _ := tt.AccessNamed("Copy")
		if info.Disabled != (step.busy || step.empty) || !info.Focusable {
			t.Errorf("busy %v, empty %v: disabled %v, focusable %v", step.busy, step.empty, info.Disabled, info.Focusable)
		}
	}
}

func TestMenuItemDisabledShowsTooltip(t *testing.T) {
	why := ui.NewSignal("The connection is read-only")
	chosen := false
	tt := testutil.NewTester(t, func() {
		c := ui.Current()
		c.SetMenuPresentation(ui.PopoverMenus)
		widgets.IconButton(widgets.IconMore, "More").Menu(func(m *ui.Menu) {
			widgets.MenuItem(m.Item("Delete"), why.Get()).OnClick(func() {
				chosen = true
			})
		})
	}, 400, 300)
	tt.Frame()
	if err := tt.Click("More"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	r, ok := tt.Find("Delete")
	if !ok {
		t.Fatalf("menu item not shown: %q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Advance(2 * time.Second)
	tt.Frame()
	if !tt.HasText(why.Peek()) {
		t.Fatalf("disabled menu item did not show tooltip %q: %q", why.Peek(), tt.Texts())
	}
	testutil.Snapshot(t, tt, "disabled-menu-tooltip-light")
	tt.SetDark(true)
	tt.Frame()
	testutil.Snapshot(t, tt, "disabled-menu-tooltip-dark")
	tt.SetDark(false)
	tt.Frame()
	tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Frame()
	if chosen {
		t.Fatal("disabled menu item triggered OnClick")
	}
	why.Set("")
	tt.Frame()
	if tt.HasText("Delete") {
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
	}
	if err := tt.Click("More"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !chosen {
		t.Fatal("enabled menu item did not trigger OnClick")
	}
}
