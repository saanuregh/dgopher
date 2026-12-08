package db

import (
	"context"
	"errors"

	"dgopher/internal/netproxy"
	"dgopher/internal/sshtunnel"
)

// ConnectStage is a step of opening a connection, in the order of its
// route: from this computer, through a proxy and an SSH tunnel, to the
// server.
type ConnectStage int

const (
	// StageSecrets reads the connection's saved secrets. The app reads
	// them before calling Open, so it reports this stage itself.
	StageSecrets ConnectStage = iota
	// StageCommand runs the Run before command, which the app runs and
	// reports itself, as StageSecrets.
	StageCommand
	StageProxy
	StageSSH
	// StageServer connects to the server and logs in, in one step: every
	// driver does both in one call.
	StageServer
	// StageStatements runs the statements on connect on the first session.
	StageStatements
	// StageDone: the store is open.
	StageDone
)

// Label names the stage in a few words.
func (s ConnectStage) Label() string {
	switch s {
	case StageSecrets:
		return "Saved secrets"
	case StageCommand:
		return "Command"
	case StageProxy:
		return "Proxy"
	case StageSSH:
		return "SSH tunnel"
	case StageServer:
		return "Server"
	case StageStatements:
		return "Statements"
	case StageDone:
		return "Connected"
	}
	return ""
}

type progressKey struct{}

// WithConnectProgress returns a context under which OpenStore, Open,
// OpenRedis and OpenMongo call report as each stage of the route starts,
// in order, and with StageDone once the store is open. A stage the
// configuration does not have, as an SSH tunnel or a proxy, is not
// reported; nor is StageSecrets, which is the caller's. report is called
// on the goroutine that called Open, so it must not wait on that
// goroutine's work. A nil report reports nothing.
func WithConnectProgress(ctx context.Context, report func(ConnectStage)) context.Context {
	if report == nil {
		return ctx
	}
	return context.WithValue(ctx, progressKey{}, report)
}

// reportStage tells the context's progress function, if any, that s
// starts.
func reportStage(ctx context.Context, s ConnectStage) {
	if report, ok := ctx.Value(progressKey{}).(func(ConnectStage)); ok {
		report(s)
	}
}

// reportRoute reports the stages before the server's, as the route is
// about to open: the proxy, which also carries the SSH connection when
// there is one, then the SSH tunnel.
func reportRoute(ctx context.Context, cfg *Config) {
	if cfg.Proxy.Kind != "" {
		reportStage(ctx, StageProxy)
	}
	if cfg.SSH.Enabled {
		reportStage(ctx, StageSSH)
	}
}

// Hop is the stage of the route a problem belongs to; a problem the app
// cannot place, ProblemUnknown among them, is the server's. A kind says
// what failed, not where: the SSH host refusing the connection, or not
// answering, is ProblemRefused or ProblemTimeout, the server's here.
// HopOf, which reads where an error came from first, places those.
func (k ProblemKind) Hop() ConnectStage {
	switch k {
	case ProblemSSHAuth, ProblemSSHHostKey, ProblemTunnelClosed:
		return StageSSH
	case ProblemProxy:
		return StageProxy
	case ProblemKeychain:
		return StageSecrets
	}
	return StageServer
}

// HopOf is the stage of the route err happened at: the proxy, for a
// failure to reach the proxy or get through it, even under an SSH
// tunnel's; the SSH tunnel, for a failure to reach or log in to an SSH
// server; else the Hop of its kind.
func HopOf(err error) ConnectStage {
	var proxyErr *netproxy.Error
	var redacted *redactedError
	var sshErr *sshtunnel.HopError
	var cmdErr *CommandError
	var stmtErr *StatementError
	var sshConfigErr *SSHConfigError
	switch {
	case errors.As(err, &sshConfigErr):
		return StageSSH
	case errors.As(err, &cmdErr):
		return StageCommand
	case errors.As(err, &stmtErr):
		return StageStatements
	case errors.As(err, &proxyErr):
		return StageProxy
	case errors.As(err, &redacted):
		return redacted.hop
	case errors.As(err, &sshErr):
		return StageSSH
	}
	return ClassifyConnectError(err).Hop()
}
