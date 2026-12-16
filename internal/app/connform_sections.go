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

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// formSections are the form, in the order a connection is thought
// through: where the database is, who signs in, how carefully it runs,
// how it shows, how it is reached, and the rest. Each section keys its
// DynamicOn only on the shape properties that change its structure so
// arrowing through engines does not tear down the whole form.
func (f *connForm) formSections(a *App) {
	section := func(build func()) { ui.Column().Style(style.Gap(6)).Children(build) }
	curEngine := func() db.Engine {
		_ = f.verSig().Get()
		return engineByLabel(f.engine)
	}
	type networkKey struct {
		show, certPin, wallet bool
	}
	type onConnectKey struct {
		isFile, isSQL bool
	}
	type optionsKey struct {
		tx, isFile, keepAlive, cancel, isSQL bool
	}
	ui.Column().Style(style.Padding(sheetPadY, sheetPadX), style.Gap(12)).Children(func() {
		ui.DynamicOn(curEngine, func(engine db.Engine) {
			noHost := connectionFields(engine).NoHost
			switch {
			case engine.IsFile():
				section(func() { f.fileSection(a, engine) })
			case noHost:
				section(func() { serviceSection(f, engine) })
				section(func() { f.signInSection(a, engine) })
			default:
				section(func() { f.serverSection(a, engine) })
				section(func() { f.signInSection(a, engine) })
			}
		})
		ui.DynamicOn(func() string {
			return readOnlyLabel(curEngine())
		}, func(string) {
			section(func() { safetySection(f, engineByLabel(f.engine)) })
		})
		section(func() { f.shownAsSection(a) })
		ui.DynamicOn(func() networkKey {
			e := curEngine()
			cf := connectionFields(e)
			return networkKey{show: !e.IsFile() && !cf.NoHost, certPin: cf.CertPin, wallet: cf.Wallet}
		}, func(k networkKey) {
			if k.show {
				section(func() { f.networkSection(a, engineByLabel(f.engine)) })
			}
		})
		ui.DynamicOn(func() onConnectKey {
			e := curEngine()
			return onConnectKey{isFile: e.IsFile(), isSQL: e.IsSQL()}
		}, func(onConnectKey) {
			section(func() { f.onConnectSection(a, engineByLabel(f.engine)) })
		})
		ui.DynamicOn(func() optionsKey {
			e := curEngine()
			return optionsKey{
				tx:        e.Transactions(),
				isFile:    e.IsFile(),
				keepAlive: e.IsSQL() && !e.IsFile() && !connectionFields(e).KeepsAlive,
				cancel:    e.OffersCancelChoice(),
				isSQL:     e.IsSQL(),
			}
		}, func(optionsKey) {
			section(func() { optionsSection(f, engineByLabel(f.engine)) })
		})
	})
}

// fileSection is where a file engine's database is.
func (f *connForm) fileSection(a *App, engine db.Engine) {
	sectionHeading("File", nil)
	ui.Field("Database file", func() {
		ui.Row().Style(style.Gap(6)).Children(func() {
			in := ui.TextInput(bindValue(&f.bind, &f.cfg.Database, nil)).Placeholder("/path/to/database").Label("Database file").Style(style.Grow(1))
			f.focusIf(fieldDatabase, in)
			ui.Button("Choose…").OnClick(func() {
				f.chooseFile(a, engine)
			})
			ui.Button("New…").Tooltip("Create an empty " + engine.Label() + " database").OnClick(func() {
				f.newDatabaseFile(a, engine)
			})
		})
	}).Error(f.showErrorFn(fieldDatabase, f.fileError))
}

// hostPasteChange reacts to a change in Host from before to now: a URL
// pasted at once fills the form, and one that cannot be read restores
// hostBeforeURL with the reason.
func (f *connForm) hostPasteChange(before, now string) {
	f.hostURLErr = ""
	if !strings.Contains(before, "://") && strings.Contains(now, "://") {
		f.hostBeforeURL = before
	}
	if !strings.Contains(now, "://") || len(now)-len(before) <= 1 {
		return
	}
	f.applyHostURL(now)
}

func (f *connForm) applyHostURL(now string) {
	if !strings.Contains(now, "://") {
		return
	}
	if why := f.fillPasted(now); why != "" {
		f.cfg.Host, f.hostURLErr = f.hostBeforeURL, why
		f.sync()
	}
}

