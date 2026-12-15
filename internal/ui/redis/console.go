package redis

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/lists"
	"dgopher/internal/redact"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type consoleLine struct {
	input bool
	text  string
	err   bool
}

// fileRun is a file of commands running in the console.
type fileRun struct {
	path   string
	total  int
	done   int
	cancel context.CancelFunc
}

// redisConsole holds the command console's input, log, history, command docs and running file.
type redisConsole struct {
	consoleIn   string
	consoleLog  []consoleLine
	history     []string
	histIdx     int
	consoleList ui.ListState
	docs        map[string]db.CommandDoc // the commands' help; nil before it is read, or without it
	docsAsked   time.Time                // when the help was asked for; zero before, and after it failed a while
	caretToEnd  bool                     // the console's caret goes to the end of its line next frame
	file        *fileRun
}

// docsRetry is how long help that failed to load waits to be asked again.
const docsRetry = 30 * time.Second

// loadDocs reads the commands' help for the console to show: once, but
// again a while after it failed.
func (r *Tab) loadDocs() {
	if r.docs != nil || time.Since(r.docsAsked) < docsRetry {
		return
	}
	r.docsAsked = time.Now()
	kv := r.conn.KV()
	r.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		docs, err := kv.CommandDocs(ctx) // without help, the console still runs
		return func() {
			if err == nil && docs == nil {
				docs = map[string]db.CommandDoc{} // a server without help: not asked again
			}
			r.docs = docs
		}
	})
}

// complete completes the command being typed: the one command starting so,
// or as far as all of them agree.
func (r *Tab) complete(word string) string {
	if strings.ContainsAny(word, " \t") {
		return word
	}
	names := db.CompleteCommand(r.docs, word)
	if len(names) == 0 {
		return word
	}
	common := names[0]
	for _, n := range names[1:] {
		for !strings.HasPrefix(n, common) {
			common = common[:len(common)-1]
		}
	}
	if len(names) == 1 {
		common += " "
	}
	if len(common) > len(word) {
		return common
	}
	return word
}

// helpView shows the syntax of the command typed, or the commands its
// first letters may start.
func (r *Tab) helpView(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	line := strings.TrimLeft(r.consoleIn, " ")
	if line == "" || r.docs == nil {
		return
	}
	args := strings.Fields(line)
	// A command's help once its name is whole: past it, or the only one
	// starting so; before, the commands it may be.
	if d, ok := db.DocFor(r.docs, args); ok && (len(args) > 1 || strings.HasSuffix(line, " ") || len(db.CompleteCommand(r.docs, args[0])) == 1) {
		ui.Column(c).Padding(4, 12).Gap(1).Children(func() {
			ui.Text(c, d.Name+" "+d.Syntax).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine()
			summary := d.Summary
			if d.Since != "" {
				summary += " Since " + d.Since + "."
			}
			ui.Text(c, summary).FontSize(widgets.TextMeta).TextColor(pal.Muted).SingleLine()
		})
		return
	}
	if len(args) == 1 && !strings.HasSuffix(line, " ") {
		names := db.CompleteCommand(r.docs, args[0])
		if len(names) == 0 {
			return
		}
		shown := strings.Join(names[:min(len(names), 12)], "  ")
		if len(names) > 12 {
			shown += fmt.Sprintf("  … %d more", len(names)-12)
		}
		ui.Text(c, shown+"   Tab completes").Font(widgets.MonoFont).FontSize(widgets.TextMeta).TextColor(pal.Muted).Padding(4, 12).SingleLine()
	}
}

// consoleActions are the console's, in the panels' header.
func (r *Tab) consoleActions(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	if f := r.file; f != nil {
		ui.Text(c, fmt.Sprintf("%s: %d of %d", filepath.Base(f.path), f.done, f.total)).FontSize(widgets.TextSmall).TextColor(pal.Muted)
		if widgets.Appear(ui.Link(c.Key("file-stop"), "Stop", "").FontSize(widgets.TextSmall)).Clicked() {
			f.cancel()
		}
	}
	if ui.Link(c, "Clear", "").FontSize(widgets.TextSmall).Clicked() {
		r.consoleLog = nil
	}
}

