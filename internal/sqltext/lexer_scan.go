package sqltext

import (
	"strings"
)

// The token scanners below each read the token starting at s[i] for
// tokenizeUpTo, returning where it ends, its kind, and false when it is
// none of theirs. tokenizeUpTo tries them in order and each tries its
// cases in order, which decides what an ambiguous start is: an Oracle
// q'…' string before a plain string, T-SQL's [name] before SQLite's, a
// number before an N'…' string or a name.

// byteAt returns s[i], or 0 past the end of s.
func byteAt(s string, i int) byte {
	if i < len(s) {
		return s[i]
	}
	return 0
}

// scanSpaceOrComment reads whitespace, a line comment or a block comment.
func scanSpaceOrComment(s string, i int, d Dialect) (end int, kind Kind, ok bool) {
	n := len(s)
	switch {
	case spaceWidth(s, i, d) > 0:
		for i < n {
			w := spaceWidth(s, i, d)
			if w == 0 {
				break
			}
			i += w
		}
		return i, Whitespace, true
	case startsLineComment(s, i, d):
		// Postgres also ends a line comment at a lone carriage return,
		// and T-SQL is read so: more code, never less, than the server
		// may run.
		for i < n && s[i] != '\n' && (d != Postgres && d != TSQL || s[i] != '\r') {
			i++
		}
		return i, Comment, true
	case s[i] == '/' && byteAt(s, i+1) == '*':
		return scanBlockComment(s, i, d == Postgres || d == ClickHouse || d == TSQL), Comment, true
	}
	return i, Unknown, false
}

// mayStartQuoted reports whether a string or quoted name of d may start
// with the byte c, as scanQuotedToken reads them.
func mayStartQuoted(c byte, d Dialect) bool {
	switch c {
	case '\'', '"', '`', '[', 'E', 'e', 'U', 'u':
		return true
	case 'n', 'N', 'q', 'Q':
		return d == Oracle
	}
	return false
}

// scanQuotedToken reads a string or a quoted name, as d and q quote them,
// but those after a prefix letter of stringPrefix.
func scanQuotedToken(s string, i int, d Dialect, q quoting) (end int, kind Kind, ok bool) {
	c := s[i]
	switch {
	case d == Oracle && oracleQuoteEnd(s, i) > 0:
		return oracleQuoteEnd(s, i), String, true
	case c == '\'':
		return scanQuoted(s, i+1, '\'', q.backslashes), String, true
	case (c == 'E' || c == 'e') && d == Postgres && byteAt(s, i+1) == '\'':
		return scanQuoted(s, i+2, '\'', true), String, true
	case (c == 'U' || c == 'u') && d == Postgres && byteAt(s, i+1) == '&' && (byteAt(s, i+2) == '\'' || byteAt(s, i+2) == '"'):
		quote := s[i+2]
		if quote == '"' {
			return scanQuoted(s, i+3, quote, false), QuotedIdent, true
		}
		return scanQuoted(s, i+3, quote, false), String, true
	case c == '"' && d == Oracle:
		// Oracle names have no escape: the first '"' ends one.
		if end := strings.IndexByte(s[i+1:], '"'); end >= 0 {
			return i + end + 2, QuotedIdent, true
		}
		return len(s), QuotedIdent, true
	case c == '"':
		switch {
		case d == MySQL && q.ansiQuotes:
			return scanQuoted(s, i+1, '"', false), QuotedIdent, true
		case d == MySQL:
			return scanQuoted(s, i+1, '"', q.backslashes), String, true
		}
		return scanQuoted(s, i+1, '"', d == ClickHouse), QuotedIdent, true
	case c == '`' && (d == MySQL || d == ClickHouse || d == SQLite):
		return scanQuoted(s, i+1, '`', d == ClickHouse), QuotedIdent, true
	case c == '[' && d == TSQL:
		return scanQuoted(s, i+1, ']', false), QuotedIdent, true
	case c == '[' && d == SQLite:
		for i++; i < len(s) && s[i] != ']'; i++ {
		}
		if i < len(s) {
			i++
		}
		return i, QuotedIdent, true
	}
	return i, Unknown, false
}

