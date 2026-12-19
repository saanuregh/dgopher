package widgets

import (
	"dgopher/internal/db"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// RunsOn names the connection a holder's statements run on, before the
// button that runs them: on staging and production an EnvBadge followed by
// the bold connection name (matching the status bar), and on development a
// colored dot followed by the connection name. It is no menu: the holder
// names its connection. holder is what the tooltip calls it, such as
// "editor" or "console".
func RunsOn(cfg func() *db.Config, holder string) {
	type runsOnKey struct {
		name  string
		env   db.Environment
		color string
	}
	ui.DynamicOn(func() runsOnKey {
		c := cfg()
		return runsOnKey{name: c.Name, env: c.Env, color: c.Color}
	}, func(k runsOnKey) {
		cur := db.Config{Name: k.name, Env: k.env, Color: k.color}
		guarded := cur.Env == db.Staging || cur.Env == db.Production
		label, tip := "Runs on "+cur.Name, "Statements of this "+holder+" run on "+cur.Name
		if guarded {
			label += ", " + cur.Env.Label()
			tip += ", a " + cur.Env.Label() + " connection"
		}
		ui.Row().Key("runs-on").Style(s.Gap(Space(SpaceSM)), s.Align(s.Center), s.NoShrink(true)).
			Label(label).Tooltip(tip).Children(func() {
			if guarded {
				EnvBadge(func() *db.Config { return &cur }, EnvBadgeFull)
			} else {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(RadiusRound), s.Background(EnvColor(&cur)), s.NoShrink(true))
			}
			ui.Text(cur.Name).Style(s.FontSize(ScaledFont(TextSmall)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(180))
		})
	})
}
