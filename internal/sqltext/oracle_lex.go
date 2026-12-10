package sqltext

import (
	"strings"
	"unicode/utf8"
)

// What Oracle Database 23ai Free was found to do (task 9.1 of the
// more-engines plan; TestIntegrationLexingSpaces in internal/db is to
// check it on each run):
//
//   - its SQL parser reads NUL and the ideographic space U+3000 as spaces,
//     besides ASCII's, and its PL/SQL compiler none of them, which it
//     rejects;
//   - its SQL parser reads the full-width forms of oraclePunctuation as the
//     ASCII punctuation they stand for, so "IN (1）FOR UPDATE" locks rows,
//     but not in PL/SQL, and none as quotes or comments;
//   - block comments do not nest, a line comment ends only at a line feed,
//     and a quoted name ends at its next '"';
//   - one call runs one SQL statement, a trailing ';' allowed, or one
//     PL/SQL block; any text after either is an error (ORA-03405).

// oraclePunctuation are the full-width forms Oracle's SQL parser reads as
// the ASCII punctuation they stand for. A sweep of the Basic Multilingual
// Plane found no other character standing for punctuation.
const oraclePunctuation = "！＆（）＊＋，－．／：；＜＝＞＠［］＾｛｜｝"

// oraclePunctuationWidth returns the length in bytes of a character of
// oraclePunctuation at s[i], or 0.
func oraclePunctuationWidth(s string, i int) int {
	if s[i] != 0xEF { // the first byte of every U+FFxx
		return 0
	}
	r, size := utf8.DecodeRuneInString(s[i:])
	if strings.ContainsRune(oraclePunctuation, r) {
		return size
	}
	return 0
}

const oraclePunctuationReason = "it holds full-width punctuation outside quotes, which Oracle reads as ASCII punctuation, so the statement is not read as the server reads it"

// oraclePunctuationOutsideQuotes reports whether a token of stmt, outside
// strings, quoted names and comments, is one of oraclePunctuation.
func oraclePunctuationOutsideQuotes(stmt string, q quoting) bool {
	if !strings.Contains(stmt, "\xef\xbc") && !strings.Contains(stmt, "\xef\xbd") {
		return false
	}
	for _, t := range tokenizeQuoted(stmt, Oracle, q) {
		if t.Kind == Operator && oraclePunctuationWidth(t.Text, 0) > 0 {
			return true
		}
	}
	return false
}

// oracleQuoteEnd returns the end of the alternative-quoted string at s[i],
// [nNuU]q'X…X', or 0 when none starts there. X is any character but a
// space, tab, line feed or quote; [, {, ( and < are closed by ], }, ) and
// >; the first X' ends the string.
func oracleQuoteEnd(s string, i int) int {
	j := i
	if j < len(s) && strings.IndexByte("nNuU", s[j]) >= 0 {
		j++
	}
	if j+2 >= len(s) || s[j] != 'q' && s[j] != 'Q' || s[j+1] != '\'' {
		return 0
	}
	j += 2
	closer, size := oracleQuoteCloser(s[j:])
	if size == 0 {
		return 0
	}
	j += size
	if k := strings.Index(s[j:], closer+"'"); k >= 0 {
		return j + k + len(closer) + 1
	}
	return len(s)
}

// oracleQuoteCloser returns what closes an alternative-quoted string whose
// delimiter starts rest, and the delimiter's length, 0 for none allowed.
func oracleQuoteCloser(rest string) (string, int) {
	open, size := utf8.DecodeRuneInString(rest)
	switch open {
	case ' ', '\t', '\n', '\'':
		return "", 0
	case '[':
		return "]", 1
	case '{':
		return "}", 1
	case '(':
		return ")", 1
	case '<':
		return ">", 1
	}
	return rest[:size], size
}

