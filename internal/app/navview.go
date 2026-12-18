package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type navLayoutMode uint8

const (
	navModeSplit navLayoutMode = iota
	navModeFilesOnly
	navModeTreeOnly
	navModeNoMatch
)

// trackNavData subscribes the running reactive scope to every signal that can
// affect the navigator's trees.
func (a *App) trackNavData() {
	a.projectsVer.Get()
	a.connsVer.Get()
	a.connectVer.Get()
	for _, cn := range a.conns {
		a.TrackConn(cn)
	}
	a.layout.NavByModified.Get()
	a.nav.schemasVer.Get()
	a.nav.docsVer.Get()
	a.nav.storageVer.Get()
}

// syncOpenConns connects idle connections newly expanded in the database tree
// and forgets connections collapsed since the last sync.
func (a *App) syncOpenConns() {
	now := map[string]bool{}
	for _, n := range a.nav.tree.open.PeekKeys() {
		if n.kind != nodeConn {
			continue
		}
		now[n.conn] = true
		if a.nav.openConns[n.conn] {
			continue
		}
		if cn := a.connByID(n.conn); cn != nil && cn.Status == connection.StatusIdle {
			a.nav.openConns[n.conn] = true
			a.Connect(cn, nil)
		}
	}
	a.nav.openConns = now
}

// syncNavRows flattens both navigator panes into pane.rows and refreshes
// a.nav.errors so row builders, reveal, drag, and split sizing read current
// tree positions.
func (a *App) syncNavRows() {
	if a.nav.holds != nil {
		clear(a.nav.holds)
	}
	if a.nav.errors != nil {
		clear(a.nav.errors)
	}
	walkPane := func(pane *navPane, files bool) []flatNavRow {
		var out []flatNavRow
		var walk func(items []navNode, depth int)
		walk = func(items []navNode, depth int) {
			for _, it := range items {
				kids := a.navShown(it)
				out = append(out, flatNavRow{node: it, depth: depth})
				if kids != nil && pane.open.PeekHas(it) {
					walk(kids, depth+1)
				}
			}
		}
		walk(a.navShownRoots(files), 0)
		return out
	}
	if a.nav.tree.setRows(walkPane(&a.nav.tree, false)) {
		a.nav.notesRead = false
	}
	a.nav.files.setRows(walkPane(&a.nav.files, true))
}

