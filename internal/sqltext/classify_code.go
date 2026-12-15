package sqltext

import (
	"fmt"
	"strings"
)

// maxCodeDepth caps how many levels of code quoted inside code are read: a
// DO block that EXECUTEs a string is two levels down. Deeper code counts as
// dangerous, unread.
const maxCodeDepth = 8

// maxClassifyDepth caps structural nesting across recursive classification
// calls (WITH, EXPLAIN, PREPARE, cursor/rule/block bodies, FORALL, etc.).
const maxClassifyDepth = 64

// reading follows Classify into code quoted as strings and nested
// statements: depth counts string-code levels (for maxCodeDepth and
// heldReason), nest counts structural recursion depth (for maxClassifyDepth),
// left bounds string-code bytes, tokens bounds total tokens inspected, and
// q is the quoting rule in effect.
type reading struct {
	depth  int
	nest   int
	left   *int
	tokens *int
	q      quoting
}

// newReading starts reading a statement of n bytes. Legitimate code reads
// each quoted body once, from the one word that runs it: at most n bytes a
// level and a byte more a body, under 12 n in all over maxCodeDepth levels.
// Reading more than 16 n + 1024 bytes counts as dangerous, unread.
func newReading(n int, q quoting) reading {
	left := 16*n + 1024
	tokens := max(16*n+4096, 65536)
	return reading{left: &left, tokens: &tokens, q: q}
}

func (r reading) deeper() reading { r.depth++; r.nest++; return r }

func (r reading) nested() reading { r.nest++; return r }

// firstVerb returns the leading word of toks after any opening parentheses.
func firstVerb(toks []Token) string {
	for _, t := range toks {
		if isPunct(t, "(") {
			continue
		}
		if w := word(t); w != "" {
			return w
		}
		return strings.ToUpper(t.Text)
	}
	return ""
}

// classifyOverLimit checks structural nesting depth and token budget,
// failing closed as a dangerous write when either is exceeded.
func classifyOverLimit(toks []Token, r reading) (Analysis, bool) {
	if r.nest > maxClassifyDepth {
		return Analysis{Class: Write, Verb: firstVerb(toks), Dangerous: true, Reason: "the statement nests too deep to check"}, true
	}
	if r.tokens != nil {
		if *r.tokens -= len(toks) + 1; *r.tokens < 0 {
			return Analysis{Class: Write, Verb: firstVerb(toks), Dangerous: true, Reason: "it holds too much code to check"}, true
		}
	}
	return Analysis{}, false
}

const routineHolds = "the routine's text holds a statement that is dangerous on its own: "

// dangerInside finds a dangerous statement among stmts but the first: each
// one, and within each, what follows a word that opens a block. A MERGE's
// THEN and an ON CONFLICT's DO open its own actions, not statements.
func dangerInside(stmts [][]Token, d Dialect, r reading) (Analysis, bool) {
	for i, code := range stmts {
		merge, conflict := false, false
		for j := range code {
			starts := j == 0
			if j > 0 {
				switch word(code[j-1]) {
				case "BEGIN", "ATOMIC", "ELSE", "LOOP":
					starts = true
				case "THEN":
					starts = !merge
				case "DO":
					starts = !conflict
				}
			}
			switch w := word(code[j]); {
			case w == "CONFLICT" && j > 0 && word(code[j-1]) == "ON":
				conflict = true
			case w == "MERGE" && (starts || j > 0 && isPunct(code[j-1], ")")): // ")" ends a WITH
				merge = true
			}
			if !starts || i == 0 && j == 0 {
				continue
			}
			if inner := classifyTokens(code[j:], d, r.nested()); inner.Dangerous {
				return inner, true
			}
		}
	}
	return Analysis{}, false
}

// codeDanger finds a dangerous statement in code quoted as a string, as a
// DO block's body: each statement, what follows a word that opens a block,
// and the strings EXECUTE runs.
func codeDanger(code string, d Dialect, r reading) (Analysis, bool) {
	if a, over := codeOverLimit(code, r); over {
		return a, true
	}
	stmts := statementsCode(splitSegmentsWithoutBodies(code, d, r.q, SplitOptions{Mode: SemicolonOnly}))
	if len(stmts) == 0 {
		return Analysis{}, false
	}
	if a := classifyTokens(stmts[0], d, r.nested()); a.Dangerous {
		return a, true
	}
	if a, ok := dangerInside(stmts, d, r); ok {
		return a, true
	}
	for _, toks := range stmts {
		for j, t := range toks {
			if word(t) != "EXECUTE" || j+1 == len(toks) || toks[j+1].Kind != String {
				continue
			}
			if hasWord(toks, "UESCAPE") {
				return Analysis{Class: Write, Dangerous: true, Reason: uescapeReason}, true
			}
			if a, ok := codeDanger(executedText(toks[j+1:], d, r.q), d, r.deeper()); ok {
				return a, true
			}
		}
	}
	return Analysis{}, false
}

