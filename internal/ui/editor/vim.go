package editor

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// VimMode is the mode of the editor's Vim key bindings.
type VimMode int

const (
	VimNormal VimMode = iota
	VimInsert
	VimVisual
	VimVisualLine
)

// Vim is the state of the Vim key bindings of an editor: the text it
// works on is the editor's, with its caret, a byte offset, the start of
// the character under the block in normal mode. Motions and edits step
// by characters.
//
// Keys come as tokens: a character typed, or a named key, as "<Esc>",
// "<CR>", "<BS>", "<C-r>", "<Left>".
type Vim struct {
	Mode   VimMode
	Text   string
	Caret  int
	Anchor int // where a visual selection started
	// Message is what the last command says, as a search not found.
	Message string

	// ReadClipboard, WriteClipboard and Save are the editor's; the
	// unnamed register is the clipboard.
	ReadClipboard  func() string
	WriteClipboard func(string)
	Save           func()

	pending []string // tokens of the command being typed
	lines   bool     // the register holds whole lines
	yanked  string   // what the register was last given, as lines tells of
	undo    []vimSnapshot
	redo    []vimSnapshot
	// last is the last change, as its tokens, replayed by '.'; change
	// gathers the change being made, an insert's typing included.
	last, change []string
	replaying    bool
	want         int // the column, in characters, j and k keep, -1 for the caret's
	search       string
	searchBack   bool
	find         [2]rune // the last f, F, t or T, and its character
	prompt       []rune  // a : or / line being typed, its first rune the kind
	typedFrom    string  // the text as typing began, for '.' to repeat it
	// halfPage is how many lines Ctrl+D and Ctrl+U move, 0 for 15.
	halfPage int
}

type vimSnapshot struct {
	text  string
	caret int
}

// NewVim returns the Vim state of an editor, in normal mode.
func NewVim() *Vim { return &Vim{want: -1} }

// Status is what the editor shows of Vim: the mode, or the command being
// typed, or the last message.
func (v *Vim) Status() string {
	switch {
	case v.prompt != nil:
		return string(v.prompt)
	case v.Mode == VimInsert:
		return "-- INSERT --"
	case v.Mode == VimVisual:
		return "-- VISUAL --"
	case v.Mode == VimVisualLine:
		return "-- VISUAL LINE --"
	case len(v.pending) > 0:
		return strings.Join(v.pending, "")
	}
	return v.Message
}

// Selection is the bytes the editor selects: the visual selection, or
// the caret alone.
func (v *Vim) Selection() (start, end int) {
	switch v.Mode {
	case VimVisual:
		lo, hi := min(v.Anchor, v.Caret), max(v.Anchor, v.Caret)
		return lo, nextChar(v.Text, hi)
	case VimVisualLine:
		lo, hi := min(v.Anchor, v.Caret), max(v.Anchor, v.Caret)
		return lineStart(v.Text, lo), min(lineEnd(v.Text, hi)+1, len(v.Text))
	}
	return v.Caret, v.Caret
}

// Feed takes a key: it reports whether Vim took it, or the editor is to,
// as typing in insert mode.
func (v *Vim) Feed(tok string) bool {
	if v.prompt != nil {
		v.promptKey(tok)
		return true
	}
	if v.Mode == VimInsert {
		return v.insertKey(tok)
	}
	v.Message = ""
	v.pending = append(v.pending, tok)
	if v.run(v.pending) {
		v.pending = nil
	}
	if v.Mode == VimInsert {
		v.typedFrom = v.Text
	}
	return true
}

// insertKey takes a key in insert mode: Esc ends it, the rest is typing,
// which the editor does but for a replay.
func (v *Vim) insertKey(tok string) bool {
	if tok == "<Esc>" || tok == "<C-[>" {
		if v.change != nil {
			v.change = append(v.change, "<Esc>")
		}
		v.endChange()
		v.Mode = VimNormal
		if v.Caret > lineStart(v.Text, v.Caret) {
			v.Caret = prevChar(v.Text, v.Caret)
		}
		return true
	}
	if !v.replaying {
		return false
	}
	v.typeKey(tok)
	return true
}

// typeKey types a key as the editor would: as '.' repeats typing, or
// keys that come with the one that began it.
func (v *Vim) typeKey(tok string) {
	switch tok {
	case "<CR>":
		v.insert("\n")
	case "<BS>":
		if v.Caret > 0 {
			from := prevChar(v.Text, v.Caret)
			v.Text = v.Text[:from] + v.Text[v.Caret:]
			v.Caret = from
		}
	default:
		if utf8.RuneCountInString(tok) == 1 {
			v.insert(tok)
		}
	}
}

// Typed tells Vim of typing the editor did in insert mode, which moved
// the caret and changed the text: kept for '.' to repeat it, as the keys
// that type it from where typing began.
func (v *Vim) Typed(text string, caret int) {
	if v.change != nil && !v.replaying {
		was := v.typedFrom
		p, s := commonEnds(was, text)
		for range utf8.RuneCountInString(was[p : len(was)-s]) {
			v.change = append(v.change, "<BS>")
		}
		for _, r := range text[p : len(text)-s] {
			if r == '\n' {
				v.change = append(v.change, "<CR>")
			} else {
				v.change = append(v.change, string(r))
			}
		}
	}
	v.Text, v.Caret = text, caret
}

