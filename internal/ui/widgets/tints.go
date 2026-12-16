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

// NoticeBar is a bar across a view that says something of it, as that a
// file changed on disk or a transaction failed: an alert in tone, then
// what fn builds, its text and its buttons, on a tint of tone. Every such
// bar is this one, as tall and as strong wherever it shows.
func NoticeBar(tone s.Color, fn func()) ui.Element {
	return ui.Row().Style(s.Padding(PadBarY, PadBarX), s.Gap(10), s.Align(s.Center), s.Background(TintNotice(tone))).Children(func() {
		ui.Icon(IconAlert).Style(s.TextColor(tone), s.FontSize(IconMedium))
		fn()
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
	b := ui.ButtonBase().Style(s.Padding(3), s.Radius(RadiusSmall), hoverBg()).Label(label)
	b.Children(func() {
		ui.Icon(ic).Style(s.FontSize(IconSmall), s.TextColor(MutedColor())).ContentTransition(ui.ContentTransition{})
	})
	return b
}
