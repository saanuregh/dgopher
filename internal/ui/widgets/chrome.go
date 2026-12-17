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
			s.FontSize(ScaledFont(TextMeta)),
		)
	if kind == EnvBadgeCompact {
		full := func() string { return configOrDefault(cfg).Env.Label() }
		el.Label(full).Tooltip(full)
	}
	return el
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
				s.FontSize(ScaledFont(TextMeta)),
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
func EmptyState(icon *ui.SVG, title, body string, actions func()) ui.Element {
	return ui.Column().
		BaseStyle(FlexFill, s.Align(s.Center), s.Justify(s.Center)).
		Style(s.Padding(Pad(SpaceXL)), s.Gap(Space(SpaceSM))).
		Children(func() {
			if icon != nil {
				ui.Icon(icon).Style(s.FontSize(IconDisplay), s.TextColor(MutedColor()))
			}
			if title != "" {
				ui.Text(title).Style(s.FontWeight(600), s.TextAlign(s.Center))
			}
			if body != "" {
				ui.Text(body).Style(
					s.FontSize(ScaledFont(TextSmall)),
					s.TextColor(MutedColor()),
					s.MaxWidth(360),
					s.TextAlign(s.Center),
				)
			}
			if actions != nil {
				ui.Row().Style(s.Gap(Space(SpaceSM)), s.Wrap(true), s.Justify(s.Center)).Children(actions)
			}
		})
}
