package app

import (
	"cmp"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/dbeaver"
	"dgopher/internal/lists"
	"dgopher/internal/project"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// dbeaverImport is the dialog importing the connections DBeaver saved
// into a project.
type dbeaverImport struct {
	open       *ui.Signal[bool]
	dir        *ui.Signal[string] // the DBeaver folder read
	dirs       []string           // the folders offered: those found, and one chosen
	dirsVer    *ui.Signal[uint64]
	project    *project.Project
	projectSel *ui.Signal[string] // its label in the project choice
	entries    []dbeaver.Entry
	entriesVer *ui.Signal[uint64]
	from       []string // each entry's DBeaver project
	// fromSeveral is whether the entries come from more than one DBeaver
	// project, so each row names its own.
	fromSeveral bool
	chosen      []*ui.Signal[bool]
	// envs are the environments chosen here, by label, for the remote
	// servers DBeaver left on its default type: chooseEnv until chosen.
	envs []*ui.Signal[string]
	// passwords is the user's consent to keep DBeaver's saved passwords
	// in the keychain; off until given.
	passwords *ui.Signal[bool]
	loading   *ui.Signal[bool]
	reads     int // only the latest read's result is kept
	err       *ui.Signal[string]
	dismiss   widgets.DismissGuard
}

// openDBeaverImport opens the dialog on DBeaver's own folder, into p, or
// the current project when p is nil.
func (a *App) openDBeaverImport(p *project.Project) {
	if p == nil || p.Err != "" {
		p = a.currentProject()
	}
	if p == nil || p.Err != "" {
		if ps := a.usableProjects(); len(ps) > 0 {
			p = ps[0]
		}
	}
	if p == nil {
		a.toast("Add a project first: connections are kept in one.", "", nil)
		return
	}
	d := &dbeaverImport{
		open:       ui.NewSignal(true),
		dir:        ui.NewSignal(""),
		dirs:       dbeaver.DataDirs(),
		dirsVer:    ui.NewSignal[uint64](0),
		project:    p,
		projectSel: ui.NewSignal(a.projectLabel(p)),
		entriesVer: ui.NewSignal[uint64](0),
		passwords:  ui.NewSignal(false),
		loading:    ui.NewSignal(false),
		err:        ui.NewSignal(""),
	}
	a.dialogSlots.dbeaverImport.Set(d)
	if len(d.dirs) > 0 {
		a.readDBeaver(d, d.dirs[0])
	} else {
		d.err.Set("DBeaver's folder was not found: choose it.")
	}
}

// readDBeaver reads the connections of every DBeaver project under dir.
func (a *App) readDBeaver(d *dbeaverImport, dir string) {
	d.dir.Set(dir)
	d.loading.Set(true)
	d.err.Set("")
	if !slices.Contains(d.dirs, dir) {
		d.dirs = append(d.dirs, dir)
		d.dirsVer.Set(d.dirsVer.Peek() + 1)
	}
	d.reads++
	n := d.reads
	a.Background(func() func() {
		var entries []dbeaver.Entry
		var from, problems []string
		projects, err := dbeaver.Projects(dir)
		for _, p := range projects {
			es, err := dbeaver.Read(p)
			if err != nil {
				problems = append(problems, p.Name+": "+err.Error())
				continue
			}
			entries = append(entries, es...)
			for range es {
				from = append(from, p.Name)
			}
		}
		return func() {
			if d.reads != n || a.dialogSlots.dbeaverImport.Peek() != d {
				return
			}
			d.loading.Set(false)
			d.entries, d.from = entries, from
			d.envs = make([]*ui.Signal[string], len(entries))
			for i := range entries {
				d.envs[i] = ui.NewSignal(chooseEnv)
			}
			d.fromSeveral = len(slices.Compact(slices.Clone(from))) > 1
			switch {
			case err != nil:
				d.err.Set(err.Error())
			case len(projects) == 0:
				d.err.Set("No DBeaver connections in " + dir + ".")
			default:
				d.err.Set(strings.Join(problems, "\n"))
			}
			a.chooseDBeaverDefaults(d)
			d.entriesVer.Set(d.entriesVer.Peek() + 1)
		}
	})
}

// chooseDBeaverDefaults ticks every entry that can be imported, is not
// in the project already, and needs no environment chosen.
func (a *App) chooseDBeaverDefaults(d *dbeaverImport) {
	d.chosen = make([]*ui.Signal[bool], len(d.entries))
	for i := range d.entries {
		d.chosen[i] = ui.NewSignal(d.entries[i].Skip == "" && !d.needsEnvPeek(i))
	}
	a.untickDBeaverDuplicates(d)
}

// untickDBeaverDuplicates unticks the entries the project has already,
// keeping the other ticks, as when the project changes.
func (a *App) untickDBeaverDuplicates(d *dbeaverImport) {
	for i := range d.entries {
		if a.dbeaverDuplicate(d, i) != "" {
			d.chosen[i].Set(false)
		}
	}
}

// needsEnv reports whether the entry is a server elsewhere whose
// environment DBeaver left at its default, and none is chosen here yet:
// as the connection form, import does not take Development, which asks
// nothing before a write, for one.
func (d *dbeaverImport) needsEnv(i int) bool {
	if !d.asksEnv(i) {
		return false
	}
	v := d.envs[i].Get()
	return v == "" || v == chooseEnv
}

func (d *dbeaverImport) needsEnvPeek(i int) bool {
	if !d.asksEnv(i) {
		return false
	}
	v := d.envs[i].Peek()
	return v == "" || v == chooseEnv
}

// asksEnv reports whether the entry's environment is chosen here: a
// server elsewhere left on DBeaver's default type, which can be imported.
func (d *dbeaverImport) asksEnv(i int) bool {
	e := &d.entries[i]
	return e.Skip == "" && !e.EnvChosen && remote(&e.Config)
}

// chooseDBeaverEnv sets an entry's environment from its label, with the
// environment's own commit default, and ticks it.
func (d *dbeaverImport) chooseDBeaverEnv(i int, label string) {
	for _, env := range db.Environments() {
		if env.Label() == label {
			d.envs[i].Set(label)
			d.entries[i].Config.Env, d.entries[i].Config.Commit = env, db.CommitDefault
			d.chosen[i].Set(true)
		}
	}
}

// dbeaverDuplicate says which connection of the project the entry is,
// "" when none.
func (a *App) dbeaverDuplicate(d *dbeaverImport, i int) string {
	for _, cn := range a.projectConns(d.project) {
		if sameTarget(&cn.Config, &d.entries[i].Config) {
			return cn.Config.Name
		}
	}
	return ""
}

// sameTarget reports whether two connections reach the same database as
// the same user, through the same SSH server: the same file, for a file
// engine.
func sameTarget(x, y *db.Config) bool {
	if x.Engine != y.Engine {
		return false
	}
	if x.Engine.IsFile() {
		return filepath.Clean(x.Database) == filepath.Clean(y.Database)
	}
	return strings.EqualFold(destination(*x), destination(*y)) && x.Database == y.Database && x.User == y.User
}

// chooseDBeaverFolder asks for a DBeaver folder, off the UI thread.
func (a *App) chooseDBeaverFolder(d *dbeaverImport) {
	dialog := host.FileDialog(a)
	dialog.Failed = func(err error) {
		if a.dialogSlots.dbeaverImport.Peek() == d {
			d.err.Set(err.Error())
		}
	}
	widgets.ChoosePath(dialog, mygo.OpenDialogOptions{Title: "Choose DBeaver's Folder", Directory: true}, func(path string) {
		if a.dialogSlots.dbeaverImport.Peek() == d {
			a.readDBeaver(d, path)
		}
	})
}

func (d *dbeaverImport) count() int {
	d.entriesVer.Get()
	n := 0
	for i, on := range d.chosen {
		if on.Get() && d.entries[i].Skip == "" {
			n++
		}
	}
	return n
}

// withSecrets reports whether a chosen entry has a saved password.
func (d *dbeaverImport) withSecrets() bool {
	d.entriesVer.Get()
	for i, on := range d.chosen {
		if on.Get() && d.entries[i].HasSecrets() {
			return true
		}
	}
	return false
}

func (d *dbeaverImport) view(a *App) *ui.Signal[bool] {
	keychain := a.st.Secrets().Available()
	widgets.Modal(d.open, widgets.DialogLarge, func() {
		ui.Column().Style(widgets.FlexFill, style.MaxHeight(widgets.ModalMaxHeight(0)), style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
			widgets.DialogTitle("Import from DBeaver").Style(style.NoShrink(true))
			ui.ScrollView().Style(style.Shrink(1), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
					ui.Form(func() {
						ui.Field("DBeaver folder", func() {
							ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
								ui.Select(d.dir, func() []string {
									d.dirsVer.Get()
									return d.dirs
								}).Label("DBeaver folder").Style(style.Grow(1), style.Shrink(1)).OnChange(func() {
									a.readDBeaver(d, d.dir.Peek())
								})
								ui.Button("Choose…").Tooltip("A DBeaverData, workspace6 or project folder").OnClick(func() {
									a.chooseDBeaverFolder(d)
								})
							})
						})
						ui.Field("Into project", func() {
							ui.Select(d.projectSel, func() []string {
								a.projectsVer.Get()
								return a.projectLabels()
							}).Label("Into project").OnChange(func() {
								if p := a.projectByLabel(d.projectSel.Peek()); p != nil {
									d.project = p
									a.untickDBeaverDuplicates(d)
									d.entriesVer.Set(d.entriesVer.Peek() + 1)
								}
							})
						})
					})
					ui.DynamicOn(func() uint64 {
						if d.loading.Get() {
							return 0
						}
						return d.entriesVer.Get() + 1
					}, func(state uint64) {
						if state == 0 {
							ui.Text("Reading DBeaver's connections…").Style(style.TextColor(widgets.MutedColor()))
							return
						}
						if len(d.entries) > 0 {
							ui.ScrollView().Style(style.MaxHeight(360), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(widgets.RadiusMedium)).Children(func() {
								ui.Column().Style(style.Padding(widgets.Pad(widgets.SpaceXS, 0))).Children(func() {
									dbeaverHeader()
									for i := range d.entries {
										a.dbeaverRow(d, i)
									}
								})
							})
						}
					})
					ui.DynamicOn(d.err.Get, func(msg string) {
						if msg != "" {
							widgets.FormError(msg).Selectable()
						}
					})
					ui.Checkbox(d.passwords, "Import saved passwords into the keychain").
						Disabled(func() bool { return !keychain || !d.withSecrets() }).
						Tooltip(func() string {
							switch {
							case !keychain:
								return "No system keychain is available: each connection asks for its password."
							case !d.withSecrets():
								return "DBeaver saved no password for the connections chosen."
							}
							return "DBeaver keeps them encrypted with a key written in its source. They go to the system keychain, never to " + project.File + "."
						})
				})
			})
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Spacer()
				ui.Button("Cancel").OnClick(func() {
					d.open.Set(false)
				})
				widgets.OnConfirmUnless(
					widgets.MorphPrimaryButton(func() string { return fmt.Sprintf("Import %d", d.count()) }).Key("import"),
					func() string {
						return cmp.Or(
							widgets.When(d.loading.Get(), "DBeaver's connections are being read"),
							widgets.When(d.count() == 0, "Choose the connections to import"),
						)
					},
					func() { a.importDBeaver(d) },
				)
			})
		})
	})
	// Only the consent counts as typed: the ticks start as the read left them.
	d.dismiss.Keep(d.open, func() any { return d.passwords.Peek() }, nil)
	return d.open
}