func (r *Tab) consoleView(c *ui.Context) {
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	r.loadDocs()
	ui.Column(c).Grow(1).Children(func() {
		ui.List(c, &r.consoleList, len(r.consoleLog), func(i int) {
			l := r.consoleLog[i]
			txt := ui.Text(c, l.text).Font(widgets.MonoFont).FontSize(widgets.TextSmall).Padding(1, 12).Selectable()
			switch {
			case l.input:
				txt.TextColor(th.Accent).Bold()
			case l.err:
				txt.TextColor(th.Danger)
			}
		}).Grow(1).Label("Console output")
		// In a box of its own, always built: the input after it keeps its
		// place, and with it the focus, as help comes and goes.
		ui.Column(c).Children(func() { r.helpView(c) })
		ui.Row(c).Padding(widgets.PadBarY, widgets.PadBarX).Gap(6).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
			ui.Text(c, ">").Font(widgets.MonoFont).TextColor(pal.Muted)
			in := ui.TextInputBase(c, &r.consoleIn).Font(widgets.MonoFont).FontSize(widgets.TextBody).Grow(1).Placeholder("Type a command, e.g. GET user:1").Label("Command")
			if r.caretToEnd {
				// The text set last frame is the input's now.
				end := utf8.RuneCountInString(r.consoleIn)
				in.SetTextSelection(end, end)
				r.caretToEnd = false
			}
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Mods != 0 {
					return false
				}
				line := k.Text()
				switch {
				case k.Key == ui.KeyUp && len(r.history) > 0:
					r.histIdx = max(0, r.histIdx-1)
					line = r.history[r.histIdx]
				case k.Key == ui.KeyDown && len(r.history) > 0:
					r.histIdx = min(len(r.history), r.histIdx+1)
					line = ""
					if r.histIdx < len(r.history) {
						line = r.history[r.histIdx]
					}
				case k.Key == ui.KeyTab:
					line = r.complete(line)
				default:
					return false
				}
				if line != k.Text() {
					// SetText leaves the caret where it was; the next frame moves it after the line.
					k.SetText(line)
					r.caretToEnd = true
				}
				return true
			})
			if in.Submitted() && r.file == nil {
				r.runConsole(strings.TrimSpace(r.consoleIn))
			}
		})
	})
}

func (r *Tab) runConsole(line string) {
	if line == "" {
		return
	}
	r.consoleIn = ""
	args, err := db.SplitCommand(line)
	if err == nil && len(args) == 0 {
		return
	}
	shown := consoleDisplayLine(line, args, err)
	r.history = append(r.history, shown)
	r.histIdx = len(r.history)
	r.logConsole(consoleLine{input: true, text: "> " + shown})
	if err != nil {
		r.logConsole(consoleLine{text: "(error) " + redact.RedisError(err.Error(), line, nil), err: true})
		return
	}
	v := safety.ReviewRedis(&r.conn.Config, r.conn.KV(), args)
	refused := func(why string) {
		r.logConsole(consoleLine{text: "(refused) " + redact.RedisError(why, line, args), err: true})
	}
	run := func() {
		kv, cfg := r.conn.KV(), r.conn.Config
		if kv == nil {
			r.logConsole(consoleLine{text: "(error) " + cfg.Name + " is not connected.", err: true})
			return
		}
		rv := safety.ReviewRedis(&cfg, kv, args)
		if r.refuseIfBlocked(rv, shown, refused) {
			return
		}
		r.runAudited(60*time.Second, true, func(ctx context.Context, record func(string, time.Time, error)) func() {
			start := time.Now()
			out, err := kv.Do(ctx, args)
			var errText string
			var loggedErr error
			if err != nil {
				errText = redact.RedisError(err.Error(), line, args)
				loggedErr = redactedRedisErr{msg: errText, err: err}
			}
			record(redact.Redis(args), start, loggedErr)
			return func() {
				title := "Command finished"
				if err != nil {
					title = "Command failed"
				}
				r.notify(start, title, "")
				if err != nil {
					r.logConsole(consoleLine{text: "(error) " + errText, err: true})
					return
				}
				r.logConsole(replyLines(out)...)
				if rv.Writes && r.selected != "" {
					r.loadKey()
				}
			}
		})
	}
	r.guardedRun(guardedCommand{
		verdict: v,
		logged:  shown,
		refused: refused,
		title:   "Run " + strings.ToUpper(args[0]) + " on " + r.conn.Config.Name + "?",
		action:  "Run",
		preview: shown,
		run:     run,
	})
}

