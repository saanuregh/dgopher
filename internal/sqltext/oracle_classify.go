package sqltext

import (
	"strings"
)

// oracleImplicitCommits are the statements Oracle runs as DDL, besides
// ALTER but ALTER SESSION and ALTER SYSTEM: they commit the open
// transaction before they run and after. One that fails may still have
// committed: a DROP of a missing table and a CREATE of a name in use did,
// a CREATE with a duplicate column did not (verified on 23ai).
var oracleImplicitCommits = setOf("CREATE DROP TRUNCATE RENAME COMMENT GRANT REVOKE AUDIT NOAUDIT ANALYZE ASSOCIATE DISASSOCIATE FLASHBACK PURGE")

// OracleCommitsImplicitly reports whether an Oracle statement, given its
// significant words with names upper-cased, commits the open transaction
// without being asked: every DDL statement does (oracleImplicitCommits).
// A PL/SQL block may too, by its COMMIT or the DDL it runs, which only the
// server's transaction state tells.
func OracleCommitsImplicitly(words []string) bool {
	if len(words) == 0 {
		return false
	}
	if words[0] == "ALTER" {
		return len(words) > 1 && words[1] != "SESSION" && words[1] != "SYSTEM"
	}
	return oracleImplicitCommits[words[0]]
}

// oracleReads are the functions of Oracle's DBMS_ and UTL_ packages known
// only to read, as "package.function", or "package.*" for all of a
// package's: any other of theirs, as one a later version adds, counts as a
// write (functionRules).
var oracleReads = setOf("dbms_metadata.get_ddl dbms_metadata.get_dependent_ddl dbms_metadata.get_granted_ddl " +
	"dbms_metadata.get_xml dbms_metadata.get_dependent_xml dbms_metadata.get_granted_xml dbms_metadata.get_sxml " +
	"dbms_metadata.get_sxml_ddl dbms_xplan.display dbms_xplan.display_awr dbms_xplan.display_cursor dbms_xplan.display_plan " +
	"dbms_xplan.display_sql_plan_baseline dbms_xplan.display_sqlset dbms_xplan.display_workload_repository " +
	"dbms_random.value dbms_random.normal dbms_random.string dbms_random.random " +
	"dbms_utility.get_time dbms_utility.get_cpu_time dbms_utility.format_error_stack dbms_utility.format_error_backtrace " +
	"dbms_utility.format_call_stack dbms_utility.get_hash_value dbms_utility.current_instance dbms_utility.get_endianness " +
	"dbms_lob.getlength dbms_lob.substr dbms_lob.instr dbms_lob.compare dbms_lob.getchunksize dbms_lob.isopen " +
	"dbms_lob.istemporary dbms_lob.get_storage_limit dbms_assert.* dbms_crypto.hash dbms_crypto.mac dbms_crypto.encrypt " +
	"dbms_crypto.decrypt dbms_crypto.randombytes dbms_crypto.randominteger dbms_crypto.randomnumber " +
	"dbms_session.is_role_enabled dbms_session.unique_session_id dbms_session.is_session_alive " +
	"dbms_transaction.local_transaction_id dbms_flashback.get_system_change_number dbms_sqltune.report_sql_monitor " +
	"dbms_sql_monitor.report_sql_monitor utl_raw.* utl_encode.* utl_i18n.* utl_url.* utl_match.*")

// oracleSysReads are the SYS schema's functions known only to read when
// called by their qualified name: the ODCI collection types' constructors.
var oracleSysReads = setOf("odcinumberlist odcivarchar2list odcidatelist odcirawlist odcibfilelist")

