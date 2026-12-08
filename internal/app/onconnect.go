package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connectcmd"
	"dgopher/internal/connection"
	"dgopher/internal/db"
	"dgopher/internal/redact"
	"dgopher/internal/safety"
	"dgopher/internal/secretcmd"
	"dgopher/internal/sshconfig"
	"dgopher/internal/ui/dataview"
)

// onConnectWhere is what a connection runs on this computer and on each
// session, "" for nothing, which keeps the fingerprints of connections
// without it.
func onConnectWhere(cfg *db.Config) string {
	o := cfg.OnConnect
	if o == (db.OnConnect{}) {
		return ""
	}
	return fmt.Sprintf("|onconnect|%q|%v|%q|%d|%q|%q", o.Before, o.KeepRunning, o.ReadyAt, o.ReadyWithin, o.After, o.Statements)
}

// commandRuns says that line runs on this computer, "" for no command.
func commandRuns(line string) string {
	if line = strings.TrimSpace(line); line == "" {
		return ""
	}
	return "runs " + line + " on this computer"
}

// beforeText says what the Run before command of o does, as the
// agreement lists it.
func beforeText(o db.OnConnect) string {
	text := commandRuns(o.Before)
	switch {
	case !o.KeepRunning:
		return text + ", waited for until it ends"
	case o.ReadyAt != "":
		return text + ", kept running; ready when " + o.ReadyAt + " opens"
	}
	return text + ", kept running"
}

// runsCommand reports whether connecting or disconnecting cfg runs a
// command on this computer.
func runsCommand(cfg *db.Config) bool {
	return cfg.RunsBefore() || cfg.RunsAfter()
}

// distrust forgets that the user agreed to cn, so that its next connect
// asks first.
func (a *App) distrust(cn *connection.Conn) {
	fp := sharedFingerprint(&cn.Config, cn.Project.Dir)
	a.settings.TrustedShared = slices.DeleteFunc(a.settings.TrustedShared, func(s string) bool { return s == fp })
	delete(a.settings.TrustedDetails, trustKey(cn))
	a.SaveSettings()
}

// sshConfigFile is the user's ~/.ssh/config, a variable for the tests.
var sshConfigFile = sshconfig.Default

// looksLikeHostName reports whether name is a host name or an address
// rather than a bare alias: it holds a dot or a colon.
func looksLikeHostName(name string) bool { return strings.ContainsAny(name, ".:") }

// fileAlias is the Host of file that name is an alias of. A name that is
// a host name itself (it holds a dot or a colon) counts only when its
// block sets a HostName: a connection saved with bastion.corp.com before
// ~/.ssh/config was read keeps reaching it as it did.
func fileAlias(file *sshconfig.File, name string) (sshconfig.Host, bool) {
	h, ok := file.Resolve(name)
	if ok && h.HostName == name && looksLikeHostName(name) {
		return sshconfig.Host{}, false
	}
	return h, ok
}

// resolveSSHAlias resolves the SSH host of cfg when it names a Host of
// ~/.ssh/config: the fields left empty take the file's values, the host
// becomes the file's HostName and Alias keeps the name. A field typed in
// the form wins. A host that needs ProxyCommand is refused, as it is
// never run; a file that cannot be read is an error only for a name
// without a dot, which could be an alias.
func resolveSSHAlias(cfg *db.Config) error {
	s := &cfg.SSH
	name := strings.TrimSpace(s.Host)
	if !s.Enabled || cfg.Engine.IsFile() || name == "" || s.Alias != "" {
		return nil
	}
	file := sshConfigFile()
	h, ok := fileAlias(file, name)
	if !ok {
		if err := file.Err(); err != nil && !looksLikeHostName(name) {
			return &db.SSHConfigError{Err: fmt.Errorf("~/.ssh/config could not be read: %w", err)}
		}
		return nil
	}
	if h.ProxyCommand {
		return &db.SSHConfigError{Err: fmt.Errorf("%s uses ProxyCommand, which DGopher does not run", name)}
	}
	s.Alias, s.Host = name, h.HostName
	if s.Port == 0 {
		s.Port = h.Port
	}
	if strings.TrimSpace(s.User) == "" {
		s.User = h.User
	}
	if s.KeyPath == "" {
		s.KeyPath = h.IdentityFile
	}
	if strings.TrimSpace(s.Jump) == "" {
		s.Jump = strings.Join(h.Jumps, ", ")
	}
	return nil
}

// withAlias is cfg with its SSH host resolved, as far as it can be: what
// the route and the agreement show.
func withAlias(cfg db.Config) db.Config {
	resolveSSHAlias(&cfg)
	return cfg
}

