package dataview

import (
	"context"
	"errors"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"
)

// A session adopted for a tab is kept on the main thread, the autocommit
// state the last one left forgotten only for a tab that tracks it; one
// adopted by a tab that has a session already, or closed meanwhile, is
// closed instead.
func TestSessionTxStateAdoptResetsAutocommit(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(a.View, 400, 300)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	open := func() *db.Session {
		s, err := cn.DB().Session(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	closedSession := func(s *db.Session) bool {
		_, err := s.Exec(context.Background(), "SELECT 1")
		return errors.Is(err, db.ErrSessionClosed)
	}

	tracks := host.SessionTxState{AutocommitOff: true}
	var slot *db.Session
	first := open()
	tracks.Adopt(a, first, &slot, func() bool { return false }, true)
	if slot != nil {
		t.Fatal("adopted off the main thread")
	}
	tt.Frame()
	if slot != first || tracks.AutocommitOff {
		t.Fatalf("slot kept %v, autocommit off %v", slot == first, tracks.AutocommitOff)
	}

	second := open()
	tracks.AutocommitOff = true
	tracks.Adopt(a, second, &slot, func() bool { return false }, true)
	tt.Frame()
	if slot != first || !tracks.AutocommitOff {
		t.Fatalf("a tab with a session took another: slot kept %v, autocommit off %v", slot == first, tracks.AutocommitOff)
	}
	testutil.WaitFor(t, tt, "the second session closed", func() bool { return closedSession(second) })

	other := host.SessionTxState{AutocommitOff: true}
	var otherSlot *db.Session
	third := open()
	other.Adopt(a, third, &otherSlot, func() bool { return false }, false)
	tt.Frame()
	if otherSlot != third || !other.AutocommitOff {
		t.Fatalf("slot kept %v; autocommit off reset where it is not tracked", otherSlot == third)
	}

	var closedSlot *db.Session
	fourth := open()
	other.Adopt(a, fourth, &closedSlot, func() bool { return true }, false)
	tt.Frame()
	if closedSlot != nil {
		t.Fatal("a closed tab kept the session")
	}
	testutil.WaitFor(t, tt, "the closed tab's session closed", func() bool { return closedSession(fourth) })
	if closedSession(first) || closedSession(third) {
		t.Fatal("an adopted session was closed")
	}
	first.Close()
	third.Close()
}

// FinishTx tells what waits that the tab is busy in the words of the
// caller, ends the transaction otherwise, and has nothing to end without
// a session or a transaction.
func TestFinishTxBusyMessagePerCaller(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(a.View, 400, 300)
	a.Connect(cn, nil)
	testutil.WaitFor(t, tt, "connect", func() bool { return cn.Status == connection.StatusConnected })
	sess, err := cn.DB().Session(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	for _, busyText := range []string{"orders is still busy", "Query 1 is still running a statement"} {
		s := host.SessionTxState{Tx: db.TxOpen}
		var told error
		ended := false
		s.Finish(sess, func() bool { return true }, busyText, func() { ended = true }, func(err error) { told = err })
		if told == nil || told.Error() != busyText || ended || s.Times().Then != nil {
			t.Fatalf("busy: told %v, ended %v", told, ended)
		}
	}

	s := host.SessionTxState{Tx: db.TxOpen}
	ended, toldNil := false, false
	s.Finish(sess, func() bool { return false }, "busy", func() { ended = true }, func(err error) { toldNil = err == nil })
	if !ended || toldNil || s.Times().Then == nil {
		t.Fatalf("not busy: ended %v, told at once %v", ended, toldNil)
	}
	if !s.TellFinishTx(nil) || !toldNil {
		t.Fatal("what waited for the end was not told")
	}

	for _, tc := range []struct {
		sess *db.Session
		tx   db.TxState
	}{{nil, db.TxOpen}, {sess, db.TxNone}} {
		s := host.SessionTxState{Tx: tc.tx}
		told, ended := false, false
		s.Finish(tc.sess, func() bool { return true }, "busy", func() { ended = true }, func(err error) { told = err == nil })
		if !told || ended {
			t.Fatalf("nothing to end: told nil %v, ended %v", told, ended)
		}
	}
}
