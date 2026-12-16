package app

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/sshtunnel"
)

// failureOf is what err is about and the hop of the route it came from,
// as a connection kept them when err is its Cause.
func failureOf(err error) (db.ProblemKind, db.ConnectStage) {
	if f, ok := errors.AsType[*connection.Failure](err); ok {
		return f.Kind, f.Hop
	}
	return db.ClassifyConnectError(err), db.HopOf(err)
}

// untrustedHint says an SSH server's key is new, where
// ProblemSSHHostKey's hint says it changed: both are that kind.
const untrustedHint = "The SSH server's key is not trusted yet."

// untrustedKey reports whether err is an SSH server's key not trusted
// yet, a new one, rather than one that changed.
func untrustedKey(err error) bool {
	hk, ok := errors.AsType[*sshtunnel.HostKeyError](err)
	return ok && !hk.Mismatch
}

// failureHint says in plain words why err failed, "" when it is not
// known.
func failureHint(err error) string {
	if n, of := failedStatement(err); n > 0 {
		return "Statement " + strconv.Itoa(n) + " of " + strconv.Itoa(of) + " failed, so the connect stopped."
	}
	if kind, _ := failureOf(err); kind != db.ProblemSSHHostKey || !untrustedKey(err) {
		return kind.Hint()
	}
	return untrustedHint
}

// runError is why the last test or connect failed, nil when none did.
func (f *connForm) runError() error {
	switch {
	case f.testErr != nil:
		return f.testErr
	case !f.testing && !f.testOK && f.testResult != "":
		return errors.New(f.testResult)
	}
	return nil
}

// running reports whether a test or a Save and Connect is under way.
func (f *connForm) running() bool {
	return f.testing || f.connecting != nil && f.connecting.Status == connection.StatusConnecting
}

// passed reports whether the last test passed.
func (f *connForm) passed() bool { return !f.testing && f.testOK && f.testResult != "" }

// hopShown is how a hop of the route stands after the last test or
// connect, and how long it took, 0 when not timed.
type hopShown struct {
	state hopState
	took  time.Duration
}

// routeRun is how a test or a connect went along the route: the stage it
// reached, when each stage began and when it ended, whether it runs,
// passed or was stopped, and the stage it failed at, if it did.
type routeRun struct {
	reached                  db.ConnectStage
	started                  map[db.ConnectStage]time.Time
	ended                    time.Time
	running, passed, stopped bool
	failed                   bool
	failedAt                 db.ConnectStage
}

// run is how the sheet's last test or connect went.
func (f *connForm) run() routeRun {
	r := routeRun{reached: f.testStage, started: f.testStarted, ended: f.testEnded, running: f.running(), passed: f.passed(), stopped: f.testStopped}
	if err := f.runError(); err != nil {
		_, r.failedAt = failureOf(err)
		r.failed = true
	}
	return r
}

// routeStates are the route's hops as the last test or connect left
// them.
func (f *connForm) routeStates(route []routeHop) []hopShown { return f.run().states(route) }

// states are the route's hops as r left them: passed up to the stage it
// reached, which runs, or failed, and the rest waiting.
func (r routeRun) states(route []routeHop) []hopShown {
	out := make([]hopShown, len(route))
	failedAt := -1
	if r.failed {
		failedAt = len(route) - 1 // a stage the route has no hop for, as the keychain's, is the sign-in's
		for i, h := range route {
			if h.stage == r.failedAt {
				failedAt = i
			}
		}
	}
	for i, h := range route {
		s := &out[i]
		switch {
		case failedAt >= 0:
			s.state = map[bool]hopState{true: hopPassed, false: hopWaiting}[i < failedAt]
			if i == failedAt {
				s.state = hopFailed
			}
		case r.running:
			switch {
			case h.stage < r.reached:
				s.state = hopPassed
			case h.stage == r.reached:
				s.state = hopRunning
			default:
				s.state = hopWaiting
			}
		case r.passed:
			s.state = hopPassed
		case r.stopped && h.stage < r.reached:
			s.state = hopPassed
		}
		if s.state == hopPassed {
			s.took = r.took(h.stage)
		}
	}
	return out
}

