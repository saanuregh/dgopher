package app

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/trust"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// formSections are the form, in the order a connection is thought
// through: where the database is, who signs in, how carefully it runs,
// how it shows, how it is reached, and the rest.
func (a *App) formSections(c *ui.Context, f *connForm, engine db.Engine, cfg *db.Config) {
	section := func(build func()) { ui.Column(c).Gap(6).Children(build) }
	ui.Column(c).Padding(sheetPadY, sheetPadX).Gap(12).Children(func() {
		noHost := connectionFields(engine).NoHost
		switch {
		case engine.IsFile():
			section(func() { a.fileSection(c, f, engine) })
		case noHost:
			section(func() { serviceSection(c, f, engine) })
			section(func() { a.signInSection(c, f, engine, cfg) })
		default:
			section(func() { a.serverSection(c, f, engine) })
			section(func() { a.signInSection(c, f, engine, cfg) })
		}
		section(func() { safetySection(c, f, engine, cfg) })
		section(func() { a.shownAsSection(c, f, cfg) })
		if !engine.IsFile() && !noHost {
			section(func() { a.networkSection(c, f, cfg) })
		}
		section(func() { a.onConnectSection(c, f, engine) })
		section(func() { optionsSection(c, f, engine) })
	})
}

// fileSection is where a file engine's database is.
func (a *App) fileSection(c *ui.Context, f *connForm, engine db.Engine) {
	sectionHeading(c, "File", nil)
	ui.Field(c, "Database file", func() {
		ui.Row(c).Gap(6).Children(func() {
			f.focusIf(fieldDatabase, ui.TextInput(c, &f.cfg.Database).Placeholder("/path/to/database").Grow(1))
			if ui.Button(c, "Choose…").Clicked() {
				a.chooseFile(engine)
			}
			if ui.Button(c, "New…").Tooltip("Create an empty " + engine.Label() + " database").Clicked() {
				a.newDatabaseFile(engine)
			}
		})
	}).Error(f.showError(fieldDatabase, f.fileError()))
}

// hostPaste reads a URL pasted or entered in Host, as the search box
// does, from before, the host before this frame's change. The URL never
// stays: one that cannot be read gives the host back as it was before it,
// and the reason, which does not repeat it.
func (a *App) hostPaste(f *connForm, in ui.Element, before string) {
	now := f.cfg.Host
	if in.Changed() {
		f.hostURLErr = ""
		if !strings.Contains(before, "://") && strings.Contains(now, "://") {
			f.hostBeforeURL = before
		}
	}
	if !strings.Contains(now, "://") || !pastedOrEntered(in, before, now) {
		return
	}
	if why := a.fillPasted(f, now); why != "" {
		f.cfg.Host, f.hostURLErr = f.hostBeforeURL, why
	}
}

// serverSection is where a server engine's database is: its host and
// port, the servers beside it, and the database.
func (a *App) serverSection(c *ui.Context, f *connForm, engine db.Engine) {
	mode, topology := db.RedisStandalone, false
	if engine.Base() == db.Redis {
		mode, topology = redisModes[f.redisMode], true
	}
	port, protocol := engine.DefaultPort(), false
	if engine == db.ClickHouse {
		port, protocol = clickHouseDefaultPort(chProtocols[f.chProtocol], f.tlsMode()), true
	}
	if mode == db.RedisSentinel {
		port = db.SentinelPort
	}
	title := "Server"
	if engine.IsDocument() || mode != db.RedisStandalone {
		title = "Servers"
	}
	sectionHeading(c, title, func() {
		if engine.WarpgatePort() != 0 || engine.IsKeyValue() || engine.IsDocument() {
			a.warpgateLink(c, f)
		}
		switch {
		case protocol:
			was := f.chProtocol
			if ui.Segmented(c, &f.chProtocol, chProtocolLabels...).Label("Protocol").Changed() {
				next := f.chProtocol
				f.chProtocol = was
				f.switchClickHouseProtocol(next)
			}
		case topology:
			ui.Segmented(c, &f.redisMode, redisModeLabels...).Label("Topology")
		case engine.IsDocument():
			mongoSRVChoice(c, f)
		}
	})
	host := func(label string) func() {
		return func() {
			ui.Field(c, label, func() {
				before := f.cfg.Host
				in := ui.TextInput(c, &f.cfg.Host).Placeholder(f.hostPlaceholder())
				a.hostPaste(f, in, before)
				f.focusIf(fieldHost, in)
			}).Error(f.showError(fieldHost, f.hostURLErr))
			if note := f.hostSetNote(); note != "" {
				fieldNote(c, note, "", widgets.PaletteOf(c).Muted)
			}
		}
	}
	portCell := func() { f.portCell(c, fieldPort, &f.port, strconv.Itoa(port), "", "port") }
	dbLabel, dbPlaceholder := engine.DatabaseField()
	database := func(label, tip string) func() {
		return func() {
			sheetField(c, label, tip, nil, func() {
				f.focusIf(fieldDatabase, ui.TextInput(c, &f.cfg.Database).Placeholder(dbPlaceholder).Label(dbLabel))
			}).Error(f.fieldError(fieldDatabase))
		}
	}
	switch {
	case engine.IsDocument():
		mongoServerFields(c, f, host("Host"), portCell, database(dbLabel, ""), port)
	case topology:
		f.redisServerFields(c, engine, mode, host, portCell, database, port)
	case dbLabel == "":
		fieldRow(c, span(10, host("Host")), span(2, portCell))
	default:
		fieldRow(c, span(6, host("Host")), span(2, portCell), span(4, database(dbLabel, "")))
		if connectionFields(engine).SID {
			ui.Checkbox(c, &f.cfg.Oracle.SID, "It is the instance's SID, not a service name").
				Tooltip("Older connections name the instance by its SID; a pluggable database is reached by its service.")
		}
	}
}

