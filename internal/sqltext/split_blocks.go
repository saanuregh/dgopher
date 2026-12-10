package sqltext

import (
	"strings"
)

// blockState is what splitTokens knows of the blocks open in the statement
// it reads, kept by one step per dialect: tsqlStep, oracleStep, or
// genericStep for the others.
type blockState struct {
	parens int
	// blocks holds the open blocks: 'B' for a body BEGIN, 'C' for CASE.
	blocks     []byte
	openBodies int
	// routine is 1 when a T-SQL statement creates or alters a procedure,
	// function or trigger, whose body runs to the end of its batch, -1
	// when not, 0 before it is known; control marks an IF, WHILE or ELSE
	// still waiting for the statement it runs.
	routine int
	control bool
	// unit marks an Oracle PL/SQL unit (oracleUnitStart), which runs to
	// its separator line or the end of the text.
	unit bool
	// header is genericStep's: 1 when the statement is a routine header
	// (routineHeader), -1 when not, 0 before a BEGIN asks.
	header int
	// skipBlockWord is the index in toks of the IF, LOOP, CASE or the like
	// after an END, which closes nothing, or -1.
	skipBlockWord int
	// bodyEnd is the index in the statement's tokens of the END that closed
	// its first routine body, or -1.
	bodyEnd int
	// prev is the last code token genericStep read, in this statement or
	// an earlier one: a new statement does not reset it.
	prev Token
}

func newBlockState() blockState {
	return blockState{skipBlockWord: -1, bodyEnd: -1}
}

func (st *blockState) reset() {
	*st = blockState{blocks: st.blocks[:0], skipBlockWord: -1, bodyEnd: -1, prev: st.prev}
}

// genericStep follows the blocks of every dialect but T-SQL and Oracle
// through the code token toks[i], the last of cur and the codeTokens-th of
// its statement: parentheses, CASE … END, and, with bodies, a routine's
// BEGIN … END body.
func (st *blockState) genericStep(toks []Token, i int, cur []Token, codeTokens int, d Dialect, bodies bool) {
	t := toks[i]
	before := st.prev
	st.prev = t
	switch {
	case isPunct(t, "("):
		st.parens++
	case isPunct(t, ")"):
		st.parens--
	case i == st.skipBlockWord:
	case t.Kind == Keyword || t.Kind == Identifier:
		switch strings.ToUpper(t.Text) {
		case "BEGIN":
			// A statement-initial BEGIN starts a transaction, not a body.
			if !bodies || codeTokens <= 1 || st.parens > 0 {
				return
			}
			if st.header == 0 {
				st.header = -1
				if routineHeader(cur) {
					st.header = 1
				}
			}
			// A MySQL label is valid only in a stored program, where
			// the header already holds; a statement starting "name: BEGIN"
			// is the only other place it may open a body.
			label := d == MySQL && before.Kind == Operator && before.Text == ":" && codeTokens == 3
			if (st.header == 1 || st.openBodies > 0 || label) && opensBody(before, toks, i) {
				st.blocks = append(st.blocks, 'B')
				st.openBodies++
			}
		case "CASE":
			st.blocks = append(st.blocks, 'C')
		case "END":
			st.genericEnd(toks, i, before, len(cur)-1)
		}
	}
}

// genericEnd is genericStep at an END, the at-th token of its statement:
// it closes the open CASE, or the open body unless it is a name, but an
// END IF, END LOOP and the like closes neither.
func (st *blockState) genericEnd(toks []Token, i int, before Token, at int) {
	next, word := nextSignificant(toks, i)
	switch word {
	case "IF", "LOOP", "WHILE", "REPEAT", "FOR":
		st.skipBlockWord = next
	case "CASE":
		st.skipBlockWord = next
		if n := len(st.blocks); n > 0 && st.blocks[n-1] == 'C' {
			st.blocks = st.blocks[:n-1]
		}
	default:
		n := len(st.blocks)
		switch {
		case n == 0:
		case st.blocks[n-1] == 'C':
			st.blocks = st.blocks[:n-1]
		case closesBody(before, toks, next):
			st.blocks = st.blocks[:n-1]
			st.openBodies--
			if st.openBodies == 0 && st.bodyEnd < 0 {
				st.bodyEnd = at
			}
		}
	}
}

// keepsTogether reports whether the blank line at toks[i] is inside a
// statement of d, whose tokens so far are cur, besides its parentheses
// and blocks: a T-SQL routine's body, an IF, WHILE or ELSE before its
// statement, or before an ELSE; an Oracle PL/SQL unit.
func (st *blockState) keepsTogether(toks []Token, i int, cur []Token, d Dialect) bool {
	switch d {
	case Oracle:
		return st.unit
	case TSQL:
	default:
		return false
	}
	if st.routine == 0 {
		st.routine = -1
		if tsqlRoutineHeader(cur) {
			st.routine = 1
		}
	}
	_, next := nextSignificant(toks, i)
	return st.routine == 1 || st.control || next == "ELSE"
}

