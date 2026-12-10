package sqltext

import (
	"strings"
)

// atLineStart reports whether only spaces and tabs precede s[at] on its line.
func atLineStart(s string, at int) bool {
	i := at - 1
	for i >= 0 && (s[i] == ' ' || s[i] == '\t' || s[i] == '\f' || s[i] == '\v') {
		i--
	}
	return i < 0 || s[i] == '\n' || s[i] == '\r'
}

// delimiterDirective reads a MySQL client "DELIMITER x" line starting at the
// word t: the rest of the line, trimmed, is the new delimiter. lineEnd is
// the start of the line break.
func delimiterDirective(s string, t Token) (delim string, lineEnd int, ok bool) {
	lineEnd = t.End
	for lineEnd < len(s) && s[lineEnd] != '\n' && s[lineEnd] != '\r' {
		lineEnd++
	}
	from, to := t.End, lineEnd
	for from < to && isSpace(s[from]) {
		from++
	}
	// The mysql client takes the first word: "DELIMITER // note" sets //.
	for to = from; to < lineEnd && !isSpace(s[to]); to++ {
	}
	if from == to {
		return "", 0, false
	}
	return s[from:to], lineEnd, true
}

// delimiterLine reads a MySQL "DELIMITER x" line starting at toks[i],
// whole on its own line, as a directive segment holding cur, the comments
// and whitespace before it, and the line's tokens. lineEnd is where the
// line ends, where the tokens after it resume.
func delimiterLine(s string, toks []Token, i int, cur []Token) (line segment, lineEnd int, ok bool) {
	t := toks[i]
	if !isWord(t, "DELIMITER") || !atLineStart(s, t.Start) {
		return segment{}, 0, false
	}
	delim, lineEnd, ok := delimiterDirective(s, t)
	if !ok || !lineEndsToken(toks[i:], lineEnd) {
		return segment{}, 0, false
	}
	lineToks := cur
	for _, lt := range toks[i:] {
		if lt.End > lineEnd {
			break
		}
		lineToks = append(lineToks, lt)
	}
	return segment{toks: lineToks, directive: true, bodyEnd: -1, delim: delim}, lineEnd, true
}

// delimitedSegment ends the statement cur at the custom delimiter found at
// offset at inside the token t: cur, the part of t before at, and the
// delimiter as its last token. end is where the delimiter ends.
func delimitedSegment(s string, cur []Token, t Token, at int, delimiter string) (seg segment, end int) {
	if at > t.Start {
		// Not lexed again: Format must write "END$$" back unchanged.
		cur = append(cur, Token{Kind: t.Kind, Start: t.Start, End: at, Text: s[t.Start:at]})
	}
	end = at + len(delimiter)
	cur = append(cur, Token{Kind: Punct, Start: at, End: end, Text: s[at:end]})
	return segment{toks: cur, delimited: true, bodyEnd: -1, delim: delimiter}, end
}

// lineEndsToken reports whether no string, comment or quoted name in toks
// runs past the line end p, so the DELIMITER line is whole on its own.
func lineEndsToken(toks []Token, p int) bool {
	for _, t := range toks {
		if t.End > p {
			return t.Start >= p || t.Kind == Whitespace
		}
	}
	return true
}

// findDelimiter returns the first offset inside toks[i] where delim starts
// and ends at a token boundary, or -1. It may start inside a word, as in
// "END$$". Strings, comments and quoted names never hold a delimiter.
func findDelimiter(s string, toks []Token, i int, delim string) int {
	t := toks[i]
	switch t.Kind {
	case String, Comment, QuotedIdent, Whitespace:
		return -1
	}
	for q := t.Start; q < t.End; q++ {
		end := q + len(delim)
		if end > len(s) || s[q:end] != delim {
			continue
		}
		if end == len(s) {
			return q
		}
		for k := i; k < len(toks) && toks[k].Start < end; k++ {
			if toks[k].End == end {
				return q
			}
		}
	}
	return -1
}

// tokenizeAt tokenizes s[from:to] with offsets into s.
func tokenizeAt(s string, from, to int, d Dialect, q quoting) []Token {
	toks := tokenizeQuoted(s[from:to], d, q)
	for i := range toks {
		toks[i].Start += from
		toks[i].End += from
	}
	return toks
}

// resumeAt returns the tokens of s from offset p to the end, reusing toks
// (which run to the end of s) when p is a token boundary or inside
// whitespace, and lexing again otherwise. It may overwrite one element of
// toks, which the caller no longer reads.
func resumeAt(s string, toks []Token, p int, d Dialect, q quoting) []Token {
	for k, t := range toks {
		if t.End <= p {
			continue
		}
		switch {
		case t.Start == p:
			return toks[k:]
		case t.Kind == Whitespace:
			toks[k] = Token{Kind: Whitespace, Start: p, End: t.End, Text: s[p:t.End]}
			return toks[k:]
		}
		break
	}
	if p >= len(s) {
		return nil
	}
	return tokenizeAt(s, p, len(s), d, q)
}

// executableComment reports whether a token is MySQL's /*! … */,
// MariaDB's /*M! … */ or TiDB's /*T! … */, which the server runs as the
// statement it holds, as mysqldump writes triggers and SET statements: a
// statement of such comments is not empty.
func executableComment(t Token, d Dialect) bool {
	return d == MySQL && t.Kind == Comment && (strings.HasPrefix(t.Text, "/*!") || strings.HasPrefix(t.Text, "/*M!") || strings.HasPrefix(t.Text, "/*T!"))
}
