package app

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/project"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func engineLabels() []string {
	return lists.Map(db.Engines(), db.Engine.Label)
}

// connectionPreset is a hosted service the new-connection form fills a
// connection in for: an engine with the service's settings, which is not
// an engine of its own. It connects with TLS verified.
type connectionPreset struct {
	label  string
	engine db.Engine
	// hostPlaceholder shows the form of the service's host names.
	hostPlaceholder string
	user, database  string
}

var connectionPresets = []connectionPreset{
	{label: "Neon", engine: db.Postgres, hostPlaceholder: "*.neon.tech", database: "neondb"},
	{label: "Supabase", engine: db.Postgres, hostPlaceholder: "*.supabase.co", user: "postgres", database: "postgres"},
}

// choiceLabel is how the engine choice lists the preset.
func (p *connectionPreset) choiceLabel() string { return p.label + " (" + p.engine.Label() + ")" }

// engineOptions are the engine choice's options.
var engineOptions = engineLabels()

// hostPlaceholder is what the host field shows when empty.
func (f *connForm) hostPlaceholder() string {
	if f.preset != nil {
		return f.preset.hostPlaceholder
	}
	return "localhost"
}

// chooseEngine follows the engine choice: an engine, or a preset, which
// fills in its engine and settings.
func (f *connForm) chooseEngine(choice string) {
	if i := slices.IndexFunc(connectionPresets, func(p connectionPreset) bool { return p.choiceLabel() == choice }); i >= 0 {
		p := &connectionPresets[i]
		f.syncEngineChoice(p.engine)
		f.preset, f.cfg.User, f.cfg.Database, f.tls = p, p.user, p.database, tlsLabels[db.TLSVerifyFull]
		f.sync()
		return
	}
	if i := slices.Index(engineOptions, choice); i >= 0 {
		f.preset = nil
		f.syncEngineChoice(db.Engines()[i])
		f.sync()
	}
}

// syncEngineChoice follows a new engine with the defaults of host, port
// and user that the user has not changed.
func (f *connForm) syncEngineChoice(e db.Engine) {
	if e.Label() == f.engine {
		return
	}
	old := engineByLabel(f.engine)
	f.engine = e.Label()
	if f.cfg.User == "" || f.cfg.User == old.DefaultUser() {
		f.cfg.User = e.DefaultUser()
	}
	if f.port == strconv.Itoa(old.DefaultPort()) || old == db.ClickHouse && isClickHouseDefaultPort(f.port, chProtocols...) {
		f.port = ""
	}
	if e.IsFile() && !old.IsFile() || connectionFields(e).NoHost != connectionFields(old).NoHost {
		f.cfg.Database = ""
	}
	f.sync()
}

// switchClickHouseProtocol chooses the protocol at idx of chProtocols,
// dropping a port left at the old protocol's default.
func (f *connForm) switchClickHouseProtocol(idx int) {
	if isClickHouseDefaultPort(f.port, chProtocols[f.chProtocol]) {
		f.port = ""
	}
	f.chProtocol = idx
	f.sync()
}

// isClickHouseDefaultPort reports whether port is a default of one of
// the protocols, with TLS or without.
func isClickHouseDefaultPort(port string, protocols ...db.ClickHouseProtocol) bool {
	for _, p := range protocols {
		for _, mode := range []db.TLSMode{db.TLSDisable, db.TLSVerifyFull} {
			if port == strconv.Itoa(clickHouseDefaultPort(p, mode)) {
				return true
			}
		}
	}
	return false
}

// clickHouseDefaultPort is the port a ClickHouse connection of the
// protocol and TLS mode takes when it names none.
func clickHouseDefaultPort(p db.ClickHouseProtocol, tls db.TLSMode) int {
	cfg := db.Config{Engine: db.ClickHouse, ClickHouseProtocol: p, TLS: tls}
	return cfg.DefaultPort()
}

func (f *connForm) chooseFile(a *App, e db.Engine) {
	exts := e.FileExtensions()
	widgets.ChoosePath(host.FileDialog(a), mygo.OpenDialogOptions{
		Title:   "Open " + e.Label() + " Database",
		Filters: []mygo.FileFilter{{Name: e.Label() + " databases", Extensions: exts}, {Name: "All files", Extensions: []string{"*"}}},
	}, func(path string) {
		if a.dialogSlots.connForm.Peek() == f {
			f.cfg.Database = path
			f.sync()
		}
	})
}

// newDatabaseFile asks where to make an empty database of a file engine,
// makes it there, and puts it in the form. A file chosen that exists is
// opened as it is.
func (f *connForm) newDatabaseFile(a *App, e db.Engine) {
	name := "database.sqlite"
	if e == db.DuckDB {
		name = "database.duckdb"
	}
	host.FileDialog(a).Save(mygo.SaveDialogOptions{Title: "New " + e.Label() + " Database", DefaultPath: name}, func(path string) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := db.CreateFile(ctx, e, path); err != nil {
			a.Post(func() { a.ShowReport(widgets.ErrorReportOf("Could not create the database", err)) })
			return
		}
		a.Post(func() {
			if a.dialogSlots.connForm.Peek() == f {
				f.cfg.Database = path
				f.fileErr = fileErrCache{}
				f.sync()
			}
		})
	})
}

