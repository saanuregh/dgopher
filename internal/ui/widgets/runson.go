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
		c := ui.Current()
		cur := db.Config{Name: k.name, Env: k.env, Color: k.color}
		guarded := cur.Env == db.Staging || cur.Env == db.Production
		col := SafetyColor(&cur)
		fill := func() s.Color {
			f, _ := EnvironmentLabel(cur.Env, col, c.Theme().Surface)
			return f
		}
		ink := func() s.Color {
			_, i := EnvironmentLabel(cur.Env, col, c.Theme().Surface)
			return i
		}
		label, tip := "Runs on "+cur.Name, "Statements of this "+holder+" run on "+cur.Name
		if guarded {
			label += ", " + cur.Env.Label()
			tip += ", a " + cur.Env.Label() + " connection"
		}
		ui.Row().Key("runs-on").Style(s.Gap(6), s.Padding(3, 8), s.Radius(RadiusSmall), s.Background(fill), s.Align(s.Center), s.NoShrink(true)).
			Label(label).Tooltip(tip).Children(func() {
			if guarded {
				ui.Text(cur.Env.Label()).Style(s.FontSize(ScaledFont(TextMeta)), s.FontWeight(s.Bold), s.TextColor(ink))
			}
			ui.Text(cur.Name).Style(s.FontSize(ScaledFont(TextSmall)), s.FontWeight(600), s.TextColor(ink), s.SingleLine(true), s.MaxWidth(180))
		})
	})
}
