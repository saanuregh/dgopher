package app

import (
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/project"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The schemas the navigator shows of a database are the ones the user
// ticked, all of them until they tick some: on a server of many schemas,
// the three worked in need not be found among the others each time, as
// DataGrip's "3 of 12" and DBeaver's "Show only". The choice is kept on
// this computer, by connection and database: one person's clutter is not
// another's, so it is not in the project's shared file.

// shownSchemasFile keeps the choices, in the project's local state.
const shownSchemasFile = "shown-schemas.json"

// schemaChoiceKey names a connection's database among the choices.
func schemaChoiceKey(cn *connection.Conn, database string) string {
	return strings.TrimPrefix(cn.Config.ID, cn.Project.Prefix) + "/" + database
}

// schemaChoices are a project's choices, read once and kept.
func (a *App) schemaChoices(p *project.Project) map[string][]string {
	if choices, ok := a.nav.schemas[p]; ok {
		return choices
	}
	choices := map[string][]string{}
	if p.Local != nil {
		p.Local.LoadJSON(shownSchemasFile, &choices)
	}
	if a.nav.schemas == nil {
		a.nav.schemas = map[*project.Project]map[string][]string{}
	}
	a.nav.schemas[p] = choices
	return choices
}

// shownSchemas are the schemas of a database the navigator shows, in the
// server's order: those chosen that are still there, or all of them when
// none is chosen or none of those chosen is left.
func (a *App) shownSchemas(cn *connection.Conn, database string) []string {
	all := cn.Schemas[database]
	chosen := a.schemaChoices(cn.Project)[schemaChoiceKey(cn, database)]
	if len(chosen) == 0 {
		return all
	}
	var shown []string
	for _, s := range all {
		if slices.Contains(chosen, s) {
			shown = append(shown, s)
		}
	}
	if shown == nil {
		return all
	}
	return shown
}

// showSchemas keeps the schemas to show of a connection's database; all
// of them, or none, forgets the choice.
func (a *App) showSchemas(cn *connection.Conn, database string, schemas []string) error {
	choices := a.schemaChoices(cn.Project)
	key := schemaChoiceKey(cn, database)
	if len(schemas) == 0 || len(schemas) == len(cn.Schemas[database]) {
		delete(choices, key)
	} else {
		choices[key] = slices.Clone(schemas)
	}
	if cn.Project.Local == nil {
		if a.nav.schemasVer != nil {
			a.nav.schemasVer.Set(a.nav.schemasVer.Peek() + 1)
		}
		return nil // kept for the session
	}
	if err := cn.Project.Local.SaveJSON(shownSchemasFile, choices); err != nil {
		return fmt.Errorf("could not keep the schemas chosen: %w", err)
	}
	if a.nav.schemasVer != nil {
		a.nav.schemasVer.Set(a.nav.schemasVer.Peek() + 1)
	}
	return nil
}

// schemaCount says how many of a database's schemas show, as "3 of 12",
// "" when all do or there is one alone.
func (a *App) schemaCount(cn *connection.Conn, database string) string {
	all := len(cn.Schemas[database])
	if shown := len(a.shownSchemas(cn, database)); all > 1 && shown < all {
		return fmt.Sprintf("%d of %d", shown, all)
	}
	return ""
}

// schemaPicker is the dialog choosing the schemas to show.
type schemaPicker struct {
	open     *ui.Signal[bool]
	cn       *connection.Conn
	database string
	filter   *ui.Signal[string]
	ticked   map[string]*ui.Signal[bool]
	err      *ui.Signal[string]
	dismiss  widgets.DismissGuard
}

// openSchemaPicker asks which schemas of a connection's database to show.
func (a *App) openSchemaPicker(cn *connection.Conn, database string) {
	shown := map[string]bool{}
	for _, s := range a.shownSchemas(cn, database) {
		shown[s] = true
	}
	ticked := make(map[string]*ui.Signal[bool], len(cn.Schemas[database]))
	for _, s := range cn.Schemas[database] {
		ticked[s] = ui.NewSignal(shown[s])
	}
	p := &schemaPicker{
		open:     ui.NewSignal(true),
		cn:       cn,
		database: database,
		filter:   ui.NewSignal(""),
		ticked:   ticked,
		err:      ui.NewSignal(""),
	}
	a.dialogSlots.schemaPicker.Set(p)
}

func (p *schemaPicker) tickedList(peek bool) []string {
	var out []string
	for _, s := range p.cn.Schemas[p.database] {
		sig := p.ticked[s]
		if sig == nil {
			continue
		}
		on := false
		if peek {
			on = sig.Peek()
		} else {
			on = sig.Get()
		}
		if on {
			out = append(out, s)
		}
	}
	return out
}

func (p *schemaPicker) view(a *App) *ui.Signal[bool] {
	all := p.cn.Schemas[p.database]
	widgets.Modal(p.open, widgets.DialogSmall, func() {
		ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Schemas of " + p.cn.Config.Name)
			ui.Text("The navigator and its filter show the schemas ticked. The others are untouched on the server: tick them here to see them again.").
				Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
				in := widgets.SearchBox(p.filter, "Find a schema", 0)
				in.AutoFocus().Label("Find a schema")
				ui.Button("All").OnClick(func() {
					for _, s := range all {
						if sig := p.ticked[s]; sig != nil {
							sig.Set(true)
						}
					}
				})
				ui.Button("None").OnClick(func() {
					for _, s := range all {
						if sig := p.ticked[s]; sig != nil {
							sig.Set(false)
						}
					}
				})
			})
			matching := func() []string {
				needle := strings.ToLower(strings.TrimSpace(p.filter.Get()))
				if needle == "" {
					return all
				}
				var out []string
				for _, s := range all {
					if strings.Contains(strings.ToLower(s), needle) {
						out = append(out, s)
					}
				}
				return out
			}
			ui.ScrollView().Style(style.MaxHeight(320)).Children(func() {
				ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceXXS))).Children(func() {
					ui.For(matching, func(s string) string { return s }, func(s string) {
						if sig := p.ticked[s]; sig != nil {
							ui.Checkbox(sig, s).Key("schema-" + s)
						}
					})
				})
			})
			ui.Text(func() string {
				return fmt.Sprintf("%d of %d ticked", len(p.tickedList(false)), len(all))
			}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
			ui.DynamicOn(p.err.Get, func(e string) {
				if e != "" {
					widgets.FormError(e).Selectable()
				}
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Spacer()
				ui.Button("Cancel").OnClick(func() {
					p.dismiss.AllowClose()
					p.open.Set(false)
				})
				widgets.ConfirmButton("Show", func() string {
					return widgets.When(len(p.tickedList(false)) == 0, "Tick at least one schema")
				}, func() {
					if err := a.showSchemas(p.cn, p.database, p.tickedList(true)); err != nil {
						p.err.Set(err.Error())
					} else {
						p.dismiss.AllowClose()
						p.open.Set(false)
					}
				})
			})
		})
	})
	p.dismiss.Keep(p.open, func() any { return strings.Join(p.tickedList(true), "\x00") }, nil)
	return p.open
}

func (*schemaPicker) onClose(*App) {}

// schemaCountButton says on a connection's or a database's row how many
// of its schemas show, once some are hidden, and opens the dialog that
// chooses them: what is hidden is one press from being shown.
func (a *App) schemaCountButton(cn *connection.Conn, database string) {
	ui.DynamicOn(func() string {
		a.TrackConn(cn)
		a.nav.schemasVer.Get()
		return a.schemaCount(cn, database)
	}, func(count string) {
		if count == "" {
			return
		}
		widgets.Pill(count, false).Key("schemas-" + database).Style(style.Padding(widgets.Pad(0, widgets.SpaceXS))).
			Label("Schemas shown: " + count).
			Tooltip("Showing " + count + " schemas: choose which").
			OnClick(func() {
				a.openSchemaPicker(cn, database)
			})
	})
}
