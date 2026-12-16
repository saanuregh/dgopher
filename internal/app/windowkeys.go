package app

import (
	"dgopher/internal/keymap"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/panes"
)

// shortcuts registers the retained keymap handlers for window w.
func (a *App) shortcuts(w *window) {
	reg := keymap.On
	if a.hasMenuBar() {
		reg = keymap.OnLater // the first keys are the menu bar's
	}
	for _, id := range menuCommands {
		id := id
		reg(id, func() {
			a.setFocusedWindow(w)
			w.disableAnimations()
			a.menuAction(id)()
		})
	}
	keymap.OnArg(keymap.ActivateTab, func(n int) {
		if w.tabs().Len() > 0 {
			w.disableAnimations()
			w.tabs().SelectAt(n - 1)
			w.requestFocus(host.FocusEditor) // the keys go on in the tab chosen
		}
	})
	keymap.On(keymap.LastTab, func() {
		if l := w.tabs().Len(); l > 0 {
			w.disableAnimations()
			w.tabs().SelectAt(l - 1)
			w.requestFocus(host.FocusEditor)
		}
	})
	a.groupKeys(w)
	keymap.On(keymap.FocusNavigator, func() {
		a.layout.SidebarHidden.Set(false)
		w.requestFocus(host.FocusNav)
	})
	keymap.OnWhen(keymap.FocusFilter, func() bool {
		return w.ActiveTab() != nil || (w == a.main && !a.layout.SidebarHidden.Peek())
	}, func() {
		// The filter of the view with the keys: the navigator's own
		// while it has them, or no tab is open.
		if w == a.main && !a.layout.SidebarHidden.Peek() && (a.nav.hasKeys || w.ActiveTab() == nil) {
			w.requestFocus(host.FocusNavFilter)
			return
		}
		w.requestFocus(host.FocusFilter)
	})
	keymap.On(keymap.ShortcutsList, a.toggleShortcuts)
	keymap.On(keymap.NextTab, func() {
		if w.tabs().Len() > 0 {
			w.disableAnimations()
			w.tabs().Next()
			w.requestFocus(host.FocusEditor)
		}
	})
	keymap.On(keymap.PreviousTab, func() {
		if w.tabs().Len() > 0 {
			w.disableAnimations()
			w.tabs().Previous()
			w.requestFocus(host.FocusEditor)
		}
	})
}

// groupKeys registers the keys of window w's groups.
func (a *App) groupKeys(w *window) {
	directions := []struct {
		d                  panes.Direction
		split, move, focus string
	}{
		{panes.Right, keymap.SplitRight, keymap.MoveTabRight, keymap.FocusPaneRight},
		{panes.Left, keymap.SplitLeft, keymap.MoveTabLeft, keymap.FocusPaneLeft},
		{panes.Down, keymap.SplitDown, keymap.MoveTabDown, keymap.FocusPaneDown},
		{panes.Up, keymap.SplitUp, keymap.MoveTabUp, keymap.FocusPaneUp},
	}
	for _, x := range directions {
		x := x
		keymap.On(x.split, func() {
			a.splitTab(w, w.panes.Focused(), x.d)
		})
		keymap.On(x.move, func() {
			a.moveTabToward(w, x.d)
		})
		keymap.On(x.focus, func() {
			w.focusGroup(w.panes.Neighbor(w.panes.Focused(), x.d))
		})
	}
	keymap.OnArg(keymap.ActivatePane, func(n int) {
		if groups := w.panes.Groups(); n >= 1 && n <= len(groups) {
			w.focusGroup(groups[n-1])
		}
	})
	keymap.On(keymap.NextPane, func() {
		w.focusGroup(w.panes.Next(w.panes.Focused()))
	})
	keymap.On(keymap.ClosePane, func() {
		w.closeGroup(w.panes.Focused())
	})
	keymap.On(keymap.JoinPanes, func() {
		a.joinGroups(w)
	})
}
