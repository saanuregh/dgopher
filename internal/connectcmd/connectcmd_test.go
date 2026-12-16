package connectcmd_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"dgopher/internal/connectcmd"
	"dgopher/internal/testutil"
)

// helperEnv makes the test binary act as the command under test, with the
// behaviour named by its arguments, so the tests need no shell and run on
// Windows too.
const helperEnv = "DGOPHER_CONNECTCMD_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) != "" {
		os.Exit(helper(os.Args[1:]))
	}
	os.Exit(testutil.Main(m))
}

func helper(args []string) int {
	switch args[0] {
	case "exit": // exit STATUS [MESSAGE]: prints MESSAGE to stderr
		if len(args) > 2 {
			fmt.Fprintln(os.Stderr, args[2])
		}
		return atoi(args[1])
	case "exit-after": // exit-after DURATION STATUS MESSAGE
		time.Sleep(duration(args[1]))
		fmt.Fprintln(os.Stderr, args[3])
		return atoi(args[2])
	case "noisy-exit": // much output, a long token on the last line, then status 2
		filler := strings.Repeat("filler output line\n", 600)
		fmt.Print("first line, should never be shown\n" + filler)
		fmt.Fprint(os.Stderr, "login failed for token ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789\n\n")
		return 2
	case "listen": // listen ADDR DELAY: listens on ADDR after DELAY, then sleeps
		time.Sleep(duration(args[2]))
		ln, err := net.Listen("tcp", args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 9
		}
		defer func() { _ = ln.Close() }()
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				_ = c.Close()
			}
		}()
		time.Sleep(time.Hour)
	case "sleep": // sleep [PIDFILE]
		writePid(args[1:])
		time.Sleep(time.Hour)
	case "ignore-term": // ignore-term PIDFILE: survives SIGTERM
		signal.Ignore(syscall.SIGTERM)
		writePid(args[1:])
		time.Sleep(time.Hour)
	case "spawn": // spawn PIDFILE: starts a sleeping child in its group, writing the child's pid
		child := exec.Command(os.Args[0], "sleep")
		child.Env = append(os.Environ(), helperEnv+"=1")
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 9
		}
		writePid([]string{args[1], strconv.Itoa(child.Process.Pid)})
		time.Sleep(time.Hour)
	case "spawn-exit": // spawn-exit PIDFILE: as spawn, then ends with status 0 after 1.5 s
		child := exec.Command(os.Args[0], "sleep")
		child.Env = append(os.Environ(), helperEnv+"=1")
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 9
		}
		writePid([]string{args[1], strconv.Itoa(child.Process.Pid)})
		time.Sleep(1500 * time.Millisecond)
		return 0
	case "print-lines": // three lines on stdout and stderr, a token among them, then sleeps
		fmt.Println("  listening on 127.0.0.1:16432  ")
		fmt.Fprintln(os.Stderr, "token ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
		fmt.Print("\nTap any security key")
		time.Sleep(time.Hour)
	case "print-forever":
		for i := 0; ; i++ {
			fmt.Printf("line %d\n", i)
			time.Sleep(time.Millisecond)
		}
	}
	return 99
}

func writePid(args []string) {
	if len(args) == 0 {
		return
	}
	pid := strconv.Itoa(os.Getpid())
	if len(args) > 1 {
		pid = args[1]
	}
	if err := os.WriteFile(args[0]+".tmp", []byte(pid), 0o600); err == nil {
		_ = os.Rename(args[0]+".tmp", args[0])
	}
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func duration(s string) time.Duration {
	d, _ := time.ParseDuration(s)
	return d
}

// line is the command line that runs this test binary as a helper.
func line(t *testing.T, args ...string) string {
	t.Helper()
	t.Setenv(helperEnv, "1")
	words := []string{quote(os.Args[0])}
	for _, a := range args {
		words = append(words, quote(a))
	}
	return strings.Join(words, " ")
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func readPid(t *testing.T, file string) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(file); err == nil {
			return atoi(string(b))
		}
	}
	t.Fatalf("no pid in %s", file)
	return 0
}