// codeOverLimit counts code quoted as a string against r's limits, and
// reports it dangerous, unread, past them.
func codeOverLimit(code string, r reading) (Analysis, bool) {
	if r.depth > maxCodeDepth {
		return Analysis{Class: Write, Dangerous: true, Reason: fmt.Sprintf("it quotes code more than %d levels deep, too deep to check", maxCodeDepth)}, true
	}
	if *r.left -= len(code) + 1; *r.left < 0 {
		return Analysis{Class: Write, Dangerous: true, Reason: "it holds too much code to check"}, true
	}
	return Analysis{}, false
}

const uescapeReason = "it is written with a UESCAPE, whose escapes are not decoded"

// executedText returns the text a PL/pgSQL EXECUTE runs, from toks, which
// start with a string, up to its INTO, USING or LOOP: the strings joined
// with ||, any other operand standing as a name.
func executedText(toks []Token, d Dialect, q quoting) string {
	dep := depths(toks)
	for i, t := range toks {
		if w := word(t); dep[i] == 0 && (w == "INTO" || w == "USING" || w == "LOOP") {
			toks = toks[:i]
			break
		}
	}
	return joinedStringOperands(toks, "||", func(t Token) (string, bool) {
		if t.Kind != String {
			return "", false
		}
		return codeText(t, d, q), true
	})
}

// joinedStringOperands joins the operands of op outside parentheses in
// toks: an operand that is one token decode reads as a string stands as
// the text it returns, any other as " x ", a name.
func joinedStringOperands(toks []Token, op string, decode func(Token) (string, bool)) string {
	var b strings.Builder
	for _, operand := range splitTopLevel(toks, depths(toks), func(i int) bool { return isOperator(toks[i], op) }) {
		text, ok := "", false
		if len(operand) == 1 {
			text, ok = decode(operand[0])
		}
		if !ok {
			text = " x "
		}
		b.WriteString(text)
	}
	return b.String()
}

// doDanger finds a dangerous statement in a PostgreSQL DO block's code,
// toks after DO: "DO [LANGUAGE lang] code [LANGUAGE lang]". Code in a
// language other than SQL or PL/pgSQL is not read.
func doDanger(toks []Token, d Dialect, r reading) (Analysis, bool) {
	i := 0
	if i+1 < len(toks) && word(toks[i]) == "LANGUAGE" {
		if !sqlLanguage(toks[i+1], d, r.q) {
			return Analysis{}, false
		}
		i += 2
	}
	if i >= len(toks) || toks[i].Kind != String {
		return Analysis{}, false
	}
	if i+2 < len(toks) && word(toks[i+1]) == "LANGUAGE" && !sqlLanguage(toks[i+2], d, r.q) {
		return Analysis{}, false
	}
	return bodyDanger(toks, i, d, r)
}

// routineDanger finds a dangerous statement in the body a PostgreSQL
// CREATE FUNCTION or PROCEDURE quotes as a string after AS, among the
// routine's own clauses: up to a word that opens a block, or another
// CREATE. Code in a language other than SQL or PL/pgSQL is not read.
func routineDanger(toks []Token, d Dialect, r reading) (Analysis, bool) {
	dep := depths(toks)
	body := -1
	for i := 1; i < len(toks); i++ {
		t := toks[i]
		if dep[i] != 0 {
			continue // an argument's default, a returned table's columns
		}
		if ends(toks, i, "BEGIN", "ATOMIC", "THEN", "ELSE", "LOOP", "DO", "CREATE") {
			break
		}
		switch {
		case word(t) == "LANGUAGE" && i+1 < len(toks) && !sqlLanguage(toks[i+1], d, r.q):
			return Analysis{}, false
		case body < 0 && t.Kind == String && word(toks[i-1]) == "AS":
			body = i
		}
	}
	if body < 0 {
		return Analysis{}, false
	}
	return bodyDanger(toks, body, d, r)
}