func (*dbeaverImport) onClose(*App) {}

// dbeaverHeader names dbeaverRow's columns, in the same widths.
func dbeaverHeader() {
	label := func(s string, width float32) {
		ui.Text(s).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Width(width))
	}
	ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD))).Children(func() {
		// The checkbox and the colour bar.
		ui.Box().Style(style.Width(16))
		ui.Box().Style(style.Width(4))
		ui.Text("Name").Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Grow(1), style.Shrink(1))
		label("Engine", 90)
		label("Where", 200)
		label("Environment", 140)
		label("Status", 100)
	})
}

// dbeaverRow is one connection: its choice, name, engine, where it goes,
// and why it is not chosen, with the detail on hover.
func (a *App) dbeaverRow(d *dbeaverImport, i int) {
	e := &d.entries[i]
	dup := ""
	if e.Skip == "" {
		dup = a.dbeaverDuplicate(d, i)
	}
	ui.Row().Key("dbeaver-"+d.from[i]+"/"+e.ID).Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center), style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD))).Children(func() {
		ui.Checkbox(d.chosen[i], "").Label("Import " + e.Config.Name).
			Disabled(func() bool { return e.Skip != "" || d.needsEnv(i) }).
			Tooltip(func() string {
				if d.needsEnv(i) {
					return "Choose its environment first"
				}
				return ""
			})
		ui.Box().Style(style.Width(4), style.Height(16), style.Radius(widgets.RadiusMicro), style.Background(func() style.Color {
			d.envs[i].Get()
			return widgets.EnvColor(&e.Config)
		}))
		name := e.Config.Name
		if e.Folder != "" {
			name = e.Folder + "/" + name
		}
		if d.fromSeveral {
			name = d.from[i] + ": " + name
		}
		ui.Text(name).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1))
		if e.Config.Engine != "" {
			ui.Text(e.Config.Engine.Label()).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.EngineColor(e.Config.Engine)), style.SingleLine(true), style.Width(90))
		} else {
			ui.Text(e.Driver).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Width(90))
		}
		ui.Text(dbeaverWhere(&e.Config)).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Width(200))
		if d.asksEnv(i) {
			// DBeaver's default type says nothing of the server: chosen here.
			ui.Select(d.envs[i], dbeaverEnvLabels).Key("env").Label("Environment of "+e.Config.Name).
				Style(widgets.FontSize(widgets.TextSmall), style.Width(140)).OnChange(func() {
				d.chooseDBeaverEnv(i, d.envs[i].Peek())
			})
		} else {
			ui.Text(e.Config.Env.Label()).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Width(140))
		}
		switch {
		case e.Skip != "":
			ui.Text("Not supported").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Width(100)).Tooltip(e.Skip)
		case dup != "":
			ui.Text("Already here").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Width(100)).Tooltip("The project has it as " + dup)
		case len(e.Notes) > 0:
			ui.Text("Partly").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Width(100)).Tooltip(strings.Join(e.Notes, "\n"))
		default:
			ui.Box().Style(style.Width(100))
		}
	})
}

