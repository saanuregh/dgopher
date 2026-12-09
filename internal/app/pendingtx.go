package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// pendingTxTab lists the open transaction of every tab, with what each
// ran, and commits or rolls back those chosen.
type pendingTxTab struct {
	a *App
	// rows are by when their transaction opened, never sorted again, so
	// that none moves under the keys; an ended row stays, dimmed, until
	// the tab is shown again (follow).
	rows   []*pendingRow
	cursor *pendingRow
	chosen map[*pendingRow]bool
	// outcome is what the last action did, or why a key did nothing, and
	// outcomeDetail every reason it gave, shown on hover.
	outcome, outcomeDetail string
	ask                    *pendingCommitAsk
	// drawn is when the tab was last drawn: a gap says it was hidden.
	drawn time.Time
	// reveal scrolls the cursor row into view, once it moved by a key.
	reveal bool
	// refocus gives the list the focus again, once the question closed.
	refocus bool
	// present are the tabs open this frame that may hold a transaction.
	present map[txHolder]bool
	// statementList scrolls the statements of paneRow, the row they are
	// of.
	statementList ui.ListState
	paneRow       *pendingRow
}

// pendingRow is one transaction: a tab's, from when it opened.
type pendingRow struct {
	h      txHolder
	opened time.Time
	// ended says how it ended, "" while it is open; own is then the log its
	// tab kept of it.
	ended string
	own   *connection.TxLog
	// inside is what tabs running inside it, on a connection every session
	// shares, ran there, as last seen: their logs end with it.
	inside pendingInside
	// note says why the last action left it open, "" when none did.
	note string
	// before is its tab's log of the transaction before it, as the row
	// began: the same one as it ends, the transaction logged nothing.
	before *connection.TxLog
	// busySince is when its tab was first seen busy, zero while it is not.
	busySince time.Time
}

// pendingInside is what the tabs inside a transaction ran in it.
type pendingInside struct {
	ran     []connection.TxStatement
	earlier int
	stmts   int
	changed int64
}

// pendingCommitAsk asks before a commit of more than one transaction, or
// of one on production.
type pendingCommitAsk struct {
	open bool
	rows []*pendingRow
}

// pendingHiddenAfter is how long a tab with rows goes undrawn before it
// counts as hidden: shown, it is drawn every second (View).
const pendingHiddenAfter = 2 * time.Second

func (a *App) openPendingTx() {
	if a.ActivateTab(func(t widgets.Tab) bool { _, ok := t.(*pendingTxTab); return ok }) {
		return
	}
	a.AddTab(&pendingTxTab{a: a, chosen: map[*pendingRow]bool{}})
}

func (t *pendingTxTab) Title() string                { return "Pending Transactions" }
func (t *pendingTxTab) Connection() *connection.Conn { return nil }
func (t *pendingTxTab) Icon() *ui.SVG                { return widgets.IconLayers }
func (t *pendingTxTab) CloseReason() string          { return "" }
func (t *pendingTxTab) Close()                       {}

// isOpen reports whether the row's transaction is still the one open in
// its tab, a tab still open.
func (t *pendingTxTab) isOpen(r *pendingRow) bool {
	return r.ended == "" && t.present[r.h] && r.h.OpenTx() && r.h.Times().Opened.Equal(r.opened)
}

// follow lists transactions opened since the last frame, and marks those
// that ended elsewhere. Shown again after being hidden, it drops the rows
// that ended, there or meanwhile.
func (t *pendingTxTab) follow() {
	now := t.a.now
	t.present = map[txHolder]bool{}
	for _, o := range t.a.everyTab() {
		if h, ok := o.(txHolder); ok {
			t.present[h] = true
		}
	}
	if !t.drawn.IsZero() && now.Sub(t.drawn) > pendingHiddenAfter {
		t.rows = slices.DeleteFunc(t.rows, func(r *pendingRow) bool { return !t.isOpen(r) })
		if !slices.Contains(t.rows, t.cursor) {
			t.cursor = nil
		}
	}
	t.drawn = now
	for _, r := range t.rows {
		switch busy := r.h.Busy(); {
		case !busy:
			r.busySince = time.Time{}
		case r.busySince.IsZero():
			r.busySince = now
		}
		switch {
		case r.ended != "":
		case !t.present[r.h]:
			t.markEnded(r, "ended with its tab")
		case !t.isOpen(r):
			how := "ended in its tab"
			if ir := t.a.idleRolledBack; ir.h == r.h && ir.opened.Equal(r.opened) {
				how = "rolled back (idle)"
			}
			t.markEnded(r, how)
		case !r.h.Busy():
			// Busy, the owner may be ending it: the tabs inside see it end
			// first, and their logs with it.
			r.inside = t.insideOf(r)
		}
	}
	for r := range t.chosen {
		if r.ended != "" {
			delete(t.chosen, r)
		}
	}
	for _, h := range t.a.openTxTabs() {
		opened := h.Times().Opened
		if opened.IsZero() {
			continue // ended by a statement of a run still going: the next begins it
		}
		if !slices.ContainsFunc(t.rows, func(r *pendingRow) bool { return r.h == h && r.opened.Equal(opened) }) {
			t.rows = append(t.rows, &pendingRow{h: h, opened: opened, before: h.Log().Previous()})
		}
	}
	if t.cursor == nil && len(t.rows) > 0 {
		t.cursor = t.rows[0]
	}
}

