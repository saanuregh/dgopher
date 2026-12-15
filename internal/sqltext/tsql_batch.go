package sqltext

import (
	"strings"
)

// T-SQL needs no ';' between statements, so one batch may hold several:
// "SELECT 1 DELETE FROM t" is two. classifyTSQL reads a batch as the
// statements it holds, each where a word in tsqlStatementWords starts one,
// and counts it as the strictest. Those words are reserved, so name
// nothing unless delimited, but for those tsqlStatementWord checks
// further; one that starts no statement, as the DELETE of GRANT DELETE,
// still raises the class to its own.

// tsqlStatementWords are the words that begin a T-SQL statement.
var tsqlStatementWords = setOf("SELECT INSERT UPDATE DELETE MERGE TRUNCATE CREATE ALTER DROP GRANT DENY REVOKE " +
	"EXEC EXECUTE DECLARE SET PRINT RAISERROR THROW IF ELSE WHILE BEGIN END RETURN BREAK CONTINUE GOTO WAITFOR " +
	"USE COMMIT ROLLBACK SAVE KILL SHUTDOWN RECONFIGURE CHECKPOINT DBCC BACKUP RESTORE BULK OPEN CLOSE FETCH " +
	"DEALLOCATE READTEXT WRITETEXT UPDATETEXT SETUSER REVERT DUMP LOAD WITH ENABLE DISABLE RECEIVE SEND MOVE GET ADD")

// tsqlWrites and tsqlSchemaChanges are the statement words that raise a
// batch to a write or a schema change wherever they stand.
var (
	tsqlWrites = setOf("INSERT UPDATE DELETE MERGE EXEC EXECUTE BULK WRITETEXT UPDATETEXT KILL SHUTDOWN " +
		"RECONFIGURE CHECKPOINT DBCC BACKUP RESTORE RECEIVE SEND MOVE GET DUMP LOAD")
	tsqlSchemaChanges = setOf("CREATE ALTER DROP TRUNCATE GRANT DENY REVOKE ENABLE DISABLE ADD")
)

// tsqlNotAfter are the words after which a statement word is part of the
// statement, never the start of another: none ends a statement.
var tsqlNotAfter = setOf("GRANT DENY REVOKE FOR OF THEN OR AND NOT WITH")

// tsqlOperand are the words after which a name stands, so RECEIVE there
// is a column or a table, not the statement.
var tsqlOperand = setOf("SELECT WHERE AND OR NOT ON BY SET WHEN THEN ELSE AS DISTINCT TOP IN LIKE IS BETWEEN " +
	"FROM JOIN INTO UPDATE TABLE HAVING RETURN PRINT EXISTS CASE")

// classifyTSQL classifies a T-SQL batch, its code tokens, as the
// strictest of the statements it holds, those nested in parentheses
// (INSERT … SELECT … FROM (DELETE … OUTPUT …)) and the statement words
// that start none. A routine's statements keep their danger, as
// classifyQuoted keeps it for other dialects.
func classifyTSQL(code []Token, r reading) Analysis {
	if a, over := classifyOverLimit(code, r); over {
		return a
	}
	code = tsqlColonWords(code)
	stmts, nested, raised := tsqlStatements(code)
	if len(stmts) == 0 {
		return Analysis{Class: Write}
	}
	routine := newTSQLPiece(stmts[0]).routine
	var a Analysis
	for k, stmt := range stmts {
		s := classifyTokens(stmt, TSQL, r.nested())
		if k == 0 {
			a = s
			continue
		}
		if routine && s.Dangerous {
			s.Reason = heldReason(r, routineHolds, s)
		}
		a = raise(a, s, raising{verb: true, reason: true})
	}
	for _, run := range nested {
		a = raise(a, classifyTokens(run, TSQL, r.nested()), raising{verb: true, reason: true})
	}
	if classRank(raised) > classRank(a.Class) {
		a.Class = raised
	}
	return a
}

