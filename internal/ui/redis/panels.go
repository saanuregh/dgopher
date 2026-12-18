package redis

import (
	"cmp"
	"context"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/redact"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The panels below the keys.
const (
	panelConsole = iota
	panelMonitor
	panelSlowLog
	panelMemory
	panelPubSub
	panelSearch
)

const (
	// monitorKeep is how many commands the monitor keeps, the latest.
	monitorKeep = 5000
	// slowLogRead is how many of the latest slow commands are read of
	// each server.
	slowLogRead = 128
)

type monitorItem struct {
	id uint64
	db.MonitorLine
}

type monitorState struct {
	running *ui.Signal[bool]
	cancel  context.CancelFunc // set while it runs
	lines   *ui.Signal[[]monitorItem]
	seq     uint64
	filter  *ui.Signal[string]
	allDBs  *ui.Signal[bool] // the commands of every database, not only the connection's
	err     *ui.Signal[string]
	resume  bool // as pubSubState's
}

func (m *monitorState) ensure() {
	if m.running == nil {
		m.running = ui.NewSignal(false)
	}
	if m.lines == nil {
		m.lines = ui.NewSignalFunc[[]monitorItem](nil, nil)
	}
	if m.filter == nil {
		m.filter = ui.NewSignal("")
	}
	if m.allDBs == nil {
		m.allDBs = ui.NewSignal(false)
	}
	if m.err == nil {
		m.err = ui.NewSignal("")
	}
}

// commandLogChoice is a log the command log panel shows, with what it
// says when the log is empty.
type commandLogChoice struct {
	log          db.CommandLog
	label, empty string
}

// commandLogs are the logs the command log panel switches between, and
// commandLogLabels their switch's labels.
var commandLogs = []commandLogChoice{
	{db.LogSlow, "Slow", "No command ran slower than the server's slowlog-log-slower-than."},
	{db.LogLargeRequest, "Large requests", "No request was larger than the server's commandlog-request-larger-than."},
	{db.LogLargeReply, "Large replies", "No reply was larger than the server's commandlog-reply-larger-than."},
}

var commandLogLabels = func() []string {
	out := make([]string, len(commandLogs))
	for i, l := range commandLogs {
		out[i] = l.label
	}
	return out
}()

type slowEntryKey struct {
	node string
	id   int64
}

type slowLogState struct {
	// shown indexes commandLogs: the slow log unless the server has
	// Valkey's COMMANDLOG and another was chosen.
	shown *ui.Signal[int]
	// reads counts the reads: one of a log no longer shown is dropped.
	reads   int
	asked   bool
	loading *ui.Signal[bool]
	entries *ui.Signal[[]db.SlowEntry]
	err     *ui.Signal[string]
}

func (s *slowLogState) ensure() {
	if s.shown == nil {
		s.shown = ui.NewSignal(0)
	}
	if s.loading == nil {
		s.loading = ui.NewSignal(false)
	}
	if s.entries == nil {
		s.entries = ui.NewSignalFunc[[]db.SlowEntry](nil, nil)
	}
	if s.err == nil {
		s.err = ui.NewSignal("")
	}
}

func (r *Tab) panelView() {
	panels := [...]struct{ actions, view func() }{
		panelConsole: {r.consoleActions, r.consoleView},
		panelMonitor: {r.monitorActions, r.monitorView},
		panelSlowLog: {r.slowLogActions, r.slowLogView},
		panelMemory:  {r.memoryActions, r.memoryView},
		panelPubSub:  {r.pubSubActions, r.pubSubView},
		panelSearch:  {r.searchActions, r.searchView},
	}
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(widgets.EditorBgColor())).Children(func() {
		widgets.Bar("Panels", func() {
			slow := "Slow Log"
			if kv := r.conn.KV(); kv != nil && kv.HasCommand("COMMANDLOG") {
				slow = "Command Log"
			}
			ui.Segmented(r.panel, "Console", "Monitor", slow, "Memory", "Pub/Sub", "Search").Label("Panel")
			ui.Spacer()
			ui.DynamicOn(r.panel.Get, func(p int) {
				if p >= 0 && p < len(panels) {
					panels[p].actions()
				}
			})
		})
		ui.DynamicOn(r.panel.Get, func(p int) {
			if p >= 0 && p < len(panels) {
				panels[p].view()
			}
		})
	})
}

// startMonitor shows the commands the server runs, once agreed on
// production, where watching them slows a busy server.
func (r *Tab) startMonitor() {
	cfg := r.conn.Config
	if cfg.Env != db.Production {
		r.runMonitor()
		return
	}
	v := safety.Verdict{Confirm: true, Reasons: []string{"MONITOR makes the server send the app every command it runs, which slows a busy server while it watches."}}
	r.a.AskConfirm(r.conn, v, "Monitor "+cfg.Name+"?", "Monitor", "MONITOR", r.runMonitor).Harmless = true
}

