package widgets_test

import (
	"math"
	"testing"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestScaledFontAndSpaceUnit(t *testing.T) {
	var (
		metaFn, smallFn, bodyFn, titleFn func() float32
		metaVal, smallVal, bodyVal       float32
		titleVal                         float32
		spaceVals                        [5]float32
		pad1, pad2, pad3, pad4, pad0     s.Edges
	)

	tt := testutil.NewTester(t, func() {
		widgets.WatchTheme(nil)
		metaFn = widgets.ScaledFont(widgets.TextMeta)
		smallFn = widgets.ScaledFont(widgets.TextSmall)
		bodyFn = widgets.ScaledFont(widgets.TextBody)
		titleFn = widgets.ScaledFont(widgets.TextTitle)

		units := [5]widgets.SpaceUnit{
			widgets.SpaceXS, widgets.SpaceSM, widgets.SpaceMD, widgets.SpaceLG, widgets.SpaceXL,
		}
		var spaceFns [5]func() float32
		for i, u := range units {
			spaceFns[i] = widgets.Space(u)
		}
		p1 := widgets.Pad(widgets.SpaceSM)
		p2 := widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)
		p3 := widgets.Pad(widgets.SpaceXS, widgets.SpaceSM, widgets.SpaceLG)
		p4 := widgets.Pad(widgets.SpaceXS, widgets.SpaceSM, widgets.SpaceMD, widgets.SpaceXL)
		p0 := widgets.Pad()

		ui.Effect(func() {
			metaVal = metaFn()
			smallVal = smallFn()
			bodyVal = bodyFn()
			titleVal = titleFn()
			for i, fn := range spaceFns {
				spaceVals[i] = fn()
			}
			pad1 = p1()
			pad2 = p2()
			pad3 = p3()
			pad4 = p4()
			pad0 = p0()
		})

		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			widgets.Bar("Tools", func() {
				ui.Text("Bar label")
				widgets.ToolButton(widgets.IconPlay, "Run", "Run query")
			})
		})
	}, 400, 200)

	tt.Frame()

	approx := func(a, b float32) bool { return math.Abs(float64(a-b)) < 1e-3 }

	// 1x exact values.
	if metaVal != widgets.TextMeta || smallVal != widgets.TextSmall || bodyVal != widgets.TextBody || titleVal != widgets.TextTitle {
		t.Fatalf("1x ScaledFont = (%v, %v, %v, %v), want (%v, %v, %v, %v)",
			metaVal, smallVal, bodyVal, titleVal,
			widgets.TextMeta, widgets.TextSmall, widgets.TextBody, widgets.TextTitle)
	}

	// SpaceXS..SpaceXL = 4, 8, 12, 16, 20 at default Spacing=4.
	wantSpaces := [5]float32{4, 8, 12, 16, 20}
	if spaceVals != wantSpaces {
		t.Fatalf("Space(XS..XL) = %v, want %v", spaceVals, wantSpaces)
	}
	if pad1 != s.Pad(8) {
		t.Fatalf("Pad(SM) = %+v, want %+v", pad1, s.Pad(8))
	}
	if pad2 != s.Pad(4, 12) {
		t.Fatalf("Pad(XS, MD) = %+v, want %+v", pad2, s.Pad(4, 12))
	}
	if pad3 != s.Pad(4, 8, 16) {
		t.Fatalf("Pad(XS, SM, LG) = %+v, want %+v", pad3, s.Pad(4, 8, 16))
	}
	if pad4 != s.Pad(4, 8, 12, 20) {
		t.Fatalf("Pad(XS, SM, MD, XL) = %+v, want %+v", pad4, s.Pad(4, 8, 12, 20))
	}
	if pad0 != (s.Edges{}) {
		t.Fatalf("Pad() = %+v, want zero Edges", pad0)
	}

	barText1x, ok1 := tt.Find("Bar label")
	btnText1x, ok2 := tt.Find("Run")
	if !ok1 || !ok2 {
		t.Fatalf("missing bar children at 1x: bar=%v btn=%v texts=%q", ok1, ok2, tt.Texts())
	}

	// Scale to 1.25x: proportional scaling without inversion, and Bar children scale too.
	tt.SetPreferences(ui.Preferences{TextScale: 1.25})
	tt.Frame()

	if !approx(metaVal, widgets.TextMeta*1.25) ||
		!approx(smallVal, widgets.TextSmall*1.25) ||
		!approx(bodyVal, widgets.TextBody*1.25) ||
		!approx(titleVal, widgets.TextTitle*1.25) {
		t.Fatalf("1.25x ScaledFont = (%v, %v, %v, %v), want (%v, %v, %v, %v)",
			metaVal, smallVal, bodyVal, titleVal,
			widgets.TextMeta*1.25, widgets.TextSmall*1.25, widgets.TextBody*1.25, widgets.TextTitle*1.25)
	}
	if !(metaVal < smallVal && smallVal < bodyVal && bodyVal < titleVal) {
		t.Fatalf("1.25x ScaledFont inverted: (%v, %v, %v, %v)", metaVal, smallVal, bodyVal, titleVal)
	}

	barTextScaled, _ := tt.Find("Bar label")
	btnTextScaled, _ := tt.Find("Run")
	if barTextScaled.H <= barText1x.H {
		t.Fatalf("Bar label did not scale with TextScale=1.25: 1x=%v, 1.25x=%v", barText1x.H, barTextScaled.H)
	}
	if btnTextScaled.H <= btnText1x.H {
		t.Fatalf("ToolButton label did not scale with TextScale=1.25: 1x=%v, 1.25x=%v", btnText1x.H, btnTextScaled.H)
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}