// waitGone fails unless the process pid ends soon. It checks nothing on
// Windows, where a pid cannot be probed without a handle.
func waitGone(t *testing.T, pid int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if !alive(pid) {
			return
		}
	}
	t.Errorf("process %d still runs", pid)
}

func alive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}

func stopOnCleanup(t *testing.T, p *connectcmd.Process) {
	t.Cleanup(func() {
		if p != nil {
			_ = p.Stop()
		}
	})
}

func asError(t *testing.T, err error) *connectcmd.Error {
	t.Helper()
	var ce *connectcmd.Error
	if !errors.As(err, &ce) {
		t.Fatalf("want a *connectcmd.Error, got %T %v", err, err)
	}
	return ce
}

// A command that is waited for returns no process once it ends with status 0.
func TestStartWaitsForEnd(t *testing.T) {
	began := time.Now()
	p, err := connectcmd.Start(context.Background(), connectcmd.Spec{Line: line(t, "exit-after", "300ms", "0", "done")})
	if err != nil || p != nil {
		t.Fatalf("Start: %v, %v", p, err)
	}
	if took := time.Since(began); took < 300*time.Millisecond {
		t.Errorf("returned after %v, before the command ended", took)
	}
}

// A waited-for command that fails gives its status and last line, and the
// audit text only its status.
func TestStartWaitFailsWithStatusAndTail(t *testing.T) {
	_, err := connectcmd.Start(context.Background(), connectcmd.Spec{Line: line(t, "exit", "3", "no such context")})
	ce := asError(t, err)
	if ce.Status != 3 || ce.Tail != "no such context" {
		t.Errorf("status %d, tail %q", ce.Status, ce.Tail)
	}
	if got, want := err.Error(), "the command ended with status 3: no such context"; got != want {
		t.Errorf("message %q, want %q", got, want)
	}
	wrapped := fmt.Errorf("Run before failed: %w", err)
	if got, want := connectcmd.AuditText(wrapped), "Run before failed: the command ended with status 3"; got != want {
		t.Errorf("audit text %q, want %q", got, want)
	}
}

// A waited-for command that runs past the context's deadline is stopped.
func TestStartWaitTimesOut(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err := connectcmd.Start(ctx, connectcmd.Spec{Line: line(t, "sleep", pidFile)})
	if err == nil || !strings.Contains(err.Error(), "took longer than") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	waitGone(t, readPid(t, pidFile))
}

// A kept command is ready once its address accepts a connection, and fails
// when it ends before that.
func TestStartReadyAtPort(t *testing.T) {
	addr := freeAddr(t)
	began := time.Now()
	p, err := connectcmd.Start(context.Background(), connectcmd.Spec{
		Line: line(t, "listen", addr, "300ms"), KeepRunning: true, ReadyAt: addr,
	})
	stopOnCleanup(t, p)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took < 300*time.Millisecond {
		t.Errorf("ready after %v, before it listened", took)
	}
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("the address is not open after Start: %v", err)
	}
	_ = c.Close()
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}

	addr = freeAddr(t)
	_, err = connectcmd.Start(context.Background(), connectcmd.Spec{
		Line: line(t, "exit", "2", "port in use"), KeepRunning: true, ReadyAt: addr,
	})
	ce := asError(t, err)
	if ce.Status != 2 || ce.NotReady != "" {
		t.Errorf("status %d, not ready %q", ce.Status, ce.NotReady)
	}
	if got, want := err.Error(), "the command ended with status 2 before "+addr+" opened: port in use"; got != want {
		t.Errorf("message %q, want %q", got, want)
	}
}