// scanSigil reads a token led by a sigil: T-SQL's variables, temporary
// tables, money and $names, the '$' of ClickHouse and PostgreSQL, and the
// parameters and variables led by '?', ':' and MySQL's '@'.
func scanSigil(s string, i int, d Dialect) (end int, kind Kind, ok bool) {
	n := len(s)
	c := s[i]
	switch {
	case d == TSQL && c == '@' && i+1 < n && isIdentPart(s[i+1], d):
		// A variable, @name, or a system function, @@name: no app parameter.
		for i++; i < n && identPartAt(s, i, d); i++ {
		}
		return i, Param, true
	case d == TSQL && c == '#' && i+1 < n && isIdentPart(s[i+1], d):
		// A temporary table, #name or ##name.
		for i++; i < n && identPartAt(s, i, d); i++ {
		}
		return i, Identifier, true
	case d == TSQL && c == '$' && (isDigit(byteAt(s, i+1)) || byteAt(s, i+1) == '.' && isDigit(byteAt(s, i+2))):
		// A money literal, as $12.50.
		return scanNumber(s, i+1, d), Number, true
	case d == TSQL && c == '$' && isIdentStart(byteAt(s, i+1)):
		// $action, $IDENTITY, $PARTITION and the like.
		for i++; i < n && identPartAt(s, i, d); i++ {
		}
		return i, Identifier, true
	case c == '$' && d == ClickHouse:
		if end, ok := scanDollarQuote(s, i); ok {
			return end, String, true
		}
		return i + 1, Unknown, true
	case c == '$' && d == Postgres:
		if isDigit(byteAt(s, i+1)) {
			i++
			for i < n && isDigit(s[i]) {
				i++
			}
			return i, Param, true
		}
		if end, ok := scanDollarQuote(s, i); ok {
			return end, String, true
		}
		return i + 1, Unknown, true
	case c == '?' && d != Postgres:
		return i + 1, Param, true
	case d == Oracle && c == ':' && isDigit(byteAt(s, i+1)):
		// A bind variable by position, :1.
		for i++; i < n && isDigit(s[i]); i++ {
		}
		return i, Param, true
	case c == ':' && byteAt(s, i+1) != ':' && isIdentStart(byteAt(s, i+1)):
		i++
		for i < n && identPartAt(s, i, d) {
			i++
		}
		return i, Param, true
	case c == '@' && d == MySQL && (byteAt(s, i+1) == '@' || isIdentStart(byteAt(s, i+1))):
		i++
		if byteAt(s, i) == '@' {
			i++
		}
		for i < n && (identPartAt(s, i, d) || s[i] == '.') {
			i++
		}
		return i, Param, true
	}
	return i, Unknown, false
}

// scanNumberToken reads a number, with Oracle's BINARY_FLOAT and
// BINARY_DOUBLE suffix, or a ClickHouse name that starts with digits.
func scanNumberToken(s string, i int, d Dialect) (end int, kind Kind, ok bool) {
	n := len(s)
	if !isDigit(s[i]) && (s[i] != '.' || !isDigit(byteAt(s, i+1))) {
		return i, Unknown, false
	}
	i = scanNumber(s, i, d)
	// Oracle's 1.5f and 2d are BINARY_FLOAT and BINARY_DOUBLE
	// literals, whatever follows: "1from" is 1f and rom.
	if d == Oracle && i < n && strings.IndexByte("fFdD", s[i]) >= 0 {
		i++
	}
	// ClickHouse names may start with digits: "1abc" is one word.
	if d == ClickHouse && i < n && identPartAt(s, i, d) {
		for i < n && identPartAt(s, i, d) {
			i++
		}
		return i, Identifier, true
	}
	return i, Number, true
}

// scanWordOrSymbol reads what the scanners before it leave: a string
// after a prefix letter, Oracle's full-width punctuation, a name or
// keyword (upper is scratch space for isKeyword), punctuation, an
// operator, or one byte of Unknown.
func scanWordOrSymbol(s string, i int, d Dialect, q quoting, keywords map[string]bool, upper *[64]byte) (end int, kind Kind) {
	n := len(s)
	c := s[i]
	switch {
	case stringPrefix(c, d) && byteAt(s, i+1) == '\'':
		return scanQuoted(s, i+2, '\'', q.backslashes), String
	case d == Oracle && c >= 0x80 && oraclePunctuationWidth(s, i) > 0:
		return i + oraclePunctuationWidth(s, i), Operator
	case isIdentStart(c):
		start := i
		for i < n && identPartAt(s, i, d) {
			i++
		}
		if isKeyword(keywords, s[start:i], upper) {
			return i, Keyword
		}
		return i, Identifier
	case strings.IndexByte("(),;.[]{}", c) >= 0:
		return i + 1, Punct
	case strings.IndexByte("+-*/<>=!~|&%^#@:", c) >= 0 || c == '?':
		return scanOperator(s, i, d), Operator
	}
	return i + 1, Unknown
}