func TestScrollPanePreservesScroll(t *testing.T) {
	tt := testutil.NewTester(t, func() {
		ui.Column().Style(s.Width(300), s.Height(120)).Children(func() {
			widgets.ScrollPane(func() {
				for i := range 20 {
					label := "Item " + string(rune('A'+i))
					ui.Text(label).Style(s.Height(30))
				}
			})
		})
	}, 300, 120)

	tt.Frame()
	before, ok := tt.Find("Item A")
	if !ok {
		t.Fatalf("Item A not found: %q", tt.Texts())
	}

	// Try scrolling downward inside the viewport; check both scroll directions in case
	// platform wheel sign varies, ensuring the content actually moves.
	center := ui.Point{X: 150, Y: 60}
	tt.Scroll(center, 0, -180)
	after, _ := tt.Find("Item A")
	if after.Y >= before.Y {
		tt.Scroll(center, 0, 180)
		after, _ = tt.Find("Item A")
	}
	if after.Y >= before.Y {
		t.Fatalf("ScrollPane did not scroll overflowing content: before.Y=%v after.Y=%v", before.Y, after.Y)
	}
}

func TestEnvBadgeAndStripe(t *testing.T) {
	cfg := ui.NewSignal[*db.Config](nil)

	tt := testutil.NewTester(t, func() {
		widgets.WatchTheme(nil)
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			widgets.EnvStripe(cfg.Get).Label("env-stripe")
			widgets.EnvBadge(cfg.Get, widgets.EnvBadgeFull).Label("badge-full")
			widgets.EnvBadge(cfg.Get, widgets.EnvBadgeCompact)
		})
	}, 300, 150)

	tt.Frame()

	// Nil config falls back to Development / DEV.
	if !tt.HasExactText("Development") || !tt.HasExactText("DEV") {
		t.Fatalf("nil cfg badges = %q, want Development and DEV", tt.Texts())
	}
	if info, ok := tt.AccessNamed("Development"); !ok || info.Description != "Development" {
		t.Fatalf("compact DEV badge access = (%+v, %v), want Description=Development", info, ok)
	}
	stripe, ok := tt.AccessNamed("env-stripe")
	if !ok || stripe.Bounds.H != 3 || stripe.Bounds.W != 300 {
		t.Fatalf("EnvStripe bounds = %+v (ok=%v), want W=300 H=3", stripe.Bounds, ok)
	}

	for _, tc := range []struct {
		env     db.Environment
		full    string
		compact string
	}{
		{db.Staging, "Staging", "STAGING"},
		{db.Production, "Production", "PROD"},
		{db.Development, "Development", "DEV"},
	} {
		cfg.Set(&db.Config{Name: "db1", Env: tc.env})
		tt.Frame()
		if !tt.HasExactText(tc.full) || !tt.HasExactText(tc.compact) {
			t.Fatalf("env=%s: texts=%q, want %q and %q", tc.env, tt.Texts(), tc.full, tc.compact)
		}
		if info, ok := tt.AccessNamed(tc.full); !ok || info.Description != tc.full {
			t.Fatalf("env=%s: compact badge access = (%+v, %v), want Description=%q", tc.env, info, ok, tc.full)
		}
	}

	// Reactive nil reset does not panic.
	cfg.Set(nil)
	tt.Frame()
	if !tt.HasExactText("Development") || !tt.HasExactText("DEV") {
		t.Fatalf("nil reset badges = %q, want Development and DEV", tt.Texts())
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}