// connectionFields are what the connection form asks of an engine beyond
// the others, none for an engine without SQL rules.
func connectionFields(e db.Engine) db.ConnectionFields {
	if r, ok := db.SQL(e); ok {
		return r.ConnectionFields()
	}
	return db.ConnectionFields{}
}

// engineChoice is a row of the engine list: an engine, or a hosted
// service's preset of one, under the heading of its family.
type engineChoice struct {
	engine db.Engine
	preset *connectionPreset
	group  string
}

// choice is what chooseEngine takes for the row.
func (e engineChoice) choice() string {
	if e.preset != nil {
		return e.preset.choiceLabel()
	}
	return e.engine.Label()
}

// engineGroups are the engine list's headings, in order.
var engineGroups = []string{"SQL", "Files", "Key-value", "Document", "Other", "Hosted"}

// engineGroup is the heading an engine is listed under: its family's, a
// file's for an engine kept in a file.
func engineGroup(e db.Engine) string {
	switch {
	case e.IsFile():
		return "Files"
	case connectionFields(e).NoHost:
		return "Hosted" // a service, as the presets of the same heading
	case e.IsSQL():
		return "SQL"
	case e.IsKeyValue():
		return "Key-value"
	case e.IsDocument():
		return "Document"
	}
	return "Other"
}

// engineChoices are the engine list's rows, by heading: the engines, and
// the presets when a new connection is made.
func engineChoices(presets bool) []engineChoice {
	var out []engineChoice
	for _, g := range engineGroups {
		for _, e := range db.Engines() {
			if engineGroup(e) == g {
				out = append(out, engineChoice{engine: e, group: g})
			}
		}
	}
	if presets {
		for i := range connectionPresets {
			p := &connectionPresets[i]
			out = append(out, engineChoice{engine: p.engine, preset: p, group: "Hosted"})
		}
	}
	return out
}

// filterEngines are the choices query names: by label or mark, as typed
// in any case, or by a URL scheme the engine takes.
func filterEngines(choices []engineChoice, query string) []engineChoice {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return choices
	}
	byScheme := db.Engine("")
	if cfg, err := db.ParseURL(q + "://host"); err == nil {
		byScheme = cfg.Engine
	}
	var out []engineChoice
	for _, c := range choices {
		label := c.engine.Label()
		if c.preset != nil {
			label = c.preset.label
		}
		if strings.Contains(strings.ToLower(label), q) || strings.HasPrefix(strings.ToLower(c.engine.Mark()), q) ||
			c.preset == nil && c.engine == byScheme {
			out = append(out, c)
		}
	}
	return out
}

// looksLikeURL reports whether text typed in the search box is a URL or
// a file's path, to fill the form from, rather than a search.
func looksLikeURL(text string) bool {
	t := strings.TrimSpace(text)
	if strings.Contains(t, "://") || strings.HasPrefix(t, "/") || strings.HasPrefix(t, "~") || strings.HasPrefix(t, "(") || db.IsRemoteDuckDBName(t) {
		return true
	}
	return len(t) >= 3 && unicode.IsLetter(rune(t[0])) && t[1] == ':' && t[2] == '\\'
}

// chosenChoice is the choice the form shows chosen.
func (f *connForm) chosenChoice() string {
	if f.preset != nil {
		return f.preset.choiceLabel()
	}
	return f.engine
}

