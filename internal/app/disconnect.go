package app

import (
	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/dataview"
	"dgopher/internal/ui/query"
)

// disconnect closes a connection the user disconnected, keeping its tabs:
// editors connect again at their next run, and the tabs showing what the
// connection holds wait for it, as at start, where they were. The table
// designer, with nothing to wait with, closes.
func (a *App) disconnect(cn *connection.Conn) {
	a.releaseTabs(cn)
	a.dropConnection(cn, "")
}

// releaseTabs lets the tabs of a connection that closes give up their
// sessions, as disconnect says; an open transaction's rollback is audited.
func (a *App) releaseTabs(cn *connection.Conn) { a.releaseTabsAs(cn, (*query.Tab).Disconnected) }

// releaseTabsAs is releaseTabs, whose editors give their session up with
// editor.
func (a *App) releaseTabsAs(cn *connection.Conn, editor func(*query.Tab)) {
	for _, t := range a.everyTab() {
		if t.Connection() != cn {
			continue
		}
		switch t := t.(type) {
		case *query.Tab:
			editor(t)
		case *waitingTab:
		default:
			s, ok := savedTabOf(t)
			if !ok {
				a.removeTab(t)
				t.Close()
				continue
			}
			a.ReplaceTab(t, &waitingTab{a: a, conn: cn, saved: s})
		}
	}
}

// closeConnection closes a connection with its tabs, as when it goes.
func (a *App) closeConnection(cn *connection.Conn) {
	for _, t := range a.everyTab() {
		if t.Connection() == cn {
			a.removeTab(t)
			t.Close()
		}
	}
	a.dropConnection(cn, "")
}

// dropConnection closes a connection whose tabs let it go: its jobs stop,
// its pools close, and what is known of its schema goes. detail, in the
// audit log, says why when it is not asked.
func (a *App) dropConnection(cn *connection.Conn, detail string) {
	jobs := a.jobsOf(cn)
	cn.Generation++
	// A connect under way stops, and what waited for it never runs.
	a.endAttempt(cn, nil)
	cn.Waiters = nil
	opened, proc, cfg := cn.Store, cn.Command, cn.Config
	if opened != nil {
		a.Record(&cn.Config, audit.Event{Kind: audit.KindDisconnect, Detail: detail})
	}
	cn.Store, cn.Command, cn.Status, cn.Err, cn.ErrKind, cn.Cause = nil, nil, connection.StatusIdle, "", db.ProblemUnknown, nil
	cn.Reset()
	// The work running on the pool ends first, rolling back what it left
	// open there; then what connecting started on this computer, which a
	// connect after this one waits for.
	ended := a.endingOf(cn, cfg, proc, opened != nil)
	go func() {
		defer ended()
		defer dataview.RecoverBackground(a.Post, a.ShowReport, nil)
		stopJobs(jobs)
		closeStore(opened)
	}()
}

// closeStore closes a connection's store, if one opened.
func closeStore(s db.Store) {
	if s != nil {
		s.Close()
	}
}

// loadSchemas reads the schemas of a connection's database, and opens its
// default schema in the navigator when it was asked to.
func (a *App) loadSchemas(cn *connection.Conn, database string) {
	connection.LoadSchemas(a, cn, database, func() {
		if database == "" && cn.ExpandWhenLoaded {
			cn.ExpandWhenLoaded = false
			a.expandDefaults(cn)
		}
	})
}

// refresh forgets what is known of a connection's schema.
func (a *App) refresh(cn *connection.Conn) {
	if cn.Status != connection.StatusConnected {
		return
	}
	cn.Reset()
	delete(a.nav.docs, cn.Config.ID)
	if cn.DB() != nil {
		a.loadSchemas(cn, "")
	}
}
