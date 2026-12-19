package widgets

import (
	"fmt"
	"testing"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type themeCase struct {
	name   string
	custom *Theme
	dark   bool
}

func allBuiltInThemeCases() []themeCase {
	cases := []themeCase{
		{name: "Default Light", dark: false},
		{name: "Default Dark", dark: true},
	}
	for i := range BuiltinThemes {
		th := &BuiltinThemes[i]
		cases = append(cases, themeCase{
			name:   th.Name,
			custom: th,
			dark:   th.Base == "dark",
		})
	}
	return cases
}

// All built-in themes (Default Light, Default Dark, Nord, Dracula, Solarized
// Light) keep text readable at WCAG AA (4.5:1, and 3:1 for line numbers)
// across all UI surfaces, syntax roles, filled buttons, notice bars, and
// environment badges under both standard and HighContrast preferences.
func TestThemeContrast(t *testing.T) {
	ui.TakeTurn(t)
	defer UseTheme(nil)

	for _, tc := range allBuiltInThemeCases() {
		for _, hc := range []bool{false, true} {
			sub := tc.name
			if hc {
				sub += "/HighContrast"
			}
			t.Run(sub, func(t *testing.T) {
				UseTheme(tc.custom)
				var th ui.Theme
				var pal Palette
				tt := ui.NewTester(func() {
					c := ui.Current()
					ApplyTheme("")
					ui.Effect(func() {
						th, pal = *c.Theme(), *PaletteOf()
					})
					ui.Text("x")
				}, 200, 100)
				tt.SetDark(tc.dark)
				tt.SetPreferences(ui.Preferences{HighContrast: hc, TextScale: 1})
				tt.Frame()
				tt.Close()

				// 7 UI foregrounds on 9 grounds >= 4.5:1.
				if !pal.PinnedCell.IsSet() {
					t.Error("pal.PinnedCell is not set")
				}
				grounds := map[string]s.Color{
					"background":        th.Background,
					"surface":           th.Surface,
					"surface hover":     th.SurfaceHover,
					"surface pressed":   th.SurfacePressed,
					"sidebar":           pal.Sidebar,
					"editor":            pal.EditorBg,
					"current statement": pal.CurrentStatement,
					"grid header":       pal.GridHeader,
					"pinned cell":       pal.PinnedCell,
				}
				everywhere := map[string]s.Color{
					"text":          th.Text,
					"muted text":    th.TextMuted,
					"palette muted": pal.Muted,
					"danger":        th.Danger,
					"warning":       th.Warning,
					"success":       th.Success,
					"accent":        th.Accent,
				}
				for what, col := range everywhere {
					for where, bg := range grounds {
						if r := contrast(col, bg); r < 4.5 {
							t.Errorf("%s %s on %s %s is %.2f:1, under 4.5", what, HexColor(col), where, HexColor(bg), r)
						}
					}
				}

				// NULL + 7 syntax kinds on EditorBg, CurrentStatement, Background >= 4.5:1.
				work := map[string]s.Color{
					"editor":            pal.EditorBg,
					"current statement": pal.CurrentStatement,
					"background":        th.Background,
				}
				code := map[string]s.Color{"NULL": pal.Null}
				for kind, col := range pal.Syntax {
					code["syntax "+kindName(kind)] = col
				}
				for what, col := range code {
					for where, bg := range work {
						if r := contrast(col, bg); r < 4.5 {
							t.Errorf("%s %s on %s %s is %.2f:1, under 4.5", what, HexColor(col), where, HexColor(bg), r)
						}
					}
				}
				if r := contrast(pal.Null, pal.PinnedCell); r < 4.5 {
					t.Errorf("NULL %s on pinned cell %s is %.2f:1, under 4.5", HexColor(pal.Null), HexColor(pal.PinnedCell), r)
				}
				if r := contrast(pal.LineNumber, pal.EditorBg); r < 3 {
					t.Errorf("line numbers %s on editor %s are %.2f:1, under 3", HexColor(pal.LineNumber), HexColor(pal.EditorBg), r)
				}

				// Filled buttons: AccentText on Accent/Hover/Pressed/InactiveAccent, OnDanger on Danger >= 4.5:1.
				for state, fill := range map[string]s.Color{
					"accent":          th.Accent,
					"accent hover":    th.AccentHover,
					"accent pressed":  th.AccentPressed,
					"inactive accent": th.InactiveAccent,
				} {
					if r := contrast(th.AccentText, fill); r < 4.5 {
						t.Errorf("accentText %s on %s %s is %.2f:1, under 4.5", HexColor(th.AccentText), state, HexColor(fill), r)
					}
				}
				if r := contrast(OnDanger(&th), th.Danger); r < 4.5 {
					t.Errorf("OnDanger %s on danger %s is %.2f:1, under 4.5", HexColor(OnDanger(&th)), HexColor(th.Danger), r)
				}

				// NoticeBar/Callout composited contrast on Background and Surface.
				noticeTones := map[string]s.Color{
					"accent":  s.Palette.Accent,
					"success": s.Palette.Success,
					"warning": s.Palette.Warning,
					"danger":  s.Palette.Danger,
				}
				for bgName, bg := range map[string]s.Color{"background": th.Background, "surface": th.Surface} {
					for toneName, tone := range noticeTones {
						c := th.Resolve(tone)
						comp := bg.Mix(s.RGB(c.R, c.G, c.B), tintNotice)
						if r := contrast(th.Text, comp); r < 4.5 {
							t.Errorf("notice text %s on %s+%s %s is %.2f:1, under 4.5", HexColor(th.Text), bgName, toneName, HexColor(comp), r)
						}
						ink := TintInk(&th, tone, bg)
						if r := contrast(ink, comp); r < 4.5 {
							t.Errorf("TintInk %s on %s+%s %s is %.2f:1, under 4.5", HexColor(ink), bgName, toneName, HexColor(comp), r)
						}
						// NoticeInk targets th.Surface and must also read >= 4.5:1 on both Background and Surface.
						surfInk := TintInk(&th, tone, th.Surface)
						if r := contrast(surfInk, comp); r < 4.5 {
							t.Errorf("NoticeInk(Surface) %s on %s+%s %s is %.2f:1, under 4.5", HexColor(surfInk), bgName, toneName, HexColor(comp), r)
						}
					}
				}

				// EnvironmentLabel calibrated on Surface meets >= 4.5:1 on both Background and Surface.
				for _, env := range []db.Environment{db.Development, db.Staging, db.Production} {
					col := EnvironmentColor(env)
					fill, ink := EnvironmentLabel(env, col, th.Surface)
					for bgName, bg := range map[string]s.Color{"background": th.Background, "surface": th.Surface} {
						effective := fill
						if fill.A < 255 {
							effective = bg.Mix(s.RGB(fill.R, fill.G, fill.B), float32(fill.A)/255)
						}
						if r := contrast(ink, effective); r < 4.5 {
							t.Errorf("env %s ink %s on %s fill %s is %.2f:1, under 4.5", env, HexColor(ink), bgName, HexColor(effective), r)
						}
					}
				}

				// Active WHERE keyword ink on Surface meets >= 4.5:1.
				kwInk := LabelInk(pal.Syntax[sqltext.Keyword], th.Surface)
				if r := contrast(kwInk, th.Surface); r < 4.5 {
					t.Errorf("keyword LabelInk %s on surface %s is %.2f:1, under 4.5", HexColor(kwInk), HexColor(th.Surface), r)
				}

				// Selected and inactive row tints on Background and Sidebar keep Text and TextMuted >= 4.5:1.
				rowTints := map[string]s.Color{
					"chosenTint":   chosenTint(&th),
					"inactiveTint": inactiveTint(&th),
				}
				rowBgs := map[string]s.Color{
					"background": th.Background,
					"sidebar":    pal.Sidebar,
				}
				for tintName, tint := range rowTints {
					a := float32(tint.A) / 255
					rgb := s.RGB(tint.R, tint.G, tint.B)
					for bgName, bg := range rowBgs {
						comp := bg.Mix(rgb, a)
						if r := contrast(th.Text, comp); r < 4.5 {
							t.Errorf("text %s on %s+%s %s is %.2f:1, under 4.5", HexColor(th.Text), bgName, tintName, HexColor(comp), r)
						}
						if r := contrast(th.TextMuted, comp); r < 4.5 {
							t.Errorf("textMuted %s on %s+%s %s is %.2f:1, under 4.5", HexColor(th.TextMuted), bgName, tintName, HexColor(comp), r)
						}
					}
				}
			})
		}
	}
}

func TestThemeWithPreferencesTextScaleAndHighContrast(t *testing.T) {
	ui.TakeTurn(t)
	defer UseTheme(nil)

	osAccent := s.RGB(250, 204, 21) // bright yellow OS accent that must NOT clobber theme accent
	for _, tc := range []themeCase{
		{name: "Default Light", dark: false},
		{name: "Default Dark", dark: true},
		{name: "Nord", custom: &BuiltinThemes[0], dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			UseTheme(tc.custom)
			var th ui.Theme
			var pal Palette
			var mutedCol s.Color
			tt := ui.NewTester(func() {
				c := ui.Current()
				ApplyTheme("")
				muted := MutedColor()
				ui.Effect(func() {
					th, pal, mutedCol = *c.Theme(), *PaletteOf(), muted()
				})
				ui.Text("x")
			}, 200, 100)
			defer tt.Close()

			tt.SetDark(tc.dark)
			tt.SetPreferences(ui.Preferences{HighContrast: false, TextScale: 1})
			tt.Frame()
			baseTh, basePal := th, pal

			// TextScale 1.25 + HighContrast true + OS Accent set.
			tt.SetPreferences(ui.Preferences{HighContrast: true, TextScale: 1.25, Accent: osAccent})
			tt.Frame()

			wantSize := float32(TextBody) * 1.25
			if th.FontSize != wantSize {
				t.Errorf("FontSize = %v, want %v", th.FontSize, wantSize)
			}
			if th.Accent == osAccent || th.Accent != baseTh.Accent {
				t.Errorf("OS Accent overwrote theme accent: got %s, base %s, os %s", HexColor(th.Accent), HexColor(baseTh.Accent), HexColor(osAccent))
			}
			if th.Border == baseTh.Border {
				t.Errorf("HighContrast did not boost Border (%s)", HexColor(th.Border))
			}
			if th.TextMuted == baseTh.TextMuted {
				t.Errorf("HighContrast did not boost TextMuted (%s)", HexColor(th.TextMuted))
			}
			if mutedCol != th.TextMuted {
				t.Errorf("MutedColor() = %s, want Theme().TextMuted %s", HexColor(mutedCol), HexColor(th.TextMuted))
			}
			if pal.Muted == basePal.Muted {
				t.Errorf("HighContrast did not boost PaletteFor.Muted (%s)", HexColor(pal.Muted))
			}
			if pal.Null == basePal.Null {
				t.Errorf("HighContrast did not boost PaletteFor.Null (%s)", HexColor(pal.Null))
			}
			if pal.LineNumber == basePal.LineNumber {
				t.Errorf("HighContrast did not boost PaletteFor.LineNumber (%s)", HexColor(pal.LineNumber))
			}
			if pal.GridLine == basePal.GridLine {
				t.Errorf("HighContrast did not boost PaletteFor.GridLine (%s)", HexColor(pal.GridLine))
			}
		})
	}
}

