// Package safety is the write-safety policy: which statements and Redis
// commands run, which ask the user first, and which are refused, by the
// connection's environment.
package safety

import (
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
	"dgopher/internal/storage"
)

// Verdict is what the safety policy says of statements about to run.
type Verdict struct {
	// Blocked refuses them, with why.
	Blocked string
	// Confirm asks the user first, with reasons.
	Confirm bool
	Reasons []string
	// TypeName asks the user to type the connection's name, for what
	// cannot be undone on production.
	TypeName bool
	// TypeWhat is the name TypeName asks for when it is not the
	// connection's: a production storage credential's, for a write to
	// its bucket. "" is the connection's.
	TypeWhat string
	// Writes reports statements that change data or schema, which open a
	// transaction first in manual-commit mode; those that cannot run in
	// one, as VACUUM, do not count.
	Writes bool
}

// Statement is a statement with what the lexer makes of it.
type Statement struct {
	SQL      string
	Analysis sqltext.Analysis
	// Start is where the statement starts in its editor, for errors to
	// point into it; -1 when it did not come from one.
	Start int
	// Skip counts the bytes the app put before the editor's text, as
	// EXPLAIN, which an error's position counts too.
	Skip int
	// Args are the values of its parameters, and Shown lists them.
	Args  []any
	Shown string
	// Typed is the statement as written, when binding its parameters
	// changed it: wrote ${var} values into it, or turned :name into the
	// engine's placeholder.
	Typed string
	// analyzed is set only by Analyze and batchParts. The zero Analysis
	// reads as a read, so ReviewSQL refuses a statement built any other
	// way rather than trust it.
	analyzed bool
}

func Analyze(cfg *db.Config, stmts []string) []Statement {
	d := Dialect(cfg.Engine)
	out := make([]Statement, len(stmts))
	for i, s := range stmts {
		out[i] = Statement{SQL: s, Analysis: sqltext.ClassifyExecutable(s, d), Start: -1, analyzed: true}
	}
	return out
}

// PolicyText is the text the safety policy reads: what the server will
// run, MySQL's executable comments included.
func PolicyText(e db.Engine, sql string) string {
	if r, ok := db.SQL(e); ok && r.ExecutableComments() {
		return sqltext.UnwrapExecutable(sql)
	}
	return sql
}

// ReviewSQL applies the safety policy of a connection to statements:
//
//   - read-only connections refuse whatever writes, as the server does;
//   - what destroys data (DROP, TRUNCATE, UPDATE or DELETE without WHERE)
//     is confirmed everywhere, by typing the connection's name on
//     production;
//   - on production every write and schema change is confirmed;
//   - on staging, schema changes are;
//   - a statement that did not come from Analyze is refused.
func ReviewSQL(cfg *db.Config, stmts []Statement) Verdict {
	var v Verdict
	env := cfg.Env
	for _, s := range stmts {
		if !s.analyzed {
			v.Blocked = "statement was not analyzed"
			return v
		}
		cls := s.Analysis.Class
		mutates := cls == sqltext.Write || cls == sqltext.DDL
		if !v.Writes && WritesInTransaction(cfg.Engine, s) {
			v.Writes = true
		}
		if cfg.ReadOnly {
			if mutates {
				v.Blocked = fmt.Sprintf("%s is read-only: %s statements are not allowed. Edit the connection to allow writes.", cfg.Name, verbOf(s.Analysis))
				return v
			}
			if disablesReadOnly(s.SQL, Dialect(cfg.Engine)) {
				v.Blocked = cfg.Name + " is read-only: the session's read-only setting cannot be changed."
				return v
			}
		}
		if s.Analysis.Dangerous {
			v.Confirm = true
			v.Reasons = append(v.Reasons, s.Analysis.Reason)
			if env == db.Production {
				v.TypeName = true
			}
			continue
		}
		switch {
		case env == db.Production && mutates:
			v.Confirm = true
			v.Reasons = append(v.Reasons, fmt.Sprintf("%s on production", verbOf(s.Analysis)))
		case env == db.Staging && cls == sqltext.DDL:
			v.Confirm = true
			v.Reasons = append(v.Reasons, fmt.Sprintf("%s changes the schema of staging", verbOf(s.Analysis)))
		}
	}
	v.Reasons = dedupe(v.Reasons)
	return v
}

