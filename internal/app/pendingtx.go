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
	rows      []*pendingRow
	rowsVer   *ui.Signal[uint64]
	cursor    *ui.Signal[*pendingRow]
	chosen    map[*pendingRow]bool
	chosenVer *ui.Signal[uint64]
	// outcome is what the last action did, or why a key did nothing, and
	// outcomeDetail every reason it gave, shown on hover.
	outcome, outcomeDetail *ui.Signal[string]
	ask                    *ui.Signal[*pendingCommitAsk]
	// drawn is when the tab was last drawn: a gap says it was hidden.
	drawn time.Time
	// revealVer scrolls the cursor row into view, once it moved by a key.
	revealVer *ui.Signal[uint64]
	// tickVer refreshes ages, busy durations, and transaction state every second.
	tickVer *ui.Signal[uint64]
	// present are the tabs open this frame that may hold a transaction.
	present map[txHolder]bool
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
	open *ui.Signal[bool]
	rows []*pendingRow
}

// pendingHiddenAfter is how long a tab with rows goes undrawn before it
// counts as hidden: shown, it is drawn every second (View).
const pendingHiddenAfter = 2 * time.Second

func newPendingTxTab(a *App) *pendingTxTab {
	return &pendingTxTab{
		a:             a,
		rowsVer:       ui.NewSignal[uint64](0),
		cursor:        ui.NewSignal[*pendingRow](nil),
		chosen:        map[*pendingRow]bool{},
		chosenVer:     ui.NewSignal[uint64](0),
		outcome:       ui.NewSignal(""),
		outcomeDetail: ui.NewSignal(""),
		ask:           ui.NewSignal[*pendingCommitAsk](nil),
		revealVer:     ui.NewSignal[uint64](0),
		tickVer:       ui.NewSignal[uint64](0),
	}
}

func (t *pendingTxTab) ensure() {
	if t.rowsVer == nil {
		t.rowsVer = ui.NewSignal[uint64](0)
	}
	if t.cursor == nil {
		t.cursor = ui.NewSignal[*pendingRow](nil)
	}
	if t.chosen == nil {
		t.chosen = map[*pendingRow]bool{}
	}
	if t.chosenVer == nil {
		t.chosenVer = ui.NewSignal[uint64](0)
	}
	if t.outcome == nil {
		t.outcome = ui.NewSignal("")
	}
	if t.outcomeDetail == nil {
		t.outcomeDetail = ui.NewSignal("")
	}
	if t.ask == nil {
		t.ask = ui.NewSignal[*pendingCommitAsk](nil)
	}
	if t.revealVer == nil {
		t.revealVer = ui.NewSignal[uint64](0)
	}
	if t.tickVer == nil {
		t.tickVer = ui.NewSignal[uint64](0)
	}
}