// BatchStatements are the texts of the statements a T-SQL batch holds, as
// classifyTSQL reads them; for another dialect, and for a batch that
// makes a routine, whose statements run when it is called, the text whole.
func BatchStatements(sql string, d Dialect) []string {
	if d != TSQL {
		return []string{sql}
	}
	var code []Token
	for _, t := range Tokenize(sql, d) {
		if t.Significant() {
			code = append(code, t)
		}
	}
	stmts, _, _ := tsqlStatements(tsqlColonWords(code))
	if len(stmts) <= 1 || newTSQLPiece(stmts[0]).routine {
		return []string{sql}
	}
	out := make([]string, len(stmts))
	for i, st := range stmts {
		out[i] = sql[st[0].Start:st[len(st)-1].End]
	}
	return out
}

// tsqlColonWords splits a :name parameter token into ':' and its name,
// as the server reads a label's colon before a statement written without
// a space, "retry:DELETE …".
func tsqlColonWords(code []Token) []Token {
	var out []Token
	for i, t := range code {
		if t.Kind == Param && len(t.Text) > 1 && t.Text[0] == ':' {
			if out == nil {
				out = append([]Token(nil), code[:i]...)
			}
			kind := Identifier
			if keywordSet(TSQL)[strings.ToUpper(t.Text[1:])] {
				kind = Keyword
			}
			out = append(out, Token{Kind: Operator, Start: t.Start, End: t.Start + 1, Text: ":"},
				Token{Kind: kind, Start: t.Start + 1, End: t.End, Text: t.Text[1:]})
			continue
		}
		if out != nil {
			out = append(out, t)
		}
	}
	if out == nil {
		return code
	}
	return out
}

// tsqlPiece is what the scan of a batch knows of the statement it is in.
type tsqlPiece struct {
	verb string // its first word
	// main is the statement a WITH's common table expressions lead to,
	// "" until it is read, or else verb.
	main string
	// routine marks a CREATE or ALTER of a procedure, function or
	// trigger, whose body holds statements.
	routine bool
	sawSet  bool // an UPDATE's SET passed
}

func newTSQLPiece(code []Token) tsqlPiece {
	i := 0
	for i < len(code) && isPunct(code[i], "(") {
		i++
	}
	if i == len(code) {
		return tsqlPiece{}
	}
	p := tsqlPiece{verb: word(code[i]), main: word(code[i])}
	switch p.verb {
	case "WITH":
		p.main = ""
	case "CREATE", "ALTER":
		p.routine = tsqlRoutineHeader(code)
	}
	return p
}

// tsqlStatements cuts the code tokens of a T-SQL batch into its
// statements, without their ';'. It also returns the INSERT, UPDATE,
// DELETE and MERGE statements nested in parentheses, up to the closing
// one, and the strictest class of the statement words that start no
// statement, Read for none.
func tsqlStatements(code []Token) (stmts, nested [][]Token, raised Class) {
	dep := depths(code)
	raised = Read
	raise := func(w string) {
		c := Read
		switch {
		case tsqlSchemaChanges[w]:
			c = DDL
		case tsqlWrites[w], tsqlLockHints[w], tsqlHeldLockLevels[w]:
			c = Write
		}
		if classRank(c) > classRank(raised) {
			raised = c
		}
	}
	start, cases := 0, 0
	var p tsqlPiece
	for j := 0; j < len(code); j++ {
		t := code[j]
		if isPunct(t, ";") {
			if j > start {
				stmts = append(stmts, code[start:j])
			}
			start = j + 1
			continue
		}
		if j == start {
			p, cases = newTSQLPiece(code[j:]), 0
			continue
		}
		w := word(t)
		if w == "" || isPunct(code[j-1], ".") || isOperator(code[j-1], "::") {
			continue
		}
		if tsqlLockHints[w] {
			raise(w)
			continue
		}
		if dep[j] > 0 {
			switch {
			case tsqlHeldLockLevels[w]:
				raise(w)
			case !tsqlStatementWord(code, j):
			case isPunct(code[j-1], "(") && (w == "INSERT" || w == "UPDATE" || w == "DELETE" || w == "MERGE"):
				end := j
				for end < len(code) && dep[end] >= dep[j] {
					end++
				}
				nested = append(nested, code[j:end])
			default:
				raise(w)
			}
			continue
		}
		switch {
		case w == "CASE":
			cases++
			continue
		case w == "END" && cases > 0:
			cases--
			continue
		case cases > 0:
			continue
		}
		starts, counts := tsqlStarts(code, j, &p)
		switch {
		case starts:
			stmts = append(stmts, code[start:j])
			start, cases = j, 0
			p = newTSQLPiece(code[j:])
		case counts:
			raise(w)
		}
	}
	if start < len(code) {
		stmts = append(stmts, code[start:])
	}
	return stmts, nested, raised
}