// separatorLine reads a line that ends a statement and is no statement
// itself, starting at the code token toks[i]: T-SQL's batch separator GO,
// as sqlcmd and SSMS read it, which may give a count, or Oracle's "/", as
// SQL*Plus and SQL Developer read it, which may not; alone on its line but
// for whitespace and comments that end on it. next is the index of the
// first token after the line; count is "" for none or 1.
func separatorLine(s string, toks []Token, i int, d Dialect) (next int, count string, ok bool) {
	t := toks[i]
	counted := false
	switch {
	case d == TSQL && isWord(t, "GO"):
		counted = true
	case d == Oracle && t.Kind == Operator && t.Text == "/":
	default:
		return 0, "", false
	}
	if !atLineStart(s, t.Start) {
		return 0, "", false
	}
	// An Oracle line comment runs past a carriage return, to a line feed.
	lineEnd := t.End
	for lineEnd < len(s) && s[lineEnd] != '\n' && (s[lineEnd] != '\r' || d == Oracle) {
		lineEnd++
	}
	k := i + 1
	for ; k < len(toks) && toks[k].Start < lineEnd; k++ {
		switch t := toks[k]; {
		case t.Kind == Whitespace:
		case t.Kind == Comment && t.End <= lineEnd:
		case counted && t.Kind == Number && count == "" && strings.Trim(t.Text, "0123456789") == "":
			count = t.Text
		default:
			return 0, "", false
		}
	}
	if strings.TrimLeft(count, "0") == "1" {
		count = ""
	}
	return k, count, true
}

// opensBody reports whether the BEGIN at toks[i], after the significant
// token before, can open a routine body rather than be a name: a name
// follows FUNCTION, ON, AS, '.', ',' and the like, or comes before '(' or
// '.', while a body starts with a statement, label or ATOMIC word.
func opensBody(before Token, toks []Token, i int) bool {
	switch {
	case before.Kind == Operator:
		// Only a MySQL label "name: BEGIN" puts an operator before a body.
		if before.Text != ":" {
			return false
		}
	case before.Kind == Punct:
		if before.Text != ")" && before.Text != ";" {
			return false
		}
	}
	switch word(before) {
	case "FUNCTION", "PROCEDURE", "TRIGGER", "EVENT", "ON", "AS", "OF", "RETURNS", "SETOF",
		"WHEN", "AND", "OR", "NOT", "IS", "IN", "LIKE", "BY", "FROM", "SELECT", "WHERE":
		return false
	}
	next, _ := nextSignificant(toks, i)
	if next < 0 {
		return false
	}
	switch toks[next].Kind {
	case Keyword, Identifier, QuotedIdent:
		return true
	}
	return false
}

// closesBody reports whether an END, after the significant token before
// and with toks[next] after it, may close a routine body rather than be a
// name, as in "AS end", "r.end" or "end.x".
func closesBody(before Token, toks []Token, next int) bool {
	if next >= 0 && isPunct(toks[next], ".") {
		return false
	}
	return !isPunct(before, ".") && !isWord(before, "AS")
}

// bodyCloseFollowsStatement reports whether the END at toks[end] follows a
// ';', or BEGIN or ATOMIC in an empty body: every statement in a routine
// body ends with ';', so any other END that closed a body was a name.
func bodyCloseFollowsStatement(toks []Token, end int) bool {
	for j := end - 1; j >= 0; j-- {
		if toks[j].Significant() {
			return isPunct(toks[j], ";") || isWord(toks[j], "BEGIN") || isWord(toks[j], "ATOMIC")
		}
	}
	return false
}

// routineHeader reports whether toks start with CREATE [OR REPLACE]
// [DEFINER = value] [AGGREGATE | TEMP | TEMPORARY] PROCEDURE | FUNCTION |
// TRIGGER | EVENT, whose BEGIN opens a body.
func routineHeader(toks []Token) bool {
	var sig []Token
	for _, t := range toks {
		if t.Significant() {
			sig = append(sig, t)
		}
	}
	i := 0
	take := func(w string) bool {
		if i < len(sig) && isWord(sig[i], w) {
			i++
			return true
		}
		return false
	}
	if !take("CREATE") {
		return false
	}
	if take("OR") && !take("REPLACE") {
		return false
	}
	if take("DEFINER") {
		if i+1 >= len(sig) || sig[i].Text != "=" {
			return false
		}
		// The value ('u'@'h', `u`@`h`, CURRENT_USER()) is written without spaces.
		i += 2
		for i < len(sig) && sig[i].Start == sig[i-1].End {
			i++
		}
	}
	_ = take("AGGREGATE") || take("TEMP") || take("TEMPORARY")
	return take("PROCEDURE") || take("FUNCTION") || take("TRIGGER") || take("EVENT")
}
