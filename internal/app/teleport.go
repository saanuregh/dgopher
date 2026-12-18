package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/connectcmd"
	"dgopher/internal/db"
	"dgopher/internal/secretcmd"
	"dgopher/internal/tsh"
	"dgopher/internal/ui/widgets"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// teleportLoginTimeout is how long Sign In waits for tsh login: tsh waits
// 180 s for the browser's answer (lib/defaults/defaults.go at v18).
const teleportLoginTimeout = 200 * time.Second

// teleportLoginError is a connect whose Run before command is a Teleport
// tunnel (tsh proxy db) that cannot start until the user signs in.
type teleportLoginError struct {
	cmd   tsh.Command
	login tsh.Login
	cause error // the tunnel's failure, nil when tsh status said so first
}

func (e *teleportLoginError) Error() string {
	text := "you are not signed in to Teleport"
	if e.login.State == tsh.LoginExpired {
		text = "your Teleport login expired"
		if !e.login.ValidUntil.IsZero() {
			text += " at " + e.login.ValidUntil.Local().Format("15:04")
		}
	}
	text += ": sign in with " + strings.Join(e.loginArgs(), " ")
	if e.cause != nil {
		text += " (" + e.cause.Error() + ")"
	}
	return text
}

func (e *teleportLoginError) Unwrap() error { return e.cause }

// KeptByFailure: the connection's failure keeps it, for Sign In; its
// cause's text is a command's masked last line.
func (e *teleportLoginError) KeptByFailure() {}

func (e *teleportLoginError) loginArgs() []string { return tsh.LoginArgs(e.cmd, e.login) }

// checkTeleport reads, before cfg's Run before command starts, whether
// the user is signed in to Teleport, when that command is a Teleport
// tunnel: it would otherwise stop at a password prompt that has no
// terminal, or open a port that refuses every connection.
func checkTeleport(ctx context.Context, cfg *db.Config) error {
	if !cfg.RunsBefore() {
		return nil
	}
	c, ok := tsh.ProxyDB(cfg.OnConnect.Before)
	if !ok {
		return nil
	}
	login, err := tsh.Status(ctx, c)
	switch {
	case err != nil:
		return nil // the tunnel says what is wrong, if anything
	case login.State == tsh.NotInstalled:
		return &db.CommandError{Err: errors.New("tsh is not installed, or not on the PATH: install Teleport's tsh to connect through Teleport")}
	case login.State == tsh.LoginExpired, login.State == tsh.Missing:
		return &db.CommandError{Err: &teleportLoginError{cmd: c, login: login}}
	}
	return nil
}

// teleportTunnelFailed is err, the failure of cfg's Run before command,
// as a teleportLoginError when the command is a Teleport tunnel that ended
// for want of a login.
func teleportTunnelFailed(cfg *db.Config, err error) error {
	var ce *connectcmd.Error
	c, ok := tsh.ProxyDB(cfg.OnConnect.Before)
	if !ok || !errors.As(err, &ce) || !tsh.Expired(ce.Tail) {
		return err
	}
	return &db.CommandError{Err: &teleportLoginError{cmd: c, login: tsh.Login{State: tsh.LoginExpired}, cause: ce}}
}

// teleportMFA shows the tunnel's request for a security key's touch, as
// Teleport's per-session MFA asks one for each new connection, with the
// connect's prompts while it connects, and the connection's after.
func teleportMFA(ctx context.Context, cfg *db.Config, ask db.AskFunc) func(string) {
	if ask == nil || !cfg.OnConnect.KeepRunning {
		return nil
	}
	if _, ok := tsh.ProxyDB(cfg.OnConnect.Before); !ok {
		return nil
	}
	return func(line string) {
		at := ctx
		if at.Err() != nil {
			at = context.Background()
		}
		switch {
		case tsh.MFAPrompt(line):
			ask(at, db.ConnectPrompt{Stage: db.StageServer, Name: "Touch your security key",
				Instruction: "Teleport asks for a touch to open this connection (per-session MFA)."})
		case tsh.OTPRefusedForMFA(line):
			// Nothing to wait on: the connection fails, and this says why.
			ask(at, db.ConnectPrompt{Stage: db.StageServer, Name: "Teleport needs a security key or SSO", FailureReason: true,
				Instruction: "Per-session MFA takes a security key, SSO or browser MFA; Teleport takes no one-time code for it. Add one in Teleport, then connect again."})
		}
	}
}

