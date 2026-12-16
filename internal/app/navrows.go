package app

import (
	"cmp"
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/project"
	"dgopher/internal/redact"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// fileConnectionShrink is how much sooner than a query file's name the
// name of its connection gives way where the row is narrow: the file's
// name is what the row is chosen by.
const fileConnectionShrink = 1000

func (a *App) navRow(n navNode, r ui.TreeRow, files bool) {
	a.navStart(n, r, files)
	if n.projectDir != "" {
		a.projectRow(n, r)
		return
	}
	cn := a.connByID(n.conn)
	if cn == nil {
		return
	}
	row := ui.Row().Style(
		style.Gap(6),
		style.Grow(1),
		style.Shrink(1),
		style.MinWidth(0),
		style.Height(navRowHeight),
		style.Align(style.Center),
		style.Padding(0, navEdge, 0, 0),
		a.quietHeadingBg(n, r),
	)
	row.Children(func() {
		switch n.kind {
		case nodeConn:
			a.navConnRow(row, cn, n)
		case nodeDatabase:
			a.navDatabaseRow(row, cn, n, r)
		case nodeSchema:
			a.navSchemaRow(n)
		case nodeFolder:
			a.navGroupRow(cn, n, r)
		case nodeObject:
			a.navObjectRow(cn, n)
		case nodeColumn:
			navColumnRow(cn, n)
		case nodeItem:
			a.navItemRow(n)
		case nodeInfo:
			a.navNoteRow(row, n)
		case nodeDocDatabase, nodeDocFolder, nodeDocCollection, nodeDocIndex:
			a.navDocRow(row, cn, n, r)
		}
	})
	row.ContextMenu(func(m *ui.Menu) { a.navMenu(m, n) })
	if n.kind == nodeObject {
		a.objectCard(row, cn, n)
	}
}

// navConnRow is a connection's row: its badge, its name, heavier as a
// heading's, its one schema, and how it stands.
func (a *App) navConnRow(row ui.Element, cn *connection.Conn, n navNode) {
	c := ui.Current()
	status := host.ConnStatus(a, cn)
	connected := func() bool { return status() == connection.StatusConnected }
	hasSole := func() bool {
		a.TrackConn(cn)
		_, ok := schemaOf(cn, n)
		return ok
	}
	// One mark before the name: the engine's badge, gray until
	// connected as the explorers of DataGrip and VS Code have it,
	// with the connection's dot on its corner.
	widgets.ConnBadge(cn, status, widgets.SidebarColor()).Tooltip(func() string {
		a.TrackConn(cn)
		if cn.Status == connection.StatusConnected {
			tip := cn.Config.Engine.Label() + " " + cn.Version
			if s := cn.TLSState(); s != "" {
				tip += ", " + s
			}
			return tip
		}
		return cn.Config.Engine.Label() + ", not connected"
	})
	// A heading too: its databases start where it does, and its
	// badge and heavier name set it apart from them.
	a.navNameTextFn(func() string {
		a.TrackConn(cn)
		a.connsVer.Get()
		return cn.Config.Name
	}).Style(
		style.FontWeight(600),
		style.SingleLine(true),
		style.Shrink(1),
		style.TextColor(func() style.Color {
			if !connected() {
				return widgets.PaletteFor(c).Muted
			}
			return style.Palette.Text
		}),
		style.Dynamic(func() style.Attr {
			if !hasSole() {
				return style.Grow(1)
			}
			return style.Grow(0)
		}),
	)
	ui.Show(hasSole, func() {
		ui.Text(func() string {
			a.TrackConn(cn)
			sn, _ := schemaOf(cn, n)
			return sn.schema
		}).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Grow(1), style.Shrink(1)).Tooltip("Its schema")
	})
	a.schemaCountButton(cn, "")
	ui.Show(func() bool { return status() == connection.StatusFailed }, func() {
		ui.Icon(widgets.IconAlert).Style(style.TextColor(style.Palette.Danger), style.FontSize(widgets.IconSmall)).Tooltip(func() string {
			a.TrackConn(cn)
			return redact.Secrets(cn.Err)
		})
	})
	row.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 && cn.Status == connection.StatusFailed {
			// Post past this PointerDown so DialogBase's layerOutside does not
			// immediately dismiss the newly opened modal on the same press.
			a.Post(func() { a.showConnError(cn) })
		}
	})
	ui.Show(func() bool {
		a.TrackConn(cn)
		a.connsVer.Get()
		return cn.Config.ReadOnly
	}, func() {
		ui.Icon(widgets.IconLock).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconSmall)).Tooltip("Read-only")
	})
	ui.DynamicOn(func() bool {
		a.TrackConn(cn)
		a.projectsVer.Get()
		a.settingsVer.Get()
		file, on := a.CloudAccessFile(cn)
		return file != "" && on
	}, func(on bool) {
		if on {
			a.cloudMark(cn)
		}
	})
}

