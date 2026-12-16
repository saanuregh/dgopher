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
	r := &widgets.ConfirmRequest{
		Open:      ui.NewSignal(true),
		Typed:     ui.NewSignal(""),
		Conn:      cn,
		Title:     title,
		Reasons:   v.Reasons,
		Preview:   preview,
		TypeName:  v.TypeName,
		TypeWhat:  v.TypeWhat,
		Action:    action,
		OnConfirm: confirmed,
	}
	if a.confirm.Peek() != nil {
		a.confirmQueue = append(a.confirmQueue, r)
	} else {
		a.confirm.Set(r)
	}
	return r
}

// advanceConfirm promotes the next queued confirmation, or clears the active one.
func (a *App) advanceConfirm() {
	if len(a.confirmQueue) > 0 {
		next := a.confirmQueue[0]
		a.confirmQueue = a.confirmQueue[1:]
		a.confirm.Set(next)
		return
	}
	a.confirm.Clear()
}

// dismissConfirm closes a confirmation that is no longer needed, whether
// shown now or waiting in the queue, without running its OnCancel.
func (a *App) dismissConfirm(r *widgets.ConfirmRequest) {
	if r == nil {
		return
	}
	r.Answered = true
	if r.Open != nil {
		r.Open.Set(false)
	}
	if a.confirm.Peek() == r {
		a.advanceConfirm()
		return
	}
	a.confirmQueue = slices.DeleteFunc(a.confirmQueue, func(x *widgets.ConfirmRequest) bool { return x == r })
}

// RecordBlocked notes in the audit log what the safety policy refused.
func (a *App) RecordBlocked(cn *connection.Conn, why, what string) {
	a.Record(&cn.Config, audit.Event{Kind: audit.KindBlocked, Statement: what, Detail: why})
}

// dialogs mounts the window's dialogs.
func (a *App) dialogs() {
	mountOverlay(a, &a.dialogSlots.connForm)
	mountOverlay(a, &a.dialogSlots.storageSheet)
	mountOverlay(a, &a.dialogSlots.palette)
	mountOverlay(a, &a.dialogSlots.settings)
}

// questions mounts the questions, above every other dialog that may ask them.
func (a *App) questions() {
	ui.DynamicOn(a.confirm.Get, func(r *widgets.ConfirmRequest) {
		if r == nil {
			return
		}
		widgets.ConfirmView(r)
		ui.Watch(r.Open.Get, func(open, _ bool) {
			if !open && a.confirm.Peek() == r {
				if !r.Answered && r.OnCancel != nil {
					r.OnCancel()
				}
				a.advanceConfirm()
			}
		})
	})
	a.connectSurface()
	mountOverlay(a, &a.dialogSlots.extensions)
	mountOverlay(a, &a.dialogSlots.cloudOptIn)
	ui.DynamicOn(a.pending.Get, func(p *pendingAsk) {
		if p == nil {
			return
		}
		title := "Apply " + widgets.Count(p.n, "pending change") + " first?"
		widgets.Prompt(p.open, title, "Reading the rows again shows them as the database has them: the changes not applied yet are written first, or dropped.",
			func(choice int) {
				// Clear before running the answer, which may ask again for
				// the next result's changes.
				if a.pending.Peek() == p {
					a.pending.Clear()
				}
				switch choice {
				case 0, widgets.PromptDismissed:
					if p.cancel != nil {
						p.cancel()
					}
				case 1:
					p.discard()
				case 2:
					p.apply()
				}
			},
			widgets.PromptButton{Label: "Cancel", Focus: true},
			widgets.PromptButton{Label: "Discard"},
			widgets.PromptButton{Label: "Apply…"},
		)
		ui.Watch(p.open.Get, func(open, _ bool) {
			if !open && a.pending.Peek() == p {
				a.pending.Clear()
			}
		})
	})
	ui.DynamicOn(a.closing.Get, func(r *closeRequest) {
		if r == nil {
			return
		}
		action := cmp.Or(r.action, "Close")
		clearClosing := func() {
			if a.closing.Peek() == r {
				a.closing.Clear()
			}
		}
		if len(r.txs) > 0 {
			failed := ui.Untrack(func() bool {
				return slices.ContainsFunc(r.txs, func(h txHolder) bool { return h != nil && h.TxFailed() })
			})
			widgets.Prompt(r.open, r.title, r.reason, func(choice int) {
				clearClosing()
				switch choice {
				case 1:
					r.onClose()
				case 2:
					a.commitThen(r.txs, r.onClose)
				}
			},
				widgets.PromptButton{Label: "Cancel", Focus: true},
				widgets.PromptButton{Label: "Roll Back and " + action},
				widgets.PromptButton{Label: "Commit and " + action, Why: widgets.When(failed, "A failed transaction can only be rolled back")},
			)
		} else {
			widgets.Prompt(r.open, r.title, r.reason, func(choice int) {
				clearClosing()
				if choice == 1 {
					r.onClose()
				}
			},
				widgets.PromptButton{Label: "Cancel", Focus: true},
				widgets.PromptButton{Label: action, Tone: widgets.PromptDanger},
			)
		}
		ui.Watch(r.open.Get, func(open, _ bool) {
			if !open {
				clearClosing()
			}
		})
	})
	ui.DynamicOn(a.frontAlert, func(al *alertRequest) {
		if al == nil {
			return
		}
		closeAlert := func() { al.open.Set(false) }
		widgets.Modal(al.open, widgets.DialogSmall, func() {
			ui.Column().Children(func() {
				keymap.On(keymap.ConfirmDialog, closeAlert)
				ui.Shortcut(0, ui.KeyEnter, closeAlert)
				ui.DynamicOn(a.alertCount, func(n int) {
					r := al.report
					if n > 1 {
						r.Title += fmt.Sprintf(" (1 of %d)", n)
					}
					// OK ends the card's row of buttons, after the report's actions.
					r.Actions = append(slices.Clip(r.Actions), widgets.ErrorAction{Label: "OK"})
					widgets.ErrorCard(r, al.details, a.WriteClipboard, closeAlert)
				})
			})
		})
		ui.Watch(al.open.Get, func(open, _ bool) {
			if !open {
				a.removeAlert(al)
			}
		})
	})
}
