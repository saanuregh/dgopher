package secretcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSplit(t *testing.T) {
	tests := []struct {
		line    string
		want    []string
		wantErr bool
	}{
		{`op read "op://Prod/pg/password"`, []string{"op", "read", "op://Prod/pg/password"}, false},
		{"a\tb\nc  d", []string{"a", "b", "c", "d"}, false},
		{`'a "b" \c'`, []string{`a "b" \c`}, false},
		{`"a \" \\ \$ \` + "`" + ` \n"`, []string{"a \" \\ $ ` \\n"}, false},
		{`a\ b\"c`, []string{`a b"c`}, false},
		{`a"b c"`, []string{"ab c"}, false},
		{`x '' y`, []string{"x", "", "y"}, false},
		{`echo $HOME * ; | $(id)`, []string{"echo", "$HOME", "*", ";", "|", "$(id)"}, false},
		{`echo "abc`, nil, true},
		{`echo 'abc`, nil, true},
		{`echo abc\`, nil, true},
		{"", nil, true},
		{" \t\n", nil, true},
	}
	for _, tt := range tests {
		got, err := Split(tt.line)
		if (err != nil) != tt.wantErr {
			t.Errorf("Split(%q) error = %v, wantErr %v", tt.line, err, tt.wantErr)
			continue
		}
		if !tt.wantErr && !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Split(%q) = %q, want %q", tt.line, got, tt.want)
		}
	}
}

func skipWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh and printf")
	}
}

func TestRunTrimsOneNewline(t *testing.T) {
	skipWindows(t)
	got, err := Run(context.Background(), `printf 'pw\n\n'`)
	if err != nil || got != "pw\n" {
		t.Fatalf("Run = %q, %v; want %q", got, err, "pw\n")
	}
}

func TestRunErrorHidesStdout(t *testing.T) {
	skipWindows(t)
	_, err := Run(context.Background(), `sh -c 'printf secret; echo oops >&2; exit 3'`)
	if err == nil {
		t.Fatal("want an error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "oops") || !strings.Contains(msg, "3") || strings.Contains(msg, "secret") {
		t.Fatalf("error = %q", msg)
	}
}

// What a failing command printed to stderr is in its error, for the user
// to see, and out of the text the audit log keeps.
func TestCommandErrorAuditText(t *testing.T) {
	skipWindows(t)
	_, err := Run(context.Background(), `sh -c 'echo refused hunter2 >&2; exit 3'`)
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Status != 3 || !strings.Contains(ce.Stderr, "hunter2") || !strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error %#v", err)
	}
	for wrapped, want := range map[error]string{
		fmt.Errorf("the password command failed: %w", err): "the password command failed (exit 3)",
		fmt.Errorf("AWS IAM (RDS, Aurora): %w", err):       "AWS IAM (RDS, Aurora): sh failed (exit 3)",
		err:                        "sh failed (exit 3)",
		errors.New("no such host"): "no such host",
	} {
		if got := AuditText(wrapped); got != want {
			t.Errorf("AuditText(%q) = %q, want %q", wrapped, got, want)
		}
	}
}

func TestRunTimeout(t *testing.T) {
	skipWindows(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Run(ctx, "sleep 5")
	if err == nil {
		t.Fatal("want an error")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("Run took %v", d)
	}
}

func TestRunNoShell(t *testing.T) {
	skipWindows(t)
	got, err := Run(context.Background(), "echo a; echo b")
	if err != nil || got != "a; echo b" {
		t.Fatalf("Run = %q, %v", got, err)
	}
}

func TestRunEmptyOutput(t *testing.T) {
	skipWindows(t)
	_, err := Run(context.Background(), `printf '\n'`)
	if err == nil || !strings.Contains(err.Error(), "printed nothing") {
		t.Fatalf("error = %v", err)
	}
}

func TestRunTooMuchOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	_, err := Run(context.Background(), `sh -c 'head -c 200000 /dev/zero | tr "\0" x'`)
	if err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Fatalf("got %v", err)
	}
}

// A command the caller cancels says it was cancelled, not that it took
// too long.
func TestRunCancelledByCaller(t *testing.T) {
	skipWindows(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err := Run(ctx, "sleep 5")
	if err == nil || err.Error() != "the command was cancelled" {
		t.Fatalf("error %v", err)
	}
}

func TestFormatStderr(t *testing.T) {
	t.Run("token straddling byte 300 is masked", func(t *testing.T) {
		token := "0123456789abcdefghij0123456789"
		prefix := strings.Repeat("a ", 145) // 290 bytes
		got := formatStderr([]byte(prefix+token), false)
		if strings.Contains(got, "0123456789") {
			t.Fatalf("token leaked across byte 300: %q", got)
		}
		if !strings.Contains(got, hiddenToken) {
			t.Fatalf("expected %q in %q", hiddenToken, got)
		}
		if len(got) > stderrShown {
			t.Fatalf("len = %d, want <= %d", len(got), stderrShown)
		}
	})

	t.Run("truncation does not split [hidden]", func(t *testing.T) {
		token := "0123456789abcdefghij0123456789"
		prefix := strings.Repeat("a ", 147) + "x " // 296 bytes, so [hidden] spans 296..304
		got := formatStderr([]byte(prefix+token), false)
		if strings.Contains(got, "0123456789") {
			t.Fatalf("token leaked: %q", got)
		}
		if strings.Contains(got, "[") {
			t.Fatalf("partial [hidden] marker left in %q", got)
		}
		if len(got) > stderrShown {
			t.Fatalf("len = %d, want <= %d", len(got), stderrShown)
		}
	})

	t.Run("multi-byte UTF-8 rune at byte 300", func(t *testing.T) {
		prefix := strings.Repeat("a ", 149) + "x" // 299 bytes
		got := formatStderr([]byte(prefix+"é tail"), false)
		if !utf8.ValidString(got) {
			t.Fatalf("invalid UTF-8: %q", got)
		}
		if len(got) > stderrShown {
			t.Fatalf("len = %d, want <= %d", len(got), stderrShown)
		}
		if strings.HasSuffix(got, "é") {
			t.Fatalf("expected rune crossing byte 300 to be excluded: %q", got)
		}
	})

	t.Run("leading whitespace past 300 bytes", func(t *testing.T) {
		token := "secretToken0123456789abcdef"
		raw := strings.Repeat(" \t\n", 150) + "denied: " + token
		got := formatStderr([]byte(raw), false)
		if got != "denied: [hidden]" {
			t.Fatalf("got %q, want %q", got, "denied: [hidden]")
		}
	})

	t.Run("overflow masks trailing token fragment", func(t *testing.T) {
		raw := strings.Repeat(" ", outputLimit-10) + "secret1234"
		got := formatStderr([]byte(raw), true)
		if strings.Contains(got, "secret1234") {
			t.Fatalf("overflow fragment leaked: %q", got)
		}
		if got != hiddenToken {
			t.Fatalf("got %q, want %q", got, hiddenToken)
		}
	})
}

func TestRunStderrMaskingOrder(t *testing.T) {
	skipWindows(t)
	token := "secretToken0123456789abcdef"
	cmd := fmt.Sprintf(`sh -c 'printf "%%400s%%s\n" "" "denied: %s" >&2; exit 2'`, token)
	_, err := Run(context.Background(), cmd)
	var ce *CommandError
	if !errors.As(err, &ce) {
		t.Fatalf("expected CommandError, got %v", err)
	}
	if ce.Stderr != "denied: [hidden]" {
		t.Fatalf("Stderr = %q, want %q", ce.Stderr, "denied: [hidden]")
	}
}

func TestSecretCmdSplitCRAndProcessGroup(t *testing.T) {
	t.Run("Split treats CR as whitespace outside quotes", func(t *testing.T) {
		got, err := Split("a\r\nb\rc")
		if err != nil {
			t.Fatalf("Split: %v", err)
		}
		if want := []string{"a", "b", "c"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("Split = %q, want %q", got, want)
		}
		if _, err := Split(" \t\r\n"); err == nil {
			t.Fatal("Split of whitespace-only with CR should fail")
		}
		for _, in := range []string{"'a\rb'", "\"a\rb\""} {
			got, err := Split(in)
			if err != nil || !reflect.DeepEqual(got, []string{"a\rb"}) {
				t.Fatalf("Split(%q) = %q, %v; want [\"a\\rb\"]", in, got, err)
			}
		}
	})

	t.Run("cancelling kills process group", func(t *testing.T) {
		skipWindows(t)
		pidFile := filepath.Join(t.TempDir(), "child.pid")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		done := make(chan error, 1)
		go func() {
			_, err := Run(ctx, fmt.Sprintf(`sh -c 'sleep 30 & echo $! > %q; wait'`, pidFile))
			done <- err
		}()

		var pidStr string
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(pidFile); err == nil {
				s := strings.TrimSpace(string(b))
				if n, err := strconv.Atoi(s); err == nil && n > 0 {
					pidStr = s
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		if pidStr == "" {
			cancel()
			<-done
			t.Fatal("grandchild pid file was not written")
		}
		t.Cleanup(func() {
			_ = exec.Command("kill", "-9", pidStr).Run()
		})

		cancel()
		err := <-done
		if err == nil || err.Error() != "the command was cancelled" {
			t.Fatalf("Run error = %v, want cancellation error", err)
		}

		// Wait briefly for the kernel to reap the killed grandchild.
		alive := true
		reapDeadline := time.Now().Add(1 * time.Second)
		for time.Now().Before(reapDeadline) {
			if exec.Command("kill", "-0", pidStr).Run() != nil {
				alive = false
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if alive {
			t.Fatalf("grandchild pid %s survived cancellation", pidStr)
		}
	})
}