// chooseCommandFile asks for a file of commands, then runs it.
func (r *Tab) chooseCommandFile() {
	widgets.ChoosePath(host.FileDialog(r.a), mygo.OpenDialogOptions{Title: "Run Commands File"}, r.runCommandFile)
}

// runCommandFile runs a file of commands in the console, one after the
// other, stopping at the first that fails: every one through the safety
// policy first, then, when any writes, once the user agrees.
func (r *Tab) runCommandFile(path string) {
	fail := func(msg string) { r.logConsole(consoleLine{text: "(error) " + redact.Secrets(msg), err: true}) }
	text, err := os.ReadFile(path)
	if err != nil {
		fail(err.Error())
		return
	}
	cmds, err := db.SplitCommands(string(text))
	if err != nil {
		fail(filepath.Base(path) + ": " + err.Error())
		return
	}
	if len(cmds) == 0 {
		fail(filepath.Base(path) + " holds no command")
		return
	}
	cfg := r.conn.Config
	var v safety.Verdict
	writes := 0
	for _, cmd := range cmds {
		cv := safety.ReviewRedis(&cfg, r.conn.KV(), cmd.Args)
		if cv.Blocked != "" {
			r.a.RecordBlocked(r.conn, cv.Blocked, redact.Redis(cmd.Args))
			fail(fmt.Sprintf("%s, line %d: %s", filepath.Base(path), cmd.Line, cv.Blocked))
			return
		}
		if cv.Writes {
			writes++
		}
		v.Add(cv)
	}
	run := func() { r.startCommandFile(path, cmds) }
	if writes == 0 && !v.Confirm {
		run()
		return
	}
	v.Reasons = append([]string{fmt.Sprintf("%d of the %d commands write, one after the other, stopping at the first that fails: those before it stay.", writes, len(cmds))}, v.Reasons...)
	lines := make([]string, 0, min(len(cmds), 50))
	for _, cmd := range cmds[:min(len(cmds), 50)] {
		lines = append(lines, redact.Redis(cmd.Args))
	}
	if len(cmds) > 50 {
		lines = append(lines, fmt.Sprintf("… and %d more", len(cmds)-50))
	}
	r.a.AskConfirm(r.conn, v, fmt.Sprintf("Run %d commands of %s on %s?", len(cmds), filepath.Base(path), cfg.Name), "Run", strings.Join(lines, "\n"), run)
}

