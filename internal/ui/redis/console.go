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
	"dgopher/internal/keymap"
	"dgopher/internal/lists"
	"dgopher/internal/redact"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type consoleLine struct {
	id    uint64
	input bool
	text  string
	err   bool
}

// fileRun is a file of commands running in the console.
type fileRun struct {
	path   string
	total  int
	done   *ui.Signal[int]
	cancel context.CancelFunc
}

// redisConsole holds the command console's input, log, history, command docs and running file.
type redisConsole struct {
	consoleIn  *ui.Signal[string]
	consoleLog *ui.Signal[[]consoleLine]
	consoleSeq uint64
	history    []string
	histIdx    int
	docs       *ui.Signal[map[string]db.CommandDoc] // the commands' help; nil before it is read, or without it
	docsAsked  time.Time                            // when the help was asked for; zero before, and after it failed a while
	caretToEnd *ui.Signal[bool]                     // the console's caret goes to the end of its line
	file       *ui.Signal[*fileRun]
}

func (c *redisConsole) ensure() {
	if c.consoleIn == nil {
		c.consoleIn = ui.NewSignal("")
	}
	if c.consoleLog == nil {
		c.consoleLog = ui.NewSignalFunc[[]consoleLine](nil, nil)
	}
	if c.docs == nil {
		c.docs = ui.NewSignalFunc[map[string]db.CommandDoc](nil, nil)
	}
	if c.caretToEnd == nil {
		c.caretToEnd = ui.NewSignal(false)
	}
	if c.file == nil {
		c.file = ui.NewSignal[*fileRun](nil)
	}
}

// docsRetry is how long help that failed to load waits to be asked again.
const docsRetry = 30 * time.Second

// loadDocs reads the commands' help for the console to show: once, but
// again a while after it failed.
func (r *Tab) loadDocs() {
	r.redisConsole.ensure()
	if r.docs.Peek() != nil || r.conn == nil || time.Since(r.docsAsked) < docsRetry {
		return
	}
	kv := r.conn.KV()
	if kv == nil {
		return
	}
	r.docsAsked = time.Now()
	r.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		docs, err := kv.CommandDocs(ctx) // without help, the console still runs
		return func() {
			if err == nil && docs == nil {
				docs = map[string]db.CommandDoc{} // a server without help: not asked again
			}
			r.docs.Set(docs)
		}
	})
}

// complete completes the command being typed: the one command starting so,
// or as far as all of them agree.
func (r *Tab) complete(word string) string {
	if word == "" || strings.ContainsAny(word, " \t") {
		return word
	}
	names := db.CompleteCommand(r.docs.Peek(), word)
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
func (r *Tab) helpView() {
	ui.Dynamic(func() {
		line := strings.TrimLeft(r.consoleIn.Get(), " ")
		docs := r.docs.Get()
		if line == "" || docs == nil {
			return
		}
		args := strings.Fields(line)
		// A command's help once its name is whole: past it, or the only one
		// starting so; before, the commands it may be.
		if d, ok := db.DocFor(docs, args); ok && (len(args) > 1 || strings.HasSuffix(line, " ") || len(db.CompleteCommand(docs, args[0])) == 1) {
			ui.Column().Style(s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)), s.Gap(widgets.Space(widgets.SpaceXXS))).Children(func() {
				ui.Text(d.Name+" "+d.Syntax).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.SingleLine(true))
				summary := d.Summary
				if d.Since != "" {
					summary += " Since " + d.Since + "."
				}
				ui.Text(summary).Style(widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.SingleLine(true))
			})
			return
		}
		if len(args) == 1 && !strings.HasSuffix(line, " ") {
			names := db.CompleteCommand(docs, args[0])
			if len(names) == 0 {
				return
			}
			shown := strings.Join(names[:min(len(names), 12)], "  ")
			if len(names) > 12 {
				shown += fmt.Sprintf("  … %d more", len(names)-12)
			}
			ui.Text(shown+"   Tab completes").Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextMeta), s.TextColor(widgets.MutedColor()), s.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD)), s.SingleLine(true))
		}
	})
}