func TestSectionHeading(t *testing.T) {
	title := ui.NewSignal("Connection details")

	tt := testutil.NewTester(t, func() {
		widgets.WatchTheme(nil)
		ui.Column().Style(s.Gap(8)).Children(func() {
			widgets.SectionHeading("General settings", widgets.HeadingSection)
			widgets.SectionHeading(title, widgets.HeadingOverline)
		})
	}, 300, 150)

	tt.Frame()
	if !tt.HasExactText("General settings") {
		t.Fatalf("missing HeadingSection text: %q", tt.Texts())
	}
	if !tt.HasExactText("CONNECTION DETAILS") {
		t.Fatalf("HeadingOverline not uppercased: %q", tt.Texts())
	}
	if _, ok := tt.AccessNamed("Connection details"); !ok {
		t.Fatalf("HeadingOverline did not preserve natural-case Label: %q", tt.Texts())
	}

	secRect, _ := tt.Find("General settings")
	overRect, _ := tt.Find("CONNECTION DETAILS")
	if secRect.H <= overRect.H {
		t.Fatalf("HeadingSection height %v should exceed HeadingOverline height %v", secRect.H, overRect.H)
	}

	title.Set("Advanced options")
	tt.Frame()
	if !tt.HasExactText("ADVANCED OPTIONS") {
		t.Fatalf("reactive HeadingOverline did not update: %q", tt.Texts())
	}
	if _, ok := tt.AccessNamed("Advanced options"); !ok {
		t.Fatalf("reactive HeadingOverline Label did not update")
	}

	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}

func TestEmptyState(t *testing.T) {
	clicked := 0
	tt := testutil.NewTester(t, func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			widgets.EmptyState(widgets.IconDatabase, "No tables yet", "Create a table to start querying.", func() {
				ui.PrimaryButton("New Table").OnClick(func() { clicked++ })
			})
		})
	}, 400, 300)

	tt.Frame()
	if !tt.HasExactText("No tables yet") || !tt.HasExactText("Create a table to start querying.") {
		t.Fatalf("EmptyState missing title/body: %q", tt.Texts())
	}
	if err := tt.Click("New Table"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if clicked != 1 {
		t.Fatalf("EmptyState action clicked %d times, want 1", clicked)
	}

	// Minimal EmptyState with nil icon, empty body, nil actions.
	tt2 := testutil.NewTester(t, func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			widgets.EmptyState(nil, "Nothing here", "", nil)
		})
	}, 300, 200)
	tt2.Frame()
	if !tt2.HasExactText("Nothing here") {
		t.Fatalf("minimal EmptyState missing title: %q", tt2.Texts())
	}
}