// redisServerFields are the servers of a key-value engine's topology:
// one server, a cluster's nodes, or the sentinels watching a master.
func (f *connForm) redisServerFields(c *ui.Context, engine db.Engine, mode db.RedisMode, host func(string) func(), port func(), database func(label, tip string) func(), defaultPort int) {
	keyValue, _ := db.KeyValue(engine)
	separator := func() {
		ui.Field(c, "Separator", func() {
			ui.TextInput(c, &f.cfg.KeySeparator).Placeholder(keyValue.DefaultKeySeparator()).Font(widgets.MonoFont).
				Label("Key separator").Tooltip("Key separator: splits key names into folders in the key browser.")
		})
	}
	more := func(label, tip string) func() {
		return func() {
			p := strconv.Itoa(defaultPort)
			sheetField(c, label, tip, nil, func() {
				f.focusIf(fieldNodes, ui.TextInput(c, &f.cfg.Redis.Nodes).Placeholder("10.0.0.2:"+p+", 10.0.0.3:"+p).
					Font(widgets.MonoFont).FontSize(widgets.TextBody).Label(label))
			}).Error(f.fieldError(fieldNodes))
		}
	}
	const anyOne = "Any one that answers is enough; more keep the connection working when one is down."
	switch mode {
	case db.RedisCluster:
		fieldRow(c, span(8, host("A node")), span(2, port), span(2, separator))
		if keyValue.ClusterDatabases() {
			fieldRow(c, span(10, more("More nodes", anyOne)),
				span(2, database("Database", "A database other than 0 needs cluster-databases set on the servers (Valkey 9.0 and later).")))
		} else {
			fieldRow(c, span(12, more("More nodes", anyOne)))
		}
	case db.RedisSentinel:
		fieldRow(c, span(6, host("A sentinel")), span(2, port), span(4, func() {
			sheetField(c, "Master name", "The master the sentinels watch: the connection follows it to its replacement after a failover.", nil, func() {
				f.focusIf(fieldMaster, ui.TextInput(c, &f.cfg.Redis.Master).Placeholder("mymaster").Label("Master name"))
			}).Error(f.fieldError(fieldMaster))
		}))
		fieldRow(c, span(8, more("More sentinels", anyOne)), span(2, database("Database", "")), span(2, separator))
	default:
		fieldRow(c, span(6, host("Host")), span(2, port), span(2, database("Database", "")), span(2, separator))
	}
}

// serviceSection is which of a hosted service's databases the connection
// opens, as MotherDuck's, reached by the service's name, not a host.
func serviceSection(c *ui.Context, f *connForm, engine db.Engine) {
	sectionHeading(c, "Server", nil)
	label, placeholder := engine.DatabaseField()
	sheetField(c, label, "One of the account's databases, or, empty, all of them: the connection opens its default one, and the others are reached by their names.", nil, func() {
		f.focusIf(fieldDatabase, ui.TextInput(c, &f.cfg.Database).Placeholder(placeholder).Label(label))
	}).Error(f.fieldError(fieldDatabase))
}

