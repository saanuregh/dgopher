// Package safety is the write-safety policy: which statements and Redis
// commands run, which ask the user first, and which are refused, by the
// connection's environment.
package safety

import (
	"fmt"

	"dgopher/internal/db"
	"dgopher/internal/sqltext"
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

func verbOf(a sqltext.Analysis) string {
	if a.Verb == "" {
		return "This statement"
	}
	return a.Verb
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