// bodyDanger reads the code the string toks[i] quotes, which a UESCAPE
// after it makes unknown.
//
// Code quoted as a string is read from the one word that runs it, where
// the grammar puts it, never from a word further back: each word that
// could start a statement is classified, and code read from each would be
// read again at every level.
func bodyDanger(toks []Token, i int, d Dialect, r reading) (Analysis, bool) {
	if i+1 < len(toks) && word(toks[i+1]) == "UESCAPE" {
		return Analysis{Class: Write, Dangerous: true, Reason: uescapeReason}, true
	}
	return codeDanger(codeText(toks[i], d, r.q), d, r.deeper())
}

// sqlLanguage reports whether a LANGUAGE's name is SQL or PL/pgSQL, whose
// code reads as SQL.
func sqlLanguage(t Token, d Dialect, q quoting) bool {
	name := t.Text
	switch t.Kind {
	case String:
		name = codeText(t, d, q)
	case QuotedIdent:
		name = DecodeQuoted(t.Text, d)
	}
	name = strings.ToLower(name)
	return name == "sql" || name == "plpgsql"
}

// codeText returns the text a string token quotes, to be read as code: a
// dollar quote without its tags, a string whose backslashes q reads as
// escapes with them decoded, others as DecodeQuoted decodes them.
func codeText(t Token, d Dialect, q quoting) string {
	s := t.Text
	switch {
	case strings.HasPrefix(s, "$"):
		if inner, ok := decodeDollarQuoted(s); ok {
			return inner
		}
		return s
	case d == MySQL && (strings.HasPrefix(s, "'") || strings.HasPrefix(s, `"`)):
		if !q.backslashes {
			return unquoteText(s)
		}
		return decodeBackslashQuoted(s, mysqlEscape)
	case d == Postgres && q.backslashes && strings.HasPrefix(s, "'"):
		return decodeBackslashQuoted(s, postgresEscape)
	}
	return DecodeQuoted(s, d)
}

// mysqlEscape decodes a backslash escape in a MySQL string: \% and \_ keep
// their backslash, for LIKE.
func mysqlEscape(b *strings.Builder, s string, i int) int {
	switch c := s[i]; c {
	case '%', '_':
		b.WriteByte('\\')
		b.WriteByte(c)
	case 'Z':
		b.WriteByte(0x1a)
	default:
		b.WriteByte(controlEscape(c, "0bnrt"))
	}
	return i + 1
}

// heldReason is the reason of a statement whose code holds a dangerous
// one: what holds it, said on the outermost statement only, and why the
// inner one is dangerous.
func heldReason(r reading, holder string, inner Analysis) string {
	if r.depth > 0 {
		return inner.Reason
	}
	return holder + inner.Reason
}

// preparedDanger finds the danger of the statement a PREPARE prepares:
// "PREPARE name [(types)] AS statement", or MySQL's "PREPARE name FROM
// 'statement'". A statement in a variable is not known.
func preparedDanger(toks []Token, d Dialect, r reading) (Analysis, bool) {
	i := 2
	if i < len(toks) && isPunct(toks[i], "(") {
		i = skipParens(toks, i)
	}
	if i+1 >= len(toks) {
		return Analysis{}, false
	}
	switch word(toks[i]) {
	case "AS":
		if a := classifyTokens(toks[i+1:], d, r.nested()); a.Dangerous {
			return a, true
		}
	case "FROM":
		if d == MySQL && toks[i+1].Kind == String {
			return bodyDanger(toks, i+1, d, r)
		}
	}
	return Analysis{}, false
}

// ruleAction returns the action of "CREATE [OR REPLACE] RULE … DO [ALSO |
// INSTEAD] action", without the parentheses around it, from the DO before
// any other CREATE. ok is false when toks create no rule, or one without
// an action.
func ruleAction(toks []Token) (action []Token, ok bool) {
	i := 1
	if i+1 < len(toks) && word(toks[i]) == "OR" && word(toks[i+1]) == "REPLACE" {
		i += 2
	}
	if i >= len(toks) || word(toks[i]) != "RULE" {
		return nil, false
	}
	dep := depths(toks)
	for i < len(toks) && !(dep[i] == 0 && word(toks[i]) == "DO") {
		if dep[i] == 0 && ends(toks, i, "CREATE") {
			return nil, false
		}
		i++
	}
	i++
	if i < len(toks) && (word(toks[i]) == "ALSO" || word(toks[i]) == "INSTEAD") {
		i++
	}
	action = toks[min(i, len(toks)):]
	if len(action) > 1 && isPunct(action[0], "(") && skipParens(action, 0) == len(action) {
		action = action[1 : len(action)-1]
	}
	return action, len(action) > 0
}
