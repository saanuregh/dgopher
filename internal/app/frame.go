package app

import (
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// activeConn is the connection of the tab in front, else the one chosen
// in the navigator.
func (a *App) activeConn() *connection.Conn {
	if t := a.ActiveTab(); t != nil {
		return t.Connection()
	}
	if n, ok := a.nav.panes()[0].chosen(); ok {
		return a.connByID(n.conn)
	}
	a.connsVer.Get()
	if len(a.conns) == 1 {
		return a.conns[0]
	}
	return nil
}

// activePlace is the place at hand, which a new editor's picker has
// first: the connection of the tab in front with the database that tab
// works in; without a tab, the database of the database tree's chosen
// row; else the active connection's own.
func (a *App) activePlace() (connection.Place, bool) {
	if t, ok := a.ActiveTab().(widgets.Placed); ok {
		if places := t.Places(); len(places) == 1 && places[0].Conn != nil {
			return places[0], true
		}
	}
	cn := a.activeConn()
	if cn == nil {
		return connection.Place{}, false
	}
	if a.ActiveTab() == nil {
		if n, ok := a.nav.panes()[0].chosen(); ok && n.conn == cn.Config.ID {
			return cn.PlaceOf(n.database), true
		}
	}
	return cn.PlaceOf(""), true
}

func (a *App) WriteClipboard(s string) {
	if a.system.clipboard != nil {
		a.system.clipboard(s)
	}
}

// ReadClipboard is the clipboard's text, read outside a frame, as by a
// menu.
func (a *App) ReadClipboard() string {
	if a.system.readClip == nil {
		return ""
	}
	return a.system.readClip()
}

// view mounts the window w's retained UI tree.
func (a *App) view(w *window) {
	c := ui.Current()
	// Every menu of the window, a right-click's, a table's or a text's,
	// drawn in the app's theme rather than the desktop's.
	c.SetMenuPresentation(ui.PopoverMenus)
	widgets.WatchTheme(func() string {
		a.settingsVer.Get()
		return strings.TrimSpace(a.settings.UIFontFamily)
	})
	ui.Watch(a.zoom, func(z, _ float32) {
		c.SetZoom(z)
	})
	ui.Watch(a.settingsVer.Get, func(_, _ uint64) {
		widgets.SetHoverCards(hoverSettings(a.settings.HoverCards))
	})
	ui.Watch(c.WindowActive().Get, func(on, _ bool) {
		if on {
			a.setFocusedWindow(w)
		}
	})
	if a.system.clipboard == nil {
		clip := c.Clipboard()
		a.system.clipboard, a.system.readClip = clip.SetText, clip.Text
		a.system.openURL = c.OpenURL
	}
	if w != a.main && w.native != nil {
		ui.Watch(func() string {
			if t := w.ActiveTab(); t != nil {
				return t.Title() + " — DGopher"
			}
			return "DGopher"
		}, func(title, _ string) {
			if title != w.title {
				w.title = title
				w.native.SetTitle(title)
			}
		})
	}
	if w == a.main {
		a.mountHousekeeping(c)
	}

	root := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill))
	host.AttachZoom(a, root)
	root.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown || ev.Kind == ui.InputKeyDown {
			a.setFocusedWindow(w)
		}
	})
	keymap.AttachWindow(root)
	a.shortcuts(w)

	root.Children(func() {
		// The sidebar is the main window's; the others hold tabs alone.
		if w != a.main {
			ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() { a.workspace(w) })
		} else {
			ui.Split(a.layout.SidebarWidth, func() { a.sidebar(w) }, func() { a.workspace(w) }).
				Collapsed(a.layout.SidebarHidden).
				Style(style.Grow(1), style.MinHeight(0))
		}
		a.statusBar(w)
		a.dropZone(root)
		// The dialogs and overlays show in the window the user uses.
		ui.Show(func() bool { return a.focusedWindow() == w }, func() {
			a.overlays()
		})
		widgets.HoverCardHost()
	})
}

