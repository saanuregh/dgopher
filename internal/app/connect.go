package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connectcmd"
	"dgopher/internal/connection"
	"dgopher/internal/connectwait"
	"dgopher/internal/db"
	"dgopher/internal/secretcmd"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/trust"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
)

// connectMode is who shows a connect's failure, and whether the connect
// may ask the user anything.
type connectMode int

const (
	// connectInline leaves a failure to the view that asked, as a
	// dashboard's panel (ConnectInline).
	connectInline connectMode = iota
	// connectAlert shows a failure on the connecting surface (Connect).
	connectAlert
	// connectQuiet asks nothing, as a reconnect after a wake
	// (connectAttempt.quiet).
	connectQuiet
)

// connectAttempt is a connect under way since started: its context,
// which cancel ends.
type connectAttempt struct {
	ctx       context.Context
	cancel    context.CancelFunc
	started   time.Time // wall clock for host.Notice
	startedUI time.Time // UI clock for widgets.Lasted
	// alert has a failure show on the connecting surface: unset while
	// only views that show it themselves asked (ConnectInline).
	alert bool
	// quiet has the attempt ask nothing, as a reconnect after a wake:
	// what would prompt leaves the connection failed, with a notification
	// (reconnectNeeds). Connect asking for the same attempt unsets it.
	quiet bool
	// progress, when set, hears each stage of the route as the connect
	// reaches it, on the connect's goroutine (db.WithConnectProgress).
	progress func(db.ConnectStage)
}

// startAttempt begins a connect attempt of cn, in place of any before,
// in mode.
func (a *App) startAttempt(cn *connection.Conn, mode connectMode) *connectAttempt {
	a.endAttempt(cn, nil)
	ctx, cancel := context.WithCancel(context.Background())
	at := &connectAttempt{ctx: ctx, cancel: cancel, started: time.Now(), startedUI: a.Now(), alert: mode == connectAlert, quiet: mode == connectQuiet}
	switch fl := a.flowOf(cn); {
	case fl == nil:
	case fl.step == stepFailed || fl.step == stepHostKeyChanged:
		a.dropFlow(fl) // what it says is the attempt's before
	default:
		at.progress = fl.progress // heard before a question came between
	}
	if a.connecting == nil {
		a.connecting = map[*connection.Conn]*connectAttempt{}
	}
	a.connecting[cn] = at
	a.connectVer.Set(a.connectVer.Peek() + 1)
	return at
}

// endAttempt stops and forgets cn's connect attempt: only at when it is
// not nil, as a late result must not end the attempt after it.
func (a *App) endAttempt(cn *connection.Conn, at *connectAttempt) {
	cur := a.connecting[cn]
	if cur == nil || at != nil && cur != at {
		return
	}
	cur.cancel()
	delete(a.connecting, cn)
	a.connectVer.Set(a.connectVer.Peek() + 1)
}

// connectStarted is when connecting cn began (on the UI clock), and whether it
// is under way and not waiting for the user, as for a password: what Cancel stops.
func (a *App) connectStarted(cn *connection.Conn) (time.Time, bool) {
	_ = a.connectVer.Get()
	_ = a.TrackConn(cn)
	at := a.connecting[cn]
	if cn.Status != connection.StatusConnecting || at == nil {
		return time.Time{}, false
	}
	return at.startedUI, true
}

// CancelConnect stops connecting cn, as the user asked: what it opens
// late is closed (Generation), and nothing waiting for it runs.
func (a *App) CancelConnect(cn *connection.Conn) {
	if cn.Status != connection.StatusConnecting {
		return
	}
	const why = "you cancelled connecting"
	cn.Generation++
	// Not idle: what connects as it comes into view would connect again
	// at once.
	cn.Fail(errors.New(why))
	cn.Waiters = nil
	a.endAttempt(cn, nil)
	a.Record(&cn.Config, audit.Event{Kind: audit.KindConnect, Detail: connectionSummary(&cn.Config), Err: errors.New(why)})
}