// signInSection is who connects, and how the password comes.
func (a *App) signInSection(c *ui.Context, f *connForm, engine db.Engine, cfg *db.Config) {
	sectionHeading(c, "Sign in", nil)
	if fields := connectionFields(engine); fields.Token {
		// A token alone: no user.
		fieldRow(c, span(12, func() { a.passwordField(c, f, cfg) }))
		if fields.TokenNote != "" {
			fieldNote(c, fields.TokenNote, "", widgets.PaletteOf(c).Muted)
		}
	} else {
		fieldRow(c, span(6, func() {
			ui.Field(c, "User", func() {
				f.focusIf(fieldUser, ui.TextInput(c, &f.cfg.User).Placeholder(engine.DefaultUser()))
			}).Error(f.fieldError(fieldUser))
		}), span(6, func() { a.passwordField(c, f, cfg) }))
	}
	if cfg.Identity == db.IdentityAWS && f.passwordSource() == trust.SourceIdentity {
		fieldRow(c, span(6, func() {
			ui.Field(c, "AWS region", func() {
				ui.TextInput(c, &f.cfg.IdentityRegion).Placeholder("the profile's").Label("AWS region")
			})
		}), span(6, func() {
			ui.Field(c, "AWS profile", func() {
				ui.TextInput(c, &f.cfg.IdentityProfile).Placeholder("default").Label("AWS profile")
			})
		}))
	}
	if engine.ClearTextPassword() && f.passwordSource() != trust.SourceIdentity {
		ui.Checkbox(c, &f.cfg.ClearTextPassword, "Send the password as clear text").
			Tooltip("As logging in through LDAP or PAM needs: only over verified TLS, Verify certificate and host.")
	}
	mongoLoginFields(c, f, engine)
	if cfg.Redis.Mode == db.RedisSentinel {
		a.sentinelFields(c, f)
	}
}

// safetySection is how carefully statements run: the environment, and
// what the connection refuses.
func safetySection(c *ui.Context, f *connForm, engine db.Engine, cfg *db.Config) {
	t := c.Theme()
	sectionHeading(c, "Safety", nil)
	unchosen := f.environmentUnchosen(cfg)
	why := ""
	if unchosen {
		why = "Choose one. It sets how carefully statements run on " + unchosenWhere(cfg) + "."
	}
	ui.Column(c).Children(func() {
		var ask func()
		if unchosen {
			ask = func() {
				ui.Text(c, "choose one").FontSize(widgets.TextSmall).TextColor(t.Accent).SingleLine().Tooltip(why)
			}
		}
		sheetRow(c, rowOf{name: "Environment", mark: true, extra: ask, problem: f.fieldError(fieldEnvironment),
			tip:     "How carefully statements run: what asks first before a write. On staging and production, the band and the questions before a write keep the environment's color.",
			control: func() { environmentChoice(c, f, unchosen, why) }})
		sheetRow(c, rowOf{name: "Read-only", mark: true, tip: readOnlyLabel(engine), control: func() {
			ui.Switch(c, &f.cfg.ReadOnly).Label("Read-only")
		}})
		sheetRow(c, rowOf{name: "No rows to the AI chat", mark: true, tip: "No rows to the AI chat: its agent reads the schema and writes SQL, but sees no data", control: func() {
			ui.Switch(c, &f.cfg.NoRowsToChat).Label("No rows to the AI chat")
		}})
	})
}

// environmentChoice chooses the environment: one track, as the engine's,
// as wide as its names, the chosen in its color, the others with a dot of
// theirs; one weight, so nothing moves as the choice does. While the user
// has to choose, none shows chosen, as config()'s is not their choice,
// and the track has the accent's border; why says so to assistive
// technology. A radio group, as SegmentedBase always shows one chosen.
func environmentChoice(c *ui.Context, f *connForm, unchosen bool, why string) {
	t := c.Theme()
	chosen := f.env
	if unchosen {
		chosen = -1
	}
	was := chosen
	track := ui.RadioGroup(c, func() {
		for i, e := range db.Environments() {
			s := ui.RadioBase(c, &chosen, i).Padding(4, 10).Radius(widgets.RadiusMedium).Center().Tooltip(envHelp(e))
			if s.Clicked() {
				f.envChosen = true
			}
			col := widgets.EnvironmentColor(e)
			on := i == chosen
			fill, ink := widgets.EnvironmentLabel(e, col, t.Surface)
			if on {
				s.Background(fill)
			} else if s.Hovered() {
				s.Background(t.SurfaceHover)
			}
			s.Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					dot := ui.Box(c).Size(8, 8).Radius(widgets.RadiusRound).Background(col)
					txt := ui.Text(c, e.Label()).FontWeight(500).SingleLine()
					if on {
						txt.TextColor(ink)
						// On a solid fill the dot would vanish in it.
						if e == db.Staging || e == db.Production {
							dot.Background(ink)
						}
					}
				})
			})
		}
	}).Row().Gap(2).Padding(2).Radius(widgets.RadiusLarge).Background(t.Surface).Label("Environment")
	if unchosen {
		track.Border(1, t.Accent).Tooltip(why)
	}
	f.focusIf(fieldEnvironment, track)
	if chosen != was {
		f.envChosen = true
	}
	if chosen >= 0 {
		f.env = chosen
	}
}

