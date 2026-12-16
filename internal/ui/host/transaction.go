package host

import (
	"cmp"
	"errors"
	"fmt"
	"sync"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/keymap"
	"dgopher/internal/ui/widgets"

	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SessionTxState is what a tab keeps of its session's transaction, as
// last read (SessionTx), with what it does with it alike for the editor
// and the table tabs.
type SessionTxState struct {
	// Tx is the transaction the session began; InsideTx, one another
	// session began on a connection every session shares, which the
	// session's statements run in (SessionTx), and owner names the tab
	// that began it, "" when unknown.
	Tx       db.TxState
	InsideTx db.TxState
	owner    string
	// times is when the session's transaction opened and was last used.
	times connection.TxTimes
	// log is what the session ran in its transaction.
	log connection.TxLog
	// AutocommitOff is MySQL's autocommit off on the session as its last
	// run left it (db.Session.AutocommitOff), for a tab that reads it:
	// with no transaction open, the bar says so, and nothing asks before
	// closing.
	AutocommitOff bool

	sessMu     sync.Mutex
	sess       *db.Session
	sessClosed bool
	sessEpoch  uint64
	txVer      *ui.Signal[uint64]
}

func (s *SessionTxState) ensureTx() {
	if s.txVer == nil {
		s.txVer = ui.NewSignal[uint64](0)
	}
}

func (s *SessionTxState) trackTx() {
	s.ensureTx()
	s.txVer.Get()
}

func (s *SessionTxState) bumpTx() {
	s.ensureTx()
	s.txVer.Set(s.txVer.Peek() + 1)
}

// TxVersion returns a counter bumped whenever the transaction state changes,
// for bindings that read Tx, InsideTx, or AutocommitOff directly.
func (s *SessionTxState) TxVersion() uint64 {
	s.ensureTx()
	return s.txVer.Get()
}

// SetAutocommitOff sets AutocommitOff and notifies reactive readers when it
// changes.
func (s *SessionTxState) SetAutocommitOff(on bool) {
	if s.AutocommitOff == on {
		return
	}
	s.AutocommitOff = on
	s.bumpTx()
}

// Session returns the tab's current database session, or nil until one is
// adopted. Safe to call from any goroutine.
func (s *SessionTxState) Session() *db.Session {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	return s.sess
}

// Adopter captures the current session epoch on the main thread and returns a
// closure that a background goroutine calls to adopt a newly opened session.
// If the tab closed, already has a session, or released its connection since
// Adopter was called, the closure closes sess (unless already stored) and
// returns false so the caller does not run statements on it. When
// resetAutocommit is true, adoption clears AutocommitOff on the main thread if
// sess is still the active session.
func (s *SessionTxState) Adopter(a Base, resetAutocommit bool) func(*db.Session) bool {
	s.sessMu.Lock()
	epoch := s.sessEpoch
	s.sessMu.Unlock()
	return func(sess *db.Session) bool {
		s.sessMu.Lock()
		if s.sessClosed || s.sess != nil || s.sessEpoch != epoch {
			same := s.sess == sess
			s.sessMu.Unlock()
			if !same && sess != nil {
				_ = sess.Close()
			}
			return false
		}
		s.sess = sess
		s.sessMu.Unlock()
		if resetAutocommit {
			a.Post(func() {
				if s.Session() == sess {
					s.SetAutocommitOff(false)
				}
			})
		}
		return true
	}
}

// CloseSession marks the tab closed, clears and returns its session so any
// concurrent or later Adopter rejects and closes newly opened sessions.
func (s *SessionTxState) CloseSession() *db.Session {
	s.sessMu.Lock()
	s.sessClosed = true
	sess := s.sess
	s.sess = nil
	s.sessMu.Unlock()
	return sess
}

// TakeSession bumps the session epoch and clears and returns the current
// session, invalidating any in-flight Adopter captured before the release.
func (s *SessionTxState) TakeSession() *db.Session {
	s.sessMu.Lock()
	s.sessEpoch++
	sess := s.sess
	s.sess = nil
	s.sessMu.Unlock()
	return sess
}

func (s *SessionTxState) OpenTx() bool {
	s.trackTx()
	return s.Tx != db.TxNone
}

// TxFailed reports the session's transaction failed: it only rolls back.
func (s *SessionTxState) TxFailed() bool {
	s.trackTx()
	return s.Tx == db.TxFailed
}

func (s *SessionTxState) Times() *connection.TxTimes { return &s.times }

// Log is what the session ran since its transaction began, its own or one
// it runs inside.
func (s *SessionTxState) Log() *connection.TxLog { return &s.log }

// LogRan keeps statements the session ran, with its transaction after
// them (ViewerSource.Logged).
func (s *SessionTxState) LogRan(ran []connection.TxStatement, after db.TxState) {
	for _, st := range ran {
		s.log.Add(st, after)
	}
}

// InTx reports a transaction open on the session, its own or one it runs
// inside.
func (s *SessionTxState) InTx() bool {
	s.trackTx()
	return s.Tx != db.TxNone || s.InsideTx != db.TxNone
}

// KeepTx keeps the session's transaction as last read (SessionTx), now.
func (s *SessionTxState) KeepTx(own, inside db.TxState, now time.Time) {
	s.Tx, s.InsideTx = own, inside
	s.times.Set(own, now)
	if own == db.TxNone && inside == db.TxNone {
		s.log.End()
	}
	s.bumpTx()
}

// Finish ends the transaction sess began, for a tab's FinishTx: then is
// told nil at once when there is none, busyText while busy reports the
// tab busy, and otherwise how end, which commits or rolls it back, ended
// it.
func (s *SessionTxState) Finish(sess *db.Session, busy func() bool, busyText string, end func(), then func(error)) {
	switch {
	case sess == nil || s.Tx == db.TxNone:
		then(nil)
	case busy():
		then(errors.New(busyText))
	default:
		s.times.Then = then
		end()
	}
}

// LendSession lends sess to work of the tab's, as an export, unless why
// says why it cannot be lent, "" when it can: *lent counts it lent until
// done, which reads the session's transaction off the main thread and,
// back on it, gives it to returned once *lent no longer counts it.
func LendSession(a Base, sess *db.Session, why string, lent *int, returned func(own, inside db.TxState)) (*db.Session, func(), string) {
	if why != "" || sess == nil {
		return nil, nil, why
	}
	*lent++
	return sess, func() {
		own, inside := SessionTx(sess)
		a.Post(func() {
			*lent--
			returned(own, inside)
		})
	}, ""
}

// TellFinishTx tells what waited for the transaction's end (FinishTx)
// how it ended, and reports whether anything waited.
func (s *SessionTxState) TellFinishTx(err error) bool {
	f := s.times.Then
	if f == nil {
		return false
	}
	s.times.Then = nil
	f(err)
	return true
}

// ReadTxAgain reads sess's transaction off the main thread (SessionTx),
// then keeps it, as a work's end does, when keep, asked on the main
// thread, agrees: a tab on another session or busy by then is left
// alone, as RefreshShared leaves it, since its work reads it as it ends.
// also, when set, reads more of sess off the main thread, and returns
// what keeps it once the transaction is kept.
func (s *SessionTxState) ReadTxAgain(a Base, sess *db.Session, keep func() bool, also func(*db.Session) func()) {
	a.Background(func() func() {
		own, inside := SessionTx(sess)
		var kept func()
		if also != nil {
			kept = also(sess)
		}
		return func() {
			if !keep() {
				return
			}
			s.KeepTx(own, inside, a.Now())
			if kept != nil {
				kept()
			}
		}
	})
}

// RefreshShared reads sess's transaction again on a connection every
// session shares, where another tab's statement may have ended, failed or
// begun it, and reports whether it changed. A busy tab is left alone: it
// reads it as its work ends.
func (s *SessionTxState) RefreshShared(a Base, sess *db.Session, busy func() bool) bool {
	if sess == nil || !sess.DB().Single() || busy() {
		return false
	}
	own, inside, _ := SharedSessionTx(sess)
	if own == s.Tx && inside == s.InsideTx {
		return false
	}
	s.KeepTx(own, inside, a.Now())
	return true
}

// TxOwner reports whether the tab's statements run inside a transaction
// another session began, and names the tab that began it, "" when unknown.
func (s *SessionTxState) TxOwner() (name string, inside bool) {
	s.trackTx()
	return s.owner, s.InsideTx != db.TxNone
}

// SetTxOwner names the tab whose transaction the tab's statements run
// inside; "" once no tab holds it, as when the one named ended it or
// closed, which takes the transaction with it.
func (s *SessionTxState) SetTxOwner(name string) {
	if name == "" && s.owner != "" {
		s.InsideTx = db.TxNone
	}
	s.owner = name
	s.bumpTx()
}

// RefuseEndInside says why a tab does not commit or roll back the
// transaction its statements run inside, when another session began it,
// and reports whether it refused.
func (s *SessionTxState) RefuseEndInside(a Base, commit bool) bool {
	if s.InsideTx == db.TxNone {
		return false
	}
	a.ShowError(endTitle(commit), insideTxText(s.owner, "commit or roll it back there"))
	return true
}

// ErrTxEndStopped is what FinishTx's then is told when the commit or
// rollback stopped on an internal error.
var ErrTxEndStopped = errors.New("ending the transaction stopped on an internal error: it may still be open")

// SharedSessionTx is SessionTx on a pool of one connection, read from
// what the connection's last statement left (db.DB.SharedTx), so it never
// waits for a statement and may run on the main thread. ok is false on
// other pools, where no other session's statement changes the session's
// transaction.
func SharedSessionTx(sess *db.Session) (own, inside db.TxState, ok bool) {
	if !sess.DB().Single() {
		return db.TxNone, db.TxNone, false
	}
	state, owner := sess.DB().SharedTx()
	switch {
	case state == db.TxNone:
		return db.TxNone, db.TxNone, true
	case owner == sess:
		return state, db.TxNone, true
	}
	return db.TxNone, state, true
}

// NotEnded says why a Commit or Roll Back sent nothing on a pool of one
// connection, whose sessions share its transaction: another session
// already ended it (db.ErrNoTransaction), or began the one open now
// (db.ErrNotOwner). ok is false for any other error.
func NotEnded(err error, commit bool) (title, text string, ok bool) {
	title = endTitle(commit)
	switch {
	case errors.Is(err, db.ErrNoTransaction):
		return title, "The transaction was already committed or rolled back elsewhere. Nothing was sent.", true
	case errors.Is(err, db.ErrNotOwner):
		return title, "The transaction open now is another tab's, which began it: commit or roll it back there. Nothing was sent.", true
	}
	return "", "", false
}

// endTitle titles why a Commit, or a Roll Back, did not end the
// transaction.
func endTitle(commit bool) string {
	if commit {
		return "Not committed"
	}
	return "Not rolled back"
}

// EndButtons are Commit and Roll Back of a tab's bar, in their place
// whenever cfg leaves a transaction to end by hand, or one is open:
// unavailable while there is none, so that one opening moves nothing.
// Commit is filled once there is something to commit. busy returns why
// neither can be pressed now, "" when they can; end is told which was.
func (s *SessionTxState) EndButtons(cfg *db.Config, busy func() string, end func(commit bool)) {
	getBusy := func() string {
		if busy == nil {
			return ""
		}
		return busy()
	}
	show := func() bool {
		return s.InTx() || (cfg.Engine.Transactions() && cfg.ManualCommit())
	}
	ui.Show(show, func() {
		commits := func() bool {
			s.trackTx()
			return s.Tx == db.TxOpen || s.InsideTx == db.TxOpen
		}
		commitWhy := func() string {
			none := widgets.When(!s.InTx(), "No transaction is open")
			return cmp.Or(none, widgets.When(!commits(), "The transaction failed: roll it back to go on"), getBusy())
		}
		backWhy := func() string {
			none := widgets.When(!s.InTx(), "No transaction is open")
			return cmp.Or(none, getBusy())
		}
		wire := func(b ui.Element, why, tip func() string, run func()) {
			b.AccessDisabled(func() bool { return why() != "" }).
				Style(ui.LiveOpacity(func() float32 {
					if why() != "" {
						return 0.5
					}
					return 1
				})).
				Tooltip(func() string {
					if w := why(); w != "" {
						return w
					}
					keymap.Version()
					return tip()
				}).
				OnClick(func() {
					if ui.Untrack(why) == "" {
						run()
					}
				})
		}
		// One button, filled or not: a primary button's heavier label would
		// make it wider, and move it as the transaction opens.
		commit := ui.Button("Commit").Key("commit").Style(
			sty.Dynamic(func() sty.Attr {
				if !commits() {
					return sty.Attr{}
				}
				return sty.Of(
					sty.Background(sty.Palette.Accent),
					sty.TextColor(sty.Palette.AccentText),
					sty.Hover(sty.Background(sty.Palette.AccentHover)),
				)
			}),
		)
		wire(commit, commitWhy, func() string {
			return keymap.Hint("Commit the transaction: until then, others do not see its changes", keymap.Commit)
		}, func() { end(true) })

		back := ui.Button("Roll Back").Key("roll-back")
		wire(back, backWhy, func() string {
			return keymap.Hint("Roll back the transaction", keymap.Rollback)
		}, func() { end(false) })
	})
}

// Notice is the bar that says of a transaction what EndButtons cannot:
// that it failed, or that the session is inside one another tab of conn
// began. One that is open and the tab's own shows in those buttons
// alone: a bar coming in on every first write would move the work under
// the pointer.
func (s *SessionTxState) Notice(conn string) {
	mode := func() uint8 {
		s.trackTx()
		switch {
		case s.InsideTx != db.TxNone:
			return 1
		case s.Tx == db.TxFailed:
			return 2
		default:
			return 0
		}
	}
	ui.DynamicOn(mode, func(m uint8) {
		switch m {
		case 1:
			widgets.AppearBar(widgets.NoticeBar(sty.Palette.Warning, func() {
				ui.Text(func() string {
					owner, _ := s.TxOwner()
					return InsideTxLabel(owner, conn, s.InsideTx)
				}).Style(sty.Grow(1), sty.Shrink(1))
			}).Key("tx-bar"))
		case 2:
			widgets.AppearBar(widgets.NoticeBar(sty.Palette.Danger, func() {
				ui.Text("The transaction failed: roll it back to go on.").Style(sty.Grow(1), sty.Shrink(1))
			}).Key("tx-bar"))
		}
	})
}

// SessionTx reads a session's transaction, off the main thread: own is the
// one the session began; inside, one another session began on a pool of
// one connection (DuckDB, an in-memory SQLite), which its statements run
// in, but which only that session commits or rolls back.
func SessionTx(sess *db.Session) (own, inside db.TxState) {
	if own, inside, ok := SharedSessionTx(sess); ok {
		return own, inside
	}
	return sess.Tx(), db.TxNone
}

// InsideTxLabel says, on a tab's bar, that its statements run inside a
// transaction another session began on the connection every tab of conn
// shares; owner names the tab that began it, "" when unknown.
func InsideTxLabel(owner, conn string, tx db.TxState) string {
	who := TxOwnerName(owner)
	if tx == db.TxFailed {
		return fmt.Sprintf("Inside %s's transaction, which failed: %s must roll it back.", who, who)
	}
	return fmt.Sprintf("Inside %s's transaction: every tab of %s shares one connection, so this tab's changes commit or roll back with it.", who, conn)
}

// InsideTxEndText says why a tab does not run a statement, typed as verb,
// that would end the transaction its statements run inside: another
// session began it, as SessionTxState.RefuseEndInside says of the tab's
// buttons.
func InsideTxEndText(owner, verb string) string {
	return insideTxText(owner, "commit or roll it back there, not with "+verb+" here")
}

// InsideTxBeginText is why a tab inside owner's transaction is refused a
// statement beginning one, verb: it cannot begin one inside it.
func InsideTxBeginText(owner, verb string) string {
	return insideTxText(owner, verb+" here cannot begin another inside it; commit or roll it back there first")
}

// insideTxText says that the transaction a tab's statements run inside is
// owner's, then what the tab is to do, then that its changes are in it.
func insideTxText(owner, todo string) string {
	return fmt.Sprintf("The transaction is %s's, which began it: %s. This tab's changes are in it too.", TxOwnerName(owner), todo)
}

// TxOwnerName names the tab that began a transaction, "another session"
// when owner is unknown.
func TxOwnerName(owner string) string {
	if owner == "" {
		return "another session"
	}
	return owner
}