// Connect opens a connection, then runs then on the main thread; a
// failure shows on the connecting surface.
func (a *App) Connect(cn *connection.Conn, then func()) { a.connect(cn, then, connectAlert) }

// ConnectInline is Connect for a view that shows a failure itself, as a
// dashboard's panel or a tab waiting for its connection: the connecting
// surface does not say it again, unless something else asks for the same
// attempt with Connect, or the user answered a question of it there.
func (a *App) ConnectInline(cn *connection.Conn, then func()) { a.connect(cn, then, connectInline) }

// connect connects cn in mode, then runs then.
func (a *App) connect(cn *connection.Conn, then func(), mode connectMode) {
	if a.shuttingDown.Load() {
		return
	}
	switch cn.Status {
	case connection.StatusConnected:
		if then != nil {
			then()
		}
		return
	case connection.StatusConnecting:
		if then != nil {
			cn.Waiters = append(cn.Waiters, then)
		}
		if at := a.connecting[cn]; at != nil && mode == connectAlert {
			at.alert, at.quiet = true, false
		}
		return
	}
	if then != nil {
		cn.Waiters = append(cn.Waiters, then)
	}
	cfg := cn.Config
	if ask, details := a.trustCheck(cn); ask {
		// A file from a repository chose this destination: the user says
		// whether a password may go there, once per destination.
		if mode == connectQuiet {
			if fl := a.flowOf(cn); fl == nil || !fl.asking() {
				cn.Waiters = nil
				a.reconnectNeeds(cn, "its destination needs your agreement")
			}
			return
		}
		a.askTrust(cn, &cfg, details, func() {
			a.trust(cn)
			a.connect(cn, nil, mode)
		}, func() {
			cn.Waiters = nil
			// Not idle: what connects as it comes into view, as an
			// editor, would ask again each time.
			cn.Fail(errors.New("not connected: you did not agree to its destination"))
		})
		return
	}
	// What a later pull is compared with: the connection as it was when
	// trusted before the details were kept, or with its care raised since.
	a.trust(cn)
	if why := trust.EnvAllowed(&cfg); why != "" {
		err := errors.New(why)
		cn.Fail(err)
		cn.Waiters = nil
		a.connectFailed(cn, mode == connectAlert, time.Now())
		return
	}
	cn.Status, cn.Err, cn.ErrKind, cn.Cause = connection.StatusConnecting, "", db.ProblemUnknown, nil
	cn.Changed()
	gen := cn.Generation
	at := a.startAttempt(cn, mode)
	host.BackgroundResetOnPanic(a, func() {
		a.endAttempt(cn, at)
		if gen == cn.Generation {
			cn.Fail(errors.New("stopped on an internal error"))
			cn.Waiters = nil
		}
	}, func() func() {
		// The keychain can take a while to answer.
		// Only the password has a source that says the keychain keeps it;
		// the others may not exist, and the server says if one was needed.
		if why := a.loadSecrets(&cfg)["password"]; why != nil {
			// A password it could not give would reach the server as none.
			err := &db.SecretReadError{Name: "password", Err: why}
			return func() {
				a.endAttempt(cn, at)
				if gen != cn.Generation {
					return
				}
				a.Record(&cfg, audit.Event{Kind: audit.KindConnect, Detail: connectionSummary(&cfg), Err: err})
				cn.Fail(err)
				cn.Waiters = nil
				a.connectFailed(cn, at.alert, at.started)
			}
		}
		// Extensions it cannot connect without are asked for before a
		// password is asked, a command run or a tunnel opened: those would
		// only be undone. Not for a connection with no token to sign in
		// with, which the open refuses first. One that cannot be checked
		// is left to the open, which says so.
		if missing, _ := db.MissingConnectExtensions(context.Background(), cfg.Engine); len(missing) > 0 && !tokenMissing(&cfg) {
			return func() {
				if gen == cn.Generation {
					a.needExtensions(cn, at, missing, mode)
				} else {
					a.endAttempt(cn, at)
				}
			}
		}
		lost := a.passwordLost(&cfg)
		return func() {
			if gen != cn.Generation || a.shuttingDown.Load() {
				a.endAttempt(cn, at)
				return // disconnected or shutting down meanwhile
			}
			a.askPasswordOrOpen(cn, cfg, lost, at.alert)
		}
	})
}

