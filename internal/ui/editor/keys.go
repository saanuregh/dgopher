package editor

import (
	"slices"

	"dgopher/internal/keymap"

	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

type editorAction struct {
	id      string
	command code.Command
}

// editorActions are the keymap's editor commands the editor itself runs,
// by the editor's command.
var editorActions = [...]editorAction{
	{keymap.CursorAbove, code.AddCursorAbove},
	{keymap.CursorBelow, code.AddCursorBelow},
	{keymap.SelectNext, code.SelectNext},
	{keymap.SelectAll, code.SelectAllMatches},
	{keymap.Fold, code.Fold},
	{keymap.Unfold, code.Unfold},
	{keymap.FoldAll, code.FoldAll},
	{keymap.UnfoldAll, code.UnfoldAll},
	{keymap.Comment, code.ToggleComment},
	{keymap.BlockComment, code.ToggleBlockComment},
	{keymap.Find, code.Find},
	{keymap.Replace, code.FindReplace},
	{keymap.ShowHover, code.ShowHover},
}

// syncBindings binds the editor's keys of the keymap, as the user set
// them, before the editor's own, and takes away:
//   - every prefix of a two-chord keymap sequence (such as Cmd+K), so
//     ui/editor's built-in chords never swallow it before ui.Shortcut,
//   - every single-chord Global or Editor keymap binding owned outside
//     editorActions (except CancelQuery/Escape and Complete), so ui/editor
//     defaults like Cmd+Enter, Cmd+E, Cmd+J or Cmd+L bubble to keymap, and
//   - ui/editor's own default keys for editorActions when unbound or moved.
func (e *Editor) syncBindings() {
	e.keys = e.keys[:0]
	hasSingle := func(mods ui.Modifiers, key ui.Key) bool {
		return slices.ContainsFunc(e.keys, func(k code.Binding) bool {
			return k.ThenKey == 0 && k.Mods == mods && k.Key == key
		})
	}
	for _, a := range editorActions {
		for _, b := range keymap.Bindings(a.id) {
			// Two-chord sequences are dispatched by keymap via wireActions.
			if !b.Keys.Sequence() && !hasSingle(b.Keys.First.Mods, b.Keys.First.Key) {
				e.keys = append(e.keys, code.Binding{Mods: b.Keys.First.Mods, Key: b.Keys.First.Key, Command: a.command})
			}
		}
	}
	for _, ch := range keymap.Firsts() {
		if !hasSingle(ch.Mods, ch.Key) {
			e.keys = append(e.keys, code.Binding{Mods: ch.Mods, Key: ch.Key, Command: code.NoCommand})
		}
	}
	for _, cmd := range keymap.Commands {
		if cmd.Scope != keymap.Global && cmd.Scope != keymap.Editor {
			continue
		}
		if cmd.ID == keymap.CancelQuery || cmd.ID == keymap.Complete {
			continue
		}
		if slices.ContainsFunc(editorActions[:], func(a editorAction) bool { return a.id == cmd.ID }) {
			continue
		}
		for _, b := range keymap.Bindings(cmd.ID) {
			if !b.Keys.Sequence() && !hasSingle(b.Keys.First.Mods, b.Keys.First.Key) {
				e.keys = append(e.keys, code.Binding{Mods: b.Keys.First.Mods, Key: b.Keys.First.Key, Command: code.NoCommand})
			}
		}
	}
	for _, b := range defaultBindings {
		mapped := slices.ContainsFunc(editorActions[:], func(a editorAction) bool { return a.command == b.Command })
		if !mapped || slices.ContainsFunc(e.keys, func(k code.Binding) bool { return sameKeys(k, b) }) {
			continue
		}
		b.Command = code.NoCommand
		e.keys = append(e.keys, b)
	}
	if !slices.Equal(e.keys, e.State.Bindings) {
		e.State.Bindings = slices.Clone(e.keys)
	}
}

// wireActions registers keymap handlers for editorActions on el so both
// single-chord and two-chord bindings work while focus is in the editor.
// Text-editing actions are suppressed in Vim command modes so nothing edits
// the text behind Vim's back.
func (e *Editor) wireActions(el ui.Element) {
	for _, a := range editorActions {
		a := a
		if editsText(a.command) {
			keymap.OnElementWhen(el, a.id, e.Typing, func() {
				e.State.Run(a.command)
			})
			continue
		}
		keymap.OnElement(el, a.id, func() {
			e.State.Run(a.command)
		})
	}
}

// defaultBindings are the editor's own keys.
var defaultBindings = code.DefaultBindings()

// sameKeys reports whether two bindings are for the same keys.
func sameKeys(a, b code.Binding) bool {
	return a.Mods == b.Mods && a.Key == b.Key && a.ThenMods == b.ThenMods && a.ThenKey == b.ThenKey
}

// boundCommand is the command a key runs in the editor, NoCommand for
// none: the app's bindings first, then the editor's own.
func (e *Editor) boundCommand(b code.Binding) code.Command {
	for _, list := range [][]code.Binding{e.State.Bindings, defaultBindings} {
		for _, k := range list {
			if k.Mods == b.Mods && k.Key == b.Key && k.ThenKey == 0 {
				return k.Command
			}
		}
	}
	return code.NoCommand
}

// editsText reports whether a command of the editor changes the text.
func editsText(cmd code.Command) bool {
	return cmd >= code.Undo && cmd <= code.TrimTrailingWhitespace && cmd != code.Copy || cmd == code.RevertHunk
}
