package app

import (
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/panes"
	"dgopher/internal/ui/redis"
	"dgopher/internal/ui/widgets"
)

// AddTab puts a tab last, in front; one a restored tab waits to be takes
// that tab's place instead, in front only when that tab was not in view.
func (a *App) AddTab(t widgets.Tab) {
	a.addTabTo(a.focusedWindow(), t)
}

// addTabTo puts a tab last, in front, in w; one a restored tab waits to be
// takes that tab's place instead, in front only when that tab was not in view.
func (a *App) addTabTo(w *window, t widgets.Tab) {
	if s, ok := savedTabOf(t); ok {
		for win, o := range a.everyTab() {
			wt, ok := o.(*waitingTab)
			if !ok {
				continue
			}
			if waits, _ := savedTabOf(wt); waits.same(s) {
				inView := win.panes.GroupOf(wt).Tabs.Active() == wt
				a.ReplaceTab(wt, t)
				if !inView {
					a.findTab(func(o widgets.Tab) bool { return o == t })
				}
				return
			}
		}
	}
	w.tabs().Add(t)
}

// ReplaceTab puts a tab in the place of another, which closes. In view
// where the other was, it does not come into view (widgets.ShownNotifier),
// which would connect a waiting tab again just disconnected.
func (a *App) ReplaceTab(old, next widgets.Tab) {
	for _, w := range a.windows {
		if g := w.panes.GroupOf(old); g != nil {
			if g.InView == old {
				g.InView = next
			}
			if g.Tabs.Replace(old, next) {
				old.Close()
				return
			}
		}
	}
}

// KeysTo reports whether a tab takes the shortcuts pressed: the one in
// front of the focused group.
func (a *App) KeysTo(t widgets.Tab) bool { return t != nil && t == a.ActiveTab() }

func (a *App) ActiveTab() widgets.Tab { return a.focusedWindow().ActiveTab() }

// closeTabOf closes a tab of any window, once the user agrees to what
// closing it loses; Reopen Closed Tab opens it again.
func (a *App) closeTabOf(t widgets.Tab) { a.closeTogether([]widgets.Tab{t}) }

// closeActive closes the tab in front, as its key does: a pinned one
// stays, closed from its menu.
func (a *App) closeActive() {
	w := a.focusedWindow()
	t := w.ActiveTab()
	switch {
	case t == nil:
	case w.tabs().Pinned(t):
		a.sayPinned(t)
	default:
		a.closeTabOf(t)
	}
}

// endTab closes a tab once the user agrees to what closing it loses, at
// once when it loses nothing, then runs then with the window and the
// place it had.
func (a *App) endTab(t widgets.Tab, title string, then func(w *window, g *panes.Group, at int)) {
	end := func() {
		if w, g, i, ok := a.removeTab(t); ok {
			t.Close()
			then(w, g, i)
		}
	}
	a.requestEnd(endClose, title, "", []widgets.Tab{t}, nil, end)
}

// NewQueryTab opens a SQL editor on a new query file of a connection, the
// key browser of a key-value engine's, or the console of a document
// engine's.
func (a *App) NewQueryTab(cn *connection.Conn, database, text string) {
	switch {
	case cn.Config.Engine.IsKeyValue():
		a.openRedis(cn)
		return
	case cn.Config.Engine.IsDocument():
		a.openMongoConsole(cn, database)
		return
	}
	a.newQueryFile(cn, database, text, nil)
}

// OpenTable opens a table's data, or brings its tab forward.
func (a *App) OpenTable(cn *connection.Conn, database string, obj db.Object, page int) {
	a.openTable(cn, database, obj, page, dataview.TableState{})
}

// NewTableTab returns a new table tab for cn and obj.
func (a *App) NewTableTab(cn *connection.Conn, database string, obj db.Object, page int) widgets.Tab {
	return dataview.NewTableTab(a, cn, database, obj, page)
}

// openTableWith opens the table s keeps, showing its rows as s does; an
// open tab of it comes forward as it is.
func (a *App) openTableWith(cn *connection.Conn, s savedTab) {
	obj := db.Object{Schema: s.Schema, Name: s.Name, Kind: db.ObjectKind(s.ObjectKind), Rows: -1, Bytes: -1}
	a.openTable(cn, s.Database, obj, s.Page, s.tableState())
}

// openTable opens a table's data showing its rows as st does, or brings
// its tab forward, as it is.
func (a *App) openTable(cn *connection.Conn, database string, obj db.Object, page int, st dataview.TableState) {
	a.recordRecentTable(cn, database, obj)
	if t, ok := a.findTab(func(t widgets.Tab) bool {
		tt, ok := t.(*dataview.TableTab)
		return ok && tt.Conn == cn && tt.Database == database && tt.Object.Schema == obj.Schema && tt.Object.Name == obj.Name
	}); ok {
		t.(*dataview.TableTab).Page.Set(page)
		return
	}
	a.Connect(cn, func() {
		a.AddTab(dataview.NewTableTabWith(a, cn, database, obj, page, st))
	})
}

func (a *App) openRedis(cn *connection.Conn) {
	if a.ActivateTab(func(t widgets.Tab) bool { rt, ok := t.(*redis.Tab); return ok && rt.Connection() == cn }) {
		return
	}
	a.Connect(cn, func() {
		a.AddTab(redis.New(a, cn))
	})
}