// A kept command whose address does not open in time is stopped.
func TestStartReadyTimeoutStops(t *testing.T) {
	addr := freeAddr(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	_, err := connectcmd.Start(context.Background(), connectcmd.Spec{
		Line: line(t, "sleep", pidFile), KeepRunning: true, ReadyAt: addr, ReadyWithin: 500 * time.Millisecond,
	})
	ce := asError(t, err)
	if ce.NotReady != addr {
		t.Errorf("not ready %q, want %q", ce.NotReady, addr)
	}
	if got, want := err.Error(), addr+" did not open within 0.5 s, so the command was stopped"; got != want {
		t.Errorf("message %q, want %q", got, want)
	}
	if got := connectcmd.AuditText(err); got != err.Error() {
		t.Errorf("audit text %q", got)
	}
	waitGone(t, readPid(t, pidFile))
}

// Without an address, a kept command is ready once it has run for a second.
func TestStartReadyAfterOneSecond(t *testing.T) {
	began := time.Now()
	p, err := connectcmd.Start(context.Background(), connectcmd.Spec{Line: line(t, "sleep"), KeepRunning: true})
	stopOnCleanup(t, p)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took < time.Second {
		t.Errorf("ready after %v", took)
	}
	select {
	case <-p.Done():
		t.Fatal("Done closed while the command runs")
	default:
	}

	began = time.Now()
	_, err = connectcmd.Start(context.Background(), connectcmd.Spec{Line: line(t, "exit", "4", "bad flag"), KeepRunning: true})
	ce := asError(t, err)
	if ce.Status != 4 || ce.Tail != "bad flag" {
		t.Errorf("status %d, tail %q", ce.Status, ce.Tail)
	}
	if took := time.Since(began); took >= time.Second {
		t.Errorf("failed after %v, not when the command ended", took)
	}
}

// A kept command that ends by itself closes Done, and Err says how it ended.
func TestKeptCommandEndsByItself(t *testing.T) {
	p, err := connectcmd.Start(context.Background(), connectcmd.Spec{
		Line: line(t, "exit-after", "1500ms", "7", "tunnel closed"), KeepRunning: true,
	})
	stopOnCleanup(t, p)
	if err != nil {
		t.Fatal(err)
	}
	if p.Err() != nil {
		t.Errorf("Err while running: %v", p.Err())
	}
	select {
	case <-p.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("Done did not close")
	}
	ce := asError(t, p.Err())
	if ce.Status != 7 || ce.Tail != "tunnel closed" || ce.Took < 1500*time.Millisecond {
		t.Errorf("status %d, tail %q, took %v", ce.Status, ce.Tail, ce.Took)
	}
	if err := p.Stop(); err != nil {
		t.Errorf("Stop after the end: %v", err)
	}
	if p.Err() == nil {
		t.Error("Stop after the end cleared Err")
	}
}

// OnLine gets each line a kept command prints, from stdout and stderr,
// trimmed and with tokens masked; the unfinished last line comes once the
// command ends.
func TestOnLineGetsMaskedLines(t *testing.T) {
	got := make(chan string, 10)
	p, err := connectcmd.Start(context.Background(), connectcmd.Spec{
		Line: line(t, "print-lines"), KeepRunning: true,
		OnLine: func(l string) { got <- l },
	})
	stopOnCleanup(t, p)
	if err != nil {
		t.Fatal(err)
	}
	next := func() string {
		select {
		case l := <-got:
			return l
		case <-time.After(10 * time.Second):
			t.Fatal("no line")
			return ""
		}
	}
	for _, want := range []string{"listening on 127.0.0.1:16432", "token [hidden]"} {
		if l := next(); l != want {
			t.Errorf("got %q, want %q", l, want)
		}
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if l := next(); l != "Tap any security key" {
		t.Errorf("last line %q", l)
	}
}

// Stop ends the command's whole process group.
func TestStopKillsGroup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows stops only the command itself")
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	p, err := connectcmd.Start(context.Background(), connectcmd.Spec{Line: line(t, "spawn", pidFile), KeepRunning: true})
	stopOnCleanup(t, p)
	if err != nil {
		t.Fatal(err)
	}
	child := readPid(t, pidFile)
	if !alive(child) {
		t.Fatal("the child is not running")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	waitGone(t, child)
}

// Stop ends what a kept command left running when it ended by itself,
// as the ssh a wrapper script started.
func TestStopEndsWhatAnEndedCommandLeft(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows stops only the command itself")
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	p, err := connectcmd.Start(context.Background(), connectcmd.Spec{Line: line(t, "spawn-exit", pidFile), KeepRunning: true})
	stopOnCleanup(t, p)
	if err != nil {
		t.Fatal(err)
	}
	child := readPid(t, pidFile)
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the command did not end")
	}
	if !alive(child) {
		t.Fatal("the child ended with the command")
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	waitGone(t, child)
}

// A command that ignores SIGTERM is killed after the grace period.
func TestStopKillsAfterGrace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows kills at once")
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	p, err := connectcmd.Start(context.Background(), connectcmd.Spec{Line: line(t, "ignore-term", pidFile), KeepRunning: true})
	stopOnCleanup(t, p)
	if err != nil {
		t.Fatal(err)
	}
	pid := readPid(t, pidFile)
	began := time.Now()
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took < 2*time.Second || took > 6*time.Second {
		t.Errorf("Stop took %v", took)
	}
	waitGone(t, pid)
}

// Stop may be called at once from several goroutines and again later; after
// it, Err is nil.
func TestStopIdempotent(t *testing.T) {
	p, err := connectcmd.Start(context.Background(), connectcmd.Spec{Line: line(t, "print-forever"), KeepRunning: true})
	stopOnCleanup(t, p)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if err := p.Stop(); err != nil {
				t.Error(err)
			}
			_ = p.Err()
		})
	}
	wg.Wait()
	select {
	case <-p.Done():
	default:
		t.Fatal("Done is open after Stop")
	}
	if err := p.Stop(); err != nil {
		t.Error(err)
	}
	if p.Err() != nil {
		t.Errorf("Err after Stop: %v", p.Err())
	}
}