// tsqlStatementWord reports whether code[j] is a statement's word where
// it stands: ENABLE and DISABLE before TRIGGER, SEND before ON, MOVE and
// GET before CONVERSATION, ADD before SIGNATURE, COUNTER or SENSITIVITY
// (not ALTER TABLE's ADD), and MERGE and UPDATE but as the join and
// union hints MERGE JOIN and MERGE UNION, ALTER PARTITION FUNCTION's
// MERGE RANGE and a trigger's UPDATE(column).
func tsqlStatementWord(code []Token, j int) bool {
	w := word(code[j])
	if !tsqlStatementWords[w] {
		return false
	}
	next := ""
	if j+1 < len(code) {
		next = word(code[j+1])
	}
	switch w {
	case "ENABLE", "DISABLE":
		return next == "TRIGGER"
	case "ADD":
		return next == "SIGNATURE" || next == "COUNTER" || next == "SENSITIVITY"
	case "SEND":
		return next == "ON"
	case "MOVE", "GET":
		return next == "CONVERSATION"
	case "MERGE":
		return next != "JOIN" && next != "UNION" && next != "RANGE"
	case "UPDATE":
		return j+1 == len(code) || !isPunct(code[j+1], "(")
	}
	return true
}

// tsqlStarts reports whether the word code[j], outside parentheses and
// CASE and after the first of statement p, starts a statement, and if
// not, whether it still counts toward the batch's class.
func tsqlStarts(code []Token, j int, p *tsqlPiece) (starts, counts bool) {
	if !tsqlStatementWord(code, j) {
		return false, false
	}
	w, prev := word(code[j]), code[j-1]
	pw, next := word(prev), ""
	if j+1 < len(code) {
		next = word(code[j+1])
	}
	if p.verb == "WITH" && p.main == "" {
		switch w {
		case "SELECT", "INSERT", "UPDATE", "DELETE", "MERGE":
			p.main = w
			return false, false
		}
	}
	switch {
	case isPunct(prev, ","), tsqlNotAfter[pw]:
		return false, true
	case pw == "AFTER" && (p.verb == "CREATE" || p.verb == "ALTER"): // a trigger's AFTER INSERT
		return false, true
	case pw == "ON" && (w == "DELETE" || w == "UPDATE") && (next == "CASCADE" || next == "NO" || next == "SET" || next == "RESTRICT"):
		return false, true
	case pw == "BULK" && w == "INSERT":
		return false, true
	}
	switch w {
	case "THROW":
		// The statement before THROW must end with ';'.
		return pw == "BEGIN" || pw == "TRY" || pw == "CATCH" || pw == "ELSE", false
	case "RECEIVE":
		if tsqlOperand[pw] || prev.Kind == Operator || isPunct(prev, "(") {
			return false, true
		}
	case "WITH":
		return tsqlCommonTableExpression(code, j), false
	case "IF":
		if next == "EXISTS" && dropsBefore(code[max(0, j-3):j]) {
			return false, false
		}
	case "FETCH":
		if pw == "ROWS" || pw == "ROW" { // OFFSET … ROWS FETCH NEXT … ROWS ONLY
			return false, false
		}
	case "SET":
		if pw == "UPDATE" || pw == "DELETE" { // MERGE's UPDATE SET, ON DELETE SET NULL
			return false, false
		}
		if p.main == "UPDATE" && !p.sawSet {
			p.sawSet = true
			return false, false
		}
	}
	if p.verb == "ALTER" && !p.routine {
		switch w {
		case "ALTER", "DROP", "SET", "ROLLBACK": // ALTER COLUMN, DROP COLUMN, SET options
			return false, true
		}
	}
	return true, false
}

