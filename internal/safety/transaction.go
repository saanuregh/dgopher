package safety

import (
	"slices"
	"strings"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
)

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

// takesEffectName names the statement that TakesEffectAtOnce: in a T-SQL
// batch, the batch's own statement that does.
func takesEffectName(e db.Engine, s Statement) string {
	if parts := batchParts(e, s); len(parts) > 1 {
		for _, p := range parts {
			if TakesEffectAtOnce(e, p) {
				return statementName(e, p)
			}
		}
	}
	return verbOf(s.Analysis)
}

// takesEffectAtOnce makes a statement that TakesEffectAtOnce, run inside
// a transaction, ask first: in a T-SQL batch, by the name of the
// statement of it that does.
func (v *Verdict) takesEffectAtOnce(e db.Engine, s Statement) {
	if !TakesEffectAtOnce(e, s) {
		return
	}
	v.Confirm = true
	reason := takesEffectName(e, s) + " takes effect at once: Roll Back will not undo it"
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
	d := db.LexDialect(e)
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
	for _, t := range sqltext.TokenizeFirst(s.SQL, db.LexDialect(e), 2) {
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
		if on, ok := db.SetsAutocommit(cfg.Engine, PolicyText(cfg.Engine, s.SQL)); ok {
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
