package app

import (
	"github.com/egoist/mygo/ui"

	"dgopher/internal/keymap"
)

// keyIs reports whether a key pressed is one of the action's of one key.
func keyIs(id string, mods ui.Modifiers, key ui.Key) bool {
	for _, b := range keymap.Bindings(id) {
		if !b.Keys.Sequence() && b.Keys.First == (keymap.Chord{Mods: mods, Key: key}) {
			return true
		}
	}
	return false
}

func (a *App) closeTab(i int) {
	if i < 0 || i >= a.current.tabs().Len() {
		return
	}
	a.closeTabOf(a.current.tabs().At(i))
}

// navRoots are the projects; one alone shows its sections, a level less
// deep, its name above the tree (sidebarBar).
func (a *App) navRoots() []navNode { return a.paneRoots(false) }

// navFileRoots are the roots of the pane of the projects' files: one
// project's sections, or several projects, each holding its own.
func (a *App) navFileRoots() []navNode { return a.paneRoots(true) }