// tsqlCommonTableExpression reports whether the WITH at code[j] starts a
// statement: "WITH name [(columns)] AS (" or WITH XMLNAMESPACES, not a
// table hint or an option.
func tsqlCommonTableExpression(code []Token, j int) bool {
	k := j + 1
	if k >= len(code) {
		return false
	}
	if word(code[k]) == "XMLNAMESPACES" {
		return true
	}
	if word(code[k]) == "" && code[k].Kind != QuotedIdent {
		return false
	}
	k++
	if k < len(code) && isPunct(code[k], "(") {
		k = skipParens(code, k)
	}
	return k+1 < len(code) && word(code[k]) == "AS" && isPunct(code[k+1], "(")
}

// tsqlBeginsStatement are the words after a T-SQL BEGIN that make it a
// statement of its own rather than open a block.
var tsqlBeginsStatement = setOf("TRAN TRANSACTION DISTRIBUTED DIALOG CONVERSATION")

// tsqlStep follows T-SQL's blocks through the code token toks[i], the
// last of cur: BEGIN … END (with TRY or CATCH or not), unless BEGIN starts
// a transaction or dialog; CASE … END; and whether an IF, WHILE or ELSE
// waits for its statement. BEGIN and END are reserved, so never names.
// Without bodies, BEGIN opens nothing.
func (st *blockState) tsqlStep(toks []Token, i int, cur []Token, bodies bool) {
	t := toks[i]
	w := word(t)
	_, next := nextSignificant(toks, i)
	inCase := len(st.blocks) > 0 && st.blocks[len(st.blocks)-1] == 'C'
	switch {
	case isPunct(t, "("):
		st.parens++
	case isPunct(t, ")"):
		st.parens--
	case st.parens > 0 || w == "":
	case w == "CASE":
		st.blocks = append(st.blocks, 'C')
	case w == "END":
		if next != "CONVERSATION" && len(st.blocks) > 0 {
			if !inCase {
				st.openBodies--
			}
			st.blocks = st.blocks[:len(st.blocks)-1]
		}
	case inCase:
	case w == "BEGIN":
		st.control = false
		if bodies && !tsqlBeginsStatement[next] {
			st.blocks = append(st.blocks, 'B')
			st.openBodies++
		}
	case w == "WHILE", w == "ELSE", w == "IF" && !(next == "EXISTS" && dropsBefore(cur[:len(cur)-1])):
		st.control = true
	case tsqlStatementWords[w]:
		st.control = false
	}
}

// dropsBefore reports whether one of the last three code tokens of toks
// is DROP, as before the IF of "DROP TABLE IF EXISTS".
func dropsBefore(toks []Token) bool {
	seen := 0
	for j := len(toks) - 1; j >= 0 && seen < 3; j-- {
		if !toks[j].Significant() {
			continue
		}
		if word(toks[j]) == "DROP" {
			return true
		}
		seen++
	}
	return false
}

// tsqlRoutineHeader reports whether toks start with CREATE [OR ALTER] or
// ALTER, then PROC, PROCEDURE, FUNCTION or TRIGGER, whose body runs to the
// end of its batch.
func tsqlRoutineHeader(toks []Token) bool {
	var words []string
	for _, t := range toks {
		if t.Significant() {
			if words = append(words, word(t)); len(words) == 4 {
				break
			}
		}
	}
	i := 1
	switch {
	case len(words) > 3 && words[0] == "CREATE" && words[1] == "OR" && words[2] == "ALTER":
		i = 3
	case len(words) > 1 && (words[0] == "CREATE" || words[0] == "ALTER"):
	default:
		return false
	}
	switch words[i] {
	case "PROC", "PROCEDURE", "FUNCTION", "TRIGGER":
		return true
	}
	return false
}