func TestToolButtonReactiveTip(t *testing.T) {
	t.Cleanup(func() {
		keymap.Use(nil)
		keymap.NotifyReload()
	})
	keymap.Use(nil)
	keymap.NotifyReload()

	why := ui.NewSignal("Busy")
	toggleOn := ui.NewSignal(false)
	started := time.Unix(1_000_000, 0)

	tt := testutil.NewTester(t, func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			widgets.OnClick(
				widgets.ToolButton(widgets.IconPlay, "Run", keymap.HintFn("Run query", keymap.Run)),
				why,
				func() {},
			)
			widgets.Unavailable(
				widgets.LeadToolButton(widgets.IconLayers, "Script", keymap.HintFn("Run script", keymap.RunScript), s.Palette.Success),
				why,
			)
			widgets.TimedToolButton(widgets.IconStop, "Stop", keymap.HintFn("Stop query", keymap.CancelQuery), s.Palette.Danger, started)
			widgets.ToggleIconButtonTip(widgets.IconChart, "Chart", keymap.HintFn("Toggle chart", keymap.ToggleChart), toggleOn)
		})
	}, 600, 120)

	tt.Frame()

	// While unavailable, tooltip is "Busy".
	if info, _ := tt.AccessNamed("Run"); info.Description != "Busy" {
		t.Fatalf("while busy: Run description=%q, want Busy", info.Description)
	}
	if info, _ := tt.AccessNamed("Script"); info.Description != "Busy" {
		t.Fatalf("while busy: Script description=%q, want Busy", info.Description)
	}

	// Clear why -> restores reactive HintFn tooltip.
	why.Set("")
	tt.Frame()
	wantRun := keymap.Hint("Run query", keymap.Run)
	wantScript := keymap.Hint("Run script", keymap.RunScript)
	wantChart := keymap.Hint("Toggle chart", keymap.ToggleChart)
	if info, _ := tt.AccessNamed("Run"); info.Description != wantRun {
		t.Fatalf("after clear: Run description=%q, want %q", info.Description, wantRun)
	}
	if info, _ := tt.AccessNamed("Script"); info.Description != wantScript {
		t.Fatalf("after clear: Script description=%q, want %q", info.Description, wantScript)
	}
	if info, _ := tt.AccessNamed("Chart"); info.Description != wantChart {
		t.Fatalf("initial Chart description=%q, want %q", info.Description, wantChart)
	}

	// Reload keymap -> reactive tooltips stay live and update!
	keymap.SetBindings(keymap.Run, []keymap.Binding{{Keys: keymap.Of(ui.Alt, ui.KeyR)}})
	keymap.SetBindings(keymap.RunScript, []keymap.Binding{{Keys: keymap.Of(ui.Alt, ui.KeyS)}})
	keymap.SetBindings(keymap.ToggleChart, []keymap.Binding{{Keys: keymap.Of(ui.Alt, ui.KeyC)}})
	keymap.NotifyReload()
	tt.Frame()

	wantRun2 := keymap.Hint("Run query", keymap.Run)
	wantScript2 := keymap.Hint("Run script", keymap.RunScript)
	wantChart2 := keymap.Hint("Toggle chart", keymap.ToggleChart)
	if wantRun2 == wantRun {
		t.Fatalf("keymap reload did not change Run hint (%q)", wantRun2)
	}
	if info, _ := tt.AccessNamed("Run"); info.Description != wantRun2 {
		t.Fatalf("after reload: Run description=%q, want %q", info.Description, wantRun2)
	}
	if info, _ := tt.AccessNamed("Script"); info.Description != wantScript2 {
		t.Fatalf("after reload: Script description=%q, want %q", info.Description, wantScript2)
	}
	if info, _ := tt.AccessNamed("Chart"); info.Description != wantChart2 {
		t.Fatalf("after reload: Chart description=%q, want %q", info.Description, wantChart2)
	}

	// While busy again, a keymap reload must NOT clobber the unavailable reason!
	why.Set("Busy")
	tt.Frame()
	keymap.Use(nil)
	keymap.NotifyReload()
	tt.Frame()
	if info, _ := tt.AccessNamed("Run"); info.Description != "Busy" {
		t.Fatalf("reload while busy clobbered Run description=%q, want Busy", info.Description)
	}

	// Clearing why again reflects the latest keymap.
	why.Set("")
	tt.Frame()
	if info, _ := tt.AccessNamed("Run"); info.Description != wantRun {
		t.Fatalf("after second clear: Run description=%q, want %q", info.Description, wantRun)
	}
	if untracked := tt.Untracked(); len(untracked) != 0 {
		t.Fatalf("unexpected untracked reads: %v", untracked)
	}
}
