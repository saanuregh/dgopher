package db

import (
	"net"
	"strconv"
	"strings"
	"time"

	"dgopher/internal/connectcmd"
	"dgopher/internal/secretcmd"
	"dgopher/internal/sqltext"
)

// OnConnect is what runs as a connection connects and disconnects: a
// command before connecting, one after disconnecting, both started
// without a shell, and statements on every new session.
type OnConnect struct {
	// Before is a command line run before connecting.
	Before string `json:"before,omitempty"`
	// KeepRunning keeps Before running until the connection closes;
	// unset, Before must end with status 0 within secretcmd.Timeout.
	KeepRunning bool `json:"keepRunning,omitempty"`
	// ReadyAt is a host:port that Before, kept running, is ready once it
	// accepts a TCP connection; "" is ready once it still runs after 1 s.
	ReadyAt string `json:"readyAt,omitempty"`
	// ReadyWithin is how many seconds ReadyAt may take to open; 0 is
	// DefaultReadyWithin.
	ReadyWithin int `json:"readyWithin,omitempty"`
	// After is a command line run after disconnecting.
	After string `json:"after,omitempty"`
	// Statements run, in order, on every new session.
	Statements string `json:"statements,omitempty"`
}

// DefaultReadyWithin is how many seconds a ready address may take to
// open when the connection does not say, as the command runner waits.
const DefaultReadyWithin = int(connectcmd.DefaultReadyWithin / time.Second)

// maxReadyWithin is the longest wait a connection may set.
const maxReadyWithin = 300

// RunsBefore reports whether connecting runs a Run before command: one
// is set, on a server engine, as files take none.
func (c *Config) RunsBefore() bool {
	return strings.TrimSpace(c.OnConnect.Before) != "" && !c.Engine.IsFile()
}

// RunsAfter reports whether disconnecting runs a Run after command, as
// RunsBefore says of Run before.
func (c *Config) RunsAfter() bool {
	return strings.TrimSpace(c.OnConnect.After) != "" && !c.Engine.IsFile()
}

// OnConnectStatements are the connection's statements on connect, split
// as its engine's editor splits them; nil for an engine without SQL.
func (c *Config) OnConnectStatements() []string {
	r, ok := SQL(c.Engine)
	if !ok || strings.TrimSpace(c.OnConnect.Statements) == "" {
		return nil
	}
	var out []string
	for _, s := range sqltext.SplitWith(c.OnConnect.Statements, r.LexDialect(), sqltext.SplitOptions{Mode: sqltext.SemicolonOnly}) {
		out = append(out, s.Text)
	}
	return out
}

// onConnectProblems are what is wrong with the connection's OnConnect.
func (c *Config) onConnectProblems() []string {
	o := c.OnConnect
	var errs []string
	for _, cmd := range []struct{ name, line string }{{"Run before", o.Before}, {"Run after", o.After}} {
		if strings.TrimSpace(cmd.line) == "" {
			continue
		}
		if c.Engine.IsFile() {
			errs = append(errs, cmd.name+": a file opens without commands")
			continue
		}
		if _, err := secretcmd.Split(cmd.line); err != nil {
			errs = append(errs, cmd.name+": "+err.Error())
		}
	}
	if strings.TrimSpace(o.Before) == "" && (o.KeepRunning || o.ReadyAt != "" || o.ReadyWithin != 0) {
		errs = append(errs, "keeping a command running needs a Run before command")
	}
	if o.ReadyAt != "" {
		if !o.KeepRunning {
			errs = append(errs, "a ready address is for a command that keeps running")
		} else if !validHostPort(o.ReadyAt) {
			errs = append(errs, "the ready address must be host:port, as 127.0.0.1:15432")
		}
	}
	if o.ReadyWithin < 0 || o.ReadyWithin > maxReadyWithin {
		errs = append(errs, "the ready wait must be 0 to 300 seconds")
	}
	if strings.TrimSpace(o.Statements) != "" && !c.Engine.IsSQL() {
		errs = append(errs, "statements on connect are for SQL engines; "+c.Engine.Label()+" has none")
	}
	return errs
}

// validHostPort reports whether s is a host and a port from 1 to 65535.
func validHostPort(s string) bool {
	host, port, err := net.SplitHostPort(s)
	if err != nil || host == "" {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

// StatementError is a statement on connect that failed: the Nth of Of,
// which stops the connect.
type StatementError struct {
	N, Of int
	Text  string
	Err   error
}

func (e *StatementError) Error() string {
	return "statement " + strconv.Itoa(e.N) + " of " + strconv.Itoa(e.Of) + " failed: " + e.Err.Error()
}
func (e *StatementError) Unwrap() error { return e.Err }

// SSHConfigError is an SSH host of ~/.ssh/config that cannot be used:
// the file could not be read, or the host needs ProxyCommand, which is
// never run.
type SSHConfigError struct{ Err error }

func (e *SSHConfigError) Error() string { return e.Err.Error() }
func (e *SSHConfigError) Unwrap() error { return e.Err }

// CommandError is the Run before command's failure: it did not start,
// ended, or did not get ready. The app runs the command, and wraps its
// error in one so that HopOf places it.
type CommandError struct{ Err error }

func (e *CommandError) Error() string { return e.Err.Error() }
func (e *CommandError) Unwrap() error { return e.Err }
