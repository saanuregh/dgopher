package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/redact"
	"dgopher/internal/sshtunnel"
	"dgopher/internal/trust"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/ui"
)

// connectStep is where a connect that needs the user stands: a question
// it waits on, connecting once answered, or failed.
type connectStep int

const (
	stepAgree connectStep = iota
	stepPassword
	stepHostKey
	stepHostKeyChanged
	stepConnecting
	// stepChallenge: connecting, the server's questions wait on an answer
	// (flowPrompt).
	stepChallenge
	stepFailed
)

// connectFlow is a connect that needs the user, as the connecting
// surface shows it, or as the connection sheet does for its test (conn
// nil) and for a Save and Connect in place.
type connectFlow struct {
	conn *connection.Conn
	// gen is the connection's Generation when it was asked: an answer
	// after a disconnect or a cancel does nothing.
	gen  int
	step connectStep
	// reads is set on the form's agreement to read the server's
	// certificate, rather than to test (askReadServerCertificate).
	reads bool
	// cfg is the connection asked about, without its secrets.
	cfg db.Config

	// The agreement: its title and reasons, which the audit log records
	// with the answer, and the rows the user agrees to.
	title   string
	reasons []string
	details []agreementRow
	// routeRows is how many of details are about the route, the others
	// about the care taken.
	routeRows int
	// project names the project whose file set the route.
	project string

	password string
	// offerKeep offers to keep the password in the keychain, as keep
	// says to: the keychain lost the one it had (passwordLost).
	offerKeep, keep bool

	host, fingerprint string

	// prompt is what the server shows while connecting: a message, or
	// questions (stepChallenge).
	prompt *flowPrompt
	// answered names the questions last answered, so that the same asked
	// again reads as not yet confirmed.
	answered string

	// teleport is a failure for want of a Teleport login, which Sign In
	// (teleportRun) answers.
	teleport    *teleportLoginError
	teleportRun *teleportSignIn

	// report is the failure as the notifications keep it, its text
	// redacted; kind and hop say what it means and where it happened.
	report widgets.ErrorReport
	// reason is what the server said of the failure as the connect
	// failed (a FailureReason message), shown in place of kind's hint.
	reason string
	kind   db.ProblemKind
	hop    db.ConnectStage

	// answer is what the main button does, cancel what Cancel does
	// (nil: the connection stays as it is): the dialogs' callbacks of
	// before. retry is a failure's Retry, edit its Edit Connection.
	answer, cancel, retry, edit func()

	// progress hears the stages of the connects the flow starts, as the
	// sheet's route does; stage, started and ended are those of the one
	// shown.
	progress func(db.ConnectStage)
	stage    db.ConnectStage
	started  map[db.ConnectStage]time.Time
	ended    time.Time
	// inSheet is set once the sheet answered it: what follows shows on
	// the sheet's route, not on the surface.
	inSheet bool

	ver  *ui.Signal[uint64]
	bind fieldBinder
}

func (fl *connectFlow) verSig() *ui.Signal[uint64] {
	if fl.ver == nil {
		fl.ver = ui.NewSignal[uint64](0)
	}
	return fl.ver
}

func (fl *connectFlow) bump() {
	fl.bind.sync()
	if fl.ver != nil {
		fl.ver.Set(fl.ver.Peek() + 1)
	}
}

func (a *App) bumpConnect() {
	if a.connectVer != nil {
		a.connectVer.Set(a.connectVer.Peek() + 1)
	}
}

// asking reports whether fl waits for an answer.
func (fl *connectFlow) asking() bool {
	return fl.step == stepAgree || fl.step == stepPassword || fl.step == stepHostKey
}

// changed reports whether a row of the agreement changed since the user
// last agreed.
func (fl *connectFlow) changed() bool {
	return slices.ContainsFunc(fl.details, func(d agreementRow) bool { return d.Changed })
}

// agreementRow is a row of what the agreement asks the user to agree to.
type agreementRow = trust.Row

// flowOf is cn's flow, nil when it has none.
func (a *App) flowOf(cn *connection.Conn) *connectFlow {
	a.dropStale()
	if i := slices.IndexFunc(a.flows, func(fl *connectFlow) bool { return fl.conn == cn }); i >= 0 {
		return a.flows[i]
	}
	return nil
}

