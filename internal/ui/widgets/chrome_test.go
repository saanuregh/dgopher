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
		spaceVals                        [7]float32
		pad1, pad2, pad3, pad4, pad0     s.Edges
	)

	tt := testutil.NewTester(t, func() {
		widgets.WatchTheme(nil)
		metaFn = widgets.ScaledFont(widgets.TextMeta)
		smallFn = widgets.ScaledFont(widgets.TextSmall)
		bodyFn = widgets.ScaledFont(widgets.TextBody)
		titleFn = widgets.ScaledFont(widgets.TextTitle)

		units := [7]widgets.SpaceUnit{
			widgets.SpaceXXS, widgets.SpaceXS, widgets.SpaceSM, widgets.SpaceMD,
			widgets.SpaceLG, widgets.SpaceXL, widgets.SpaceXXL,
		}
		for i, u := range units {
			spaceVals[i] = widgets.Space(u)
		}
		pad1 = widgets.Pad(widgets.SpaceSM)
		pad2 = widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)
		pad3 = widgets.Pad(widgets.SpaceXS, widgets.SpaceSM, widgets.SpaceLG)
		pad4 = widgets.Pad(widgets.SpaceXS, widgets.SpaceSM, widgets.SpaceMD, widgets.SpaceXL)
		pad0 = widgets.Pad()

		ui.Effect(func() {
			metaVal = metaFn()
			smallVal = smallFn()
			bodyVal = bodyFn()
			titleVal = titleFn()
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
	if metaVal != float32(widgets.TextMeta) || smallVal != float32(widgets.TextSmall) || bodyVal != float32(widgets.TextBody) || titleVal != float32(widgets.TextTitle) {
		t.Fatalf("1x ScaledFont = (%v, %v, %v, %v), want (%v, %v, %v, %v)",
			metaVal, smallVal, bodyVal, titleVal,
			widgets.TextMeta, widgets.TextSmall, widgets.TextBody, widgets.TextTitle)
	}

	// SpaceXXS..SpaceXXL = 2, 4, 8, 12, 16, 20, 24 on the 4-DIP grid.
	wantSpaces := [7]float32{2, 4, 8, 12, 16, 20, 24}
	if spaceVals != wantSpaces {
		t.Fatalf("Space(XXS..XXL) = %v, want %v", spaceVals, wantSpaces)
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

	if !approx(metaVal, float32(widgets.TextMeta)*1.25) ||
		!approx(smallVal, float32(widgets.TextSmall)*1.25) ||
		!approx(bodyVal, float32(widgets.TextBody)*1.25) ||
		!approx(titleVal, float32(widgets.TextTitle)*1.25) {
		t.Fatalf("1.25x ScaledFont = (%v, %v, %v, %v), want (%v, %v, %v, %v)",
			metaVal, smallVal, bodyVal, titleVal,
			float32(widgets.TextMeta)*1.25, float32(widgets.TextSmall)*1.25, float32(widgets.TextBody)*1.25, float32(widgets.TextTitle)*1.25)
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
			widgets.MorphToolButton("stop", func() widgets.MorphToolState {
				_ = keymap.Version()
				return widgets.MorphToolState{
					Icon:  widgets.IconStop,
					Label: "Stop",
					Tip:   keymap.Hint("Stop query", keymap.CancelQuery),
					Tint:  s.Palette.Danger,
					Since: started,
				}
			}, func() {})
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

func TestTableCellFillAndFreezeBoundary(t *testing.T) {
	// TableCellPadX scales linearly from 10 DIPs at Spacing=4.
	defTh := *ui.LightTheme()
	if got := widgets.TableCellPadX(&defTh); got != 10 {
		t.Fatalf("TableCellPadX(default) = %v, want 10", got)
	}
	denseTh := defTh
	denseTh.Spacing = 2.5
	if got := widgets.TableCellPadX(&denseTh); math.Abs(float64(got-6.25)) > 1e-4 {
		t.Fatalf("TableCellPadX(2.5) = %v, want 6.25", got)
	}
	sample := ui.Rect{X: 20, Y: 10, W: 80, H: 20}
	if got := widgets.TableCellRect(&denseTh, sample, true); got.X != 13.75 || got.W != 92.5 || got.Y != 10 || got.H != 20 {
		t.Fatalf("TableCellRect(fixedRow=true) = %+v, want X=13.75 Y=10 W=92.5 H=20", got)
	}
	if got := widgets.TableCellRect(&denseTh, sample, false); got.Y != 6.25 || got.H != 27.5 {
		t.Fatalf("TableCellRect(fixedRow=false) = %+v, want Y=6.25 H=27.5", got)
	}

	// GridCellsStyle is stable and populated.
	cs1, cs2 := widgets.GridCellsStyle(), widgets.GridCellsStyle()
	if cs1 != cs2 || !cs1.Cell.IsSet() || !cs1.CellText.IsSet() || !cs1.Row.IsSet() {
		t.Fatalf("GridCellsStyle() = %+v, want stable non-zero Cell/CellText/Row", cs1)
	}

	// Render a dense box with PaintTableCellFill + PaintFreezeBoundary across rest & scrolled states.
	scrolled := ui.NewSignal(false)
	var barCol s.Color
	tt := testutil.NewTester(t, func() {
		c := ui.Current()
		widgets.ApplyTheme("")
		ui.Themed(func() *ui.Theme {
			d := *c.Theme()
			d.Spacing = 2.5
			return &d
		}).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.DynamicOn(scrolled.Get, func(sc bool) {
				ui.Box().Style(s.Width(200), s.Height(80), s.Padding(4, 6)).Draw(func(p *ui.Painter, r ui.Rect) {
					pal := widgets.PaletteIn(p)
					barCol = widgets.ModifiedBarColor(pal)
					// Simulate inner cell content rect inset by dense cell padding (6.25, 3.75).
					inner := ui.Rect{X: 20 + 6.25, Y: 10 + 3.75, W: 80, H: 20}
					widgets.PaintTableCellFill(p, inner, pal.Modified, barCol)
				}).DrawOver(func(p *ui.Painter, r ui.Rect) {
					widgets.PaintFreezeBoundary(p, 120, r.Y, r.H, sc)
				})
			})
		})
	}, 200, 80)
	tt.SetDark(false)
	tt.Frame()

	if barCol.A != 255 {
		t.Fatalf("ModifiedBarColor alpha = %d, want 255 (opaque)", barCol.A)
	}

	restImg := tt.Image()
	// Left edge of the unclipped 2px modified bar is at x=20..22, y=20.
	barPx := restImg.RGBAAt(20, 20)
	if barPx.R != barCol.R || barPx.G != barCol.G || barPx.B != barCol.B {
		t.Fatalf("modified bar pixel at (20,20) = %+v, want RGB (%d,%d,%d)", barPx, barCol.R, barCol.G, barCol.B)
	}
	restShadow := restImg.RGBAAt(121, 20)

	// Scrolled freeze boundary casts a stronger shadow to the right of x=120.
	scrolled.Set(true)
	tt.Frame()
	scrolledImg := tt.Image()
	scrolledShadow := scrolledImg.RGBAAt(121, 20)
	if scrolledShadow.R >= restShadow.R {
		t.Fatalf("scrolled shadow at (121,20) R=%d not darker than rest R=%d", scrolledShadow.R, restShadow.R)
	}

	// Dark theme renders cleanly too.
	tt.SetDark(true)
	tt.Frame()
	_ = tt.Image()
}

func TestPaintTableCellChrome(t *testing.T) {
	// GridHeaderFontSize stays 1 DIP below gridDIP with a TextMeta floor and tracks TextScale.
	th := *ui.LightTheme()
	th.FontSize = float32(widgets.TextBody)
	if got := widgets.GridHeaderFontSize(&th, 13); got != 12 {
		t.Fatalf("GridHeaderFontSize(1x, 13) = %v, want 12", got)
	}
	if got := widgets.GridHeaderFontSize(&th, 10); got != float32(widgets.TextMeta) {
		t.Fatalf("GridHeaderFontSize(1x, 10) = %v, want %v", got, widgets.TextMeta)
	}
	th.FontSize = float32(widgets.TextBody) * 1.5
	if got := widgets.GridHeaderFontSize(&th, 15); math.Abs(float64(got-21)) > 1e-3 {
		t.Fatalf("GridHeaderFontSize(1.5x, 15) = %v, want 21", got)
	}

	// GridScrollbarStyle is a slim theme-aware overlay style with transparent track.
	sb := widgets.GridScrollbarStyle()
	if sb.ThumbWidth != 6 || sb.TrackWidth != 12 || sb.Track.IsSet() || !sb.Thumb.IsSet() {
		t.Fatalf("GridScrollbarStyle() = %+v, want ThumbWidth=6 TrackWidth=12 transparent Track and set Thumb", sb)
	}

	fillCol := s.RGB(210, 230, 250)
	ruleCol := s.RGB(200, 40, 40)
	tt := testutil.NewTester(t, func() {
		c := ui.Current()
		widgets.ApplyTheme("")
		ui.Themed(func() *ui.Theme {
			d := *c.Theme()
			d.Spacing = 2.5 // padX = 6.25
			return &d
		}).Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(255, 255, 255))).Children(func() {
			ui.Box().Style(s.Width(200), s.Height(60)).Draw(func(p *ui.Painter, _ ui.Rect) {
				// Inner rect X=26.25..106.25, Y=10..32 -> fixedRow=true expands X to 20..112.5, keeps Y=10..32.
				inner := ui.Rect{X: 26.25, Y: 10, W: 80, H: 22}
				widgets.PaintTableCellChrome(p, inner, true, fillCol, s.Color{}, ruleCol)
			})
		})
	}, 200, 60)
	tt.SetDark(false)
	tt.Frame()

	img := tt.Image()
	// Full-bleed fill starts at x=20 and stays strictly within Y=[10, 32) when fixedRow=true.
	if px := img.RGBAAt(21, 20); px.R != fillCol.R || px.G != fillCol.G || px.B != fillCol.B {
		t.Fatalf("cell fill at (21,20) = %+v, want RGB (%d,%d,%d)", px, fillCol.R, fillCol.G, fillCol.B)
	}
	if px := img.RGBAAt(21, 8); px.R != 255 || px.G != 255 || px.B != 255 {
		t.Fatalf("fixedRow=true bled above cell at (21,8): %+v, want white", px)
	}
	// 1px right-edge hairline sits at cell.X + cell.W - 1 = 111.5 (pixels 111..112).
	hasRule := false
	for x := 111; x <= 113; x++ {
		px := img.RGBAAt(x, 20)
		if px.R > 150 && px.G < 120 && px.B < 120 {
			hasRule = true
			break
		}
	}
	if !hasRule {
		t.Fatalf("missing right-edge vertical hairline near x=112: pixels=(%v, %v, %v)",
			img.RGBAAt(111, 20), img.RGBAAt(112, 20), img.RGBAAt(113, 20))
	}
}

func TestInlineEditStyles(t *testing.T) {
	editing := ui.NewSignal(false)
	val := ui.NewSignal("users_table")
	var displayEl, editEl ui.Element

	tt := testutil.NewTester(t, func() {
		widgets.ApplyTheme("")
		ui.Column().Style(s.Width(260), s.Padding(8)).Children(func() {
			ui.Show(func() bool { return !editing.Get() }, func() {
				displayEl = ui.Row().Style(widgets.InlineDisplayStyle, s.Align(s.Center)).Children(func() {
					ui.Text(val.Get).Style(s.SingleLine(true))
				})
			})
			ui.Show(editing.Get, func() {
				editEl = ui.TextInput(val).Label("Inline value").Style(widgets.InlineEditStyle)
			})
		})
	}, 300, 120)
	tt.Frame()

	dispH := displayEl.Bounds().H
	if dispH < 24 {
		t.Fatalf("InlineDisplayStyle height = %v, want >= 24", dispH)
	}
	editing.Set(true)
	tt.Frame()
	editH := editEl.Bounds().H
	if math.Abs(float64(editH-dispH)) > 1 {
		t.Fatalf("inline edit height jump: display=%v edit=%v", dispH, editH)
	}
}
