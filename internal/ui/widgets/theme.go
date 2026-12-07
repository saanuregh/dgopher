// Package widgets holds what every view shares: the palette, icons, small
// controls and text helpers.
package widgets

import (
	"fmt"
	"math"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/sqltext"

	"github.com/egoist/mygo/ui"
)

// Palette is the colors the app adds to the theme's. Text in them reads
// at 4.5 to 1 on what it is drawn on, line numbers at 3 to 1, which
// TestBuiltInThemesMeetContrast holds them to.
type Palette struct {
	Sidebar  ui.Color
	EditorBg ui.Color
	// CurrentStatement is behind the statement a run would send.
	CurrentStatement ui.Color
	LineNumber       ui.Color
	GridHeader       ui.Color
	GridLine         ui.Color
	CellSelected     ui.Color
	Null             ui.Color
	Modified         ui.Color // a cell changed and not yet applied
	Inserted         ui.Color
	Deleted          ui.Color
	Muted            ui.Color
	Hover            ui.Color
	Syntax           map[sqltext.Kind]ui.Color
}

var lightPalette = Palette{
	Sidebar:          ui.Hex("#f5f5f4"),
	EditorBg:         ui.Hex("#ffffff"),
	CurrentStatement: ui.Hex("#f4f7fd"),
	LineNumber:       ui.Hex("#948e8a"),
	GridHeader:       ui.Hex("#f5f5f4"),
	GridLine:         ui.RGBA(0, 0, 0, 0.07),
	CellSelected:     ui.RGBA(37, 99, 235, 0.16),
	Null:             ui.Hex("#736c67"),
	Modified:         ui.RGBA(234, 179, 8, 0.25),
	Inserted:         ui.RGBA(34, 197, 94, 0.18),
	Deleted:          ui.RGBA(239, 68, 68, 0.16),
	Muted:            ui.Hex("#6f6863"),
	Hover:            ui.RGBA(0, 0, 0, 0.05),
	Syntax: map[sqltext.Kind]ui.Color{
		sqltext.Keyword:     ui.Hex("#7c3aed"),
		sqltext.String:      ui.Hex("#15803d"),
		sqltext.Number:      ui.Hex("#c2410c"),
		sqltext.Comment:     ui.Hex("#736c67"),
		sqltext.QuotedIdent: ui.Hex("#0e7490"),
		sqltext.Param:       ui.Hex("#be185d"),
		sqltext.Operator:    ui.Hex("#57534e"),
	},
}

var darkPalette = Palette{
	// The chrome a step darker than the work, which comes forward.
	Sidebar:          ui.Hex("#141312"),
	EditorBg:         ui.Hex("#1a1918"),
	CurrentStatement: ui.Hex("#1f2229"),
	LineNumber:       ui.Hex("#706b66"),
	GridHeader:       ui.Hex("#1f1d1b"),
	GridLine:         ui.RGBA(255, 255, 255, 0.07),
	CellSelected:     ui.RGBA(96, 165, 250, 0.22),
	Null:             ui.Hex("#948e89"),
	Modified:         ui.RGBA(234, 179, 8, 0.22),
	Inserted:         ui.RGBA(34, 197, 94, 0.20),
	Deleted:          ui.RGBA(239, 68, 68, 0.22),
	Muted:            ui.Hex("#a8a29e"),
	Hover:            ui.RGBA(255, 255, 255, 0.06),
	Syntax: map[sqltext.Kind]ui.Color{
		sqltext.Keyword:     ui.Hex("#c4b5fd"),
		sqltext.String:      ui.Hex("#86efac"),
		sqltext.Number:      ui.Hex("#fdba74"),
		sqltext.Comment:     ui.Hex("#948e89"),
		sqltext.QuotedIdent: ui.Hex("#67e8f9"),
		sqltext.Param:       ui.Hex("#f9a8d4"),
		sqltext.Operator:    ui.Hex("#d6d3d1"),
	},
}