// teleportSignIn is Sign In's run of tsh login for a failed connect.
type teleportSignIn struct {
	running bool
	since   time.Time
	// url is the page tsh opened in the browser, to open again.
	url string
	// terminal: the account signs in with a password or a one-time code,
	// which tsh asks for only in a terminal.
	terminal bool
	// failed is why the last sign-in failed, masked.
	failed string
	stop   context.CancelFunc
}

// signInTeleport runs tsh login for fl, a connect that failed for want of
// a Teleport login, and connects again once it succeeded.
func (a *App) signInTeleport(fl *connectFlow, e *teleportLoginError) {
	if fl.teleportRun != nil && fl.teleportRun.running {
		return
	}
	bump := func() { a.connectVer.Set(a.connectVer.Peek() + 1) }
	argv := e.loginArgs()
	argv, err := secretcmd.ExpandHome(argv)
	if err != nil {
		fl.teleportRun = &teleportSignIn{failed: err.Error()}
		bump()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), teleportLoginTimeout)
	run := &teleportSignIn{running: true, since: a.Now(), stop: cancel}
	fl.teleportRun = run
	bump()
	a.Record(&fl.cfg, audit.Event{Kind: audit.KindShell, Detail: "Teleport sign-in: " + strings.Join(argv, " ")})
	a.Background(func() func() {
		defer cancel()
		var mu sync.Mutex
		var last []string
		out := &lineWriter{line: func(line string) {
			if u, ok := tsh.LoginURL(line); ok {
				a.Post(func() {
					run.url = u
					bump()
				})
			}
			mu.Lock()
			last = append(last, line)
			mu.Unlock()
		}}
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Stdout, cmd.Stderr = out, out
		// A browser opener tsh starts may keep its output open.
		cmd.WaitDelay = 2 * time.Second
		err := cmd.Run()
		out.flush()
		// Read now: the work's deferred cancel ends ctx before the result
		// is applied.
		stopped := errors.Is(ctx.Err(), context.Canceled)
		mu.Lock()
		text := strings.Join(last, "\n")
		mu.Unlock()
		return func() {
			run.running = false
			switch {
			case err == nil:
				if a.flowOf(fl.conn) == fl {
					a.retryFlow(fl)
				}
			case stopped:
			case tsh.PasswordNeedsTerminal(text):
				run.terminal = true
			default:
				run.failed = secretcmd.MaskTokens(lastLine(text, err))
			}
			bump()
		}
	})
}

// lineWriter hands each line written to it to line.
type lineWriter struct {
	mu      sync.Mutex
	partial []byte
	line    func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, p...)
	for {
		i := bytes.IndexByte(w.partial, '\n')
		if i < 0 {
			break
		}
		w.emit(string(w.partial[:i]))
		w.partial = w.partial[i+1:]
	}
	return len(p), nil
}

// flush hands on the unfinished last line.
func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.emit(string(w.partial))
	w.partial = nil
}

func (w *lineWriter) emit(line string) {
	if t := strings.TrimSpace(line); t != "" {
		w.line(t)
	}
}

// lastLine is text's last line, else err's text.
func lastLine(text string, err error) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return err.Error()
}

