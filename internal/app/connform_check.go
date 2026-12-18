package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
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

// formField is a field of the connection form a refusal can point at:
// the form shows the refusal under it and puts the focus there.
// fieldNone is a refusal of no field, shown over the buttons.
type formField int

const (
	fieldNone formField = iota
	fieldHost
	fieldPort
	fieldDatabase
	fieldNodes
	fieldMaster
	fieldUser
	fieldPassword
	fieldSentinelPassword
	fieldEnvironment
	fieldName
	fieldID
	fieldColor
	fieldProject
	fieldSaveIn
	fieldIdleTx
	fieldIdleConn
	fieldKeepAlive
	fieldTimeout
	fieldTLS
	fieldFingerprint
	fieldClientCert
	fieldClientKey
	fieldSSHHost
	fieldSSHPort
	fieldSSHUser
	fieldSSHJump
	fieldSSHKey
	fieldSSHPassword
	fieldSSHSecret
	fieldProxyHost
	fieldProxyPort
	fieldProxyPassword
	fieldBefore
	fieldReadyAt
	fieldReadyWithin
	fieldAfter
	fieldStatements
)

// formError is a reason the connection form is refused, with the field it
// is about.
type formError struct {
	field formField
	err   error
}

func (e formError) Error() string { return e.err.Error() }
func (e formError) Unwrap() error { return e.err }

// fieldOf is the field err is about, fieldNone when it names none.
func fieldOf(err error) formField {
	if fe, ok := errors.AsType[formError](err); ok {
		return fe.field
	}
	return fieldNone
}

// portProblem is why a port typed in the form is refused, "" when it is
// empty, for the default, or a port.
func portProblem(text, what string) string {
	t := strings.TrimSpace(text)
	if t == "" {
		return ""
	}
	if n, err := strconv.Atoi(t); err != nil || n < 1 || n > 65535 {
		return "the " + what + " must be a number from 1 to 65535"
	}
	return ""
}

// portsProblem is why a port of the form is refused, of the fields the
// engine and the choices made show, nil for none.
func (f *connForm) portsProblem(e db.Engine) error {
	if e.IsFile() || connectionFields(e).NoHost {
		return nil
	}
	if why := portProblem(f.port, "port"); why != "" {
		return formError{fieldPort, errors.New(why)}
	}
	if f.cfg.SSH.Enabled {
		if why := portProblem(f.sshPort, "SSH port"); why != "" {
			return formError{fieldSSHPort, errors.New(why)}
		}
	}
	if f.proxy != 0 {
		if why := portProblem(f.proxyPort, "proxy port"); why != "" {
			return formError{fieldProxyPort, errors.New(why)}
		}
	}
	return nil
}

// validateForm is cfg.Validate, its error about the first field of the
// form it names.
func validateForm(cfg *db.Config) error {
	err := cfg.Validate()
	if err == nil {
		return nil
	}
	return formError{validationField(cfg, err), err}
}

// validationField is the first field, in the form's order, whose value
// cfg.Validate refuses with err: the one whose repair changes what
// Validate says. Validate names every problem in one error, so the field
// is found by trying each repair rather than by reading the text.
func validationField(cfg *db.Config, err error) formField {
	switch {
	case cfg.Engine.IsFile() && strings.TrimSpace(cfg.Database) == "":
		return fieldDatabase
	case !cfg.Engine.IsFile() && !connectionFields(cfg.Engine).NoHost && strings.TrimSpace(cfg.Host) == "":
		return fieldHost
	case strings.TrimSpace(cfg.Name) == "":
		return fieldName
	}
	for _, repair := range validationRepairs {
		c := *cfg
		field := repair(&c)
		if field == fieldNone {
			continue
		}
		if again := c.Validate(); again == nil || again.Error() != err.Error() {
			return field
		}
	}
	return fieldNone
}