// PaletteOf is the palette of the frame's theme: the one in use, else
// the window's darkness's.
func PaletteOf(c *ui.Context) *Palette {
	if look != nil {
		return &look.pal
	}
	if c.Theme().Dark {
		return &darkPalette
	}
	return &lightPalette
}

// EnvColor is the color of a connection: its own, or its environment's.
func EnvColor(cfg *db.Config) ui.Color {
	// A color from a shared project file may be malformed, which ui.Hex
	// would panic on.
	if db.ValidColor(cfg.Color) {
		return ui.Hex(cfg.Color)
	}
	return EnvironmentColor(cfg.Env)
}

// HexColor writes an opaque color as a connection keeps it: #rrggbb.
func HexColor(c ui.Color) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// ChosenRows builds lists whose chosen row is tinted with the accent
// rather than filled with it, its text and icons in their own colors: the
// choice shows without outshouting the work, as in Linear's, Zed's and the
// macOS sidebars. Lists' rows are what take the accent from the theme
// here, so build nothing else in build that would.
func ChosenRows(c *ui.Context, build func()) {
	prev := c.Theme()
	t := *prev
	t.Accent, t.AccentText = ChosenRow(c), prev.Text
	t.InactiveAccent = inactiveTint(prev)
	c.SetTheme(&t)
	defer c.SetTheme(prev)
	build()
}

// ChosenRowsElsewhere is ChosenRows for a list beside the one worked in,
// as one of a sidebar's two: its chosen row keeps a faint tint, so that
// of two rows chosen, one reads as the current one.
func ChosenRowsElsewhere(c *ui.Context, build func()) {
	prev := c.Theme()
	t := *prev
	faint := prev.Text.Alpha(0.07)
	if !prev.Dark {
		faint = prev.Text.Alpha(0.05)
	}
	t.Accent, t.AccentText, t.InactiveAccent = faint, prev.Text, faint
	c.SetTheme(&t)
	defer c.SetTheme(prev)
	build()
}

// ChosenCells is a table's theme with chosen cells in tint over bg, the
// table's background, as ChosenRows has rows: opaque, so the
// lines the table draws in its accent, as a column's resize edge, still
// show, in the tint's color.
func ChosenCells(t ui.Theme, bg, tint ui.Color) ui.Theme {
	t.Accent = bg.Mix(ui.RGB(tint.R, tint.G, tint.B), float32(tint.A)/255)
	t.InactiveAccent = bg.Mix(t.Text, float32(tint.A)/255)
	t.AccentText = t.Text
	return t
}

// ChosenRow is the tint behind a chosen row, for rows painted by hand.
func ChosenRow(c *ui.Context) ui.Color { return chosenTint(c.Theme()) }

// inactiveTint is the chosen row's tint in a window that is not in front:
// gray, as strong as the accent's. Left to MyGo, the accent fades to a gray
// dark enough for text on it, much darker than the tint.
func inactiveTint(t *ui.Theme) ui.Color {
	if t.Dark {
		return t.Text.Alpha(0.24)
	}
	return t.Text.Alpha(0.14)
}

func chosenTint(t *ui.Theme) ui.Color {
	if t.Dark {
		return t.Accent.Alpha(0.24)
	}
	return t.Accent.Alpha(0.14)
}

// SafetyColor is the color of where a connection's statements run: on
// staging and production, the environment's whatever the connection's
// own, which a shared project file may set; elsewhere, EnvColor.
func SafetyColor(cfg *db.Config) ui.Color {
	if cfg.Env == db.Staging || cfg.Env == db.Production {
		return EnvironmentColor(cfg.Env)
	}
	return EnvColor(cfg)
}

func EnvironmentColor(e db.Environment) ui.Color {
	switch e {
	case db.Production:
		return ui.Hex("#dc2626")
	case db.Staging:
		return ui.Hex("#d97706")
	}
	return ui.Hex("#16a34a")
}

