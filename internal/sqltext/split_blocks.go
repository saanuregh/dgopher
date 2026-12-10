package sqltext

import (
	"strings"
)

// blockState is what splitTokens knows of the blocks open in the statement
// it reads. T-SQL's and Oracle's steps (tsqlStep, oracleStep) keep it for
// theirs; other dialects keep its parens, blocks and bodies themselves.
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
}

func (st *blockState) reset() {
	*st = blockState{blocks: st.blocks[:0]}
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
