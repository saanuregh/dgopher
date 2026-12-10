package editor

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// takeCount splits a command's count off, 0 for none.
func takeCount(toks []string) (int, []string) {
	n, i := 0, 0
	for ; i < len(toks); i++ {
		t := toks[i]
		if len(t) != 1 || t[0] < '0' || t[0] > '9' || t == "0" && i == 0 {
			break
		}
		n = min(n*10+int(t[0]-'0'), maxCount)
	}
	return n, toks[i:]
}

// maxCount is the largest count a command takes, a larger one meaning
// as much: no text needs more, and a command repeated past it would hold
// the window.
const maxCount = 10000

// nextChar is the start of the character after the one at c, or the
// text's end.
func nextChar(t string, c int) int {
	if c >= len(t) {
		return len(t)
	}
	_, n := utf8.DecodeRuneInString(t[c:])
	return c + n
}

// prevChar is the start of the character before c, or 0.
func prevChar(t string, c int) int {
	if c <= 0 {
		return 0
	}
	_, n := utf8.DecodeLastRuneInString(t[:c])
	return c - n
}

// runeAt is the character at c.
func runeAt(t string, c int) rune {
	r, _ := utf8.DecodeRuneInString(t[c:])
	return r
}

// forward is n characters after c, stopping at limit.
func forward(t string, c, n, limit int) int {
	for ; n > 0 && c < limit; n-- {
		c = nextChar(t, c)
	}
	return c
}

// forwardExactly is n characters after c, which fail to fit before
// limit.
func forwardExactly(t string, c, n, limit int) (int, bool) {
	for ; n > 0; n-- {
		if c >= limit {
			return c, false
		}
		c = nextChar(t, c)
	}
	return c, true
}

// back is n characters before c, stopping at limit.
func back(t string, c, n, limit int) int {
	for ; n > 0 && c > limit; n-- {
		c = prevChar(t, c)
	}
	return c
}

// lastChar is the start of the last character of the line holding c, or
// the line's start for an empty one.
func lastChar(t string, c int) int {
	return max(prevChar(t, lineEnd(t, c)), lineStart(t, c))
}

// lineStart is the start of the line holding byte c.
func lineStart(t string, c int) int {
	c = max(0, min(c, len(t)))
	if i := strings.LastIndexByte(t[:c], '\n'); i >= 0 {
		return i + 1
	}
	return 0
}

// lineEnd is the newline ending the line holding byte c, or the text's
// end.
func lineEnd(t string, c int) int {
	c = max(0, min(c, len(t)))
	if i := strings.IndexByte(t[c:], '\n'); i >= 0 {
		return c + i
	}
	return len(t)
}

// lineAt is the start of the line n lines below the one holding c, above
// for a negative n, within the text.
func lineAt(t string, c, n int) int {
	c = lineStart(t, c)
	for ; n > 0; n-- {
		end := lineEnd(t, c)
		if end >= len(t) {
			break
		}
		c = end + 1
	}
	for ; n < 0 && c > 0; n++ {
		c = lineStart(t, c-1)
	}
	return c
}

func firstNonBlank(t string, c int) int {
	c = lineStart(t, c)
	for c < len(t) && (t[c] == ' ' || t[c] == '\t') {
		c++
	}
	return c
}

func indentOf(t string, c int) string {
	start := lineStart(t, max(c, 0))
	return t[start:firstNonBlank(t, start)]
}

// class is a character's kind for word motions: 0 space, 1 a word's, 2
// other.
func class(r rune, big bool) int {
	switch {
	case unicode.IsSpace(r):
		return 0
	case big || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r):
		return 1
	}
	return 2
}

// wordMotion is where w, W, b, B, e or E go from c.
func wordMotion(t string, c int, k string) int {
	big := k == "W" || k == "B" || k == "E"
	at := func(i int) int { return class(runeAt(t, i), big) }
	switch k {
	case "w", "W":
		if c >= len(t) {
			return c
		}
		cl := at(c)
		for c < len(t) && at(c) == cl && cl != 0 {
			c = nextChar(t, c)
		}
		for c < len(t) && at(c) == 0 {
			if t[c] == '\n' && c+1 < len(t) && t[c+1] == '\n' {
				return c + 1 // an empty line is a word
			}
			c = nextChar(t, c)
		}
		return min(c, len(t))
	case "e", "E":
		if nextChar(t, c) >= len(t) {
			return c
		}
		c = nextChar(t, c)
		for nextChar(t, c) < len(t) && at(c) == 0 {
			c = nextChar(t, c)
		}
		cl := at(c)
		for next := nextChar(t, c); next < len(t) && at(next) == cl; next = nextChar(t, c) {
			c = next
		}
		return c
	}
	if c == 0 {
		return 0
	}
	c = prevChar(t, c)
	for c > 0 && at(c) == 0 {
		c = prevChar(t, c)
	}
	cl := at(c)
	for c > 0 && at(prevChar(t, c)) == cl {
		c = prevChar(t, c)
	}
	return c
}

