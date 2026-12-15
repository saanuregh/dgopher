package editor

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// simple runs the commands that take no motion.
func (v *Vim) simple(toks []string, k string, n int) bool {
	start, end := lineStart(v.Text, v.Caret), lineEnd(v.Text, v.Caret)
	switch k {
	case "Y":
		v.yank(lineStart(v.Text, v.Caret), min(lineEnd(v.Text, lineAt(v.Text, v.Caret, n-1))+1, len(v.Text)), true)
		return true
	case "p", "P":
		v.put(toks, k == "P", n)
		return true
	}
	v.startChange(toks)
	switch k {
	case "x":
		v.cut(v.Caret, forward(v.Text, v.Caret, n, end), false)
	case "X":
		from := back(v.Text, v.Caret, n, start)
		v.cut(from, v.Caret, false)
		v.Caret = from
	case "D", "C":
		to := end
		if n > 1 {
			to = lineEnd(v.Text, lineAt(v.Text, v.Caret, n-1))
		}
		v.cut(v.Caret, to, false)
		if k == "C" {
			v.Mode = VimInsert
			return true
		}
	case "s":
		v.cut(v.Caret, forward(v.Text, v.Caret, n, end), false)
		v.Mode = VimInsert
		return true
	case "S":
		from := firstNonBlank(v.Text, v.Caret)
		v.cut(from, lineEnd(v.Text, lineAt(v.Text, v.Caret, n-1)), false)
		v.Caret = from
		v.Mode = VimInsert
		return true
	case "J":
		for range max(n-1, 1) {
			v.join()
		}
	case "~":
		to := forward(v.Text, v.Caret, n, end)
		toggled := toggleCase(v.Text[v.Caret:to])
		v.Text = v.Text[:v.Caret] + toggled + v.Text[to:]
		v.Caret += len(toggled)
	}
	v.Caret = v.clampNormal(v.Caret)
	v.endChange()
	return true
}

// operator runs d, c, y, > or < over a motion, a text object, or doubled,
// whole lines.
func (v *Vim) operator(toks []string, op string, rest []string, outer int) bool {
	inner, rest := takeCount(rest)
	n := min(max(outer, 1)*max(inner, 1), maxCount)
	// The count a motion sees, 0 for none, as G goes to the last line.
	count := 0
	if outer > 0 || inner > 0 {
		count = n
	}
	if len(rest) == 0 {
		return false
	}
	t := v.Text
	var from, to int
	lines := false
	switch {
	case rest[0] == op:
		from, to, lines = lineStart(t, v.Caret), lineEnd(t, lineAt(t, v.Caret, n-1)), true
	case rest[0] == "i" || rest[0] == "a":
		if len(rest) < 2 {
			return false
		}
		if utf8.RuneCountInString(rest[1]) != 1 {
			return true
		}
		kind, _ := utf8.DecodeRuneInString(rest[1])
		var ok bool
		from, to, ok = textObject(t, v.Caret, rest[0] == "a", kind)
		if !ok {
			return true
		}
	case op == "c" && (rest[0] == "w" || rest[0] == "W") && v.Caret < len(t) && !unicode.IsSpace(runeAt(t, v.Caret)):
		// cw changes the word the caret is on, to its end, and the words
		// after it for a count, but not the space after.
		big := rest[0] == "W"
		cl := class(runeAt(t, v.Caret), big)
		to = v.Caret
		for next := nextChar(t, to); next < len(t) && t[next] != '\n' && class(runeAt(t, next), big) == cl; next = nextChar(t, to) {
			to = next
		}
		end := "e"
		if big {
			end = "E"
		}
		for range n - 1 {
			to = wordMotion(t, to, end)
		}
		from, to = v.Caret, nextChar(t, to)
	default:
		target, inclusive, linewise, ok, done := v.motion(rest, n, count)
		if !done {
			return false
		}
		if !ok {
			return true
		}
		if (rest[0] == "w" || rest[0] == "W") && target > lineEnd(t, v.Caret) {
			// A word motion past the line stops at its end, as d on a
			// line's last word leaves the line's newline.
			target = lineEnd(t, v.Caret)
		}
		from, to = min(v.Caret, target), max(v.Caret, target)
		// An inclusive motion takes the character it ends on, but no
		// newline, as $ on an empty line.
		if inclusive && to < lineEnd(t, to) {
			to = nextChar(t, to)
		}
		if linewise {
			from, to, lines = lineStart(t, from), lineEnd(t, to), true
		}
	}
	return v.apply(toks, op, from, to, lines)
}