func (v *Vim) insert(s string) {
	v.Text = v.Text[:v.Caret] + s + v.Text[v.Caret:]
	v.Caret += len(s)
}

// endChange keeps the change made as the one '.' repeats.
func (v *Vim) endChange() {
	if !v.replaying && v.change != nil {
		v.last = v.change
	}
	v.change = nil
}

const (
	maxVimUndo      = 200
	maxVimUndoBytes = 16 << 20
)

// snapshot keeps the text before a change, for u.
func (v *Vim) snapshot() {
	v.undo = append(v.undo, vimSnapshot{v.Text, v.Caret})
	v.redo = nil
	total := 0
	for _, s := range v.undo {
		total += len(s.text)
	}
	drop := 0
	for len(v.undo)-drop > maxVimUndo || (len(v.undo)-drop > 1 && total > maxVimUndoBytes) {
		total -= len(v.undo[drop].text)
		drop++
	}
	if drop > 0 {
		v.undo = slices.Clone(v.undo[drop:])
	}
}

// run runs a command, as typed so far; it reports whether the command is
// done, ran or not, so that the next key starts another.
func (v *Vim) run(toks []string) bool {
	count, rest := takeCount(toks)
	if len(rest) == 0 {
		return false
	}
	n := max(count, 1)
	if v.Mode == VimVisual || v.Mode == VimVisualLine {
		return v.visual(rest, n, count)
	}
	k := rest[0]
	switch k {
	case "<Esc>", "<C-[>":
		return true
	case "i", "a", "I", "A", "o", "O":
		v.startChange(toks)
		switch k {
		case "a":
			if v.Caret < lineEnd(v.Text, v.Caret) {
				v.Caret = nextChar(v.Text, v.Caret)
			}
		case "I":
			v.Caret = firstNonBlank(v.Text, v.Caret)
		case "A":
			v.Caret = lineEnd(v.Text, v.Caret)
		case "o":
			v.Caret = lineEnd(v.Text, v.Caret)
			v.insert("\n" + indentOf(v.Text, v.Caret-1))
		case "O":
			v.Caret = lineStart(v.Text, v.Caret)
			ind := indentOf(v.Text, v.Caret)
			v.insert(ind + "\n")
			v.Caret -= 1
		}
		v.Mode = VimInsert
		return true
	case "v", "V":
		v.Anchor, v.Mode = v.Caret, visualModes[k]
		return true
	case "u":
		for range n {
			v.step(&v.undo, &v.redo)
		}
		return true
	case "<C-r>":
		for range n {
			v.step(&v.redo, &v.undo)
		}
		return true
	case ".":
		if v.last != nil {
			last := v.last
			if count > 0 {
				// The count given replaces the change's own, an
				// operator's motion's too.
				_, rest := takeCount(last)
				if len(rest) > 0 && strings.Contains("dcy><", rest[0]) {
					_, after := takeCount(rest[1:])
					rest = append([]string{rest[0]}, after...)
				}
				last = append([]string{strconv.Itoa(count)}, rest...)
			}
			v.pending, v.replaying = nil, true
			for _, t := range last {
				v.Feed(t)
			}
			v.pending = nil
			v.replaying = false
		}
		return true
	case ":", "/", "?":
		v.prompt = []rune(k)
		return true
	case "n", "N":
		back := v.searchBack != (k == "N")
		for range n {
			v.findNext(back)
		}
		return true
	case "x", "X", "D", "C", "s", "S", "Y", "J", "~", "p", "P":
		return v.simple(toks, k, n)
	case "<Del>":
		return v.simple(toks, "x", n)
	case "r":
		if len(rest) < 2 {
			return false
		}
		if utf8.RuneCountInString(rest[1]) != 1 {
			return true
		}
		to, ok := forwardExactly(v.Text, v.Caret, n, lineEnd(v.Text, v.Caret))
		if !ok {
			return true
		}
		v.startChange(toks)
		v.Text = v.Text[:v.Caret] + strings.Repeat(rest[1], n) + v.Text[to:]
		v.Caret += (n - 1) * len(rest[1])
		v.endChange()
		return true
	case "d", "c", "y", ">", "<":
		return v.operator(toks, k, rest[1:], count)
	}
	to, _, _, ok, done := v.motion(rest, n, count)
	if ok {
		v.Caret = v.clampNormal(to)
	}
	return done
}

// visualModes are the modes v and V begin.
var visualModes = map[string]VimMode{"v": VimVisual, "V": VimVisualLine}

// startChange begins gathering a change's tokens, for '.', and keeps the
// text before it, for u.
func (v *Vim) startChange(toks []string) {
	v.change = slices.Clone(toks)
	v.snapshot()
}

// step undoes from one history into the other.
func (v *Vim) step(from, to *[]vimSnapshot) {
	if len(*from) == 0 {
		v.Message = "Nothing to undo"
		return
	}
	last := len(*from) - 1
	s := (*from)[last]
	(*from)[last] = vimSnapshot{}
	*from = (*from)[:last]
	*to = append(*to, vimSnapshot{v.Text, v.Caret})
	v.Text, v.Caret = s.text, v.clampNormalIn(s.text, s.caret)
}