// sidebar builds the navigator.
func (a *App) sidebar(w *window) {
	side := ui.Column().Style(s.Height(s.Fill), s.Width(s.Fill), s.Background(widgets.SidebarColor()))
	a.tourPart(tourSidebar, side)
	keymap.ScopeElement(side, keymap.Navigator)

	// Open default headings (Connections, Queries, Bookmarks, Storage) when
	// projects load or change, outside any owned reactive scope.
	ui.WatchFunc(func() uint64 {
		v := a.projectsVer.Get()
		a.layout.NavClosed.Get()
		return v
	}, func(_, _ uint64) {
		a.syncHeadings()
	}, nil)

	// Sync filter text into expanded ancestor sets and storage prefix search.
	ui.Watch(a.nav.filter.Get, func(_, _ string) {
		a.navFilterSync()
	})

	// Connect idle connections newly opened in the database tree. Defer to
	// the end of the turn so callers that expand a node and immediately
	// start ConnectInline do not trigger an unwanted dialog Connect first.
	syncOpenPending := false
	ui.WatchFunc(func() struct{} {
		a.connsVer.Get()
		a.nav.tree.open.Len()
		return struct{}{}
	}, func(_, _ struct{}) {
		if syncOpenPending {
			return
		}
		syncOpenPending = true
		a.Post(func() {
			syncOpenPending = false
			a.syncOpenConns()
		})
	}, nil)

	// Reveal the active tab's or bookmark's node, opening its ancestors as
	// catalog data arrives, then snapshot both panes' flattened rows before
	// ui.Tree mounts its visible rows.
	ui.WatchFunc(func() struct{} {
		a.trackNavData()
		a.nav.needleSig.Get()
		a.nav.tree.open.Len()
		a.nav.files.open.Len()
		a.revealVer.Get()
		return struct{}{}
	}, func(_, _ struct{}) {
		if a.nav.reveal != nil {
			a.openToReveal()
		}
		a.syncNavRows()
	}, nil)

	side.Children(func() {
		a.sidebarBar()
		ui.Show(func() bool {
			a.projectsVer.Get()
			return len(a.projects) == 0
		}, func() {
			ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceLG)), s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
				ui.Text("No projects yet. A project is a folder for Git: its connections, without passwords, and its .sql files.").Style(s.TextColor(widgets.MutedColor()))
				ui.PrimaryButton("New Project…").OnClick(func() {
					a.openNewProject(nil)
				})
				ui.Button("Add Existing Folder…").OnClick(func() {
					a.addExistingProject()
				})
			})
			ui.Spacer()
		}, func() {
			a.navFilterBox(w)
			a.navPanes(w)
		})
		a.sidebarFoot() // under the panes, or what stands for them
	})

	// Post-tree housekeeping: persist closed headings & known databases,
	// forget gone errors, pick filter match / revealed node, and keep
	// selection off non-error info notes.
	ui.WatchFunc(func() struct{} {
		a.trackNavData()
		a.nav.tree.rowsVer.Get()
		a.nav.files.rowsVer.Get()
		a.nav.tree.sel.Get()
		a.nav.files.sel.Get()
		a.nav.tree.open.Len()
		a.nav.files.open.Len()
		a.revealVer.Get()
		return struct{}{}
	}, func(_, _ struct{}) {
		a.keepClosedHeadings()
		a.keepKnownDatabases()
		a.forgetGoneErrors()
		a.navPickMatch()
		a.chooseRevealed()
		if a.nav.inFilesSig.Peek() != a.nav.inFiles {
			a.nav.inFilesSig.Set(a.nav.inFiles)
		}
		for _, pane := range a.nav.panes() {
			a.skipNotes(pane)
		}
	}, nil)
}

func (a *App) navPanes(w *window) {
	mode := func() navLayoutMode {
		a.trackNavData()
		needle := a.nav.needleSig.Get()
		if needle == "" {
			return navModeSplit
		}
		noTree := len(a.navShownRoots(false)) == 0
		noFiles := len(a.navShownRoots(true)) == 0
		switch {
		case noTree && noFiles:
			return navModeNoMatch
		case noTree:
			return navModeFilesOnly
		case noFiles:
			return navModeTreeOnly
		default:
			return navModeSplit
		}
	}
	ui.DynamicOn(mode, func(m navLayoutMode) {
		switch m {
		case navModeNoMatch:
			a.navNoMatch()
			ui.Spacer()
		case navModeFilesOnly:
			ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				a.mountNavPane(w, 1, "Project files", false)
			})
		case navModeTreeOnly:
			ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				a.mountNavPane(w, 0, "Navigator", false)
			})
		default:
			a.navSplit(
				func() { a.mountNavPane(w, 1, "Project files", false) },
				func() { a.mountNavPane(w, 0, "Navigator", true) },
			)
		}
	})
}

