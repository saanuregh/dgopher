package app

import (
	"cmp"
	"fmt"
	"maps"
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

// RecordBlocked notes in the audit log what the safety policy refused.
func (a *App) RecordBlocked(cn *connection.Conn, why, what string) {
	a.Record(&cn.Config, audit.Event{Kind: audit.KindBlocked, Statement: what, Detail: why})
}

// dialogs builds the window's dialogs.
func (a *App) dialogs(c *ui.Context) {
	if a.connForm != nil {
		a.connFormView(c)
		if f := a.connForm; !f.open {
			// What its route asked of the connect it began is not asked
			// elsewhere once the sheet is closed: it is cancelled.
			if fl := a.flowOf(f.connecting); f.connecting != nil && fl != nil && fl.asking() {
				a.cancelFlow(fl)
			}
			a.connForm = nil
		}
	}
	a.storageSheetView(c)
	if a.palette != nil {
		a.paletteView(c)
	}
	if a.settingsOpen {
		a.settingsView(c)
	}
}

// questions draws the questions, above every other dialog that may ask them.
func (a *App) questions(c *ui.Context) {
	if r := a.confirm; r != nil {
		widgets.ConfirmView(c, r)
		if !r.Open {
			if !r.Answered && r.OnCancel != nil {
				r.OnCancel()
			}
			a.confirm = nil
			if len(a.confirmQueue) > 0 {
				a.confirm, a.confirmQueue = a.confirmQueue[0], a.confirmQueue[1:]
			}
		}
	}
	a.connectSurface(c)
	a.extensionsView(c)
	a.cloudOptInView(c)
	if p := a.pending; p != nil {
		title := "Apply " + widgets.Count(p.n, "pending change") + " first?"
		switch widgets.Prompt(c, &p.open, title, "Reading the rows again shows them as the database has them: the changes not applied yet are written first, or dropped.", "Cancel", "Discard", "Apply…") {
		case 0, widgets.PromptDismissed:
			p.cancel()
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
			switch widgets.Prompt(c, &r.open, r.title, r.reason, "Cancel", "Roll Back and "+action, "Commit and "+action) {
			case 1:
				r.onClose()
			case 2:
				a.commitThen(r.txs, r.onClose)
			}
		} else if widgets.Prompt(c, &r.open, r.title, r.reason, "Cancel", action) == 1 {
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

// askDeleteConn asks before deleting a saved connection, once its
// project may be written.
func (a *App) askDeleteConn(cn *connection.Conn) {
	if err := cn.Project.Writable(); err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not delete "+cn.Config.Name, err))
		return
	}
	a.requestEnd(endDelete, "Delete "+cn.Config.Name+"?", "Delete", a.tabsOf(cn), []*connection.Conn{cn}, func() {
		// The file may have changed while the question was open.
		if err := cn.Project.Writable(); err != nil {
			a.ShowReport(widgets.ErrorReportOf("Could not delete "+cn.Config.Name, err))
			return
		}
		a.closeConnection(cn)
		for i, x := range a.conns {
			if x == cn {
				a.conns = append(a.conns[:i], a.conns[i+1:]...)
				break
			}
		}
		a.deleteSecrets(&cn.Config)
		a.forgetConn(cn)
		a.saveProject(cn.Project)
		a.Record(&cn.Config, audit.Event{Kind: audit.KindConfig, Detail: "connection deleted"})
	})
}

func (a *App) duplicateConn(cn *connection.Conn) {
	if err := cn.Project.Writable(); err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not duplicate "+cn.Config.Name, err))
		return
	}
	cfg := cn.Config
	var unread map[string]error
	if passwordInKeychain(&cfg) {
		unread = a.loadSecrets(&cfg)
	} else {
		loaded := cfg
		unread = a.loadSecrets(&loaded)
		cfg.SSH.Password, cfg.SSH.KeyPassphrase = loaded.SSH.Password, loaded.SSH.KeyPassphrase
		// Only the SSH secrets are copied.
		maps.DeleteFunc(unread, func(what string, _ error) bool { return !strings.HasPrefix(what, "ssh-") })
	}
	cfg.Name += " copy"
	cfg.ID = a.uniqueConnID(cn.Project, cfg.Name)
	if err := a.saveSecrets(&cfg, !cfg.AskPassword, unread); err != nil {
		a.ShowReport(widgets.ErrorReportOf("Could not save the password in the keychain", err))
		return
	}
	dup := &connection.Conn{Config: withoutSecrets(cfg), Project: cn.Project}
	dup.Reset()
	a.conns = append(a.conns, dup)
	if a.trusted(cn) {
		a.trust(dup)
	}
	a.saveProject(cn.Project)
	if len(unread) > 0 {
		a.Toast("Couldn't copy a saved password of "+cn.Config.Name+": the keychain could not be read. Type it in the copy's settings.",
			"Edit Connection", func() { a.openConnForm(dup) })
	}
}