// sheetConnects reports whether the connection sheet is open on cn,
// connecting it in place: its questions and its failure show on the
// sheet's route.
func (a *App) sheetConnects(cn *connection.Conn) bool {
	f := a.dialogSlots.connForm.Peek()
	return f != nil && f.open.Peek() && f.connecting == cn
}

// surfaceFlows are the flows the connecting surface shows, in turn.
func (a *App) surfaceFlows() []*connectFlow {
	a.dropStale()
	var out []*connectFlow
	for _, fl := range a.flows {
		if !a.sheetConnects(fl.conn) && !(fl.inSheet && fl.step == stepConnecting && fl.prompt == nil) {
			out = append(out, fl)
		}
	}
	return out
}

// frontFlow is the flow the surface shows, nil when it shows none.
func (a *App) frontFlow() *connectFlow {
	if flows := a.surfaceFlows(); len(flows) > 0 {
		return flows[0]
	}
	return nil
}

// flowFor is cn's flow, made last in the queue when it has none, set to
// step afresh for cn as it is now; it keeps the progress heard.
func (a *App) flowFor(cn *connection.Conn, step connectStep) *connectFlow {
	fl := a.flowOf(cn)
	if fl == nil {
		fl = &connectFlow{}
		a.flows = append(a.flows, fl)
	} else {
		fl.cancelPrompt()
	}
	ver := fl.ver
	*fl = connectFlow{conn: cn, gen: cn.Generation, step: step, cfg: withoutSecrets(cn.Config), progress: fl.progress,
		stage: fl.stage, started: fl.started, ver: ver}
	fl.bump()
	a.bumpConnect()
	return fl
}

// ask puts a question of step about cn, nil when cn is asked already.
func (a *App) ask(cn *connection.Conn, step connectStep) *connectFlow {
	if fl := a.flowOf(cn); fl != nil && fl.asking() {
		return nil
	}
	return a.flowFor(cn, step)
}

// dropFlow takes fl off the surface, nil doing nothing.
func (a *App) dropFlow(fl *connectFlow) {
	if fl == nil {
		return
	}
	fl.cancelPrompt()
	a.flows = slices.DeleteFunc(a.flows, func(x *connectFlow) bool { return x == fl })
	a.bumpConnect()
}

// current reports whether fl is about its connection as it still is:
// not disconnected or cancelled since it was asked.
func (fl *connectFlow) current() bool { return fl.conn == nil || fl.gen == fl.conn.Generation }

// dropStale drops the flows of a connection disconnected or cancelled
// since they were asked: an answer to them does nothing.
func (a *App) dropStale() {
	a.flows = slices.DeleteFunc(a.flows, func(fl *connectFlow) bool {
		if fl.current() {
			return false
		}
		fl.cancelPrompt()
		return true
	})
}

// followFlows drops the flows left behind: stale ones, and those
// connecting once the connect ended without a failure to show, as when
// it connected.
func (a *App) followFlows() {
	a.dropStale()
	a.flows = slices.DeleteFunc(a.flows, func(fl *connectFlow) bool {
		if (fl.step == stepConnecting || fl.step == stepChallenge) && fl.conn.Status != connection.StatusConnecting {
			fl.cancelPrompt()
			return true
		}
		return false
	})
}

// askAgreement makes fl the question whether cn may connect as cfg says,
// listing details, those about the route and then those about the care
// taken, as trustCheck gives them, with what changed since the user last
// agreed marked: title and reasons are those the audit log records with
// the answer.
func askAgreement(fl *connectFlow, cn *connection.Conn, cfg *db.Config, details []agreementRow, title string) {
	fl.step, fl.gen, fl.cfg, fl.project = stepAgree, cn.Generation, withoutSecrets(cn.Config), cn.Project.Name
	fl.title, fl.details, fl.routeRows = title, details, len(secretDetails(&cn.Config))
	fl.reasons = []string{trust.SharedDestination(cfg, cn.Project.Name)}
	if fl.changed() {
		fl.reasons = append(fl.reasons, "What changed since you last agreed to it is marked.")
	}
}

// recordAgreement records that the user agreed to fl, as the audit log
// records a confirmation.
func (a *App) recordAgreement(fl *connectFlow) {
	a.Record(&fl.cfg, audit.Event{Kind: audit.KindConfirm, Detail: fl.title + " — " + strings.Join(fl.reasons, "; ")})
}