// took is how long a stage took: from its start to the next one's, or
// to the end; 0 when its start is not known.
func (r routeRun) took(stage db.ConnectStage) time.Duration {
	start, ok := r.started[stage]
	if !ok {
		return 0
	}
	end := r.ended
	for s, at := range r.started {
		if s > stage && (end.IsZero() || at.Before(end)) {
			end = at
		}
	}
	if end.IsZero() || end.Before(start) {
		return 0
	}
	return end.Sub(start)
}

// askedStates are states as a question q leaves them: nothing run before
// the agreement or the password, and the hop that met a new host key
// waiting on it.
func askedStates(states []hopShown, q *connectFlow) []hopShown {
	switch {
	case q == nil:
	case q.step == stepAgree || q.step == stepPassword:
		return make([]hopShown, len(states))
	case q.step == stepHostKey:
		for i := range states {
			if states[i].state == hopFailed {
				states[i].state = hopRunning
			}
		}
	}
	return states
}

// hopDuration writes a hop's time: whole milliseconds under a second,
// else seconds to a tenth.
func hopDuration(d time.Duration) string {
	if d < time.Millisecond {
		return "<1 ms"
	}
	if d < time.Second {
		return strconv.FormatInt(d.Milliseconds(), 10) + " ms"
	}
	return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + " s"
}

// hopName names a stage of the route in a sentence, as "the SSH tunnel".
func hopName(stage db.ConnectStage, file bool) string {
	switch stage {
	case db.StageSecrets:
		return "the keychain"
	case db.StageProxy:
		return "the proxy"
	case db.StageSSH:
		return "the SSH tunnel"
	case db.StageCommand:
		return "the command"
	case db.StageStatements:
		return "the statements"
	}
	if file {
		return "the file"
	}
	return "the server"
}

// failureField is the field a failure of kind at a hop points at, and
// what to say under it.
// untrusted marks a host key not trusted yet, of ProblemSSHHostKey.
func failureField(kind db.ProblemKind, untrusted bool, hop routeHop, cfg *db.Config) (formField, string) {
	switch kind {
	case db.ProblemAuth:
		return fieldPassword, "The server rejected this user name or password"
	case db.ProblemPasswordRequired:
		return fieldPassword, "The server needs a password"
	case db.ProblemKeychain:
		return fieldPassword, "The keychain could not give the saved password"
	case db.ProblemUnknownDatabase:
		return fieldDatabase, "The server has no database by this name"
	case db.ProblemHostNotFound, db.ProblemRefused, db.ProblemTimeout:
		why := map[db.ProblemKind]string{
			db.ProblemHostNotFound: "This host name could not be found",
			db.ProblemRefused:      "Nothing listens at this host and port",
			db.ProblemTimeout:      "This host did not answer in time",
		}[kind]
		switch hop.stage {
		case db.StageSSH:
			return fieldSSHHost, why
		case db.StageProxy:
			return fieldProxyHost, why
		}
		return fieldHost, why
	case db.ProblemTLS:
		return fieldTLS, "TLS failed with these settings"
	case db.ProblemClearTextRefused:
		return fieldTLS, "Set TLS to Verify to send this password"
	case db.ProblemSSHAuth:
		if cfg.SSH.PasswordCommand != "" {
			return fieldSSHSecret, "The SSH server refused what the command printed"
		}
		if cfg.SSH.KeyPath != "" {
			return fieldSSHKey, "The SSH server refused this key"
		}
		return fieldSSHPassword, "The SSH server refused this password"
	case db.ProblemSSHHostKey:
		if untrusted {
			return fieldSSHHost, "Host key not trusted"
		}
		return fieldSSHHost, "This SSH server's host key changed"
	case db.ProblemTunnelClosed:
		return fieldSSHHost, "The SSH tunnel closed"
	case db.ProblemProxy:
		return fieldProxyHost, "The proxy failed: check its host, port and login"
	}
	return hop.field, "The connection failed here"
}

