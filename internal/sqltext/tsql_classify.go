package sqltext

import (
	"strings"
)

// tsqlLockHints are the table hints whose locks stay until the
// transaction ends, as FOR UPDATE's do: a read with one counts as a write.
// The isolation levels count only as hints, in parentheses, not in SET
// TRANSACTION ISOLATION LEVEL.
var (
	tsqlLockHints      = setOf("UPDLOCK XLOCK HOLDLOCK TABLOCKX")
	tsqlHeldLockLevels = setOf("SERIALIZABLE REPEATABLEREAD")
)

// tsqlProcedureReads are SQL Server's system procedures known only to
// read, called by their name alone or in the sys schema; any other sp_ or
// xp_ procedure counts as a write, as do those of tsqlProcedureArgLimits
// given more.
var tsqlProcedureReads = setOf("sp_help sp_helptext sp_helpindex sp_helpconstraint sp_helpdb sp_helpfile " +
	"sp_helpfilegroup sp_helplogins sp_helprole sp_helprolemember sp_helpuser sp_helprotect sp_helpsrvrole " +
	"sp_helpsrvrolemember sp_helptrigger sp_helpstats sp_helpserver sp_helpsort sp_helplanguage sp_helpdevice " +
	"sp_helpextendedproc sp_helpntgroup sp_helplinkedsrvlogin sp_columns sp_tables sp_stored_procedures " +
	"sp_sproc_columns sp_fkeys sp_pkeys sp_statistics sp_special_columns sp_table_privileges sp_column_privileges " +
	"sp_server_info sp_databases sp_datatype_info sp_who sp_who2 sp_lock sp_spaceused sp_configure sp_depends " +
	"sp_describe_first_result_set sp_describe_undeclared_parameters sp_readerrorlog sp_enumerrorlogs " +
	"xp_readerrorlog xp_fixeddrives xp_msver")

// tsqlProcedureArgLimits are the procedures of tsqlProcedureReads that
// change the server when given more than one argument, or one named other
// than their first parameter: sp_configure sets an option, and
// sp_spaceused updates the space counts with @updateusage.
var tsqlProcedureArgLimits = map[string]string{"sp_configure": "@configname", "sp_spaceused": "@objname"}

// tsqlCodeProcedures run the strings they are given as SQL.
var tsqlCodeProcedures = setOf("sp_executesql sp_msforeachtable sp_msforeachdb")

// dbccReads are the DBCC commands that only check or report, without a
// REPAIR_ option.
var dbccReads = setOf("CHECKDB CHECKTABLE CHECKALLOC CHECKCATALOG CHECKFILEGROUP CHECKCONSTRAINTS SHOW_STATISTICS " +
	"SHOWCONTIG INPUTBUFFER OUTPUTBUFFER OPENTRAN SQLPERF USEROPTIONS TRACESTATUS HELP MEMORYSTATUS LOGINFO")

