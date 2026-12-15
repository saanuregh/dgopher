package redis

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/redact"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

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
	// largestKeys is how many of the largest keys an analysis lists.
	largestKeys = 50
)

// memoryLimits are how many keys an analysis may read, as its select
// offers them.
var memoryLimits = []int64{10_000, 100_000, 1_000_000}

type monitorState struct {
	cancel  context.CancelFunc // set while it runs
	lines   []db.MonitorLine
	filter  string
	allDBs  bool // the commands of every database, not only the connection's
	err     string
	list    ui.ListState
	started time.Time
	resume  bool // as pubSubState's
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

type slowLogState struct {
	// shown indexes commandLogs: the slow log unless the server has
	// Valkey's COMMANDLOG and another was chosen.
	shown int
	// reads counts the reads: one of a log no longer shown is dropped.
	reads   int
	asked   bool
	loading bool
	entries []db.SlowEntry
	err     string
	list    ui.ListState
}

type memoryState struct {
	limit   int // an index of memoryLimits
	gen     int
	cancel  context.CancelFunc
	read    int64
	report  *db.MemoryReport
	byType  []string // the report's types, the largest first
	err     string
	largest ui.ListState
	row     int
	spaces  ui.ListState
	types   ui.ListState
}

func (r *Tab) panelView(c *ui.Context) {
	pal := widgets.PaletteOf(c)
	panels := [...]struct{ actions, view func(*ui.Context) }{
		panelConsole: {r.consoleActions, r.consoleView},
		panelMonitor: {r.monitorActions, r.monitorView},
		panelSlowLog: {r.slowLogActions, r.slowLogView},
		panelMemory:  {r.memoryActions, r.memoryView},
		panelPubSub:  {r.pubSubActions, r.pubSubView},
		panelSearch:  {r.searchActions, r.searchView},
	}
	ui.Column(c).Fill().Background(pal.EditorBg).Children(func() {
		widgets.Bar(c, "Panels", func() {
			slow := "Slow Log"
			if r.conn.KV().HasCommand("COMMANDLOG") {
				slow = "Command Log"
			}
			ui.Segmented(c, &r.panel, "Console", "Monitor", slow, "Memory", "Pub/Sub", "Search").Label("Panel").FontSize(widgets.TextBody)
			ui.Spacer(c)
			if r.panel >= 0 && r.panel < len(panels) {
				panels[r.panel].actions(c)
			}
		})
		if r.panel >= 0 && r.panel < len(panels) {
			panels[r.panel].view(c)
		}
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
	if m.cancel != nil {
		return
	}
	kv, cfg := r.conn.KV(), r.conn.Config
	if kv == nil {
		m.err = cfg.Name + " is not connected."
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel, m.err, m.resume, m.started = cancel, "", false, time.Now()
	lines := feed[db.MonitorLine]{keep: monitorKeep}
	go func() {
		defer host.RecoverBackground(r.a.Post, r.a.ShowReport, func() { m.cancel = nil })
		defer cancel()
		done := make(chan struct{})
		defer close(done)
		go lines.run(done, r.a.Post, r.a.ShowReport, func(batch []db.MonitorLine) {
			// Shown through the redaction the console's commands go
			// through: older servers tell CONFIG SET requirepass as sent.
			for i := range batch {
				batch[i].Command = monitorText(batch[i].Command)
			}
			r.a.Post(func() { m.lines = keepLatest(m.lines, batch, monitorKeep) })
		})
		start := time.Now()
		err := monitor(kv, ctx, lines.add)
		stopped := ctx.Err() != nil
		r.a.RecordRun(cfg, audit.KindCommand, cfg.Database, "MONITOR", -1, time.Since(start), err)
		r.a.Post(func() {
			m.cancel = nil
			if err != nil {
				m.err = err.Error()
				m.resume = !stopped
			}
		})
	}()
}

func (r *Tab) monitorActions(c *ui.Context) {
	m := &r.monitor
	pal := widgets.PaletteOf(c)
	if m.cancel != nil {
		ui.Text(c, widgets.Count(len(m.lines), "command")).FontSize(widgets.TextSmall).TextColor(pal.Muted)
	}
	label := "Start"
	if m.cancel != nil {
		label = "Stop"
	}
	if widgets.StatusButton(c.Key("monitor-run"), label).Clicked() {
		if m.cancel != nil {
			m.cancel()
		} else {
			r.startMonitor()
		}
	}
	if ui.Link(c, "Clear", "").FontSize(widgets.TextSmall).Clicked() {
		m.lines = nil
	}
}

func (r *Tab) monitorView(c *ui.Context) {
	m := &r.monitor
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	ui.Column(c).Grow(1).Children(func() {
		ui.Row(c).Padding(6, 10).Gap(10).AlignItems(ui.Center).Children(func() {
			widgets.SearchBox(c, &m.filter, "Filter commands", 260)
			ui.Checkbox(c, &m.allDBs, "Every database")
		})
		if m.err != "" {
			ui.Text(c, m.err).TextColor(th.Danger).Padding(4, 12).Selectable()
		}
		if m.cancel == nil && len(m.lines) == 0 {
			ui.Text(c, "Start shows each command the server runs as it runs it, from every client. It slows a busy server while it watches.").
				FontSize(widgets.TextBody).TextColor(pal.Muted).Padding(8, 12)
			return
		}
		ownDB := cmp.Or(r.conn.Config.Database, "0")
		filter := strings.ToLower(m.filter)
		shown := make([]int, 0, len(m.lines))
		for i, l := range m.lines {
			if (m.allDBs || l.DB == ownDB) && (filter == "" || strings.Contains(strings.ToLower(l.Command), filter)) {
				shown = append(shown, i)
			}
		}
		m.list.FollowEnd = true
		ui.List(c, &m.list, len(shown), func(i int) {
			l := m.lines[shown[i]]
			ui.Row(c).Padding(1, 12).Gap(10).Children(func() {
				widgets.EventTime(c, l.At)
				where := l.Client
				if m.allDBs {
					where = "db" + l.DB + " " + where
				}
				ui.Text(c, where).FontSize(widgets.TextMeta).TextColor(pal.Muted).Width(170).SingleLine()
				ui.Text(c, l.Command).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine().Grow(1).Shrink(1).Selectable()
			})
		}).Grow(1).Label("Commands monitored")
	})
}

// loadSlowLog reads the latest entries of the log shown.
func (r *Tab) loadSlowLog() {
	s := &r.slow
	s.asked, s.loading, s.err = true, true, ""
	s.reads++
	kv, log, read := r.conn.KV(), commandLogs[s.shown].log, s.reads
	r.loadLatest(func() bool { return read == s.reads }, &s.loading, &s.err, 30*time.Second, func(ctx context.Context) (func(), error) {
		entries, err := kv.CommandLog(ctx, log, slowLogRead)
		return func() { s.entries = entries }, err
	})
}

func (r *Tab) slowLogActions(c *ui.Context) {
	if r.conn.KV().HasCommand("COMMANDLOG") {
		if ui.Segmented(c, &r.slow.shown, commandLogLabels...).Label("Log").FontSize(widgets.TextSmall).Changed() {
			r.slow.entries = nil
			r.loadSlowLog()
		}
	}
	if ui.Link(c, "Refresh", "").FontSize(widgets.TextSmall).Clicked() {
		r.loadSlowLog()
	}
	if !r.conn.Config.ReadOnly && ui.Link(c, "Reset", "").FontSize(widgets.TextSmall).Clicked() {
		r.resetSlowLog()
	}
}

// resetSlowLog empties the log shown of every master, as the policy says.
func (r *Tab) resetSlowLog() {
	cfg := r.conn.Config
	log := commandLogs[r.slow.shown].log
	args := log.ResetArgs()
	command := strings.Join(args, " ")
	refused := func(why string) { r.slow.err = why }
	run := func() {
		kv, cfg := r.conn.KV(), r.conn.Config
		if kv == nil {
			r.slow.err = cfg.Name + " is not connected."
			return
		}
		if r.refuseIfBlocked(safety.ReviewRedis(&cfg, kv, args), command, refused) {
			return
		}
		r.runAudited(30*time.Second, false, func(ctx context.Context, record func(string, time.Time, error)) func() {
			start := time.Now()
			err := kv.ResetCommandLog(ctx, log)
			record(command, start, err)
			return func() {
				if err != nil {
					r.slow.err = err.Error()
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
		title:   "Reset the " + strings.ToLower(commandLogs[r.slow.shown].label) + " log of " + cfg.Name + "?",
		action:  "Reset",
		preview: command,
		run:     run,
	})
}

func (r *Tab) slowLogView(c *ui.Context) {
	s := &r.slow
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	if !s.asked {
		r.loadSlowLog()
	}
	if s.err != "" {
		ui.Text(c, s.err).TextColor(th.Danger).Padding(8, 12).Selectable()
		return
	}
	shown := commandLogs[s.shown]
	if !s.loading && len(s.entries) == 0 {
		ui.Text(c, shown.empty).FontSize(widgets.TextBody).TextColor(pal.Muted).Padding(8, 12)
		return
	}
	first := "Took"
	if shown.log != db.LogSlow {
		first = "Size"
	}
	cols := []ui.TableColumn{{Title: first, Width: 90, Align: ui.End}, {Title: "When", Width: 150}, {Title: "Command"}, {Title: "Client", Width: 200}}
	ui.Table(c, &s.list, cols, len(s.entries), func(row, col int) {
		e := s.entries[row]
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
		ui.Text(c, text).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine()
	}).Grow(1).Label("Slow commands")
}

// startAnalysis analyses the keys' memory, once agreed on production,
// where reading many keys slows a busy server.
func (r *Tab) startAnalysis() {
	cfg := r.conn.Config
	if cfg.Env != db.Production {
		r.analyseMemory()
		return
	}
	n := widgets.HumanCount(memoryLimits[r.memory.limit])
	v := safety.Verdict{Confirm: true, Reasons: []string{"The analysis scans up to " + n + " keys and asks the size and TTL of each, which adds to a busy server's load while it runs."}}
	r.a.AskConfirm(r.conn, v, "Analyse the keys of "+cfg.Name+"?", "Analyse", "SCAN, TYPE, MEMORY USAGE and PTTL of up to "+n+" keys", r.analyseMemory).Harmless = true
}

// analyseMemory reads the keys' sizes and TTLs, up to the limit chosen.
func (r *Tab) analyseMemory() {
	m := &r.memory
	if m.cancel != nil {
		return
	}
	kv, cfg := r.conn.KV(), r.conn.Config
	if kv == nil {
		m.err = cfg.Name + " is not connected."
		return
	}
	m.gen++
	gen := m.gen
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel, m.read, m.err, m.row = cancel, 0, "", -1
	sep, limit := cfg.Separator(), memoryLimits[m.limit]
	host.BackgroundResetOnPanic(r.a, func() {
		if gen == m.gen {
			m.cancel = nil
		}
	}, func() func() {
		defer cancel()
		start := time.Now()
		report, err := kv.AnalyseMemory(ctx, sep, limit, largestKeys, func(n int64) {
			r.a.Post(func() {
				if gen == m.gen {
					m.read = n
				}
			})
		})
		if ctx.Err() != nil {
			err = errors.New("cancelled")
		}
		rows := int64(-1)
		if report != nil {
			rows = report.Keys
		}
		r.recordRead(cfg, "analysed memory of up to "+widgets.HumanCount(limit)+" keys", rows, start, err)
		return func() {
			if gen != m.gen {
				return
			}
			m.cancel = nil
			if err != nil {
				m.err = err.Error()
				return
			}
			m.report, m.byType = report, typesBySize(report)
		}
	})
}

func (r *Tab) memoryActions(c *ui.Context) {
	m := &r.memory
	pal := widgets.PaletteOf(c)
	if m.cancel != nil {
		ui.Text(c, widgets.HumanCount(m.read)+" keys read").FontSize(widgets.TextSmall).TextColor(pal.Muted)
		if widgets.StatusButton(c.Key("analyse-run"), "Stop").Clicked() {
			m.cancel()
		}
		return
	}
	labels := make([]string, len(memoryLimits))
	for i, n := range memoryLimits {
		labels[i] = "Up to " + widgets.HumanCount(n) + " keys"
	}
	ui.Segmented(c, &m.limit, labels...).Label("Keys to read")
	if widgets.StatusButton(c.Key("analyse-run"), "Analyse").Clicked() {
		r.startAnalysis()
	}
}

func (r *Tab) memoryView(c *ui.Context) {
	m := &r.memory
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	if m.err != "" {
		ui.Text(c, m.err).TextColor(th.Danger).Padding(8, 12).Selectable()
	}
	rep := m.report
	if rep == nil {
		if m.cancel == nil {
			ui.Text(c, "Analyse reads each key's type, size and TTL, as SCAN finds them, and sums them: the largest keys, the namespaces before the key separator, and when keys expire.").
				FontSize(widgets.TextBody).TextColor(pal.Muted).Padding(8, 12)
		}
		return
	}
	share := func(n int64) string {
		if rep.Memory == 0 {
			return ""
		}
		return fmt.Sprintf("%.1f%%", 100*float64(n)/float64(rep.Memory))
	}
	ui.Column(c).Grow(1).Padding(8, 12).Gap(8).Children(func() {
		w := rep.ExpiringWithin
		summary := fmt.Sprintf("%s of %s keys read, taking %s. %s expire: %s within an hour, %s within a day, %s within a week, %s later.",
			widgets.HumanCount(rep.Keys), widgets.HumanCount(rep.Total), widgets.HumanBytes(rep.Memory), widgets.HumanCount(rep.Expiring),
			widgets.HumanCount(w[0]), widgets.HumanCount(w[1]), widgets.HumanCount(w[2]), widgets.HumanCount(w[3]))
		ui.Text(c, summary).FontSize(widgets.TextBody)
		ui.Row(c).Grow(1).Gap(12).AlignItems(ui.Stretch).Children(func() {
			ui.Column(c).Grow(2).Gap(4).Children(func() {
				ui.Text(c, "Largest keys").FontSize(widgets.TextSmall).Bold()
				m.largest.Selected = &m.row
				cols := []ui.TableColumn{{Title: "Key"}, {Title: "Type", Width: 60}, {Title: "Size", Width: 80, Align: ui.End}, {Title: "TTL", Width: 90, Align: ui.End}}
				t := ui.Table(c, &m.largest, cols, len(rep.Largest), func(row, col int) {
					k := rep.Largest[row]
					text := k.Key
					switch col {
					case 1:
						text = k.Type
					case 2:
						text = widgets.HumanBytes(k.Memory)
					case 3:
						text = ""
						if k.TTL >= 0 {
							text = k.TTL.Round(time.Second).String()
						}
					}
					ui.Text(c, text).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine()
				}).Grow(1).Label("Largest keys")
				if t.Changed() && m.row >= 0 && m.row < len(rep.Largest) {
					r.open(rep.Largest[m.row].Key)
				}
			})
			ui.Column(c).Grow(1).Gap(4).Children(func() {
				ui.Text(c, "Namespaces").FontSize(widgets.TextSmall).Bold()
				cols := []ui.TableColumn{{Title: "Prefix"}, {Title: "Keys", Width: 70, Align: ui.End}, {Title: "Size", Width: 80, Align: ui.End}, {Title: "Share", Width: 60, Align: ui.End}}
				ui.Table(c, &m.spaces, cols, len(rep.Namespaces), func(row, col int) {
					ns := rep.Namespaces[row]
					text := ns.Prefix + r.conn.Config.Separator()
					switch {
					case col == 0 && ns.Prefix == "":
						text = "(no separator)"
					case col == 0 && ns.Prefix == db.OtherNamespaces:
						text = "(other namespaces)"
					case col == 1:
						text = widgets.HumanCount(ns.Keys)
					case col == 2:
						text = widgets.HumanBytes(ns.Memory)
					case col == 3:
						text = share(ns.Memory)
					}
					ui.Text(c, text).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine()
				}).Grow(1).Label("Namespaces")
				ui.Text(c, "Types").FontSize(widgets.TextSmall).Bold()
				types := m.byType
				cols = []ui.TableColumn{{Title: "Type"}, {Title: "Keys", Width: 70, Align: ui.End}, {Title: "Size", Width: 80, Align: ui.End}, {Title: "Share", Width: 60, Align: ui.End}}
				ui.Table(c, &m.types, cols, len(types), func(row, col int) {
					sum := rep.ByType[types[row]]
					text := types[row]
					switch col {
					case 1:
						text = widgets.HumanCount(sum.Keys)
					case 2:
						text = widgets.HumanBytes(sum.Memory)
					case 3:
						text = share(sum.Memory)
					}
					ui.Text(c, text).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine()
				}).Height(150).Label("Types")
			})
		})
	})
}

// typesBySize is the report's types, the most memory first.
func typesBySize(rep *db.MemoryReport) []string {
	types := slices.Collect(maps.Keys(rep.ByType))
	slices.SortFunc(types, func(a, b string) int {
		if d := cmp.Compare(rep.ByType[b].Memory, rep.ByType[a].Memory); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	return types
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