// oracleSideEffect returns the first call in toks that changes state, or
// reaches beyond the database, in Oracle, or "": a sequence's NEXTVAL;
// HTTPURITYPE; a function of functionRules' Oracle rules, as a DBMS_ or
// UTL_ package's, which, having no arguments, may be called without
// parentheses, unless it stands after FROM, JOIN, INTO or UPDATE as a
// table: after FROM or JOIN, one followed by ( is a table function's call.
// Quoted names are decoded, in any case: one that names nothing runs
// nothing.
func oracleSideEffect(toks []Token) string {
	for i, t := range toks {
		name := oracleNameOf(t)
		if name == "" {
			continue
		}
		qualified := i >= 2 && isPunct(toks[i-1], ".")
		if qualified && name == "nextval" {
			return "NEXTVAL"
		}
		if !qualified && sideEffectFunctions[Oracle][name] {
			return name
		}
		if i+1 < len(toks) && isPunct(toks[i+1], ".") {
			continue // a qualifier
		}
		call := i+1 < len(toks) && isPunct(toks[i+1], "(")
		schema := ""
		if qualified {
			schema = oracleNameOf(toks[i-2])
			if i >= 3 {
				switch word(toks[i-3]) {
				case "FROM", "JOIN":
					if !call {
						continue // a table
					}
				case "INTO", "UPDATE":
					continue // a table, and its columns' list
				}
			}
		}
		for _, r := range functionRules {
			if r.dialect != Oracle || !call && !r.byPackage || !r.writesCall(name, schema, false) {
				continue
			}
			if schema == "" {
				return name
			}
			return schema + "." + name
		}
	}
	return ""
}

// oracleNameOf returns the lower-case name a keyword, name or quoted name
// token stands for, or "".
func oracleNameOf(t Token) string {
	switch t.Kind {
	case Keyword, Identifier:
		return strings.ToLower(t.Text)
	case QuotedIdent:
		return strings.ToLower(decodeOracleQuoted(t.Text))
	}
	return ""
}

// oracleCodeCalls are the procedures that run, or schedule to run, the
// SQL or PL/SQL one of their string arguments holds, with that argument's
// name: DBMS_SQL.PARSE runs DDL as it parses it; a job runs its action
// later, in a session of its own. DBMS_SCHEDULER.SET_ATTRIBUTE holds code
// only when it sets an action; see oracleSetsAction.
var oracleCodeCalls = map[string]string{
	"dbms_sql.parse": "statement", "dbms_utility.exec_ddl_statement": "parse_string", "dbms_scheduler.create_job": "job_action",
	"dbms_scheduler.create_program": "program_action", "dbms_scheduler.set_attribute": "value",
	"dbms_job.submit": "what", "dbms_job.isubmit": "what", "dbms_job.change": "what", "dbms_job.what": "what",
}

const plsqlBlockHolds = "the PL/SQL block holds a statement that is dangerous on its own: "

