package app

import (
	"dgopher/internal/keymap"
	"dgopher/internal/ui/panes"
	"github.com/egoist/mygo/ui"
)

// shortcuts handles the keys of the whole window.
func (a *App) shortcuts(c *ui.Context) {
	keymap.Dispatch(c, a.window)
	a.watchKeymap(c)
	a.openKeymapNow(c)
	pressed := keymap.Pressed
	if a.hasMenuBar() {
		pressed = keymap.LaterPressed // the first keys are the menu bar's
	}
	for _, id := range menuCommands {
		if pressed(c, id) {
			a.menuAction(id)()
		}
	}
	if n, ok := keymap.PressedArg(c, keymap.ActivateTab); ok && a.tabs().Len() > 0 {
		a.tabs().SelectAt(n - 1)
		a.focusWant = "editor" // the keys go on in the tab chosen
	}
	if keymap.Pressed(c, keymap.LastTab) && a.tabs().Len() > 0 {
		a.tabs().SelectAt(a.tabs().Len() - 1)
		a.focusWant = "editor"
	}
	a.groupKeys(c)
	switch {
	case keymap.Pressed(c, keymap.FocusNavigator):
		a.layout.SidebarHidden = false
		a.focusWant = "nav"
	case (a.ActiveTab() != nil || !a.layout.SidebarHidden) && keymap.Pressed(c, keymap.FocusFilter):
		// The filter of the view with the keys: the navigator's own
		// while it has them, or no tab is open. Asked once: the key is
		// taken as it is asked for.
		a.focusWant = "filter"
		if !a.layout.SidebarHidden && (a.nav.hasKeys || a.ActiveTab() == nil) {
			a.focusWant = "nav-filter"
		}
	case keymap.Pressed(c, keymap.ShortcutsList):
		a.shortcutsOpen = !a.shortcutsOpen
	case keymap.Pressed(c, keymap.NextTab):
		if a.tabs().Len() > 0 {
			a.tabs().Next()
			a.focusWant = "editor"
		}
	case keymap.Pressed(c, keymap.PreviousTab):
		if a.tabs().Len() > 0 {
			a.tabs().Previous()
			a.focusWant = "editor"
		}
	}
}

// groupKeys handles the keys of the window's groups.
func (a *App) groupKeys(c *ui.Context) {
	w := a.window
	g := w.panes.Focused()
	pressed := func(id string) bool { return keymap.Pressed(c, id) }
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
		if pressed(x.split) {
			a.splitTab(w, g, x.d)
		}
	}
	for _, x := range directions {
		if pressed(x.move) {
			a.moveTabToward(w, x.d)
		}
	}
	for _, x := range directions {
		if pressed(x.focus) {
			a.focusGroup(w, w.panes.Neighbor(g, x.d))
		}
	}
	if n, ok := keymap.PressedArg(c, keymap.ActivatePane); ok {
		if groups := w.panes.Groups(); n >= 1 && n <= len(groups) {
			a.focusGroup(w, groups[n-1])
		}
	}
	if pressed(keymap.NextPane) {
		a.focusGroup(w, w.panes.Next(g))
	}
	if pressed(keymap.ClosePane) {
		a.closeGroup(w, g)
	}
	if pressed(keymap.JoinPanes) {
		a.joinGroups(w)
	}
}
