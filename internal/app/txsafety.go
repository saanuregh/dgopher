package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/query"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// txHolder is a tab whose session may hold an open transaction.
type txHolder interface {
	widgets.Tab
	OpenTx() bool
	// TxFailed reports the transaction failed: it only rolls back.
	TxFailed() bool
	// Busy reports work on the session, which keeps the transaction in use.
	Busy() bool
	Times() *connection.TxTimes
	// Log is what the session ran in its transaction.
	Log() *connection.TxLog
	// FinishTx commits or rolls back, then calls then on the main thread.
	FinishTx(commit bool, then func(error))
	// RefreshTx reads the transaction again on a connection every session
	// shares, where another tab's statements change it, unless the tab is
	// busy, and reports whether it changed.
	RefreshTx() bool
}

// insideTxTab is a tab whose statements may run inside a transaction
// another session began, on a connection every session shares (DuckDB, an
// in-memory SQLite): only that session's tab holds it (txHolder).
type insideTxTab interface {
	widgets.Tab
	// TxOwner reports whether the tab runs inside another session's
	// transaction, and the name SetTxOwner last gave its owner.
	TxOwner() (name string, inside bool)
	// SetTxOwner names the tab that holds the transaction, "" for none.
	SetTxOwner(name string)
}

// The tabs that hold transactions: a tab of another package that missed
// a method would drop out of the close, quit and idle prompts silently.
var (
	_ txHolder    = (*query.Tab)(nil)
	_ txHolder    = (*dataview.TableTab)(nil)
	_ insideTxTab = (*query.Tab)(nil)
	_ insideTxTab = (*dataview.TableTab)(nil)
)

// openTxTabs lists the tabs with an open transaction, of the connections
// given, or of all.
func (a *App) openTxTabs(conns ...*connection.Conn) []txHolder {
	var out []txHolder
	for _, t := range a.everyTab() {
		h, ok := t.(txHolder)
		if !ok || !h.OpenTx() {
			continue
		}
		if len(conns) == 0 {
			out = append(out, h)
			continue
		}
		for _, cn := range conns {
			if t.Connection() == cn {
				out = append(out, h)
			}
		}
	}
	return out
}

// commitThen commits the transactions, then runs then; when one fails,
// then does not run and the failures are shown, the others committed. A
// transaction another tab already ended has nothing left to commit.
func (a *App) commitThen(txs []txHolder, then func()) {
	endEach(txs, true, func(errs []error) {
		var failed []string
		for i, err := range errs {
			if err != nil && !errors.Is(err, db.ErrNoTransaction) {
				failed = append(failed, txs[i].Title()+": "+err.Error())
			}
		}
		if len(failed) > 0 {
			a.ShowError("Could not commit", strings.Join(failed, "\n"))
			return
		}
		then()
	})
}

// endEach commits or rolls back each transaction (FinishTx), then calls
// then once all have answered, with each one's error by index; with none
// to end, then is not called.
func endEach(txs []txHolder, commit bool, then func(errs []error)) {
	errs := make([]error, len(txs))
	left := len(txs)
	for i, h := range txs {
		h.FinishTx(commit, func(err error) {
			errs[i] = err
			if left--; left == 0 {
				then(errs)
			}
		})
	}
}

// idleWarning counts down before an idle transaction is rolled back.
type idleWarning struct {
	open     bool
	tab      txHolder
	deadline time.Time
	used     time.Time // the tab's last use when warned: a newer one cancels
}

// idleRollback is the transaction the idle limit rolled back last, which
// Pending Transactions names so.
type idleRollback struct {
	h      txHolder
	opened time.Time
}

// idleWarnAhead is how long the warning shows before the rollback.
const idleWarnAhead = 10 * time.Second

