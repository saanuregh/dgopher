package keymap

import "github.com/egoist/mygo/ui"

// Is reports whether a key pressed is one of the action's of one key.
func Is(id string, mods ui.Modifiers, key ui.Key) bool {
	for _, b := range Bindings(id) {
		if !b.Keys.Sequence() && b.Keys.First == (Chord{mods, key}) {
			return true
		}
	}
	return false
}
