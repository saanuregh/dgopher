package sqltext

import (
	"strings"
)

// readOnlyPragmas are the SQLite and DuckDB pragmas that only report.
var readOnlyPragmas = setOf("table_info table_xinfo index_list index_info index_xinfo foreign_key_list database_list compile_options function_list pragma_list collation_list module_list table_list show_tables show_tables_expanded database_size version storage_info")

// analyzedVerbs are the statements MariaDB's ANALYZE runs and reports on.
var analyzedVerbs = setOf("SELECT WITH INSERT REPLACE UPDATE DELETE")

// classifyVerb classifies one statement by its first word, as d reads it.
func classifyVerb(toks []Token, d Dialect, r reading) Analysis {
	switch d {
	case TSQL:
		return classifyTSQLVerb(toks, r)
	case Oracle:
		return classifyOracleVerb(toks, r)
	}
	verb := word(toks[0])
	if verb == "" {
		return Analysis{Class: Write, Verb: strings.ToUpper(toks[0].Text)}
	}
	next := ""
	if len(toks) > 1 {
		next = word(toks[1])
	}
	write := Analysis{Class: Write, Verb: verb}
	switch verb {
	case "WITH":
		return classifyWith(toks, d, r)
	case "EXPLAIN", "DESC", "DESCRIBE":
		return classifyExplain(toks, d, r)
	case "ANALYZE":
		if a, ok := classifyMariaDBAnalyze(toks, d, r); ok {
			return a
		}
	case "EXISTS", "CHECK", "CHECKSUM":
		if d == ClickHouse || next == "TABLE" {
			return Analysis{Class: Read, Verb: verb}
		}
	case "MOVE":
		// PostgreSQL's MOVE moves a cursor; ClickHouse's moves access
		// entities between storages.
		if d != Postgres {
			return write
		}
	case "SELECT", "TABLE", "VALUES", "FROM":
		return classifyQuery(toks, d, verb)
	case "RESET":
		// RESET MASTER, REPLICA, PERSIST and the like change server state,
		// as CockroachDB's RESET CLUSTER SETTING does.
		if d == MySQL || next == "CLUSTER" || d == Postgres && (setsFile(toks) || changesUnsafeSetting(toks)) {
			return write
		}
	case "SET":
		if setChangesServer(toks, d, r) {
			return write
		}
	case "DO":
		// MySQL's DO only evaluates expressions.
		if d == Postgres {
			if inner, ok := doDanger(toks[1:], d, r); ok {
				return Analysis{Class: Write, Verb: verb, Dangerous: true, Reason: heldReason(r, "the DO block's code is dangerous: ", inner)}
			}
		}
	case "START":
		if next == "TRANSACTION" {
			return Analysis{Class: Transaction, Verb: verb}
		}
		return write
	case "COMMIT", "ROLLBACK":
		if next == "PREPARED" {
			return write
		}
	case "DECLARE":
		if d == Postgres {
			if a, ok := classifyCursor(toks, depths(toks), d, r); ok {
				return a
			}
		}
	case "PRAGMA":
		if readOnlyPragma(toks) {
			return Analysis{Class: Read, Verb: verb}
		}
		return write
	case "PREPARE":
		return classifyPrepare(toks, d, r)
	case "UPDATE", "DELETE":
		return classifyRowChange(toks, verb)
	case "CREATE":
		if a, ok := classifyCreate(toks, d, r); ok {
			return a
		}
	case "REPLACE":
		if next == "TABLE" { // ClickHouse
			return Analysis{Class: DDL, Verb: verb, Dangerous: true, Reason: "REPLACE TABLE replaces the table and its rows"}
		}
	case "DROP":
		obj := "object"
		if next != "" {
			obj = strings.ToLower(next)
		}
		return Analysis{Class: DDL, Verb: verb, Dangerous: true, Reason: "DROP permanently removes the " + obj + " and its data"}
	case "TRUNCATE":
		return Analysis{Class: DDL, Verb: verb, Dangerous: true, Reason: "TRUNCATE deletes every row"}
	case "ALTER":
		return classifyAlter(toks, d)
	}
	if c, ok := verbClasses[verb]; ok {
		return Analysis{Class: c, Verb: verb}
	}
	return write
}