// followSharedTx follows, every frame, the transactions of connections
// every session shares, where a tab's statements commit, fail or begin
// the transaction of every tab, which each saw only after its own runs:
// the tabs read their transaction again; those that run inside another
// session's are told which tab of their connection holds it, as a tab
// sees only its own session; and their work counts as that tab's use of
// it: one busy uses it now, and it was last used when the latest of them
// was.
func (a *App) followSharedTx(c *ui.Context) {
	var tabs []widgets.Tab
	for _, t := range a.everyTab() {
		if h, ok := t.(txHolder); ok && h.RefreshTx() {
			c.Invalidate()
		}
		tabs = append(tabs, t)
	}
	// owners holds, by connection, the first tab with a transaction open.
	var owners map[*connection.Conn]txHolder
	for _, t := range tabs {
		in, ok := t.(insideTxTab)
		if !ok {
			continue
		}
		named, inside := in.TxOwner()
		if !inside {
			continue
		}
		if owners == nil {
			owners = map[*connection.Conn]txHolder{}
			for _, o := range tabs {
				if h, ok := o.(txHolder); ok && h.OpenTx() {
					if _, ok := owners[o.Connection()]; !ok {
						owners[o.Connection()] = h
					}
				}
			}
		}
		owner := owners[t.Connection()]
		ownerName := ""
		if owner != nil {
			ownerName = owner.Title()
		}
		if ownerName != named {
			in.SetTxOwner(ownerName)
			c.Invalidate()
		}
		h, ok := t.(txHolder)
		if _, inside := in.TxOwner(); !ok || !inside {
			continue
		}
		switch {
		case owner == nil:
		case h.Busy():
			owner.Times().Used = a.now
		case h.Times().Used.After(owner.Times().Used):
			owner.Times().Used = h.Times().Used
		}
	}
}

// checkIdleTransactions warns about, then rolls back, transactions left
// idle past their connection's limit, and wakes the frame loop when the
// next one is due. On connections every session shares, it first follows
// their transactions (followSharedTx).
func (a *App) checkIdleTransactions(c *ui.Context) {
	a.followSharedTx(c)
	if h := a.idleRolledBack.h; h != nil {
		open := false
		for _, t := range a.everyTab() {
			open = open || t == h
		}
		if !open {
			a.idleRolledBack = idleRollback{} // its tab closed: kept, it would hold it
		}
	}
	if w := a.idleWarn; w != nil {
		if !w.tab.OpenTx() || !w.tab.Times().Used.Equal(w.used) {
			a.idleWarn = nil // ended, or used since the warning
			return
		}
		if !a.now.Before(w.deadline) {
			a.idleWarn = nil
			h, cfg := w.tab, w.tab.Connection().Config
			if h.Busy() {
				return // it came back to work: no longer idle
			}
			opened := h.Times().Opened
			h.FinishTx(false, func(err error) {
				switch {
				case errors.Is(err, db.ErrNoTransaction):
					return // another tab ended it: nothing was rolled back
				case err != nil:
					a.ShowReport(widgets.ErrorReportOf("Could not roll back the idle transaction of "+h.Title(), err))
					return
				}
				a.idleRolledBack = idleRollback{h: h, opened: opened}
				a.Record(&cfg, audit.Event{Kind: audit.KindConfirm, Detail: "rolled back the transaction of " + h.Title() + ", idle past the connection's limit"})
				a.Toast("Rolled back the idle transaction of "+h.Title(), "", nil)
				a.notifyIdleTx(h, "Rolled back idle transaction", "idle past the connection's limit")
			})
			return
		}
		c.After(time.Second)
		return
	}
	next := time.Duration(-1)
	for _, h := range a.openTxTabs() {
		limit := connection.IdleTxLimit(&h.Connection().Config)
		if limit <= 0 {
			continue
		}
		if h.Busy() {
			// A statement running in the transaction uses it.
			h.Times().Used = a.now
		}
		due := h.Times().Used.Add(limit - idleWarnAhead)
		if !a.now.Before(due) {
			a.idleWarn = &idleWarning{open: true, tab: h, deadline: a.now.Add(idleWarnAhead), used: h.Times().Used}
			a.notifyIdleTx(h, "Transaction rolls back soon", "unless you keep it open")
			c.After(time.Second)
			return
		}
		if wait := due.Sub(a.now); next < 0 || wait < next {
			next = wait
		}
	}
	if next > 0 {
		c.After(next)
	}
}