func (a *App) mountNavPane(w *window, i int, label string, splitBelow bool) {
	c := ui.Current()
	files := i == 1
	pane := a.nav.panes()[i]
	padTop := float32(0)
	if splitBelow {
		// As much room under the line between the two as over it.
		padTop = navTreeTop
	}
	// The pane worked in has the tint on its chosen row, the other a faint
	// one: of two rows chosen, one is the current. Rows are as dense as
	// DBeaver's navigator via navSpacing.
	ui.Themed(func() *ui.Theme {
		prev := c.Theme()
		t := *prev
		t.Spacing = navSpacing
		if files == a.nav.inFilesSig.Get() {
			if prev.Dark {
				t.Accent = prev.Accent.Alpha(0.24)
				t.InactiveAccent = prev.Text.Alpha(0.24)
			} else {
				t.Accent = prev.Accent.Alpha(0.14)
				t.InactiveAccent = prev.Text.Alpha(0.14)
			}
			t.AccentText = prev.Text
		} else {
			faint := prev.Text.Alpha(0.05)
			if prev.Dark {
				faint = prev.Text.Alpha(0.07)
			}
			t.Accent, t.AccentText, t.InactiveAccent = faint, prev.Text, faint
		}
		return &t
	}).Style(s.Background(s.Transparent), s.Grow(1), s.MinHeight(0)).Children(func() {
		roots := func() []navNode {
			a.trackNavData()
			a.nav.needleSig.Get()
			if a.nav.holds != nil {
				clear(a.nav.holds)
			}
			return a.navShownRoots(files)
		}
		const navTreePadX = 6
		tree := ui.Tree(roots, func(n navNode) navNode { return n }, a.navShown, func(n navNode, r ui.TreeRow) {
			a.navRow(n, r, files)
		}).Expanded(pane.open).Select(pane.sel).
			Prefix(func(ui.TreeRow) {}).
			OnActivate(func(n navNode) { a.activate(n) }).
			Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(padTop, navTreePadX, 0)).
			Label(label)
		if files {
			tree.DragRows(func(rows []int) any {
				if len(rows) != 1 || rows[0] < 0 || rows[0] >= a.nav.files.Rows() {
					return nil
				}
				return a.fileDragNode(a.nav.files.Item(rows[0]))
			})
		} else {
			tree.DragRows(a.navDragRows)
		}
		pane.tree = tree
		ui.Watch(tree.FocusWithin, func(in, _ bool) {
			if files {
				a.nav.filesFocused = in
			} else {
				a.nav.treeFocused = in
			}
			a.nav.hasKeys = a.nav.treeFocused || a.nav.filesFocused
			if in {
				a.nav.setInFiles(files)
			}
		})
		ui.OnCleanup(func() {
			if pane.tree == tree {
				pane.tree = nil
			}
			if files {
				a.nav.filesFocused = false
			} else {
				a.nav.treeFocused = false
			}
			a.nav.hasKeys = a.nav.treeFocused || a.nav.filesFocused
		})
		target := [2]host.FocusTarget{host.FocusNav, host.FocusNavFiles}[i]
		host.OnFocusTarget(a, target, func() bool {
			if _, ok := pane.chosen(); !ok && pane.Rows() > 0 {
				pane.selectIndex(0)
			}
			tree.Focus()
			return true
		})
		a.registerNavKeys(w, tree, pane, files)
	})
}

func (a *App) registerNavKeys(w *window, tree *ui.TreeElement[navNode, navNode], pane *navPane, files bool) {
	el := tree.Element
	if files {
		el.OnKey(func(ev ui.KeyEvent) bool {
			if ev.Mods == 0 && ev.Key == ui.KeyEscape {
				if n, ok := pane.chosen(); ok {
					if p := a.projectByDir(n.projectDir); p != nil {
						return a.storageStopListing(p, n)
					}
				}
			}
			return false
		})
	}
	for _, cmd := range []string{
		keymap.NavigatorBookmark,
		keymap.NavigatorStructure,
		keymap.NavigatorDrop,
		keymap.NavigatorRename,
		keymap.NavigatorCopyName,
		keymap.NavigatorInsert,
		keymap.NavigatorRefresh,
	} {
		cmd := cmd
		keymap.OnElement(el, cmd, func() {
			if !a.nodeKey(cmd, pane) && !files && cmd == keymap.NavigatorRefresh {
				if n, ok := pane.chosen(); ok {
					if cn := a.connByID(n.conn); cn != nil {
						a.refresh(cn)
					}
				}
			}
		})
	}
	if !files {
		// On a table: a new editor with its rows, the quickest look.
		keymap.OnElement(el, keymap.NavigatorSelect, func() {
			if n, ok := pane.chosen(); ok && n.kind == nodeObject {
				if cn, obj, ok := a.object(n); ok {
					w.disableAnimations() // by a key: the tab is there at once
					a.NewQueryTab(cn, n.database, db.LimitSQL(cn.Config.Engine, "SELECT *\nFROM "+db.QualifiedName(cn.DB().Dialect, obj.Schema, obj.Name), "\n", 100)+";\n")
				}
			}
		})
	}
}