// navDatabaseRow is a database's row, with the button that opens an
// editor on it.
func (a *App) navDatabaseRow(row ui.Element, cn *connection.Conn, n navNode, r ui.TreeRow) {
	name := cmp.Or(n.database, cn.Config.Database)
	ui.Icon(widgets.IconDatabase).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconMedium))
	a.navNameText(name).Style(style.SingleLine(true), style.Shrink(1))
	ui.Show(func() bool {
		a.TrackConn(cn)
		_, ok := schemaOf(cn, n)
		return ok
	}, func() {
		ui.Text(func() string {
			a.TrackConn(cn)
			sn, _ := schemaOf(cn, n)
			return sn.schema
		}).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1)).Tooltip("Its schema")
	})
	ui.Spacer()
	// An editor on it, for the pointer: its menu has the same.
	rowAdd(row, r.Selected, "New SQL Editor on "+name, func() {
		a.NewQueryTab(cn, n.database, "")
	})
	a.schemaCountButton(cn, n.database)
}

// navSchemaRow is a schema's row.
func (a *App) navSchemaRow(n navNode) {
	ui.Icon(widgets.IconSchema).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconMedium))
	a.navNameText(n.schema).Style(style.SingleLine(true))
}

func groupCount(cn *connection.Conn, n navNode) int {
	key := connection.SchemaKey{Database: n.database, Schema: n.schema}
	switch n.folder {
	case folderTables, folderViews:
		return connection.CountObjects(cn.Objects[key], n.folder == folderViews)
	default:
		count := 0
		for _, it := range cn.Items[key] {
			if string(it.Kind) == n.folder && (n.folder != folderPartitions || it.Table == n.name) {
				count++
			}
		}
		return count
	}
}

// navGroupRow is the row of a group of a schema's objects, as Tables: a
// heading with their count.
func (a *App) navGroupRow(cn *connection.Conn, n navNode, r ui.TreeRow) {
	var label string
	switch n.folder {
	case folderTables:
		label = "Tables"
	case folderViews:
		label = "Views"
	default:
		if n.folder != "" {
			label = db.ItemKind(n.folder).Plural()
		}
	}
	// A heading over its rows, as the files' pane has them: its
	// small capitals stand in for the level it does not indent.
	// Chosen, it brightens, as theirs do (quietHeadingBg).
	navHeadingText(label, false, r.Selected)
	ui.Text(func() string {
		a.TrackConn(cn)
		a.nav.needleSig.Get()
		return a.navCount(n, groupCount(cn, n))
	}).Style(style.FontSize(widgets.TextMeta), style.FontFeatures("tnum"), style.TextColor(widgets.MutedColor()))
}

// navObjectRow is a table's or a view's row, with its rows' count.
func (a *App) navObjectRow(cn *connection.Conn, n navNode) {
	_, obj, _ := a.object(n)
	ic := widgets.IconTable
	if obj.Kind == db.KindView || obj.Kind == db.KindMaterializedView {
		ic = widgets.IconView
	}
	ui.Icon(ic).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconMedium))
	a.navNameText(n.name).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1))
	ui.Show(func() bool {
		a.TrackConn(cn)
		_, cur, ok := a.object(n)
		return ok && cur.Rows >= 0 && cur.Kind == db.KindTable
	}, func() {
		ui.Text(func() string {
			a.TrackConn(cn)
			_, cur, _ := a.object(n)
			return widgets.HumanCount(cur.Rows)
		}).Style(style.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
	})
}