func (r *Tab) runMonitor() {
	m := &r.monitor
	m.ensure()
	if m.cancel != nil {
		return
	}
	kv, cfg := r.conn.KV(), r.conn.Config
	if kv == nil {
		m.err.Set(cfg.Name + " is not connected.")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel, m.resume = cancel, false
	m.running.Set(true)
	m.err.Set("")
	lines := feed[db.MonitorLine]{keep: monitorKeep}
	go func() {
		defer host.RecoverBackground(r.a.Post, r.a.ShowReport, func() {
			m.cancel = nil
			m.running.Set(false)
		})
		defer cancel()
		done := make(chan struct{})
		defer close(done)
		go lines.run(done, r.a.Post, r.a.ShowReport, func(batch []db.MonitorLine) {
			// Shown through the redaction the console's commands go
			// through: older servers tell CONFIG SET requirepass as sent.
			for i := range batch {
				batch[i].Command = monitorText(batch[i].Command)
			}
			r.a.Post(func() {
				items := make([]monitorItem, len(batch))
				for i, l := range batch {
					m.seq++
					items[i] = monitorItem{id: m.seq, MonitorLine: l}
				}
				m.lines.Set(keepLatest(m.lines.Peek(), items, monitorKeep))
			})
		})
		start := time.Now()
		err := monitor(kv, ctx, lines.add)
		stopped := ctx.Err() != nil
		r.a.RecordRun(cfg, audit.KindCommand, cfg.Database, "MONITOR", -1, time.Since(start), err)
		r.a.Post(func() {
			m.cancel = nil
			m.running.Set(false)
			if err != nil {
				m.err.Set(err.Error())
				m.resume = !stopped
			}
		})
	}()
}

func (r *Tab) monitorActions() {
	m := &r.monitor
	m.ensure()
	ui.Show(m.running, func() {
		ui.Text(func() string {
			return widgets.Count(len(m.lines.Get()), "command")
		}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
	})
	label := func() string {
		if m.running.Get() {
			return "Stop"
		}
		return "Start"
	}
	widgets.StatusButton(label).Key("monitor-run").OnClick(func() {
		if m.cancel != nil {
			m.cancel()
		} else {
			r.startMonitor()
		}
	})
	ui.Link("Clear", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(func() {
		m.lines.Set(nil)
	})
}

func (r *Tab) monitorView() {
	m := &r.monitor
	m.ensure()
	ui.Column().Style(style.Grow(1)).Children(func() {
		ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Center)).Children(func() {
			widgets.SearchBox(m.filter, "Filter commands", 260)
			ui.Checkbox(m.allDBs, "Every database")
		})
		ui.Show(func() bool { return m.err.Get() != "" }, func() {
			widgets.FormError(m.err).Style(style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD))).Selectable()
		})
		ui.Show(func() bool { return !m.running.Get() && len(m.lines.Get()) == 0 }, func() {
			ui.Text("Start shows each command the server runs as it runs it, from every client. It slows a busy server while it watches.").
				Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)))
		}, func() {
			shown := func() []monitorItem {
				r.a.TrackConn(r.conn)
				ownDB := cmp.Or(r.conn.Config.Database, "0")
				lines := m.lines.Get()
				allDBs := m.allDBs.Get()
				filter := strings.ToLower(m.filter.Get())
				out := make([]monitorItem, 0, len(lines))
				for _, l := range lines {
					if (allDBs || l.DB == ownDB) && (filter == "" || strings.Contains(strings.ToLower(l.Command), filter)) {
						out = append(out, l)
					}
				}
				return out
			}
			ui.List(shown, func(l monitorItem) uint64 { return l.id }, func(l monitorItem, _ ui.ListRow) {
				ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
					widgets.EventTime(l.At)
					ui.Text(func() string {
						if m.allDBs.Get() {
							return "db" + l.DB + " " + l.Client
						}
						return l.Client
					}).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()), style.Width(170), style.SingleLine(true))
					ui.Text(l.Command).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true), style.Grow(1), style.Shrink(1)).Selectable()
				})
			}).FollowEnd().Style(style.Grow(1)).Label("Commands monitored")
		})
	})
}