// shownAsSection is how the connection shows: its name, ID and color,
// and where it is kept, when there is a choice.
func (a *App) shownAsSection(c *ui.Context, f *connForm, cfg *db.Config) {
	sectionHeading(c, "Shown as", nil)
	name := func() {
		derived := cfg.Name
		if strings.TrimSpace(f.cfg.Name) != "" || derived == "" {
			derived = "the host's name"
		}
		sheetField(c, "Name", "An empty name takes the host's, or the file's.", nil, func() {
			f.focusIf(fieldName, ui.TextInput(c, &f.cfg.Name).Placeholder(derived).Label("Name"))
		}).Error(f.fieldError(fieldName))
	}
	if f.editing == nil {
		fieldRow(c, span(6, name), span(6, func() { colorField(c, f) }))
	} else {
		fieldRow(c, span(7, name), span(5, func() { a.idField(c, f) }))
		colorField(c, f)
	}
	project := func() {
		ui.Field(c, "Project", func() {
			if ui.Select(c, &f.projectSel, a.projectLabels()).Label("Project").Changed() {
				f.project = a.projectByLabel(f.projectSel)
			}
		}).Tooltip("Saved in its " + project.File + ", without passwords, to commit with the project.").Error(f.fieldError(fieldProject))
	}
	// folderField drops a folder of another project, and shows none
	// where the project has none.
	folder := func() { folderField(c, f) }
	if f.project == nil && f.editing == nil {
		a.saveInField(c, f)
		return
	}
	// Editing, the header names the project, which cannot change here.
	projectShown := f.editing == nil && len(a.usableProjects()) > 1
	folderShown := f.project != nil && len(f.project.Folders) > 0
	switch {
	case projectShown && folderShown:
		fieldRow(c, span(6, project), span(6, folder))
	case projectShown:
		fieldRow(c, span(6, project))
		folder()
	case folderShown:
		fieldRow(c, span(6, folder))
	default:
		folder()
	}
}

// idField is the ID of a connection being edited, which query files name
// it by, with a button that makes it from the name.
func (a *App) idField(c *ui.Context, f *connForm) {
	sheetField(c, "ID", "Query files name the connection by it, in their first lines: -- connection: "+f.id, nil, func() {
		ui.Row(c).Gap(6).Children(func() {
			f.focusIf(fieldID, ui.TextInput(c, &f.id).Font(widgets.MonoFont).Label("ID").Grow(1))
			fromName := a.idFromName(f.editing.Project, f.cfg.Name, f.editing)
			b := widgets.IconButton(c, widgets.IconRefresh, "ID from the name").Tooltip("Make the ID from the name: " + fromName)
			if widgets.Clicked(b, widgets.When(fromName == strings.TrimSpace(f.id), "The ID is already the one made from the name")) {
				f.id = fromName
			}
		})
	}).Error(f.fieldError(fieldID))
}

// connectionColors are the colors offered for a connection, apart from
// its environment's. None is an environment's: a development connection
// in production's red would cry wolf, and production in green would hide.
var connectionColors = []struct{ name, hex string }{
	{"Blue", "#2563eb"}, {"Violet", "#7c3aed"}, {"Pink", "#db2777"}, {"Orange", "#ea580c"},
	{"Yellow", "#ca8a04"}, {"Lime", "#65a30d"}, {"Teal", "#0d9488"}, {"Cyan", "#0891b2"}, {"Slate", "#64748b"},
}

// readOnlyLabel is the read-only checkbox's tooltip, saying whether the
// server refuses writes too.
func readOnlyLabel(e db.Engine) string {
	if since := e.ServerReadOnlySince(); e.ServerEnforcesReadOnly() && since != "" {
		return "Read-only: refuse every write (the server enforces it too from " + e.Label() + " " + since + "; before, the app's check alone)"
	}
	if e.ServerEnforcesReadOnly() {
		return "Read-only: refuse every write (the server enforces it too)"
	}
	return "Read-only: refuse every write (the app's check alone: " + e.Label() + " has no read-only session)"
}

