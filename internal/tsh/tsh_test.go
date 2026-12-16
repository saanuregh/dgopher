package tsh

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fixture is a testdata file without its "#" comment lines.
func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, l := range strings.SplitAfter(string(b), "\n") {
		if !strings.HasPrefix(l, "#") {
			kept = append(kept, l)
		}
	}
	return strings.Join(kept, "")
}

// A before-connect line is a Teleport tunnel when it runs tsh's proxy db,
// whatever the path to tsh and wherever the flags are.
func TestProxyDBReadsTshLines(t *testing.T) {
	for _, c := range []struct {
		line string
		ok   bool
		want Command
	}{
		{"tsh proxy db --tunnel --port 16432 --db-user app --db-name shop pg",
			true, Command{}},
		{"/usr/local/bin/tsh --proxy=tp.example.com:443 --user alice proxy db --cluster leaf pg",
			true, Command{Proxy: "tp.example.com:443", User: "alice", Cluster: "leaf"}},
		{`"C:\Program Files\Teleport\tsh.exe" --proxy tp.example.com proxy db pg`,
			true, Command{Proxy: "tp.example.com"}},
		{"TSH.EXE proxy db pg", true, Command{}},
		{"tsh proxy app grafana", false, Command{}},
		{"tsh db proxy", false, Command{}},
		{"kubectl port-forward svc/pg 5432", false, Command{}},
		{"tshx proxy db pg", false, Command{}},
		{`tsh "unclosed`, false, Command{}},
		{"", false, Command{}},
	} {
		got, ok := ProxyDB(c.line)
		if ok != c.ok {
			t.Errorf("%q: ok %v", c.line, ok)
			continue
		}
		if !ok {
			continue
		}
		got.Argv = nil
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: %+v, want %+v", c.line, got, c.want)
		}
	}
}

// fakeTsh writes a tsh that prints stdout and stderr fixtures and exits
// with code, and records its arguments.
func fakeTsh(t *testing.T, stdout, stderr string, code int) (prog, argsFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tsh is a sh script")
	}
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	out, errOut := write("out", stdout), write("err", stderr)
	script := "#!/bin/sh\n" +
		`printf '%s\n' "$@" > '` + argsFile + "'\n" +
		"cat '" + out + "'\ncat '" + errOut + "' >&2\nexit " + string(rune('0'+code)) + "\n"
	prog = filepath.Join(dir, "tsh")
	if err := os.WriteFile(prog, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return prog, argsFile
}

// Status tells signed in, expired and missing apart from what tsh status
// prints and its exit status.
func TestStatusReadsSignIn(t *testing.T) {
	until := time.Date(2026, 12, 10, 20, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name           string
		stdout, stderr string
		code           int
		want           Login
	}{
		{"signed in", fixture(t, "status-active.json"), "", 0,
			Login{LoggedIn, "https://teleport.example.com:443", "alice", "example", until}},
		{"expired", fixture(t, "status-expired.json"), fixture(t, "profile-expired.txt"), 1,
			Login{LoginExpired, "https://teleport.example.com:443", "alice", "example", until.AddDate(0, 0, -1)}},
		{"no profile", "", fixture(t, "not-logged-in.txt"), 1, Login{State: Missing}},
		{"no active profile", fixture(t, "status-no-active.json"), fixture(t, "no-active-profile.txt"), 1, Login{State: Missing}},
	} {
		prog, argsFile := fakeTsh(t, c.stdout, c.stderr, c.code)
		got, err := Status(context.Background(), Command{Proxy: "teleport.example.com", Argv: []string{prog, "proxy", "db"}})
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
		args, _ := os.ReadFile(argsFile)
		if want := "status\n--format=json\n--client\n--proxy=teleport.example.com\n"; string(args) != want {
			t.Errorf("%s: ran with %q", c.name, args)
		}
	}
}

// Any other failure is an error that keeps tsh's cause and its masked text.
func TestStatusFailureIsAnError(t *testing.T) {
	prog, _ := fakeTsh(t, "", "ERROR: boom token=abcdefghijklmnopqrstuvwxyz0123\n", 2)
	_, err := Status(context.Background(), Command{Argv: []string{prog}})
	if err == nil || !strings.Contains(err.Error(), "exit status 2") || !strings.Contains(err.Error(), "boom") ||
		strings.Contains(err.Error(), "abcdefghijklmnop") {
		t.Fatalf("got %v", err)
	}
}

// Without tsh on PATH, Status says it is not installed rather than failing.
func TestStatusWithoutTsh(t *testing.T) {
	for _, prog := range []string{"dgopher-no-such-tsh", filepath.Join(t.TempDir(), "tsh")} {
		got, err := Status(context.Background(), Command{Argv: []string{prog}})
		if err != nil || got.State != NotInstalled {
			t.Errorf("%s: %+v, %v", prog, got, err)
		}
	}
}

// Sign-in goes to the line's proxy, else the expired profile's host.
func TestLoginArgs(t *testing.T) {
	l := Login{State: LoginExpired, Proxy: "https://tp.example.com:443", User: "alice"}
	for _, c := range []struct {
		c    Command
		want []string
	}{
		{Command{Proxy: "tp.other.com", User: "bob", Argv: []string{"/opt/tsh"}},
			[]string{"/opt/tsh", "login", "--proxy=tp.other.com", "--user=bob"}},
		{Command{Argv: []string{"tsh"}}, []string{"tsh", "login", "--proxy=tp.example.com:443"}},
	} {
		if got := LoginArgs(c.c, l); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: %q", c.c, got)
		}
	}
	if got := LoginArgs(Command{}, Login{}); !reflect.DeepEqual(got, []string{"tsh", "login"}) {
		t.Errorf("empty: %q", got)
	}
}

