package widgets_test

import (
	"math"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestScaledFontFollowsTextScale(t *testing.T) {
	var th *ui.Theme
	tt := testutil.NewTester(t, func() {
		c := ui.Current()
		widgets.WatchTheme(nil)
		ui.Effect(func() { th = c.Theme() })
		ui.Column().Style(s.Gap(8)).Children(func() {
			ui.Text("small-copy").Style(widgets.FontSize(widgets.TextSmall))
			widgets.EngineBadge(db.Postgres, true)
		})
	}, 400, 200)

	tt.Frame()
	if got := widgets.FontIn(th, widgets.TextSmall); got != 12 {
		t.Fatalf("1x FontIn(TextSmall) = %v, want 12", got)
	}
	if got := widgets.ScaleDIP(th, 14); got != 14 {
		t.Fatalf("1x ScaleDIP(14) = %v, want 14", got)
	}
	r1, ok := tt.Find("small-copy")
	if !ok {
		t.Fatalf("small-copy not found: %q", tt.Texts())
	}
	badge1, ok := tt.AccessNamed(db.Postgres.Label())
	if !ok {
		t.Fatalf("engine badge not found")
	}

	tt.SetPreferences(ui.Preferences{TextScale: 1.5})
	tt.Frame()
	if got := widgets.FontIn(th, widgets.TextSmall); math.Abs(float64(got-18)) > 1e-3 {
		t.Fatalf("1.5x FontIn(TextSmall) = %v, want 18", got)
	}
	if got := widgets.ScaleDIP(th, 14); math.Abs(float64(got-21)) > 1e-3 {
		t.Fatalf("1.5x ScaleDIP(14) = %v, want 21", got)
	}
	r15, _ := tt.Find("small-copy")
	if r15.H <= r1.H {
		t.Fatalf("FontSize(TextSmall) did not grow at 1.5x: 1x=%v 1.5x=%v", r1.H, r15.H)
	}
	badge15, _ := tt.AccessNamed(db.Postgres.Label())
	if badge15.Bounds.W != badge1.Bounds.W || badge15.Bounds.H != badge1.Bounds.H {
		t.Fatalf("EngineBadge box changed at 1.5x: 1x=%+v 1.5x=%+v", badge1.Bounds, badge15.Bounds)
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}

func TestMorphToolButton(t *testing.T) {
	mode := ui.NewSignal(0) // 0=idle, 1=busy/unavailable, 2=running+clock, 3=neutral
	var startedAt time.Time
	clicks := 0
	evals := 0

	tt := testutil.NewTester(t, func() {
		c := ui.Current()
		widgets.ApplyTheme("")
		ui.Row().Children(func() {
			widgets.MorphToolButton("run", func() widgets.MorphToolState {
				evals++
				switch mode.Get() {
				case 1:
					return widgets.MorphToolState{
						Icon:  widgets.IconPlay,
						Label: "Run",
						Tip:   "Run query",
						Why:   "Sizing files",
						Tint:  s.Palette.Success,
						Busy:  true,
					}
				case 2:
					if startedAt.IsZero() {
						startedAt = c.Now()
					}
					return widgets.MorphToolState{
						Icon:  widgets.IconStop,
						Label: "Stop",
						Tip:   "Stop query",
						Tint:  s.Palette.Danger,
						Since: startedAt,
					}
				case 3:
					return widgets.MorphToolState{
						Icon:  widgets.IconPencil,
						Label: "Edit",
						Tip:   "Edit dashboard",
					}
				default:
					return widgets.MorphToolState{
						Icon:  widgets.IconPlay,
						Label: "Run",
						Tip:   "Run query",
						Tint:  s.Palette.Success,
					}
				}
			}, func() { clicks++ })
		})
	}, 400, 120)

	tt.Frame()
	if evals != 1 {
		t.Fatalf("memoized state evaluated %d times on initial mount, want 1", evals)
	}
	info, ok := tt.AccessNamed("Run")
	if !ok || info.Description != "Run query" || info.Disabled || info.Busy {
		t.Fatalf("idle state access = (%+v, %v)", info, ok)
	}
	if err := tt.Click("Run"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if clicks != 1 {
		t.Fatalf("idle clicks = %d, want 1", clicks)
	}

	// Busy + unavailable blocks clicks and overrides tooltip.
	mode.Set(1)
	tt.Frame()
	info, ok = tt.AccessNamed("Run")
	if !ok || !info.Busy || !info.Disabled || info.Description != "Sizing files" {
		t.Fatalf("busy state access = (%+v, %v)", info, ok)
	}
	if err := tt.Click("Run"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if clicks != 1 {
		t.Fatalf("unavailable click should be ignored: clicks = %d, want 1", clicks)
	}

	// Running with elapsed clock: clock ticks without leaking into accessible Label.
	mode.Set(2)
	tt.Frame()
	info, ok = tt.AccessNamed("Stop")
	if !ok || info.Disabled || info.Busy || info.Description != "Stop query" {
		t.Fatalf("running state access = (%+v, %v)", info, ok)
	}
	if !tt.HasExactText("0:00") {
		t.Fatalf("expected 0:00 clock text, got %q", tt.Texts())
	}
	tt.Advance(2 * time.Second)
	tt.Frame()
	if !tt.HasExactText("0:02") {
		t.Fatalf("expected 0:02 after 2s, got %q", tt.Texts())
	}
	if info, ok := tt.AccessNamed("Stop"); !ok || info.Name != "Stop" {
		t.Fatalf("accessible name changed with clock: (%+v, %v)", info, ok)
	}
	if err := tt.Click("Stop"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if clicks != 2 {
		t.Fatalf("running click count = %d, want 2", clicks)
	}

	// Neutral untinted state clears clock cleanly.
	mode.Set(3)
	tt.Frame()
	if tt.HasExactText("0:02") {
		t.Fatalf("clock stayed visible after Since cleared: %q", tt.Texts())
	}
	if info, ok := tt.AccessNamed("Edit"); !ok || info.Description != "Edit dashboard" {
		t.Fatalf("neutral state access = (%+v, %v)", info, ok)
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}

func TestSearchBoxSearchField(t *testing.T) {
	query := ui.NewSignal("")
	fixedQuery := ui.NewSignal("")
	sel := ui.NewSignal(0)
	submitted := 0
	escBubbled := 0

	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(8)).OnKey(func(ev ui.KeyEvent) bool {
			if ev.Key == ui.KeyEscape {
				escBubbled++
				return true
			}
			return false
		}).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				in := widgets.SearchBox(query, "Filter items", 0)
				in.AutoFocus()
				widgets.ListKeys(in, sel, func() int { return 3 }, nil, 0, func() { submitted++ })
			})
			ui.Row().Children(func() {
				widgets.SearchBox(fixedQuery, "Find", 180)
			})
		})
	}, 400, 160)

	tt.Frame()
	info, ok := tt.AccessNamed("Filter items")
	if !ok || !info.Search || info.Placeholder != "Filter items" {
		t.Fatalf("SearchBox access = (%+v, %v), want Search=true Placeholder=Filter items", info, ok)
	}
	if info.Bounds.W < 300 {
		t.Fatalf("growing SearchBox width = %v, want >= 300", info.Bounds.W)
	}
	fixedInfo, ok := tt.AccessNamed("Find")
	if !ok || !fixedInfo.Search || math.Abs(float64(fixedInfo.Bounds.W-180)) > 1 {
		t.Fatalf("fixed SearchBox access = (%+v, %v), want Search=true W=180", fixedInfo, ok)
	}

	// Typing updates query, ListKeys moves sel and submits, Escape clears query.
	tt.Type("orders")
	tt.Frame()
	if query.Peek() != "orders" {
		t.Fatalf("query after typing = %q, want orders", query.Peek())
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if sel.Peek() != 1 || submitted != 1 {
		t.Fatalf("ListKeys sel=%d submitted=%d, want 1 and 1", sel.Peek(), submitted)
	}

	// Escape clears non-empty search field without bubbling.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if query.Peek() != "" || escBubbled != 0 {
		t.Fatalf("after first Escape: query=%q escBubbled=%d, want empty and 0", query.Peek(), escBubbled)
	}

	// Second Escape on empty field bubbles to parent container.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if escBubbled != 1 {
		t.Fatalf("second Escape on empty field did not bubble: escBubbled=%d", escBubbled)
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}