// classifyCommonVerb is classifyVerb under the rules every dialect but
// T-SQL and Oracle shares. classifyTSQLVerb and classifyOracleVerb use it
// for the statements they read as the others do, so a rule written for
// Generic alone changes theirs too.
func classifyCommonVerb(toks []Token, r reading) Analysis {
	return classifyVerb(toks, Generic, r)
}

// classifyMariaDBAnalyze classifies MariaDB's ANALYZE [FORMAT=JSON]
// <statement>, which runs the statement, by that statement; ok is false
// for any other ANALYZE.
func classifyMariaDBAnalyze(toks []Token, d Dialect, r reading) (Analysis, bool) {
	if d != MySQL {
		return Analysis{}, false
	}
	i := 1
	if i+2 < len(toks) && word(toks[i]) == "FORMAT" && toks[i+1].Text == "=" {
		i += 3
	}
	if i < len(toks) && (analyzedVerbs[word(toks[i])] || isPunct(toks[i], "(")) {
		return classifyTokens(toks[i:], d, r.nested()), true
	}
	return Analysis{}, false
}

// classifyQuery classifies SELECT, TABLE, VALUES and DuckDB's FROM-first
// SELECT: a read, unless it locks the rows it reads or stores rows.
func classifyQuery(toks []Token, d Dialect, verb string) Analysis {
	read, write := Analysis{Class: Read, Verb: verb}, Analysis{Class: Write, Verb: verb}
	if verb == "FROM" {
		dep := depths(toks)
		// Anything that stores rows is a write.
		for _, w := range []string{"INTO", "INSERT", "UPDATE", "DELETE"} {
			if topLevelIndexAt(toks, dep, w) >= 0 {
				return write
			}
		}
		return read
	}
	if locks(toks) {
		// Its rows stay locked while the result is open, as for a write.
		return write
	}
	for i, t := range toks {
		if word(t) != "INTO" {
			continue
		}
		// MySQL "INTO @var" only sets a user variable; any other INTO
		// (OUTFILE, DUMPFILE, a table, or a system variable) is a write.
		if d == MySQL && i+1 < len(toks) && toks[i+1].Kind == Param &&
			strings.HasPrefix(toks[i+1].Text, "@") && !strings.HasPrefix(toks[i+1].Text, "@@") {
			continue
		}
		return write
	}
	return read
}

// setChangesServer reports whether a SET changes more than the session's
// settings, as a write does.
func setChangesServer(toks []Token, d Dialect, r reading) bool {
	// SET @x = (SELECT … FOR UPDATE) locks the rows its subquery reads.
	return setsServerState(toks, depths(toks)) || locks(toks) || d == Postgres && (setsFile(toks) || searchesInternalSchema(toks, r.q) || changesUnsafeSetting(toks))
}

// classifyPrepare classifies PREPARE TRANSACTION, or PREPARE of a
// statement, which keeps that statement's danger.
func classifyPrepare(toks []Token, d Dialect, r reading) Analysis {
	if len(toks) > 1 && word(toks[1]) == "TRANSACTION" {
		return Analysis{Class: Transaction, Verb: "PREPARE"}
	}
	a := Analysis{Class: Session, Verb: "PREPARE"}
	if inner, ok := preparedDanger(toks, d, r); ok {
		a.Dangerous, a.Reason = true, heldReason(r, "the statement it prepares is dangerous: ", inner)
	}
	return a
}