// navColumnRow is a column's row: its name, its key's mark and its type.
func navColumnRow(cn *connection.Conn, n navNode) {
	table, col, _ := strings.Cut(n.name, "\x00")
	var column db.Column
	for _, cc := range cn.Columns[connection.ObjectKey{Database: n.database, Schema: n.schema, Name: table}] {
		if cc.Name == col {
			column = cc
		}
	}
	// The names read down one line and the types down another, at
	// the row's right edge in the grid's own font; a key's mark is
	// before its type, so that it takes no room from the names.
	ui.Text(col).Style(style.SingleLine(true), style.Shrink(1))
	ui.Spacer()
	if column.PrimaryKey {
		ui.Icon(widgets.IconKey).Style(style.TextColor(style.Palette.Warning), style.FontSize(widgets.IconSmall)).Tooltip("Primary key")
	}
	// The standard's long names by their short ones, which leave
	// the column's name its room; the whole type on hover.
	ui.Text(db.ShortType(column.Type)).Style(style.Font(widgets.MonoFont), style.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1)).Tooltip(column.Type)
}

// navItemRow is the row of a routine, a partition or another item.
func (a *App) navItemRow(n navNode) {
	_, it, _ := a.item(n)
	ui.Icon(itemIcon(it.Kind)).Style(style.TextColor(widgets.MutedColor()), style.FontSize(widgets.IconSmall))
	label := it.Label()
	if it.Kind == db.ItemPartition {
		label = it.Name
	}
	a.navNameText(label).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1)).Tooltip(label)
	if it.Kind != db.ItemFunction && it.Kind != db.ItemProcedure && it.Detail != "" {
		ui.Text(it.Detail).Style(style.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.SingleLine(true), style.Shrink(1))
	}
}

// navNoteRow is a note's row: its text, or the error it stands for.
func (a *App) navNoteRow(row ui.Element, n navNode) {
	if e, ok := a.nav.errors[n]; ok {
		a.errorNoteText(row, n, e)
		return
	}
	ui.Text(n.name).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Italic(true), style.SingleLine(true))
}

// objectCard gives a table's or a view's row its card, at the sidebar's
// right, level with the row.
func (a *App) objectCard(row ui.Element, cn *connection.Conn, n navNode) {
	key := objectCardKey(n)
	// Alt+click shows the card at once; the click goes on to the row.
	// Use ObserveInput so widgets.HoverCard's OnPressInside does not overwrite it.
	row.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 && ev.Mods&ui.Alt != 0 {
			widgets.ShowCard(key)
		}
	})
	widgets.HoverCard(row, widgets.CardSidebar, key, widgets.CardOptions{Place: widgets.PlaceRight, EdgeFunc: a.layout.SidebarWidth.Peek}, func(card *widgets.Card) {
		_, obj, ok := a.object(n)
		if !ok {
			obj = db.Object{Name: n.name, Kind: db.KindTable, Rows: -1, Bytes: -1}
		}
		if obj.Schema == "" {
			obj.Schema = n.schema
		}
		dataview.TableCard(card, a, cn, n.database, obj, dataview.TableCardOptions{NewQuery: true})
	})
}

// objectCardKey is the key of a table's or a view's card in the sidebar.
func objectCardKey(n navNode) string {
	return "sidebar:" + n.conn + "\x00" + n.database + "\x00" + n.schema + "\x00" + n.name
}