func (a *App) idleWarningView(c *ui.Context) {
	w := a.idleWarn
	if !w.open {
		return // answered: the next check acts on it
	}
	left := max(0, int(w.deadline.Sub(a.now).Round(time.Second).Seconds()))
	cfg := w.tab.Connection().Config
	idle := a.now.Sub(w.tab.Times().Used)
	if idle >= time.Minute {
		idle = idle.Round(time.Minute)
	} else {
		idle = idle.Round(time.Second)
	}
	msg := fmt.Sprintf("The transaction of %s on %s has been idle for %s. It holds its locks until it ends, so it will be rolled back in %d seconds.",
		w.tab.Title(), cfg.Name, idle, left)
	choice := -1
	widgets.Modal(c, &w.open, widgets.DialogSmall, func() {
		ui.Column(c).Gap(12).Children(func() {
			widgets.DialogTitle(c, "Roll back the idle transaction?")
			ui.Text(c, msg).TextColor(widgets.PaletteOf(c).Muted)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, "Keep Open").Clicked() {
					choice = 0
				}
				if widgets.Clicked(ui.Button(c, "Commit"), widgets.When(w.tab.TxFailed(), "The transaction failed: it can only be rolled back")) {
					choice = 1
				}
				if ui.PrimaryButton(c, "Roll Back").Clicked() {
					choice = 2
				}
			})
		})
	})
	if choice >= 0 {
		w.open = false
	}
	switch {
	case choice == 0 || choice < 0 && !w.open:
		w.tab.Times().Used = a.now // a new idle period starts
	case choice == 1:
		h := w.tab
		h.Times().Used = a.now
		a.idleWarn = nil
		h.FinishTx(true, func(err error) {
			if err != nil && !errors.Is(err, db.ErrNoTransaction) {
				if h.OpenTx() {
					h.Times().Used = a.now
				}
				a.ShowReport(widgets.ErrorReportOf("Could not commit", err))
			}
		})
	case choice == 2:
		w.deadline = a.now // the next check rolls it back
	}
}

// txIndicator lists the open transactions in the status bar. It says,
// in its text and its color, when one failed or is on production, so
// that the risk shows without opening it.
func (a *App) txIndicator(c *ui.Context) {
	txs := a.openTxTabs()
	if len(txs) == 0 {
		return
	}
	label := "1 open transaction"
	if len(txs) > 1 {
		label = fmt.Sprintf("%d open transactions", len(txs))
	}
	var failed, prod []string
	for _, h := range txs {
		if h.TxFailed() {
			failed = append(failed, h.Title())
		}
		if h.Connection().Config.Env == db.Production {
			prod = append(prod, h.Connection().Config.Name)
		}
	}
	tone := c.Theme().Warning
	var tips []string
	if len(failed) > 0 {
		label += fmt.Sprintf(" · %d failed", len(failed))
		tone = c.Theme().Danger
		tips = append(tips, "Failed, roll back to go on: "+strings.Join(failed, ", "))
	}
	if len(prod) > 0 {
		label += " · PROD"
		if len(failed) == 0 {
			tone = widgets.EnvironmentColor(db.Production)
		}
		tips = append(tips, "On production: "+strings.Join(slices.Compact(slices.Sorted(slices.Values(prod))), ", "))
	}
	b := widgets.Appear(ui.ButtonBase(c.Key("open-transactions")).Padding(1, 8).Radius(widgets.RadiusSmall).Background(widgets.TintStrong(tone)).Label(label))
	if len(tips) > 0 {
		b.Tooltip(strings.Join(tips, "\n"))
	}
	b.Children(func() { ui.Text(c, label).FontSize(widgets.TextSmall).Bold().ContentTransition(ui.ContentTransition{}) })
	b.Menu(func(m *ui.Menu) {
		if m.Item("Pending Transactions…").Chosen() {
			a.openPendingTx()
		}
		m.Separator()
		for _, h := range txs {
			item := h.Title() + " — " + h.Connection().Config.Name
			if opened := h.Times().Opened; !opened.IsZero() {
				item += " — open " + a.now.Sub(opened).Round(time.Second).String()
			}
			if m.Item(item).Chosen() {
				a.ActivateTab(func(t widgets.Tab) bool { return t == h })
			}
		}
	})
	c.After(time.Second) // the ages move on
}

// notifyIdleTx tells of h's idle transaction at once, the rollback in
// place of the warning before it.
func (a *App) notifyIdleTx(h txHolder, title, why string) {
	body := h.Title() + " on " + h.Connection().Config.Name + ": " + why
	a.Notify(host.Notice{AtRisk: true, Title: title, Body: body, Tab: h, ID: fmt.Sprintf("idle-tx:%p", h)})
}
