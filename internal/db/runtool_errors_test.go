package db

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRunToolWrapsLookPathError(t *testing.T) {
	err := RunTool(context.Background(), ToolRun{Argv: []string{"dgopher-no-such-tool"}}, func(string) {})
	if !errors.Is(err, exec.ErrNotFound) || !strings.Contains(err.Error(), "dgopher-no-such-tool is not installed, or not on the PATH") {
		t.Fatalf("got %v", err)
	}
}

// A stderr line longer than the scanner's default buffer, followed by more
// than a pipe holds, neither stops the reading nor blocks the tool.
func TestRunToolReadsLongStderrLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake tools are shell scripts")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	script := `head -c 200000 /dev/zero | tr '\0' x >&2; echo >&2; i=0; while [ $i -lt 2000 ]; do echo "progress line $i of many to fill the pipe" >&2; i=$((i+1)); done; echo done >&2`
	var lines []string
	err := RunTool(ctx, ToolRun{Argv: []string{"sh", "-c", script}}, func(l string) { lines = append(lines, l) })
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) == 0 || len(lines[0]) != 200000 || lines[len(lines)-1] != "done" {
		t.Fatalf("got %d lines", len(lines))
	}
}

func TestRollbackFailureKeepsBothErrors(t *testing.T) {
	applyErr := errors.New("duplicate key")
	rollbackErr := errors.New("connection reset")
	err := withRollbackFailure(applyErr, rollbackErr)
	if !errors.Is(err, applyErr) || !errors.Is(err, rollbackErr) {
		t.Fatalf("got %v", err)
	}
	if err.Error() != "duplicate key\nThe rollback failed too: connection reset" {
		t.Fatalf("message changed: %q", err.Error())
	}
}
