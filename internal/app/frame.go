package app

import (
	"strings"

	"dgopher/internal/connection"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// activeConn is the connection of the tab in front, else the one chosen
// in the navigator.
func (a *App) activeConn() *connection.Conn {
	if t := a.ActiveTab(); t != nil {
		return t.Connection()
	}
	if a.nav.row >= 0 && a.nav.row < a.nav.tree.Rows() {
		return a.connByID(a.nav.tree.Item(a.nav.row).conn)
	}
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
	if a.ActiveTab() == nil && a.nav.row >= 0 && a.nav.row < a.nav.tree.Rows() {
		if n := a.nav.tree.Item(a.nav.row); n.conn == cn.Config.ID {
			return cn.PlaceOf(n.database), true
		}
	}
	return cn.PlaceOf(""), true
}

func (a *App) WriteClipboard(s string) {
	if a.clipboard != nil {
		a.clipboard(s)
	}
}

// ReadClipboard is the clipboard's text, read outside a frame, as by a
// menu.
func (a *App) ReadClipboard() string {
	if a.readClip == nil {
		return ""
	}
	return a.readClip()
}

// view builds the window.
func (a *App) view(c *ui.Context) {
	// Tabs a key opened, closed or brought in front show so at once: a
	// key asks for no motion, which only a click's change has.
	tabs, front := a.tabs().Len(), a.ActiveTab()
	a.drain()
	a.now = c.Now()
	c.SetZoom(a.zoom())
	widgets.ApplyTheme(c, strings.TrimSpace(a.settings.UIFontFamily))
	// Every menu of the window, a right-click's, a table's or a text's,
	// drawn in the app's theme rather than the desktop's.
	c.SetMenuPresentation(ui.PopoverMenus)
	widgets.HoverCards = hoverSettings(a.settings.HoverCards)
	if a.clipboard == nil {
		a.clipboard, a.readClip = c.WriteClipboard, c.ReadClipboard
	}
	a.shortcuts(c)
	if a.instant || a.tabs().Len() != tabs || a.ActiveTab() != front {
		c.DisableAnimations()
		a.instant = false
	}
	a.window.several = a.window.panes.Len() > 1
	root := ui.Column(c).Fill().HandleInput(a.ZoomInput)
	defer a.dropZone(c, root)
	root.Children(func() {
		// The sidebar is the main window's; the others hold tabs alone.
		if a.layout.SidebarHidden || a.window != a.main {
			ui.Column(c).Grow(1).Children(func() { a.workspace(c) })
		} else {
			ui.Split(c, &a.layout.SidebarWidth, func() { a.sidebar(c) }, func() { a.workspace(c) }).Grow(1)
		}
		a.statusBar(c)
	})
	// A tab chosen after the sidebar was drawn, as by a click on it,
	// shows there in the next frame, asked at once.
	if a.window == a.main && !a.layout.SidebarHidden && a.ActiveTab() != a.nav.shown {
		c.Invalidate()
	}
	a.noteShown(c)
	a.titleWindow()
	a.restartIdleClocksAfterWake()
	a.checkIdleTransactions(c)
	a.checkIdleConnections(c)
	a.keepConnectionsAlive(c)
	// The dialogs and toasts show in the window the user uses.
	if a.window == a.focusedWindow() {
		a.overlays(c)
	}
	widgets.FinishCards(c)
	a.saveWorkspace(false)
	if a.settingsDirty && !c.Root().Dragging() {
		a.settingsDirty = false
		a.SaveSettings()
	}
	if a.layout != a.layoutSaved && !c.Root().Dragging() {
		a.saveLayout()
	}
}

// overlays draws what shows over the window: the dialogs, and a toast.
func (a *App) overlays(c *ui.Context) {
	a.dialogs(c)
	if dataview.ExportOpen(a) {
		dataview.ExportView(a, c)
	}
	if a.history != nil {
		a.historyView(c)
	}
	if a.importing != nil {
		a.importView(c)
	}
	if a.sqlFile != nil {
		a.sqlFileView(c)
	}
	if a.snippetForm != nil {
		a.snippetFormView(c)
	}
	if a.newProject != nil {
		a.newProjectView(c)
	}
	if a.renaming != nil {
		a.renameView(c)
	}
	if a.schemaPicker != nil {
		a.schemaPickerView(c)
	}
	if a.generating != nil {
		a.generateView(c)
	}
	if a.catalogQueries != nil {
		a.catalogQueriesView(c)
	}
	if a.backup != nil {
		a.backupView(c)
	}
	if a.copying != nil {
		a.copyView(c)
	}
	if a.rowCompare != nil {
		a.rowCompareView(c)
	}
	if a.filling != nil {
		a.fillView(c)
	}
	if a.addingPanel != nil {
		a.addToDashboardView(c)
	}
	if a.savingModel != nil {
		a.saveModelView(c)
	}
	if a.newModel != nil {
		a.newModelView(c)
	}
	if a.dbeaverImport != nil {
		a.dbeaverImportView(c)
	}
	query.DialogsView(a, c)
	dataview.DialogsView(a, c)
	if a.idleWarn != nil {
		a.idleWarningView(c)
	}
	if a.shortcutsOpen {
		a.shortcutsView(c)
	}
	if a.whatsNewOpen {
		a.whatsNewView(c)
	}
	if a.touring {
		a.tourView(c)
	}
	if a.keys != nil {
		a.keysView(c)
	}
	a.questions(c)
	for _, ic := range a.identified {
		a.offerIdentifiedEngine(ic.conn, ic.server)
	}
	a.identified = nil
	for _, tst := range a.toasts {
		switch {
		case tst.life != 0:
			c.AddToast(ui.Toast{ID: tst.id, Title: tst.text, Timeout: tst.life, Action: tst.action, OnAction: tst.run})
		case tst.action != "":
			c.ToastAction(tst.text, tst.action, tst.run)
		default:
			c.Toast(tst.text)
		}
	}
	a.toasts = nil
}

// titleWindow names a window but the main one by its tab in front.
func (a *App) titleWindow() {
	w := a.window
	if w == a.main || w.native == nil {
		return
	}
	title := "DGopher"
	if t := w.ActiveTab(); t != nil {
		title = t.Title() + " — DGopher"
	}
	if title != w.title {
		w.title = title
		w.native.SetTitle(title)
	}
}

func (a *App) workspace(c *ui.Context) {
	t := c.Theme()
	space := ui.Column(c).Fill().Background(t.Background)
	a.tourPart(tourWorkspace, space)
	space.Children(func() {
		a.workspaceBar(c)
		if a.window.tabCount() == 0 {
			ui.Column(c).Grow(1).Shrink(1).MinHeight(0).Children(func() { a.welcome(c) })
			// The connection chosen in the navigator, as connecting it
			// shows, with Cancel.
			if cn := a.activeConn(); cn != nil {
				a.statusOf(c, nil, []connPlaces{{conn: cn, databases: []string{""}}})
			}
			return
		}
		a.paneNode(c, a.window.panes.Root())
		if a.several() != (a.window.panes.Len() > 1) {
			c.Invalidate() // split or joined as the frame was drawn
		}
		if a.focusWant == "editor" {
			a.focusWant = "" // a tab without an editor keeps the focus where it is
		}
	})
}