// classifyOracleVerb classifies one Oracle statement, or a statement of a
// PL/SQL block, by its first word, after any <<label>>. A word that
// begins no SQL statement is a write: a PL/SQL statement, a procedure's
// call, or a SQL*Plus command, as DESCRIBE or SET SERVEROUTPUT, which the
// server refuses (ORA-00900).
func classifyOracleVerb(toks []Token, r reading) Analysis {
	for len(toks) > 2 && toks[0].Kind == Operator && toks[0].Text == "<<" {
		end := 1
		for end < len(toks) && !(toks[end].Kind == Operator && toks[end].Text == ">>") {
			end++
		}
		toks = toks[min(end+1, len(toks)):]
	}
	if len(toks) == 0 {
		return Analysis{Class: Write}
	}
	verb, next := word(toks[0]), ""
	if len(toks) > 1 {
		next = word(toks[1])
	}
	write := Analysis{Class: Write, Verb: verb}
	ddl := Analysis{Class: DDL, Verb: verb}
	if verb == "SELECT" || verb == "WITH" {
		for i := range toks {
			if declaresPLSQL(toks, i) {
				// Its PL/SQL may write, in an autonomous transaction, which
				// a READ ONLY transaction does not stop.
				return write
			}
		}
	}
	switch verb {
	case "SELECT", "INSERT", "MERGE", "UPDATE", "DELETE", "DROP", "TRUNCATE", "CREATE":
		return classifyVerb(toks, Generic, r)
	case "WITH":
		return classifyWith(toks, Oracle, r)
	case "ALTER":
		return classifyOracleAlter(toks, r)
	case "RENAME", "COMMENT", "GRANT", "REVOKE", "AUDIT", "NOAUDIT", "ANALYZE", "ASSOCIATE", "DISASSOCIATE":
		return ddl
	case "FLASHBACK":
		if to := topLevelIndex(toks, "TO"); next == "TABLE" && to >= 0 && to+2 < len(toks) && word(toks[to+1]) == "BEFORE" && word(toks[to+2]) == "DROP" {
			return ddl // brings a dropped table back
		}
		ddl.Dangerous, ddl.Reason = true, "FLASHBACK rewinds the table or database to an earlier point, losing the changes made since"
		return ddl
	case "PURGE":
		ddl.Dangerous, ddl.Reason = true, "PURGE permanently removes dropped objects from the recycle bin"
		return ddl
	case "COMMIT", "ROLLBACK":
		if next == "FORCE" || next == "WORK" && len(toks) > 2 && word(toks[2]) == "FORCE" {
			return write // ends an in-doubt distributed transaction
		}
		return Analysis{Class: Transaction, Verb: verb}
	case "SAVEPOINT":
		return Analysis{Class: Transaction, Verb: verb}
	case "SET":
		switch next {
		case "TRANSACTION", "CONSTRAINT", "CONSTRAINTS":
			return Analysis{Class: Transaction, Verb: verb}
		case "ROLE":
			return Analysis{Class: Session, Verb: verb}
		}
		return write // SQL*Plus's SET, which the server does not run
	case "EXPLAIN":
		// EXPLAIN PLAN inserts rows into PLAN_TABLE, or the table its INTO
		// names; a READ ONLY transaction refuses it.
		return write
	case "EXECUTE":
		if next == "IMMEDIATE" {
			return oracleImmediateDanger(toks[2:], write, r)
		}
	case "FORALL":
		// FORALL i IN a .. b [SAVE EXCEPTIONS] runs one DML statement.
		for j := 1; j < len(toks); j++ {
			switch word(toks[j]) {
			case "INSERT", "UPDATE", "DELETE", "MERGE", "EXECUTE":
				a := classifyOracleVerb(toks[j:], r)
				a.Verb = verb
				return a
			}
		}
		return write
	}
	return oracleCallDanger(toks, write, r)
}

// classifyOracleAlter classifies an ALTER: ALTER SESSION changes the
// session, but for its settings that write trace files on the server
// (EVENTS, SQL_TRACE), set a hidden parameter ("_name"), or let it change
// a logical standby's tables (DISABLE GUARD); ALTER SYSTEM changes the
// instance; any other changes the schema, and is dangerous when it drops,
// truncates, exchanges a partition, or sets columns unused, which loses
// them as dropping does.
func classifyOracleAlter(toks []Token, r reading) Analysis {
	write := Analysis{Class: Write, Verb: "ALTER"}
	next := ""
	if len(toks) > 1 {
		next = word(toks[1])
	}
	switch next {
	case "SESSION":
		if len(toks) > 3 && word(toks[2]) == "DISABLE" && word(toks[3]) == "GUARD" {
			return write
		}
		for _, t := range toks[2:] {
			name := strings.ToUpper(oracleNameOf(t))
			if name == "EVENTS" || name == "SQL_TRACE" || strings.HasPrefix(name, "_") {
				return write
			}
		}
		return Analysis{Class: Session, Verb: "ALTER"}
	case "SYSTEM":
		return write
	}
	a := classifyVerb(toks, Generic, r)
	if a.Dangerous {
		return a
	}
	dep := depths(toks)
	for i := 1; i+1 < len(toks); i++ {
		if dep[i] > 0 {
			continue
		}
		switch w, next := word(toks[i]), word(toks[i+1]); {
		case w == "SET" && next == "UNUSED":
			a.Dangerous, a.Reason = true, "ALTER TABLE ... SET UNUSED makes the columns unreachable, losing their data as dropping them does"
		case w == "EXCHANGE" && (next == "PARTITION" || next == "SUBPARTITION"):
			a.Dangerous, a.Reason = true, "ALTER TABLE ... EXCHANGE PARTITION moves the partition's rows out of the table"
		case w == "TRUNCATE" && next == "SUBPARTITION":
			a.Dangerous, a.Reason = true, "ALTER TABLE ... TRUNCATE SUBPARTITION deletes the subpartition's rows"
		}
	}
	return a
}