// classifyRowChange classifies UPDATE and DELETE: dangerous without a
// WHERE, or with one that is always true.
func classifyRowChange(toks []Token, verb string) Analysis {
	a := Analysis{Class: Write, Verb: verb}
	dep := depths(toks)
	where := topLevelIndexAt(toks, dep, "WHERE")
	if where < 0 {
		a.Dangerous = true
		a.Reason = verb + " without WHERE affects every row"
		return a
	}
	end := len(toks)
	for _, w := range whereEnds {
		if i := topLevelIndexAt(toks[where+1:], dep[where+1:], w); i >= 0 {
			end = min(end, where+1+i)
		}
	}
	if alwaysTrue(toks[where+1 : end]) {
		a.Dangerous = true
		a.Reason = verb + " whose WHERE is always true affects every row"
	}
	return a
}

// classifyCreate classifies the CREATE statements that are dangerous: one
// that replaces a table, and on PostgreSQL a rule or routine holding
// dangerous code. ok is false for any other CREATE.
func classifyCreate(toks []Token, d Dialect, r reading) (Analysis, bool) {
	if len(toks) > 3 && word(toks[1]) == "OR" && word(toks[2]) == "REPLACE" && replacesTable(toks[3:]) {
		return Analysis{Class: DDL, Verb: "CREATE", Dangerous: true, Reason: "CREATE OR REPLACE TABLE replaces the table and its rows"}, true
	}
	if d != Postgres {
		return Analysis{}, false
	}
	if action, ok := ruleAction(toks); ok {
		if inner := classifyTokens(action, d, r.nested()); inner.Dangerous {
			return Analysis{Class: DDL, Verb: "CREATE", Dangerous: true, Reason: heldReason(r, "the rule's action is dangerous: ", inner)}, true
		}
	} else if routineHeader(toks) {
		if inner, ok := routineDanger(toks, d, r); ok {
			return Analysis{Class: DDL, Verb: "CREATE", Dangerous: true, Reason: heldReason(r, routineHolds, inner)}, true
		}
	}
	return Analysis{}, false
}

// classifyAlter classifies ALTER: DDL, dangerous when it drops a part of
// the object, truncates a partition, or on ClickHouse rewrites or loses
// rows. The last reason found is kept.
func classifyAlter(toks []Token, d Dialect) Analysis {
	a := Analysis{Class: DDL, Verb: "ALTER"}
	dep := depths(toks)
	if topLevelIndexAt(toks, dep, "DROP") >= 0 {
		a.Dangerous = true
		a.Reason = "ALTER ... DROP removes a column, constraint or other part of the object and may lose data"
	}
	if i := topLevelIndexAt(toks, dep, "TRUNCATE"); i >= 0 && i+1 < len(toks) && word(toks[i+1]) == "PARTITION" {
		a.Dangerous = true
		a.Reason = "ALTER ... TRUNCATE PARTITION deletes the partition's rows"
	}
	if d == ClickHouse {
		for _, m := range []string{"DELETE", "UPDATE"} {
			if topLevelIndexAt(toks, dep, m) >= 0 {
				a.Dangerous = true
				a.Reason = "ALTER TABLE ... " + m + " is a ClickHouse mutation that rewrites table data and cannot be rolled back"
			}
		}
		if why := clickHouseLoses(toks, dep); why != "" {
			a.Dangerous = true
			a.Reason = why
		}
	}
	return a
}

// locks reports whether a SELECT locks the rows it reads, in a subquery
// too: FOR UPDATE, FOR NO KEY UPDATE, FOR SHARE, FOR KEY SHARE, or
// MySQL's LOCK IN SHARE MODE.
func locks(toks []Token) bool {
	for i := 0; i+1 < len(toks); i++ {
		switch w, next := word(toks[i]), word(toks[i+1]); {
		case w == "FOR" && (next == "UPDATE" || next == "SHARE" || next == "NO" || next == "KEY"):
			return true
		case w == "LOCK" && next == "IN":
			return true
		}
	}
	return false
}

