// Package widgets holds what every view shares: the palette, icons, small
// controls and text helpers.
package widgets

import (
	"fmt"
	"math"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/sqltext"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Palette is the colors the app adds to the theme's. Text in them reads
// at 4.5 to 1 on what it is drawn on, line numbers at 3 to 1, which
// TestThemeContrast holds them to.
type Palette struct {
	Sidebar  s.Color
	EditorBg s.Color
	// CurrentStatement is behind the statement a run would send.
	CurrentStatement s.Color
	LineNumber       s.Color
	GridHeader       s.Color
	PinnedCell       s.Color
	GridLine         s.Color
	CellSelected     s.Color
	Null             s.Color
	Modified         s.Color // a cell changed and not yet applied
	Inserted         s.Color
	Deleted          s.Color
	Muted            s.Color
	Hover            s.Color
	Syntax           map[sqltext.Kind]s.Color
}

var lightPalette = Palette{
	Sidebar:          s.Hex("#f5f5f4"),
	EditorBg:         s.Hex("#ffffff"),
	CurrentStatement: s.Hex("#f4f7fd"),
	LineNumber:       s.Hex("#948e8a"),
	GridHeader:       s.Hex("#f5f5f4"),
	PinnedCell:       s.Hex("#f9f9f8"),
	GridLine:         s.RGBA(0, 0, 0, 0.07),
	CellSelected:     s.RGBA(29, 78, 216, 0.16),
	Null:             s.Hex("#736c67"),
	Modified:         s.RGBA(234, 179, 8, 0.25),
	Inserted:         s.RGBA(34, 197, 94, 0.18),
	Deleted:          s.RGBA(239, 68, 68, 0.16),
	Muted:            s.Hex("#615b56"),
	Hover:            s.RGBA(0, 0, 0, 0.05),
	Syntax: map[sqltext.Kind]s.Color{
		sqltext.Keyword:     s.Hex("#7c3aed"),
		sqltext.String:      s.Hex("#15803d"),
		sqltext.Number:      s.Hex("#c2410c"),
		sqltext.Comment:     s.Hex("#736c67"),
		sqltext.QuotedIdent: s.Hex("#0e7490"),
		sqltext.Param:       s.Hex("#be185d"),
		sqltext.Operator:    s.Hex("#57534e"),
	},
}

var darkPalette = Palette{
	// The chrome a step darker than the work, which comes forward.
	Sidebar:          s.Hex("#141312"),
	EditorBg:         s.Hex("#1a1918"),
	CurrentStatement: s.Hex("#1f2229"),
	LineNumber:       s.Hex("#706b66"),
	GridHeader:       s.Hex("#1f1d1b"),
	PinnedCell:       s.Hex("#1d1b1a"),
	GridLine:         s.RGBA(255, 255, 255, 0.07),
	CellSelected:     s.RGBA(96, 165, 250, 0.22),
	Null:             s.Hex("#948e89"),
	Modified:         s.RGBA(234, 179, 8, 0.22),
	Inserted:         s.RGBA(34, 197, 94, 0.20),
	Deleted:          s.RGBA(239, 68, 68, 0.22),
	Muted:            s.Hex("#a8a29e"),
	Hover:            s.RGBA(255, 255, 255, 0.06),
	Syntax: map[sqltext.Kind]s.Color{
		sqltext.Keyword:     s.Hex("#c4b5fd"),
		sqltext.String:      s.Hex("#86efac"),
		sqltext.Number:      s.Hex("#fdba74"),
		sqltext.Comment:     s.Hex("#948e89"),
		sqltext.QuotedIdent: s.Hex("#67e8f9"),
		sqltext.Param:       s.Hex("#f9a8d4"),
		sqltext.Operator:    s.Hex("#d6d3d1"),
	},
}

var (
	lightPaletteHC = highContrastPalette(lightPalette, s.Hex("#1c1917"))
	darkPaletteHC  = highContrastPalette(darkPalette, s.Hex("#f5f5f4"))
)

// highContrastPalette boosts low-emphasis palette colors 40% toward text,
// matching MyGo's Theme.WithPreferences HighContrast adjustment.
func highContrastPalette(pal Palette, text s.Color) Palette {
	pal.Muted = pal.Muted.Mix(text, 0.4)
	pal.Null = pal.Null.Mix(text, 0.4)
	pal.LineNumber = pal.LineNumber.Mix(text, 0.4)
	pal.GridLine = text.Alpha(0.18)
	return pal
}

func basePalette(dark, hc bool) *Palette {
	if dark {
		if hc {
			return &darkPaletteHC
		}
		return &darkPalette
	}
	if hc {
		return &lightPaletteHC
	}
	return &lightPalette
}

// PaletteFor is the palette of c's current theme: the active custom theme's,
// else c's light or dark palette, boosted when HighContrast is active.
// Capture c := ui.Current() when building a view and call PaletteFor(c)
// inside style or text bindings, which may re-run when a signal changes
// outside a window handler.
func PaletteFor(c *ui.Context) *Palette {
	hc := c.Preferences().HighContrast
	if lk := activeLook.Get(); lk != nil {
		return lk.palette(hc)
	}
	return basePalette(c.Theme().Dark, hc)
}

// PaletteOf is PaletteFor(ui.Current()): the palette of the current theme.
// Call it inside ui.Watch, ui.Effect, or a view body where ui.Current() is
// active; inside style or text bindings, capture c := ui.Current() and call
// PaletteFor(c) instead.
func PaletteOf() *Palette {
	return PaletteFor(ui.Current())
}

// PaletteIn returns the active palette during a Draw callback without
// subscribing, using p.Theme() and p.Preferences() to follow the painted theme.
func PaletteIn(p *ui.Painter) *Palette {
	hc := p.Preferences().HighContrast
	if lk := activeLook.Peek(); lk != nil {
		return lk.palette(hc)
	}
	return basePalette(p.Theme().Dark, hc)
}

// MutedColor, HoverColor, SidebarColor and EditorBgColor return reactive
// color getters bound to the current window context, suitable for passing to
// style attributes such as s.TextColor(widgets.MutedColor()) or
// s.Background(widgets.SidebarColor()). MutedColor reads Theme().TextMuted so
// it tracks HighContrast and ui.Themed scopes.
func MutedColor() func() s.Color {
	c := ui.Current()
	return func() s.Color { return c.Theme().TextMuted }
}
func HoverColor() func() s.Color {
	c := ui.Current()
	return func() s.Color { return PaletteFor(c).Hover }
}
func SidebarColor() func() s.Color {
	c := ui.Current()
	return func() s.Color { return PaletteFor(c).Sidebar }
}
func EditorBgColor() func() s.Color {
	c := ui.Current()
	return func() s.Color { return PaletteFor(c).EditorBg }
}

func hoverBg() s.Attr {
	c := ui.Current()
	return s.Dynamic(func() s.Attr { return s.Hover(s.Background(PaletteFor(c).Hover)) })
}

// BoolValue is a bool or a reactive source of one.
type BoolValue interface {
	bool | func() bool | *ui.Signal[bool] | *ui.Memo[bool]
}

func readBool[V BoolValue](v V) func() bool {
	switch x := any(v).(type) {
	case bool:
		return func() bool { return x }
	case func() bool:
		return x
	case *ui.Signal[bool]:
		return x.Get
	case *ui.Memo[bool]:
		return x.Get
	}
	return func() bool { return false }
}

func stringReader[V ui.StringValue](v V) (get func() string, dynamic bool) {
	switch x := any(v).(type) {
	case string:
		return func() string { return x }, false
	case func() string:
		return x, true
	case *ui.Signal[string]:
		return x.Get, true
	case *ui.Memo[string]:
		return x.Get, true
	case *ui.Async[string]:
		return x.Get, true
	}
	return func() string { return "" }, false
}

// EnvColor is the color of a connection: its own, or its environment's.
func EnvColor(cfg *db.Config) s.Color {
	// A color from a shared project file may be malformed, which ui.Hex
	// would panic on.
	if db.ValidColor(cfg.Color) {
		return s.Hex(cfg.Color)
	}
	return EnvironmentColor(cfg.Env)
}

// HexColor writes an opaque color as a connection keeps it: #rrggbb.
func HexColor(c s.Color) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// ChosenRowsTheme returns a copy of prev with row selection tinted instead of
// solid accent, matching ChosenRows.
func ChosenRowsTheme(prev *ui.Theme) ui.Theme {
	t := *prev
	t.Accent, t.AccentText = chosenTint(prev), prev.Text
	t.InactiveAccent = inactiveTint(prev)
	return t
}

// ChosenRows builds lists whose chosen row is tinted with the accent
// rather than filled with it, its text and icons in their own colors: the
// choice shows without outshouting the work, as in Linear's, Zed's and the
// macOS sidebars. Lists' rows are what take the accent from the theme
// here, so build nothing else in build that would.
func ChosenRows(build func()) ui.Element {
	c := ui.Current()
	return ui.Themed(func() *ui.Theme {
		t := ChosenRowsTheme(c.Theme())
		return &t
	}).Style(s.Background(s.Transparent), s.Grow(1), s.MinHeight(0)).Children(build)
}

// ChosenRowsElsewhereTheme returns a copy of prev with a faint selection tint
// for an inactive list beside the active one, matching ChosenRowsElsewhere.
func ChosenRowsElsewhereTheme(prev *ui.Theme) ui.Theme {
	t := *prev
	faint := prev.Text.Alpha(0.07)
	if !prev.Dark {
		faint = prev.Text.Alpha(0.05)
	}
	t.Accent, t.AccentText, t.InactiveAccent = faint, prev.Text, faint
	return t
}

// ChosenRowsElsewhere is ChosenRows for a list beside the one worked in,
// as one of a sidebar's two: its chosen row keeps a faint tint, so that
// of two rows chosen, one reads as the current one.
func ChosenRowsElsewhere(build func()) ui.Element {
	c := ui.Current()
	return ui.Themed(func() *ui.Theme {
		t := ChosenRowsElsewhereTheme(c.Theme())
		return &t
	}).Style(s.Background(s.Transparent), s.Grow(1), s.MinHeight(0)).Children(build)
}

// RowSecondaryColor returns a reactive color getter for secondary metadata in a
// list row: stepped toward Text while selected so it stays legible on selection
// tints, and TextMuted otherwise.
func RowSecondaryColor(selected func() bool) func() s.Color {
	c := ui.Current()
	return func() s.Color {
		th := c.Theme()
		if selected != nil && selected() {
			return th.Text.Mix(th.TextMuted, 0.25)
		}
		return th.TextMuted
	}
}

// WindowTheme returns a reactive getter for the theme at the call site,
// evaluated eagerly so an inner ChosenRows ui.Themed scope cannot shadow its
// Accent when children read it during build.
func WindowTheme() func() *ui.Theme {
	c := ui.Current()
	m := ui.NewMemo(func() *ui.Theme { return c.Theme() })
	_ = m.Peek()
	return m.Get
}

// WindowAccent returns a reactive getter for the window's Accent color at
// the call site, unaffected by an inner ChosenRows scope.
func WindowAccent() func() s.Color {
	th := WindowTheme()
	return func() s.Color { return th().Accent }
}

// ChosenRow is the tint behind a chosen row, for rows painted by hand.
func ChosenRow() s.Color { return ChosenRowFor(ui.Current()) }

// ChosenRowFor is ChosenRow for a captured build context c, safe inside
// reactive style closures.
func ChosenRowFor(c *ui.Context) s.Color { return chosenTint(c.Theme()) }

// inactiveTint is the chosen row's tint in a window that is not in front:
// gray, kept faint enough for muted text to hold WCAG AA contrast over it.
func inactiveTint(t *ui.Theme) s.Color {
	return t.Text.Alpha(0.14)
}

func chosenTint(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Accent.Alpha(0.18)
	}
	return t.Accent.Alpha(0.14)
}