// validationRepairs each set one field of a config to a value Validate
// takes, in the form's order, and return that field; fieldNone when the
// field is empty and needs no repair.
var validationRepairs = []func(c *db.Config) formField{
	func(c *db.Config) formField {
		if c.Engine.IsFile() || c.Database == "" {
			return fieldNone
		}
		c.Database = ""
		return fieldDatabase
	},
	func(c *db.Config) formField { c.Redis.Nodes = ""; return fieldNodes },
	func(c *db.Config) formField { c.Redis.Master = "master"; return fieldMaster },
	func(c *db.Config) formField { c.Port = 0; return fieldPort },
	func(c *db.Config) formField {
		if c.TLSFingerprint == "" {
			return fieldNone
		}
		c.TLSFingerprint = ""
		return fieldFingerprint
	},
	func(c *db.Config) formField { c.TLS = db.TLSVerifyFull; return fieldTLS },
	// A DuckDB server's TLS through a tunnel or proxy is pinned or off.
	func(c *db.Config) formField {
		if !connectionFields(c.Engine).CertPin {
			return fieldNone
		}
		c.TLS = db.TLSDisable
		return fieldTLS
	},
	func(c *db.Config) formField {
		c.Identity, c.IdentityRegion, c.IdentityProfile, c.ClearTextPassword = "", "", "", false
		return fieldPassword
	},
	func(c *db.Config) formField {
		field := fieldClientCert
		if c.CertFile != "" && c.KeyFile == "" {
			field = fieldClientKey
		}
		c.CertFile, c.KeyFile = "", ""
		return field
	},
	func(c *db.Config) formField {
		if strings.TrimSpace(c.SSH.Host) != "" {
			return fieldNone
		}
		c.SSH.Host = "ssh"
		return fieldSSHHost
	},
	func(c *db.Config) formField {
		if strings.TrimSpace(c.SSH.User) != "" {
			return fieldNone
		}
		c.SSH.User = "ssh"
		return fieldSSHUser
	},
	func(c *db.Config) formField { c.SSH.Port = 0; return fieldSSHPort },
	func(c *db.Config) formField { c.SSH.Jump = ""; return fieldSSHJump },
	func(c *db.Config) formField {
		if strings.TrimSpace(c.OnConnect.Before) == "" {
			c.OnConnect.KeepRunning, c.OnConnect.ReadyAt, c.OnConnect.ReadyWithin = false, "", 0
		} else {
			c.OnConnect.Before = "true"
		}
		return fieldBefore
	},
	func(c *db.Config) formField { c.OnConnect.ReadyAt = ""; return fieldReadyAt },
	func(c *db.Config) formField { c.OnConnect.ReadyWithin = 0; return fieldReadyWithin },
	func(c *db.Config) formField { c.OnConnect.After = ""; return fieldAfter },
	func(c *db.Config) formField { c.OnConnect.Statements = ""; return fieldStatements },
	func(c *db.Config) formField {
		field := fieldProxyPort
		if strings.TrimSpace(c.Proxy.Host) == "" {
			field = fieldProxyHost
		}
		c.Proxy.Host, c.Proxy.Port = "proxy", 1080
		return field
	},
}

func (f *connForm) testConnection(a *App) {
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
	if err := f.checkConnForm(a, &cfg); err != nil {
		// Refused as a save is: under its field, or over the buttons.
		f.refuse(err)
		return
	}
	// The test runs the statements on the server, as a save would let a
	// connect: what the safety policy confirms is asked first.
	if f.confirmStatements(a, cfg, func() { f.testConnection(a) }) {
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
				f.testConnection(a)
			}
			f.question = q
			f.bump()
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
			f.runTest(a, cfg)
		}
		f.question = q
		f.bump()
		return
	}
	f.runTest(a, cfg)
}

// answerTest answers the test's question with its main button: the
// test runs, or runs again.
func (f *connForm) answerTest(a *App) {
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
	f.bump()
}