// ReviewStorageWrites applies the policy to the cloud files statements
// write (storage.WriteTargets), by the environment of the storage
// credential that signs each, whatever the connection's own: a write
// under a production credential's scope asks for that credential's name
// typed, one under a staging credential's asks. signer names the
// credential that signs a URL, false for none; nil, as for a connection
// without cloud access, signs nothing.
func ReviewStorageWrites(cfg *db.Config, stmts []Statement, signer func(url string) (name string, env db.Environment, ok bool)) Verdict {
	var v Verdict
	if signer == nil {
		return v
	}
	for _, s := range stmts {
		writer := "COPY"
		if s.Analysis.Verb == "EXPORT" {
			writer = "EXPORT DATABASE"
		}
		for _, url := range storage.WriteTargets(cfg.Engine, PolicyText(cfg.Engine, s.SQL)) {
			name, env, ok := signer(url)
			if !ok || env != db.Production && env != db.Staging {
				continue
			}
			v.Confirm = true
			// A pre-signed URL's signature stays out of the question.
			v.Reasons = append(v.Reasons, fmt.Sprintf("%s writes to %s, signed by %s (%s)", writer, storage.WithoutQuery(url), name, env.Label()))
			if env == db.Production && !v.TypeName {
				v.TypeName, v.TypeWhat = true, name
			}
		}
	}
	v.Reasons = dedupe(v.Reasons)
	return v
}

// ManyRows makes a change, a row at a time, of more rows already there
// than the limit ask on production for the connection's name, as what
// cannot be undone does: so many rows changed are as an UPDATE without
// WHERE. A limit of 0 is none.
func (v *Verdict) ManyRows(cfg *db.Config, rows, limit int) {
	if limit <= 0 || rows <= limit || cfg.Env != db.Production {
		return
	}
	v.Confirm, v.TypeName = true, true
	v.Reasons = append(v.Reasons, fmt.Sprintf("It changes or deletes %d rows already there, more than the %d a change makes without asking (Settings).", rows, limit))
}

// EndsTransaction makes statements that commit the transaction open, as
// MySQL's DDL does without being asked, ask first: Roll Back then cannot
// undo what ran in it before them. So do those that TakesEffectAtOnce,
// which Roll Back cannot undo.
func (v *Verdict) EndsTransaction(cfg *db.Config, stmts []Statement, open bool) {
	if !open {
		return
	}
	for _, s := range stmts {
		if CommitsImplicitly(cfg.Engine, s) {
			v.Confirm = true
			v.Reasons = append(v.Reasons, verbOf(s.Analysis)+" commits the open transaction: Roll Back will not undo what ran before it")
		}
		v.takesEffectAtOnce(cfg.Engine, s)
	}
	v.Reasons = dedupe(v.Reasons)
}

// takesEffectAtOnce makes a statement that TakesEffectAtOnce, run inside
// a transaction, ask first: in a T-SQL batch, by the name of the
// statement of it that does.
func (v *Verdict) takesEffectAtOnce(e db.Engine, s Statement) {
	if !TakesEffectAtOnce(e, s) {
		return
	}
	name := verbOf(s.Analysis)
	if parts := batchParts(e, s); len(parts) > 1 {
		for _, p := range parts {
			if TakesEffectAtOnce(e, p) {
				name = statementName(e, p)
				break
			}
		}
	}
	v.Confirm = true
	reason := name + " takes effect at once: Roll Back will not undo it"
	if OutsideTransaction(e, s.SQL) {
		reason += ", and it should run outside a transaction, as inside one the server refuses it or runs it another way"
	}
	v.Reasons = append(v.Reasons, reason)
}

// outsideAmongWrites makes a T-SQL batch holding a statement that cannot
// run in a transaction and writes besides ask first under manual commit,
// which then opens no transaction for the batch.
func (v *Verdict) outsideAmongWrites(e db.Engine, s Statement) {
	parts := batchParts(e, s)
	name := ""
	writes := false
	for _, p := range parts {
		switch {
		case OutsideTransaction(e, p.SQL):
			if name == "" {
				name = verbOf(p.Analysis)
			}
		case p.Analysis.Class == sqltext.Write || p.Analysis.Class == sqltext.DDL:
			writes = writes || !TakesEffectAtOnce(e, p)
		}
	}
	if name == "" || !writes {
		return
	}
	v.Confirm = true
	v.Reasons = append(v.Reasons, name+" cannot run in a transaction, so manual commit opens none for this batch: "+
		"its other changes take effect at once, and Roll Back will not undo them")
}

