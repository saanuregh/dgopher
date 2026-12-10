package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connectcmd"
	"dgopher/internal/connection"
	"dgopher/internal/connectwait"
	"dgopher/internal/db"
	"dgopher/internal/secretcmd"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
)

func (a *App) testConnection(f *connForm) {
	cfg := f.config()
	if cfg.ID == "" {
		// Of the form's project, whose audit log keeps what the test
		// trusts, as a host key.
		cfg.ID = "test"
		if f.project != nil {
			cfg.ID = f.project.Prefix + cfg.ID
		}
	}
	f.seenInputs = fmt.Sprint(f.inputs())
	if err := a.checkConnForm(f, &cfg); err != nil {
		// Refused as a save is: under its field, or over the buttons.
		f.refuse(err)
		return
	}
	// The test runs the statements on the server, as a save would let a
	// connect: what the safety policy confirms is asked first.
	if a.confirmStatements(f, cfg, func() { a.testConnection(f) }) {
		return
	}
	f.question = nil
	if cn := f.editing; cn != nil && !reconnectNeeded(f.loaded, cfg) {
		if ask, details := a.trustCheck(cn); ask {
			// Its destination and commands came in the file, not from
			// this form: they need the same agreement as a connect.
			q := &connectFlow{}
			askAgreement(q, cn, &cfg, details, "Test "+cfg.Name+"?")
			q.answer = func() {
				a.trust(cn)
				a.testConnection(f)
			}
			f.question = q
			return
		}
	}
	if cfg.Password == "" && cfg.PasswordEnv != "" {
		cfg.Password = os.Getenv(cfg.PasswordEnv)
	}
	if cfg.AskPassword && !cfg.Engine.IsFile() {
		// Asked for this test only: it is not kept.
		q := &connectFlow{step: stepPassword, cfg: withoutSecrets(cfg)}
		q.answer = func() {
			cfg.Password = q.password
			a.runTest(f, cfg)
		}
		f.question = q
		return
	}
	a.runTest(f, cfg)
}

// answerTest answers the test's question with its main button: the
// test runs, or runs again.
func (a *App) answerTest(f *connForm) {
	q := f.question
	if q == nil || q.answer == nil {
		return
	}
	f.question = nil
	if q.step == stepAgree {
		a.recordAgreement(q)
	}
	q.answer()
	q.password = ""
}

// testHostKey asks, on the route, whether to trust the SSH server the
// test met for the first time: trusted, as a connect trusts it, the test
// with cfg runs again.
func (a *App) testHostKey(f *connForm, cfg db.Config, hk *sshtunnel.HostKeyError) {
	q := &connectFlow{step: stepHostKey, cfg: withoutSecrets(cfg), host: hk.Host, fingerprint: hk.Fingerprint}
	q.answer = func() {
		if err := sshtunnel.Trust(a.appKnownHosts, hk.Host, hk.Key); err != nil {
			a.ShowReport(widgets.ErrorReportOf("Could not save the host key", err))
			return
		}
		a.Record(&cfg, audit.Event{Kind: audit.KindTrust, Detail: "trusted SSH host " + hk.Host + " with key " + hk.Fingerprint})
		a.runTest(f, cfg)
	}
	f.question = q
}

