package query

import (
	"errors"
	"fmt"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/sqltext"
)

// manualCommit is how a run under manual commit keeps every write in a
// transaction: the app's BEGIN opens one before the first statement that
// runs while a write is still to come, and again after a statement
// commits it, as MySQL's DDL does without being asked.
type manualCommit struct {
	// lastWrite is the last write's index, -1 for none.
	lastWrite int
	// fresh is whether the open transaction is the app's with nothing
	// written in it yet, which a commit keeps nothing of.
	fresh bool
	// reopens is whether the note of an implicit commit said that the
	// next write opens one again.
	reopens bool
}

// newManualCommit finds the last write of a run under manual commit.
// Explain's statement opens none: it is explained, or, analyzed, a read.
func newManualCommit(p *runPlan) manualCommit {
	m := manualCommit{lastWrite: -1}
	if p.manual && p.writes && p.explain == nil {
		for i, s := range p.stmts {
			if safety.WritesInTransaction(p.cfg.Engine, s) {
				m.lastWrite = i
			}
		}
	}
	return m
}

// beforeStatement opens the app's transaction before statement i when a
// write is still to come and none is open; an error, said and audited,
// stops the run.
func (m *manualCommit) beforeStatement(q *Tab, p *runPlan, i int, s safety.Statement) error {
	// Not before a statement that would commit it at once, that cannot
	// run in a transaction, or that takes effect at once, which Roll Back
	// would not undo, but for a T-SQL batch that also writes in it.
	e := p.cfg.Engine
	if i > m.lastWrite || p.sess.Tx() != db.TxNone || safety.CommitsImplicitly(e, s) ||
		safety.OutsideTransaction(e, s.SQL) ||
		!safety.WritesInTransaction(e, s) && safety.TakesEffectAtOnce(e, s) {
		return nil
	}
	err := p.sess.Begin(p.ctx)
	q.a.Record(&p.cfg, audit.Event{Kind: audit.KindStatement, Database: p.database, Statement: db.BeginStatement(e),
		Purpose: purposeManualCommit, Rows: -1, Err: err})
	if err != nil {
		if errors.Is(err, db.ErrSessionReset) {
			p.sessionReset = true
			p.resetSchema, _ = p.sess.CurrentSchema(p.ctx)
		}
		msg := "Could not open a transaction: " + err.Error()
		if i > 0 {
			msg = fmt.Sprintf("Stopped before statement %d of %d: could not open a transaction for it: %s", i+1, len(p.stmts), err)
		}
		q.postOpen(func() { q.note(msg, "", true) })
		return err
	}
	if !m.reopens {
		q.postOpen(func() {
			q.noteDetail("Manual commit: opened a transaction.", "Commit or roll back when done.", "", false)
		})
	}
	m.fresh, m.reopens = true, false
	return nil
}

// afterStatement follows the app's transaction after a statement that
// ran, err its error; owned is whether the session held the transaction
// before it.
func (m *manualCommit) afterStatement(q *Tab, p *runPlan, s safety.Statement, owned bool, err error) {
	if !p.manual {
		return
	}
	// A statement that ran in the session's transaction and left none
	// open, not one that ends transactions, committed it, as MySQL's DDL
	// does: what follows runs in a new one.
	if owned && !m.fresh && err == nil && s.Analysis.Class != sqltext.Transaction && p.sess.Tx() == db.TxNone {
		verb := s.Analysis.Verb
		if verb == "" {
			verb = "The statement"
		}
		q.postOpen(func() {
			q.noteDetail(verb+" committed the transaction.", "Roll Back will not undo what ran before it. A new one opens before the next write.", s.SQL, false)
		})
		m.reopens = true
	}
	if err == nil && safety.WritesInTransaction(p.cfg.Engine, s) {
		m.fresh = false
	}
}