// batchParts are the statements of a T-SQL batch, each analyzed
// (sqltext.BatchStatements); of another statement, the statement alone.
func batchParts(e db.Engine, s Statement) []Statement {
	d := Dialect(e)
	texts := sqltext.BatchStatements(PolicyText(e, s.SQL), d)
	if len(texts) == 1 {
		return []Statement{s}
	}
	out := make([]Statement, len(texts))
	for i, text := range texts {
		out[i] = Statement{SQL: text, Analysis: sqltext.ClassifyExecutable(text, d), Start: -1, analyzed: true}
	}
	return out
}

// statementName is a statement's first two words, as UPDATE STATISTICS,
// where its verb alone would read as another statement's.
func statementName(e db.Engine, s Statement) string {
	var words []string
	for _, t := range sqltext.TokenizeFirst(s.SQL, Dialect(e), 2) {
		switch t.Kind {
		case sqltext.Keyword:
			words = append(words, strings.ToUpper(t.Text))
		case sqltext.Identifier:
			words = append(words, t.Text)
		}
	}
	if len(words) == 0 {
		return verbOf(s.Analysis)
	}
	return strings.Join(words, " ")
}

// EndsRunTransaction is EndsTransaction for statements run with no
// transaction open. It follows the transaction they run in: under manual
// commit, the app opens one before they write and again after a statement
// commits it; under MySQL's autocommit off, the session's as the run
// begins (autocommitOff) or as a SET in the run leaves it, the server
// opens one at the first write; otherwise only a typed BEGIN or START
// TRANSACTION opens one, which holds the statements after it until the
// transaction ends. A
// statement that commits implicitly asks only after a write it commits,
// for before one the transaction holds nothing; one that TakesEffectAtOnce,
// only in a transaction already open.
func (v *Verdict) EndsRunTransaction(cfg *db.Config, stmts []Statement, manual, autocommitOff bool) {
	held := false // a write waits in the transaction
	begun := ""   // the typed statement that began the open transaction
	// False where the engine has no autocommit to turn off
	// (Session.AutocommitOff).
	off := autocommitOff
	for _, s := range stmts {
		switch {
		case CommitsImplicitly(cfg.Engine, s):
			if held {
				v.Confirm = true
				switch {
				case manual:
					v.Reasons = append(v.Reasons, verbOf(s.Analysis)+" commits the writes before it, which manual commit holds in a transaction: Roll Back will not undo them")
				case begun != "":
					v.Reasons = append(v.Reasons, verbOf(s.Analysis)+" commits the writes since "+begun+": rolling back after it will not undo them")
				default:
					v.Reasons = append(v.Reasons, verbOf(s.Analysis)+" commits the writes before it, which autocommit off holds in a transaction: rolling back after it will not undo them")
				}
			}
			held, begun = false, ""
		case CommitsOrRollsBack(cfg.Engine, s):
			held, begun = false, ""
		case WritesInTransaction(cfg.Engine, s):
			held = manual || begun != "" || off
			if held {
				// A T-SQL batch's UPDATE STATISTICS, in the transaction
				// opened for its writes.
				v.takesEffectAtOnce(cfg.Engine, s)
			}
		case held || begun != "":
			v.takesEffectAtOnce(cfg.Engine, s)
		}
		if manual && begun == "" && OutsideTransaction(cfg.Engine, s.SQL) {
			v.outsideAmongWrites(cfg.Engine, s)
		}
		if BeginsTransaction(s) {
			begun = BeginStatement(s.Analysis.Verb)
		}
		if on, ok := db.SetsAutocommit(cfg.Engine, s.SQL); ok {
			off = !on
		}
	}
	v.Reasons = dedupe(v.Reasons)
}