// dbeaverFolder is the project's folder a connection in DBeaver's folder
// path goes in: each name the project's folder of that name whatever its
// case, as folders that differ by case alone are not kept apart, and the
// path stopping before a name that cannot be a folder's.
func dbeaverFolder(p *project.Project, path string) string {
	folder := ""
	for name := range strings.SplitSeq(path, "/") {
		name, err := project.CleanFolderName(name)
		if err != nil {
			break
		}
		next := folderPath(folder, name)
		if i := slices.IndexFunc(p.Folders, func(f string) bool { return strings.EqualFold(f, next) }); i >= 0 {
			next = p.Folders[i]
		}
		folder = next
	}
	return folder
}

// chooseEnv is the environment select's label until one is chosen.
const chooseEnv = "Choose…"

// dbeaverEnvLabels are the choices of a row's environment.
var dbeaverEnvLabels = append([]string{chooseEnv}, lists.Map(db.Environments(), db.Environment.Label)...)

// dbeaverWhere is where a connection goes, as a row shows it.
func dbeaverWhere(cfg *db.Config) string {
	switch {
	case cfg.Engine.IsFile():
		return filepath.Base(cfg.Database)
	case cfg.Host == "":
		return ""
	}
	return net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
}

// importDBeaver adds the chosen connections to the project, with their
// passwords in the keychain when the user agreed.
func (a *App) importDBeaver(d *dbeaverImport) {
	if err := d.project.Writable(); err != nil {
		d.err.Set("Could not save " + project.File + ": " + err.Error())
		return
	}
	keychain := a.st.Secrets().Available()
	added := 0
	var retype []string
	for i := range d.entries {
		e := &d.entries[i]
		if !d.chosen[i].Peek() || e.Skip != "" {
			continue
		}
		cfg, secret := withoutSecrets(e.Config), e.Config
		keep := d.passwords.Peek() && keychain
		if secret.Password != "" && !keep && !cfg.Engine.IsFile() {
			// DBeaver had it: asked for, rather than failing to log in
			// without one.
			cfg.AskPassword = true
		}
		if !keep && (secret.SSH.Password != "" || secret.SSH.KeyPassphrase != "" || secret.Proxy.Password != "") {
			retype = append(retype, cfg.Name) // only the database's password is asked for
		}
		if keep {
			// Kept first, under the ID addConn gives, as the form does: a
			// connection is never saved without its passwords.
			secret.ID = a.uniqueConnID(d.project, cfg.Name)
			if err := a.saveSecrets(&secret, true, nil); err != nil {
				d.err.Set("Could not save the passwords of " + cfg.Name + " in the keychain: " + err.Error())
				return
			}
		}
		cfg.Folder = dbeaverFolder(d.project, e.Folder)
		cn := a.addConn(d.project, cfg)
		if cn == nil {
			return // it said why
		}
		if runsCommand(&cn.Config) {
			// Another's file chose what runs on this computer: its first
			// connect asks, as a teammate's would.
			a.distrust(cn)
		}
		a.expandFolder(d.project, cfg.Folder)
		d.chosen[i].Set(false)
		a.Record(&cn.Config, audit.Event{Kind: audit.KindConfig, Detail: "connection added from DBeaver: " + cn.Config.Env.Label() + ", " + connectionSummary(&cn.Config)})
		added++
	}
	d.dismiss.AllowClose()
	d.open.Set(false)
	noun := "connections"
	if added == 1 {
		noun = "connection"
	}
	text := fmt.Sprintf("Imported %d %s from DBeaver into %s.", added, noun, d.project.Name)
	if len(retype) > 0 {
		text += " Type the SSH or proxy password of " + strings.Join(retype, ", ") + " in its settings."
	}
	a.toast(text, "", nil)
}