// Run waits for the after command and reports how it failed.
func TestRunAfter(t *testing.T) {
	if err := connectcmd.Run(context.Background(), line(t, "exit-after", "100ms", "0", "")); err != nil {
		t.Fatal(err)
	}
	ce := asError(t, connectcmd.Run(context.Background(), line(t, "exit", "5", "cleanup failed")))
	if ce.Status != 5 || ce.Tail != "cleanup failed" {
		t.Errorf("status %d, tail %q", ce.Status, ce.Tail)
	}
	err := connectcmd.Run(context.Background(), quote(filepath.Join(t.TempDir(), "missing")))
	ce = asError(t, err)
	if ce.Cause == nil || !strings.HasPrefix(err.Error(), "the command could not start: ") {
		t.Errorf("got %v", err)
	}
	if err := connectcmd.Run(context.Background(), "  "); err == nil {
		t.Error("an empty line ran")
	}
}

// Only the masked last line of the output reaches the error.
func TestOutputNeverInError(t *testing.T) {
	_, err := connectcmd.Start(context.Background(), connectcmd.Spec{Line: line(t, "noisy-exit")})
	ce := asError(t, err)
	if want := "login failed for token [hidden]"; ce.Tail != want {
		t.Errorf("tail %q, want %q", ce.Tail, want)
	}
	for _, leaked := range []string{"ABCDEFGHIJ", "filler", "first line"} {
		if strings.Contains(err.Error(), leaked) {
			t.Errorf("the error has %q: %v", leaked, err)
		}
	}
	if strings.Contains(connectcmd.AuditText(err), "login") {
		t.Errorf("the audit text has the tail: %s", connectcmd.AuditText(err))
	}
}

// Cancelling the context while waiting for readiness stops the command.
func TestStartCancelled(t *testing.T) {
	for _, keep := range []bool{true, false} {
		pidFile := filepath.Join(t.TempDir(), "pid")
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			for {
				if _, err := os.Stat(pidFile); err == nil {
					cancel()
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
		}()
		p, err := connectcmd.Start(ctx, connectcmd.Spec{Line: line(t, "sleep", pidFile), KeepRunning: keep, ReadyAt: freeAddr(t)})
		cancel()
		if p != nil || err == nil || err.Error() != "the command was cancelled" || !errors.Is(err, context.Canceled) {
			t.Errorf("keep %v: got %v, %v", keep, p, err)
		}
		waitGone(t, readPid(t, pidFile))
	}
}