// teleportAsk shows, under the Command hop, why fl's connect needs a
// Teleport sign-in, or how the sign-in goes.
func (a *App) teleportAsk(fl *connectFlow) {
	c := ui.Current()
	e := fl.teleport
	command := strings.Join(e.loginArgs(), " ")
	ui.DynamicOn(a.connectVer.Get, func(uint64) {
		run := fl.teleportRun
		askBox(func() {
			title, text := "You're not signed in to Teleport", "Sign in, then DGopher connects."
			if e.login.State == tsh.LoginExpired {
				title = "Your Teleport login expired"
			}
			if who := e.login.User; who != "" {
				text = who
				if e.login.Proxy != "" {
					text += " at " + strings.TrimPrefix(strings.TrimPrefix(e.login.Proxy, "https://"), "http://")
				}
				if e.login.Cluster != "" {
					text += " (cluster " + e.login.Cluster + ")"
				}
				if !e.login.ValidUntil.IsZero() {
					text += fmt.Sprintf(", expired %s", e.login.ValidUntil.Local().Format("Jan 2 15:04"))
				}
				text += "."
			}
			switch {
			case run != nil && run.running:
				title, text = "Finish signing in in your browser", "Teleport opened your browser. If it didn't, open this page:"
			case run != nil && run.terminal:
				title, text = "Sign in from a terminal", "Your Teleport account signs in with a password or a one-time code, which tsh asks for only in a terminal. Run this, then Retry:"
			case run != nil && run.failed != "":
				text = "Signing in failed: " + run.failed
			}
			ui.Text(title).Style(widgets.FontSize(widgets.TextSmall), s.FontWeight(600))
			ui.Text(text).Style(widgets.FontSize(widgets.TextSmall)).Selectable()
			shown, mono := command, true
			if run != nil && run.running {
				shown, mono = run.url, false
			}
			if shown != "" {
				ui.Row().Style(s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center), s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceSM)), s.Radius(widgets.RadiusSmall), s.Background(s.Palette.Background)).Children(func() {
					t := ui.Text(shown).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.SingleLine(true), s.Shrink(1)).TooltipTruncated()
					if !mono {
						t.Style(s.TextColor(s.Palette.Accent))
					}
					ui.Spacer()
					widgets.StatusButton("Copy").Key("copy-teleport").OnClick(func() {
						a.WriteClipboard(shown)
					})
				})
			}
			if run != nil && run.running {
				waited := ui.NewSignal("Waiting " + waitedText(c.Now().Sub(run.since)))
				var stop func()
				var tick func()
				tick = func() {
					waited.Set("Waiting " + waitedText(c.Now().Sub(run.since)))
					stop = c.After(time.Second, tick)
				}
				stop = c.After(time.Second, tick)
				ui.OnCleanup(func() {
					if stop != nil {
						stop()
						stop = nil
					}
				})
				ui.Text(waited).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
			}
		})
	})
}

// teleportButtons are the surface's buttons for fl, a connect that needs a
// Teleport sign-in.
func (a *App) teleportButtons(fl *connectFlow) {
	ui.DynamicOn(a.connectVer.Get, func(uint64) {
		run := fl.teleportRun
		switch {
		case run != nil && run.running:
			ui.Button("Stop").Tooltip("Stop signing in").OnClick(func() {
				run.stop()
			})
			if run.url != "" {
				url := run.url
				widgets.OnConfirm(ui.PrimaryButton("Open Page").Tooltip(url), func() {
					a.openLink(url)
				})
			}
		case run != nil && run.terminal:
			ui.Button("Cancel").OnClick(func() {
				a.dropFlow(fl)
			})
			widgets.OnConfirm(ui.PrimaryButton("Retry"), func() {
				a.retryFlow(fl)
			})
		default:
			ui.Button("Cancel").OnClick(func() {
				a.dropFlow(fl)
			})
			ui.Button("Copy Command").Tooltip("Copy the tsh login command, to run in a terminal").OnClick(func() {
				a.WriteClipboard(strings.Join(fl.teleport.loginArgs(), " "))
			})
			widgets.OnConfirm(ui.PrimaryButton("Sign In").Tooltip("Run tsh login, which opens your browser to sign in"), func() {
				a.signInTeleport(fl, fl.teleport)
			})
		}
	})
}
