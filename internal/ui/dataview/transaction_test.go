package dataview

import (
	"context"
	"errors"
	"sync"
	"testing"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/testutil"
	"dgopher/internal/ui/host"
)

// A session adopted for a tab is kept under sessMu, the autocommit
// state the last one left forgotten on the main thread only for a tab
// that tracks it; one adopted by a tab that has a session already, or
// closed meanwhile, is closed instead.
func TestSessionTxStateAdoptResetsAutocommit(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.View, 400, 300)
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

	tracks := &host.SessionTxState{AutocommitOff: true}
	first := open()
	if !tracks.Adopter(a, true)(first) {
		t.Fatal("first adoption failed")
	}
	tt.Frame()
	if tracks.Session() != first || tracks.AutocommitOff {
		t.Fatalf("slot kept %v, autocommit off %v", tracks.Session() == first, tracks.AutocommitOff)
	}

	second := open()
	tracks.AutocommitOff = true
	if tracks.Adopter(a, true)(second) {
		t.Fatal("second adoption succeeded when session already held")
	}
	tt.Frame()
	if tracks.Session() != first || !tracks.AutocommitOff {
		t.Fatalf("a tab with a session took another: slot kept %v, autocommit off %v", tracks.Session() == first, tracks.AutocommitOff)
	}
	if !closedSession(second) {
		t.Fatal("the second session was not closed")
	}

	other := &host.SessionTxState{AutocommitOff: true}
	third := open()
	if !other.Adopter(a, false)(third) {
		t.Fatal("third adoption failed")
	}
	tt.Frame()
	if other.Session() != third || !other.AutocommitOff {
		t.Fatalf("slot kept %v; autocommit off reset where it is not tracked", other.Session() == third)
	}

	closedState := &host.SessionTxState{}
	closedState.CloseSession()
	fourth := open()
	if closedState.Adopter(a, false)(fourth) {
		t.Fatal("a closed tab accepted a session")
	}
	tt.Frame()
	if closedState.Session() != nil {
		t.Fatal("a closed tab kept the session")
	}
	if !closedSession(fourth) {
		t.Fatal("the closed tab's session was not closed")
	}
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
	tt := testutil.NewTester(t, a.View, 400, 300)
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

// Adopter synchronizes session adoption under sessMu across goroutines,
// rejects stale epochs after TakeSession, and rejects everything after
// CloseSession while closing rejected sessions.
func TestSessionTxStateAdopterMutexAndEpoch(t *testing.T) {
	t.Parallel()
	a := NewFakeHost(t)
	cn := a.AddConn(db.Config{ID: "lite", Name: "lite", Engine: db.SQLite, Database: ":memory:"})
	tt := testutil.NewTester(t, a.View, 400, 300)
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

	// Concurrent adoption: exactly one wins, the loser is closed, and
	// AutocommitOff resets on the main thread when requested.
	st := &host.SessionTxState{AutocommitOff: true}
	adoptA := st.Adopter(a, true)
	adoptB := st.Adopter(a, true)
	sA, sB := open(), open()
	var wg sync.WaitGroup
	var okA, okB bool
	start := make(chan struct{})
	wg.Add(2)
	go func() { defer wg.Done(); <-start; okA = adoptA(sA) }()
	go func() { defer wg.Done(); <-start; okB = adoptB(sB) }()
	close(start)
	wg.Wait()
	if okA == okB {
		t.Fatalf("concurrent adopt: okA=%v okB=%v, want exactly one true", okA, okB)
	}
	winner, loser := sA, sB
	if okB {
		winner, loser = sB, sA
	}
	if st.Session() != winner {
		t.Fatalf("Session() = %p, want winner %p", st.Session(), winner)
	}
	if !closedSession(loser) {
		t.Fatal("rejected concurrent session was not closed")
	}
	tt.Frame()
	if st.AutocommitOff {
		t.Fatal("AutocommitOff was not reset on the main thread")
	}

	// TakeSession bumps the epoch so an adopter captured before release
	// rejects and closes its session even though Session() is nil.
	staleAdopt := st.Adopter(a, false)
	taken := st.TakeSession()
	if taken != winner || st.Session() != nil {
		t.Fatalf("TakeSession = %p (left %p), want %p (left nil)", taken, st.Session(), winner)
	}
	_ = taken.Close()
	staleSess := open()
	if staleAdopt(staleSess) {
		t.Fatal("stale-epoch adopter accepted a session after TakeSession")
	}
	if st.Session() != nil {
		t.Fatal("stale-epoch adopter stored a session")
	}
	if !closedSession(staleSess) {
		t.Fatal("stale-epoch rejected session was not closed")
	}

	// A fresh adopter after TakeSession succeeds; CloseSession takes the
	// session and rejects both pre-captured and newly created adopters.
	freshAdopt := st.Adopter(a, false)
	st.AutocommitOff = true
	sC := open()
	if !freshAdopt(sC) || st.Session() != sC {
		t.Fatal("fresh adopter after TakeSession failed")
	}
	tt.Frame()
	if !st.AutocommitOff {
		t.Fatal("resetAutocommit=false reset AutocommitOff")
	}
	beforeCloseAdopt := st.Adopter(a, true)
	closedTaken := st.CloseSession()
	if closedTaken != sC || st.Session() != nil {
		t.Fatalf("CloseSession = %p (left %p), want %p (left nil)", closedTaken, st.Session(), sC)
	}
	_ = closedTaken.Close()

	sD, sE := open(), open()
	if beforeCloseAdopt(sD) || st.Adopter(a, true)(sE) {
		t.Fatal("adopter accepted a session after CloseSession")
	}
	if st.Session() != nil {
		t.Fatal("closed state stored a session")
	}
	if !closedSession(sD) || !closedSession(sE) {
		t.Fatal("rejected sessions after CloseSession were not closed")
	}
}
