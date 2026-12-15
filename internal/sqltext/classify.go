package sqltext

import (
	"fmt"
	"slices"
	"strings"
)

// Class is the effect category of a statement.
type Class int

const (
	Read Class = iota
	Write
	DDL
	Transaction
	Session
)

// Analysis is the safety classification of one statement.
type Analysis struct {
	Class            Class
	Verb             string
	Dangerous        bool
	DisablesReadOnly bool
	Reason           string
}

var verbClasses = map[string]Class{}

func init() {
	groups := map[Class]string{
		Read:        "SELECT SHOW DESCRIBE DESC EXPLAIN VALUES TABLE WITH SUMMARIZE PIVOT UNPIVOT HELP FETCH MOVE CLOSE",
		Write:       "INSERT UPDATE DELETE MERGE REPLACE UPSERT COPY LOAD CALL DO EXEC EXECUTE OPTIMIZE VACUUM ANALYZE ANALYSE REINDEX CLUSTER REFRESH LOCK IMPORT KILL SYSTEM",
		DDL:         "CREATE ALTER DROP TRUNCATE RENAME GRANT REVOKE COMMENT ATTACH DETACH EXCHANGE UNDROP",
		Transaction: "BEGIN START COMMIT END ROLLBACK ABORT SAVEPOINT RELEASE",
		Session:     "SET RESET USE LISTEN UNLISTEN DISCARD DEALLOCATE PREPARE",
	}
	for c, verbs := range groups {
		for _, v := range strings.Fields(verbs) {
			verbClasses[v] = c
		}
	}
}

// Classify reports the class, leading verb and danger of one statement.
// Text holding more than one statement, as the splitter sees it, is
// classified by its first and marked dangerous: if the splitter missed a
// boundary, the rest still reaches the server.
//
// As a backstop for a BEGIN or END the splitter took for a body's when it
// was a name, text whose routine body holds a ';' is also marked so when
// that body closes anywhere but at the end of its statement (after
// nothing but a MySQL label) or at an END that follows no ';'.
//
// A statement also keeps the danger of the code it holds: a PostgreSQL DO
// block's or routine's body quoted as a string, the strings EXECUTE runs
// there, a rule's action and the statement PREPARE prepares.
//
// A session or server setting can change where a string ends, so the text
// is read under each quoting rule its engine can switch to, and the
// strictest reading counts.
//
// T-SQL needs no ';' between statements, so a T-SQL statement as the
// splitter sees it is a batch read as every statement it holds
// (classifyTSQL).
//
// An Oracle PL/SQL block is a write that keeps the danger of what it
// holds, the SQL its EXECUTE IMMEDIATE runs too; an Oracle statement
// holding full-width punctuation outside quotes, which the server reads
// as ASCII punctuation, is a dangerous write (oraclePunctuation).
func Classify(stmt string, d Dialect) Analysis {
	return classifyEachQuoting(stmt, d, false)
}

// ClassifyExecutable is Classify of what MySQL runs: its executable
// comments unwrapped as each quoting rule reads where strings end, and
// those a server may skip, by its version or as MySQL skips MariaDB's,
// read skipped too. Other dialects have none.
func ClassifyExecutable(stmt string, d Dialect) Analysis {
	return classifyEachQuoting(stmt, d, HasExecutableComments(d))
}

// TokenizeExecutable is Tokenize of each reading ClassifyExecutable
// takes of stmt, the default first: under each quoting rule, MySQL's
// executable comments unwrapped, or skipped, as a server reads them.
func TokenizeExecutable(stmt string, d Dialect) [][]Token {
	var out [][]Token
	for _, q := range quotingVariants(d, stmt) {
		texts := []string{stmt}
		if HasExecutableComments(d) {
			texts, _ = executableReadings(stmt, q)
		}
		for _, text := range texts {
			out = append(out, tokenizeQuoted(text, d, q))
		}
	}
	return out
}

// classifyEachQuoting classifies stmt under each of quotingVariants, each
// of its executableReadings when unwrap is set, and returns the
// strictest of each part: the highest class any reading gives, with its
// verb, and the danger any reading finds, with its reason, as the policy
// reads the class and the danger apart. The default reading wins a tie.
func classifyEachQuoting(stmt string, d Dialect, unwrap bool) Analysis {
	var strictest Analysis
	first, tooMany := true, false
	for _, q := range quotingVariants(d, stmt) {
		texts := []string{stmt}
		if unwrap {
			var many bool
			texts, many = executableReadings(stmt, q)
			tooMany = tooMany || many
		}
		for _, text := range texts {
			a := classifyQuoted(text, d, q)
			if first {
				strictest, first = a, false
				continue
			}
			strictest = raise(strictest, a, raising{verb: true})
		}
	}
	if tooMany && !strictest.Dangerous {
		strictest.Dangerous = true
		strictest.Reason = fmt.Sprintf("its executable comments name more than %d server versions or %d TiDB feature lists, which are not all read", maxExecutableVersions, maxExecutableFeatureLists)
	}
	return strictest
}

