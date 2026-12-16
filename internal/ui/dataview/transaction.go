package dataview

import (
	"dgopher/internal/db"
	"dgopher/internal/ui/host"
)

func (t *TableTab) Busy() bool {
	t.view.ver.Get()
	return t.view.applying || t.view.loading || t.ending.Get()
}

// busyWhy says why the tab's session cannot take a statement now, ""
// while it can: a button's reason while the tab is Busy.
func (t *TableTab) busyWhy() string {
	t.view.ver.Get()
	switch {
	case t.view.applying:
		return "The changes are being written"
	case t.view.loading:
		return "The rows are being read"
	case t.ending.Get():
		return "The transaction is ending"
	}
	return ""
}

func (t *TableTab) FinishTx(commit bool, then func(error)) {
	t.Finish(t.Session(), t.Busy, t.Title()+" is still busy", func() { t.endTx(commit) }, then)
}

// setTx keeps the session's transaction as last read (host.SessionTx).
func (t *TableTab) setTx(own, inside db.TxState) { t.KeepTx(own, inside, t.a.Now()) }

// endTxStopped ends a Commit or Roll Back that stopped on an internal
// error: what waited for it (FinishTx) is told it failed, and the
// transaction, which may still be open, is read again.
func (t *TableTab) endTxStopped() {
	t.ending.Set(false)
	t.TellFinishTx(host.ErrTxEndStopped)
	if sess := t.Session(); sess != nil {
		t.ReadTxAgain(t.a, sess, func() bool { return t.Session() == sess && !t.Busy() }, nil)
	}
}

// RefreshTx reads the session's transaction again on a connection every
// session shares (host.SessionTxState.RefreshShared).
func (t *TableTab) RefreshTx() bool { return t.RefreshShared(t.a, t.Session(), t.Busy) }
