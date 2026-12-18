package widgets

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"dgopher/internal/sqltext"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Theme is a look of the app: the light or dark one, with colors of its
// own in place of some of theirs, by their names (ThemeColors). A user's
// is a file of the themes folder, as the built-in ones are written.
type Theme struct {
	Name   string            `json:"name"`
	Base   string            `json:"base"` // "light" or "dark"
	Colors map[string]string `json:"colors"`
}

// themeColor sets a color of the app's theme, or of the palette.
type themeColor func(t *ui.Theme, p *Palette, c s.Color)

// themeColors are the colors a theme may set, by their names.
var themeColors = map[string]themeColor{
	"background":       func(t *ui.Theme, _ *Palette, c s.Color) { t.Background = c },
	"surface":          func(t *ui.Theme, _ *Palette, c s.Color) { t.Surface = c },
	"surfaceHover":     func(t *ui.Theme, _ *Palette, c s.Color) { t.SurfaceHover = c },
	"surfacePressed":   func(t *ui.Theme, _ *Palette, c s.Color) { t.SurfacePressed = c },
	"border":           func(t *ui.Theme, _ *Palette, c s.Color) { t.Border = c },
	"borderStrong":     func(t *ui.Theme, _ *Palette, c s.Color) { t.BorderStrong = c },
	"text":             func(t *ui.Theme, _ *Palette, c s.Color) { t.Text = c },
	"textMuted":        func(t *ui.Theme, _ *Palette, c s.Color) { t.TextMuted = c },
	"accent":           func(t *ui.Theme, _ *Palette, c s.Color) { t.Accent = c },
	"accentText":       func(t *ui.Theme, _ *Palette, c s.Color) { t.AccentText = c },
	"inactiveAccent":   func(t *ui.Theme, _ *Palette, c s.Color) { t.InactiveAccent = c },
	"danger":           func(t *ui.Theme, _ *Palette, c s.Color) { t.Danger = c },
	"warning":          func(t *ui.Theme, _ *Palette, c s.Color) { t.Warning = c },
	"success":          func(t *ui.Theme, _ *Palette, c s.Color) { t.Success = c },
	"selection":        func(t *ui.Theme, _ *Palette, c s.Color) { t.Selection = c },
	"focus":            func(t *ui.Theme, _ *Palette, c s.Color) { t.Focus = c },
	"sidebar":          func(_ *ui.Theme, p *Palette, c s.Color) { p.Sidebar = c },
	"editor":           func(_ *ui.Theme, p *Palette, c s.Color) { p.EditorBg = c },
	"currentStatement": func(_ *ui.Theme, p *Palette, c s.Color) { p.CurrentStatement = c },
	// The gutter takes the editor's color now; themes that set it still load.
	"gutter":           func(*ui.Theme, *Palette, s.Color) {},
	"lineNumber":       func(_ *ui.Theme, p *Palette, c s.Color) { p.LineNumber = c },
	"gridHeader":       func(_ *ui.Theme, p *Palette, c s.Color) { p.GridHeader = c },
	"pinnedCell":       func(_ *ui.Theme, p *Palette, c s.Color) { p.PinnedCell = c },
	"gridLine":         func(_ *ui.Theme, p *Palette, c s.Color) { p.GridLine = c },
	"cellSelected":     func(_ *ui.Theme, p *Palette, c s.Color) { p.CellSelected = c },
	"null":             func(_ *ui.Theme, p *Palette, c s.Color) { p.Null = c },
	"modified":         func(_ *ui.Theme, p *Palette, c s.Color) { p.Modified = c },
	"inserted":         func(_ *ui.Theme, p *Palette, c s.Color) { p.Inserted = c },
	"deleted":          func(_ *ui.Theme, p *Palette, c s.Color) { p.Deleted = c },
	"muted":            func(_ *ui.Theme, p *Palette, c s.Color) { p.Muted = c },
	"hover":            func(_ *ui.Theme, p *Palette, c s.Color) { p.Hover = c },
	"keyword":          syntaxColor(sqltext.Keyword),
	"string":           syntaxColor(sqltext.String),
	"number":           syntaxColor(sqltext.Number),
	"comment":          syntaxColor(sqltext.Comment),
	"quotedIdentifier": syntaxColor(sqltext.QuotedIdent),
	"parameter":        syntaxColor(sqltext.Param),
	"operator":         syntaxColor(sqltext.Operator),
}

func syntaxColor(k sqltext.Kind) themeColor {
	return func(_ *ui.Theme, p *Palette, c s.Color) { p.Syntax[k] = c }
}