// askTrust asks whether cn may connect as cfg says, listing the details,
// on the surface: then is the answer, cancel what Cancel does.
func (a *App) askTrust(cn *connection.Conn, cfg *db.Config, details []agreementRow, then, cancel func()) {
	fl := a.ask(cn, stepAgree)
	if fl == nil {
		return
	}
	askAgreement(fl, cn, cfg, details, "Connect to "+cfg.Name+"?")
	fl.answer, fl.cancel = then, cancel
	fl.bump()
}

// askHostKey asks whether to trust an SSH server seen for the first time,
// then connects cn with cfg; a key that changed is refused, with no way
// to trust it. progress is the attempt's that met the key.
func (a *App) askHostKey(cn *connection.Conn, cfg db.Config, hk *sshtunnel.HostKeyError, alert bool, progress func(db.ConnectStage)) {
	if hk.Mismatch {
		r := widgets.ErrorReport{Title: "The SSH host key changed", Detail: redact.Secrets(fmt.Sprintf("%s presented the key %s, which differs from the one in known_hosts. "+
			"Someone may be intercepting the connection, or the server was reinstalled. "+
			"Check with its administrator and remove the old key from known_hosts before connecting.", hk.Host, hk.Fingerprint))}
		if fl := a.flowOf(cn); fl != nil && fl.step == stepHostKeyChanged && fl != a.frontFlow() && fl.report.Detail == r.Detail {
			return // waiting already, as the same alert was noted once
		}
		a.noteReport(r)
		if a.sheetConnects(cn) {
			a.dropFlow(a.flowOf(cn))
			return
		}
		fl := a.flowFor(cn, stepHostKeyChanged)
		fl.report, fl.host, fl.fingerprint, fl.kind, fl.hop = r, hk.Host, hk.Fingerprint, db.ProblemSSHHostKey, db.StageSSH
		fl.bump()
		return
	}
	fl := a.ask(cn, stepHostKey)
	if fl == nil {
		return
	}
	if fl.progress == nil {
		fl.progress = progress
	}
	fl.host, fl.fingerprint = hk.Host, hk.Fingerprint
	fl.answer = func() {
		if err := sshtunnel.Trust(a.appKnownHosts, hk.Host, hk.Key); err != nil {
			cn.Waiters = nil
			a.ShowReport(widgets.ErrorReportOf("Could not save the host key", err))
			return
		}
		a.Record(&cfg, audit.Event{Kind: audit.KindTrust, Detail: "trusted SSH host " + hk.Host + " with key " + hk.Fingerprint})
		a.open(cn, cfg, alert)
	}
	fl.cancel = func() {
		cn.Waiters = nil
	}
	fl.bump()
}

// askPassword asks for cn's password, then connects with cfg: lost is
// whether the keychain lost it, which the user may then keep. progress
// is the attempt's that asked.
func (a *App) askPassword(cn *connection.Conn, cfg db.Config, lost, alert bool, progress func(db.ConnectStage)) {
	fl := a.ask(cn, stepPassword)
	if fl == nil {
		return
	}
	if fl.progress == nil {
		fl.progress = progress
	}
	fl.offerKeep, fl.keep = lost, lost
	fl.answer = func() {
		pw := fl.password
		if fl.keep && pw != "" {
			a.keepPassword(&cfg, pw)
		}
		cfg.Password = pw
		a.open(cn, cfg, alert)
	}
	fl.cancel = func() {
		cn.Waiters = nil
		// Not idle: what connects as it comes into view would ask
		// again each time.
		cn.Fail(errors.New("no password was given"))
	}
	fl.bump()
}

// answerFlow answers fl's question with its main button, as its dialog
// did before; the connect it starts then shows on the route. An answer
// to a question no longer current does nothing.
func (a *App) answerFlow(fl *connectFlow) {
	if fl == nil || !fl.asking() || fl.answer == nil {
		return
	}
	answer := fl.answer
	if !fl.current() {
		a.dropFlow(fl)
		return
	}
	if fl.step == stepAgree {
		a.recordAgreement(fl)
	}
	fl.answer, fl.cancel = nil, nil
	fl.step, fl.stage, fl.ended = stepConnecting, db.StageSecrets, time.Time{}
	fl.started = map[db.ConnectStage]time.Time{db.StageSecrets: time.Now()}
	answer()
	fl.password = ""
	fl.bump()
	a.bumpConnect()
}

