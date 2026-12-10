package editor

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// promptKey takes a key of a : or / line.
func (v *Vim) promptKey(tok string) {
	switch tok {
	case "<Esc>", "<C-[>":
		v.prompt = nil
	case "<BS>":
		if len(v.prompt) <= 1 {
			v.prompt = nil
		} else {
			v.prompt = v.prompt[:len(v.prompt)-1]
		}
	case "<CR>":
		kind, line := v.prompt[0], strings.TrimSpace(string(v.prompt[1:]))
		v.prompt = nil
		if kind == ':' {
			v.command(line)
			return
		}
		if line != "" {
			v.search, v.searchBack = line, kind == '?'
		}
		v.findNext(v.searchBack)
	default:
		if utf8.RuneCountInString(tok) == 1 {
			v.prompt = append(v.prompt, []rune(tok)...)
		}
	}
}

// command runs a : line: w saves, a number goes to its line.
func (v *Vim) command(line string) {
	switch {
	case line == "w":
		if v.Save != nil {
			v.Save()
		}
	case line == "":
	default:
		n, err := strconv.Atoi(line)
		if err != nil {
			v.Message = "Not a command here: " + line
			return
		}
		v.Caret = firstNonBlank(v.Text, lineAt(v.Text, 0, max(n, 1)-1))
	}
}

// findNext goes to the next match of the search, or the one before.
func (v *Vim) findNext(back bool) {
	if v.search == "" {
		v.Message = "No search yet"
		return
	}
	text, s := v.Text, v.search
	var i int
	if back {
		if i = strings.LastIndex(text[:v.Caret], s); i < 0 {
			i = strings.LastIndex(text, s)
		}
	} else if at := nextChar(text, v.Caret); strings.Contains(text[at:], s) {
		i = at + strings.Index(text[at:], s)
	} else {
		i = strings.Index(text, s)
	}
	if i < 0 {
		v.Message = "Not found: " + s
		return
	}
	v.Caret = i
}