// LabelFill is col darkened until white text on it reads as WCAG AA asks
// (4.5:1), for a label filled with an environment's or a connection's
// color: the hue stays, so production still reads as red.
func LabelFill(col ui.Color) ui.Color {
	for i := 0; i < 20 && contrastWithWhite(col) < 4.5; i++ {
		col = col.Mix(ui.RGB(0, 0, 0), 0.06)
	}
	return col
}

// LabelInk is col for text on bg, lightened on a dark bg or darkened on
// a light one until it reads as WCAG AA asks (4.5:1), as LabelFill is
// for a fill under white text: production's name stays red, and legible.
func LabelInk(col, bg ui.Color) ui.Color {
	toward := ui.RGB(0, 0, 0)
	if luminance(bg) < 0.5 {
		toward = ui.RGB(255, 255, 255)
	}
	for i := 0; i < 20 && contrast(col, bg) < 4.5; i++ {
		col = col.Mix(toward, 0.08)
	}
	return col
}

// EnvironmentLabel is the fill and ink of a label in an environment's
// color col on bg: staging and production solid, so that they stand out
// the more; development a tint of it.
func EnvironmentLabel(e db.Environment, col, bg ui.Color) (fill, ink ui.Color) {
	if e == db.Staging || e == db.Production {
		return LabelFill(col), ui.RGB(255, 255, 255)
	}
	return TintNotice(col), LabelInk(col, bg.Mix(ui.RGB(col.R, col.G, col.B), tintNotice))
}

// contrastWithWhite is the WCAG contrast ratio of white text on col.
func contrastWithWhite(col ui.Color) float64 { return contrast(ui.RGB(255, 255, 255), col) }

