package sqltext

import (
	"slices"
	"strings"
	"testing"
)

// codeTokens is src's tokens without whitespace and comments.
func codeTokens(src string) []Token {
	var out []Token
	for _, t := range Tokenize(src, Postgres) {
		if t.Significant() {
			out = append(out, t)
		}
	}
	return out
}

func TestSplitTopLevel(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src  string
		want []string // each part's token texts joined by spaces
	}{
		{"", []string{""}},
		{"a", []string{"a"}},
		{"a, b, c", []string{"a", "b", "c"}},
		{"f(a, b), c", []string{"f ( a , b )", "c"}},
		{"a,, b", []string{"a", "", "b"}},
		{", a,", []string{"", "a", ""}},
		{"(a, b)", []string{"( a , b )"}},
		{"a) , b", []string{"a ) , b"}}, // depths are relative: the comma is at -1
	} {
		toks := codeTokens(c.src)
		var got []string
		for _, part := range splitTopLevel(toks, depths(toks), func(i int) bool { return isPunct(toks[i], ",") }) {
			texts := make([]string, len(part))
			for k, tok := range part {
				texts[k] = tok.Text
			}
			got = append(got, strings.Join(texts, " "))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("splitTopLevel(%q) = %q, want %q", c.src, got, c.want)
		}
	}
}

// isSep is asked about each top-level token once, in order, so a separator
// rule can keep state, as splitTop's BETWEEN rule does.
func TestSplitTopLevelAsksInOrder(t *testing.T) {
	t.Parallel()
	toks := codeTokens("a (b) c")
	var asked []int
	splitTopLevel(toks, depths(toks), func(i int) bool {
		asked = append(asked, i)
		return false
	})
	if want := []int{0, 1, 3, 4}; !slices.Equal(asked, want) {
		t.Errorf("asked about %v, want %v", asked, want)
	}
}

func TestSplitAtDropsEmptyParts(t *testing.T) {
	t.Parallel()
	toks := codeTokens("a, , b c")
	got := splitAt(toks, depths(toks), 10)
	if want := [][2]int{{10, 11}, {13, 15}}; !slices.Equal(got, want) {
		t.Errorf("splitAt = %v, want %v", got, want)
	}
}

func TestMatchingParenAndSkipParens(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		src  string
		open int
		want int // MatchingParen's result
	}{
		{"( a )", 0, 2},
		{"( ( a ) b )", 0, 5},
		{"( ( a ) b )", 1, 3},
		{"f ( a ) , g ( b )", 1, 3},
		{"( a", 0, -1},
		{"( ( a )", 0, -1},
		{"a ) ( b )", 2, 4},
		{"a ) ( b )", 0, -1},
		{"( ')' )", 0, 2},
		{"( a -- )\n )", 0, 2},
		{"", 0, -1},
	} {
		toks := codeTokens(c.src)
		if got := MatchingParen(toks, c.open); got != c.want {
			t.Errorf("MatchingParen(%q, %d) = %d, want %d", c.src, c.open, got, c.want)
		}
		wantSkip := len(toks)
		if c.want >= 0 {
			wantSkip = c.want + 1
		}
		if got := skipParens(toks, c.open); got != wantSkip {
			t.Errorf("skipParens(%q, %d) = %d, want %d", c.src, c.open, got, wantSkip)
		}
	}
}

func TestUnwrapParens(t *testing.T) {
	t.Parallel()
	join := func(toks []Token) string {
		texts := make([]string, len(toks))
		for i, tok := range toks {
			texts[i] = tok.Text
		}
		return strings.Join(texts, " ")
	}
	for _, c := range []struct {
		src, want string
	}{
		{"a", "a"},
		{"(a)", "a"},
		{"(((a)))", "a"},
		{"(a) + (b)", "( a ) + ( b )"},
		{"((a) + (b))", "( a ) + ( b )"},
		{"(((a)) + (b))", "( ( a ) ) + ( b )"},
		{"((()))", ""},
		{"((a)", "( ( a )"},
		{"(a))", "( a ) )"},
		{"((a) + b))", "( ( a ) + b ) )"},
		{strings.Repeat("(", 5000) + "1 = 1" + strings.Repeat(")", 5000), "1 = 1"},
	} {
		got := join(unwrapParens(codeTokens(c.src)))
		if got != c.want {
			t.Errorf("unwrapParens(%q) = %q, want %q", c.src, got, c.want)
		}
	}
}