// tokenMissing reports a connection whose engine refuses to connect
// without a token (db.ConnectionFields.TokenRequired) and that has none
// from any source, its keychain entry and variable read already.
func tokenMissing(cfg *db.Config) bool {
	return connectionFields(cfg.Engine).TokenRequired && cfg.Password == "" && cfg.PasswordCommand == "" && !cfg.AskPassword
}

// needExtensions asks to download the DuckDB extensions cn needs to
// connect, missing, and connects once they are there. Meanwhile it is not
// connected, rather than failed: the question is not an error. Declined,
// or with another such question open, it fails saying what it needs; a
// quiet reconnect asks nothing.
func (a *App) needExtensions(cn *connection.Conn, at *connectAttempt, missing []string, mode connectMode) {
	err := &db.ExtensionsNeededError{Engine: cn.Config.Engine, Names: missing}
	if at.quiet {
		a.reconnectNeeds(cn, "DuckDB extensions it needs aren't downloaded")
		return
	}
	// A Connect that joined the attempt asked for an alert.
	alert := at.alert
	if alert {
		mode = connectAlert
	}
	a.endAttempt(cn, at)
	fail := func() {
		cn.Fail(err)
		cn.Waiters = nil
		a.connectFailed(cn, alert, at.started)
	}
	cn.Status = connection.StatusIdle
	cn.Changed()
	gen := cn.Generation
	asked := a.askConnectExtensions(cn, missing, func() {
		if gen == cn.Generation {
			a.connect(cn, nil, mode)
		}
	}, func() {
		if gen == cn.Generation && cn.Status == connection.StatusIdle {
			fail()
		}
	})
	if !asked {
		fail()
	}
}

// askPasswordOrOpen opens a connection, once asked for its password when
// it is asked every time, or when the keychain lost it (passwordLost),
// which the user may then keep; alert is whether a failure shows on the
// connecting surface, past the question.
func (a *App) askPasswordOrOpen(cn *connection.Conn, cfg db.Config, lost, alert bool) {
	if (cfg.AskPassword || lost) && cfg.Password == "" && !cfg.Engine.IsFile() {
		at := a.connecting[cn]
		if at != nil && at.quiet {
			a.reconnectNeeds(cn, "a password is needed")
			return
		}
		var progress func(db.ConnectStage)
		if at != nil {
			progress = at.progress
		}
		// The question is the user's to cancel; its time is not connecting's.
		a.endAttempt(cn, nil)
		a.askPassword(cn, cfg, lost, alert, progress)
		return
	}
	if at := a.connecting[cn]; at != nil && at.quiet && runsPasswordCommand(&cfg) {
		a.reconnectNeeds(cn, "its password command may ask you")
		return
	}
	if at := a.connecting[cn]; at != nil && at.quiet && cfg.RunsBefore() {
		// A VPN or a cloud login may open a browser, or ask for a code.
		a.reconnectNeeds(cn, "its Run before command may ask you")
		return
	}
	a.open(cn, cfg, alert)
}