// SafetyColor is the color of where a connection's statements run: on
// staging and production, the environment's whatever the connection's
// own, which a shared project file may set; elsewhere, EnvColor.
func SafetyColor(cfg *db.Config) s.Color {
	if cfg.Env == db.Staging || cfg.Env == db.Production {
		return EnvironmentColor(cfg.Env)
	}
	return EnvColor(cfg)
}

func EnvironmentColor(e db.Environment) s.Color {
	switch e {
	case db.Production:
		return s.Hex("#dc2626")
	case db.Staging:
		return s.Hex("#d97706")
	}
	return s.Hex("#16a34a")
}

// LabelFill is col darkened until white text on it reads as WCAG AA asks
// (4.5:1), for a label filled with an environment's or a connection's
// color: the hue stays, so production still reads as red.
func LabelFill(col s.Color) s.Color {
	for i := 0; i < 20 && contrastWithWhite(col) < 4.5; i++ {
		col = col.Mix(s.RGB(0, 0, 0), 0.06)
	}
	return col
}

// LabelInk is col for text on bg, lightened on a dark bg or darkened on
// a light one until it reads as WCAG AA asks (4.5:1), as LabelFill is
// for a fill under white text: production's name stays red, and legible.
func LabelInk(col, bg s.Color) s.Color {
	if contrast(col, bg) >= 4.5 {
		return col
	}
	toward := s.RGB(0, 0, 0)
	if contrast(s.RGB(255, 255, 255), bg) > contrast(toward, bg) {
		toward = s.RGB(255, 255, 255)
	}
	return mixForContrast(col, toward, bg, 4.55)
}