// readyWait is how long the Run before command of cfg may take to get
// ready, which a connect's time limit adds.
func readyWait(cfg *db.Config) time.Duration {
	if !cfg.RunsBefore() || !cfg.OnConnect.KeepRunning {
		return 0
	}
	return time.Duration(cmp.Or(cfg.OnConnect.ReadyWithin, db.DefaultReadyWithin)) * time.Second
}

// prepareConnect readies cfg to connect, off the main thread: it reads
// the secrets commands print, resolves an SSH host of ~/.ssh/config,
// refuses statements the safety policy refuses, and waits for prior, what
// the last session started ending, so that its Run after does not run
// under this one's Run before.
func prepareConnect(ctx context.Context, cfg *db.Config, prior <-chan struct{}) error {
	// First, so that this session's ending closes after the last one's.
	if prior != nil {
		select {
		case <-prior:
		case <-ctx.Done():
			return &db.CommandError{Err: fmt.Errorf("the last session's commands did not end: %w", ctx.Err())}
		}
	}
	if err := resolveCommandSecrets(ctx, cfg); err != nil {
		return err
	}
	if err := resolveSSHAlias(cfg); err != nil {
		return err
	}
	return statementsRefused(cfg)
}

// statementsRefused is the first statement on connect the safety policy
// refuses, as one turning off a read-only connection's read-only, as the
// statement's failure; nil when it refuses none. Every statement goes
// through the policy before it reaches the server: one saved in the form
// was checked as it was saved, one from a project file is here.
func statementsRefused(cfg *db.Config) error {
	stmts := cfg.OnConnectStatements()
	for i, s := range safety.Analyze(cfg, stmts) {
		if v := safety.ReviewSQL(cfg, []safety.Statement{s}); v.Blocked != "" {
			return &db.StatementError{N: i + 1, Of: len(stmts), Text: s.SQL, Err: errors.New(v.Blocked)}
		}
	}
	return nil
}

// liveCommands are the Run before commands kept running anywhere in the
// app, as a connect or a test holds them before they are a connection's:
// quitting stops them all.
var liveCommands = struct {
	sync.Mutex
	set map[*connectcmd.Process]bool
}{set: map[*connectcmd.Process]bool{}}

// stopLiveCommands stops every command kept running, as the app quits.
func stopLiveCommands() {
	liveCommands.Lock()
	procs := make([]*connectcmd.Process, 0, len(liveCommands.set))
	for p := range liveCommands.set {
		procs = append(procs, p)
	}
	liveCommands.Unlock()
	var wg sync.WaitGroup
	for _, p := range procs {
		wg.Go(func() { p.Stop() })
	}
	wg.Wait()
}

// startBefore runs the Run before command of cfg, reporting its stage to
// progress: a command waited for has ended once it returns, a kept one is
// ready and returned. Its failure is a db.CommandError, which HopOf places.
func startBefore(ctx context.Context, cfg *db.Config, progress func(db.ConnectStage)) (*connectcmd.Process, error) {
	o := cfg.OnConnect
	if !cfg.RunsBefore() {
		return nil, nil
	}
	if progress != nil {
		progress(db.StageCommand)
	}
	proc, err := connectcmd.Start(ctx, connectcmd.Spec{Line: o.Before, KeepRunning: o.KeepRunning, ReadyAt: o.ReadyAt,
		ReadyWithin: time.Duration(o.ReadyWithin) * time.Second})
	if err != nil {
		return nil, &db.CommandError{Err: err}
	}
	if proc != nil {
		liveCommands.Lock()
		liveCommands.set[proc] = true
		liveCommands.Unlock()
	}
	return proc, nil
}

// commandsEnd is how ending what a connection started went.
type commandsEnd struct {
	stopped  bool  // a kept Run before command was stopped
	stopErr  error // why stopping it failed
	ranAfter bool
	afterErr error
}

// endCommands ends what connecting cfg started on this computer, off the
// main thread: it stops proc, the kept Run before command, and runs Run
// after when ran is set, as when the connection opened or its Run before
// command did.
func endCommands(cfg db.Config, proc *connectcmd.Process, ran bool) commandsEnd {
	var end commandsEnd
	if proc != nil {
		end.stopped, end.stopErr = true, proc.Stop()
		liveCommands.Lock()
		delete(liveCommands.set, proc)
		liveCommands.Unlock()
	}
	if ran && cfg.RunsAfter() {
		end.ranAfter = true
		end.afterErr = connectcmd.Run(context.Background(), strings.TrimSpace(cfg.OnConnect.After))
	}
	return end
}