var hexColor = regexp.MustCompile(`^#([0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)

// Check says what of a theme is wrong, as a file written by hand.
func (t Theme) Check() error {
	if strings.TrimSpace(t.Name) == "" {
		return errors.New("the theme has no name")
	}
	if t.Base != "light" && t.Base != "dark" {
		return fmt.Errorf("the base of %s is %q: light or dark", t.Name, t.Base)
	}
	for name, value := range t.Colors {
		if themeColors[name] == nil {
			return fmt.Errorf("%s: %q is no color a theme sets", t.Name, name)
		}
		if !hexColor.MatchString(value) {
			return fmt.Errorf("%s: %s is %q, not a color as #rrggbb or #rrggbbaa", t.Name, name, value)
		}
	}
	return nil
}

// BuiltinThemes are the themes the app comes with.
var BuiltinThemes = []Theme{
	{Name: "Nord", Base: "dark", Colors: map[string]string{
		"background": "#2e3440", "surface": "#3b4252", "surfaceHover": "#40485a", "surfacePressed": "#434c5e",
		"border": "#4c566a", "text": "#eceff4", "textMuted": "#b8c1d1", "accent": "#91c9d9", "accentText": "#2e3440",
		"danger": "#f5adb4", "warning": "#ebcb8b", "success": "#b0cc99", "selection": "#5e81ac66", "focus": "#91c9d9",
		"sidebar": "#2b303b", "editor": "#2e3440", "lineNumber": "#7584a0", "currentStatement": "#353c4a",
		"gridHeader": "#3b4252", "pinnedCell": "#333a47", "muted": "#b8c1d1", "null": "#9aa8c0",
		"keyword": "#90b2d4", "string": "#a3be8c", "number": "#c5a0be", "comment": "#9aa8c0",
		"quotedIdentifier": "#8fbcbb", "parameter": "#e09c86", "operator": "#d8dee9",
	}},
	{Name: "Dracula", Base: "dark", Colors: map[string]string{
		"background": "#282a36", "surface": "#343746", "surfaceHover": "#3b3e4f", "surfacePressed": "#414456",
		"border": "#44475a", "text": "#f8f8f2", "textMuted": "#b0bad8", "accent": "#c8a3fb", "accentText": "#282a36",
		"danger": "#ff9696", "warning": "#f1fa8c", "success": "#50fa7b", "selection": "#44475acc", "focus": "#c8a3fb",
		"sidebar": "#21222c", "editor": "#282a36", "lineNumber": "#6b7cae", "currentStatement": "#2f3242",
		"gridHeader": "#343746", "pinnedCell": "#2e3140", "muted": "#b0bad8", "null": "#8b9cc9",
		"keyword": "#ff79c6", "string": "#f1fa8c", "number": "#bd93f9", "comment": "#8b9cc9",
		"quotedIdentifier": "#8be9fd", "parameter": "#ffb86c", "operator": "#f8f8f2",
	}},
	{Name: "Solarized Light", Base: "light", Colors: map[string]string{
		"background": "#fdf6e3", "surface": "#eee8d5", "surfaceHover": "#e6dfca", "surfacePressed": "#ddd6c1",
		"border": "#d6cdb5", "text": "#3f5359", "textMuted": "#4c5e63", "accent": "#155f94", "accentText": "#fdf6e3",
		"danger": "#b0221f", "warning": "#785700", "success": "#516100", "selection": "#155f9433", "focus": "#155f94",
		"sidebar": "#eee8d5", "editor": "#fdf6e3", "lineNumber": "#768484", "currentStatement": "#f5eedb",
		"gridHeader": "#eee8d5", "pinnedCell": "#f5eedb", "muted": "#4c5e63", "null": "#5a6c6e",
		"keyword": "#516100", "string": "#16736c", "number": "#ae2367", "comment": "#5a6c6e",
		"quotedIdentifier": "#155f94", "parameter": "#a4380d", "operator": "#4b6066",
	}},
}

// ThemesDir is the folder of the user's themes, in the app's data folder.
func ThemesDir(dataDir string) string { return filepath.Join(dataDir, "themes") }

// LoadThemes reads the user's themes from their folder, after the
// built-in ones: one of a built-in's name takes its place. A file that
// does not read is reported, and left out.
func LoadThemes(dir string) ([]Theme, []error) {
	out := slices.Clone(BuiltinThemes)
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	sort.Strings(files)
	var errs []error
	for _, f := range files {
		data, err := os.ReadFile(f)
		var t Theme
		if err == nil {
			err = json.Unmarshal(data, &t)
		}
		if err == nil {
			err = t.Check()
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", filepath.Base(f), err))
			continue
		}
		if i := slices.IndexFunc(out, func(o Theme) bool { return o.Name == t.Name }); i >= 0 {
			out[i] = t
		} else {
			out = append(out, t)
		}
	}
	return out, errs
}

type themeLook struct {
	theme ui.Theme
	pal   Palette
	palHC Palette
}

func (lk *themeLook) palette(hc bool) *Palette {
	if hc {
		return &lk.palHC
	}
	return &lk.pal
}

// activeLook is the custom theme in use, as the app's theme and the palette
// made of the base's with its colors; nil to follow the system's appearance.
// Reading it subscribes PaletteOf and WatchTheme to theme changes.
var activeLook = ui.NewSignal[*themeLook](nil)

// UseTheme puts a theme to use, over the light or dark one as its Base
// says; nil for none.
func UseTheme(t *Theme) {
	if t == nil {
		activeLook.Set(nil)
		return
	}
	pal, th := lightPalette, *ui.LightTheme()
	if t.Base == "dark" {
		pal, th = darkPalette, *ui.DarkTheme()
	}
	warmNeutrals(&th)
	legibleColors(&th)
	pal.Syntax = maps.Clone(pal.Syntax)
	for name, value := range t.Colors {
		themeColors[name](&th, &pal, s.Hex(value))
	}
	_, hasMuted := t.Colors["muted"]
	_, hasTextMuted := t.Colors["textMuted"]
	if hasMuted && !hasTextMuted {
		th.TextMuted = pal.Muted
	} else if hasTextMuted && !hasMuted {
		pal.Muted = th.TextMuted
	}
	// Hovered, pressed, selection, and focus states derived from a custom accent.
	if _, ok := t.Colors["accent"]; ok {
		// A theme that gives an accent and no text for it gets the text
		// that reads on it, not the base's, made for the base's accent.
		if _, ok := t.Colors["accentText"]; !ok {
			th.AccentText = legibleOn(th.Accent)
		}
		black, white := s.RGB(0, 0, 0), s.RGB(255, 255, 255)
		if th.Dark {
			th.AccentHover = deriveAccentState(th.Accent, th.AccentText, white, 0.16)
			th.AccentPressed = deriveAccentState(th.Accent, th.AccentText, black, 0.12)
		} else {
			th.AccentHover = deriveAccentState(th.Accent, th.AccentText, black, 0.12)
			th.AccentPressed = deriveAccentState(th.Accent, th.AccentText, black, 0.22)
		}
		if _, ok := t.Colors["cellSelected"]; !ok {
			if th.Dark {
				pal.CellSelected = th.Accent.Alpha(0.22)
			} else {
				pal.CellSelected = th.Accent.Alpha(0.16)
			}
		}
		if _, ok := t.Colors["selection"]; !ok {
			if th.Dark {
				th.Selection = th.Accent.Alpha(0.40)
			} else {
				th.Selection = th.Accent.Alpha(0.25)
			}
		}
		if _, ok := t.Colors["focus"]; !ok {
			if th.Dark {
				th.Focus = th.Accent.Mix(white, 0.2).Alpha(0.60)
			} else {
				th.Focus = th.Accent.Alpha(0.55)
			}
		}
	}
	// Keep inactive primary controls legible against the theme's AccentText.
	if _, ok := t.Colors["inactiveAccent"]; !ok {
		th.InactiveAccent = inactiveAccentFor(th.AccentText)
	}
	if _, ok := t.Colors["pinnedCell"]; !ok {
		pal.PinnedCell = th.Background.Mix(pal.GridHeader, 0.6)
	}
	activeLook.Set(&themeLook{theme: th, pal: pal, palHC: highContrastPalette(pal, th.Text)})
}

// deriveAccentState mixes accent toward toward by amount while preserving
// WCAG AA contrast (>= 4.5:1) against accentText.
func deriveAccentState(accent, accentText, toward s.Color, amount float32) s.Color {
	out := accent.Mix(toward, amount)
	if contrast(accentText, out) >= 4.5 {
		return out
	}
	if contrast(accentText, accent) >= 4.5 {
		lo, hi := float32(0), amount
		for range 12 {
			mid := (lo + hi) / 2
			if contrast(accentText, accent.Mix(toward, mid)) >= 4.55 {
				lo = mid
			} else {
				hi = mid
			}
		}
		return accent.Mix(toward, lo)
	}
	pole := s.RGB(0, 0, 0)
	if contrast(s.RGB(255, 255, 255), accentText) > contrast(pole, accentText) {
		pole = s.RGB(255, 255, 255)
	}
	return mixForContrast(out, pole, accentText, 4.55)
}

func inactiveAccentFor(accentText s.Color) s.Color {
	if contrast(s.RGB(255, 255, 255), accentText) > contrast(s.RGB(0, 0, 0), accentText) {
		return s.Hex("#a8a29e")
	}
	return s.Hex("#6f6863")
}

// LightTheme returns the app's base light theme with warm neutrals, WCAG AA
// colors, and TextBody font size.
func LightTheme() ui.Theme {
	return baseTheme(false, "")
}

func baseTheme(dark bool, font string) ui.Theme {
	th := *ui.LightTheme()
	if dark {
		th = *ui.DarkTheme()
	}
	warmNeutrals(&th)
	legibleColors(&th)
	th.Font, th.FontSize = font, float32(TextBody)
	return th
}

type themeSpec struct {
	look         *themeLook
	highContrast bool
	textScale    float32
	font         string
}

// WatchTheme keeps the current window's theme synced with UseTheme, the
// system appearance, HighContrast and TextScale preferences, and font().
func WatchTheme(font func() string) {
	c := ui.Current()
	ui.Watch(func() themeSpec {
		f := ""
		if font != nil {
			f = font()
		}
		prefs := c.Preferences()
		return themeSpec{
			look:         activeLook.Get(),
			highContrast: prefs.HighContrast,
			textScale:    prefs.TextScale,
			font:         f,
		}
	}, func(spec, _ themeSpec) {
		// Leave Accent zero so OS accents never overwrite curated or custom theme accents.
		prefs := ui.Preferences{HighContrast: spec.highContrast, TextScale: spec.textScale}
		if spec.look != nil {
			th := spec.look.theme
			th.Font, th.FontSize = spec.font, float32(TextBody)
			c.SetTheme(th.WithPreferences(prefs))
			return
		}
		light := baseTheme(false, spec.font)
		dark := baseTheme(true, spec.font)
		c.SetThemes(light.WithPreferences(prefs), dark.WithPreferences(prefs))
	})
}

// ApplyTheme sets the window's theme and follows UseTheme and system
// appearance changes, with font ("" for the system's) and TextBody size.
func ApplyTheme(font string) {
	WatchTheme(func() string { return font })
}

// warmNeutrals gives a base theme the palette's warm grays in place of
// MyGo's cool ones, so the controls and the panels around them are of one
// family; HighContrast boosts borders and muted text via Theme.WithPreferences.
func warmNeutrals(t *ui.Theme) {
	if t.Dark {
		t.Background, t.Surface, t.SurfaceHover, t.SurfacePressed = s.Hex("#1a1918"), s.Hex("#252321"), s.Hex("#2e2b29"), s.Hex("#383532")
		t.Text = s.Hex("#f5f5f4")
		t.Border, t.TextMuted = s.Hex("#34312e"), s.Hex("#a8a29e")
		return
	}
	t.Surface, t.SurfaceHover, t.SurfacePressed = s.Hex("#f5f5f4"), s.Hex("#ebe9e7"), s.Hex("#dedad7")
	t.Text = s.Hex("#1c1917")
	t.Border, t.TextMuted = s.Hex("#e2dfdc"), s.Hex("#615b56")
}

// legibleColors gives a base theme colors that read as text, at 4.5 to 1
// on the window, a panel and the editor, where MyGo's are made for fills.
// The dark theme's accent is a light blue with dark text on it: no blue
// both carries white text and reads as text on a dark window. Its danger
// is as light, under text of OnDanger.
func legibleColors(t *ui.Theme) {
	if t.Dark {
		t.Accent, t.AccentHover, t.AccentPressed = s.Hex("#60a5fa"), s.Hex("#93c5fd"), s.Hex("#3b82f6")
		t.AccentText = legibleOn(t.Accent)
		t.InactiveAccent = inactiveAccentFor(t.AccentText)
		t.Danger = s.Hex("#f98080")
		return
	}
	t.Accent, t.AccentHover, t.AccentPressed = s.Hex("#1d4ed8"), s.Hex("#1e40af"), s.Hex("#1e3a8a")
	t.Selection, t.Focus = t.Accent.Alpha(0.25), t.Accent.Alpha(0.55)
	t.InactiveAccent = inactiveAccentFor(t.AccentText)
	t.Danger, t.Success, t.Warning = s.Hex("#b91c1c"), s.Hex("#166534"), s.Hex("#92400e")
}