// projectRow shows a project, its Queries folder, a query file, or a note.
func (a *App) projectRow(n navNode, r ui.TreeRow) {
	p := a.projectByDir(n.projectDir)
	if p == nil {
		return
	}
	row := ui.Row().Style(
		style.Gap(6),
		style.Grow(1),
		style.Shrink(1),
		style.MinWidth(0),
		style.Height(navRowHeight),
		style.Align(style.Center),
		style.Padding(0, navEdge, 0, 0),
		a.quietHeadingBg(n, r),
	)
	row.Children(func() {
		switch n.kind {
		case nodeProject:
			a.projectName(p)
		case nodeConnections, nodeQueries, nodeDashboards, nodeModels, nodeBookmarks, nodeStorage:
			_, label, _ := a.section(p, n.kind)
			// A heading over its items: small capitals, quieter than they
			// are, and no icon, which the items' own would only repeat.
			// Chosen, it brightens: the list's own tint, made for an item,
			// would shout on a heading (quietHeadingBg).
			navHeadingText(label, true, r.Selected)
			ui.DynamicOn(func() string {
				a.projectsVer.Get()
				a.connsVer.Get()
				if p.Err != "" {
					return ""
				}
				newLabel, _ := a.sectionNew(p, n.kind)
				return newLabel
			}, func(newLabel string) {
				if newLabel == "" {
					ui.Box().Style(style.Width(widgets.IconMedium+2), style.Height(widgets.IconMedium+2), style.NoShrink(true)) // its room, kept
					return
				}
				rowAdd(row, r.Selected, newLabel, func() {
					if _, run := a.sectionNew(p, n.kind); run != nil {
						run()
					}
				})
			})
			ui.Text(func() string {
				a.projectsVer.Get()
				a.connsVer.Get()
				a.nav.needleSig.Get()
				_, _, count := a.section(p, n.kind)
				return a.navCount(n, count)
			}).Style(style.FontSize(widgets.TextMeta), style.FontFeatures("tnum"), style.TextColor(widgets.MutedColor()), style.MinWidth(14), style.TextAlign(style.End))
		case nodeConnFolder:
			a.connFolderRow(p, n)
		case nodeQueryFile:
			// The connection the file's header names: its color before
			// the file, as a connection's row has its own, and its name
			// after it, which gives way first where the row is narrow.
			// An ID no connection of the project has shows as it is, in
			// the warning color, and none shows nothing.
			runsOnFn := func() (string, *connection.Conn) {
				a.projectsVer.Get()
				a.connsVer.Get()
				id := p.FileConnections[n.name].ID
				if id == "" {
					return "", nil
				}
				return id, a.connByID(p.Prefix + id)
			}
			a.fileMark(n, func() {
				ui.Box().Style(
					style.Width(6),
					style.Height(6),
					style.Radius(3),
					style.NoShrink(true),
					style.Background(func() style.Color {
						if _, runsOn := runsOnFn(); runsOn != nil {
							a.TrackConn(runsOn)
							return widgets.EnvColor(&runsOn.Config)
						}
						return style.Transparent
					}),
				)
			})
			// Its name without ".sql", which every file of the list ends
			// in, and no icon, which every row would share: the room goes
			// to the name and the connection.
			// Named whole to a screen reader, and to what looks it up.
			a.navNameText(a.fileName(p, queriesSection, n.name)).Label(n.name).Style(style.SingleLine(true), style.Shrink(1)).Tooltip(filePath(p, n))
			ui.Spacer()
			ui.DynamicOn(func() struct {
				id   string
				name string
				has  bool
			} {
				id, runsOn := runsOnFn()
				if runsOn != nil {
					a.TrackConn(runsOn)
					return struct {
						id   string
						name string
						has  bool
					}{id: id, name: runsOn.Config.Name, has: true}
				}
				return struct {
					id   string
					name string
					has  bool
				}{id: id}
			}, func(st struct {
				id   string
				name string
				has  bool
			}) {
				switch {
				case st.id == "":
				case !st.has:
					ui.Text(st.id).Style(style.SingleLine(true), style.Shrink(fileConnectionShrink), style.FontSize(widgets.TextMeta), style.TextColor(style.Palette.Warning)).Tooltip("No connection of " + p.Name + " has this ID")
				default:
					ui.Text(st.name).Style(style.SingleLine(true), style.Shrink(fileConnectionShrink), style.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor())).Tooltip("Runs on " + st.name)
				}
			})
		case nodeDashboard, nodeModel:
			s, _ := sectionOf(n)
			a.fileMark(n, nil)
			a.navNameText(a.fileName(p, s, n.name)).Style(style.SingleLine(true), style.Shrink(1)).Tooltip(filePath(p, n))
		case nodeFileFolder:
			a.fileFolderRow(p, n)
		case nodeBookmark:
			a.bookmarkRow(p, n)
		case nodeCredential, nodeBucketFolder, nodeBucketFile:
			a.storageRow(p, n)
		case nodeInfo:
			if isStorageNote(n) {
				a.storageNoteRow(row, n)
				break
			}
			if e, ok := a.nav.errors[n]; ok {
				a.errorNoteText(row, n, e)
				break
			}
			ui.Text(n.name).Style(style.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Italic(true), style.SingleLine(true))
		}
	})
	// A folder takes what is dragged onto it; a project's row in the
	// database tree, or a section's heading, for its top level.
	switch s, ok := sectionOf(n); {
	case n.kind == nodeConnFolder || n.kind == nodeProject && !n.files:
		a.folderDropTarget(row, p, n)
	case ok && (n.kind == nodeFileFolder || n.kind == s.heading):
		a.fileDropTarget(row, p, n)
	}
	row.ContextMenu(func(m *ui.Menu) { a.navMenu(m, n) })
}

