package app

import (
	"dgopher/internal/keymap"

	"github.com/egoist/mygo/ui"
)

// The sheet's own keys. The sheet handles them itself, not the keymap:
// every context of the keymap overlaps its Workspace's, so a default ⌘T
// there clashes with New SQL editor's, and ⌘K with the first key of the
// Workspace's two-key shortcuts (keymap.Allowed). The sheet, being
// modal, keeps them from what is behind it.
var (
	searchKey    = keymap.Chord{Mods: ui.Cmd, Key: ui.KeyK}
	testKey      = keymap.Chord{Mods: ui.Cmd, Key: ui.KeyT}
	saveKey      = keymap.Chord{Mods: ui.Cmd, Key: ui.KeyS}
	showFieldKey = keymap.Chord{Key: ui.KeyF6}
)

// keyHint is a tooltip with a key after it, as "Save (Ctrl+S)".
func keyHint(text string, k keymap.Chord) string { return text + " (" + k.Label() + ")" }

// pressed reports whether k was pressed with the focus in e.
func pressed(e ui.Element, k keymap.Chord) bool { return e.Shortcut(k.Mods, k.Key) }

// sheetKeys does what the sheet's keys ask, from anywhere in it: the
// search box, which brings the engine list, the test, Save, and the field
// of a failure. It reports whether the engine list is to show.
func (a *App) sheetKeys(panel ui.Element, f *connForm, list bool) bool {
	switch {
	case pressed(panel, searchKey):
		f.focusSearch, f.showList = true, f.showList || !list
		return true
	case pressed(panel, testKey):
		a.testOrStop(f)
	case pressed(panel, saveKey):
		if !f.running() {
			a.saveConnForm(f, false)
		}
	case pressed(panel, showFieldKey):
		f.showFailedField()
	}
	return list
}