func TestEnvModalReactive(t *testing.T) {
	open := ui.NewSignal(true)
	cfg := ui.NewSignal[*db.Config](nil)
	mounts := 0

	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		widgets.EnvModal(open, cfg.Get, widgets.DialogSmall, func() {
			mounts++
			ui.Text("Dialog body content")
		})
	}, 700, 400)

	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if !tt.HasExactText("Dialog body content") {
		t.Fatalf("modal content missing: %q", tt.Texts())
	}
	if tt.HasText("Staging") || tt.HasText("Production") || tt.HasText("read-only") {
		t.Fatalf("nil cfg should hide EnvBand: %q", tt.Texts())
	}

	cfg.Set(&db.Config{Name: "staging-db", Env: db.Staging})
	tt.Frame()
	if !tt.HasExactText("staging-db · Staging") || tt.HasExactText("read-only") {
		t.Fatalf("staging band texts = %q", tt.Texts())
	}

	cfg.Set(&db.Config{Name: "prod-db", Env: db.Production, ReadOnly: true})
	tt.Frame()
	if !tt.HasExactText("prod-db · Production") || !tt.HasExactText("read-only") {
		t.Fatalf("prod read-only band texts = %q", tt.Texts())
	}

	cfg.Set(nil)
	tt.Frame()
	if tt.HasText("prod-db") || tt.HasExactText("read-only") {
		t.Fatalf("nil reset did not hide EnvBand: %q", tt.Texts())
	}
	if !tt.HasExactText("Dialog body content") || mounts != 1 {
		t.Fatalf("modal body remounted or missing: mounts=%d texts=%q", mounts, tt.Texts())
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}