// fileMark draws what a file's row has before its name, mark, which may
// be nil: among folders, in the room of their icons, for the names to
// line up.
func (a *App) fileMark(n navNode, mark func()) {
	if !a.besideFolders(n) {
		if mark != nil {
			mark()
		}
		return
	}
	room := ui.Row().Style(style.Width(widgets.IconMedium), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center))
	if mark != nil {
		room.Children(mark)
	}
}

// section is how a project's section shows: its icon, name and count.
func (a *App) section(p *project.Project, kind nodeKind) (*ui.SVG, string, int) {
	switch kind {
	case nodeConnections:
		return widgets.IconPlug, "Connections", len(a.projectConns(p))
	case nodeDashboards:
		return widgets.IconLayers, "Dashboards", len(a.sectionFiles(p, dashboardsSection).Files)
	case nodeModels:
		return widgets.IconSchema, "Data Models", len(a.sectionFiles(p, modelsSection).Files)
	case nodeBookmarks:
		return widgets.IconPin, "Bookmarks", len(a.bookmarks(p).list)
	case nodeStorage:
		return widgets.IconKey, "Storage", len(p.StorageCredentials)
	}
	return widgets.IconCode, "Queries", len(p.Files)
}

// sectionNew is what makes another of a section's, by its label: "" when
// the project cannot have one, as an editor without a SQL connection.
func (a *App) sectionNew(p *project.Project, kind nodeKind) (string, func()) {
	switch kind {
	case nodeConnections:
		return "New Connection…", func() {
			a.selectProject(p)
			a.openConnForm(nil)
			if f := a.dialogSlots.connForm.Peek(); f != nil {
				f.project, f.projectSel = p, a.projectLabel(p)
			}
		}
	case nodeQueries:
		if a.firstSQLConn(p) == nil {
			return "", nil
		}
		return "New SQL Editor", a.newEditor
	case nodeDashboards, nodeModels:
		s, _ := sectionOf(navNode{kind: kind})
		return a.newFileIn(p, s, "")
	case nodeStorage:
		return "New Storage Credential…", func() { a.openStorageSheet(p, "") }
	}
	return "", nil
}

// queryConn is the connection a new editor of a project opens on: the
// one worked with, when it is the project's and runs SQL, else its first
// that does; nil for none.
func (a *App) queryConn(p *project.Project) *connection.Conn {
	if cn := a.activeConn(); cn != nil && cn.Project == p && cn.Config.Engine.IsSQL() {
		return cn
	}
	return a.firstSQLConn(p)
}