// serverSection is where a server engine's database is: its host and
// port, the servers beside it, and the database.
func (f *connForm) serverSection(a *App, engine db.Engine) {
	topology := engine.IsKeyValue()
	protocol := false
	if engine == db.ClickHouse {
		protocol = true
	}
	titleFn := func() string {
		_ = f.verSig().Get()
		if engine.IsDocument() || topology && redisModes[f.redisMode] != db.RedisStandalone {
			return "Servers"
		}
		return "Server"
	}
	ui.Row().Style(style.Gap(10), style.Align(style.Center), style.MinHeight(22)).Children(func() {
		ui.Text(func() string { return strings.ToUpper(titleFn()) }).Label(titleFn).Style(style.SingleLine(true), style.NoShrink(true), style.FontSize(widgets.TextMeta), style.FontWeight(600), style.LetterSpacing(0.6), style.TextColor(widgets.MutedColor()))
		ui.Box().Style(style.Height(1), style.Grow(1), style.Background(style.Palette.Border))
		if engine.WarpgatePort() != 0 || engine.IsKeyValue() || engine.IsDocument() {
			f.warpgateLink(a)
		}
		switch {
		case protocol:
			protoSig := bindValue(&f.bind, &f.chProtocol, nil)
			ui.Watch(protoSig.Get, func(next, prev int) {
				if next != prev && isClickHouseDefaultPort(f.port, chProtocols[prev]) {
					f.port = ""
					f.sync()
				}
			})
			ui.Segmented(protoSig, chProtocolLabels...).Label("Protocol")
		case topology:
			ui.Segmented(bindValue(&f.bind, &f.redisMode, nil), redisModeLabels...).Label("Topology")
		case engine.IsDocument():
			mongoSRVChoice(f)
		}
	})
	defaultPort := func() int {
		_ = f.verSig().Get()
		if protocol {
			return clickHouseDefaultPort(chProtocols[f.chProtocol], f.tlsMode())
		}
		if topology && redisModes[f.redisMode] == db.RedisSentinel {
			return db.SentinelPort
		}
		return engine.DefaultPort()
	}
	host := func(label string) func() {
		return func() {
			ui.Field(label, func() {
				sig := bindStringEdit(&f.bind, &f.cfg.Host, f.hostPasteChange)
				in := ui.TextInput(sig).Placeholder(func() string {
					_ = f.verSig().Get()
					return f.hostPlaceholder()
				}).OnSubmit(func() { f.applyHostURL(f.cfg.Host) }).Label(label)
				f.focusIf(fieldHost, in)
			}).Error(f.showErrorFn(fieldHost, func() string { return f.hostURLErr }))
			ui.Dynamic(func() {
				_ = f.verSig().Get()
				if note := f.hostSetNote(); note != "" {
					fieldNote(note, "", widgets.MutedColor())
				}
			})
		}
	}
	portCell := func() {
		f.portCell(fieldPort, &f.port, func() string { return strconv.Itoa(defaultPort()) }, "", "port")
	}
	dbLabel, dbPlaceholder := engine.DatabaseField()
	database := func(label, tip string) func() {
		return func() {
			sheetField(label, tip, nil, func() {
				in := ui.TextInput(bindValue(&f.bind, &f.cfg.Database, nil)).Placeholder(dbPlaceholder).Label(dbLabel)
				f.focusIf(fieldDatabase, in)
			}).Error(f.fieldErrorFn(fieldDatabase))
		}
	}
	type serverShape struct {
		redisMode int
		srv       bool
	}
	ui.DynamicOn(func() serverShape {
		_ = f.verSig().Get()
		return serverShape{redisMode: f.redisMode, srv: f.cfg.Mongo.SRV}
	}, func(sh serverShape) {
		switch {
		case engine.IsDocument():
			mongoServerFields(f, host("Host"), portCell, database(dbLabel, ""), ui.Untrack(defaultPort))
		case topology:
			f.redisServerFields(engine, redisModes[sh.redisMode], host, portCell, database, ui.Untrack(defaultPort))
		case dbLabel == "":
			fieldRow(span(10, host("Host")), span(2, portCell))
		default:
			fieldRow(span(6, host("Host")), span(2, portCell), span(4, database(dbLabel, "")))
			if connectionFields(engine).SID {
				ui.Checkbox(bindValue(&f.bind, &f.cfg.Oracle.SID, nil), "It is the instance's SID, not a service name").
					Tooltip("Older connections name the instance by its SID; a pluggable database is reached by its service.")
			}
		}
	})
}

