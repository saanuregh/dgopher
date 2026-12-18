package widgets

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	// The strengths of a tint: how much of a status color or of the accent
	// fills behind what it marks. Every tinted fill in the app has one of
	// them, so that a notice reads as strongly here as there.
)

const (
	tintSubtle = 0.08 // set apart, no more: a suggestion, a row pointed at
	tintNotice = 0.12 // says something: a notice's bar, an error's box, a chosen row
	tintStrong = 0.20 // must be seen: a chip in the title bar, where a drop lands
)

// TintSubtle is col as the fill of what is only set apart.
func TintSubtle(col s.Color) s.Color { return col.Alpha(tintSubtle) }

// TintNotice is col as the fill of what says something: a notice, an
// error, a choice.
func TintNotice(col s.Color) s.Color { return col.Alpha(tintNotice) }

// TintStrong is col as the fill of what must be seen.
func TintStrong(col s.Color) s.Color { return col.Alpha(tintStrong) }

// TintInk returns tone adjusted for WCAG AA contrast against a
// TintNotice(tone) fill composited over bg.
func TintInk(th *ui.Theme, tone, bg s.Color) s.Color {
	c := th.Resolve(tone)
	g := th.Resolve(bg)
	comp := g.Mix(s.RGB(c.R, c.G, c.B), tintNotice)
	return LabelInk(c, comp)
}

// NoticeInk returns a reactive color getter for icons or text on a
// TintNotice(tone) fill, targeting Theme().Surface (strictly stricter than
// Background on both light and dark themes).
func NoticeInk(tone s.Color) func() s.Color {
	c := ui.Current()
	return func() s.Color {
		th := c.Theme()
		return TintInk(th, tone, th.Surface)
	}
}

func noticeIcon(tone s.Color) *ui.SVG {
	switch tone {
	case s.Palette.Success:
		return IconCheck
	case s.Palette.Accent:
		return IconInfo
	default:
		return IconAlert
	}
}

// NoticeBar is a bar across a view that says something of it, as that a
// file changed on disk or a transaction failed: a tone-matched icon, then
// what fn builds, its text and its buttons, on a tint of tone. Every such
// bar is this one, as tall and as strong wherever it shows.
func NoticeBar(tone s.Color, fn func()) ui.Element {
	return ui.Row().Style(s.Padding(PadBarY, PadBarX), s.Gap(10), s.Align(s.Center), s.NoShrink(true), s.Background(TintNotice(tone))).Children(func() {
		ui.Icon(noticeIcon(tone)).Style(s.TextColor(NoticeInk(tone)), s.FontSize(IconMedium), s.NoShrink(true))
		fn()
	})
}

// CalloutTone selects the semantic color and icon of a Callout.
type CalloutTone uint8

const (
	CalloutInfo CalloutTone = iota
	CalloutSuccess
	CalloutWarning
	CalloutDanger
)

func calloutTone(tone CalloutTone) (s.Color, *ui.SVG) {
	switch tone {
	case CalloutSuccess:
		return s.Palette.Success, IconCheck
	case CalloutWarning:
		return s.Palette.Warning, IconAlert
	case CalloutDanger:
		return s.Palette.Danger, IconAlert
	default:
		return s.Palette.Accent, IconInfo
	}
}

// Callout is an inset rounded message box with a tone-matched icon and a
// shrink-safe content column for fn.
func Callout(tone CalloutTone, fn func()) ui.Element {
	col, icon := calloutTone(tone)
	return ui.Row().Style(
		s.Radius(RadiusMedium),
		s.Padding(PadBarY, PadBarX),
		s.Gap(10),
		s.Align(s.Start),
		s.NoShrink(true),
		s.Background(TintNotice(col)),
		s.BorderWidth(1),
		s.BorderColor(TintStrong(col)),
	).Children(func() {
		ui.Icon(icon).Style(s.TextColor(NoticeInk(col)), s.FontSize(IconMedium), s.NoShrink(true))
		ui.Column().Style(s.Gap(4), s.Grow(1), s.Shrink(1), s.MinWidth(0)).Children(fn)
	})
}

// RowButton is a row of a list that is pressed, as an account, a channel
// or a recent file: as tall and as padded in every list, lit when
// pointed at, tinted with the accent while on, the one chosen.
func RowButton[V BoolValue](label string, on V) ui.Element {
	c := ui.Current()
	isOn := readBool(on)
	return ui.ButtonBase().Style(
		s.Padding(5, 8), s.Radius(RadiusMedium), s.Justify(s.Start),
		s.Dynamic(func() s.Attr {
			if isOn() {
				return s.Background(TintNotice(s.Palette.Accent))
			}
			return s.Hover(s.Background(PaletteFor(c).Hover))
		}),
	).Label(label)
}

// SmallIconButton is an icon button of a tight place, as a tab's close
// button: IconButton with a smaller icon and less room around it.
func SmallIconButton(ic *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase().BaseStyle(s.TextColor(s.Palette.TextMuted)).Style(s.Padding(3), s.Radius(RadiusSmall), hoverBg()).Label(label)
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(IconSmall)).ContentTransition(ui.ContentTransition{})
	})
	return b
}

var gridCellsStyle = ui.CellsStyle{
	Cell:     s.LightDark(s.Palette.Accent.Alpha(0.16), s.Palette.Accent.Alpha(0.22)),
	CellText: s.Palette.Text,
	Row:      s.LightDark(s.Palette.Text.Alpha(0.03), s.Palette.Text.Alpha(0.04)),
}

// GridCellsStyle is the selection style for data grids using CellSelect.
func GridCellsStyle() ui.CellsStyle { return gridCellsStyle }