func (a *App) openPendingTx() {
	if a.ActivateTab(func(t widgets.Tab) bool { _, ok := t.(*pendingTxTab); return ok }) {
		return
	}
	a.AddTab(newPendingTxTab(a))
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

func (t *pendingTxTab) bumpRows()   { t.rowsVer.Set(t.rowsVer.Peek() + 1) }
func (t *pendingTxTab) bumpChosen() { t.chosenVer.Set(t.chosenVer.Peek() + 1) }

// follow lists transactions opened since the last frame, and marks those
// that ended elsewhere. Shown again after being hidden, it drops the rows
// that ended, there or meanwhile.
func (t *pendingTxTab) follow() {
	t.ensure()
	now := t.a.Now()
	t.present = map[txHolder]bool{}
	for _, o := range t.a.everyTab() {
		if h, ok := o.(txHolder); ok {
			t.present[h] = true
		}
	}
	changed := false
	if !t.drawn.IsZero() && now.Sub(t.drawn) > pendingHiddenAfter {
		prevLen := len(t.rows)
		t.rows = slices.DeleteFunc(t.rows, func(r *pendingRow) bool { return !t.isOpen(r) })
		if len(t.rows) != prevLen {
			changed = true
		}
		if !slices.Contains(t.rows, t.cursor.Peek()) {
			t.cursor.Set(nil)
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
			changed = true
		case !t.isOpen(r):
			how := "ended in its tab"
			if ir := t.a.idleRolledBack; ir.h == r.h && ir.opened.Equal(r.opened) {
				how = "rolled back (idle)"
			}
			t.markEnded(r, how)
			changed = true
		case !r.h.Busy():
			// Busy, the owner may be ending it: the tabs inside see it end
			// first, and their logs with it.
			r.inside = t.insideOf(r)
		}
	}
	chosenChanged := false
	for r := range t.chosen {
		if r.ended != "" {
			delete(t.chosen, r)
			chosenChanged = true
		}
	}
	for _, h := range t.a.openTxTabs() {
		opened := h.Times().Opened
		if opened.IsZero() {
			continue // ended by a statement of a run still going: the next begins it
		}
		if !slices.ContainsFunc(t.rows, func(r *pendingRow) bool { return r.h == h && r.opened.Equal(opened) }) {
			row := &pendingRow{h: h, opened: opened, before: h.Log().Previous()}
			if !h.Busy() {
				row.inside = t.insideOf(row)
			}
			t.rows = append(t.rows, row)
			changed = true
		}
	}
	if t.cursor.Peek() == nil && len(t.rows) > 0 {
		t.cursor.Set(t.rows[0])
	}
	if changed {
		t.bumpRows()
	}
	if chosenChanged {
		t.bumpChosen()
	}
	t.tickVer.Set(t.tickVer.Peek() + 1)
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
	t.rowsVer.Get()
	t.chosenVer.Get()
	var out []*pendingRow
	for _, r := range t.rows {
		if t.chosen[r] && t.isOpen(r) {
			out = append(out, r)
		}
	}
	cur := t.cursor.Get()
	if len(out) == 0 && cur != nil && t.isOpen(cur) {
		out = append(out, cur)
	}
	return out
}

// endWhy says why the chosen transactions cannot be committed, or rolled
// back, "" when they can.
func (t *pendingTxTab) endWhy(commit bool) string {
	t.tickVer.Get()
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
	if why := ui.Untrack(func() string { return t.endWhy(commit) }); why != "" {
		t.outcome.Set(why)
		t.outcomeDetail.Set("")
		return
	}
	rows := ui.Untrack(t.targets)
	if commit && (len(rows) > 1 || slices.ContainsFunc(rows, onProduction)) {
		t.ask.Set(&pendingCommitAsk{open: ui.NewSignal(true), rows: rows})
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
	text, detail := outcomeText(0, done, failed, reasons)
	t.outcome.Set(text)
	t.outcomeDetail.Set(detail)
	if len(live) == 0 {
		t.bumpRows()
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
		text, detail := outcomeText(ok, done, failed, reasons)
		t.outcome.Set(text)
		t.outcomeDetail.Set(detail)
		t.bumpRows()
		t.bumpChosen()
		t.tickVer.Set(t.tickVer.Peek() + 1)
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
	cur := t.cursor.Peek()
	if cur == nil {
		t.outcome.Set("No transaction is chosen")
		t.outcomeDetail.Set("")
		return
	}
	h := cur.h
	if !t.a.ActivateTab(func(o widgets.Tab) bool { return o == h }) {
		t.outcome.Set(h.Title() + " is closed")
		t.outcomeDetail.Set("")
	}
}

// copyStatements copies what the cursor row's transaction ran, as a
// script to run again; those that begin or end a transaction are left
// out.
func (t *pendingTxTab) copyStatements() {
	cur := t.cursor.Peek()
	if cur == nil {
		return
	}
	ran, earlier := cur.statements()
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
		t.outcome.Set(strings.Join(append([]string{"No statements to copy"}, left...), " · "))
		t.outcomeDetail.Set("")
		return
	}
	t.a.WriteClipboard(strings.Join(sqls, "\n"))
	t.outcome.Set(strings.Join(append([]string{"Copied " + widgets.Count(len(sqls), "statement")}, left...), " · "))
	t.outcomeDetail.Set("")
}

// move puts the cursor step rows on; extend keeps the rows between
// chosen, as Shift does, and otherwise only the cursor's is.
func (t *pendingTxTab) move(step int, extend bool) {
	if len(t.rows) == 0 {
		return
	}
	cur := t.cursor.Peek()
	i := max(0, slices.Index(t.rows, cur))
	i = min(max(i+step, 0), len(t.rows)-1)
	if !extend {
		clear(t.chosen)
	}
	t.chosen[cur] = cur != nil && (extend || t.chosen[cur])
	next := t.rows[i]
	t.cursor.Set(next)
	t.chosen[next] = true
	t.bumpChosen()
	t.revealVer.Set(t.revealVer.Peek() + 1)
}

// click chooses a row as a list does: alone, toggled with ⌘, or the rows
// from the cursor with ⇧.
func (t *pendingTxTab) click(r *pendingRow, mods ui.Modifiers) {
	cur := t.cursor.Peek()
	switch {
	case mods&ui.Shift != 0 && cur != nil:
		from, to := slices.Index(t.rows, cur), slices.Index(t.rows, r)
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
	t.cursor.Set(r)
	t.bumpChosen()
}

// chooseAll chooses every open row.
func (t *pendingTxTab) chooseAll() {
	clear(t.chosen)
	for _, r := range t.rows {
		if t.isOpen(r) {
			t.chosen[r] = true
		}
	}
	t.bumpChosen()
}

// chosenCount is how many open rows are chosen.
func (t *pendingTxTab) chosenCount() int {
	t.chosenVer.Get()
	n := 0
	for r, on := range t.chosen {
		if on && t.isOpen(r) {
			n++
		}
	}
	return n
}

// shortAge writes how long a transaction has been open: 48s, 3m12s, 2h05m.
func shortAge(d time.Duration) string {
	s := int(d / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm%02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh%02dm", s/3600, s/60%60)
}