// redisServerFields are the servers of a key-value engine's topology:
// one server, a cluster's nodes, or the sentinels watching a master.
func (f *connForm) redisServerFields(engine db.Engine, mode db.RedisMode, host func(string) func(), port func(), database func(label, tip string) func(), defaultPort int) {
	keyValue, _ := db.KeyValue(engine)
	separator := func() {
		ui.Field("Separator", func() {
			ui.TextInput(bindValue(&f.bind, &f.cfg.KeySeparator, nil)).Placeholder(keyValue.DefaultKeySeparator()).Style(style.Font(widgets.MonoFont)).
				Label("Key separator").Tooltip("Key separator: splits key names into folders in the key browser.")
		})
	}
	more := func(label, tip string) func() {
		return func() {
			p := strconv.Itoa(defaultPort)
			sheetField(label, tip, nil, func() {
				in := ui.TextInput(bindValue(&f.bind, &f.cfg.Redis.Nodes, nil)).Placeholder("10.0.0.2:"+p+", 10.0.0.3:"+p).Label(label).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextBody))
				f.focusIf(fieldNodes, in)
			}).Error(f.fieldErrorFn(fieldNodes))
		}
	}
	const anyOne = "Any one that answers is enough; more keep the connection working when one is down."
	switch mode {
	case db.RedisCluster:
		fieldRow(span(8, host("A node")), span(2, port), span(2, separator))
		if keyValue.ClusterDatabases() {
			fieldRow(span(10, more("More nodes", anyOne)),
				span(2, database("Database", "A database other than 0 needs cluster-databases set on the servers (Valkey 9.0 and later).")))
		} else {
			fieldRow(span(12, more("More nodes", anyOne)))
		}
	case db.RedisSentinel:
		fieldRow(span(6, host("A sentinel")), span(2, port), span(4, func() {
			sheetField("Master name", "The master the sentinels watch: the connection follows it to its replacement after a failover.", nil, func() {
				in := ui.TextInput(bindValue(&f.bind, &f.cfg.Redis.Master, nil)).Placeholder("mymaster").Label("Master name")
				f.focusIf(fieldMaster, in)
			}).Error(f.fieldErrorFn(fieldMaster))
		}))
		fieldRow(span(8, more("More sentinels", anyOne)), span(2, database("Database", "")), span(2, separator))
	default:
		fieldRow(span(6, host("Host")), span(2, port), span(2, database("Database", "")), span(2, separator))
	}
}

// serviceSection is which of a hosted service's databases the connection
// opens, as MotherDuck's, reached by the service's name, not a host.
func serviceSection(f *connForm, engine db.Engine) {
	sectionHeading("Server", nil)
	label, placeholder := engine.DatabaseField()
	sheetField(label, "One of the account's databases, or, empty, all of them: the connection opens its default one, and the others are reached by their names.", nil, func() {
		in := ui.TextInput(bindValue(&f.bind, &f.cfg.Database, nil)).Placeholder(placeholder).Label(label)
		f.focusIf(fieldDatabase, in)
	}).Error(f.fieldErrorFn(fieldDatabase))
}

// signInSection is who connects, and how the password comes.
func (f *connForm) signInSection(a *App, engine db.Engine) {
	sectionHeading("Sign in", nil)
	if fields := connectionFields(engine); fields.Token {
		// A token alone: no user.
		fieldRow(span(12, func() { f.passwordField(a, engine) }))
		if fields.TokenNote != "" {
			fieldNote(fields.TokenNote, "", widgets.MutedColor())
		}
	} else {
		fieldRow(span(6, func() {
			ui.Field("User", func() {
				in := ui.TextInput(bindValue(&f.bind, &f.cfg.User, nil)).Placeholder(engine.DefaultUser()).Label("User")
				f.focusIf(fieldUser, in)
			}).Error(f.fieldErrorFn(fieldUser))
		}), span(6, func() { f.passwordField(a, engine) }))
	}
	ui.Show(func() bool {
		_ = f.verSig().Get()
		return f.config().Identity == db.IdentityAWS && f.passwordSource() == trust.SourceIdentity
	}, func() {
		fieldRow(span(6, func() {
			ui.Field("AWS region", func() {
				ui.TextInput(bindValue(&f.bind, &f.cfg.IdentityRegion, nil)).Placeholder("the profile's").Label("AWS region")
			})
		}), span(6, func() {
			ui.Field("AWS profile", func() {
				ui.TextInput(bindValue(&f.bind, &f.cfg.IdentityProfile, nil)).Placeholder("default").Label("AWS profile")
			})
		}))
	})
	ui.Show(func() bool {
		_ = f.verSig().Get()
		return engine.ClearTextPassword() && f.passwordSource() != trust.SourceIdentity
	}, func() {
		ui.Checkbox(bindValue(&f.bind, &f.cfg.ClearTextPassword, nil), "Send the password as clear text").
			Tooltip("As logging in through LDAP or PAM needs: only over verified TLS, Verify certificate and host.")
	})
	mongoLoginFields(f, engine)
	ui.Show(func() bool {
		_ = f.verSig().Get()
		return engine.IsKeyValue() && redisModes[f.redisMode] == db.RedisSentinel
	}, func() {
		f.sentinelFields(a)
	})
}

