package editor

import (
	"slices"

	"github.com/egoist/mygo/ui"
	code "github.com/egoist/mygo/ui/editor"
)

// vimKeys are the named keys Vim takes, as tokens.
var vimKeys = map[ui.Key]string{
	ui.KeyEscape: "<Esc>", ui.KeyEnter: "<CR>", ui.KeyBackspace: "<BS>", ui.KeyDelete: "<Del>", ui.KeyLeft: "<Left>",
	ui.KeyRight: "<Right>", ui.KeyUp: "<Up>", ui.KeyDown: "<Down>", ui.KeyHome: "<Home>", ui.KeyEnd: "<End>",
}

// vimCtrlKey is a Control key Vim takes, and its token.
type vimCtrlKey struct {
	key   ui.Key
	token string
}

// vimCtrlKeys are the Control keys Vim takes.
var vimCtrlKeys = []vimCtrlKey{{ui.KeyR, "<C-r>"}, {ui.KeyD, "<C-d>"}, {ui.KeyU, "<C-u>"}, {ui.KeyBracketLeft, "<C-[>"}}

// vimEditKeys are the Vim keys of the Edit menu's commands.
var vimEditKeys = map[string][]string{
	"undo": {"u"}, "redo": {"<C-r>"}, "paste": {"P"}, "copy": {"y"}, "cut": {"d"}, "selectAll": {"<Esc>", "g", "g", "V", "G"},
}

// editCommands are the Edit menu's commands the editor binds keys to.
var editCommands = map[code.Command]string{
	code.Undo: "undo", code.Redo: "redo", code.Paste: "paste", code.Copy: "copy", code.Cut: "cut", code.SelectAll: "selectAll",
}

// vimCtrlKey takes Vim's Control keys in command modes before keymap's
// element/scope handlers (such as Ctrl+D = SelectNext on Linux) and before
// ui.Shortcut.
func (e *Editor) vimCtrlKey(k ui.KeyEvent) bool {
	if e.Vim == nil || e.Vim.Mode == VimInsert || k.Mods != ui.Ctrl {
		return false
	}
	if i := slices.IndexFunc(vimCtrlKeys, func(v vimCtrlKey) bool { return v.key == k.Key }); i >= 0 {
		e.vimFeed([]string{vimCtrlKeys[i].token})
		return true
	}
	return false
}

// vimInput gives Vim an input of the editor, and reports whether Vim took
// it. In insert mode the editor types, and Esc goes back to normal mode;
// in the others Vim takes the text typed and the keys it knows, and what
// would change the text behind its back. Other keys, as the app's
// commands and the pointer, go on.
func (e *Editor) vimInput(ev code.InputEvent) bool {
	v := e.Vim
	if v.Mode == VimInsert {
		if ev.Kind != code.InputKeyDown || !(ev.Mods == 0 && ev.Key == ui.KeyEscape || ev.Mods == ui.Ctrl && ev.Key == ui.KeyBracketLeft) {
			return false
		}
		if e.State.CompletionsOpen() {
			e.State.ShowCompletions(-1, nil)
		}
		v.Typed(e.Text(), e.Caret())
		e.vimFeed([]string{"<Esc>"})
		return true
	}
	var toks []string
	switch ev.Kind {
	case code.InputText:
		for _, r := range ev.Text {
			toks = append(toks, string(r))
		}
	case code.InputKeyDown:
		if tok := vimKeys[ev.Key]; tok != "" && ev.Mods == 0 {
			toks = []string{tok}
			break
		}
		if ev.Mods == ui.Ctrl {
			if i := slices.IndexFunc(vimCtrlKeys, func(k vimCtrlKey) bool { return k.key == ev.Key }); i >= 0 {
				toks = []string{vimCtrlKeys[i].token}
				break
			}
		}
		cmd := e.boundCommand(code.Binding{Mods: ev.Mods, Key: ev.Key})
		if name, ok := editCommands[cmd]; ok {
			return e.vimCommand(name)
		}
		return editsText(cmd)
	case code.InputCommand:
		return e.vimCommand(ev.Text)
	default:
		return false
	}
	e.vimFeed(toks)
	return true
}

// vimCommand runs an Edit menu's command as Vim's keys, and reports
// whether Vim took it: copy and cut select in visual mode alone, and cut
// and delete outside it change nothing.
func (e *Editor) vimCommand(name string) bool {
	visual := e.Vim.Mode == VimVisual || e.Vim.Mode == VimVisualLine
	toks := vimEditKeys[name]
	if toks == nil || (name == "copy" || name == "cut") && !visual {
		return name == "cut" || name == "delete"
	}
	e.vimFeed(toks)
	return true
}

// vimFeed gives Vim keys, on the editor's text as it is, and gives the
// editor what Vim made of it: its change as one, and its caret or
// selection, shown.
func (e *Editor) vimFeed(toks []string) {
	v := e.Vim
	text := e.Text()
	if v.Mode != VimInsert {
		e.vimSync()
	}
	if v.Text != text {
		v.Text = text
		v.Caret = v.clampNormal(v.Caret)
	}
	v.halfPage = 0
	if first, last := e.State.VisibleLines(); last > first {
		v.halfPage = (last - first + 1) / 2
	}
	for _, t := range toks {
		if v.Mode == VimInsert && v.prompt == nil && t != "<Esc>" && t != "<C-[>" {
			// Keys that came with the one beginning typing are typed.
			v.typeKey(t)
			continue
		}
		v.Feed(t)
	}
	if v.Text != text {
		e.edit(text, v.Text)
	}
	e.showVim()
	e.syncVimState()
}

// syncVimState updates the editor's cursor shape and input-method setting
// to match Vim's current mode.
func (e *Editor) syncVimState() {
	commands := e.Vim != nil && e.Vim.Mode != VimInsert
	shape := code.CursorBar
	if commands {
		shape = code.CursorBlock
	}
	if e.State.CursorShape != shape || e.State.NoInputMethod != commands {
		e.State.CursorShape = shape
		e.State.NoInputMethod = commands
		e.State.Refresh()
	}
}

// showVim gives the editor Vim's caret, or its visual selection, the
// caret at its head.
func (e *Editor) showVim() {
	v := e.Vim
	sel := code.Selection{Anchor: v.Caret, Head: v.Caret}
	if v.Mode == VimVisual || v.Mode == VimVisualLine {
		start, end := v.Selection()
		sel = code.Selection{Anchor: start, Head: end}
		if v.Caret < v.Anchor {
			sel = code.Selection{Anchor: end, Head: start}
		}
	}
	e.State.SetSelections(sel)
	e.vimSel = e.State.Selection()
}

// vimSync takes a selection the editor has that Vim did not give it, as
// the pointer's or the owner's: a caret moves Vim's, a range is a visual
// selection.
func (e *Editor) vimSync() {
	sel := e.State.Selection()
	if sel == e.vimSel {
		return
	}
	v := e.Vim
	v.Text = e.Text()
	start, end := sel.Start(), sel.End()
	if start == end {
		v.Mode, v.Caret = VimNormal, v.clampNormal(end)
	} else {
		v.Mode, v.Anchor, v.Caret = VimVisual, start, max(prevChar(v.Text, end), start)
	}
	e.showVim()
}