// classifyTSQLVerb classifies one T-SQL statement by its first word. A
// word that begins no statement is a procedure called by its name alone,
// as a batch's first statement may be.
func classifyTSQLVerb(toks []Token, r reading) Analysis {
	verb, next := word(toks[0]), ""
	if len(toks) > 1 {
		next = word(toks[1])
	}
	read := Analysis{Class: Read, Verb: verb}
	write := Analysis{Class: Write, Verb: verb}
	switch verb {
	case "SELECT":
		if tsqlLocks(toks) || topLevelIndex(toks, "INTO") >= 0 { // SELECT … INTO creates a table
			return write
		}
		return read
	case "WITH":
		if next == "XMLNAMESPACES" && len(toks) > 2 && isPunct(toks[2], "(") {
			rest := toks[skipParens(toks, 2):]
			switch {
			case len(rest) == 0:
				return write
			case isPunct(rest[0], ","):
				return classifyWith(append([]Token{toks[0]}, rest[1:]...), TSQL, r)
			}
			return classifyTokens(rest, TSQL, r)
		}
		return classifyWith(toks, TSQL, r)
	case "UPDATE":
		if next == "STATISTICS" {
			return write
		}
		return classifyVerb(toks, Generic, r)
	case "ALTER":
		a := classifyVerb(toks, Generic, r)
		if !a.Dangerous && topLevelIndex(toks, "SWITCH") >= 0 {
			a.Dangerous, a.Reason = true, "ALTER TABLE ... SWITCH moves the partition's rows out of the table"
		}
		return a
	case "INSERT", "DELETE", "MERGE", "TRUNCATE", "DROP", "CREATE", "GRANT", "REVOKE", "COMMIT", "ROLLBACK", "USE", "FETCH":
		return classifyVerb(toks, Generic, r)
	case "DENY", "ENABLE", "DISABLE", "ADD":
		return Analysis{Class: DDL, Verb: verb}
	case "KILL":
		if hasWord(toks, "STATUSONLY") { // reports a rollback's progress
			return read
		}
		return write
	case "DECLARE":
		if hasWord(toks, "SCROLL_LOCKS") { // the cursor locks each row it fetches
			return write
		}
		return read
	case "PRINT", "THROW", "IF", "WHILE", "ELSE", "RETURN", "BREAK", "CONTINUE", "GOTO", "WAITFOR", "READTEXT", "DEALLOCATE":
		return read
	case "SET":
		if len(toks) > 1 && toks[1].Kind == Param { // a variable, read for the calls in its value
			return read
		}
		return Analysis{Class: Session, Verb: verb}
	case "SETUSER", "REVERT":
		return Analysis{Class: Session, Verb: verb}
	case "BEGIN":
		switch next {
		case "TRAN", "TRANSACTION", "DISTRIBUTED":
			return Analysis{Class: Transaction, Verb: verb}
		case "DIALOG", "CONVERSATION":
			return write
		}
		return read // a block
	case "END":
		if next == "CONVERSATION" {
			return write
		}
		return read
	case "SAVE":
		return Analysis{Class: Transaction, Verb: verb}
	case "OPEN", "CLOSE":
		if next == "SYMMETRIC" || next == "MASTER" || next == "ALL" { // keys the session opens
			return Analysis{Class: Session, Verb: verb}
		}
		return read // a cursor
	case "RAISERROR":
		if i := topLevelIndex(toks, "WITH"); i >= 0 && hasWord(toks[i:], "LOG") { // writes the error log
			return write
		}
		return read
	case "EXEC", "EXECUTE":
		return classifyTSQLCall(toks, 1, verb, r)
	case "DBCC":
		return classifyDBCC(toks)
	case "RESTORE":
		if next == "DATABASE" || next == "LOG" {
			write.Dangerous, write.Reason = true, "RESTORE replaces the database with the backup's contents"
		}
		return write
	case "SHUTDOWN":
		write.Dangerous, write.Reason = true, "SHUTDOWN stops the SQL Server instance"
		return write
	case "BACKUP", "RECONFIGURE", "CHECKPOINT", "BULK", "WRITETEXT", "UPDATETEXT", "DUMP", "LOAD", "RECEIVE", "SEND", "MOVE", "GET":
		return write
	case "GO":
		// Only "GO n" reaches here: SplitWith keeps it a statement.
		text := "GO"
		if len(toks) > 1 {
			text += " " + toks[1].Text
		}
		write.Dangerous = true
		write.Reason = text + " asks to run the batch before it again; DGopher runs each batch once and sends this line to the server as a statement"
		return write
	}
	if len(toks) > 1 && verb != "" && isOperator(toks[1], ":") { // a label
		return read
	}
	return classifyTSQLCall(toks, 0, "EXEC", r)
}

// tsqlLocks reports whether toks hold a table hint whose locks stay until
// the transaction ends.
func tsqlLocks(toks []Token) bool {
	dep := depths(toks)
	for i, t := range toks {
		if w := word(t); tsqlLockHints[w] || dep[i] > 0 && tsqlHeldLockLevels[w] {
			return true
		}
	}
	return false
}

// classifyTSQLCall classifies what EXECUTE runs, its operand from
// toks[i], or the procedure a batch's first statement names: a write,
// but for the system procedures known to read; the strings given to
// EXECUTE ( … ) and to the procedures that run SQL keep their danger.
// EXECUTE AS changes the session's user.
func classifyTSQLCall(toks []Token, i int, verb string, r reading) Analysis {
	write := Analysis{Class: Write, Verb: verb}
	if i >= len(toks) {
		return write
	}
	if word(toks[i]) == "AS" {
		return Analysis{Class: Session, Verb: verb}
	}
	if isPunct(toks[i], "(") {
		end := skipParens(toks, i)
		if inner, ok := tsqlCodeDanger(tsqlExecutedText(toks[i+1:max(end-1, i+1)]), r.deeper()); ok {
			write.Dangerous, write.Reason = true, heldReason(r, "the SQL it runs is dangerous: ", inner)
		}
		return write
	}
	if i+1 < len(toks) && toks[i].Kind == Param && toks[i+1].Text == "=" { // EXEC @status = name
		i += 2
	}
	var parts []string
	name := true // a name part may come next
	for ; i < len(toks); i++ {
		t := toks[i]
		if isPunct(t, ".") {
			if name {
				parts = append(parts, "") // master..sp_who
			}
			name = true
			continue
		}
		if !name || t.Kind != Keyword && t.Kind != Identifier && t.Kind != QuotedIdent {
			break
		}
		parts = append(parts, strings.ToLower(DecodeQuoted(t.Text, TSQL)))
		name = false
	}
	if len(parts) == 0 || name { // EXEC @variable, or no name
		return write
	}
	proc, args := parts[len(parts)-1], toks[i:]
	a := write
	if tsqlProcedureRead(proc, parts, args) {
		a.Class = Read
	}
	switch {
	case proc == "xp_cmdshell":
		a.Dangerous, a.Reason = true, "xp_cmdshell runs an operating-system command on the server"
	case tsqlCodeProcedures[proc]:
		dep := depths(args)
		for j, t := range args {
			if dep[j] != 0 || !tsqlString(t) {
				continue
			}
			if inner, ok := tsqlCodeDanger(DecodeQuoted(t.Text, TSQL), r.deeper()); ok {
				a.Dangerous, a.Reason = true, heldReason(r, "the SQL it runs is dangerous: ", inner)
				break
			}
		}
	}
	return a
}