// nextEnding is the last session's ending of cn, which this one waits
// for, and this one's, which the next waits for, in its place.
func (a *App) nextEnding(cn *connection.Conn) (prior <-chan struct{}, next chan struct{}) {
	key := trustKey(cn)
	prior, next = a.endings[key], make(chan struct{})
	if a.endings == nil {
		a.endings = map[string]<-chan struct{}{}
	}
	a.endings[key] = next
	return prior, next
}

// endingOf returns what ends what a session of cn with cfg started, off
// the main thread, as endCommands; until it returns, a connect after waits.
// ran is as endCommands takes it.
func (a *App) endingOf(cn *connection.Conn, cfg db.Config, proc *connectcmd.Process, ran bool) func() {
	if proc == nil && !(ran && cfg.RunsAfter()) {
		return func() {}
	}
	_, ended := a.nextEnding(cn)
	return a.ender(ended, cfg, proc, ran)
}

// ender ends what a session with cfg started, as endCommands, then closes
// ended, whatever happens.
func (a *App) ender(ended chan struct{}, cfg db.Config, proc *connectcmd.Process, ran bool) func() {
	return func() {
		defer close(ended)
		end := endCommands(cfg, proc, ran)
		a.Post(func() { a.commandsEnded(cfg, end, true) })
	}
}

// endInBackground ends, in the background, what a session with cfg
// started, closing ended then, as ender.
func (a *App) endInBackground(ended chan struct{}, cfg db.Config, proc *connectcmd.Process, ran bool) {
	end := a.ender(ended, cfg, proc, ran)
	go func() {
		defer dataview.RecoverBackground(a.Post, a.ShowReport, nil)
		end()
	}()
}

// commandsEnded records how ending a session's commands went, and, when
// toast is set, says so with a toast when Run after failed, which nothing
// waited for.
func (a *App) commandsEnded(cfg db.Config, end commandsEnd, toast bool) {
	if end.stopped {
		ev := audit.Event{Kind: audit.KindShell, Detail: "Run before stopped: " + commandAudit(cfg.OnConnect.Before)}
		ev.Err = end.stopErr
		a.Record(&cfg, ev)
	}
	if end.ranAfter {
		a.afterRan(cfg, end.afterErr, toast)
	}
}

// commandAudit is a command line as the audit log keeps it, tokens in
// it masked.
func commandAudit(line string) string { return secretcmd.MaskTokens(strings.TrimSpace(line)) }

// beforeAudit is what the audit log keeps of a Run before command that
// got a connection ready.
func beforeAudit(cfg *db.Config) audit.Event {
	how := "ended with status 0"
	if cfg.OnConnect.KeepRunning {
		how = "kept running"
	}
	return audit.Event{Kind: audit.KindShell, Detail: "Run before " + how + ": " + commandAudit(cfg.OnConnect.Before)}
}

// afterRan records how Run after went, and, when toast is set, says so
// with a toast when it failed, which the disconnect does not wait for.
func (a *App) afterRan(cfg db.Config, err error, toast bool) {
	ev := audit.Event{Kind: audit.KindShell, Detail: "Run after: " + commandAudit(cfg.OnConnect.After), Err: err}
	a.Record(&cfg, ev)
	if err != nil && toast {
		text := redact.Secrets(err.Error())
		a.Toast("Run after failed for "+cfg.Name+": "+cfg.OnConnect.After+" "+strings.TrimPrefix(text, "the command "), "Copy", func() { a.WriteClipboard(text) })
	}
}

// watchCommand waits for the kept Run before command of a connection
// opened in generation gen to end: one that ends on its own drops the
// connection, as a closed SSH tunnel does. Stop ends it too, as the
// connection closes, which then is not lost.
func (a *App) watchCommand(cn *connection.Conn, gen int, cfg db.Config, proc *connectcmd.Process) {
	if proc == nil {
		return
	}
	go func() {
		defer dataview.RecoverBackground(a.Post, a.ShowReport, nil)
		<-proc.Done()
		err := proc.Err()
		if err == nil {
			return // stopped
		}
		a.Post(func() {
			a.Record(&cfg, audit.Event{Kind: audit.KindShell, Detail: "Run before ended: " + commandAudit(cfg.OnConnect.Before), Err: err})
			lost := &db.CommandError{Err: runBeforeEnded{err}}
			body := "The Run before " + strings.TrimPrefix(connectcmd.AuditText(err), "the ") + "."
			a.connectionLost(cn, gen, lost, "Run before command ended", body)
		})
	}()
}

// runBeforeEnded is the kept Run before command's end, said as such.
type runBeforeEnded struct{ err error }

func (e runBeforeEnded) Error() string {
	return "the Run before " + strings.TrimPrefix(e.err.Error(), "the ")
}
func (e runBeforeEnded) Unwrap() error { return e.err }