// engineList is the sheet's left part: a box that searches the engines
// and takes a URL or a file's path, the engines by family, and the
// import of DBeaver's connections.
func (f *connForm) engineList(a *App) {
	all := engineChoices(f.editing == nil)
	shownChoices := func() []engineChoice {
		if looksLikeURL(f.query) {
			return all
		}
		return filterEngines(all, f.query)
	}
	ui.Column().Style(s.Width(engineListWidth), s.NoShrink(true), s.Background(widgets.SidebarColor()), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 1, 0, 0)).Children(func() {
		ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceMD, widgets.SpaceSM)), s.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
			querySig := bindStringEdit(&f.bind, &f.query, func(before, now string) {
				f.urlErr = ""
				if looksLikeURL(now) && len(now)-len(before) > 1 {
					f.fillFromURL()
				}
				if !looksLikeURL(f.query) {
					shown := filterEngines(all, f.query)
					if len(shown) > 0 && !slices.ContainsFunc(shown, func(e engineChoice) bool { return e.choice() == f.chosenChoice() }) {
						f.chooseEngine(shown[0].choice())
					}
				}
			})
			var in *ui.TextInputElement
			ui.Row().Style(s.NoShrink(true)).Children(func() {
				in = widgets.SearchBox(querySig, "Search, or paste a URL", 0)
			})
			in.Tooltip(keyHint("Search the engines, or paste a URL or a file's path", searchKey))
			if f.focusSearch {
				in.AutoFocus()
				f.focusSearch = false
			}
			ui.Watch(f.focusVerSig().Get, func(_, _ uint64) {
				if f.focusSearch {
					f.focusSearch = false
					in.Focus()
				}
			})
			in.OnSubmit(func() {
				if looksLikeURL(f.query) {
					f.fillFromURL()
					if looksLikeURL(f.query) {
						return
					}
				}
				f.focus = firstField(engineByLabel(f.engine))
				f.bumpFocus()
			})
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyTab && k.Mods == 0 {
					f.focus = firstField(engineByLabel(f.engine))
					f.bumpFocus()
					return true
				}
				return false
			})
			in.OnShortcut(0, ui.KeyDown, func() {
				f.stepEngine(shownChoices(), 1)
			})
			in.OnShortcut(0, ui.KeyUp, func() {
				f.stepEngine(shownChoices(), -1)
			})
			ui.Dynamic(func() {
				_ = f.verSig().Get()
				if f.urlErr != "" {
					widgets.FormError(f.urlErr)
					ui.Text("The list stays as it was; fix the URL, or Esc to clear it.").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
				}
			})
		})
		ui.ScrollView().Style(s.Grow(1), s.Shrink(1)).Children(func() {
			ui.Column().Style(s.Padding(widgets.Pad(0, widgets.SpaceSM, widgets.SpaceSM))).Role(ui.RoleListBox).Label("Engines").Children(func() {
				ui.Dynamic(func() {
					_ = f.verSig().Get()
					shown := shownChoices()
					filtering := f.query != "" && !looksLikeURL(f.query)
					if len(shown) == 0 {
						ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceSM)), s.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
							ui.Text("No engine matches “" + strings.TrimSpace(f.query) + "”.").Style(s.FontWeight(600))
							ui.Text("A URL or a file path works here too.").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
						})
					}
					group := ""
					for _, e := range shown {
						if e.group != group {
							group = e.group
							navHeadingText(group, false).Style(s.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceSM, widgets.SpaceXS)))
						}
						f.engineRow(e)
					}
					if filtering {
						ui.Text(strconv.Itoa(len(shown))+" of "+strconv.Itoa(len(all))+" · Esc clears").Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()), s.Padding(widgets.Pad(widgets.SpaceMD, widgets.SpaceSM)))
					}
				})
			})
		})
		ui.Column().Style(s.BorderColor(s.Palette.Border), s.Padding(widgets.PadBarY), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			footerRow := func(label string, icon *ui.SVG, then func(*project.Project)) {
				b := widgets.RowButton(label, false)
				b.Children(func() {
					ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center)).Children(func() {
						ui.Icon(icon).Style(s.FontSize(widgets.IconMedium), s.TextColor(widgets.MutedColor()))
						ui.Text(label).Style(s.TextColor(widgets.MutedColor()))
					})
				})
				b.OnClick(func() {
					p := f.project
					f.dismiss.Close(f.open, f.inputs(), func() { then(p) })
				})
			}
			if f.editing == nil {
				footerRow("Find Local Databases…", widgets.IconSearch, a.openLocalDatabases)
			}
			footerRow("Import from DBeaver…", widgets.IconDownload, a.openDBeaverImport)
		})
	})
}

// engineRow is a row of the engine list, which a click chooses.
func (f *connForm) engineRow(e engineChoice) {
	c := ui.Current()
	chosen := e.choice() == f.chosenChoice()
	label := e.engine.Label()
	if e.preset != nil {
		label = e.preset.label
	}
	rowStyle := s.Dynamic(func() s.Attr {
		return s.Hover(s.Background(widgets.PaletteFor(c).Hover))
	})
	if chosen {
		rowStyle = s.Background(func() s.Color { return widgets.ChosenRowFor(c) })
	}
	row := ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center), s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM)), s.Radius(widgets.RadiusMedium), rowStyle).
		Role(ui.RoleOption).Label(e.choice()).AccessSelected(chosen)
	row.Children(func() {
		widgets.EngineBadge(e.engine, true)
		weight := 400
		if chosen {
			weight = 600
		}
		ui.Text(label).Style(s.FontWeight(weight), s.SingleLine(true), s.Grow(1), s.Shrink(1)).TooltipTruncated()
		if e.preset != nil {
			ui.Text(e.engine.Label()).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true), s.NoShrink(true))
		}
	})
	row.OnClick(func() {
		f.chooseEngine(e.choice())
	})
}

// stepEngine chooses the row by from the one chosen, among those shown.
func (f *connForm) stepEngine(shown []engineChoice, by int) {
	if len(shown) == 0 {
		return
	}
	i := slices.IndexFunc(shown, func(e engineChoice) bool { return e.choice() == f.chosenChoice() })
	i = max(0, min(i+by, len(shown)-1))
	f.chooseEngine(shown[i].choice())
}
