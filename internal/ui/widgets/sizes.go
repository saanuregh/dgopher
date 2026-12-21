package widgets

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TextSize is a named font size from the app's type scale. Using a defined
// type prevents passing a text token raw to style.FontSize, which would bypass
// OS TextScale scaling.
type TextSize float32

// The sizes of text: every text in the app has one of them.
const (
	TextMark    TextSize = 9  // the two letters of an engine's badge
	TextMeta    TextSize = 11 // counts, times, badges, types
	TextSmall   TextSize = 12 // secondary text, labels, status, help
	TextBody    TextSize = 13 // what is read and pressed: toolbars, rows, code in boxes
	TextTitle   TextSize = 15 // a dialog's or a card's title
	TextHeading TextSize = 18
	TextDisplay TextSize = 28
)

// The sizes of icons.
const (
	IconSmall   = 12
	IconMedium  = 14
	IconLarge   = 16
	IconDisplay = 28
)

// The radii of corners: a badge's or a chip's, a control's (the toolkit's
// own, ui.Theme's Radius), and a card's, a dialog's or a popup's; and
// that of what is round whatever its size, as a dot, a round button or a
// pill.
const (
	RadiusMicro  = 2
	RadiusSmall  = 4
	RadiusMedium = 6
	RadiusLarge  = 10
	RadiusRound  = 999
)

// The paddings of bars: a toolbar's, tight around its buttons; a bar's
// inside a view, as a notice, a panel's header or a footer; a section's,
// which holds content under or over a rule; and a status line's.
const (
	PadToolbarY, PadToolbarX = 4, 8
	PadBarY, PadBarX         = 6, 12
	PadSectionY, PadSectionX = 10, 16
	PadStatusY, PadStatusX   = 3, 8
)

// RowHeight is how tall a grid's rows are with text of a size: a row of
// DBeaver's, 22 high, at the default one.
func RowHeight(fontSize float32) float32 {
	return float32(math.Round(float64(fontSize) * 1.7))
}

// FontSize returns a reactive style attribute sizing text to sz scaled by the
// window theme's OS TextScale. For static ShapeText or Painter.Draw calls,
// use style.FontSize(FontIn(th, sz)).
func FontSize(sz TextSize) s.Attr {
	return s.FontSize(ScaledFont(sz))
}

// ScaledFont returns a reactive font-size getter that returns sz unchanged at
// 1× (Theme.FontSize == TextBody) and scales proportionally with OS TextScale.
func ScaledFont(sz TextSize) func() float32 {
	c := ui.Current()
	return func() float32 {
		return FontIn(c.Theme(), sz)
	}
}

// FontIn resolves sz in DIPs under th, scaling proportionally with OS TextScale.
// Use it in Painter.Draw and Context.ShapeText where reactive attributes cannot run.
func FontIn(th *ui.Theme, sz TextSize) float32 {
	return ScaleDIP(th, float32(sz))
}

// ScaleDIP scales a 1× DIP font size (such as user-configured GridFontSize or
// EditorFontSize) proportionally with th's OS TextScale.
func ScaleDIP(th *ui.Theme, dip float32) float32 {
	if th == nil || th.FontSize == float32(TextBody) {
		return dip
	}
	return th.Rem(dip / float32(TextBody))
}

// GridHeaderFontSize returns the scaled font size for grid column headers and
// row numbers, one DIP smaller than gridDIP with a floor of TextMeta.
func GridHeaderFontSize(th *ui.Theme, gridDIP float32) float32 {
	return ScaleDIP(th, max(float32(TextMeta), gridDIP-1))
}

var editorFontSize = ui.NewSignal(float32(TextBody))

// EditorFontSize returns the reactive 1× DIP font size of code areas and
// editors, defaulting to TextBody.
func EditorFontSize() float32 { return editorFontSize.Get() }

// SetEditorFontSize updates the reactive 1× DIP font size of code areas and
// editors, falling back to TextBody when size <= 0.
func SetEditorFontSize(size float32) {
	if size <= 0 {
		size = float32(TextBody)
	}
	if editorFontSize.Peek() != size {
		editorFontSize.Set(size)
	}
}

var stickyScroll = ui.NewSignal(true)

// StickyScroll reports, reactively, whether code areas and editors pin the
// lines that open the parentheses around their top line.
func StickyScroll() bool { return stickyScroll.Get() }