// showFailedField focuses the field the last failure points at, with
// why under it until the form changes; the SSH and proxy fields show
// whenever theirs is set, and a client certificate is brought out.
func (f *connForm) showFailedField() {
	err := f.runError()
	if err == nil {
		return
	}
	cfg := f.config()
	route := formRoute(cfg)
	kind, stage := failureOf(err)
	hop, ok := hopAt(route, stage)
	if !ok {
		hop = route[len(route)-1]
	}
	field, why := failureField(kind, untrustedKey(err), hop, &cfg)
	f.revealField(field)
	f.err, f.errField, f.focus = why, field, field
	if n, _ := failedStatement(err); n > 0 {
		f.selectStatement = n
	}
	f.updateErrShown()
	f.bump()
	f.bumpFocus()
}

// connectSaved connects cn, which Save and Connect just saved, keeping
// the sheet open on it: its route shows the connect, which closes the
// sheet once connected, then does what a double click on it does. A
// failure stays on the route and in the notifications, with no alert.
// typed is a password asked for each time, typed in the form, used once.
func (f *connForm) connectSaved(a *App, cn *connection.Conn, typed string) {
	a.openConnForm(cn)
	g := a.dialogSlots.connForm.Peek()
	g.saved, g.focus = true, fieldNone
	g.optionsOpen, g.showList, g.showClientCert = f.optionsOpen, f.showList, f.showClientCert
	g.connecting, g.testStage = cn, db.StageSecrets
	g.testStarted = map[db.ConnectStage]time.Time{db.StageSecrets: time.Now()}
	g.seenInputs = fmt.Sprint(g.inputs())
	reached := func(s db.ConnectStage) {
		at := time.Now()
		a.Post(func() {
			if g.connecting == cn && g.testStarted != nil {
				g.testStage, g.testStarted[s] = s, at
				g.bump()
			}
		})
	}
	connected := func() {
		if a.dialogSlots.connForm.Peek() == g && g.connecting == cn {
			g.dismiss.AllowClose()
			g.open.Set(false)
		}
		a.activate(navNode{kind: nodeConn, conn: cn.Config.ID})
	}
	g.bump()
	if typed != "" && a.trusted(cn) {
		// Not yet agreed to, the connect asks first, then for the password.
		cfg := cn.Config
		cfg.Password = typed
		cn.Waiters = append(cn.Waiters, connected)
		a.startAttempt(cn, connectInline).progress = reached
		a.open(cn, cfg, false)
		return
	}
	a.ConnectInline(cn, connected)
	a.hearConnect(cn, reached)
}

// followConnect notes, once a Save and Connect failed, why, on the hop
// it failed at, as the connection kept it.
func (f *connForm) followConnect() bool {
	cn := f.connecting
	if cn == nil {
		return false
	}
	if cn.Status == connection.StatusConnecting && f.testErr != nil {
		// Connecting again, as after a new SSH host key was trusted.
		f.testErr, f.testReason, f.testEnded = nil, "", time.Time{}
		return true
	}
	if cn.Status != connection.StatusFailed || f.testErr != nil {
		return false
	}
	f.testErr, f.testEnded = cn.Cause, time.Now()
	return true
}

// editFailed opens the sheet on cn, which failed to connect with
// failure, as reason, what the server said of it, explains: its route
// shows the hop failed, and the caret is in the field the failure points
// at, as Show Field puts it.
func (a *App) editFailed(cn *connection.Conn, failure error, reason string) {
	a.openConnForm(cn)
	f := a.dialogSlots.connForm.Peek()
	if f == nil || f.editing != cn {
		return
	}
	f.testErr, f.testReason, f.testEnded = failure, reason, time.Now()
	f.showFailedField()
}