// clickHouseLoses says how a ClickHouse ALTER loses rows or values, ""
// when it does not: clearing a column, a TTL that expires rows, or a
// partition replaced, moved away or detached.
func clickHouseLoses(toks []Token, dep []int) string {
	for i := 1; i+1 < len(toks); i++ {
		if dep[i] > 0 {
			continue
		}
		switch w, next := word(toks[i]), word(toks[i+1]); {
		case w == "CLEAR" && next == "COLUMN":
			return "ALTER TABLE ... CLEAR COLUMN deletes the column's values"
		case w == "MODIFY" && next == "TTL":
			return "ALTER TABLE ... MODIFY TTL deletes the rows it expires"
		case w == "MATERIALIZE" && next == "TTL":
			return "ALTER TABLE ... MATERIALIZE TTL deletes the rows it expires"
		case (w == "REPLACE" || w == "DETACH") && (next == "PARTITION" || next == "PART"),
			w == "MOVE" && (next == "PARTITION" || next == "PART") && toTable(toks[i+2:]):
			return "ALTER TABLE ... " + w + " " + next + " takes the partition's rows out of the table"
		}
	}
	return ""
}

// replacesTable reports whether what follows CREATE OR REPLACE is a
// table, temporary or not.
func replacesTable(toks []Token) bool {
	if w := word(toks[0]); (w == "TEMP" || w == "TEMPORARY") && len(toks) > 1 {
		toks = toks[1:]
	}
	return word(toks[0]) == "TABLE"
}

// toTable reports whether TO TABLE follows: a partition moved to another
// table, rather than to a disk or a volume.
func toTable(toks []Token) bool {
	for i := 0; i+1 < len(toks); i++ {
		if word(toks[i]) == "TO" {
			return word(toks[i+1]) == "TABLE"
		}
	}
	return false
}

// setsServerState reports whether a SET changes more than the session: MySQL
// GLOBAL, PERSIST and PERSIST_ONLY variables, SET PASSWORD and SET DEFAULT
// ROLE, which changes an account, TiDB's SET CONFIG, which configures a
// cluster component, and SET BINDING, which switches a global plan binding,
// and CockroachDB's SET CLUSTER SETTING.
func setsServerState(toks []Token, dep []int) bool {
	if len(toks) > 1 {
		switch word(toks[1]) {
		case "PASSWORD", "CONFIG", "BINDING", "CLUSTER":
			return true
		}
	}
	if len(toks) > 2 && word(toks[1]) == "DEFAULT" && word(toks[2]) == "ROLE" {
		return true
	}
	for i := 1; i < len(toks); i++ {
		t := toks[i]
		if t.Kind == Param {
			low := strings.ToLower(t.Text)
			for _, p := range []string{"@@global.", "@@persist.", "@@persist_only."} {
				if strings.HasPrefix(low, p) {
					return true
				}
			}
		}
		if dep[i] > 0 || !(i == 1 || isPunct(toks[i-1], ",")) {
			continue
		}
		switch word(t) {
		case "GLOBAL", "PERSIST", "PERSIST_ONLY":
			return true
		}
	}
	return false
}

// classifyCursor classifies Postgres "DECLARE name … CURSOR … FOR query" by
// its query.
func classifyCursor(toks []Token, dep []int, d Dialect, r reading) (Analysis, bool) {
	cursor := -1
	for i := 2; i < len(toks); i++ {
		if dep[i] > 0 {
			return Analysis{}, false
		}
		w := word(toks[i])
		if w == "" {
			return Analysis{}, false
		}
		if cursor < 0 && w == "CURSOR" {
			cursor = i
		} else if cursor >= 0 && w == "FOR" {
			if i+1 >= len(toks) {
				return Analysis{}, false
			}
			a := classifyTokens(toks[i+1:], d, r.nested())
			a.Verb = "DECLARE"
			return a, true
		}
	}
	return Analysis{}, false
}