// oracleImmediateDanger returns a, dangerous when the SQL that EXECUTE
// IMMEDIATE runs, the strings of toks joined by ||, up to its INTO, USING,
// RETURNING or BULK COLLECT, is.
func oracleImmediateDanger(toks []Token, a Analysis, r reading) Analysis {
	dep := depths(toks)
	end := len(toks)
scan:
	for i, t := range toks {
		if dep[i] == 0 {
			switch word(t) {
			case "INTO", "USING", "RETURNING", "RETURN", "BULK":
				end = i
				break scan
			}
		}
	}
	if end == 0 {
		return a
	}
	if inner, ok := codeDanger(executedText(unwrapParens(toks[:end]), Oracle, r.q), Oracle, r.deeper()); ok {
		a.Dangerous, a.Reason = true, heldReason(r, "the SQL it runs is dangerous: ", inner)
	}
	return a
}

// oracleCallDanger returns a, dangerous when toks, after any CALL, EXEC
// or EXECUTE, call one of oracleCodeCalls whose string arguments, each read
// as the strings joined by ||, in any parentheses, hold dangerous SQL: those
// passed by position, and the one oracleCodeCalls names passed by name.
func oracleCallDanger(toks []Token, a Analysis, r reading) Analysis {
	if len(toks) > 0 {
		switch word(toks[0]) {
		case "CALL", "EXEC", "EXECUTE":
			toks = toks[1:]
		}
	}
	open := 0
	var parts []string
	for open < len(toks) {
		name := oracleNameOf(toks[open])
		if name == "" {
			return a
		}
		parts = append(parts, name)
		if open+1 < len(toks) && isPunct(toks[open+1], ".") {
			open += 2
			continue
		}
		open++
		break
	}
	if len(parts) < 2 || open >= len(toks) || !isPunct(toks[open], "(") {
		return a
	}
	code, ok := oracleCodeCalls[parts[len(parts)-2]+"."+parts[len(parts)-1]]
	if !ok {
		return a
	}
	end := skipParens(toks, open)
	args := toks[open+1 : max(end-1, open+1)]
	dep := depths(args)
	if code == "value" && !oracleSetsAction(args, dep, r) {
		return a
	}
	start := 0
	for i := 0; i <= len(args); i++ {
		if i < len(args) && !(dep[i] == 0 && isPunct(args[i], ",")) {
			continue
		}
		arg := args[start:i]
		if len(arg) >= 3 && isOperator(arg[1], "=") && isOperator(arg[2], ">") {
			if oracleNameOf(arg[0]) != code {
				arg = nil
			} else {
				arg = arg[3:]
			}
		}
		if arg = unwrapParens(arg); len(arg) > 0 && arg[0].Kind == String {
			if inner, ok := codeDanger(executedText(arg, Oracle, r.q), Oracle, r.deeper()); ok {
				a.Dangerous, a.Reason = true, heldReason(r, "the SQL it runs is dangerous: ", inner)
				return a
			}
		}
		start = i + 1
	}
	return a
}

// oracleSetsAction reports whether DBMS_SCHEDULER.SET_ATTRIBUTE's
// arguments set a job's or a program's action, the attribute named
// second or by attribute =>; any other attribute's value is not code.
func oracleSetsAction(args []Token, dep []int, r reading) bool {
	start, position := 0, 0
	for i := 0; i <= len(args); i++ {
		if i < len(args) && !(dep[i] == 0 && isPunct(args[i], ",")) {
			continue
		}
		arg := args[start:i]
		start = i + 1
		position++
		if len(arg) >= 3 && isOperator(arg[1], "=") && isOperator(arg[2], ">") {
			if oracleNameOf(arg[0]) != "attribute" {
				continue
			}
			arg = arg[3:]
		} else if position != 2 {
			continue
		}
		if arg = unwrapParens(arg); len(arg) == 0 || arg[0].Kind != String {
			return false
		}
		switch strings.ToLower(strings.TrimSpace(executedText(arg, Oracle, r.q))) {
		case "job_action", "program_action":
			return true
		}
		return false
	}
	return false
}