// mountHousekeeping wires the app-wide reactive watches and self-rescheduling
// c.After timers onto the main window, cleaning them all up on unmount.
func (a *App) mountHousekeeping(c *ui.Context) {
	// Keep the navigator synced with the front tab while the sidebar is visible.
	ui.Watch(func() widgets.Tab {
		if a.layout.SidebarHidden.Get() {
			return nil
		}
		return a.ActiveTab()
	}, func(_, _ widgets.Tab) {
		if !a.layout.SidebarHidden.Peek() {
			a.followTab()
		}
	})

	schedule := func(track func() uint64, check func() time.Duration) {
		var timer func()
		stop := func() {
			if timer != nil {
				timer()
				timer = nil
			}
		}
		var run func()
		run = func() {
			stop()
			if a.idleClocksAfterWake {
				a.restartIdleClocksAfterWake()
			}
			if next := check(); next > 0 {
				timer = c.After(next, run)
			}
		}
		ui.WatchFunc(track, func(_, _ uint64) { run() }, nil)
		ui.OnCleanup(stop)
	}

	// Idle transactions + shared-connection transaction sync.
	schedule(func() uint64 {
		h := a.wakeVer.Get() + a.txKick.Get()*31
		for w, t := range a.everyTab() {
			h = h*31 + uint64(w.panes.Version()) + 3
			if th, ok := t.(txHolder); ok {
				h = h*31 + 7
				if th.OpenTx() {
					h += 1
				}
				if th.TxFailed() {
					h += 2
				}
				if th.Busy() {
					h += 4
				}
			}
			if wr, ok := t.(widgets.Worker); ok && wr.Busy() {
				h = h*31 + 11
			}
		}
		return h
	}, a.checkIdleTransactions)

	// Idle connections disconnect timer.
	schedule(func() uint64 {
		h := a.wakeVer.Get() + a.connsVer.Get()*31 + a.settingsVer.Get()*131
		for _, cn := range a.conns {
			h = h*31 + a.TrackConn(cn) + uint64(cn.Status) + 1
		}
		for w, t := range a.everyTab() {
			h = h*31 + uint64(w.panes.Version()) + 3
			if wr, ok := t.(widgets.Worker); ok && wr.Busy() {
				h = h*31 + 5
			}
			if th, ok := t.(txHolder); ok && th.OpenTx() {
				h = h*31 + 7
			}
		}
		if a.dialogSlots.copying.Get() != nil {
			h = h*31 + 13
		}
		if a.dialogSlots.rowCompare.Get() != nil {
			h = h*31 + 17
		}
		if a.dialogSlots.importing.Get() != nil {
			h = h*31 + 19
		}
		return h
	}, a.checkIdleConnections)

	// Keep-alive pings for SQL connections.
	schedule(func() uint64 {
		h := a.wakeVer.Get() + a.connsVer.Get()*31 + a.settingsVer.Get()*131 + a.keepAliveKick.Get()*257
		if a.offline.Get() {
			h = h*31 + 1
		}
		for _, cn := range a.conns {
			h = h*31 + a.TrackConn(cn) + uint64(cn.Status) + 1
		}
		return h
	}, a.keepConnectionsAlive)

	// Keymap file watcher (checks keymap.json at most once a second).
	var keymapTimer func()
	stopKeymap := func() {
		if keymapTimer != nil {
			keymapTimer()
			keymapTimer = nil
		}
	}
	var tickKeymap func()
	tickKeymap = func() {
		a.watchKeymap()
		keymapTimer = c.After(time.Second, tickKeymap)
	}
	keymapTimer = c.After(time.Second, tickKeymap)

	// Debounced layout persistence (flushed synchronously in shutdown).
	ui.Watch(a.layout.Snapshot, func(cur, _ widgets.LayoutData) {
		if cur == a.layoutSaved {
			return
		}
		if a.cancelLayoutSave != nil {
			a.cancelLayoutSave()
		}
		a.cancelLayoutSave = c.After(300*time.Millisecond, a.saveLayout)
	})

	// Debounced workspace persistence (flushed synchronously in shutdown).
	ui.WatchFunc(func() int {
		a.projectsVer.Get()
		n := 0
		for w, _ := range a.everyTab() {
			w.panes.Version()
			w.panes.Focused()
			n++
		}
		return n
	}, func(_, _ int) {
		if a.cancelWorkspaceSave != nil {
			return
		}
		a.cancelWorkspaceSave = c.After(10*time.Second, func() {
			a.cancelWorkspaceSave = nil
			a.saveWorkspace(true)
		})
	}, nil)

	ui.OnCleanup(func() {
		stopKeymap()
		if a.cancelLayoutSave != nil {
			a.cancelLayoutSave()
			a.cancelLayoutSave = nil
		}
		if a.cancelWorkspaceSave != nil {
			a.cancelWorkspaceSave()
			a.cancelWorkspaceSave = nil
		}
		if a.cancelSettingsSave != nil {
			a.cancelSettingsSave()
			a.cancelSettingsSave = nil
		}
	})
}

// overlays mounts what shows over the focused window: dialogs and questions.
func (a *App) overlays() {
	a.dialogs()
	dataview.ExportView(a)
	mountOverlay(a, &a.dialogSlots.history)
	mountOverlay(a, &a.dialogSlots.importing)
	mountOverlay(a, &a.dialogSlots.sqlFile)
	mountOverlay(a, &a.dialogSlots.snippetForm)
	mountOverlay(a, &a.dialogSlots.newProject)
	mountOverlay(a, &a.dialogSlots.renaming)
	mountOverlay(a, &a.dialogSlots.schemaPicker)
	mountOverlay(a, &a.dialogSlots.generating)
	mountOverlay(a, &a.dialogSlots.catalogQueries)
	mountOverlay(a, &a.dialogSlots.backup)
	mountOverlay(a, &a.dialogSlots.copying)
	mountOverlay(a, &a.dialogSlots.rowCompare)
	mountOverlay(a, &a.dialogSlots.filling)
	mountOverlay(a, &a.dialogSlots.addingPanel)
	mountOverlay(a, &a.dialogSlots.savingModel)
	mountOverlay(a, &a.dialogSlots.newModel)
	mountOverlay(a, &a.dialogSlots.dbeaverImport)
	query.DialogsView(a)
	dataview.DialogsView(a)
	mountQueryBuilder(a)
	a.idleWarningOverlay()
	mountOverlay(a, &a.dialogSlots.shortcuts)
	mountOverlay(a, &a.dialogSlots.whatsNew)
	a.tourOverlay()
	mountOverlay(a, &a.dialogSlots.keys)
	a.questions()
}

func (a *App) workspace(w *window) {
	space := ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Palette.Background))
	a.tourPart(tourWorkspace, space)
	space.Children(func() {
		a.workspaceBar(w)
		ui.Show(func() bool { return w.tabCount() == 0 }, func() {
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinHeight(0)).Children(func() { a.welcome() })
			// The connection chosen in the navigator, as connecting it
			// shows, with Cancel.
			ui.DynamicOn(a.activeConn, func(cn *connection.Conn) {
				if cn != nil {
					a.statusOf(nil, []connPlaces{{conn: cn, databases: []string{""}}})
				}
			})
		}, func() {
			ui.DynamicOn(w.panes.Version, func(int) {
				a.paneNode(w, w.panes.Root())
			})
		})
	})
}
