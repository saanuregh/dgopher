package app

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/keymap"
	"dgopher/internal/safety"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
)

// AskConfirm asks before running something: at once, or after the
// requests already asked, which a new one never replaces. The caller may
// set the returned request's other answers.
func (a *App) AskConfirm(cn *connection.Conn, v safety.Verdict, title, action, preview string, onConfirm func()) *widgets.ConfirmRequest {
	cfg := cn.Config
	if v.TypeName && v.TypeWhat != "" {
		// The bucket is what it asks about, whatever runs the write.
		title = "Write to a production bucket?"
	}
	confirmed := func() {
		detail := title + " — " + strings.Join(v.Reasons, "; ")
		switch {
		case v.TypeName && v.TypeWhat != "":
			detail += " (confirmed by typing the storage credential's name)"
		case v.TypeName:
			detail += " (confirmed by typing the connection's name)"
		}
		a.Record(&cfg, audit.Event{Kind: audit.KindConfirm, Statement: preview, Detail: detail})
		onConfirm()
	}
	r := &widgets.ConfirmRequest{Open: true, Conn: cn, Title: title, Reasons: v.Reasons, Preview: preview,
		TypeName: v.TypeName, TypeWhat: v.TypeWhat, Action: action, OnConfirm: confirmed}
	if a.confirm != nil {
		a.confirmQueue = append(a.confirmQueue, r)
	} else {
		a.confirm = r
	}
	return r
}

// advanceConfirm promotes the next queued confirmation, or clears the active one.
func (a *App) advanceConfirm() {
	if len(a.confirmQueue) > 0 {
		a.confirm, a.confirmQueue = a.confirmQueue[0], a.confirmQueue[1:]
		return
	}
	a.confirm = nil
}

// dismissConfirm closes a confirmation that is no longer needed, whether
// shown now or waiting in the queue, without running its OnCancel.
func (a *App) dismissConfirm(r *widgets.ConfirmRequest) {
	if r == nil {
		return
	}
	r.Open, r.Answered = false, true
	if a.confirm == r {
		a.advanceConfirm()
		return
	}
	a.confirmQueue = slices.DeleteFunc(a.confirmQueue, func(x *widgets.ConfirmRequest) bool { return x == r })
}

// RecordBlocked notes in the audit log what the safety policy refused.
func (a *App) RecordBlocked(cn *connection.Conn, why, what string) {
	a.Record(&cn.Config, audit.Event{Kind: audit.KindBlocked, Statement: what, Detail: why})
}

// dialogs builds the window's dialogs.
func (a *App) dialogs(c *ui.Context) {
	drawOverlay(a, c, &a.dialogSlots.connForm)
	drawOverlay(a, c, &a.dialogSlots.storageSheet)
	drawOverlay(a, c, &a.dialogSlots.palette)
	drawOverlay(a, c, &a.dialogSlots.settings)
}

// questions draws the questions, above every other dialog that may ask them.
func (a *App) questions(c *ui.Context) {
	if r := a.confirm; r != nil {
		widgets.ConfirmView(c, r)
		if !r.Open {
			if !r.Answered && r.OnCancel != nil {
				r.OnCancel()
			}
			a.advanceConfirm()
		}
	}
	a.connectSurface(c)
	drawOverlay(a, c, &a.dialogSlots.extensions)
	drawOverlay(a, c, &a.dialogSlots.cloudOptIn)
	if p := a.pending; p != nil {
		title := "Apply " + widgets.Count(p.n, "pending change") + " first?"
		switch widgets.Prompt(c, &p.open, title, "Reading the rows again shows them as the database has them: the changes not applied yet are written first, or dropped.",
			widgets.PromptButton{Label: "Cancel", Focus: true},
			widgets.PromptButton{Label: "Discard"},
			widgets.PromptButton{Label: "Apply…"},
		) {
		case 0, widgets.PromptDismissed:
			if p.cancel != nil {
				p.cancel()
			}
		case 1:
			p.discard()
		case 2:
			p.apply()
		}
		// An answer may ask again, as for the next result's changes:
		// that question stays.
		if !p.open && a.pending == p {
			a.pending = nil
		}
	}
	if r := a.closing; r != nil {
		action := cmp.Or(r.action, "Close")
		if len(r.txs) > 0 {
			failed := slices.ContainsFunc(r.txs, func(h txHolder) bool { return h != nil && h.TxFailed() })
			switch widgets.Prompt(c, &r.open, r.title, r.reason,
				widgets.PromptButton{Label: "Cancel", Focus: true},
				widgets.PromptButton{Label: "Roll Back and " + action},
				widgets.PromptButton{Label: "Commit and " + action, Why: widgets.When(failed, "A failed transaction can only be rolled back")},
			) {
			case 1:
				r.onClose()
			case 2:
				a.commitThen(r.txs, r.onClose)
			}
		} else if widgets.Prompt(c, &r.open, r.title, r.reason,
			widgets.PromptButton{Label: "Cancel", Focus: true},
			widgets.PromptButton{Label: action, Tone: widgets.PromptDanger},
		) == 1 {
			r.onClose()
		}
		if !r.open {
			a.closing = nil
		}
	}
	if al := a.frontAlert(); al != nil {
		r := al.report
		if n := len(a.alerts); n > 1 {
			r.Title += fmt.Sprintf(" (1 of %d)", n)
		}
		// OK ends the card's row of buttons, after the report's actions.
		r.Actions = append(slices.Clip(r.Actions), widgets.ErrorAction{Label: "OK"})
		widgets.Modal(c, &al.open, widgets.DialogSmall, func() {
			ui.Column(c).Children(func() {
				if widgets.ErrorCard(c, r, &al.details, a.WriteClipboard) ||
					keymap.Pressed(c, keymap.ConfirmDialog) || c.Shortcut(0, ui.KeyEnter) {
					al.open = false
				}
			})
		})
		if !al.open {
			a.alerts = slices.DeleteFunc(a.alerts, func(x *alertRequest) bool { return x == al })
		}
	}
}