// open connects cn with cfg; alert is whether a failure shows on the
// connecting surface when no attempt runs already, as after a question.
func (a *App) open(cn *connection.Conn, cfg db.Config, alert bool) {
	if a.shuttingDown.Load() {
		a.endAttempt(cn, nil)
		return
	}
	cn.Status, cn.Err, cn.ErrKind, cn.Cause = connection.StatusConnecting, "", db.ProblemUnknown, nil
	cn.Changed()
	known := a.knownHosts()
	// Every open, a reconnect too, takes up the opt-ins and credentials as
	// they are now; the pool's later connections keep what it opened with.
	cloud := a.cloudAccessFor(cn)
	gen := cn.Generation
	// Connect's, from the keychain on, unless a question came between.
	at := a.connecting[cn]
	if at == nil {
		mode := connectInline
		if alert {
			mode = connectAlert
		}
		at = a.startAttempt(cn, mode)
	}
	progress := a.flowProgress(cn, at.progress)
	// What the work opened, which the reset closes, tunnel and all, when
	// the work stops on a panic before the main thread takes it, with the
	// Run before command kept running.
	var opened db.Store
	var proc *connectcmd.Process
	beforeRan := false
	// This session's ending, which a connect after it waits for, follows
	// the last session's: it closes once the commands it started ended.
	prior, ending := a.nextEnding(cn)
	ask := a.connectPrompter(cn)
	a.storeOps.Add(1)
	host.BackgroundResetOnPanic(a, func() {
		if a.claimOpened(opened) {
			a.closeStoreAsync(opened)
		}
		a.endInBackground(ending, cfg, proc, beforeRan || opened != nil)
		a.endAttempt(cn, at)
		if gen == cn.Generation {
			cn.Fail(errors.New("stopped on an internal error"))
			cn.Waiters = nil
		}
	}, func() func() {
		defer a.storeOps.Done()
		ctx, cancel := connectwait.Context(at.ctx, 45*time.Second+secretcmd.Timeout+readyWait(&cfg))
		defer cancel()
		ctx = db.WithConnectProgress(ctx, progress)
		ctx = db.WithConnectPrompts(ctx, ask)
		var version, cloudNote string
		var server identifiedServer
		var cloudNames map[string]string
		err := prepareConnect(ctx, &cfg, prior)
		if err == nil {
			proc, err = startBefore(ctx, &cfg, progress)
			beforeRan = err == nil && cfg.RunsBefore()
		}
		if err == nil {
			cfg.Cloud, cloudNames = cloud.access(a.st.Secrets())
			opened, err = db.OpenStore(ctx, cfg, known)
			if err == nil {
				a.trackOpened(opened)
			}
		}
		if err == nil {
			if d, ok := opened.(*db.DB); ok {
				cloudNote = credentialsLoaded(ctx, d.SQL, cloudNames)
			}
			server = identifyStore(ctx, opened)
			version = server.shownVersion(cfg.Engine, opened.ServerVersion(ctx))
		}
		if a.shuttingDown.Load() {
			if a.claimOpened(opened) {
				closeStore(opened)
			}
			a.recordCommandsEnded(cfg, endCommands(cfg, proc, beforeRan || opened != nil))
			close(ending)
			return nil
		}
		return func() {
			a.endAttempt(cn, at)
			claimed := a.claimOpened(opened)
			if gen != cn.Generation || (err == nil && !claimed) {
				// Disconnected, edited, or closed by shutdown meanwhile:
				// this pool is not the connection's any more.
				if claimed {
					a.closeStoreAsync(opened)
				}
				a.endInBackground(ending, cfg, proc, beforeRan || opened != nil)
				return
			}
			ev := audit.Event{Kind: audit.KindConnect, Detail: connectionSummary(&cfg)}
			if err != nil {
				// Without what a password command printed: it may hold a
				// secret, which the live error below shows.
				ev.Err = err
			} else {
				if version != "" {
					ev.Detail += ", server " + widgets.FirstLine(version)
				}
				if s := opened.TLSState(); s != "" {
					ev.Detail += ", " + s
				}
				ev.Detail += cloudNote
			}
			a.Record(&cfg, ev)
			if err != nil {
				// What it started is ended, and Run after cleans up after
				// it, while the failure shows.
				a.endInBackground(ending, cfg, proc, beforeRan)
				cn.Fail(err)
				var hk *sshtunnel.HostKeyError
				if errors.As(err, &hk) {
					if at.quiet {
						cn.Waiters = nil
						a.reconnectNeeds(cn, "its SSH server's host key needs checking")
						return
					}
					if hk.Mismatch {
						cn.Waiters = nil
					}
					a.askHostKey(cn, cfg, hk, at.alert, at.progress)
					return
				}
				cn.Waiters = nil
				a.connectFailed(cn, at.alert, at.started)
				return
			}
			// Its commands now end with the connection, as dropConnection ends them.
			close(ending)
			cn.Reset()
			cn.Status, cn.Store, cn.Version, cn.Command = connection.StatusConnected, opened, version, proc
			cn.Changed()
			if beforeRan {
				a.Record(&cfg, beforeAudit(&cfg))
			}
			a.watchCommand(cn, cn.Generation, cfg, proc)
			cn.HeldAt = a.Now()
			if d := cn.DB(); d != nil {
				a.connLastUsed[cn] = d.LastUsed()
			}
			a.keepAliveKick.Set(a.keepAliveKick.Peek() + 1)
			// A file's pool has no route, whose RouteDone is nil; a DuckDB
			// server's may, though all its sessions share one connection.
			a.watchRoute(cn, cn.Generation, opened.RouteDone(), opened.RouteErr)
			waiters := cn.Waiters
			cn.Waiters = nil
			if cn.DB() != nil {
				a.loadSchemas(cn, "")
			}
			for _, w := range waiters {
				w()
			}
			// Queued: offering here is an initialization cycle (savedKinds, open, saveConnForm).
			if server.mismatches(cfg.Engine) {
				a.identified = append(a.identified, identifiedConn{cn, server})
				a.Post(func() { onIdentified(a) })
			}
		}
	})
}

