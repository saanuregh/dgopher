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
		"background": "#2e3440", "surface": "#3b4252", "surfaceHover": "#434c5e", "surfacePressed": "#4c566a",
		"border": "#4c566a", "text": "#eceff4", "textMuted": "#a3acbd", "accent": "#88c0d0", "accentText": "#2e3440",
		"danger": "#bf616a", "warning": "#ebcb8b", "success": "#a3be8c", "selection": "#5e81ac66", "focus": "#88c0d0",
		"sidebar": "#2b303b", "editor": "#2e3440", "lineNumber": "#616e88", "currentStatement": "#353c4a",
		"gridHeader": "#3b4252", "muted": "#a3acbd", "null": "#616e88",
		"keyword": "#81a1c1", "string": "#a3be8c", "number": "#b48ead", "comment": "#616e88",
		"quotedIdentifier": "#8fbcbb", "parameter": "#d08770", "operator": "#d8dee9",
	}},
	{Name: "Dracula", Base: "dark", Colors: map[string]string{
		"background": "#282a36", "surface": "#343746", "surfaceHover": "#3e4152", "surfacePressed": "#44475a",
		"border": "#44475a", "text": "#f8f8f2", "textMuted": "#9ea8c7", "accent": "#bd93f9", "accentText": "#282a36",
		"danger": "#ff5555", "warning": "#f1fa8c", "success": "#50fa7b", "selection": "#44475acc", "focus": "#bd93f9",
		"sidebar": "#21222c", "editor": "#282a36", "lineNumber": "#6272a4", "currentStatement": "#2f3242",
		"gridHeader": "#343746", "muted": "#9ea8c7", "null": "#6272a4",
		"keyword": "#ff79c6", "string": "#f1fa8c", "number": "#bd93f9", "comment": "#6272a4",
		"quotedIdentifier": "#8be9fd", "parameter": "#ffb86c", "operator": "#f8f8f2",
	}},
	{Name: "Solarized Light", Base: "light", Colors: map[string]string{
		"background": "#fdf6e3", "surface": "#eee8d5", "surfaceHover": "#e6dfca", "surfacePressed": "#ddd6c1",
		"border": "#d6cdb5", "text": "#586e75", "textMuted": "#839496", "accent": "#268bd2", "accentText": "#fdf6e3",
		"danger": "#dc322f", "warning": "#b58900", "success": "#859900", "selection": "#268bd233", "focus": "#268bd2",
		"sidebar": "#eee8d5", "editor": "#fdf6e3", "lineNumber": "#93a1a1", "currentStatement": "#f5eedb",
		"gridHeader": "#eee8d5", "muted": "#839496", "null": "#93a1a1",
		"keyword": "#859900", "string": "#2aa198", "number": "#d33682", "comment": "#93a1a1",
		"quotedIdentifier": "#268bd2", "parameter": "#cb4b16", "operator": "#657b83",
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
	warmNeutrals(&th, false)
	legibleColors(&th)
	pal.Syntax = maps.Clone(pal.Syntax)
	for name, value := range t.Colors {
		themeColors[name](&th, &pal, s.Hex(value))
	}
	// Hovered and pressed, as the accent the theme gave.
	if _, ok := t.Colors["accent"]; ok {
		th.AccentHover, th.AccentPressed = th.Accent.Mix(th.Text, 0.12), th.Accent.Mix(th.Text, 0.24)
		// A theme that gives an accent and no text for it gets the text
		// that reads on it, not the base's, made for the base's accent.
		if _, ok := t.Colors["accentText"]; !ok {
			th.AccentText = legibleOn(th.Accent)
		}
	}
	// Keep inactive primary controls legible against the theme's AccentText.
	if _, ok := t.Colors["inactiveAccent"]; !ok {
		th.InactiveAccent = inactiveAccentFor(th.AccentText)
	}
	activeLook.Set(&themeLook{theme: th, pal: pal})
}

func inactiveAccentFor(accentText s.Color) s.Color {
	if luminance(accentText) < 0.5 {
		return s.Hex("#a8a29e")
	}
	return s.Hex("#6f6863")
}

func baseTheme(dark, highContrast bool, font string) ui.Theme {
	th := *ui.LightTheme()
	if dark {
		th = *ui.DarkTheme()
	}
	warmNeutrals(&th, highContrast)
	legibleColors(&th)
	th.Font, th.FontSize = font, TextBody
	return th
}

type themeSpec struct {
	look         *themeLook
	highContrast bool
	font         string
}

// WatchTheme keeps the current window's theme synced with UseTheme, the
// system appearance and HighContrast preference, and font().
func WatchTheme(font func() string) {
	c := ui.Current()
	ui.Watch(func() themeSpec {
		f := ""
		if font != nil {
			f = font()
		}
		return themeSpec{
			look:         activeLook.Get(),
			highContrast: c.Preferences().HighContrast,
			font:         f,
		}
	}, func(spec, _ themeSpec) {
		if spec.look != nil {
			th := spec.look.theme
			th.Font, th.FontSize = spec.font, TextBody
			c.SetTheme(&th)
			return
		}
		light := baseTheme(false, spec.highContrast, spec.font)
		dark := baseTheme(true, spec.highContrast, spec.font)
		c.SetThemes(&light, &dark)
	})
}

// ApplyTheme sets the window's theme and follows UseTheme and system
// appearance changes, with font ("" for the system's) and TextBody size.
func ApplyTheme(font string) {
	WatchTheme(func() string { return font })
}

// warmNeutrals gives a base theme the palette's warm grays in place of
// MyGo's cool ones, so the controls and the panels around them are of one
// family; with the desktop's higher contrast asked for, its borders and
// muted text stay as the toolkit made them.
func warmNeutrals(t *ui.Theme, highContrast bool) {
	if t.Dark {
		t.Background, t.Surface, t.SurfaceHover, t.SurfacePressed = s.Hex("#1a1918"), s.Hex("#252321"), s.Hex("#2e2b29"), s.Hex("#383532")
		t.Text = s.Hex("#f5f5f4")
		if !highContrast {
			t.Border, t.TextMuted = s.Hex("#34312e"), s.Hex("#a8a29e")
		}
		return
	}
	t.Surface, t.SurfaceHover, t.SurfacePressed = s.Hex("#f5f5f4"), s.Hex("#ebe9e7"), s.Hex("#dedad7")
	t.Text = s.Hex("#1c1917")
	if !highContrast {
		t.Border, t.TextMuted = s.Hex("#e2dfdc"), s.Hex("#6f6863")
	}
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
		t.Danger = s.Hex("#f87171")
		return
	}
	t.InactiveAccent = inactiveAccentFor(t.AccentText)
	t.Danger, t.Success, t.Warning = s.Hex("#d11f1f"), s.Hex("#15803d"), s.Hex("#b45309")
}