// apply runs an operator over bytes [from, to), or the whole lines they
// are in when lines is set.
func (v *Vim) apply(toks []string, op string, from, to int, lines bool) bool {
	if op == "y" {
		v.yank(from, to, lines)
		v.Caret = v.clampNormal(from)
		return true
	}
	v.startChange(toks)
	switch op {
	case ">", "<":
		var starts []int
		for l := lineStart(v.Text, from); l <= to && l <= len(v.Text); {
			starts = append(starts, l)
			end := lineEnd(v.Text, l)
			if end >= len(v.Text) {
				break
			}
			l = end + 1
		}
		// From the last line up, so that each start holds.
		for _, l := range slices.Backward(starts) {
			if op == ">" {
				if lineEnd(v.Text, l) > l {
					v.Text = v.Text[:l] + vimIndent + v.Text[l:]
				}
				continue
			}
			cut := 0
			for cut < len(vimIndent) && l+cut < len(v.Text) && v.Text[l+cut] == ' ' {
				cut++
			}
			if cut == 0 && l < len(v.Text) && v.Text[l] == '\t' {
				cut = 1
			}
			v.Text = v.Text[:l] + v.Text[l+cut:]
		}
		// The first line starts where it did; from may not be in it now.
		v.Caret = firstNonBlank(v.Text, starts[0])
	case "d":
		if !lines {
			v.cut(from, to, false)
			v.Caret = v.clampNormal(from)
			break
		}
		v.yank(from, to, true)
		// The lines' own newline goes with them; the last line's, the
		// one before it.
		if to < len(v.Text) {
			to++
		} else if from > 0 {
			from--
		}
		v.Text = v.Text[:from] + v.Text[to:]
		v.Caret = firstNonBlank(v.Text, min(from, len(v.Text)))
	case "c":
		if lines {
			v.yank(from, to, true)
			from = firstNonBlank(v.Text, from)
			v.Text = v.Text[:from] + v.Text[to:]
		} else {
			v.cut(from, to, false)
		}
		v.Caret = from
		v.Mode = VimInsert
		return true
	}
	v.endChange()
	return true
}

// vimIndent is what > adds before a line, and < takes off.
const vimIndent = "  "

// visual runs a key of visual mode: a motion moves the caret, an operator
// acts on the selection.
func (v *Vim) visual(rest []string, n, count int) bool {
	k := rest[0]
	from, to := v.Selection()
	lines := v.Mode == VimVisualLine
	switch k {
	case "<Esc>", "<C-[>":
		v.Mode = VimNormal
		return true
	case "v", "V":
		mode := visualModes[k]
		if v.Mode == mode {
			v.Mode = VimNormal
		} else {
			v.Mode = mode
		}
		return true
	case "o":
		v.Anchor, v.Caret = v.Caret, v.Anchor
		return true
	case "d", "x", "c", "s", "y", ">", "<", "~", "J":
		v.Mode = VimNormal
		switch k {
		case "~", "J":
			v.snapshot()
			if k == "~" {
				v.Text = v.Text[:from] + toggleCase(v.Text[from:to]) + v.Text[to:]
				v.Caret = from
			} else {
				v.Caret = from
				for range max(strings.Count(v.Text[from:to], "\n"), 1) {
					v.join()
				}
			}
			return true
		case "x", "s":
			k = map[string]string{"x": "d", "s": "c"}[k]
		}
		if lines && to > from && v.Text[to-1] == '\n' {
			to--
		}
		// A visual change is not one '.' repeats: the last stays.
		last := v.last
		v.apply([]string{k}, k, from, to, lines)
		v.last, v.change = last, nil
		return true
	}
	target, _, _, ok, done := v.motion(rest, n, count)
	if ok {
		v.Caret = v.clampNormal(target)
	}
	return done
}