// contrast is the WCAG contrast ratio of a and b.
func contrast(a, b ui.Color) float64 {
	la, lb := luminance(a), luminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

// luminance is a color's WCAG relative luminance, its alpha left out.
func luminance(col ui.Color) float64 {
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
func EngineColor(e db.Engine) ui.Color { return ui.Hex(e.ColorHex()) }

// MonoFont is the family of the editor's and the grids' text: the user's,
// or the system's monospaced one.
var MonoFont = DefaultMonoFont

// DefaultMonoFont is the system's monospaced family.
const DefaultMonoFont = "monospace"

// BackdropOf dims the window behind a dialog, as ui.Modal does, or less
// behind a picker that drops from the top. A light theme takes less: the
// same black over white turns it to mud.
func BackdropOf(c *ui.Context, picker bool) ui.Color {
	switch dark := c.Theme().Dark; {
	case dark && picker:
		return ui.RGBA(0, 0, 0, 0.25)
	case dark:
		return ui.RGBA(0, 0, 0, 0.4)
	case picker:
		return ui.RGBA(0, 0, 0, 0.10)
	}
	return ui.RGBA(0, 0, 0, 0.18)
}

// EngineBadge is an engine's mark: its two letters on its color, which
// tell a PostgreSQL connection from a ClickHouse one at a glance, where a
// tinted icon of one shape for all did not. Not lit, as for a connection
// that is not open, it is gray.
func EngineBadge(c *ui.Context, e db.Engine, lit bool) ui.Element {
	fill := EngineColor(e)
	ink := legibleOn(fill)
	if !lit {
		fill, ink = c.Theme().Text.Alpha(0.10), PaletteOf(c).Muted
	}
	return letterBadge(c, e.Mark(), e.Label(), fill, ink)
}

// letterBadge is a badge of two letters, as an engine's, named label.
func letterBadge(c *ui.Context, mark, label string, fill, ink ui.Color) ui.Element {
	b := ui.Box(c).Size(20, 15).Radius(RadiusSmall).Background(fill).Center().Shrink(0).Label(label)
	b.Children(func() {
		ui.Text(c, mark).FontSize(TextMark).FontWeight(700).LetterSpacing(0.2).TextColor(ink)
	})
	return b
}

// StorageBadge is a storage credential's mark, drawn as ConnBadge draws a
// connection's: two letters, as S3 or GS, gray, since a credential is
// never connected, with the dot of its environment's color on the corner.
// label names it; under is the color the badge is on.
func StorageBadge(c *ui.Context, mark, label string, env db.Environment, under ui.Color) ui.Element {
	box := ui.Box(c).Size(26, 20).Shrink(0)
	box.Children(func() {
		letterBadge(c, mark, label, c.Theme().Text.Alpha(0.10), PaletteOf(c).Muted).Absolute().Left(0).Top(1)
		ui.Box(c).Absolute().Right(0).Bottom(0).Size(10, 10).Radius(RadiusRound).Background(under).Center().Children(func() {
			ui.Box(c).Size(7, 7).Radius(RadiusRound).Background(EnvironmentColor(env))
		})
	})
	return box
}

// ConnBadge is a connection's engine badge with the connection's dot on
// its corner, as a person's picture carries their presence: one mark
// before the name says what the connection is and how it stands, where a
// dot and an icon side by side took the room of two. The dot is on the
// corner, past the letters: over them, PG read as PC. under is the color
// the badge is on, as the sidebar's.
func ConnBadge(c *ui.Context, cn *connection.Conn, under ui.Color) ui.Element {
	box := ui.Box(c).Size(26, 20).Shrink(0)
	box.Children(func() {
		EngineBadge(c, cn.Config.Engine, cn.Status == connection.StatusConnected).Absolute().Left(0).Top(1)
		// A ring of the color under it sets the dot apart from the badge.
		ui.Box(c).Absolute().Right(0).Bottom(0).Size(10, 10).Radius(RadiusRound).Background(under).Center().Children(func() {
			ConnDot(c, cn)
		})
	})
	return box
}

// ConnState shows how a connection stands: its dot, with a warning when
// it failed.
func ConnState(c *ui.Context, cn *connection.Conn) {
	ConnDot(c, cn)
	if cn.Status == connection.StatusFailed {
		ui.Icon(c, IconAlert).FontSize(IconSmall).TextColor(c.Theme().Danger)
	}
}

// ConnDot is a connection's dot, in its color: filled while the
// connection is open, a ring while it is not, and a ring filling and
// emptying while it connects, the work going on where its result shows.
func ConnDot(c *ui.Context, cn *connection.Conn) ui.Element {
	col := EnvColor(&cn.Config)
	dot := ui.Box(c).Size(7, 7).Radius(RadiusRound)
	switch cn.Status {
	case connection.StatusConnected:
		return dot.Background(col)
	case connection.StatusConnecting:
		if c.Preferences().ReduceMotion {
			return dot.Background(col.Alpha(0.5)).Border(1.5, col)
		}
		// Painted from the clock: the frames it takes only paint.
		dot.Draw(func(p *ui.Painter, r ui.Rect) {
			p.AnimationFrameRate(pulseFrameRate)
			phase := float64(p.Now().UnixMilli()%connectPulse) / connectPulse
			fill := 0.5 - 0.5*math.Cos(2*math.Pi*phase)
			p.Fill(r, col.Alpha(float32(fill)), r.W/2)
		})
	}
	return dot.Border(1.5, col)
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
func OnDanger(t *ui.Theme) ui.Color { return legibleOn(t.Danger) }

// legibleOn is the color of text on a fill: white, or the dark of a dark
// window, whichever reads better on it. A light fill, as the dark
// theme's accent, takes dark text.
func legibleOn(fill ui.Color) ui.Color {
	white, dark := ui.RGB(255, 255, 255), ui.Hex("#1a1918")
	if contrast(dark, fill) > contrast(white, fill) {
		return dark
	}
	return white
}