// markEnded marks the row ended, keeping what its transaction ran: its tab's
// log of it, which ended with it unless the tab closed first.
func (t *pendingTxTab) markEnded(r *pendingRow, how string) {
	r.ended, r.note = how, ""
	switch {
	case !t.present[r.h]:
		own := *r.h.Log()
		r.own = &own
	case r.h.Log().Previous() == r.before:
		r.own = &connection.TxLog{} // it logged nothing
	default:
		r.own = r.h.Log().Previous()
	}
}

// ownLog is the log of the row's tab of its transaction.
func (r *pendingRow) ownLog() *connection.TxLog {
	if r.ended != "" {
		return r.own
	}
	return r.h.Log()
}

// statements are what the row's transaction ran, with what tabs running
// inside it ran there, by time.
func (r *pendingRow) statements() (ran []connection.TxStatement, earlier int) {
	own := r.ownLog()
	ran, earlier = own.Statements(), own.Earlier()+r.inside.earlier
	if len(r.inside.ran) == 0 {
		return ran, earlier
	}
	ran = append(slices.Clone(ran), r.inside.ran...)
	slices.SortStableFunc(ran, func(x, y connection.TxStatement) int { return x.At.Compare(y.At) })
	return ran, earlier
}

// counts are the row's statements, and the rows they changed, those of
// the tabs inside it with them.
func (r *pendingRow) counts() (stmts int, changed int64) {
	own := r.ownLog()
	return own.Count() + r.inside.stmts, own.Changed() + r.inside.changed
}

// insideOf is what the tabs running inside the row's transaction, on a
// connection every session shares, ran there.
func (t *pendingTxTab) insideOf(r *pendingRow) pendingInside {
	var in pendingInside
	for _, h := range t.insiders(r) {
		log := h.Log()
		for _, s := range log.Statements() {
			s.Tab = h.Title()
			in.ran = append(in.ran, s)
		}
		in.earlier += log.Earlier()
		in.stmts += log.Count()
		in.changed += log.Changed()
	}
	return in
}

// insiders are the tabs whose statements run inside the row's
// transaction, on a connection every session shares.
func (t *pendingTxTab) insiders(r *pendingRow) []txHolder {
	var out []txHolder
	for _, o := range t.a.everyTab() {
		in, ok := o.(insideTxTab)
		h, holds := o.(txHolder)
		if !ok || !holds || h == r.h || o.Connection() != r.h.Connection() {
			continue
		}
		if _, inside := in.TxOwner(); inside {
			out = append(out, h)
		}
	}
	return out
}

// targets are the rows an action ends: those chosen that are open, or
// the cursor's when none is chosen.
func (t *pendingTxTab) targets() []*pendingRow {
	var out []*pendingRow
	for _, r := range t.rows {
		if t.chosen[r] && t.isOpen(r) {
			out = append(out, r)
		}
	}
	if len(out) == 0 && t.cursor != nil && t.isOpen(t.cursor) {
		out = append(out, t.cursor)
	}
	return out
}

// endWhy says why the chosen transactions cannot be committed, or rolled
// back, "" when they can.
func (t *pendingTxTab) endWhy(commit bool) string {
	rows := t.targets()
	if len(rows) == 0 {
		return "No open transaction is chosen"
	}
	if commit {
		for _, r := range rows {
			if r.h.TxFailed() {
				return "The transaction of " + r.h.Title() + " failed: roll it back"
			}
		}
	}
	return ""
}

// end commits or rolls back the chosen transactions: a commit of more
// than one, or of one on production, asks first.
func (t *pendingTxTab) end(commit bool) {
	if why := t.endWhy(commit); why != "" {
		t.outcome = why
		return
	}
	rows := t.targets()
	if commit && (len(rows) > 1 || slices.ContainsFunc(rows, onProduction)) {
		t.ask = &pendingCommitAsk{open: true, rows: rows}
		return
	}
	t.finish(rows, commit)
}

func onProduction(r *pendingRow) bool { return r.h.Connection().Config.Env == db.Production }

