package widgets

import (
	"dgopher/internal/db"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// RunsOn names the connection a holder's statements run on, before the
// button that runs them: on staging and production in the environment's
// color, with its name, where a development connection takes a tint of
// its own color. It is no menu: the holder names its connection. holder
// is what the tooltip calls it, such as "editor" or "console".
func RunsOn(cfg *db.Config, holder string) {
	c := ui.Current()
	guarded := cfg.Env == db.Staging || cfg.Env == db.Production
	col := SafetyColor(cfg)
	fill := func() s.Color {
		f, _ := EnvironmentLabel(cfg.Env, col, c.Theme().Background)
		return f
	}
	ink := func() s.Color {
		_, i := EnvironmentLabel(cfg.Env, col, c.Theme().Background)
		return i
	}
	label, tip := "Runs on "+cfg.Name, "Statements of this "+holder+" run on "+cfg.Name
	if guarded {
		label += ", " + cfg.Env.Label()
		tip += ", a " + cfg.Env.Label() + " connection"
	}
	ui.Row().Key("runs-on").Style(s.Gap(6), s.Padding(3, 8), s.Radius(RadiusSmall), s.Background(fill), s.Align(s.Center), s.NoShrink(true)).
		Label(label).Tooltip(tip).Children(func() {
		if guarded {
			ui.Text(cfg.Env.Label()).Style(s.FontSize(TextMeta), s.FontWeight(s.Bold), s.TextColor(ink))
		}
		ui.Text(cfg.Name).Style(s.FontSize(TextSmall), s.FontWeight(600), s.TextColor(ink), s.SingleLine(true), s.MaxWidth(180))
	})
}