// navSplit lays the navigator's two panes out: the projects' files above,
// the databases below, each scrolling on its own. The files come first
// because the tree is the pane that grows, by a row with every table
// opened: under it the files would move with each, and sit at the
// sidebar's foot under a long one; above it they keep their place, and
// the tree grows into the room below. The files are as tall as their
// rows, so that the tree follows them at once, up to the height dragged:
// until one is, up to what the tree does not need, two fifths of the
// sidebar at least.
func (a *App) navSplit(files, tree func()) {
	paneH := func(rows int) float32 { return float32(max(rows, 1))*navRowHeight + navPaneChrome }
	ui.Watch(func() float32 {
		a.nav.files.rowsVer.Get()
		a.nav.tree.rowsVer.Get()
		sideH := a.nav.sideH.Get()
		limit := a.layout.NavFilesHeight.Get()
		need, treeNeed := paneH(a.nav.files.Rows()), paneH(a.nav.tree.Rows())+navTreeTop
		if sideH > 0 {
			if limit == 0 {
				limit = max(0.4*sideH, sideH-treeNeed)
			}
			// The tree keeps its least height, or its rows when they are fewer.
			limit = min(limit, sideH-min(navTreeMinHeight, treeNeed))
		}
		above := need
		if limit > 0 {
			above = min(need, limit)
		}
		return above
	}, func(above, _ float32) {
		a.nav.above.Set(above)
	})
	// Custom vertical split rather than ui.SplitVertical so a collapsed single
	// heading row (30 DIPs) is not clamped up to ui.SplitVertical's 40 DIP min.
	box := ui.Column().Style(s.Grow(1), s.MinHeight(0))
	box.Draw(func(_ *ui.Painter, r ui.Rect) {
		if r.H > 0 && r.H != a.nav.sideH.Peek() {
			h := r.H
			a.Post(func() { a.nav.sideH.Set(h) })
		}
	})
	box.Children(func() {
		ui.Column().Style(s.Height(a.nav.above.Get), s.NoShrink(true), s.MinHeight(0)).Children(files)
		var dragStartY, dragStartH float32
		dragging := ui.NewSignal(false)
		hovered := ui.NewSignal(false)
		div := ui.Box().Role(ui.RoleSeparator).Label("Divider").Style(
			s.Height(7),
			s.Margin(-3, 0),
			s.Width(s.Fill),
			s.NoShrink(true),
			s.Cursor(s.CursorResizeNS),
		).OnHover(hovered.Set)
		ui.Effect(func() {
			dragging.Get()
			hovered.Get()
			div.Repaint()
		})
		div.Draw(func(p *ui.Painter, r ui.Rect) {
			col := p.Theme().Border
			if dragging.Peek() || hovered.Peek() {
				col = p.Theme().Accent
			}
			p.Fill(ui.Rect{X: r.X, Y: r.Y + (r.H-1)/2, W: r.W, H: 1}, col, 0)
		})
		div.OnPointer(func(ev ui.PointerEvent) {
			if ev.Button != 0 {
				return
			}
			switch ev.Kind {
			case ui.PointerPress:
				dragging.Set(true)
				dragStartY = ev.Window.Y
				dragStartH = a.nav.above.Peek()
			case ui.PointerMove:
				if !dragging.Peek() {
					return
				}
				next := max(navFilesMinHeight, dragStartH+(ev.Window.Y-dragStartY))
				if sideH := a.nav.sideH.Peek(); sideH > 0 {
					treeNeed := paneH(a.nav.tree.Rows()) + navTreeTop
					next = min(next, sideH-min(navTreeMinHeight, treeNeed))
				}
				a.layout.NavFilesHeight.Set(max(navFilesMinHeight, next))
			case ui.PointerRelease, ui.PointerCancel:
				dragging.Set(false)
			}
		})
		ui.Column().Style(s.Grow(1), s.MinHeight(0)).Children(tree)
	})
}

