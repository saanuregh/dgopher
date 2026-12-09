package connection

import (
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/redact"
)

// TxStatement is one statement a session ran in its open transaction.
type TxStatement struct {
	At  time.Time
	SQL string // secrets redacted, cut at txStatementMax bytes
	// Tab names the tab that ran it, set only where the statements of
	// tabs that run inside another's transaction are shown with its own.
	Tab    string
	Rows   int64 // -1 when unknown
	Writes bool  // Rows counts rows changed, not rows returned
	// Control is a statement that begins or ends a transaction, or a
	// savepoint: shown, not counted.
	Control bool
	Took    time.Duration
	Err     string
	// Partial is a statement whose text is not all that ran: a secret
	// hidden, or the text cut, so it is not to be run again as it is.
	Partial bool
}

// TxLog is what a session ran since its transaction began, and what the
// transaction before ran, until the next one ends.
type TxLog struct {
	statements []TxStatement
	earlier    int   // dropped past TxLogMax
	changed    int64 // rows changed, the dropped statements' too
	previous   *TxLog
}

// TxLogMax is how many statements a log keeps: the latest.
const TxLogMax = 1000

// txStatementMax is how many bytes of a statement a log keeps: a large
// load's statements would otherwise fill memory with their values.
const txStatementMax = 4096

// Add keeps s when a transaction is still open after it, after being the
// session's state then; otherwise the transaction ended, or none began,
// and the log ends (End).
func (l *TxLog) Add(s TxStatement, after db.TxState) {
	if after == db.TxNone {
		l.End()
		return
	}
	kept := cut(redact.Secrets(s.SQL))
	s.SQL, s.Partial = kept, s.Partial || kept != s.SQL
	if s.Writes && s.Rows > 0 {
		l.changed += s.Rows
	}
	if len(l.statements) == TxLogMax {
		// Re-slicing drops the oldest; append copies the kept entries only
		// when the capacity runs out.
		l.statements = l.statements[1:]
		l.earlier++
	}
	l.statements = append(l.statements, s)
}

// End keeps the statements, when there are any, as the previous
// transaction's.
func (l *TxLog) End() {
	if len(l.statements) == 0 && l.earlier == 0 {
		return
	}
	l.previous = &TxLog{statements: l.statements, earlier: l.earlier, changed: l.changed}
	l.statements, l.earlier, l.changed = nil, 0, 0
}

// Statements are those kept of the open transaction, oldest first.
func (l *TxLog) Statements() []TxStatement { return l.statements }

// Earlier is how many statements the log dropped, the oldest.
func (l *TxLog) Earlier() int { return l.earlier }

// Count is how many statements ran in the transaction, those that begin
// or end one left out.
func (l *TxLog) Count() int {
	n := l.earlier
	for _, s := range l.statements {
		if !s.Control {
			n++
		}
	}
	return n
}

// Changed is how many rows the transaction's statements changed.
func (l *TxLog) Changed() int64 { return l.changed }

// Previous is the log of the transaction that ended last, empty before
// one has.
func (l *TxLog) Previous() *TxLog {
	if l.previous == nil {
		return &TxLog{}
	}
	return l.previous
}

// cut keeps the first txStatementMax bytes of s, whole characters.
func cut(s string) string {
	if len(s) <= txStatementMax {
		return s
	}
	return strings.ToValidUTF8(s[:txStatementMax], "") + "…"
}