// finish ends the rows' transactions through FinishTx, as closing a tab
// does, so the audit log keeps the same entries, and says how each went.
// A row that ended since it was chosen is not sent again.
func (t *pendingTxTab) finish(rows []*pendingRow, commit bool) {
	done, failed := "committed", "not committed"
	if !commit {
		done, failed = "rolled back", "not rolled back"
	}
	var live []*pendingRow
	var reasons []string
	for _, r := range rows {
		r.note = ""
		if t.isOpen(r) {
			live = append(live, r)
			continue
		}
		reasons = append(reasons, r.h.Title()+": already ended")
	}
	t.outcome, t.outcomeDetail = outcomeText(0, done, failed, reasons)
	if len(live) == 0 {
		return
	}
	txs := make([]txHolder, len(live))
	for i, r := range live {
		txs[i] = r.h
	}
	endEach(txs, commit, func(errs []error) {
		ok := 0
		for i, err := range errs {
			r := live[i]
			switch {
			case err == nil:
				ok++
				t.markEnded(r, done)
			case errors.Is(err, db.ErrNoTransaction):
				t.markEnded(r, "ended in its tab")
				reasons = append(reasons, r.h.Title()+": already ended")
			default:
				why := err.Error()
				if !strings.HasPrefix(why, r.h.Title()) {
					why = r.h.Title() + ": " + why
				}
				reasons = append(reasons, why)
				short := failed + ": " + widgets.FirstLine(err.Error())
				if t.isOpen(r) {
					r.note = short
				} else {
					t.markEnded(r, short)
				}
			}
		}
		t.outcome, t.outcomeDetail = outcomeText(ok, done, failed, reasons)
	})
}

// outcomeText says how an action went, as "2 committed · 1 not
// committed: orders.sql: …" with the first reason, and every reason in
// detail.
func outcomeText(ok int, done, failed string, reasons []string) (text, detail string) {
	var parts []string
	if ok > 0 {
		parts = append(parts, fmt.Sprintf("%d %s", ok, done))
	}
	if len(reasons) > 0 {
		parts = append(parts, fmt.Sprintf("%d %s: %s", len(reasons), failed, reasons[0]))
	}
	return strings.Join(parts, " · "), strings.Join(reasons, "\n")
}

// goTo shows the cursor row's tab.
func (t *pendingTxTab) goTo() {
	if t.cursor == nil {
		t.outcome = "No transaction is chosen"
		return
	}
	h := t.cursor.h
	if !t.a.ActivateTab(func(o widgets.Tab) bool { return o == h }) {
		t.outcome = h.Title() + " is closed"
	}
}

// copyStatements copies what the cursor row's transaction ran, as a
// script to run again; those that begin or end a transaction are left
// out.
func (t *pendingTxTab) copyStatements() {
	if t.cursor == nil {
		return
	}
	ran, earlier := t.cursor.statements()
	var sqls []string
	partial := 0
	for _, s := range ran {
		switch {
		case s.Control:
		case s.Partial:
			partial++ // a secret hidden, a value inlined or the text cut: it would not run as it ran
		default:
			sqls = append(sqls, strings.TrimRight(s.SQL, "; \n\t")+";")
		}
	}
	var left []string
	if partial > 0 {
		left = append(left, fmt.Sprintf("%d left out, not as it ran", partial))
	}
	if earlier > 0 {
		left = append(left, fmt.Sprintf("%d earlier not kept", earlier))
	}
	if len(sqls) == 0 {
		t.outcome = strings.Join(append([]string{"No statements to copy"}, left...), " · ")
		return
	}
	t.a.WriteClipboard(strings.Join(sqls, "\n"))
	t.outcome = strings.Join(append([]string{"Copied " + widgets.Count(len(sqls), "statement")}, left...), " · ")
}

// move puts the cursor step rows on; extend keeps the rows between
// chosen, as Shift does, and otherwise only the cursor's is.
func (t *pendingTxTab) move(step int, extend bool) {
	if len(t.rows) == 0 {
		return
	}
	i := max(0, slices.Index(t.rows, t.cursor))
	i = min(max(i+step, 0), len(t.rows)-1)
	if !extend {
		clear(t.chosen)
	}
	t.chosen[t.cursor] = t.cursor != nil && (extend || t.chosen[t.cursor])
	t.cursor = t.rows[i]
	t.chosen[t.cursor] = true
	t.reveal = true
}

// click chooses a row as a list does: alone, toggled with ⌘, or the rows
// from the cursor with ⇧.
func (t *pendingTxTab) click(r *pendingRow, mods ui.Modifiers) {
	switch {
	case mods&ui.Shift != 0 && t.cursor != nil:
		from, to := slices.Index(t.rows, t.cursor), slices.Index(t.rows, r)
		if from > to {
			from, to = to, from
		}
		for _, x := range t.rows[from : to+1] {
			t.chosen[x] = true
		}
	case mods&ui.Cmd != 0:
		t.chosen[r] = !t.chosen[r]
	default:
		clear(t.chosen)
		t.chosen[r] = true
	}
	t.cursor = r
}

// chooseAll chooses every open row.
func (t *pendingTxTab) chooseAll() {
	clear(t.chosen)
	for _, r := range t.rows {
		if t.isOpen(r) {
			t.chosen[r] = true
		}
	}
}

// chosenCount is how many open rows are chosen.
func (t *pendingTxTab) chosenCount() int {
	n := 0
	for r, on := range t.chosen {
		if on && t.isOpen(r) {
			n++
		}
	}
	return n
}