// decodeOracleQuoted returns the text an Oracle string or quoted name
// stands for: q'X…X' without its delimiters, N'…' and U'…' as '…', and
// "…", which has no escape, without its quotes.
func decodeOracleQuoted(text string) string {
	if oracleQuoteEnd(text, 0) > 0 {
		j := strings.IndexByte(text, '\'') + 1
		closer, size := oracleQuoteCloser(text[j:])
		body := text[j+size:]
		if k := strings.Index(body, closer+"'"); k >= 0 {
			return body[:k]
		}
		return body
	}
	switch {
	case len(text) > 1 && strings.IndexByte("nNuU", text[0]) >= 0 && text[1] == '\'':
		return unquoteText(text[1:])
	case strings.HasPrefix(text, `"`):
		return strings.TrimSuffix(text[1:], `"`)
	case strings.HasPrefix(text, "'"):
		return unquoteText(text)
	}
	return text
}

// oracleUnitObjects are what CREATE makes that SQL*Plus reads as a PL/SQL
// unit, whose text holds ';' and ends at a "/" line, and
// oracleCreateModifiers the words that may come between.
var (
	oracleUnitObjects     = setOf("PROCEDURE FUNCTION PACKAGE TRIGGER TYPE LIBRARY JAVA")
	oracleCreateModifiers = setOf("OR REPLACE EDITIONABLE NONEDITIONABLE EDITIONING AND COMPILE RESOLVE NOFORCE FORCE")
)

// oracleUnitStart reports whether the statement whose first code token is
// toks[i] is a PL/SQL unit, as SQL*Plus reads it: an anonymous block,
// DECLARE, BEGIN or a <<label>>; CREATE of one of oracleUnitObjects or an
// MLE MODULE; or a query whose WITH declares PL/SQL (declaresPLSQL), as a
// subquery's may too.
func oracleUnitStart(toks []Token, i int) bool {
	var words []Token
	for k := i; k < len(toks) && len(words) < 10; k++ {
		if toks[k].Significant() {
			words = append(words, toks[k])
		}
	}
	first := words[0]
	switch {
	case first.Kind == Operator && first.Text == "<<", isWord(first, "BEGIN"), isWord(first, "DECLARE"):
		return true
	case isWord(first, "WITH"):
		return declaresPLSQL(words, 0)
	case isWord(first, "CREATE"):
		k := 1
		for k < len(words) && oracleCreateModifiers[word(words[k])] {
			k++
		}
		if k >= len(words) {
			return false
		}
		w := word(words[k])
		return oracleUnitObjects[w] || w == "MLE" && k+1 < len(words) && word(words[k+1]) == "MODULE"
	}
	return false
}

// declaresPLSQL reports whether the WITH at toks[i] declares a PL/SQL
// FUNCTION or PROCEDURE, whose body holds ';', rather than name a common
// table expression "function", as "WITH function AS (".
func declaresPLSQL(toks []Token, i int) bool {
	if !isWord(toks[i], "WITH") {
		return false
	}
	var next []Token
	for k := i + 1; k < len(toks) && len(next) < 2; k++ {
		if toks[k].Significant() {
			next = append(next, toks[k])
		}
	}
	return len(next) == 2 && (isWord(next[0], "FUNCTION") || isWord(next[0], "PROCEDURE")) &&
		!isWord(next[1], "AS") && !isPunct(next[1], "(")
}

// oracleStep follows an Oracle statement through the code token toks[i],
// its first when first: a PL/SQL unit, from its start or from a
// subquery's WITH that declares PL/SQL, which ';' does not end and whose
// blocks need no reading, as its separator line or the end of the text
// ends it; otherwise parentheses and CASE … END, which keep a blank line.
// Without bodies, no unit starts, so each ';' ends a statement.
func (st *blockState) oracleStep(toks []Token, i int, first, bodies bool) {
	t := toks[i]
	if bodies && (first && oracleUnitStart(toks, i) || !first && declaresPLSQL(toks, i)) {
		st.unit = true
	}
	switch {
	case st.unit:
	case isPunct(t, "("):
		st.parens++
	case isPunct(t, ")"):
		st.parens--
	case isWord(t, "CASE"):
		st.blocks = append(st.blocks, 'C')
	case isWord(t, "END") && len(st.blocks) > 0:
		st.blocks = st.blocks[:len(st.blocks)-1]
	}
}