// findChar is where f, F, t or T of a character goes, n times, within the
// line: on it, or for t and T next to it.
func findChar(t string, c int, find [2]rune, n int) (int, bool) {
	start, end := lineStart(t, c), lineEnd(t, c)
	kind, ch := find[0], find[1]
	at := c
	for range n {
		i := at
		for {
			if kind == 'f' || kind == 't' {
				if i = nextChar(t, i); i >= end {
					return 0, false
				}
			} else {
				if i <= start {
					return 0, false
				}
				i = prevChar(t, i)
			}
			if runeAt(t, i) == ch {
				break
			}
		}
		at = i
	}
	switch kind {
	case 't':
		at = prevChar(t, at)
	case 'T':
		at = nextChar(t, at)
	}
	return at, true
}

var pairs = map[byte]byte{'(': ')', '[': ']', '{': '}', ')': '(', ']': '[', '}': '{'}

// matchPair is the bracket matching the first one at or after c on its
// line, as %.
func matchPair(t string, c int) (int, bool) {
	end := lineEnd(t, c)
	for c < end && pairs[t[c]] == 0 {
		c++
	}
	if c >= end {
		return 0, false
	}
	open, close := t[c], pairs[t[c]]
	step := 1
	if strings.IndexByte(")]}", open) >= 0 {
		step = -1
	}
	depth := 0
	for i := c; i >= 0 && i < len(t); i += step {
		switch t[i] {
		case open:
			depth++
		case close:
			if depth--; depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

// paragraph is where } or { goes: past the paragraph the caret is in,
// or the one after the empty lines it is on, to the empty line after it,
// or before it.
func paragraph(t string, c int, down bool) int {
	empty := func(l int) bool { return lineEnd(t, l) == l }
	l := lineStart(t, c)
	if down {
		next := func(l int) int { return min(lineEnd(t, l)+1, len(t)) }
		for l < len(t) && empty(l) {
			l = next(l)
		}
		for l < len(t) && !empty(l) {
			l = next(l)
		}
		return l
	}
	prev := func(l int) int { return lineStart(t, l-1) }
	for l > 0 && empty(l) {
		l = prev(l)
	}
	for l > 0 && !empty(prev(l)) {
		l = prev(l)
	}
	if l > 0 {
		return prev(l)
	}
	return 0
}

// textObject is the bytes of iw, aw, i", a", i(, a( and the like around
// c.
func textObject(t string, c int, around bool, kind rune) (int, int, bool) {
	if c >= len(t) {
		return 0, 0, false
	}
	switch kind {
	case 'w', 'W':
		big := kind == 'W'
		cl := class(runeAt(t, c), big)
		from, to := c, c
		for from > 0 {
			p := prevChar(t, from)
			if t[p] == '\n' || class(runeAt(t, p), big) != cl {
				break
			}
			from = p
		}
		for to < len(t) && t[to] != '\n' && class(runeAt(t, to), big) == cl {
			to = nextChar(t, to)
		}
		if around {
			for to < len(t) && t[to] == ' ' {
				to++
			}
		}
		return from, to, true
	case '"', '\'', '`':
		start, end := lineStart(t, c), lineEnd(t, c)
		var quotes []int
		for i := start; i < end; i++ {
			if rune(t[i]) == kind {
				quotes = append(quotes, i)
			}
		}
		for i := 0; i+1 < len(quotes); i += 2 {
			if c <= quotes[i+1] {
				if around {
					return quotes[i], quotes[i+1] + 1, true
				}
				return quotes[i] + 1, quotes[i+1], true
			}
		}
		return 0, 0, false
	}
	open := map[rune]byte{'(': '(', ')': '(', 'b': '(', '[': '[', ']': '[', '{': '{', '}': '{', 'B': '{'}[kind]
	if open == 0 {
		return 0, 0, false
	}
	close := pairs[open]
	// The open bracket before c whose pair holds c: one closed between
	// them is skipped, but c's own.
	depth, from := 0, -1
	for i := c; i >= 0 && from < 0; i-- {
		switch {
		case t[i] == close && i != c:
			depth++
		case t[i] == open && depth == 0:
			from = i
		case t[i] == open:
			depth--
		}
	}
	if from < 0 {
		return 0, 0, false
	}
	to, ok := matchPair(t, from)
	if !ok {
		return 0, 0, false
	}
	if around {
		return from, to + 1, true
	}
	return from + 1, to, true
}

// toggleCase swaps the case of each character of s, which can change its
// length.
func toggleCase(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsUpper(r) {
			return unicode.ToLower(r)
		}
		return unicode.ToUpper(r)
	}, s)
}
