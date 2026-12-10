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

// skipParens returns the index just past the parenthesis group opening at i.
func skipParens(toks []Token, i int) int {
	depth := 0
	for ; i < len(toks); i++ {
		if isPunct(toks[i], "(") {
			depth++
		} else if isPunct(toks[i], ")") {
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(toks)
}

func significant(t Token) bool { return t.Kind != Whitespace && t.Kind != Comment }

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
	dep := depths(toks)
	for i := 1; i < len(toks)-1; i++ {
		if dep[i] == 0 {
			return false
		}
	}
	return true
}

// splitAt splits tokens at their top-level commas, returning each part's
// [start, end) as indexes offset by base.
func splitAt(toks []Token, depth []int, base int) [][2]int {
	var out [][2]int
	start := 0
	for k := 0; k <= len(toks); k++ {
		if k == len(toks) || depth[k] == 0 && isPunct(toks[k], ",") {
			if k > start {
				out = append(out, [2]int{base + start, base + k})
			}
			start = k + 1
		}
	}
	return out
}

// nextSignificant returns the index and upper-cased text of the first
// significant token after toks[idx], or -1 and "".
func nextSignificant(toks []Token, idx int) (int, string) {
	for j := idx + 1; j < len(toks); j++ {
		if significant(toks[j]) {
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
	dep := depths(toks)
	for i, t := range toks {
		if dep[i] <= 0 && word(t) == w {
			return i
		}
	}
	return -1
}

// unwrapParens returns toks without the parentheses around all of them.
func unwrapParens(toks []Token) []Token {
	for len(toks) >= 2 && isPunct(toks[0], "(") && isPunct(toks[len(toks)-1], ")") && closes(toks) {
		toks = toks[1 : len(toks)-1]
	}
	return toks
}

// MatchingParen is the index of the ")" closing the "(" at open, or -1 if
// none closes it.
func MatchingParen(toks []Token, open int) int {
	depth := 0
	for i := open; i < len(toks); i++ {
		switch toks[i].Text {
		case "(":
			depth++
		case ")":
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}