// The heights of the navigator's panes: the least a drag leaves each, a
// row of the navigator at navSpacing, the room a pane has under its last
// row, and the room the tree has over its first, under the line between
// the two.
const (
	navFilesMinHeight = 56
	navTreeMinHeight  = 120
	navRowHeight      = 24
	navPaneChrome     = 6
	navTreeTop        = 5
)

// nodeKey handles a navigator keymap command on the node chosen in pane,
// as its menu's items: a table's, a connection's, or a project file's.
func (a *App) nodeKey(cmd string, pane *navPane) bool {
	n, ok := pane.chosen()
	if !ok {
		return false
	}
	if cmd == keymap.NavigatorBookmark {
		a.toggleBookmark(n)
		return true
	}
	if n.kind == nodeConn {
		// As DBeaver: F4 edits a connection, Delete deletes it once agreed.
		if cn := a.connByID(n.conn); cn != nil {
			switch cmd {
			case keymap.NavigatorStructure:
				a.openConnForm(cn)
				return true
			case keymap.NavigatorDrop:
				a.askDeleteConn(cn)
				return true
			}
		}
		return false
	}
	if p := a.projectByDir(n.projectDir); p != nil {
		switch n.kind {
		case nodeConnFolder:
			return a.connFolderKey(cmd, p, n)
		case nodeFileFolder:
			return a.fileFolderKey(cmd, p, n)
		case nodeBookmark:
			return a.bookmarkKey(cmd, p, n)
		case nodeCredential, nodeBucketFolder, nodeBucketFile:
			return a.storageKey(cmd, p, n)
		}
		if rename, del := a.fileActions(p, n); rename != nil {
			switch cmd {
			case keymap.NavigatorRename:
				rename()
				return true
			case keymap.NavigatorDrop:
				del()
				return true
			}
		}
		return false
	}
	if n.kind != nodeObject {
		return false
	}
	cn, obj, ok := a.object(n)
	if !ok {
		return false
	}
	quoted := db.QualifiedName(cn.DB().Dialect, obj.Schema, obj.Name)
	switch cmd {
	case keymap.NavigatorCopyName:
		a.WriteClipboard(quoted)
		return true
	case keymap.NavigatorRename:
		if renamable(cn, obj) && !cn.Config.ReadOnly {
			a.renameObject(cn, n.database, obj)
			return true
		}
	case keymap.NavigatorStructure:
		a.OpenTable(cn, n.database, obj, dataview.PageStructure)
		return true
	case keymap.NavigatorDrop:
		if obj.Kind == db.KindTable {
			a.NewQueryTab(cn, n.database, "DROP TABLE "+quoted+";\n")
			return true
		}
	}
	return false
}

// renamable reports whether the app can rename an object on its engine.
func renamable(cn *connection.Conn, obj db.Object) bool {
	_, err := db.RenameObjectSQL(cn.DB().Dialect, obj, obj.Name)
	return err == nil
}

// renameObject asks for an object's new name, and renames it.
func (a *App) renameObject(cn *connection.Conn, database string, obj db.Object) {
	a.askRenameInDatabase(cn, database, obj.Name, func(name string) (string, error) {
		return db.RenameObjectSQL(cn.DB().Dialect, obj, name)
	})
}