func TestCustomThemeDerivations(t *testing.T) {
	defer UseTheme(nil)

	cases := []struct {
		base   string
		accent string
	}{
		{"dark", "#7c3aed"},
		{"dark", "#a5f3fc"},
		{"light", "#0f766e"},
		{"light", "#facc15"},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s_%s", tc.base, tc.accent), func(t *testing.T) {
			UseTheme(&Theme{Name: "custom", Base: tc.base, Colors: map[string]string{"accent": tc.accent}})
			lk := activeLook.Peek()
			th, pal := lk.theme, lk.pal

			// CellSelected RGB must derive from Accent, not base theme's blue.
			if pal.CellSelected.R != th.Accent.R || pal.CellSelected.G != th.Accent.G || pal.CellSelected.B != th.Accent.B {
				t.Errorf("CellSelected RGB (%d,%d,%d) does not match Accent (%d,%d,%d)",
					pal.CellSelected.R, pal.CellSelected.G, pal.CellSelected.B, th.Accent.R, th.Accent.G, th.Accent.B)
			}
			// AccentPressed must be darker than Accent on dark themes (not mixed toward white).
			if tc.base == "dark" && luminance(th.AccentPressed) >= luminance(th.Accent) {
				t.Errorf("dark AccentPressed %s (lum %.3f) should be darker than Accent %s (lum %.3f)",
					HexColor(th.AccentPressed), luminance(th.AccentPressed), HexColor(th.Accent), luminance(th.Accent))
			}
			// AccentText must meet >= 4.5:1 on Accent, AccentHover, AccentPressed, InactiveAccent.
			for state, fill := range map[string]s.Color{
				"accent":          th.Accent,
				"accent hover":    th.AccentHover,
				"accent pressed":  th.AccentPressed,
				"inactive accent": th.InactiveAccent,
			} {
				if r := contrast(th.AccentText, fill); r < 4.5 {
					t.Errorf("accentText %s on %s %s is %.2f:1, under 4.5", HexColor(th.AccentText), state, HexColor(fill), r)
				}
			}
		})
	}

	// Setting only "muted" syncs to TextMuted, and setting only "textMuted" syncs to Palette.Muted.
	UseTheme(&Theme{Name: "muted-only", Base: "dark", Colors: map[string]string{"muted": "#b0b8c5"}})
	if got := HexColor(activeLook.Peek().theme.TextMuted); got != "#b0b8c5" {
		t.Errorf("muted-only: TextMuted = %s, want #b0b8c5", got)
	}
	UseTheme(&Theme{Name: "textMuted-only", Base: "light", Colors: map[string]string{"textMuted": "#5a5a60"}})
	if got := HexColor(activeLook.Peek().pal.Muted); got != "#5a5a60" {
		t.Errorf("textMuted-only: Palette.Muted = %s, want #5a5a60", got)
	}

	// Custom theme without pinnedCell derives Background.Mix(GridHeader, 0.6); explicit pinnedCell is kept.
	UseTheme(&Theme{Name: "pinned-derived", Base: "dark", Colors: map[string]string{"background": "#202430", "gridHeader": "#303646"}})
	lk := activeLook.Peek()
	wantPinned := lk.theme.Background.Mix(lk.pal.GridHeader, 0.6)
	if lk.pal.PinnedCell != wantPinned {
		t.Errorf("derived PinnedCell = %s, want %s", HexColor(lk.pal.PinnedCell), HexColor(wantPinned))
	}
	UseTheme(&Theme{Name: "pinned-explicit", Base: "dark", Colors: map[string]string{"pinnedCell": "#2a2d3a"}})
	if got := HexColor(activeLook.Peek().pal.PinnedCell); got != "#2a2d3a" {
		t.Errorf("explicit PinnedCell = %s, want #2a2d3a", got)
	}
}