// readOnlyPragma reports whether toks are "PRAGMA [schema.]name" or
// "PRAGMA [schema.]name(arg)" with name a pragma that only reports.
func readOnlyPragma(toks []Token) bool {
	i := 1
	if i+1 < len(toks) && isPunct(toks[i+1], ".") {
		i += 2
	}
	if i >= len(toks) || !readOnlyPragmas[strings.ToLower(word(toks[i]))] {
		return false
	}
	for _, t := range toks[i+1:] {
		if t.Text == "=" {
			return false
		}
	}
	i++
	if i < len(toks) && isPunct(toks[i], "(") {
		i = skipParens(toks, i)
	}
	return i == len(toks)
}

func higherClass(a, b Class) Class {
	if classRank(b) > classRank(a) {
		return b
	}
	return a
}

func classifyWith(toks []Token, d Dialect, r reading) Analysis {
	i := 1
	if i < len(toks) && word(toks[i]) == "RECURSIVE" {
		i++
	}
	cteClass := Read
	var danger Analysis // the first dangerous CTE body's
	for i < len(toks) {
		// Skip "name [(cols)] AS [NOT] [MATERIALIZED]" up to the CTE body.
		for i < len(toks) && !(isPunct(toks[i], "(") && i > 0 && (word(toks[i-1]) == "AS" || word(toks[i-1]) == "MATERIALIZED")) {
			if isPunct(toks[i], "(") {
				i = skipParens(toks, i)
				continue
			}
			i++
		}
		if i >= len(toks) {
			break
		}
		end := skipParens(toks, i)
		for _, t := range toks[i:end] {
			switch word(t) {
			case "INSERT", "UPDATE", "DELETE", "MERGE":
				cteClass = higherClass(cteClass, Write)
			}
		}
		body := classifyTokens(toks[i+1:max(end-1, i+1)], d, r.nested())
		if body.Class == Write || body.Class == DDL {
			cteClass = higherClass(cteClass, body.Class) // as a body that locks its rows, or holds DDL
		}
		danger = keepDanger(danger, body, "")
		i = skipSearchCycle(toks, end)
		if i < len(toks) && isPunct(toks[i], ",") {
			i++
			continue
		}
		break
	}
	if i >= len(toks) && d == ClickHouse {
		// ClickHouse "WITH <expr> AS name, … SELECT": the main statement
		// is the first SELECT outside parentheses.
		dep := depths(toks)
		for j := 1; j < len(toks); j++ {
			if dep[j] > 0 {
				continue
			}
			switch word(toks[j]) {
			case "INSERT", "UPDATE", "DELETE", "MERGE":
				cteClass = higherClass(cteClass, Write)
			case "SELECT":
				i = j
			}
			if i == j {
				break
			}
		}
	}
	if i >= len(toks) {
		return keepDanger(Analysis{Class: higherClass(Write, cteClass), Verb: "WITH"}, danger, "in a WITH query, ")
	}
	a := classifyTokens(toks[i:], d, r.nested())
	a.Class = higherClass(a.Class, cteClass)
	return keepDanger(a, danger, "in a WITH query, ")
}