// loadSlowLog reads the latest entries of the log shown.
func (r *Tab) loadSlowLog() {
	s := &r.slow
	s.ensure()
	s.asked = true
	s.loading.Set(true)
	s.err.Set("")
	s.reads++
	log, read := commandLogs[s.shown.Peek()].log, s.reads
	kv := r.requireKV(s.loading, s.err)
	if kv == nil {
		return
	}
	r.loadLatest(func() bool { return read == s.reads }, s.loading, s.err, 30*time.Second, func(ctx context.Context) (func(), error) {
		entries, err := kv.CommandLog(ctx, log, slowLogRead)
		return func() { s.entries.Set(entries) }, err
	})
}

func (r *Tab) slowLogActions() {
	r.slow.ensure()
	if kv := r.conn.KV(); kv != nil && kv.HasCommand("COMMANDLOG") {
		ui.Segmented(r.slow.shown, commandLogLabels...).Label("Log").Style(widgets.FontSize(widgets.TextSmall)).OnChange(func() {
			r.slow.entries.Set(nil)
			r.loadSlowLog()
		})
	}
	ui.Link("Refresh", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(r.loadSlowLog)
	ui.Show(func() bool { return !r.isReadOnly() }, func() {
		ui.Link("Reset", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(r.resetSlowLog)
	})
}

// resetSlowLog empties the log shown of every master, as the policy says.
func (r *Tab) resetSlowLog() {
	r.slow.ensure()
	cfg := r.conn.Config
	shown := commandLogs[r.slow.shown.Peek()]
	args := shown.log.ResetArgs()
	command := strings.Join(args, " ")
	refused := func(why string) { r.slow.err.Set(why) }
	run := func() {
		kv, cfg := r.conn.KV(), r.conn.Config
		if kv == nil {
			r.slow.err.Set(cfg.Name + " is not connected.")
			return
		}
		if r.refuseIfBlocked(safety.ReviewRedis(&cfg, kv, args), command, refused) {
			return
		}
		r.runAudited(30*time.Second, false, func(ctx context.Context, record func(string, time.Time, error)) func() {
			start := time.Now()
			err := kv.ResetCommandLog(ctx, shown.log)
			record(command, start, err)
			return func() {
				if err != nil {
					r.slow.err.Set(err.Error())
					return
				}
				r.loadSlowLog()
			}
		})
	}
	r.guardedRun(guardedCommand{
		verdict: safety.ReviewRedis(&cfg, r.conn.KV(), args),
		logged:  command,
		refused: refused,
		title:   "Reset the " + strings.ToLower(shown.label) + " log of " + cfg.Name + "?",
		action:  "Reset",
		preview: command,
		run:     run,
	})
}

func (r *Tab) slowLogView() {
	c := ui.Current()
	s := &r.slow
	s.ensure()
	if !s.asked {
		c.Post(func() {
			if !s.asked {
				r.loadSlowLog()
			}
		})
	}
	ui.Show(func() bool { return s.err.Get() != "" }, func() {
		widgets.FormError(s.err).Style(style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD))).Selectable()
	}, func() {
		ui.DynamicOn(s.shown.Get, func(idx int) {
			shown := commandLogs[idx]
			ui.Show(func() bool { return !s.loading.Get() && len(s.entries.Get()) == 0 }, func() {
				ui.Text(shown.empty).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)))
			}, func() {
				first := "Took"
				if shown.log != db.LogSlow {
					first = "Size"
				}
				cols := []ui.TableColumn{{Title: first, Width: 90, Align: style.End}, {Title: "When", Width: 150}, {Title: "Command"}, {Title: "Client", Width: 200}}
				ui.Table(s.entries, func(e db.SlowEntry) slowEntryKey { return slowEntryKey{e.Node, e.ID} }, cols, func(e db.SlowEntry, col int) {
					var text string
					switch col {
					case 0:
						text = e.Duration.String()
						if shown.log != db.LogSlow {
							text = widgets.HumanBytes(e.Size)
						}
					case 1:
						text = e.At.Format(time.DateTime)
					case 2:
						text = redact.Redis(e.Args)
						if e.Node != "" {
							text = e.Node + "  " + text
						}
					case 3:
						text = e.Client
					}
					ui.Text(text).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true))
				}).Style(style.Grow(1)).Label("Slow commands")
			})
		})
	})
}

// monitorText is a command MONITOR told, redacted. One cut at the
// length kept does not split, so redaction cannot find its secrets: it
// shows its name only.
func monitorText(command string) string {
	if args, err := db.SplitCommand(command); err == nil && len(args) > 0 {
		return redact.Redis(args)
	}
	name, _, _ := strings.Cut(strings.TrimSpace(command), " ")
	if args, err := db.SplitCommand(name); err == nil && len(args) == 1 {
		name = args[0]
	} else {
		name = "?"
	}
	return name + " … (cut: arguments hidden)"
}