// quotingVariants lists the quoting rules d can be switched to that could
// read stmt differently, the default first: PostgreSQL's
// standard_conforming_strings off, MySQL's NO_BACKSLASH_ESCAPES and
// ANSI_QUOTES. Only a '\' or, for ANSI_QUOTES, a '"' can make them differ.
func quotingVariants(d Dialect, stmt string) []quoting {
	def := defaultQuoting(d)
	out := []quoting{def}
	backslash, double := strings.Contains(stmt, `\`), strings.Contains(stmt, `"`)
	switch d {
	case Postgres:
		if backslash {
			out = append(out, quoting{backslashes: true})
		}
	case MySQL:
		if backslash {
			out = append(out, quoting{backslashes: false})
		}
		if double {
			out = append(out, quoting{backslashes: true, ansiQuotes: true})
		}
		if backslash && double {
			out = append(out, quoting{backslashes: false, ansiQuotes: true})
		}
	}
	return out
}

// classRank orders classes by what they change, least first.
func classRank(c Class) int {
	switch c {
	case Read:
		return 0
	case Session:
		return 1
	case Transaction:
		return 2
	case Write:
		return 3
	}
	return 4 // DDL
}

// classifyQuoted is Classify under the one quoting rule q.
func classifyQuoted(stmt string, d Dialect, q quoting) Analysis {
	a := classifyStatements(stmt, d, q)
	if classRank(a.Class) < classRank(Write) {
		if reason := unclearSpace(stmt, d, q); reason != "" {
			a.Class, a.Reason = Write, reason
		}
	}
	if d == Oracle && oraclePunctuationOutsideQuotes(stmt, q) {
		if classRank(a.Class) < classRank(Write) {
			a.Class = Write
		}
		if !a.Dangerous {
			a.Dangerous, a.Reason = true, oraclePunctuationReason
		}
	}
	return a
}

// unclearSpace says why stmt counts as a write for a character outside
// strings, quoted names and comments that d's servers read differently,
// or returns "". DuckDB reads Unicode spaces as spaces where PostgreSQL
// reads them as part of a name, and both are lexed as Postgres; SQL Server
// runs a batch with no ASCII space, as SELECT<U+0001>1, as a call of the
// procedure the whole text names.
func unclearSpace(stmt string, d Dialect, q quoting) string {
	var unclear func(r rune) bool
	var reason string
	switch d {
	case Postgres:
		unclear = func(r rune) bool {
			return r == 0x85 || r == 0xA0 || r == 0x1680 || r == 0x180E || r >= 0x2000 && r <= 0x200D || r == 0x2028 ||
				r == 0x2029 || r == 0x202F || r == 0x205F || r == 0x2060 || r == 0x3000 || r == 0xFEFF
		}
		reason = "it holds a Unicode space outside quotes, which DuckDB reads as a space and PostgreSQL as part of a name"
	case TSQL:
		unclear = func(r rune) bool { return r < 0x20 && !isSpace(byte(r)) || r == 0x200B }
		reason = "it holds a control character or zero-width space outside quotes, which SQL Server may read as part of a procedure's name"
	default:
		return ""
	}
	if !strings.ContainsFunc(stmt, unclear) {
		return ""
	}
	for _, t := range tokenizeQuoted(stmt, d, q) {
		switch t.Kind {
		case String, QuotedIdent, Comment:
			continue
		}
		if strings.ContainsFunc(t.Text, unclear) {
			return reason
		}
	}
	return ""
}

// classifyStatements is classifyQuoted before unclearSpace.
func classifyStatements(stmt string, d Dialect, q quoting) Analysis {
	o := SplitOptions{Mode: SemicolonOnly}
	toks := tokenizeQuoted(stmt, d, q)
	disablesRO := tokensDisableReadOnly(toks, d)
	// resumeAt may overwrite a token of the slice a split is given, so the
	// split without bodies reads a copy taken before the first split.
	unsplit := slices.Clone(toks)
	segs := splitTokens(stmt, toks, d, q, o, true)
	var withoutBodies [][]Token
	split := false
	statementsWithoutBodies := func() [][]Token {
		if !split {
			withoutBodies, split = statementsCode(splitTokens(stmt, unsplit, d, q, o, false)), true
		}
		return withoutBodies
	}
	first, count := statementCode(segs)
	if count == 0 {
		if strings.TrimSpace(stmt) == "" {
			return Analysis{Class: Read, DisablesReadOnly: disablesRO}
		}
		return Analysis{Class: Write, DisablesReadOnly: disablesRO}
	}
	r := newReading(len(stmt), q)
	var a Analysis
	if d == TSQL {
		a = classifyTSQL(first, r)
	} else {
		a = classifyTokens(first, d, r)
	}
	a.DisablesReadOnly = a.DisablesReadOnly || disablesRO
	if count == 1 && d != TSQL {
		for _, seg := range segs {
			if bodyHidesStatement(seg, d) {
				if n := len(statementsWithoutBodies()); n > count {
					count = n
				}
			}
		}
	}
	if count > 1 {
		if a.Class != DDL {
			a.Class = Write
		}
		a.Dangerous = true
		a.Reason = "the text holds more than one statement"
		return a
	}
	if d == TSQL {
		return a // classifyTSQL read every statement of the batch
	}
	// Read as statements, a routine's text keeps the danger of what it
	// holds: the body may be a name the splitter took for one. So does an
	// Oracle PL/SQL block's.
	if !a.Dangerous {
		if stmts := statementsWithoutBodies(); len(stmts) > 1 {
			if inner, ok := dangerInside(stmts, d, r); ok {
				holder := routineHolds
				if d == Oracle && (a.Verb == "BEGIN" || a.Verb == "DECLARE") {
					holder = plsqlBlockHolds
				}
				a.Dangerous = true
				a.Reason = holder + inner.Reason
			}
		}
	}
	return a
}

// statementsCode returns the significant tokens of each statement in segs.
func statementsCode(segs []segment) [][]Token {
	var out [][]Token
	for _, seg := range segs {
		if seg.directive {
			continue
		}
		toks := seg.toks
		if seg.delimited {
			toks = toks[:len(toks)-1]
		}
		code := make([]Token, 0, len(toks))
		for _, t := range toks {
			if t.Significant() {
				code = append(code, t)
			}
		}
		if len(code) > 0 {
			out = append(out, code)
		}
	}
	return out
}

// statementCode returns the significant tokens of the first statement in
// segs and the number of statements.
func statementCode(segs []segment) (first []Token, count int) {
	stmts := statementsCode(segs)
	if len(stmts) == 0 {
		return nil, 0
	}
	return stmts[0], len(stmts)
}

// bodyHidesStatement reports whether the first routine body in seg closes
// where no routine body can: at an END that follows no ';', or with more
// than a MySQL label after it before the statement ends.
func bodyHidesStatement(seg segment, d Dialect) bool {
	if seg.bodyEnd < 0 {
		return false
	}
	if !bodyCloseFollowsStatement(seg.toks, seg.bodyEnd) {
		return true
	}
	var after []Token
	for _, t := range seg.toks[seg.bodyEnd+1:] {
		if t.Significant() {
			after = append(after, t)
		}
	}
	if len(after) == 0 {
		return false
	}
	label := d == MySQL && len(after) == 1 && (word(after[0]) != "" || after[0].Kind == QuotedIdent)
	return !label
}

func classifyTokens(toks []Token, d Dialect, r reading) Analysis {
	if a, over := classifyOverLimit(toks, r); over {
		return a
	}
	for len(toks) > 0 && isPunct(toks[0], "(") {
		toks = toks[1:]
	}
	if len(toks) == 0 {
		return Analysis{Class: Write}
	}
	a := classifyVerb(toks, d, r)
	switch word(toks[0]) {
	case "EXPLAIN", "DESC", "DESCRIBE":
		// Plain EXPLAIN runs nothing; EXPLAIN ANALYZE classified its
		// statement, calls included.
		return a
	}
	if d == Postgres && word(toks[0]) != "WITH" { // WITH classified its parts
		a = withBracketStatements(a, toks, d, r)
	}
	// A SET runs the calls in the values it gives variables.
	if a.Class == Read || a.Class == Session && word(toks[0]) == "SET" {
		if fn := sideEffectCall(toks, d); fn != "" {
			a.Class = Write
			a.Reason = "calls " + fn + ", which has side effects"
		}
	}
	return a
}

// raising says what raise copies from the analysis it raises a to.
type raising struct {
	verb   bool   // b's verb, with b's higher class
	reason bool   // b's reason, with b's higher class, when a has no danger
	prefix string // put before b's danger reason
}

// raise returns a raised to b's class when that is higher, and to b's
// danger when a has none, copying what o asks for.
func raise(a, b Analysis, o raising) Analysis {
	if classRank(b.Class) > classRank(a.Class) {
		a.Class = b.Class
		if o.verb {
			a.Verb = b.Verb
		}
		if o.reason && !a.Dangerous {
			a.Reason = b.Reason
		}
	}
	a.DisablesReadOnly = a.DisablesReadOnly || b.DisablesReadOnly
	return keepDanger(a, b, o.prefix)
}

// keepDanger returns a with b's danger, prefix before its reason, when a
// has none.
func keepDanger(a, b Analysis, prefix string) Analysis {
	if b.Dangerous && !a.Dangerous {
		a.Dangerous, a.Reason = true, prefix+b.Reason
	}
	return a
}