// WritesInTransaction reports whether a statement changes data or schema
// in the transaction manual commit opens for it (Verdict.Writes): not one
// that cannot run in a transaction, as VACUUM, or that TakesEffectAtOnce.
//
// A T-SQL batch is read statement by statement: one holding UPDATE
// STATISTICS writes in the transaction when another of its statements
// does.
func WritesInTransaction(e db.Engine, s Statement) bool {
	if OutsideTransaction(e, s.SQL) {
		return false
	}
	for _, p := range batchParts(e, s) {
		cls := p.Analysis.Class
		if (cls == sqltext.Write || cls == sqltext.DDL) && !TakesEffectAtOnce(e, p) {
			return true
		}
	}
	return false
}

// TakesEffectAtOnce reports whether a statement changes the schema, or
// truncates, at once even inside a transaction, which Roll Back then does
// not undo: on an engine whose schema changes are neither part of the
// transaction (TransactionalDDL) nor commit it (CommitsImplicitly), as
// YugabyteDB's, and MySQL's CREATE TEMPORARY TABLE; and statements of
// any class the engine's rules name, as SQL Server's UPDATE STATISTICS.
func TakesEffectAtOnce(e db.Engine, s Statement) bool {
	r, isSQL := db.SQL(e)
	if !isSQL || !e.Transactions() {
		return false
	}
	return r.TakesEffectAtOnce(PolicyText(e, s.SQL)) ||
		s.Analysis.Class == sqltext.DDL && !e.TransactionalDDL() && !CommitsImplicitly(e, s)
}

// CommitsOrRollsBack reports whether a statement ends the open transaction
// as asked to: COMMIT, END, ROLLBACK or ABORT, AND CHAIN too, but not
// ROLLBACK TO a savepoint, after which the transaction goes on.
func CommitsOrRollsBack(e db.Engine, s Statement) bool {
	if s.Analysis.Class != sqltext.Transaction {
		return false
	}
	ends, _ := db.EndsTransaction(e, PolicyText(e, s.SQL))
	return ends
}

// ControlsOwnTransaction reports a T-SQL batch that writes and begins or
// ends a transaction of its own (ControlsTransaction): a transaction the
// app opened around it ends inside it.
func ControlsOwnTransaction(e db.Engine, s Statement) bool {
	if cls := s.Analysis.Class; cls != sqltext.Write && cls != sqltext.DDL {
		return false
	}
	parts := batchParts(e, s)
	return len(parts) > 1 && slices.ContainsFunc(parts, func(p Statement) bool { return ControlsTransaction(e, p) })
}

// MakesSeveralChanges reports a T-SQL batch holding more than one
// statement that writes, whose rows one count does not tell apart.
func MakesSeveralChanges(e db.Engine, s Statement) bool {
	n := 0
	for _, p := range batchParts(e, s) {
		if cls := p.Analysis.Class; cls == sqltext.Write || cls == sqltext.DDL {
			n++
		}
	}
	return n > 1
}

// CommitsImplicitly reports whether a statement commits the open
// transaction without being asked, as MySQL's DDL does
// (db.CommitsImplicitly), its executable comments read.
func CommitsImplicitly(e db.Engine, s Statement) bool {
	return db.CommitsImplicitly(e, PolicyText(e, s.SQL))
}

// BeginsTransaction reports whether a statement begins a transaction, as
// the classifier reads it: BEGIN or START TRANSACTION.
func BeginsTransaction(s Statement) bool {
	return s.Analysis.Class == sqltext.Transaction && (s.Analysis.Verb == "BEGIN" || s.Analysis.Verb == "START")
}

// ControlsTransaction reports whether a statement begins a transaction or
// ends the open one as asked to (BeginsTransaction, CommitsOrRollsBack).
func ControlsTransaction(e db.Engine, s Statement) bool {
	return CommitsOrRollsBack(e, s) || BeginsTransaction(s)
}

// BeginStatement names the statement a transaction's beginning verb, as
// the classifier reads it, stands for: "BEGIN", "START TRANSACTION", or ""
// for another verb.
func BeginStatement(verb string) string {
	switch verb {
	case "BEGIN":
		return "BEGIN"
	case "START":
		return "START TRANSACTION"
	}
	return ""
}

// Add takes in the verdict of more statements, as one review of them
// all would have given, for statements reviewed as they are read.
func (v *Verdict) Add(w Verdict) {
	if v.Blocked == "" {
		v.Blocked = w.Blocked
	}
	v.Confirm = v.Confirm || w.Confirm
	switch {
	case !w.TypeName:
	case !v.TypeName:
		v.TypeWhat = w.TypeWhat
	case w.TypeWhat == "":
		// One question: the connection's name, which the policy asks
		// for its own reasons, with the buckets' listed beside them.
		v.TypeWhat = ""
	}
	v.TypeName = v.TypeName || w.TypeName
	v.Writes = v.Writes || w.Writes
	v.Reasons = dedupe(append(v.Reasons, w.Reasons...))
}

