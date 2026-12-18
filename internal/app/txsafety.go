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

	s "github.com/egoist/mygo/style"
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
	open     *ui.Signal[bool]
	tick     *ui.Signal[uint64]
	tab      txHolder
	deadline time.Time
	used     time.Time // the tab's last use when warned: a newer one cancels
	answered bool
}

// idleRollback is the transaction the idle limit rolled back last, which
// Pending Transactions names so.
type idleRollback struct {
	h      txHolder
	opened time.Time
}

// idleWarnAhead is how long the warning shows before the rollback.
const idleWarnAhead = 10 * time.Second

// followSharedTx follows the transactions of connections every session
// shares, where a tab's statements commit, fail or begin the transaction
// of every tab, which each saw only after its own runs: the tabs read
// their transaction again; those that run inside another session's are
// told which tab of their connection holds it, as a tab sees only its own
// session; and their work counts as that tab's use of it: one busy uses
// it now, and it was last used when the latest of them was.
func (a *App) followSharedTx() {
	now := a.Now()
	var tabs []widgets.Tab
	for _, t := range a.everyTab() {
		if h, ok := t.(txHolder); ok {
			h.RefreshTx()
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
		}
		h, ok := t.(txHolder)
		if _, inside := in.TxOwner(); !ok || !inside {
			continue
		}
		switch {
		case owner == nil:
		case h.Busy():
			owner.Times().Used = now
		case h.Times().Used.After(owner.Times().Used):
			owner.Times().Used = h.Times().Used
		}
	}
}

// checkIdleTransactions warns about, then rolls back, transactions left
// idle past their connection's limit, and returns how long until the next
// check is due (0 when none). On connections every session shares, it
// first follows their transactions (followSharedTx).
func (a *App) checkIdleTransactions() time.Duration {
	now := a.Now()
	a.followSharedTx()
	if h := a.idleRolledBack.h; h != nil {
		open := false
		for _, t := range a.everyTab() {
			open = open || t == h
		}
		if !open {
			a.idleRolledBack = idleRollback{} // its tab closed: kept, it would hold it
		}
	}
	sharedOpen := false
	for _, h := range a.openTxTabs() {
		if cn := h.Connection(); cn != nil {
			if d := cn.DB(); d != nil && d.Single() {
				sharedOpen = true
				break
			}
		}
	}
	// Shared-session connections (DuckDB, in-memory SQLite) can have another
	// session commit or abort the transaction without a tab signal firing;
	// poll their in-memory state briefly while a shared transaction is open.
	capShared := func(d time.Duration) time.Duration {
		if sharedOpen && (d <= 0 || d > 32*time.Millisecond) {
			return 32 * time.Millisecond
		}
		return d
	}
	if w := a.idleWarn.Peek(); w != nil {
		if !w.tab.OpenTx() || !w.tab.Times().Used.Equal(w.used) {
			a.idleWarn.Clear() // ended, or used since the warning
			return capShared(0)
		}
		if !now.Before(w.deadline) {
			a.idleWarn.Clear()
			h, cfg := w.tab, w.tab.Connection().Config
			if h.Busy() {
				return capShared(0) // it came back to work: no longer idle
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
			return capShared(0)
		}
		w.tick.Set(w.tick.Peek() + 1)
		return capShared(time.Second)
	}
	next := time.Duration(-1)
	for _, h := range a.openTxTabs() {
		limit := connection.IdleTxLimit(&h.Connection().Config)
		if limit <= 0 {
			continue
		}
		if h.Busy() {
			// A statement running in the transaction uses it.
			h.Times().Used = now
		}
		due := h.Times().Used.Add(limit - idleWarnAhead)
		if !now.Before(due) {
			a.idleWarn.Set(&idleWarning{
				open:     ui.NewSignal(true),
				tick:     ui.NewSignal[uint64](0),
				tab:      h,
				deadline: now.Add(idleWarnAhead),
				used:     h.Times().Used,
			})
			a.notifyIdleTx(h, "Transaction rolls back soon", "unless you keep it open")
			return capShared(time.Second)
		}
		if wait := due.Sub(now); next < 0 || wait < next {
			next = wait
		}
	}
	if next > 0 {
		return capShared(next)
	}
	return capShared(0)
}

func (a *App) idleWarningOverlay() {
	ui.DynamicOn(a.idleWarn.Get, func(w *idleWarning) {
		if w == nil {
			return
		}
		if w.open == nil {
			w.open = ui.NewSignal(true)
		}
		if w.tick == nil {
			w.tick = ui.NewSignal[uint64](0)
		}
		cfg := w.tab.Connection().Config
		msg := func() string {
			w.tick.Get()
			now := a.Now()
			left := max(0, int(w.deadline.Sub(now).Round(time.Second).Seconds()))
			idle := now.Sub(w.tab.Times().Used)
			if idle >= time.Minute {
				idle = idle.Round(time.Minute)
			} else {
				idle = idle.Round(time.Second)
			}
			return fmt.Sprintf("The transaction of %s on %s has been idle for %s. It holds its locks until it ends, so it will be rolled back in %d seconds.",
				w.tab.Title(), cfg.Name, idle, left)
		}
		widgets.EnvModal(w.open, host.ConnConfig(a, w.tab.Connection()), widgets.DialogSmall, func() {
			ui.Column().Style(s.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
				widgets.DialogTitle("Roll back the idle transaction?")
				ui.Text(msg).Style(s.TextColor(widgets.MutedColor()))
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Justify(s.End)).Children(func() {
					ui.Button("Keep Open").OnClick(func() {
						w.answered = true
						w.tab.Times().Used = a.Now() // a new idle period starts
						w.open.Set(false)
						if a.idleWarn.Peek() == w {
							a.idleWarn.Clear()
						}
						a.txKick.Set(a.txKick.Peek() + 1)
					})
					widgets.OnClick(ui.Button("Commit"), func() string {
						return widgets.When(w.tab.TxFailed(), "The transaction failed: it can only be rolled back")
					}, func() {
						w.answered = true
						h := w.tab
						h.Times().Used = a.Now()
						w.open.Set(false)
						if a.idleWarn.Peek() == w {
							a.idleWarn.Clear()
						}
						h.FinishTx(true, func(err error) {
							if err != nil && !errors.Is(err, db.ErrNoTransaction) {
								if h.OpenTx() {
									h.Times().Used = a.Now()
								}
								a.ShowReport(widgets.ErrorReportOf("Could not commit", err))
							}
						})
					})
					ui.PrimaryButton("Roll Back").OnClick(func() {
						w.answered = true
						w.deadline = a.Now()
						w.open.Set(false)
						a.txKick.Set(a.txKick.Peek() + 1)
					})
				})
			})
		})
		ui.Watch(w.open.Get, func(open, _ bool) {
			if !open && !w.answered {
				w.tab.Times().Used = a.Now() // dismissed: a new idle period starts
				if a.idleWarn.Peek() == w {
					a.idleWarn.Clear()
				}
				a.txKick.Set(a.txKick.Peek() + 1)
			}
		})
	})
}

