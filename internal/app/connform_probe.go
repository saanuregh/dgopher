package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/secretcmd"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/ui/dataview"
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
	f.testErr, f.testTLS, f.testEnded, f.testVersion, f.testStage, f.connecting = nil, "", time.Time{}, "", db.StageSecrets, nil
	f.testStarted, f.question = map[db.ConnectStage]time.Time{}, nil
	orig := cfg
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second+secretcmd.Timeout)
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
	known := a.knownHosts()
	dataview.BackgroundResetOnPanic(a, func() { f.testing = false }, func() func() {
		defer cancel()
		start := time.Now()
		var version, tlsState string
		var server identifiedServer
		reached(db.StageSecrets)
		err := resolveCommandSecrets(ctx, &cfg)
		if err == nil {
			var opened db.Store
			if opened, err = db.OpenStore(ctx, cfg, known); err == nil {
				server = identifyStore(ctx, opened)
				version = cfg.Engine.Label() + " " + server.shownVersion(cfg.Engine, opened.ServerVersion(ctx))
				tlsState = tlsStateOf(opened)
				opened.Close()
			}
		}
		ended := time.Now()
		elapsed := ended.Sub(start).Round(time.Millisecond)
		return func() {
			if f.testRun != run {
				return
			}
			f.testing, f.testCancel = false, nil
			f.testErr, f.testTLS, f.testEnded, f.testVersion = err, tlsState, ended, version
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
	f.testing, f.testCancel, f.testStopped, f.testResult, f.testOK = false, nil, true, "", false
}

// sheetQuestion is what the sheet's route asks: its test's question, or
// one of the connect its Save and Connect began.
func (a *App) sheetQuestion(f *connForm) *connectFlow {
	if f.question != nil {
		return f.question
	}
	if cn := f.connecting; cn != nil && a.sheetConnects(cn) {
		if fl := a.flowOf(cn); fl != nil && fl.asking() {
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
	a.cancelFlow(q)
}