// Covers reports whether agreeing to v agreed to w as well: it confirms
// no less, and blocks nothing. A typed name covers another's: either is
// the most care a question takes.
func (v Verdict) Covers(w Verdict) bool {
	return w.Blocked == "" && (v.Confirm || !w.Confirm) && (v.TypeName || !w.TypeName)
}

// OutsideTransaction reports whether a statement cannot run in a
// transaction, which manual commit must then not open for it, as the
// engine's rules say: PostgreSQL's VACUUM, CREATE and DROP of a DATABASE
// or a TABLESPACE, ALTER SYSTEM and the CONCURRENTLY forms of index
// commands, SQLite's and DuckDB's VACUUM, and the statements of the
// engines built on PostgreSQL that need it.
func OutsideTransaction(e db.Engine, sql string) bool {
	r, ok := db.SQL(e)
	return ok && r.OutsideTransaction(sql)
}

func verbOf(a sqltext.Analysis) string {
	if a.Verb == "" {
		return "This statement"
	}
	return a.Verb
}

// disablesReadOnly reports whether a statement could turn the session's
// read-only mode off: SET and BEGIN … READ WRITE, set_config(), the
// settings that hold the mode, DuckDB's access_mode among them, and an
// ATTACH's READ_WRITE. It reads the tokens, so that comments and spacing
// between the words hide nothing, under every quoting rule the session
// could be in, as the classifier does.
func disablesReadOnly(sql string, d sqltext.Dialect) bool {
	for _, toks := range sqltext.TokenizeExecutable(sql, d) {
		if tokensDisableReadOnly(toks, d) {
			return true
		}
	}
	return false
}

// tokensDisableReadOnly is disablesReadOnly of one quoting rule's tokens.
func tokensDisableReadOnly(toks []sqltext.Token, d sqltext.Dialect) bool {
	var words []string
	for _, t := range toks {
		switch t.Kind {
		case sqltext.Whitespace, sqltext.Comment:
			continue
		case sqltext.String, sqltext.QuotedIdent:
			words = append(words, strings.ToLower(sqltext.DecodeQuoted(t.Text, d)))
		default:
			words = append(words, strings.ToLower(t.Text))
		}
	}
	for i, w := range words {
		switch {
		// A custom escape character is not decoded: the name could be anything.
		case w == "uescape",
			strings.Contains(w, "read_only"), strings.Contains(w, "readonly"), strings.Contains(w, "query_only"),
			strings.Contains(w, "access_mode"), strings.Contains(w, "read_write"),
			w == "set_config", w == "read" && i+1 < len(words) && words[i+1] == "write":
			return true
		}
	}
	return false
}

// ReviewRedis applies the policy to a Redis command.
func ReviewRedis(cfg *db.Config, kv *db.KV, args []string) Verdict {
	var v Verdict
	if len(args) == 0 {
		return v
	}
	name := strings.ToUpper(args[0])
	if why := db.StatefulCommand(args); why != "" {
		v.Blocked = why
		return v
	}
	readOnly := kv != nil && kv.IsReadOnly(args...)
	if !readOnly {
		v.Writes = true
	}
	if cfg.ReadOnly && !readOnly {
		v.Blocked = fmt.Sprintf("%s is read-only: %s writes. Edit the connection to allow writes.", cfg.Name, name)
		return v
	}
	if risk := db.RiskOf(args); risk != "" {
		v.Confirm = true
		v.Reasons = append(v.Reasons, risk)
		if cfg.Env == db.Production {
			v.TypeName = true
		}
		return v
	}
	if cfg.Env == db.Production && !readOnly {
		v.Confirm = true
		v.Reasons = append(v.Reasons, name+" changes data on production")
	}
	return v
}

func dedupe(xs []string) []string {
	seen := map[string]bool{}
	out := xs[:0]
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// Dialect maps an engine to the lexer's dialect.
func Dialect(e db.Engine) sqltext.Dialect { return db.LexDialect(e) }