// colorField chooses the connection's color: its environment's, shown as
// Auto, one of connectionColors, or any other.
func colorField(c *ui.Context, f *connForm) {
	t := c.Theme()
	env := db.Environments()[f.env]
	ring := func(r ui.Element, on bool) {
		if on {
			r.Border(2, t.Background).Shadow(0, 0, 0, 2, t.Text)
		}
	}
	sheetField(c, "Color", "Marks the connection in the navigator and its tabs, and the band above its work. On staging and production, the band and the questions before a write keep the environment's color, and the status bar names it whatever the color.", nil, func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).MinHeight(30).Children(func() {
			ui.RadioGroup(c, func() {
				auto := "The environment's (" + env.Label() + ")"
				r := ui.RadioBase(c, &f.cfg.Color, "").Height(20).Padding(0, 7).Radius(widgets.RadiusRound).Center().
					Background(widgets.EnvironmentColor(env)).Label(auto).Tooltip(auto)
				r.Children(func() {
					ui.Text(c, "Auto").FontSize(widgets.TextMeta).FontWeight(600).TextColor(ui.RGB(255, 255, 255))
				})
				ring(r, f.cfg.Color == "")
				for _, cc := range connectionColors {
					d := ui.RadioBase(c, &f.cfg.Color, cc.hex).Size(16, 16).Radius(widgets.RadiusRound).Background(ui.Hex(cc.hex)).Label(cc.name).Tooltip(cc.name)
					ring(d, f.cfg.Color == cc.hex)
				}
			}).Row().Gap(4).Label("Color")
			custom := widgets.EnvColor(&db.Config{Color: f.cfg.Color, Env: env})
			own := f.cfg.Color != "" && !slices.ContainsFunc(connectionColors, func(cc struct{ name, hex string }) bool { return cc.hex == f.cfg.Color })
			other := ui.ButtonBase(c).Size(18, 18).Radius(widgets.RadiusRound).Center().Label("Other color").Tooltip("Other color").Expanded(f.colorPicker)
			if own {
				other.Background(custom)
				ring(other, true)
			} else {
				other.Border(1, t.Border.Mix(t.Text, 0.25)).Children(func() {
					ui.Icon(c, widgets.IconPlus).FontSize(widgets.IconSmall).TextColor(widgets.PaletteOf(c).Muted)
				})
			}
			if other.Clicked() {
				f.colorPicker = !f.colorPicker
			}
			f.focusIf(fieldColor, other)
			ui.Popover(c, other, &f.colorPicker, func() {
				if ui.ColorPicker(c, &custom).Label("Other color").Changed() {
					f.cfg.Color = widgets.HexColor(custom)
				}
			})
		})
	}).Error(f.fieldError(fieldColor))
}

func (f *connForm) fileError() string {
	p := strings.TrimSpace(f.cfg.Database)
	if p == "" || p == ":memory:" {
		f.fileErr = fileErrCache{}
		return ""
	}
	now := time.Now()
	if f.now != nil {
		now = f.now()
	}
	if !f.fileErr.checkedAt.IsZero() &&
		f.fileErr.path == p &&
		f.fileErr.engine == f.engine &&
		f.fileErr.readOnly == f.cfg.ReadOnly &&
		now.Sub(f.fileErr.checkedAt) < fileStatTTL {
		return f.fileErr.err
	}
	msg := ""
	if _, err := os.Stat(db.ExpandPath(p)); err != nil {
		msg = "No such file"
	}
	f.fileErr = fileErrCache{
		path:      p,
		engine:    f.engine,
		readOnly:  f.cfg.ReadOnly,
		checkedAt: now,
		err:       msg,
	}
	return msg
}

func envHelp(e db.Environment) string {
	switch e {
	case db.Production:
		return "Every write asks first; destructive ones need the connection's name typed. Manual commit."
	case db.Staging:
		return "Schema changes and destructive statements ask first."
	}
	return "Destructive statements (DROP, TRUNCATE, DELETE without WHERE) ask first."
}

// unchosenWhere is where a connection whose environment is to be chosen
// runs its statements: its server, or these servers for several.
func unchosenWhere(cfg *db.Config) string {
	if hostHoldsURL(cfg.Host) {
		return "this server"
	}
	if hosts := serverHosts(cfg); !strings.Contains(hosts, ", ") {
		return hosts
	}
	return "these servers"
}
