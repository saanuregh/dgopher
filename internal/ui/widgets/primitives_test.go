package widgets_test

import (
	"math"
	"testing"
	"time"

	"dgopher/internal/connection"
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

func TestConnBadgeNotchTransparentOnArbitraryBackground(t *testing.T) {
	bg := s.Hex("#3a4b5c")
	cn := &connection.Conn{
		Config: db.Config{ID: "c1", Name: "prod", Engine: db.Postgres, Env: db.Staging},
		Status: connection.StatusConnected,
	}
	var badgeEl ui.Element

	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(bg), s.Padding(12), s.Gap(12), s.Align(s.Center)).Children(func() {
			badgeEl = widgets.ConnBadge(cn, nil)
			widgets.StorageBadge("S3", "S3 storage", db.Production)
		})
	}, 160, 60)
	tt.SetDark(true)
	tt.Frame()

	b := badgeEl.Bounds()
	img := tt.Image()
	// Ring sample sits on the diagonal between badge top-left and dot center (21, 15):
	// at offset (18, 12) from badge top-left, distance to dot center (21, 15) is sqrt(18) ~= 4.24 DIPs,
	// which is outside the 3.5-DIP dot and inside the 4.4-DIP transparent notch cutout.
	// It is also inside the 20×15 engine badge (0..20, 1..16), so without a transparent mask it
	// would show either the engine blue or a dark cutout smudge instead of bg (#3a4b5c).
	ringX, ringY := int(math.Round(float64(b.X+18))), int(math.Round(float64(b.Y+12)))
	ringPx := img.RGBAAt(ringX, ringY)
	absDiff := func(a, c uint8) int {
		if a > c {
			return int(a - c)
		}
		return int(c - a)
	}
	if absDiff(ringPx.R, bg.R) > 12 || absDiff(ringPx.G, bg.G) > 12 || absDiff(ringPx.B, bg.B) > 12 {
		t.Fatalf("ConnBadge notch pixel at (%d,%d) = RGB(%d,%d,%d), want arbitrary background RGB(%d,%d,%d)",
			ringX, ringY, ringPx.R, ringPx.G, ringPx.B, bg.R, bg.G, bg.B)
	}
	// Verify badge fill itself is intact away from the notch (top-left interior of 20×15 badge).
	pgCol := widgets.EngineColor(db.Postgres)
	fillX, fillY := int(math.Round(float64(b.X+2))), int(math.Round(float64(b.Y+3)))
	fillPx := img.RGBAAt(fillX, fillY)
	if absDiff(fillPx.R, pgCol.R) > 16 || absDiff(fillPx.G, pgCol.G) > 16 || absDiff(fillPx.B, pgCol.B) > 16 {
		t.Fatalf("ConnBadge engine fill at (%d,%d) = RGB(%d,%d,%d), want Postgres RGB(%d,%d,%d)",
			fillX, fillY, fillPx.R, fillPx.G, fillPx.B, pgCol.R, pgCol.G, pgCol.B)
	}
	// Verify dot center at (21, 15) is colored with Staging env color.
	dotCol := widgets.EnvironmentColor(db.Staging)
	dotX, dotY := int(math.Round(float64(b.X+21))), int(math.Round(float64(b.Y+15)))
	dotPx := img.RGBAAt(dotX, dotY)
	if absDiff(dotPx.R, dotCol.R) > 16 || absDiff(dotPx.G, dotCol.G) > 16 || absDiff(dotPx.B, dotCol.B) > 16 {
		t.Fatalf("ConnBadge dot at (%d,%d) = RGB(%d,%d,%d), want Staging RGB(%d,%d,%d)",
			dotX, dotY, dotPx.R, dotPx.G, dotPx.B, dotCol.R, dotCol.G, dotCol.B)
	}
}

func TestSplitToolButtonLayoutAndDivider(t *testing.T) {
	var split ui.SplitButtonParts
	var nextBtn ui.Element
	clicked := 0

	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		widgets.Bar("Editor", func() {
			split = widgets.SplitToolButton(widgets.IconCode, "Explain", "Explain query")
			split.Button.OnClick(func() { clicked++ })
			split.Arrow.Menu(func(m *ui.Menu) {
				m.Item("Explain Analyze").OnClick(func() {})
			})
			nextBtn = widgets.ToolButton(widgets.IconWand, "Format", "Format SQL")
		})
	}, 400, 80)
	tt.SetDark(true)
	tt.Frame()

	explainText, ok1 := tt.Find("Explain")
	formatText, ok2 := tt.Find("Format")
	if !ok1 || !ok2 {
		t.Fatalf("missing toolbar labels: explain=%v format=%v texts=%q", ok1, ok2, tt.Texts())
	}
	arrowBounds := split.Arrow.Bounds()
	nextBounds := nextBtn.Bounds()
	// Inner distance from Explain label right edge to chevron segment left edge
	// must be tighter than outer distance from chevron right edge to Format label.
	innerGap := arrowBounds.X - (explainText.X + explainText.W)
	outerGap := formatText.X - (arrowBounds.X + arrowBounds.W)
	if innerGap >= outerGap {
		t.Fatalf("SplitToolButton inner gap (%.1f) should be tighter than outer gap to Format (%.1f); arrow=%+v next=%+v",
			innerGap, outerGap, arrowBounds, nextBounds)
	}

	// Verify resting 1px centered divider is drawn at arrowBounds.X - 1.
	img := tt.Image()
	divX := int(math.Round(float64(arrowBounds.X - 1)))
	midY := int(math.Round(float64(arrowBounds.Y + arrowBounds.H/2)))
	divPx := img.RGBAAt(divX, midY)
	bgPx := img.RGBAAt(divX-3, midY)
	if divPx == bgPx {
		t.Fatalf("resting divider not painted at (%d,%d): div=%+v same as bg=%+v", divX, midY, divPx, bgPx)
	}

	// Action segment click works and accessible label/tooltip are preserved.
	if info, ok := tt.AccessNamed("Explain"); !ok || info.Description != "Explain query" {
		t.Fatalf("Explain access = (%+v, %v), want Description='Explain query'", info, ok)
	}
	if err := tt.Click("Explain"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if clicked != 1 {
		t.Fatalf("Explain click count = %d, want 1", clicked)
	}
}