// SetStickyScroll turns code areas' and editors' sticky lines on or off.
func SetStickyScroll(on bool) {
	if stickyScroll.Peek() != on {
		stickyScroll.Set(on)
	}
}

// SpaceUnit is a typed multiple of the 4-DIP spacing grid so spacing tokens
// cannot be passed raw where DIPs are expected.
type SpaceUnit float32

const (
	SpaceXXS SpaceUnit = 0.5 // 2 DIPs
	SpaceXS  SpaceUnit = 1   // 4 DIPs
	SpaceSM  SpaceUnit = 2   // 8 DIPs
	SpaceMD  SpaceUnit = 3   // 12 DIPs
	SpaceLG  SpaceUnit = 4   // 16 DIPs
	SpaceXL  SpaceUnit = 5   // 20 DIPs
	SpaceXXL SpaceUnit = 6   // 24 DIPs
)

const spaceGridDIP float32 = 4

// Space returns u units of the 4-DIP spacing grid in DIPs. Because window
// themes share a constant 4-DIP spacing unit, returning float32 avoids
// subscribing every container to theme changes and prevents dense ui.Themed
// scopes (whose Spacing is tuned for toolkit controls) from jumping on theme
// switches.
func Space(u SpaceUnit) float32 {
	return float32(u) * spaceGridDIP
}

// Pad returns s.Edges for 1..4 CSS-order SpaceUnit values on the 4-DIP grid.
func Pad(sides ...SpaceUnit) s.Edges {
	switch len(sides) {
	case 1:
		return s.Pad(Space(sides[0]))
	case 2:
		return s.Pad(Space(sides[0]), Space(sides[1]))
	case 3:
		return s.Pad(Space(sides[0]), Space(sides[1]), Space(sides[2]))
	case 4:
		return s.Pad(Space(sides[0]), Space(sides[1]), Space(sides[2]), Space(sides[3]))
	default:
		return s.Edges{}
	}
}

// Shadow tokens for raised surfaces at card, popover, and modal elevations.
var (
	ShadowCard = s.Shadow(
		s.BoxShadow{X: 0, Y: 1, Blur: 2, Color: s.RGBA(0, 0, 0, 0.08)},
	)
	ShadowPopover = s.Shadow(
		s.BoxShadow{X: 0, Y: 1, Blur: 3, Color: s.RGBA(0, 0, 0, 0.12)},
		s.BoxShadow{X: 0, Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.22)},
	)
	ShadowModal = s.Shadow(
		s.BoxShadow{X: 0, Y: 1, Blur: 3, Color: s.RGBA(0, 0, 0, 0.12)},
		s.BoxShadow{X: 0, Y: 16, Blur: 40, Color: s.RGBA(0, 0, 0, 0.32)},
	)
)

// BackdropDim is the dimming scrim over the window behind modal overlays such
// as guided tours, matching dialog backdrop opacity in light and dark themes.
var BackdropDim = s.LightDark(s.RGBA(0, 0, 0, 0.18), s.RGBA(0, 0, 0, 0.4))

// SwatchRing draws the double-ring selection indicator around a chosen color
// swatch (inner background cutout plus outer text-colored spread ring).
var SwatchRing = s.Of(
	s.BorderWidth(2),
	s.BorderColor(s.Palette.Background),
	s.Shadow(s.BoxShadow{Spread: 2, Color: s.Palette.Text}),
)

// FlexFill grows and shrinks an element to fill its parent without letting
// intrinsic content size prevent shrinking.
var FlexFill = s.Of(s.Grow(1), s.Shrink(1), s.MinHeight(0), s.MinWidth(0))

// StatusBarStyle styles a bottom status bar so window status bars and sidebar
// footers share identical hairline height across every TextScale.
var StatusBarStyle = s.Of(
	s.MinHeight(27),
	s.Padding(PadStatusY, PadStatusX),
	s.NoShrink(true),
	s.Align(s.Center),
	s.BorderColor(s.Palette.Border),
	s.BorderWidth(1, 0, 0, 0),
)

// ScrollPane is a ui.ScrollView with FlexFill in BaseStyle. Preserves
// s.Overflow(s.Scroll) because Element.BaseStyle replaces prior base style.
func ScrollPane(fn func()) ui.Element {
	return ui.ScrollView().BaseStyle(s.Overflow(s.Scroll), FlexFill).Children(fn)
}