// runTest connects with the form's settings, and says how it went, and
// what the server is when it is another engine than the form's. It notes
// each stage of the route as it starts; stopTest ends it.
func (a *App) runTest(f *connForm, cfg db.Config) {
	f.testRun++
	run := f.testRun
	f.testing, f.testResult, f.testOK, f.testServer, f.testStale, f.testStopped = true, "", false, identifiedServer{}, false, false
	f.testErr, f.testReason, f.testTLS, f.testEnded, f.testVersion, f.testStage, f.connecting = nil, "", "", time.Time{}, "", db.StageSecrets, nil
	f.testStarted, f.question = map[db.ConnectStage]time.Time{}, nil
	f.testAfter, f.testAfterErr = hopShown{}, nil
	orig := cfg
	// While the connection tested is open, its Run before command runs
	// for it: one the same is not started again, as a second would find
	// its port taken, and Run after, which would end it under the
	// connection, does not run.
	// A connection connecting counts as open: its own connect runs them.
	open := f.editing != nil && (f.editing.Status == connection.StatusConnected || f.editing.Status == connection.StatusConnecting)
	reuse := open && f.editing.Config.RunsBefore() && sameBefore(f.editing.Config.OnConnect, cfg.OnConnect)
	f.testReused, f.testAfterSkipped = reuse, open && cfg.RunsAfter()
	// The test's commands end before a connect of the connection starts
	// its own, as a session's do.
	var prior <-chan struct{}
	ending := make(chan struct{})
	if f.editing != nil {
		prior, ending = a.nextEnding(f.editing)
	}
	ctx, cancel := connectwait.Context(context.Background(), 30*time.Second+secretcmd.Timeout+readyWait(&cfg))
	f.testCancel = cancel
	reached := func(s db.ConnectStage) {
		at := time.Now()
		a.Post(func() {
			if f.testRun == run && f.testStarted != nil {
				f.testStage, f.testStarted[s] = s, at
			}
		})
	}
	ctx = db.WithConnectProgress(ctx, reached)
	f.testPrompt = nil
	ctx = db.WithConnectPrompts(ctx, a.prompter(cfg.Name, func(p *flowPrompt) bool {
		if f.testRun != run || !f.testing {
			return false
		}
		if f.testPrompt == nil {
			f.testPrompt = &connectFlow{step: stepConnecting, cfg: withoutSecrets(cfg)}
		}
		return f.testPrompt.showPrompt(p)
	}))
	known := a.knownHosts()
	// The command the test started, which the reset stops when the test
	// stops on a panic.
	var proc *connectcmd.Process
	host.BackgroundResetOnPanic(a, func() {
		f.testing = false
		a.endInBackground(ending, cfg, proc, false)
	}, func() func() {
		defer cancel()
		// As a connect, it asks for the extensions it needs first; the
		// test runs again once they are there.
		if missing, _ := db.MissingConnectExtensions(ctx, cfg.Engine); len(missing) > 0 && !tokenMissing(&cfg) {
			close(ending)
			return func() {
				if f.testRun != run {
					return
				}
				err := &db.ExtensionsNeededError{Engine: cfg.Engine, Names: missing}
				f.testing, f.testCancel, f.testPrompt = false, nil, nil
				f.testErr, f.testResult, f.testOK, f.testEnded = err, err.Error(), false, time.Now()
				a.askConnectExtensions(&connection.Conn{Config: withoutSecrets(orig)}, missing, func() {
					if a.dialogSlots.connForm == f {
						a.runTest(f, orig)
					}
				}, nil)
			}
		}
		start := time.Now()
		var version, tlsState string
		var server identifiedServer
		reached(db.StageSecrets)
		err := prepareConnect(ctx, &cfg, prior)
		beforeRan := false
		if err == nil && reuse {
			reached(db.StageCommand)
		} else if err == nil {
			proc, err = startBefore(ctx, &cfg, reached)
			beforeRan = err == nil && cfg.RunsBefore()
		}
		opened := false
		if err == nil {
			var store db.Store
			if store, err = db.OpenStore(ctx, cfg, known); err == nil {
				opened = true
				server = identifyStore(ctx, store)
				version = cfg.Engine.Label() + " " + server.shownVersion(cfg.Engine, store.ServerVersion(ctx))
				tlsState = store.TLSState()
				store.Close()
			}
		}
		ended := time.Now()
		elapsed := ended.Sub(start).Round(time.Millisecond)
		ranAfter := !open && (beforeRan || opened)
		if ranAfter && cfg.RunsAfter() {
			a.Post(func() {
				if f.testRun == run {
					f.testAfter = hopShown{state: hopRunning}
				}
			})
		}
		afterAt := time.Now()
		end := endCommands(cfg, proc, ranAfter)
		afterTook := time.Since(afterAt)
		close(ending)
		return func() {
			if f.testRun != run {
				return
			}
			if err != nil {
				f.testReason = failureReason(f.testPrompt)
			}
			f.testing, f.testCancel, f.testPrompt = false, nil, nil
			f.testErr, f.testTLS, f.testEnded, f.testVersion = err, tlsState, ended, version
			// What it ran on this computer is audited, as a connect's is; the
			// route shows how it went.
			if beforeRan {
				a.Record(&cfg, beforeAudit(&cfg))
			}
			a.commandsEnded(cfg, end, false)
			if end.ranAfter {
				f.testAfter, f.testAfterErr = hopShown{state: hopPassed, took: afterTook}, end.afterErr
				if end.afterErr != nil {
					f.testAfter.state = hopFailed
				}
			}
			var hk *sshtunnel.HostKeyError
			switch {
			case errors.As(err, &hk) && !hk.Mismatch:
				f.testResult, f.testOK = err.Error(), false
				a.testHostKey(f, orig, hk)
			case err != nil:
				f.testResult, f.testOK = err.Error(), false
			case server.mismatches(cfg.Engine):
				f.testServer = server
				f.testResult, f.testOK = "Connected to "+server.label()+" in "+elapsed.String()+", but the connection is set to "+cfg.Engine.Label()+".", true
			default:
				f.testResult, f.testOK = "Connected to "+version+" in "+elapsed.String(), true
			}
		}
	})
}

// stopTest stops the running test, which then says it was stopped, with
// no error: what it would still say is dropped.
func (f *connForm) stopTest() {
	if !f.testing {
		return
	}
	if f.testCancel != nil {
		f.testCancel()
	}
	f.testRun++
	f.question = nil
	f.dropTestPrompt()
	f.testing, f.testCancel, f.testStopped, f.testResult, f.testOK = false, nil, true, "", false
}

// dropTestPrompt drops what the server asked the test, its question
// cancelled.
func (f *connForm) dropTestPrompt() {
	if f.testPrompt != nil {
		f.testPrompt.cancelPrompt()
		f.testPrompt = nil
	}
}

// sheetQuestion is what the sheet's route asks: its test's question, or
// one of the connect its Save and Connect began.
func (a *App) sheetQuestion(f *connForm) *connectFlow {
	if f.question != nil {
		return f.question
	}
	if f.testPrompt != nil && f.testPrompt.prompt != nil {
		return f.testPrompt
	}
	if cn := f.connecting; cn != nil && a.sheetConnects(cn) {
		if fl := a.flowOf(cn); fl != nil && (fl.asking() || fl.prompt != nil) {
			return fl
		}
	}
	return nil
}

// answerSheet answers q, a question of the sheet's route, with its main
// button: the connect, or the test, then shows on the route.
func (a *App) answerSheet(f *connForm, q *connectFlow) {
	if q == f.question {
		a.answerTest(f)
		return
	}
	q.inSheet = true
	a.answerFlow(q)
}

// cancelSheet cancels q, a question of the sheet's route: the test's
// leaves the route as it was, the connect's does what Cancel does.
func (a *App) cancelSheet(f *connForm, q *connectFlow) {
	if q == f.question {
		f.question = nil
		return
	}
	if q == f.testPrompt {
		f.stopTest()
		return
	}
	a.cancelFlow(q)
}

// sameBefore reports whether a and b run the same Run before command, the
// same way.
func sameBefore(a, b db.OnConnect) bool {
	return a.Before == b.Before && a.KeepRunning == b.KeepRunning && a.ReadyAt == b.ReadyAt
}