// shownAsSection is how the connection shows: its name, ID and color,
// and where it is kept, when there is a choice.
func (f *connForm) shownAsSection(a *App) {
	sectionHeading("Shown as", nil)
	name := func() {
		sheetField("Name", "An empty name takes the host's, or the file's.", nil, func() {
			in := ui.TextInput(bindValue(&f.bind, &f.cfg.Name, nil)).Placeholder(func() string {
				_ = f.verSig().Get()
				derived := f.config().Name
				if strings.TrimSpace(f.cfg.Name) != "" || derived == "" {
					return "the host's name"
				}
				return derived
			}).Label("Name")
			f.focusIf(fieldName, in)
		}).Error(f.fieldErrorFn(fieldName))
	}
	if f.editing == nil {
		fieldRow(span(6, name), span(6, func() { colorField(f) }))
	} else {
		fieldRow(span(7, name), span(5, func() { f.idField(a) }))
		colorField(f)
	}
	type whereKey struct {
		hasProj  bool
		nProjs   int
		nFolders int
		projDir  string
	}
	ui.DynamicOn(func() whereKey {
		_ = f.verSig().Get()
		_ = a.projectsVer.Get()
		k := whereKey{hasProj: f.project != nil, nProjs: len(a.usableProjects())}
		if f.project != nil {
			k.nFolders, k.projDir = len(f.project.Folders), f.project.Dir
		}
		return k
	}, func(whereKey) {
		proj := func() {
			ui.Field("Project", func() {
				ui.Select(bindValue(&f.bind, &f.projectSel, func() {
					f.project = a.projectByLabel(f.projectSel)
				}), a.projectLabels()).Label("Project")
			}).Tooltip("Saved in its " + project.File + ", without passwords, to commit with the project.").Error(f.fieldErrorFn(fieldProject))
		}
		// folderField drops a folder of another project, and shows none
		// where the project has none.
		folder := func() { folderField(f) }
		if f.project == nil && f.editing == nil {
			f.saveInField(a)
			return
		}
		// Editing, the header names the project, which cannot change here.
		projectShown := f.editing == nil && len(a.usableProjects()) > 1
		folderShown := f.project != nil && len(f.project.Folders) > 0
		switch {
		case projectShown && folderShown:
			fieldRow(span(6, proj), span(6, folder))
		case projectShown:
			fieldRow(span(6, proj))
			folder()
		case folderShown:
			fieldRow(span(6, folder))
		default:
			folder()
		}
	})
}

// idField is the ID of a connection being edited, which query files name
// it by, with a button that makes it from the name.
func (f *connForm) idField(a *App) {
	sheetField("ID", "Query files name the connection by it, in their first lines: -- connection: "+f.id, nil, func() {
		ui.Row().Style(style.Gap(6)).Children(func() {
			in := ui.TextInput(bindValue(&f.bind, &f.id, nil)).Label("ID").Style(style.Font(widgets.MonoFont), style.Grow(1))
			f.focusIf(fieldID, in)
			fromName := func() string {
				_ = f.verSig().Get()
				return a.idFromName(f.editing.Project, f.cfg.Name, f.editing)
			}
			b := widgets.IconButton(widgets.IconRefresh, "ID from the name")
			widgets.OnClickTip(b, func() string {
				return "Make the ID from the name: " + fromName()
			}, func() string {
				return widgets.When(fromName() == strings.TrimSpace(f.id), "The ID is already the one made from the name")
			}, func() {
				f.id = a.idFromName(f.editing.Project, f.cfg.Name, f.editing)
				f.sync()
			})
		})
	}).Error(f.fieldErrorFn(fieldID))
}

// connectionColors are the colors offered for a connection, apart from
// its environment's. None is an environment's: a development connection
// in production's red would cry wolf, and production in green would hide.
var connectionColors = []struct{ name, hex string }{
	{"Blue", "#2563eb"}, {"Violet", "#7c3aed"}, {"Pink", "#db2777"}, {"Orange", "#ea580c"},
	{"Yellow", "#ca8a04"}, {"Lime", "#65a30d"}, {"Teal", "#0d9488"}, {"Cyan", "#0891b2"}, {"Slate", "#64748b"},
}