// cancelFlow answers fl with Cancel, or Stop: a question does what its
// dialog's Cancel did, a connect under way stops, and the rest closes.
func (a *App) cancelFlow(fl *connectFlow) {
	if fl == nil {
		return
	}
	a.dropFlow(fl)
	switch {
	case fl.asking() && fl.current() && fl.cancel != nil:
		fl.cancel()
	case (fl.step == stepConnecting || fl.step == stepChallenge) && fl.current():
		fl.cancelPrompt()
		a.CancelConnect(fl.conn)
	case fl.teleportRun != nil && fl.teleportRun.running:
		fl.teleportRun.stop()
	}
}

// flowProgress is the progress a connect of cn reports: to other, and to
// cn's flow while it connects, one shown when the connect began or for a
// prompt since.
func (a *App) flowProgress(cn *connection.Conn, other func(db.ConnectStage)) func(db.ConnectStage) {
	gen := cn.Generation
	return func(s db.ConnectStage) {
		if other != nil {
			other(s)
		}
		at := time.Now()
		a.Post(func() {
			if fl := a.flowOf(cn); fl != nil && fl.gen == gen && fl.step == stepConnecting && fl.started != nil {
				fl.stage, fl.started[s] = s, at
				fl.bump()
			}
		})
	}
}

// hearConnect has progress hear cn's connect: the attempt under way, and
// those its questions start.
func (a *App) hearConnect(cn *connection.Conn, progress func(db.ConnectStage)) {
	if at := a.connecting[cn]; at != nil {
		at.progress = progress
	}
	if fl := a.flowOf(cn); fl != nil {
		fl.progress = progress
	}
}

// showFailure shows on the surface that cn failed to connect, as it kept
// why, and notes r, its report: once while the same waits to be shown.
func (a *App) showFailure(cn *connection.Conn, r widgets.ErrorReport) {
	r.Detail = redact.Secrets(r.Detail)
	fl := a.flowOf(cn)
	reason := failureReason(fl)
	r.Hint = withReason(reason, r.Hint)
	if fl != nil && fl.step == stepFailed && fl != a.frontFlow() && fl.report.Title == r.Title && fl.report.Detail == r.Detail {
		return
	}
	if fl == nil || fl.step != stepConnecting && fl.step != stepChallenge {
		fl = a.flowFor(cn, stepFailed)
		fl.started = nil
	}
	fl.cancelPrompt()
	cause := cn.Cause
	fl.step, fl.report, fl.kind, fl.hop, fl.ended = stepFailed, r, cn.ErrKind, cause.Hop, time.Now()
	fl.prompt, fl.reason = nil, reason
	fl.cfg, fl.inSheet = withoutSecrets(cn.Config), false
	fl.teleport = nil
	errors.As(cause, &fl.teleport)
	fl.retry = a.kept(cn, a.connectAgain)
	fl.edit = a.kept(cn, func(cn *connection.Conn) { a.editFailed(cn, cause, reason) })
	fl.bump()
	a.bumpConnect()
	a.noteReport(r)
}

// failureReason is what fl's connect shows of why it is failing, as
// Teleport refusing a one-time code; "" when it shows nothing of it.
func failureReason(fl *connectFlow) string {
	if fl == nil || fl.step != stepConnecting || fl.prompt == nil || !fl.prompt.FailureReason {
		return ""
	}
	return fl.prompt.Name + ": " + fl.prompt.Instruction
}

// withReason is hint, a failure's, after reason, what the server said of
// it, when it said anything.
func withReason(reason, hint string) string {
	switch {
	case reason == "":
		return hint
	case hint == "":
		return reason
	}
	return reason + "\n" + hint
}

// retryFirst reports whether a failure of kind is first retried, as one
// that may pass next time, rather than edited, as a setting at fault.
func retryFirst(kind db.ProblemKind) bool {
	switch kind {
	case db.ProblemTimeout, db.ProblemRefused, db.ProblemTunnelClosed, db.ProblemUnknown:
		return true
	}
	return false
}

// retryFlow closes fl, a failure, and connects its connection again, if
// it still exists.
func (a *App) retryFlow(fl *connectFlow) {
	a.dropFlow(fl)
	fl.retry()
}

// editFlow closes fl, a failure, and opens the sheet on its connection,
// if it still exists, its route showing where it failed and the caret in
// the field the failure points at.
func (a *App) editFlow(fl *connectFlow) {
	a.dropFlow(fl)
	fl.edit()
}