// connectFailed reports cn's failed connect, begun at started:
// on the connecting surface when asked for an alert, or when the user
// answered a question of it there, else in the notifications alone, as
// the view that asked shows it; the sheet that connects cn in place
// shows it on its route.
func (a *App) connectFailed(cn *connection.Conn, alert bool, started time.Time) {
	r := a.connectionReport(cn, nil)
	a.Notify(host.Notice{Started: started, Title: "Could not connect " + cn.Config.Name, Body: host.NoticeError(cn.Err)})
	fl := a.flowOf(cn)
	if a.sheetConnects(cn) || !alert && (fl == nil || fl.inSheet) {
		reason := failureReason(fl)
		r.Hint = withReason(reason, r.Hint)
		if f := a.dialogSlots.connForm.Peek(); f != nil && f.connecting == cn {
			f.testReason = reason
		}
		a.dropFlow(fl)
		a.noteReport(r)
		return
	}
	a.showFailure(cn, r)
}

// ConnectionReport is a failed connection's report, for a view that shows
// it itself.
func (a *App) ConnectionReport(cn *connection.Conn) widgets.ErrorReport {
	return a.connectionReport(cn, nil)
}

// connectionReport is a failed connection's report, whose Retry (retry,
// or connecting, when nil) and Edit act only while the connection exists.
// A notification keeps them for the session, so they hold its project and
// ID rather than the connection and its catalog.
func (a *App) connectionReport(cn *connection.Conn, retry func(*connection.Conn)) widgets.ErrorReport {
	if retry == nil {
		retry = a.connectAgain
	}
	return widgets.ConnectionReport(cn, a.kept(cn, retry), a.kept(cn, a.openConnForm))
}

// connectAgain connects cn, as Retry of a failed connect does.
func (a *App) connectAgain(cn *connection.Conn) { a.Connect(cn, nil) }

// kept is run on cn, while a connection of cn's project and ID exists:
// it holds those, not the connection and its catalog, as a notification
// keeps it for the session.
func (a *App) kept(cn *connection.Conn, run func(*connection.Conn)) func() {
	p, id := cn.Project, cn.Config.ID
	return func() {
		if i := slices.IndexFunc(a.conns, func(x *connection.Conn) bool { return x.Project == p && x.Config.ID == id }); i >= 0 {
			run(a.conns[i])
		}
	}
}