// motion reads a motion: where it goes, whether it takes the character
// it ends on, whether it goes by lines; ok is false for one going
// nowhere, done false for one not typed whole yet.
func (v *Vim) motion(toks []string, n, count int) (to int, inclusive, linewise, ok, done bool) {
	t, c := v.Text, v.Caret
	k := toks[0]
	keepWant := false
	defer func() {
		if ok && !keepWant {
			v.want = -1
		}
	}()
	switch k {
	case "h", "<Left>", "<BS>":
		return back(t, c, n, lineStart(t, c)), false, false, true, true
	case "l", "<Right>", " ":
		// Onto the line's last character from past it, too.
		last := lastChar(t, c)
		return min(forward(t, c, n, last), last), false, false, true, true
	case "j", "k", "<Down>", "<Up>", "<C-d>", "<C-u>", "<CR>", "+", "-":
		step := n
		if k == "<C-d>" || k == "<C-u>" {
			half := v.halfPage
			if half <= 0 {
				half = 15
			}
			step = min(half*n, maxCount)
		}
		if k == "k" || k == "<Up>" || k == "<C-u>" || k == "-" {
			step = -step
		}
		line := lineAt(t, c, step)
		if line == lineStart(t, c) {
			// No line there: the motion fails, as dj on the last line.
			return 0, false, false, false, true
		}
		if k == "<CR>" || k == "+" || k == "-" {
			return firstNonBlank(t, line), false, true, true, true
		}
		if v.want < 0 {
			v.want = utf8.RuneCountInString(t[lineStart(t, c):c])
		}
		keepWant = true
		return forward(t, line, v.want, lastChar(t, line)), false, true, true, true
	case "w", "W", "b", "B", "e", "E":
		for range n {
			c = wordMotion(t, c, k)
		}
		return c, k == "e" || k == "E", false, true, true
	case "0", "<Home>":
		return lineStart(t, c), false, false, true, true
	case "^":
		return firstNonBlank(t, c), false, false, true, true
	case "$", "<End>":
		return lastChar(t, lineAt(t, c, n-1)), true, false, true, true
	case "G":
		line := len(t)
		if count > 0 {
			line = lineAt(t, 0, count-1)
		}
		return firstNonBlank(t, lineStart(t, line)), false, true, true, true
	case "g":
		if len(toks) < 2 {
			return 0, false, false, false, false
		}
		if toks[1] != "g" {
			return 0, false, false, false, true
		}
		return firstNonBlank(t, lineAt(t, 0, max(count, 1)-1)), false, true, true, true
	case "f", "F", "t", "T":
		if len(toks) < 2 {
			return 0, false, false, false, false
		}
		if utf8.RuneCountInString(toks[1]) != 1 {
			return 0, false, false, false, true // as Esc, which cancels
		}
		ch, _ := utf8.DecodeRuneInString(toks[1])
		v.find = [2]rune{rune(k[0]), ch}
		to, ok := findChar(t, c, v.find, n)
		return to, ok && (k == "f" || k == "t"), false, ok, true
	case ";", ",":
		if v.find[0] == 0 {
			return 0, false, false, false, true
		}
		find := v.find
		if k == "," {
			find[0] = map[rune]rune{'f': 'F', 'F': 'f', 't': 'T', 'T': 't'}[find[0]]
		}
		to, ok := findChar(t, c, find, n)
		return to, ok && (find[0] == 'f' || find[0] == 't'), false, ok, true
	case "%":
		to, ok := matchPair(t, c)
		return to, true, false, ok, true
	case "{", "}":
		for range n {
			c = paragraph(t, c, k == "}")
		}
		return c, false, false, true, true
	}
	return 0, false, false, false, true
}

// clampNormal keeps the caret on a character of its line, as normal mode
// does: not past the line's last.
func (v *Vim) clampNormal(c int) int { return v.clampNormalIn(v.Text, c) }

func (v *Vim) clampNormalIn(t string, c int) int {
	c = max(0, min(c, len(t)))
	for c > 0 && c < len(t) && !utf8.RuneStart(t[c]) {
		c--
	}
	if end := lineEnd(t, c); c >= end && end > lineStart(t, c) {
		return prevChar(t, end)
	}
	return c
}

// cut takes bytes [from, to) out into the register.
func (v *Vim) cut(from, to int, lines bool) {
	if from >= to {
		return
	}
	v.yank(from, to, lines)
	v.Text = v.Text[:from] + v.Text[to:]
}

func (v *Vim) yank(from, to int, lines bool) {
	s := v.Text[from:to]
	if lines && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	v.lines, v.yanked = lines, s
	if v.WriteClipboard != nil {
		v.WriteClipboard(s)
	}
}

const maxVimPutBytes = 16 << 20

// put puts the register after the caret, or before it, n times: lines go
// below or above the caret's line.
func (v *Vim) put(toks []string, before bool, n int) {
	if v.ReadClipboard == nil {
		return
	}
	clip := strings.ReplaceAll(strings.ReplaceAll(v.ReadClipboard(), "\r\n", "\n"), "\r", "\n")
	if len(clip) == 0 {
		return
	}
	if n > 1 && n > maxVimPutBytes/len(clip) {
		v.Message = "Paste too large"
		return
	}
	v.startChange(toks)
	defer v.endChange()
	s := strings.Repeat(clip, n)
	// Lines only as Vim yanked them: the clipboard may hold another's
	// text since.
	lines := v.lines && clip == v.yanked
	switch {
	case lines && before:
		v.Caret = lineStart(v.Text, v.Caret)
	case lines:
		end := lineEnd(v.Text, v.Caret)
		if end == len(v.Text) {
			v.Caret = end
			v.insert("\n" + strings.TrimSuffix(s, "\n"))
			v.Caret = firstNonBlank(v.Text, end+1)
			return
		}
		v.Caret = end + 1
	default:
		if !before && v.Caret < lineEnd(v.Text, v.Caret) {
			v.Caret = nextChar(v.Text, v.Caret)
		}
		v.insert(s)
		v.Caret = v.clampNormal(prevChar(v.Text, v.Caret))
		return
	}
	at := v.Caret
	v.insert(s)
	v.Caret = firstNonBlank(v.Text, at)
}

// join joins the caret's line and the next with one space.
func (v *Vim) join() {
	end := lineEnd(v.Text, v.Caret)
	if end >= len(v.Text) {
		return
	}
	next := end + 1
	for next < len(v.Text) && (v.Text[next] == ' ' || v.Text[next] == '\t') {
		next++
	}
	sep := " "
	if end == lineStart(v.Text, end) || next < len(v.Text) && v.Text[next] == ')' {
		sep = ""
	}
	v.Text = v.Text[:end] + sep + v.Text[next:]
	v.Caret = end
}
