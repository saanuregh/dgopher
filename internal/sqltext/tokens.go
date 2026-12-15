package sqltext

import (
	"slices"
	"strings"
)

func setOf(words string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(words) {
		out[w] = true
	}
	return out
}

func hasWord(toks []Token, w string) bool {
	for _, t := range toks {
		if word(t) == w {
			return true
		}
	}
	return false
}

// ends reports whether toks[i] is one of words, and no name after a '.',
// as NEW.create is.
func ends(toks []Token, i int, words ...string) bool {
	return (i == 0 || !isPunct(toks[i-1], ".")) && slices.Contains(words, word(toks[i]))
}

// depths returns each token's paren depth relative to the first token.
func depths(toks []Token) []int {
	out := make([]int, len(toks))
	depth := 0
	for i, t := range toks {
		if t.Kind == Punct && t.Text == ")" {
			depth--
		}
		out[i] = depth
		if t.Kind == Punct && t.Text == "(" {
			depth++
		}
	}
	return out
}

func isPunct(t Token, s string) bool { return t.Kind == Punct && t.Text == s }

// skipParens returns the index just past the parenthesis group opening at
// i, or len(toks) if none closes it.
func skipParens(toks []Token, i int) int {
	if end := MatchingParen(toks, i); end >= 0 {
		return end + 1
	}
	return len(toks)
}

// Significant reports whether t is code: neither whitespace nor a comment.
func (t Token) Significant() bool { return t.Kind != Whitespace && t.Kind != Comment }

// Words returns src's code tokens up to the limit-th, all of them when
// limit is 0, as TokenizeFirst reads them: keywords and names upper-cased,
// any other token as its text.
func Words(src string, d Dialect, limit int) []string {
	var words []string
	for _, t := range TokenizeFirst(src, d, limit) {
		if !t.Significant() {
			continue
		}
		if w := word(t); w != "" {
			words = append(words, w)
		} else {
			words = append(words, t.Text)
		}
	}
	return words
}

// word returns the upper-case text of a keyword or identifier token, else "".
func word(t Token) string {
	if t.Kind == Keyword || t.Kind == Identifier {
		return strings.ToUpper(t.Text)
	}
	return ""
}

func isOperator(t Token, s string) bool { return t.Kind == Operator && t.Text == s }

// closes reports whether the first token's parenthesis closes at the
// last token.
func closes(toks []Token) bool {
	return len(toks) >= 2 && isPunct(toks[0], "(") && MatchingParen(toks, 0) == len(toks)-1
}

// splitTopLevel splits toks, whose depths are dep, at the tokens outside
// parentheses isSep reports as separators, dropping those. isSep is called
// in order, once for each index at depth 0. An empty part, as between two
// separators, is kept, so n separators always make n+1 parts.
func splitTopLevel(toks []Token, dep []int, isSep func(i int) bool) [][]Token {
	var out [][]Token
	start := 0
	for i := range toks {
		if dep[i] == 0 && isSep(i) {
			out = append(out, toks[start:i])
			start = i + 1
		}
	}
	return append(out, toks[start:])
}

// splitAt splits tokens at their top-level commas, returning each
// non-empty part's [start, end) as indexes offset by base.
func splitAt(toks []Token, depth []int, base int) [][2]int {
	var out [][2]int
	start := base
	for _, part := range splitTopLevel(toks, depth, func(i int) bool { return isPunct(toks[i], ",") }) {
		if len(part) > 0 {
			out = append(out, [2]int{start, start + len(part)})
		}
		start += len(part) + 1
	}
	return out
}

// nextSignificant returns the index and upper-cased text of the first
// significant token after toks[idx], or -1 and "".
func nextSignificant(toks []Token, idx int) (int, string) {
	for j := idx + 1; j < len(toks); j++ {
		if toks[j].Significant() {
			return j, strings.ToUpper(toks[j].Text)
		}
	}
	return -1, ""
}

func isWord(t Token, w string) bool {
	return (t.Kind == Keyword || t.Kind == Identifier) && strings.EqualFold(t.Text, w)
}

// topLevelIndex returns the index of the first w outside parentheses in
// toks, or -1.
func topLevelIndex(toks []Token, w string) int {
	return topLevelIndexAt(toks, depths(toks), w)
}

// topLevelIndexAt is topLevelIndex with dep, the depths of toks.
func topLevelIndexAt(toks []Token, dep []int, w string) int {
	for i, t := range toks {
		if dep[i] <= 0 && word(t) == w {
			return i
		}
	}
	return -1
}

// unwrapParens returns toks without the parentheses around all of them.
func unwrapParens(toks []Token) []Token {
	k := 0
	for len(toks)-2*k >= 2 && isPunct(toks[k], "(") && isPunct(toks[len(toks)-1-k], ")") {
		k++
	}
	if k == 0 {
		return toks
	}
	depth, minDepth := k, k
	for i := k; i < len(toks)-k; i++ {
		if isPunct(toks[i], "(") {
			depth++
		} else if isPunct(toks[i], ")") {
			depth--
			if depth < minDepth {
				minDepth = depth
				if minDepth <= 0 {
					return toks
				}
			}
		}
	}
	if depth != k || minDepth <= 0 {
		return toks
	}
	return toks[minDepth : len(toks)-minDepth]
}

// MatchingParen is the index of the ")" closing the "(" at open, or -1 if
// none closes it.
func MatchingParen(toks []Token, open int) int {
	depth := 0
	for i := open; i < len(toks); i++ {
		if isPunct(toks[i], "(") {
			depth++
		} else if isPunct(toks[i], ")") {
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}