// colorField chooses the connection's color: its environment's, shown as
// Auto, one of connectionColors, or any other.
func colorField(f *connForm) {
	c := ui.Current()
	colorSig := bindValue(&f.bind, &f.cfg.Color, nil)
	pickerOpen := bindValue(&f.bind, &f.colorPicker, nil)
	envFn := func() db.Environment {
		_ = f.verSig().Get()
		return db.Environments()[f.env]
	}
	ringAttr := func(on func() bool) style.Attr {
		return style.Dynamic(func() style.Attr {
			if on() {
				return style.Of(
					style.BorderWidth(2),
					style.BorderColor(style.Palette.Background),
					style.Shadow(style.BoxShadow{Spread: 2, Color: style.Palette.Text}),
				)
			}
			return style.Of(style.BorderWidth(0), style.Shadow(style.BoxShadow{}))
		})
	}
	sheetField("Color", "Marks the connection in the navigator and its tabs, and the band above its work. On staging and production, the band and the questions before a write keep the environment's color, and the status bar names it whatever the color.", nil, func() {
		ui.Row().Style(style.Gap(4), style.Align(style.Center), style.MinHeight(30)).Children(func() {
			ui.RadioGroup(func() {
				autoLabel := func() string { return "The environment's (" + envFn().Label() + ")" }
				r := ui.RadioBase(colorSig, "").Style(
					style.Height(20), style.Padding(0, 7), style.Radius(widgets.RadiusRound),
					style.Align(style.Center), style.Justify(style.Center),
					style.Background(func() style.Color { return widgets.EnvironmentColor(envFn()) }),
					ringAttr(func() bool { return colorSig.Get() == "" }),
				).Label(autoLabel).Tooltip(autoLabel)
				r.Children(func() {
					ui.Text("Auto").Style(style.FontSize(widgets.TextMeta), style.FontWeight(600), style.TextColor(style.RGB(255, 255, 255)))
				})
				for _, cc := range connectionColors {
					hex, name := cc.hex, cc.name
					ui.RadioBase(colorSig, hex).Style(
						style.Width(16), style.Height(16), style.Radius(widgets.RadiusRound),
						style.Background(style.Hex(hex)),
						ringAttr(func() bool { return colorSig.Get() == hex }),
					).Label(name).Tooltip(name)
				}
			}).Style(style.Direction(style.Horizontal), style.Gap(4)).Label("Color")
			ownFn := func() bool {
				col := colorSig.Get()
				return col != "" && !slices.ContainsFunc(connectionColors, func(cc struct{ name, hex string }) bool { return cc.hex == col })
			}
			other := ui.ButtonBase().Style(
				style.Width(18), style.Height(18), style.Radius(widgets.RadiusRound),
				style.Align(style.Center), style.Justify(style.Center),
				style.Dynamic(func() style.Attr {
					if ownFn() {
						custom := widgets.EnvColor(&db.Config{Color: colorSig.Get(), Env: envFn()})
						return style.Of(
							style.Background(custom),
							style.BorderWidth(2),
							style.BorderColor(style.Palette.Background),
							style.Shadow(style.BoxShadow{Spread: 2, Color: style.Palette.Text}),
						)
					}
					t := c.Theme()
					return style.Of(
						style.Background(style.Transparent),
						style.BorderWidth(1),
						style.BorderColor(t.Resolve(t.Border).Mix(t.Resolve(t.Text), 0.25)),
						style.Shadow(style.BoxShadow{}),
					)
				}),
			).Label("Other color").Tooltip("Other color").Expanded(pickerOpen)
			other.Children(func() {
				ui.Show(func() bool { return !ownFn() }, func() {
					ui.Icon(widgets.IconPlus).Style(style.FontSize(widgets.IconSmall), style.TextColor(widgets.MutedColor()))
				})
			})
			other.OnClick(func() {
				pickerOpen.Set(!pickerOpen.Peek())
			})
			f.focusIf(fieldColor, other)
			ui.Popover(other, pickerOpen, func(ui.Element) {
				customSig := ui.NewSignal(widgets.EnvColor(&db.Config{Color: f.cfg.Color, Env: db.Environments()[f.env]}))
				ui.Watch(customSig.Get, func(col, prev style.Color) {
					if col == prev {
						return
					}
					if hex := widgets.HexColor(col); colorSig.Peek() != hex {
						colorSig.Set(hex)
					}
				})
				ui.ColorPicker(customSig).Label("Other color")
			})
		})
	}).Error(f.fieldErrorFn(fieldColor))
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