func (r *Tab) startCommandFile(path string, cmds []db.CommandLine) {
	// Asked again: the connection may have changed while the user read.
	kv, cfg := r.conn.KV(), r.conn.Config
	if kv == nil {
		r.logConsole(consoleLine{text: "(error) " + cfg.Name + " is not connected.", err: true})
		return
	}
	for _, cmd := range cmds {
		if v := safety.ReviewRedis(&cfg, kv, cmd.Args); v.Blocked != "" {
			r.a.RecordBlocked(r.conn, v.Blocked, redact.Redis(cmd.Args))
			r.logConsole(consoleLine{text: fmt.Sprintf("(refused) line %d: %s", cmd.Line, redact.Secrets(v.Blocked)), err: true})
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &fileRun{path: path, total: len(cmds), cancel: cancel}
	r.file = f
	r.logConsole(consoleLine{input: true, text: "> run " + filepath.Base(path)})
	began := time.Now()
	go func() {
		defer host.RecoverBackground(r.a.Post, r.a.ShowReport, func() { r.file = nil })
		defer cancel()
		var failed error
		stopped := false
		for i, cmd := range cmds {
			if ctx.Err() != nil {
				stopped = true
				r.a.Post(func() { r.logConsole(consoleLine{text: "(stopped)", err: true}) })
				break
			}
			// Stop waits for the command sent: cut off, it might have run
			// while the log says it failed.
			start := time.Now()
			cctx, ccancel := context.WithTimeout(context.Background(), 60*time.Second)
			out, err := kv.Do(cctx, cmd.Args)
			ccancel()
			logged := redact.Redis(cmd.Args)
			var errText string
			var loggedErr error
			if err != nil {
				errText = redact.RedisError(err.Error(), "", cmd.Args)
				loggedErr = redactedRedisErr{msg: errText, err: err}
			}
			r.a.RecordTyped(cfg, audit.TypedRun{Kind: audit.KindCommand, Database: cfg.Database, Sent: logged, Rows: -1, Took: time.Since(start), Err: loggedErr, History: true})
			r.a.Post(func() {
				f.done = i + 1
				r.logConsole(consoleLine{input: true, text: fmt.Sprintf("%d> %s", cmd.Line, logged)})
				if err != nil {
					r.logConsole(consoleLine{text: "(error) " + errText, err: true})
					return
				}
				r.logConsole(replyLines(out)...)
			})
			if err != nil {
				failed = err
				break
			}
		}
		r.a.Post(func() {
			counted := fmt.Sprintf("%d of %d commands", f.done, f.total)
			title := "Command file finished"
			switch {
			case stopped:
				title = "Command file stopped"
			case failed != nil:
				title = "Command file failed"
			}
			r.file = nil
			if r.closed {
				return
			}
			r.notify(began, title, counted)
			r.rescan()
			if r.selected != "" {
				r.loadKey()
			}
		})
	}()
}

// notify tells of the end of what began at start: never the command or
// its reply, error replies too, which may quote the command's arguments
// that another app's screen should not show.
func (r *Tab) notify(start time.Time, title, detail string) {
	if r.closed {
		return
	}
	body := host.NoticeBody(r.Title(), r.conn.Config.Name, start, detail, "")
	r.a.Notify(host.Notice{Started: start, Title: title, Body: body, Tab: r})
}

// consoleLogLimit is the most lines the console keeps: the oldest go, so
// a long session or a large reply does not grow the log without bound.
const consoleLogLimit = 10_000

// logConsole adds lines to the console, keeping the newest consoleLogLimit.
func (r *Tab) logConsole(lines ...consoleLine) {
	r.consoleLog = append(r.consoleLog, lines...)
	if over := len(r.consoleLog) - consoleLogLimit; over > 0 {
		r.consoleLog = r.consoleLog[over:]
	}
}

// replyLines is a reply as the console shows it, a line each.
func replyLines(out any) []consoleLine {
	split := strings.Split(db.FormatReply(out), "\n")
	return lists.Map(split, func(l string) consoleLine { return consoleLine{text: l} })
}

// consoleDisplayLine returns line with secrets redacted for the console log
// and command history, including malformed lines that failed to split.
func consoleDisplayLine(line string, args []string, splitErr error) string {
	if splitErr == nil {
		return redact.Secrets(redact.Redis(args))
	}
	return redact.RedisLine(line)
}

// redactedRedisErr hides secrets carried by a Redis command in err's text
// while preserving err in the unwrap chain for callers inspecting its type.
type redactedRedisErr struct {
	msg string
	err error
}

func (e redactedRedisErr) Error() string { return e.msg }
func (e redactedRedisErr) Unwrap() error { return e.err }