// testHostKey asks, on the route, whether to trust the SSH server the
// test met for the first time: trusted, as a connect trusts it, the test
// with cfg runs again.
func (f *connForm) testHostKey(a *App, cfg db.Config, hk *sshtunnel.HostKeyError) {
	q := &connectFlow{step: stepHostKey, cfg: withoutSecrets(cfg), host: hk.Host, fingerprint: hk.Fingerprint}
	q.answer = func() {
		if err := sshtunnel.Trust(a.appKnownHosts, hk.Host, hk.Key); err != nil {
			a.ShowReport(widgets.ErrorReportOf("Could not save the host key", err))
			return
		}
		a.Record(&cfg, audit.Event{Kind: audit.KindTrust, Detail: "trusted SSH host " + hk.Host + " with key " + hk.Fingerprint})
		f.runTest(a, cfg)
	}
	f.question = q
	f.bump()
}

// runTest connects with the form's settings, and says how it went, and
// what the server is when it is another engine than the form's. It notes
// each stage of the route as it starts; stopTest ends it.
func (f *connForm) runTest(a *App, cfg db.Config) {
	if a.shuttingDown.Load() {
		return
	}
	run := f.testRun + 1
	f.connFormTest = connFormTest{
		testing:     true,
		testRun:     run,
		testStage:   db.StageSecrets,
		testStarted: map[db.ConnectStage]time.Time{},
		saved:       f.saved,
	}
	f.bump()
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
				f.bump()
			}
		})
	}
	ctx = db.WithConnectProgress(ctx, reached)
	ctx = db.WithConnectPrompts(ctx, a.prompter(cfg.Name, func(p *flowPrompt) bool {
		if f.testRun != run || !f.testing {
			return false
		}
		if f.testPrompt == nil {
			f.testPrompt = &connectFlow{step: stepConnecting, cfg: withoutSecrets(cfg)}
		}
		ok := f.testPrompt.showPrompt(p)
		if ok {
			f.bump()
		}
		return ok
	}))
	known := a.knownHosts()
	// The command the test started, which the reset stops when the test
	// stops on a panic.
	var proc *connectcmd.Process
	a.storeOps.Add(1)
	host.BackgroundResetOnPanic(a, func() {
		f.testing = false
		f.bump()
		a.endInBackground(ending, cfg, proc, false)
	}, func() func() {
		defer a.storeOps.Done()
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
				f.bump()
				a.askConnectExtensions(&connection.Conn{Config: withoutSecrets(orig)}, missing, func() {
					if a.dialogSlots.connForm.Peek() == f {
						f.runTest(a, orig)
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
				func() {
					defer store.Close()
					server = identifyStore(ctx, store)
					version = cfg.Engine.Label() + " " + server.shownVersion(cfg.Engine, store.ServerVersion(ctx))
					tlsState = store.TLSState()
				}()
			}
		}
		ended := time.Now()
		elapsed := ended.Sub(start).Round(time.Millisecond)
		ranAfter := !open && (beforeRan || opened)
		if ranAfter && cfg.RunsAfter() {
			a.Post(func() {
				if f.testRun == run {
					f.testAfter = hopShown{state: hopRunning}
					f.bump()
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
				f.testHostKey(a, orig, hk)
			case err != nil:
				f.testResult, f.testOK = err.Error(), false
			case server.mismatches(cfg.Engine):
				f.testServer = server
				f.testResult, f.testOK = "Connected to "+server.label()+" in "+elapsed.String()+", but the connection is set to "+cfg.Engine.Label()+".", true
			default:
				f.testResult, f.testOK = "Connected to "+version+" in "+elapsed.String(), true
			}
			f.bump()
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
	f.bump()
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
func (f *connForm) sheetQuestion(a *App) *connectFlow {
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
func (f *connForm) answerSheet(a *App, q *connectFlow) {
	if q == f.question {
		f.answerTest(a)
		return
	}
	q.inSheet = true
	a.answerFlow(q)
}

// cancelSheet cancels q, a question of the sheet's route: the test's
// leaves the route as it was, the connect's does what Cancel does.
func (f *connForm) cancelSheet(a *App, q *connectFlow) {
	if q == f.question {
		f.question = nil
		f.bump()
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