// tsqlProcedureRead reports whether a call of proc, named by parts and
// given args, only reads: a procedure of tsqlProcedureReads, in the sys
// schema or unqualified, as a qualified name may reach a user's procedure
// of that name, within its tsqlProcedureArgLimits.
func tsqlProcedureRead(proc string, parts []string, args []Token) bool {
	if len(parts) > 1 && parts[len(parts)-2] != "sys" {
		return false
	}
	for _, rule := range functionRules {
		if rule.dialect != TSQL || rule.namePrefix == "" || !strings.HasPrefix(proc, rule.namePrefix) {
			continue
		}
		if rule.writesCall(proc, "", false) {
			return false
		}
		first, limited := tsqlProcedureArgLimits[proc]
		return !limited || tsqlArgsWithin(args, first)
	}
	return false
}

// tsqlArgsWithin reports whether args hold at most one argument, and
// that one, when named, is first.
func tsqlArgsWithin(args []Token, first string) bool {
	if len(args) == 0 {
		return true
	}
	dep := depths(args)
	for j, t := range args {
		if dep[j] == 0 && isPunct(t, ",") {
			return false
		}
	}
	named := len(args) > 1 && args[0].Kind == Param && args[1].Text == "="
	return !named || strings.EqualFold(args[0].Text, first)
}

// tsqlString reports whether t is a string: '…', N'…', or "…", a string
// under SET QUOTED_IDENTIFIER OFF.
func tsqlString(t Token) bool {
	return t.Kind == String || t.Kind == QuotedIdent && strings.HasPrefix(t.Text, `"`)
}

// tsqlExecutedText returns the SQL text EXECUTE ( … ) runs, from the
// tokens in its parentheses: the strings joined with +, any other operand
// standing as a name.
func tsqlExecutedText(toks []Token) string {
	dep := depths(toks)
	var b strings.Builder
	start := 0
	for i := 0; i <= len(toks); i++ {
		if i < len(toks) && !(dep[i] == 0 && isOperator(toks[i], "+")) {
			continue
		}
		if operand := toks[start:i]; len(operand) == 1 && tsqlString(operand[0]) {
			b.WriteString(DecodeQuoted(operand[0].Text, TSQL))
		} else {
			b.WriteString(" x ")
		}
		start = i + 1
	}
	return b.String()
}

// tsqlCodeDanger finds a dangerous statement in T-SQL code quoted as a
// string, each batch read as classifyTSQL reads it.
func tsqlCodeDanger(code string, r reading) (Analysis, bool) {
	if a, over := codeOverLimit(code, r); over {
		return a, true
	}
	for _, stmt := range statementsCode(splitSegments(code, TSQL, r.q, SplitOptions{Mode: SemicolonOnly})) {
		if a := classifyTSQL(stmt, r); a.Dangerous {
			return a, true
		}
	}
	return Analysis{}, false
}

// classifyDBCC classifies a DBCC command: a write but for dbccReads and
// CHECKIDENT … NORESEED; one that may delete data to repair, or writes
// pages directly, is dangerous.
func classifyDBCC(toks []Token) Analysis {
	cmd := ""
	if len(toks) > 1 {
		cmd = word(toks[1])
	}
	a := Analysis{Class: Write, Verb: "DBCC"}
	repair := false
	for _, t := range toks {
		repair = repair || strings.HasPrefix(word(t), "REPAIR_")
	}
	switch {
	case hasWord(toks, "REPAIR_ALLOW_DATA_LOSS"):
		a.Dangerous, a.Reason = true, "DBCC ... REPAIR_ALLOW_DATA_LOSS may delete data to repair the database"
	case cmd == "WRITEPAGE":
		a.Dangerous, a.Reason = true, "DBCC WRITEPAGE writes database pages directly"
	case repair, cmd == "SQLPERF" && hasWord(toks, "CLEAR"):
	case cmd == "CHECKIDENT":
		if hasWord(toks, "NORESEED") {
			a.Class = Read
		}
	case dbccReads[cmd]:
		a.Class = Read
	}
	return a
}