// txIndicator lists the open transactions in the title bar. It says,
// in its text and its color, when one failed or is on production, so
// that the risk shows without opening it.
func (a *App) txIndicator() {
	summary := func() (count int, label string, tone s.Color, tip string) {
		txs := a.openTxTabs()
		count = len(txs)
		if count == 0 {
			return 0, "", s.Palette.Warning, ""
		}
		label = "1 open transaction"
		if count > 1 {
			label = fmt.Sprintf("%d open transactions", count)
		}
		var failed, prod []string
		for _, h := range txs {
			if h.TxFailed() {
				failed = append(failed, h.Title())
			}
			if cn := h.Connection(); cn != nil {
				a.TrackConn(cn)
				if cn.Config.Env == db.Production {
					prod = append(prod, cn.Config.Name)
				}
			}
		}
		tone = s.Palette.Warning
		var tips []string
		if len(failed) > 0 {
			label += fmt.Sprintf(" · %d failed", len(failed))
			tone = s.Palette.Danger
			tips = append(tips, "Failed, roll back to go on: "+strings.Join(failed, ", "))
		}
		if len(prod) > 0 {
			label += " · PROD"
			if len(failed) == 0 {
				tone = widgets.EnvironmentColor(db.Production)
			}
			tips = append(tips, "On production: "+strings.Join(slices.Compact(slices.Sorted(slices.Values(prod))), ", "))
		}
		return count, label, tone, strings.Join(tips, "\n")
	}

	ui.Show(func() bool { return len(a.openTxTabs()) > 0 }, func() {
		labelFn := func() string { _, l, _, _ := summary(); return l }
		tipFn := func() string { _, _, _, t := summary(); return t }
		b := widgets.Appear(ui.ButtonBase().Key("open-transactions").Style(
			s.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceSM)),
			s.Radius(widgets.RadiusSmall),
			s.BorderWidth(1),
			s.BorderColor(s.Transparent),
			s.Dynamic(func() s.Attr {
				_, _, tone, _ := summary()
				return s.Of(
					s.Background(widgets.TintStrong(tone)),
					s.Hover(s.BorderColor(tone)),
				)
			}),
		).Label(labelFn).Tooltip(tipFn))
		b.Children(func() {
			ui.Text(labelFn).Style(widgets.FontSize(widgets.TextSmall), s.FontWeight(s.Bold)).ContentTransition(ui.ContentTransition{})
		})
		b.Menu(func(m *ui.Menu) {
			m.Item("Pending Transactions…").OnClick(func() {
				a.openPendingTx()
			})
			m.Separator()
			now := a.Now()
			for _, h := range a.openTxTabs() {
				h := h
				item := h.Title() + " — " + h.Connection().Config.Name
				if opened := h.Times().Opened; !opened.IsZero() {
					item += " — open " + now.Sub(opened).Round(time.Second).String()
				}
				m.Item(item).OnClick(func() {
					a.ActivateTab(func(t widgets.Tab) bool { return t == h })
				})
			}
		})
	})
}

// notifyIdleTx tells of h's idle transaction at once, the rollback in
// place of the warning before it.
func (a *App) notifyIdleTx(h txHolder, title, why string) {
	body := h.Title() + " on " + h.Connection().Config.Name + ": " + why
	a.Notify(host.Notice{AtRisk: true, Title: title, Body: body, Tab: h, ID: fmt.Sprintf("idle-tx:%p", h)})
}
