// Package connectcmd runs a connection's commands: the Run before command,
// waited for or kept running while connected, and the Run after command.
// Commands start directly, without a shell, as secretcmd starts them.
package connectcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	"dgopher/internal/secretcmd"
)

// DefaultReadyWithin is how long a kept command's ready address may take
// to open when Spec.ReadyWithin is 0.
const DefaultReadyWithin = 15 * time.Second

const (
	// readyAfter is how long a kept command without a ready address must
	// run without ending to count as ready.
	readyAfter  = time.Second
	pollEvery   = 100 * time.Millisecond
	dialTimeout = 500 * time.Millisecond
	stopGrace   = 2 * time.Second
	outputKept  = 4 << 10
	tailShown   = 300
	// linesQueued bounds the lines waiting for a slow OnLine; later ones
	// are dropped, so the command's output never waits.
	linesQueued = 1000
)

// Spec is how to run a Run before command.
type Spec struct {
	Line        string // the command line, split as secretcmd.Split splits it
	KeepRunning bool   // keep it running until Stop, instead of waiting for it to end
	// ReadyAt is "" or the host:port a kept command is ready once it accepts
	// a TCP connection.
	ReadyAt string
	// ReadyWithin is how long ReadyAt may take to open; 0 is
	// DefaultReadyWithin.
	ReadyWithin time.Duration
	// OnLine, when set, gets each line a kept command prints on stdout or
	// stderr, trimmed and masked as Error.Tail is, in order, from another
	// goroutine. A line longer than 4 KiB is cut.
	OnLine func(line string)
}

// Error is a command that failed: it could not start (Cause), its ready
// address did not open in time (NotReady), or it ended with Status.
// Its Error is a plain sentence, followed by ": " and Tail when there is
// one:
//
//	the command could not start: <cause>
//	<addr> did not open within 15 s, so the command was stopped
//	the command ended with status 3: <tail>
//	the command ended with status 3 before <addr> opened: <tail>
//	the command ended by a signal: <tail>
//
// Tail is masked as secretcmd masks stderr, but a short secret may remain,
// so the audit log keeps AuditText instead.
type Error struct {
	Status   int    // the exit status; -1 when a signal ended it
	Tail     string // the last non-empty line the command printed, masked, at most 300 bytes
	NotReady string // the ready address that did not open in time
	ReadyAt  string // the ready address the command ended before
	Cause    error  // why the command could not start
	Took     time.Duration
}

