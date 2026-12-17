package widgets

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The sizes of text: every text in the app has one of them.
const (
	TextMark    = 9  // the two letters of an engine's badge
	TextMeta    = 11 // counts, times, badges, types
	TextSmall   = 12 // secondary text, labels, status, help
	TextBody    = 13 // what is read and pressed: toolbars, rows, code in boxes
	TextTitle   = 15 // a dialog's or a card's title
	TextHeading = 18
	TextDisplay = 28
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

// ScaledFont returns a reactive font-size getter that returns dip unchanged at
// 1× (Theme.FontSize == TextBody) and scales proportionally with OS TextScale.
func ScaledFont(dip float32) func() float32 {
	c := ui.Current()
	return func() float32 {
		th := c.Theme()
		if th.FontSize == TextBody {
			return dip
		}
		return th.Rem(dip / TextBody)
	}
}

// SpaceUnit is a typed multiple of Theme.Spacing so spacing tokens cannot be
// passed raw where DIPs are expected.
type SpaceUnit float32

const (
	SpaceXS SpaceUnit = 1 // 4 DIPs
	SpaceSM SpaceUnit = 2 // 8 DIPs
	SpaceMD SpaceUnit = 3 // 12 DIPs
	SpaceLG SpaceUnit = 4 // 16 DIPs
	SpaceXL SpaceUnit = 5 // 20 DIPs
)

// Space returns a reactive getter for u units of the window theme's Spacing.
func Space(u SpaceUnit) func() float32 {
	c := ui.Current()
	return func() float32 { return c.Theme().Space(float32(u)) }
}

// Pad returns a reactive s.Edges getter for 1..4 CSS-order SpaceUnit values.
func Pad(sides ...SpaceUnit) func() s.Edges {
	c := ui.Current()
	return func() s.Edges {
		th := c.Theme()
		switch len(sides) {
		case 1:
			return s.Pad(th.Space(float32(sides[0])))
		case 2:
			return s.Pad(th.Space(float32(sides[0])), th.Space(float32(sides[1])))
		case 3:
			return s.Pad(th.Space(float32(sides[0])), th.Space(float32(sides[1])), th.Space(float32(sides[2])))
		case 4:
			return s.Pad(th.Space(float32(sides[0])), th.Space(float32(sides[1])), th.Space(float32(sides[2])), th.Space(float32(sides[3])))
		default:
			return s.Edges{}
		}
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

// FlexFill grows and shrinks an element to fill its parent without letting
// intrinsic content size prevent shrinking.
var FlexFill = s.Of(s.Grow(1), s.Shrink(1), s.MinHeight(0), s.MinWidth(0))

// ScrollPane is a ui.ScrollView with FlexFill in BaseStyle. Preserves
// s.Overflow(s.Scroll) because Element.BaseStyle replaces prior base style.
func ScrollPane(fn func()) ui.Element {
	return ui.ScrollView().BaseStyle(s.Overflow(s.Scroll), FlexFill).Children(fn)
}
