package widgets

import (
	"strings"

	"dgopher/internal/db"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// EnvBadgeKind selects the verbosity of an EnvBadge.
type EnvBadgeKind uint8

const (
	// EnvBadgeFull shows the full environment name (Development, Staging, Production).
	EnvBadgeFull EnvBadgeKind = iota
	// EnvBadgeCompact shows the short code (DEV, STAGING, PROD) with the full
	// environment name as its accessible label and tooltip.
	EnvBadgeCompact
)

func configOrDefault(cfg func() *db.Config) db.Config {
	if cfg != nil {
		if cur := cfg(); cur != nil {
			return *cur
		}
	}
	return db.Config{Env: db.Development}
}

func compactEnvLabel(e db.Environment) string {
	switch e {
	case db.Production:
		return "PROD"
	case db.Staging:
		return "STAGING"
	default:
		return "DEV"
	}
}

// EnvBadge is a connection's environment pill using SafetyColor and
// EnvironmentLabel for WCAG AA fill/ink contrast. Nil cfg or nil results fall
// back to Development.
func EnvBadge(cfg func() *db.Config, kind EnvBadgeKind) ui.Element {
	c := ui.Current()
	text := func() string {
		cur := configOrDefault(cfg)
		if kind == EnvBadgeCompact {
			return compactEnvLabel(cur.Env)
		}
		return cur.Env.Label()
	}
	el := ui.Text(text).
		BaseStyle(
			s.Padding(1, 6),
			s.Radius(RadiusSmall),
			s.NoShrink(true),
			s.SingleLine(true),
			s.FontWeight(s.Bold),
		).
		Style(
			s.Dynamic(func() s.Attr {
				cur := configOrDefault(cfg)
				fill, ink := EnvironmentLabel(cur.Env, SafetyColor(&cur), c.Theme().Surface)
				return s.Of(s.Background(fill), s.TextColor(ink))
			}),
			FontSize(TextMeta),
		)
	if kind == EnvBadgeCompact {
		full := func() string { return configOrDefault(cfg).Env.Label() }
		el.Label(full).Tooltip(full)
	}
	return el
}

// EnvBadgeForSafety shows a compact EnvBadge only when cfg resolves to
// Staging or Production, for structured write toolbars and multi-connection
// headers.
func EnvBadgeForSafety(cfg func() *db.Config) {
	if cfg == nil {
		return
	}
	ui.Show(func() bool {
		cur := cfg()
		return cur != nil && (cur.Env == db.Staging || cur.Env == db.Production)
	}, func() {
		EnvBadge(cfg, EnvBadgeCompact)
	})
}

// EnvStripe is a 3px full-width safety bar colored by cfg's SafetyColor.
func EnvStripe(cfg func() *db.Config) ui.Element {
	return ui.Box().
		BaseStyle(s.Width(s.Fill), s.Height(3), s.NoShrink(true)).
		Style(s.Background(func() s.Color {
			cur := configOrDefault(cfg)
			return SafetyColor(&cur)
		}))
}

// HeadingKind selects the style of a SectionHeading.
type HeadingKind uint8

const (
	// HeadingSection inherits Theme.FontSize in semi-bold weight.
	HeadingSection HeadingKind = iota
	// HeadingOverline renders uppercased muted small caps with letter spacing
	// while keeping the natural-case title in Label for assistive technology.
	HeadingOverline
)

// SectionHeading is a section's heading in either section or overline style.
func SectionHeading[V ui.StringValue](title V, kind HeadingKind) ui.Element {
	if kind == HeadingOverline {
		get, dyn := stringReader(title)
		var el ui.Element
		if dyn {
			el = ui.Text(func() string { return strings.ToUpper(get()) })
		} else {
			el = ui.Text(strings.ToUpper(get()))
		}
		return el.Label(title).
			BaseStyle(
				s.FontWeight(600),
				s.LetterSpacing(0.6),
				s.SingleLine(true),
				s.NoShrink(true),
			).
			Style(
				FontSize(TextMeta),
				s.TextColor(MutedColor()),
			)
	}
	return ui.Text(title).BaseStyle(
		s.FontWeight(600),
		s.SingleLine(true),
		s.NoShrink(true),
	)
}

// EmptyState is a centered placeholder for an empty view or list, with an
// optional icon, body copy, and action buttons.
func EmptyState[T, B ui.StringValue](icon *ui.SVG, title T, body B, actions func()) ui.Element {
	getTitle, dynTitle := stringReader(title)
	getBody, dynBody := stringReader(body)
	return ui.Column().
		BaseStyle(FlexFill, s.Align(s.Center), s.Justify(s.Center)).
		Style(s.Padding(Pad(SpaceXL)), s.Gap(Space(SpaceSM))).
		Children(func() {
			if icon != nil {
				ui.Icon(icon).Style(s.FontSize(IconDisplay), s.TextColor(MutedColor()))
			}
			showNonEmpty := func(get func() string, dyn bool, build func()) {
				if dyn {
					ui.Show(func() bool { return get() != "" }, build)
				} else if get() != "" {
					build()
				}
			}
			showNonEmpty(getTitle, dynTitle, func() {
				ui.Text(title).Style(s.FontWeight(600), s.TextAlign(s.Center))
			})
			showNonEmpty(getBody, dynBody, func() {
				ui.Text(body).Style(
					FontSize(TextSmall),
					s.TextColor(MutedColor()),
					s.MaxWidth(360),
					s.TextAlign(s.Center),
				)
			})
			if actions != nil {
				ui.Row().Style(s.Gap(Space(SpaceSM)), s.Wrap(true), s.Justify(s.Center)).Children(actions)
			}
		})
}

// TableCellPadX returns the horizontal cell padding MyGo's Table applies under
// th (10 DIPs at the default Spacing of 4, scaled with Theme.Spacing).
func TableCellPadX(th *ui.Theme) float32 {
	return 10 * (th.Space(1) / 4)
}

// TableCellRect expands inner cell rect r across MyGo's scaled Table cell
// padding so full-bleed fills and borders align flush with the cell edges.
// Pass fixedRow=true for tables using RowHeight(h > 0), where MyGo sets
// vertical cell padding to 0 so vertical borders stay inside the cell clip.
func TableCellRect(th *ui.Theme, r ui.Rect, fixedRow bool) ui.Rect {
	f := th.Space(1) / 4
	padX := 10 * f
	padY := 6 * f
	if fixedRow {
		padY = 0
	}
	return ui.Rect{X: r.X - padX, Y: r.Y - padY, W: r.W + 2*padX, H: r.H + 2*padY}
}

// PaintTableCellChrome expands r across MyGo's scaled Table cell padding to
// paint an optional full-bleed background fill, an optional 2px left edge
// accent bar, and an optional 1px right-edge vertical hairline.
func PaintTableCellChrome(p *ui.Painter, r ui.Rect, fixedRow bool, fill, bar, rightRule s.Color) {
	cell := TableCellRect(p.Theme(), r, fixedRow)
	if fill.IsSet() {
		p.Fill(cell, fill, 0)
	}
	if bar.IsSet() {
		p.Fill(ui.Rect{X: cell.X, Y: cell.Y, W: 2, H: cell.H}, bar, 0)
	}
	if rightRule.IsSet() {
		p.Fill(ui.Rect{X: cell.X + cell.W - 1, Y: cell.Y, W: 1, H: cell.H}, rightRule, 0)
	}
}

// PaintTableCellFill expands r across MyGo's scaled Table cell padding to paint
// a full-bleed background fill and, when bar is set, an unclipped 2px left edge
// accent bar.
func PaintTableCellFill(p *ui.Painter, r ui.Rect, fill, bar s.Color) {
	PaintTableCellChrome(p, r, false, fill, bar, s.Color{})
}

// GridScrollbarStyle returns the slim theme-aware overlay scrollbar style for
// data grids and text result views with persistent scrollbars.
func GridScrollbarStyle() ui.ScrollbarStyle {
	return ui.ScrollbarStyle{
		ThumbWidth: 6,
		TrackWidth: 12,
		Thumb:      s.Palette.Scrollbar,
	}
}

// ModifiedBarColor returns the opaque accent color for a modified cell's left
// edge bar, derived from pal.Modified.
func ModifiedBarColor(pal *Palette) s.Color {
	return s.RGB(pal.Modified.R, pal.Modified.G, pal.Modified.B)
}

// PaintFreezeBoundary paints the vertical divider and right-cast shadow at the
// edge of frozen table columns.
func PaintFreezeBoundary(p *ui.Painter, x, y, h float32, scrolled bool) {
	if h <= 0 {
		return
	}
	th := p.Theme()
	p.Fill(ui.Rect{X: x - 1, Y: y, W: 1.5, H: h}, th.Resolve(s.Palette.BorderStrong), 0)
	alpha := float32(0.06)
	switch {
	case th.Dark && scrolled:
		alpha = 0.34
	case th.Dark:
		alpha = 0.16
	case scrolled:
		alpha = 0.14
	}
	p.FillGradient(
		ui.Rect{X: x, Y: y, W: 6, H: h},
		ui.LinearGradient{From: s.RGBA(0, 0, 0, alpha), To: s.RGBA(0, 0, 0, 0), Angle: 90},
		0,
	)
}

// InlineDisplayStyle and InlineEditStyle keep inline-editable labels and text
// inputs at identical box metrics across read and edit states (0px jump).
var (
	InlineDisplayStyle = s.Of(
		s.Padding(2, 6),
		s.BorderWidth(1),
		s.BorderColor(s.Transparent),
		s.Radius(RadiusSmall),
		s.MinHeight(24),
	)
	InlineEditStyle = s.Of(
		s.Padding(2, 6),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Focus),
		s.Background(s.Palette.Surface),
		s.Radius(RadiusSmall),
		s.MinHeight(24),
	)
)