func mixForContrast(col, toward, against s.Color, target float64) s.Color {
	lo, hi := float32(0), float32(1)
	for range 12 {
		mid := (lo + hi) / 2
		if contrast(col.Mix(toward, mid), against) >= target {
			hi = mid
		} else {
			lo = mid
		}
	}
	return col.Mix(toward, hi)
}

// EnvironmentLabel is the fill and ink of a label in an environment's
// color col on bg: staging and production solid, so that they stand out
// the more; development a tint of it.
func EnvironmentLabel(e db.Environment, col, bg s.Color) (fill, ink s.Color) {
	if e == db.Staging || e == db.Production {
		return LabelFill(col), s.RGB(255, 255, 255)
	}
	return TintNotice(col), LabelInk(col, bg.Mix(s.RGB(col.R, col.G, col.B), tintNotice))
}

// contrastWithWhite is the WCAG contrast ratio of white text on col.
func contrastWithWhite(col s.Color) float64 { return contrast(s.RGB(255, 255, 255), col) }

// contrast is the WCAG contrast ratio of a and b.
func contrast(a, b s.Color) float64 {
	la, lb := luminance(a), luminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

// luminance is a color's WCAG relative luminance, its alpha left out.
func luminance(col s.Color) float64 {
	lin := func(v uint8) float64 {
		c := float64(v) / 255
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(col.R) + 0.7152*lin(col.G) + 0.0722*lin(col.B)
}

// EngineColor tints an engine's icon.
func EngineColor(e db.Engine) s.Color { return s.Hex(e.ColorHex()) }

var monoFont = ui.NewSignal(DefaultMonoFont)

// MonoFont returns the reactive monospaced font family of the editor and grids:
// the user's choice, or DefaultMonoFont. Pass widgets.MonoFont directly to
// style.Font so elements update when EditorFontFamily changes.
func MonoFont() string { return monoFont.Get() }

// MonoFontPeek returns the current monospaced font family without subscribing.
func MonoFontPeek() string { return monoFont.Peek() }

// SetMonoFont sets the monospaced font family, falling back to DefaultMonoFont
// when family is empty or whitespace.
func SetMonoFont(family string) {
	family = strings.TrimSpace(family)
	if family == "" {
		family = DefaultMonoFont
	}
	if monoFont.Peek() != family {
		monoFont.Set(family)
	}
}

// DefaultMonoFont is the system's monospaced family.
const DefaultMonoFont = "monospace"

func backdropColor(dark, picker bool) s.Color {
	switch {
	case dark && picker:
		return s.RGBA(0, 0, 0, 0.25)
	case dark:
		return s.RGBA(0, 0, 0, 0.4)
	case picker:
		return s.RGBA(0, 0, 0, 0.10)
	}
	return s.RGBA(0, 0, 0, 0.18)
}

// EngineBadge is an engine's mark: its two letters on its color, which
// tell a PostgreSQL connection from a ClickHouse one at a glance, where a
// tinted icon of one shape for all did not. Not lit, as for a connection
// that is not open, it is gray.
func EngineBadge[V BoolValue](e db.Engine, lit V) ui.Element {
	c := ui.Current()
	isLit := readBool(lit)
	litFill := EngineColor(e)
	litInk := legibleOn(litFill)
	fill := func() s.Color {
		if isLit() {
			return litFill
		}
		return s.Palette.Text.Alpha(0.10)
	}
	ink := func() s.Color {
		if isLit() {
			return litInk
		}
		return PaletteFor(c).Muted
	}
	return letterBadge(e.Mark(), e.Label(), fill, ink)
}

// letterBadge is a badge of two letters, as an engine's, named label.
func letterBadge[F, I s.ColorValue](mark, label string, fill F, ink I) ui.Element {
	b := ui.Box().Style(s.Width(20), s.Height(15), s.Radius(RadiusSmall), s.Background(fill), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(label)
	b.Children(func() {
		ui.Text(mark).Style(s.FontSize(float32(TextMark)), s.FontWeight(700), s.LetterSpacing(0.2), s.TextColor(ink))
	})
	return b
}

// badgeCornerNotch masks a circular corner notch out of a 20×15 letterBadge
// around the 7×7 dot centered at (21, 15) inside the 26×20 badge box.
var badgeCornerNotch = ui.Mask{
	Image: ui.RadialGradient{
		Center: ui.Point{X: 21.0 / 20.0, Y: 14.0 / 15.0},
		Radius: 5.0,
		Stops: []ui.GradientStop{
			{Color: s.Transparent, At: 0.88},
			{Color: s.RGB(0, 0, 0), At: 1.0},
		},
	},
}

func notchedBadge(badge func() ui.Element, dot func()) ui.Element {
	box := ui.Box().Style(s.Width(26), s.Height(20), s.NoShrink(true))
	box.Children(func() {
		badge().Style(s.Position(s.Absolute), s.Left(0), s.Top(1)).Mask(badgeCornerNotch)
		ui.Box().Style(s.Position(s.Absolute), s.Right(0), s.Bottom(0), s.Width(10), s.Height(10), s.Align(s.Center), s.Justify(s.Center)).Children(dot)
	})
	return box
}

// StorageBadge is a storage credential's mark, drawn as ConnBadge draws a
// connection's: two letters, as S3 or GS, gray, since a credential is
// never connected, with the dot of its environment's color on the corner.
// label names it.
func StorageBadge(mark, label string, env db.Environment) ui.Element {
	return notchedBadge(
		func() ui.Element {
			return letterBadge(mark, label, s.Palette.Text.Alpha(0.10), MutedColor())
		},
		func() {
			ui.Box().Style(s.Width(7), s.Height(7), s.Radius(RadiusRound), s.Background(EnvironmentColor(env)))
		},
	)
}

// ConnBadge is a connection's engine badge with the connection's dot on
// its corner, as a person's picture carries their presence: one mark
// before the name says what the connection is and how it stands, where a
// dot and an icon side by side took the room of two. The dot is on the
// corner, past the letters: over them, PG read as PC. status returns the
// connection's reactive status (nil reads cn.Status once).
func ConnBadge(cn *connection.Conn, status func() connection.Status) ui.Element {
	if status == nil {
		status = func() connection.Status { return cn.Status }
	}
	return notchedBadge(
		func() ui.Element {
			return EngineBadge(cn.Config.Engine, func() bool { return status() == connection.StatusConnected })
		},
		func() {
			ConnDot(cn, status)
		},
	)
}

// ConnState shows how a connection stands: its dot, with a warning when
// it failed. status returns the connection's reactive status (nil reads
// cn.Status once).
func ConnState(cn *connection.Conn, status func() connection.Status) {
	if status == nil {
		status = func() connection.Status { return cn.Status }
	}
	ConnDot(cn, status)
	ui.Show(func() bool { return status() == connection.StatusFailed }, func() {
		ui.Icon(IconAlert).Style(s.FontSize(IconSmall), s.TextColor(s.Palette.Danger))
	})
}

// ConnDot is a connection's dot, in its color: filled while the
// connection is open, a ring while it is not, and a ring filling and
// emptying while it connects, the work going on where its result shows.
// status returns the connection's reactive status (nil reads cn.Status once).
func ConnDot(cn *connection.Conn, status func() connection.Status) ui.Element {
	if status == nil {
		status = func() connection.Status { return cn.Status }
	}
	c := ui.Current()
	pulsing := func() bool {
		return status() == connection.StatusConnecting && !c.Preferences().ReduceMotion
	}
	dot := ui.Box().Style(
		s.Width(7), s.Height(7), s.Radius(RadiusRound),
		s.Dynamic(func() s.Attr {
			col := EnvColor(&cn.Config)
			switch status() {
			case connection.StatusConnected:
				return s.Background(col)
			case connection.StatusConnecting:
				if c.Preferences().ReduceMotion {
					return s.Of(s.Background(col.Alpha(0.5)), s.BorderWidth(1.5), s.BorderColor(col))
				}
				return s.Attr{}
			default:
				return s.Of(s.BorderWidth(1.5), s.BorderColor(col))
			}
		}),
	)
	dot.Children(func() {
		ui.Show(pulsing, func() {
			// Painted from the clock: the frames it takes only paint.
			ui.Box().Style(s.Width(7), s.Height(7)).Draw(func(p *ui.Painter, r ui.Rect) {
				p.AnimationFrameRate(pulseFrameRate)
				col := EnvColor(&cn.Config)
				phase := float64(p.Now().UnixMilli()%connectPulse) / connectPulse
				fill := 0.5 - 0.5*math.Cos(2*math.Pi*phase)
				p.Fill(r, col.Alpha(float32(fill)), r.W/2)
				p.Border(r, col, 1.5, r.W/2)
			})
		})
	})
	return dot
}

// connectPulse is how long, in milliseconds, a connecting dot takes to
// fill and empty: slow enough to read as waiting, not as an alarm.
const connectPulse = 1200

// pulseFrameRate is the frames a second of the slow, soft animations, the
// connecting dot and the skeleton's light, which look as smooth at it as
// at the display's rate and cost less power.
const pulseFrameRate = 30

// OnDanger is the color of text on a fill of the theme's Danger, as a
// button that destroys.
func OnDanger(t *ui.Theme) s.Color { return legibleOn(t.Danger) }

// legibleOn is the color of text on a fill: white, or the dark of a dark
// window, whichever reads better on it. A light fill, as the dark
// theme's accent, takes dark text.
func legibleOn(fill s.Color) s.Color {
	white, dark := s.RGB(255, 255, 255), s.Hex("#1a1918")
	if contrast(dark, fill) > contrast(white, fill) {
		return dark
	}
	return white
}