func kindName(k sqltext.Kind) string {
	switch k {
	case sqltext.Keyword:
		return "keyword"
	case sqltext.String:
		return "string"
	case sqltext.Number:
		return "number"
	case sqltext.Comment:
		return "comment"
	case sqltext.QuotedIdent:
		return "quoted identifier"
	case sqltext.Param:
		return "parameter"
	case sqltext.Operator:
		return "operator"
	}
	return "other"
}

// A theme that names an accent and no text for it gets text that reads
// on that accent: white on a dark one, dark on a light one.
func TestThemeAccentTextFollowsTheAccent(t *testing.T) {
	defer UseTheme(nil)
	for accent, want := range map[string]string{"#7c3aed": "#ffffff", "#a5f3fc": "#1a1918"} {
		UseTheme(&Theme{Name: "mine", Base: "dark", Colors: map[string]string{"accent": accent}})
		if got := HexColor(activeLook.Peek().theme.AccentText); got != want {
			t.Errorf("text on the accent %s is %s, want %s", accent, got, want)
		}
	}
	// Mid-gray background (luminance ~0.43, above WCAG midpoint ~0.179) must darken toward black for >= 4.5:1.
	midBg := s.Hex("#b0b0b0")
	if ink := LabelInk(s.Hex("#808080"), midBg); contrast(ink, midBg) < 4.5 {
		t.Errorf("LabelInk on mid-gray #b0b0b0 = %s (%.2f:1), want >= 4.5:1", HexColor(ink), contrast(ink, midBg))
	}
}
