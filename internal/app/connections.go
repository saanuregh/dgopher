package app

import (
	"maps"
	"strings"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/trust"
	"dgopher/internal/ui/widgets"
)

// refuseReadOnly says so and reports true when a connection is read-only.
func refuseReadOnly(a *App, cn *connection.Conn) bool {
	if cn.Config.ReadOnly {
		a.ShowError("Not allowed", cn.Config.Name+" is read-only.")
	}
	return cn.Config.ReadOnly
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
		a.forgetConnSig(cn)
		a.bumpConns()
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
	if trust.PasswordInKeychain(&cfg) {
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
	a.ensureConnSig(dup)
	a.conns = append(a.conns, dup)
	a.bumpConns()
	if a.trusted(cn) {
		a.trust(dup)
	}
	a.saveProject(cn.Project)
	if len(unread) > 0 {
		a.Toast("Couldn't copy a saved password of "+cn.Config.Name+": the keychain could not be read. Type it in the copy's settings.",
			"Edit Connection", func() { a.openConnForm(dup) })
	}
}
