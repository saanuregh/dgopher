// Package tsh reads Teleport's tsh: which before-connect lines run
// `tsh proxy db`, whether the user is signed in, and what `tsh login` and
// the tunnel print. Texts are Teleport v18.11.10's.
package tsh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"dgopher/internal/secretcmd"
)

const (
	// statusTimeout bounds `tsh status` when ctx has no deadline; with
	// --client it reads only local files.
	statusTimeout  = 10 * time.Second
	statusOutLimit = 1 << 20  // 1 MiB
	statusErrLimit = 64 << 10 // 64 KiB
)

// Command is a before-connect line that runs `tsh … proxy db …`.
type Command struct {
	Proxy, User, Cluster string
	Argv                 []string
}

// ProxyDB reports whether line runs `tsh proxy db`, and the --proxy,
// --user and --cluster it passes.
func ProxyDB(line string) (Command, bool) {
	argv, err := secretcmd.Split(line)
	if err != nil || len(argv) == 0 {
		return Command{}, false
	}
	// Split on both separators: a project file written on Windows may be
	// opened elsewhere.
	prog := argv[0][strings.LastIndexAny(argv[0], `/\`)+1:]
	prog = strings.TrimSuffix(strings.ToLower(prog), ".exe")
	if prog != "tsh" {
		return Command{}, false
	}
	c := Command{Argv: argv}
	proxyDB := false
	for i := 1; i < len(argv); i++ {
		w := argv[i]
		if w == "proxy" && i+1 < len(argv) && argv[i+1] == "db" {
			proxyDB = true
			i++
			continue
		}
		var dst *string
		flag, val, hasEq := strings.Cut(w, "=")
		switch flag {
		case "--proxy":
			dst = &c.Proxy
		case "--user":
			dst = &c.User
		case "--cluster":
			dst = &c.Cluster
		}
		if dst != nil {
			if hasEq {
				*dst = val
			} else if i+1 < len(argv) {
				*dst = argv[i+1]
				i++
			}
		}
	}
	return c, proxyDB
}

// LoginState is what `tsh status` says of the user's sign-in.
type LoginState int

const (
	LoggedIn LoginState = iota
	// LoginExpired is a profile whose certificate expired. It is not named
	// Expired, which is the function reading a tunnel's text.
	LoginExpired
	Missing      // no profile, or none active
	NotInstalled // tsh is not on PATH
)

// Login is the active profile `tsh status` printed.
type Login struct {
	State      LoginState
	Proxy      string // profile_url, as https://teleport.example.com:443
	User       string
	Cluster    string
	ValidUntil time.Time
}

// profile is the part of tsh's profileInfo (tool/tsh/common/tsh.go) read here.
type profile struct {
	ProxyURL   string    `json:"profile_url"`
	Username   string    `json:"username"`
	Cluster    string    `json:"cluster"`
	ValidUntil time.Time `json:"valid_until"`
}

type statusJSON struct {
	Active   *profile  `json:"active"`
	Profiles []profile `json:"profiles"`
}

// Status runs `tsh status --format=json --client` without a shell. tsh
// prints the JSON before it checks expiry, so an expired profile ends with
// status 1 and the JSON; no profile ends with status 1 and only stderr.
func Status(ctx context.Context, c Command) (Login, error) {
	if len(c.Argv) == 0 {
		return Login{}, errors.New("tsh status: no program")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, statusTimeout)
		defer cancel()
	}
	prog, err := secretcmd.ExpandHome(c.Argv[:1])
	if err != nil {
		return Login{}, err
	}
	args := []string{"status", "--format=json", "--client"}
	if c.Proxy != "" {
		args = append(args, "--proxy="+c.Proxy)
	}
	cmd := exec.CommandContext(ctx, prog[0], args...)
	stdout := secretcmd.CappedBuffer{Limit: statusOutLimit}
	stderr := secretcmd.CappedBuffer{Limit: statusErrLimit}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// A child that hands its pipes to a grandchild would otherwise keep Wait blocked after the kill.
	cmd.WaitDelay = 2 * time.Second
	runErr := cmd.Run()
	if errors.Is(runErr, exec.ErrNotFound) || errors.Is(runErr, fs.ErrNotExist) {
		return Login{State: NotInstalled}, nil
	}
	var exitErr *exec.ExitError
	if runErr != nil && (!errors.As(runErr, &exitErr) || ctx.Err() != nil) {
		return Login{}, fmt.Errorf("tsh status: %w", runErr)
	}
	if stdout.Overflow {
		return Login{}, errors.New("tsh status output exceeded 1 MiB")
	}
	var st statusJSON
	jsonErr := json.Unmarshal(stdout.Data, &st)
	if jsonErr == nil && st.Active != nil {
		l := Login{
			State:      LoggedIn,
			Proxy:      st.Active.ProxyURL,
			User:       st.Active.Username,
			Cluster:    st.Active.Cluster,
			ValidUntil: st.Active.ValidUntil,
		}
		if runErr != nil {
			l.State = LoginExpired
		}
		return l, nil
	}
	errText := string(stderr.Data)
	if strings.Contains(errText, "Not logged in") || strings.Contains(errText, "No active profile") {
		return Login{State: Missing}, nil
	}
	tail := secretcmd.MaskTokens(strings.TrimSpace(errText))
	switch {
	case runErr != nil:
		return Login{}, fmt.Errorf("tsh status: %w: %s", runErr, tail)
	case jsonErr != nil:
		return Login{}, fmt.Errorf("tsh status printed no profile: %w", jsonErr)
	default:
		return Login{State: Missing}, nil
	}
}

// LoginArgs is the `tsh login` that signs in to c's proxy, or to the
// expired profile's when c names none.
func LoginArgs(c Command, l Login) []string {
	argv0 := "tsh"
	if len(c.Argv) > 0 {
		argv0 = c.Argv[0]
	}
	proxy := c.Proxy
	if proxy == "" && l.Proxy != "" {
		if u, err := url.Parse(l.Proxy); err == nil && u.Host != "" {
			proxy = u.Host
		}
	}
	args := []string{argv0, "login"}
	if proxy != "" {
		args = append(args, "--proxy="+proxy)
	}
	if c.User != "" {
		args = append(args, "--user="+c.User)
	}
	return args
}

var urlRe = regexp.MustCompile(`https?://[^\s"'<>]+`)

// LoginURL is the URL in a line `tsh login` printed. SSO prints the URL
// on its own line after "If browser window does not open automatically…"
// or "Use the following URL to authenticate:", so any line holding a URL
// counts.
func LoginURL(line string) (string, bool) {
	u := urlRe.FindString(line)
	return u, u != ""
}

// MFAPrompt reports whether a line asks to touch a security key, as
// WebAuthn's "Tap any security key" does.
func MFAPrompt(line string) bool {
	l := strings.ToLower(line)
	return strings.Contains(l, "tap any") && strings.Contains(l, "security key")
}

// OTPRefusedForMFA reports whether line is tsh refusing a one-time code
// for per-session MFA, which takes only a security key, SSO or the
// browser (lib/client/mfa/cli.go:279,350 at v18.11.10).
func OTPRefusedForMFA(line string) bool {
	return strings.Contains(line, "methods are supported with per-session MFA")
}

// PasswordNeedsTerminal reports whether `tsh login` refused a password
// sign-in because it has no terminal to ask on.
func PasswordNeedsTerminal(text string) bool {
	return strings.Contains(text, "cannot perform password login without a terminal")
}

// Expired reports whether text, as the last line a tunnel printed, says
// the user is not signed in or the sign-in expired.
func Expired(text string) bool {
	l := strings.ToLower(text)
	for _, s := range []string{"not logged in", "no active profile", "active profile expired"} {
		if strings.Contains(l, s) {
			return true
		}
	}
	return strings.Contains(l, "expired") && (strings.Contains(l, "certificate") || strings.Contains(l, "profile"))
}