// consoleActions are the console's, in the panels' header.
func (r *Tab) consoleActions() {
	r.redisConsole.ensure()
	ui.DynamicOn(r.file.Get, func(f *fileRun) {
		if f == nil {
			return
		}
		ui.Text(func() string {
			return fmt.Sprintf("%s: %d of %d", filepath.Base(f.path), f.done.Get(), f.total)
		}).Style(widgets.FontSize(widgets.TextSmall), s.TextColor(widgets.MutedColor()))
		widgets.Appear(ui.Link("Stop", "").Key("file-stop").Style(widgets.FontSize(widgets.TextSmall))).OnClick(func() {
			f.cancel()
		})
	})
	ui.Link("Clear", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(func() {
		r.consoleLog.Set(nil)
	})
}

func (r *Tab) consoleView() {
	r.redisConsole.ensure()
	r.loadDocs()
	ui.Column().Style(s.Grow(1)).Children(func() {
		ui.List(r.consoleLog, func(l consoleLine) uint64 { return l.id }, func(l consoleLine, _ ui.ListRow) {
			txt := ui.Text(l.text).Style(s.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), s.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceMD))).Selectable()
			switch {
			case l.input:
				txt.Style(s.TextColor(s.Palette.Accent), s.FontWeight(s.Bold))
			case l.err:
				txt.Style(s.TextColor(s.Palette.Danger))
			}
		}).FollowEnd().Style(s.Grow(1)).Label("Console output")
		// In a box of its own, always built: the input after it keeps its
		// place, and with it the focus, as help comes and goes.
		ui.Column().Children(func() { r.helpView() })
		ui.Row().Style(s.Padding(widgets.PadBarY, widgets.PadBarX), s.Gap(widgets.Space(widgets.SpaceSM)), s.Align(s.Center), s.NoShrink(true), s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
			if r.a != nil && r.conn != nil {
				widgets.RunsOn(host.ConnConfig(r.a, r.conn), "console")
			}
			ui.Text(">").Style(s.Font(widgets.MonoFont), s.TextColor(widgets.MutedColor()))
			in := ui.TextInputBase(r.consoleIn).Placeholder("Type a command, e.g. GET user:1")
			in.Style(s.Font(widgets.MonoFont), s.Grow(1)).Label("Command")
			keymap.InterceptPending(in.Element)
			ui.Watch(r.caretToEnd.Get, func(want, _ bool) {
				if !want {
					return
				}
				r.caretToEnd.Set(false)
				end := utf8.RuneCountInString(r.consoleIn.Peek())
				in.SetTextSelection(end, end)
			})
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
					next := r.complete(line)
					if next == line {
						return false
					}
					line = next
				default:
					return false
				}
				if line != k.Text() {
					// SetText leaves the caret where it was; the watch moves it after the line.
					k.SetText(line)
					r.caretToEnd.Set(true)
				}
				return true
			})
			in.OnSubmit(func() {
				if r.file.Peek() == nil {
					r.runConsole(strings.TrimSpace(r.consoleIn.Peek()))
				}
			})
		})
	})
}

func (r *Tab) runConsole(line string) {
	r.redisConsole.ensure()
	if line == "" {
		return
	}
	r.consoleIn.Set("")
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
				if rv.Writes && r.selected.Peek() != "" {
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
	r.redisConsole.ensure()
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
	f := &fileRun{path: path, total: len(cmds), done: ui.NewSignal(0), cancel: cancel}
	r.file.Set(f)
	r.logConsole(consoleLine{input: true, text: "> run " + filepath.Base(path)})
	began := time.Now()
	go func() {
		defer host.RecoverBackground(r.a.Post, r.a.ShowReport, func() { r.file.Set(nil) })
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
				f.done.Set(i + 1)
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
			counted := fmt.Sprintf("%d of %d commands", f.done.Peek(), f.total)
			title := "Command file finished"
			switch {
			case stopped:
				title = "Command file stopped"
			case failed != nil:
				title = "Command file failed"
			}
			r.file.Set(nil)
			if r.closed {
				return
			}
			r.notify(began, title, counted)
			r.rescan()
			if r.selected.Peek() != "" {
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
	r.redisConsole.ensure()
	cur := r.consoleLog.Peek()
	for i := range lines {
		r.consoleSeq++
		lines[i].id = r.consoleSeq
	}
	cur = append(cur, lines...)
	if over := len(cur) - consoleLogLimit; over > 0 {
		cur = append(cur[:0:0], cur[over:]...)
	}
	r.consoleLog.Set(cur)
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
