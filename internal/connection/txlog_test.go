package connection

import (
	"strings"
	"testing"
	"time"

	"dgopher/internal/db"
)

func TestTxLog(t *testing.T) {
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	stmt := func(sql string, rows int64, writes bool) TxStatement {
		return TxStatement{At: at, SQL: sql, Rows: rows, Writes: writes}
	}

	t.Run("keeps statements while the transaction is open", func(t *testing.T) {
		var l TxLog
		l.Add(TxStatement{SQL: "BEGIN", Control: true, Rows: -1}, db.TxOpen)
		l.Add(stmt("UPDATE t SET a = 1", 3, true), db.TxOpen)
		l.Add(stmt("SELECT * FROM t", 3, false), db.TxOpen)
		if got := len(l.Statements()); got != 3 {
			t.Fatalf("statements %d, want 3", got)
		}
		if l.Count() != 2 {
			t.Fatalf("count %d, want 2: BEGIN is not counted", l.Count())
		}
		if l.Changed() != 3 {
			t.Fatalf("changed %d, want 3: rows read are not changed", l.Changed())
		}
	})

	t.Run("a statement after which no transaction is open ends the log", func(t *testing.T) {
		var l TxLog
		l.Add(stmt("INSERT INTO t VALUES (1)", 1, true), db.TxOpen)
		l.Add(stmt("COMMIT", -1, false), db.TxNone)
		if len(l.Statements()) != 0 {
			t.Fatalf("statements %v after the commit", l.Statements())
		}
		prev := l.Previous()
		if len(prev.Statements()) != 1 || prev.Statements()[0].SQL != "INSERT INTO t VALUES (1)" || prev.Earlier() != 0 || prev.Changed() != 1 {
			t.Fatalf("previous %+v", prev)
		}
		l.End() // nothing open: the previous transaction's stay
		if len(l.Previous().Statements()) != 1 {
			t.Fatal("an empty End dropped the previous statements")
		}
		l.Add(stmt("INSERT INTO t VALUES (2)", 1, true), db.TxOpen)
		if len(l.Previous().Statements()) != 1 {
			t.Fatal("the next transaction dropped the previous statements before it ended")
		}
		l.End()
		if prev := l.Previous().Statements(); len(prev) != 1 || prev[0].SQL != "INSERT INTO t VALUES (2)" {
			t.Fatalf("previous %v", prev)
		}
	})

	t.Run("a failed transaction keeps its statements", func(t *testing.T) {
		var l TxLog
		l.Add(TxStatement{SQL: "UPDATE t SET a = 1/0", Err: "division by zero", Rows: -1}, db.TxFailed)
		if len(l.Statements()) != 1 {
			t.Fatal("a statement that failed the transaction was dropped")
		}
	})

	t.Run("keeps the latest statements and counts the rest", func(t *testing.T) {
		var l TxLog
		for i := range TxLogMax + 5 {
			l.Add(stmt("INSERT INTO t VALUES ("+strings.Repeat("1", i%3+1)+")", 1, true), db.TxOpen)
		}
		if len(l.Statements()) != TxLogMax || l.Earlier() != 5 || l.Count() != TxLogMax+5 {
			t.Fatalf("statements %d, earlier %d, count %d", len(l.Statements()), l.Earlier(), l.Count())
		}
		if l.Changed() != TxLogMax+5 {
			t.Fatalf("changed %d: the rows of dropped statements still count", l.Changed())
		}
		if s := l.Statements(); s[len(s)-1].SQL != "INSERT INTO t VALUES ("+strings.Repeat("1", (TxLogMax+4)%3+1)+")" {
			t.Fatalf("the latest statement is not last: %q", s[len(s)-1].SQL)
		}
		l.End()
		if p := l.Previous(); p.Changed() != TxLogMax+5 || p.Count() != TxLogMax+5 {
			t.Fatalf("previous changed %d, count %d", p.Changed(), p.Count())
		}
	})

	t.Run("redacts secrets and cuts long text", func(t *testing.T) {
		var l TxLog
		l.Add(stmt("ALTER USER bob PASSWORD 'hunter2'", -1, false), db.TxOpen)
		l.Add(stmt("SELECT '"+strings.Repeat("x", 2*txStatementMax)+"'", 1, false), db.TxOpen)
		s := l.Statements()
		if strings.Contains(s[0].SQL, "hunter2") {
			t.Fatalf("secret kept: %q", s[0].SQL)
		}
		if len(s[1].SQL) > txStatementMax+len("…") {
			t.Fatalf("text not cut: %d bytes", len(s[1].SQL))
		}
	})
}

func TestTxLogMarksChangedText(t *testing.T) {
	var l TxLog
	l.Add(TxStatement{SQL: "UPDATE t SET a = 1"}, db.TxOpen)
	l.Add(TxStatement{SQL: "ALTER USER bob PASSWORD 'hunter2'"}, db.TxOpen)
	l.Add(TxStatement{SQL: "SELECT '" + strings.Repeat("x", 2*txStatementMax) + "'"}, db.TxOpen)
	s := l.Statements()
	if s[0].Partial || !s[1].Partial || !s[2].Partial {
		t.Fatalf("partial: %v %v %v", s[0].Partial, s[1].Partial, s[2].Partial)
	}
}