// The texts tsh prints are recognised line by line, as the app reads them.
func TestRecognisesTshTexts(t *testing.T) {
	const url = "http://127.0.0.1:51234/f1b2c3d4-0000-4000-8000-000000000000"
	for _, name := range []string{"sso-browser.txt", "sso-no-browser.txt"} {
		var found []string
		for _, line := range strings.Split(fixture(t, name), "\n") {
			if u, ok := LoginURL(line); ok {
				found = append(found, u)
			}
		}
		if !reflect.DeepEqual(found, []string{url}) {
			t.Errorf("%s: %q", name, found)
		}
	}
	// tsh ends the link's line with \r\n (lib/client/sso/redirector.go).
	if u, ok := LoginURL(" " + url + "\r"); !ok || u != url {
		t.Errorf("a \\r\\n line: %q", u)
	}
	for _, line := range strings.Split(strings.TrimSpace(fixture(t, "mfa-tap.txt")), "\n") {
		if !MFAPrompt(line) {
			t.Errorf("MFAPrompt(%q) is false", line)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(fixture(t, "mfa-otp-refused.txt")), "\n") {
		if !OTPRefusedForMFA(line) || MFAPrompt(line) {
			t.Errorf("OTPRefusedForMFA(%q) false, or taken for a touch", line)
		}
	}
	if OTPRefusedForMFA("Tap any security key") {
		t.Error("a touch read as the refusal")
	}
	if MFAPrompt("Tap your security key to complete login") {
		t.Error("the second touch is not a new prompt")
	}
	if !PasswordNeedsTerminal(fixture(t, "password-no-terminal.txt")) {
		t.Error("PasswordNeedsTerminal missed the fixture")
	}
	for _, c := range []struct {
		text string
		out  bool
	}{
		{fixture(t, "not-logged-in.txt"), true},
		{fixture(t, "no-active-profile.txt"), true},
		{fixture(t, "profile-expired.txt"), true},
		{"ERROR: x509: certificate has expired or is not yet valid", true},
		{"ERROR: connection refused", false},
		{"session expired", false},
	} {
		if got := Expired(c.text); got != c.out {
			t.Errorf("Expired(%q) = %v", c.text, got)
		}
	}
}

func TestProxyDBSkipsFlagValues(t *testing.T) {
	for _, c := range []struct {
		line string
		ok   bool
		want Command
	}{
		{"tsh --cluster proxy db", false, Command{}},
		{"tsh --user proxy db", false, Command{}},
		{"tsh --proxy proxy db", false, Command{}},
		{"tsh --proxy=proxy db", false, Command{}},
		{"tsh --user --proxy tp.example.com proxy db pg",
			true, Command{User: "--proxy"}},
		{"tsh --cluster --user alice proxy db pg",
			true, Command{Cluster: "--user"}},
		{"tsh --proxy --cluster leaf proxy db pg",
			true, Command{Proxy: "--cluster"}},
		{"tsh --proxy tp.example.com --user alice proxy db --cluster leaf pg",
			true, Command{Proxy: "tp.example.com", User: "alice", Cluster: "leaf"}},
	} {
		got, ok := ProxyDB(c.line)
		if ok != c.ok {
			t.Errorf("%q: ok = %v, want %v (got %+v)", c.line, ok, c.ok, got)
			continue
		}
		if !ok {
			continue
		}
		got.Argv = nil
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %+v, want %+v", c.line, got, c.want)
		}
	}
}

func TestStatusCapsOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake tsh is a sh script")
	}

	t.Run("stdout cap", func(t *testing.T) {
		dir := t.TempDir()
		prog := filepath.Join(dir, "tsh")
		body := fixture(t, "status-active.json")
		script := "#!/bin/sh\n" +
			"printf '%s' '" + strings.TrimSpace(body) + "'\n" +
			"head -c 1200000 /dev/zero | tr '\\0' ' '\n"
		if err := os.WriteFile(prog, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		_, err := Status(context.Background(), Command{Argv: []string{prog}})
		if err == nil {
			t.Fatal("expected error for oversized stdout, got nil")
		}
	})

	t.Run("stderr cap", func(t *testing.T) {
		dir := t.TempDir()
		prog := filepath.Join(dir, "tsh")
		// Short tokens keep MaskTokens from collapsing the entire output.
		chunk := strings.Repeat("err x ", 20000) // 120 KiB
		errFile := filepath.Join(dir, "err")
		if err := os.WriteFile(errFile, []byte(chunk), 0o600); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\ncat '" + errFile + "' >&2\nexit 2\n"
		if err := os.WriteFile(prog, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		_, err := Status(context.Background(), Command{Argv: []string{prog}})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		const maxErrLen = 64<<10 + 256
		if len(err.Error()) > maxErrLen {
			t.Fatalf("stderr error len = %d, want <= %d", len(err.Error()), maxErrLen)
		}
	})

	t.Run("WaitDelay bounds inherited pipes", func(t *testing.T) {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "sleep.pid")
		prog := filepath.Join(dir, "tsh")
		script := "#!/bin/sh\nsleep 6 &\necho $! > '" + pidFile + "'\nexit 1\n"
		if err := os.WriteFile(prog, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if b, err := os.ReadFile(pidFile); err == nil {
				if pid := strings.TrimSpace(string(b)); pid != "" {
					_ = exec.Command("kill", "-9", pid).Run()
				}
			}
		})
		start := time.Now()
		_, err := Status(context.Background(), Command{Argv: []string{prog}})
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected error when child exits 1 with grandchild holding pipe")
		}
		if elapsed > 4500*time.Millisecond {
			t.Fatalf("Status took %v, want bounded by WaitDelay", elapsed)
		}
	})
}