func (e *Error) Error() string {
	var msg string
	switch {
	case e.Cause != nil:
		return "the command could not start: " + e.Cause.Error()
	case e.NotReady != "":
		return fmt.Sprintf("%s did not open within %.3g s, so the command was stopped", e.NotReady, e.Took.Seconds())
	case e.ReadyAt != "":
		msg = fmt.Sprintf("the command ended with status %d before %s opened", e.Status, e.ReadyAt)
	case e.Status < 0:
		msg = "the command ended by a signal"
	default:
		msg = fmt.Sprintf("the command ended with status %d", e.Status)
	}
	if e.Tail != "" {
		msg += ": " + e.Tail
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Cause }

// AuditText is what the audit log keeps of an error: an *Error, where it
// appears in err's text, without its Tail; any other error as it is.
func AuditText(err error) string {
	var ce *Error
	if !errors.As(err, &ce) {
		return err.Error()
	}
	bare := *ce
	bare.Tail = ""
	before, after, found := strings.Cut(err.Error(), ce.Error())
	if !found {
		// A wrapper that rewrote the text may hold the tail anywhere.
		return bare.Error()
	}
	return before + bare.Error() + after
}

// stoppedError is a command stopped because its context ended.
type stoppedError struct {
	msg   string
	cause error
}

func (e *stoppedError) Error() string { return e.msg }
func (e *stoppedError) Unwrap() error { return e.cause }

// Process is a kept Run before command. Its methods may be called from
// any goroutine.
type Process struct {
	cmd     *exec.Cmd
	output  *tailBuffer
	started time.Time
	done    chan struct{}
	ended   time.Time // set before done closes

	mu      sync.Mutex
	stopped bool // Stop found it running

	stopOnce sync.Once
	stopErr  error
}

// Start runs s.Line without a shell, with the app's environment.
//
// Waiting (not KeepRunning), it returns once the command ended, with a
// nil *Process, and an *Error unless the status was 0. The command may
// take secretcmd.Timeout, or until ctx's deadline when that is sooner.
//
// Keeping it running, it returns once the command is ready: s.ReadyAt
// accepts a TCP connection within s.ReadyWithin, or, without ReadyAt, the
// command still runs after a second. A command that ends before then is an
// *Error; one whose address does not open is stopped.
//
// When ctx ends before then, the command is stopped and the error wraps
// ctx's error.
func Start(ctx context.Context, s Spec) (*Process, error) {
	argv, err := secretcmd.Split(s.Line)
	if err != nil {
		return nil, err
	}
	argv, err = secretcmd.ExpandHome(argv)
	if err != nil {
		return nil, err
	}
	if !s.KeepRunning {
		return nil, wait(ctx, argv)
	}
	p, err := start(argv, s.OnLine)
	if err != nil {
		return nil, err
	}
	if s.ReadyAt == "" {
		err = p.runFor(ctx, readyAfter)
	} else {
		within := s.ReadyWithin
		if within <= 0 {
			within = DefaultReadyWithin
		}
		err = p.waitOpen(ctx, s.ReadyAt, within)
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

// Run runs a Run after command line without a shell and waits for it to
// end with status 0, as Start waits for a command it does not keep.
func Run(ctx context.Context, line string) error {
	_, err := Start(ctx, Spec{Line: line})
	return err
}

func wait(ctx context.Context, argv []string) error {
	ctx, cancel := context.WithTimeout(ctx, secretcmd.Timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	limit := time.Until(deadline)
	p, err := start(argv, nil)
	if err != nil {
		return err
	}
	select {
	case <-p.done:
		if st := p.cmd.ProcessState; st != nil && st.Success() {
			return nil
		}
		return p.endError("")
	case <-ctx.Done():
		_ = p.Stop()
		if errors.Is(ctx.Err(), context.Canceled) {
			return cancelled(ctx)
		}
		return &stoppedError{
			msg:   fmt.Sprintf("the command took longer than %.3g seconds", limit.Seconds()),
			cause: ctx.Err(),
		}
	}
}

func start(argv []string, onLine func(string)) (*Process, error) {
	p := &Process{output: &tailBuffer{}, done: make(chan struct{})}
	p.cmd = exec.Command(argv[0], argv[1:]...)
	var out io.Writer = p.output
	var feed *lineFeed
	if onLine != nil {
		feed = newLineFeed(onLine)
		out = io.MultiWriter(p.output, feed)
	}
	// One writer for both keeps a single pipe, so lines interleave as printed.
	p.cmd.Stdout = out
	p.cmd.Stderr = out
	// A child that hands its pipes to a grandchild would otherwise keep Wait
	// blocked after the command ended.
	p.cmd.WaitDelay = 2 * time.Second
	ownGroup(p.cmd)
	p.started = time.Now()
	if err := p.cmd.Start(); err != nil {
		if feed != nil {
			feed.close()
		}
		return nil, &Error{Status: -1, Cause: err}
	}
	go func() {
		// The status comes from ProcessState, which Wait sets even when it
		// reports pipes left open by a grandchild.
		_ = p.cmd.Wait()
		if feed != nil {
			feed.close()
		}
		p.ended = time.Now()
		close(p.done)
	}()
	return p, nil
}

// runFor returns nil once the command has run for d without ending.
func (p *Process) runFor(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-p.done:
		return p.endError("")
	case <-ctx.Done():
		_ = p.Stop()
		return cancelled(ctx)
	case <-timer.C:
		return nil
	}
}

// waitOpen returns nil once addr accepts a TCP connection within d.
func (p *Process) waitOpen(ctx context.Context, addr string, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	tick := time.NewTicker(pollEvery)
	defer tick.Stop()
	for {
		// An address open while the command has already ended is another
		// program's, not the command's.
		select {
		case <-p.done:
			return p.endError(addr)
		default:
		}
		if opened(ctx, addr) {
			return nil
		}
		select {
		case <-p.done:
			return p.endError(addr)
		case <-ctx.Done():
			_ = p.Stop()
			return cancelled(ctx)
		case <-timer.C:
			_ = p.Stop()
			return &Error{Status: -1, NotReady: addr, Took: d}
		case <-tick.C:
		}
	}
}

func opened(ctx context.Context, addr string) bool {
	d := net.Dialer{Timeout: dialTimeout}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func cancelled(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &stoppedError{msg: "the command was stopped: the connect ran out of time", cause: ctx.Err()}
	}
	return &stoppedError{msg: "the command was cancelled", cause: ctx.Err()}
}

// endError describes how the ended command ended; readyAt is the address
// it ended before, if any.
func (p *Process) endError(readyAt string) *Error {
	status := -1
	if st := p.cmd.ProcessState; st != nil {
		status = st.ExitCode()
	}
	return &Error{Status: status, Tail: p.output.tail(), ReadyAt: readyAt, Took: p.ended.Sub(p.started)}
}

// Done closes when the command has ended, by itself or by Stop.
func (p *Process) Done() <-chan struct{} { return p.done }

// Err is nil while the command runs and after Stop ended it; once it ended
// by itself, an *Error with its status and last line.
func (p *Process) Err() error {
	select {
	case <-p.done:
	default:
		return nil
	}
	p.mu.Lock()
	stopped := p.stopped
	p.mu.Unlock()
	if stopped {
		return nil
	}
	return p.endError("")
}

// Stop ends the command and waits for it. On Unix its process group gets
// SIGTERM, then SIGKILL when anything in it still runs 2 s later. On
// Windows the command is killed, and processes it started may outlive it.
// Stop may be called more than once, and after the command ended; a
// command that ended by itself keeps its Err.
func (p *Process) Stop() error {
	p.stopOnce.Do(func() {
		select {
		case <-p.done:
			// What it started, as the ssh a wrapper script ran, may still run.
			p.stopErr = stopRest(p.cmd.Process)
			return
		default:
		}
		p.mu.Lock()
		p.stopped = true
		p.mu.Unlock()
		p.stopErr = stop(p.cmd.Process, p.done)
	})
	return p.stopErr
}

// tailBuffer keeps the last outputKept bytes a command printed, so that a
// command that prints forever does not grow it.
type tailBuffer struct {
	mu      sync.Mutex
	data    []byte
	dropped bool
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if len(p) >= outputKept {
		p = p[len(p)-outputKept:]
		b.data = b.data[:0]
		b.dropped = true
	} else if over := len(b.data) + len(p) - outputKept; over > 0 {
		b.data = append(b.data[:0], b.data[over:]...)
		b.dropped = true
	}
	b.data = append(b.data, p...)
	return n, nil
}

// tail is the last non-empty line, masked, then cut to tailShown bytes.
func (b *tailBuffer) tail() string {
	b.mu.Lock()
	text := string(b.data)
	dropped := b.dropped
	b.mu.Unlock()
	if dropped {
		// The first line kept may be the end of a token whose start was
		// dropped, too short to be masked.
		_, text, _ = strings.Cut(text, "\n")
	}
	text = strings.ToValidUTF8(text, "")
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		line = secretcmd.MaskTokens(line)
		if len(line) > tailShown {
			line = strings.ToValidUTF8(line[:tailShown], "")
		}
		return line
	}
	return ""
}

// lineFeed splits what a command prints into lines and hands them to
// onLine from its own goroutine, so a slow onLine never blocks the
// command's pipe.
type lineFeed struct {
	onLine func(string)
	wake   chan struct{}

	mu      sync.Mutex
	partial []byte
	queue   []string
	closed  bool
}

func newLineFeed(onLine func(string)) *lineFeed {
	f := &lineFeed{onLine: onLine, wake: make(chan struct{}, 1)}
	go f.deliver()
	return f
}

func (f *lineFeed) Write(p []byte) (int, error) {
	f.mu.Lock()
	f.partial = append(f.partial, p...)
	for {
		i := bytes.IndexByte(f.partial, '\n')
		if i < 0 {
			break
		}
		f.push(string(f.partial[:i]))
		f.partial = f.partial[i+1:]
	}
	if len(f.partial) > outputKept {
		f.push(string(f.partial[:outputKept]))
		f.partial = f.partial[:0]
	}
	f.mu.Unlock()
	f.signal()
	return len(p), nil
}

// push queues a line; f.mu is held.
func (f *lineFeed) push(line string) {
	line = strings.TrimSpace(strings.ToValidUTF8(line, ""))
	if line == "" || len(f.queue) >= linesQueued {
		return
	}
	f.queue = append(f.queue, line)
}

func (f *lineFeed) signal() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// close queues the unfinished last line and ends deliver once the queue
// is empty; it is called after the command's output is fully written.
func (f *lineFeed) close() {
	f.mu.Lock()
	f.push(string(f.partial))
	f.partial = nil
	f.closed = true
	f.mu.Unlock()
	f.signal()
}

func (f *lineFeed) deliver() {
	for range f.wake {
		f.mu.Lock()
		lines, closed := f.queue, f.closed
		f.queue = nil
		f.mu.Unlock()
		for _, l := range lines {
			f.onLine(secretcmd.MaskTokens(l))
		}
		if closed {
			return
		}
	}
}