// skipSearchCycle returns the index past the Postgres SEARCH and CYCLE
// clauses that may follow a recursive CTE body at i:
// "SEARCH {BREADTH|DEPTH} FIRST BY cols SET col" and
// "CYCLE cols SET col [TO v DEFAULT v] USING col".
func skipSearchCycle(toks []Token, i int) int {
	for i < len(toks) {
		w := word(toks[i])
		if w != "SEARCH" && w != "CYCLE" {
			return i
		}
		j := i + 1
		for j < len(toks) && word(toks[j]) != "SET" {
			if isPunct(toks[j], "(") {
				j = skipParens(toks, j)
				continue
			}
			j++
		}
		j += 2 // SET col
		if w == "CYCLE" {
			skipCycleValue := func(j int, stop string) int {
				for j < len(toks) && !isPunct(toks[j], ",") {
					w := word(toks[j])
					if w == stop || w == "USING" {
						break
					}
					if _, isVerb := verbClasses[w]; isVerb {
						break
					}
					if isPunct(toks[j], "(") {
						j = skipParens(toks, j)
						continue
					}
					j++
				}
				return j
			}
			if j < len(toks) && word(toks[j]) == "TO" {
				j = skipCycleValue(j+1, "DEFAULT")
				if j < len(toks) && word(toks[j]) == "DEFAULT" {
					j = skipCycleValue(j+1, "USING")
				}
			}
			if j < len(toks) && word(toks[j]) == "USING" {
				j += 2
			}
		}
		if j > len(toks) {
			return len(toks)
		}
		i = j
	}
	return i
}

// classifyExplain classifies EXPLAIN, DESC and DESCRIBE: Read, unless
// ANALYZE runs the statement, which is then classified. CockroachDB's
// options may follow ANALYZE too, in parentheses, and its DEBUG keeps a
// statement bundle on the server: a write. Options are names, quoted or
// not; a U& name, or a UESCAPE, counts as every option.
func classifyExplain(toks []Token, d Dialect, r reading) Analysis {
	read := Analysis{Class: Read, Verb: word(toks[0])}
	i := 1
	analyze, debug := false, false
	options := func(i int) int {
		end := skipParens(toks, i)
		for j := i + 1; j < end; j++ {
			name := ""
			switch t := toks[j]; t.Kind {
			case Keyword, Identifier:
				name = strings.ToUpper(t.Text)
			case QuotedIdent:
				if len(t.Text) > 1 && (t.Text[0] == 'U' || t.Text[0] == 'u') && t.Text[1] == '&' {
					name = "UESCAPE" // not decoded: any option
				} else {
					name = strings.ToUpper(DecodeQuoted(t.Text, d))
				}
			}
			switch name {
			case "UESCAPE":
				analyze, debug = true, d == Postgres
			case "ANALYZE", "ANALYSE":
				next := ""
				if j+1 < end {
					next = strings.ToUpper(toks[j+1].Text)
				}
				analyze = next != "FALSE" && next != "OFF" && next != "0"
			case "DEBUG":
				debug = d == Postgres
			}
		}
		return end
	}
	if i < len(toks) && isPunct(toks[i], "(") {
		i = options(i)
	}
	for i < len(toks) {
		w := word(toks[i])
		if w == "ANALYZE" || w == "ANALYSE" {
			analyze = true
			// Options, not a statement in parentheses, as PostgreSQL's
			// EXPLAIN ANALYZE (SELECT …).
			if i+2 < len(toks) && isPunct(toks[i+1], "(") && !isPunct(toks[i+2], "(") {
				if _, isVerb := verbClasses[word(toks[i+2])]; !isVerb {
					i = options(i+1) - 1
				}
			}
		} else if w == "FORMAT" && i+1 < len(toks) {
			// MySQL "FORMAT=TREE" or "FORMAT TREE"; TiDB "FORMAT='brief'".
			j := i + 1
			if toks[j].Text == "=" {
				j++
			} else if _, isVerb := verbClasses[word(toks[j])]; isVerb {
				break
			}
			if j >= len(toks) || word(toks[j]) == "" && toks[j].Kind != String {
				break
			}
			i = j
		} else if w != "VERBOSE" && w != "EXTENDED" && w != "PARTITIONS" {
			break
		}
		i++
	}
	if debug {
		return Analysis{Class: Write, Verb: read.Verb, Reason: "EXPLAIN with DEBUG keeps a statement bundle on the server"}
	}
	if !analyze || i >= len(toks) {
		return read
	}
	inner := classifyTokens(toks[i:], d, r.nested())
	if inner.Class == Read && !inner.Dangerous {
		return read
	}
	return inner
}
