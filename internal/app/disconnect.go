package app

import (
	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/query"
)

// disconnect closes a connection the user disconnected, keeping its tabs:
// editors connect again at their next run, and the tabs showing what the
// connection holds wait for it, as at start, where they were. The table
// designer, with nothing to wait with, closes. It returns a channel that
// closes once the pool has closed, or nil when nothing needed closing.
func (a *App) disconnect(cn *connection.Conn) <-chan struct{} {
	a.releaseTabs(cn)
	return a.dropConnectionWith(cn, "", nil)
}

// afterClosed runs then on the main thread once every channel of
// closing, as disconnect returns them, has closed; nil ones are already.
// A DuckDB file is opened again only after: DuckDB hands back a file
// still open as it was opened, and refuses it other settings.
func (a *App) afterClosed(closing []<-chan struct{}, then func()) {
	host.Go(a.Post, a.ShowReport, func() {
		for _, done := range closing {
			if done != nil {
				<-done
			}
		}
		a.Post(then)
	})
}

// releaseTabs lets the tabs of a connection that closes give up their
// sessions, as disconnect says; an open transaction's rollback is audited.
func (a *App) releaseTabs(cn *connection.Conn) { a.releaseTabsAs(cn, (*query.Tab).Disconnected) }

// releaseTabsAs is releaseTabs, whose editors give their session up with
// editor.
func (a *App) releaseTabsAs(cn *connection.Conn, editor func(*query.Tab)) {
	// Mark idle before replacing tabs so a newly mounted waitingTab does not
	// observe StatusConnected during the disconnect and schedule a reopen.
	cn.Status = connection.StatusIdle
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
// It returns a channel that closes once background teardown finishes, or
// nil when nothing needed background teardown.
func (a *App) closeConnection(cn *connection.Conn) <-chan struct{} {
	var tabDone []<-chan struct{}
	for _, t := range a.everyTab() {
		if t.Connection() == cn {
			if done := a.closeAndRemoveTab(t); done != nil {
				tabDone = append(tabDone, done)
			}
		}
	}
	return a.dropConnectionWith(cn, "", tabDone)
}

// dropConnection closes a connection whose tabs let it go: its jobs stop,
// its pools close, and what is known of its schema goes. detail, in the
// audit log, says why when it is not asked.
func (a *App) dropConnection(cn *connection.Conn, detail string) {
	a.dropConnectionWith(cn, detail, nil)
}

func (a *App) dropConnectionWith(cn *connection.Conn, detail string, tabDone []<-chan struct{}) <-chan struct{} {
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
	delete(a.connLastUsed, cn)
	cn.Reset()
	// The work running on the pool ends first, rolling back what it left
	// open there; then closing tabs finish their rollbacks before the pool
	// closes; then what connecting started on this computer, which a
	// connect after this one waits for.
	ended := a.endingOf(cn, cfg, proc, opened != nil)
	if len(jobs) == 0 && opened == nil && ended == nil && len(tabDone) == 0 {
		return nil
	}
	done := make(chan struct{})
	a.storeOps.Add(1)
	go func() {
		defer a.storeOps.Done()
		defer close(done)
		defer host.RecoverBackground(a.Post, a.ShowReport, nil)
		if ended != nil {
			defer ended()
		}
		stopJobs(jobs)
		waitTabClose(tabDone)
		closeStore(opened)
	}()
	return done
}

func (a *App) trackOpened(s db.Store) {
	if s == nil {
		return
	}
	a.openMu.Lock()
	if a.openStores == nil {
		a.openStores = map[db.Store]struct{}{}
	}
	a.openStores[s] = struct{}{}
	a.openMu.Unlock()
}

func (a *App) claimOpened(s db.Store) bool {
	if s == nil {
		return false
	}
	a.openMu.Lock()
	_, ok := a.openStores[s]
	delete(a.openStores, s)
	a.openMu.Unlock()
	return ok
}

func (a *App) closeUnclaimedOpens() {
	a.openMu.Lock()
	stores := make([]db.Store, 0, len(a.openStores))
	for s := range a.openStores {
		stores = append(stores, s)
	}
	clear(a.openStores)
	a.openMu.Unlock()
	for _, s := range stores {
		closeStore(s)
	}
}

func (a *App) closeStoreAsync(s db.Store) {
	if s == nil {
		return
	}
	a.storeOps.Add(1)
	host.Go(a.Post, a.ShowReport, func() {
		defer a.storeOps.Done()
		closeStore(s)
	})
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
