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

	"dgopher/internal/db"
	"dgopher/internal/safety"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// largestKeys is how many of the largest keys an analysis lists.
const largestKeys = 50

// memoryLimits are how many keys an analysis may read, as its select
// offers them.
var memoryLimits = []int64{10_000, 100_000, 1_000_000}

type memoryState struct {
	limit   *ui.Signal[int] // an index of memoryLimits
	gen     int
	running *ui.Signal[bool]
	cancel  context.CancelFunc
	read    *ui.Signal[int64]
	report  *ui.Signal[*db.MemoryReport]
	byType  []string // the report's types, the largest first
	err     *ui.Signal[string]
	row     *ui.Signal[string]
}

func (m *memoryState) ensure() {
	if m.limit == nil {
		m.limit = ui.NewSignal(0)
	}
	if m.running == nil {
		m.running = ui.NewSignal(false)
	}
	if m.read == nil {
		m.read = ui.NewSignal[int64](0)
	}
	if m.report == nil {
		m.report = ui.NewSignal[*db.MemoryReport](nil)
	}
	if m.err == nil {
		m.err = ui.NewSignal("")
	}
	if m.row == nil {
		m.row = ui.NewSignal("")
	}
}

// startAnalysis analyses the keys' memory, once agreed on production,
// where reading many keys slows a busy server.
func (r *Tab) startAnalysis() {
	r.memory.ensure()
	cfg := r.conn.Config
	if cfg.Env != db.Production {
		r.analyseMemory()
		return
	}
	n := widgets.HumanCount(memoryLimits[r.memory.limit.Peek()])
	v := safety.Verdict{Confirm: true, Reasons: []string{"The analysis scans up to " + n + " keys and asks the size and TTL of each, which adds to a busy server's load while it runs."}}
	r.a.AskConfirm(r.conn, v, "Analyse the keys of "+cfg.Name+"?", "Analyse", "SCAN, TYPE, MEMORY USAGE and PTTL of up to "+n+" keys", r.analyseMemory).Harmless = true
}

// analyseMemory reads the keys' sizes and TTLs, up to the limit chosen.
func (r *Tab) analyseMemory() {
	m := &r.memory
	m.ensure()
	if m.cancel != nil {
		return
	}
	kv, cfg := r.conn.KV(), r.conn.Config
	if kv == nil {
		m.err.Set(cfg.Name + " is not connected.")
		return
	}
	m.gen++
	gen := m.gen
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.running.Set(true)
	m.read.Set(0)
	m.err.Set("")
	m.row.Set("")
	sep, limit := cfg.Separator(), memoryLimits[m.limit.Peek()]
	host.BackgroundResetOnPanic(r.a, func() {
		if gen == m.gen {
			m.cancel = nil
			m.running.Set(false)
		}
	}, func() func() {
		defer cancel()
		start := time.Now()
		report, err := kv.AnalyseMemory(ctx, sep, limit, largestKeys, func(n int64) {
			r.a.Post(func() {
				if gen == m.gen {
					m.read.Set(n)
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
			m.running.Set(false)
			if err != nil {
				m.err.Set(err.Error())
				return
			}
			m.byType = typesBySize(report)
			m.report.Set(report)
		}
	})
}

func (r *Tab) memoryActions() {
	m := &r.memory
	m.ensure()
	labels := make([]string, len(memoryLimits))
	for i, n := range memoryLimits {
		labels[i] = "Up to " + widgets.HumanCount(n) + " keys"
	}
	ui.Show(m.running, func() {
		ui.Text(func() string {
			return widgets.HumanCount(m.read.Get()) + " keys read"
		}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
	}, func() {
		ui.Segmented(m.limit, labels...).Label("Keys to read")
	})
	label := func() string {
		if m.running.Get() {
			return "Stop"
		}
		return "Analyse"
	}
	widgets.StatusButton(label).Key("analyse-run").OnClick(func() {
		if m.cancel != nil {
			m.cancel()
		} else {
			r.startAnalysis()
		}
	})
}

func (r *Tab) memoryView() {
	m := &r.memory
	m.ensure()
	ui.Show(func() bool { return m.err.Get() != "" }, func() {
		widgets.FormError(m.err).Style(style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD))).Selectable()
	})
	ui.DynamicOn(m.report.Get, func(rep *db.MemoryReport) {
		if rep == nil {
			ui.Show(func() bool { return !m.running.Get() }, func() {
				ui.Text("Analyse reads each key's type, size and TTL, as SCAN finds them, and sums them: the largest keys, the namespaces before the key separator, and when keys expire.").
					Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)))
			})
			return
		}
		share := func(n int64) string {
			if rep.Memory == 0 {
				return ""
			}
			return fmt.Sprintf("%.1f%%", 100*float64(n)/float64(rep.Memory))
		}
		widgets.ScrollPane(func() {
			minH := func() float32 {
				var h float32
				if r.panelH != nil {
					h = r.panelH.Get() - 40
				}
				return max(280, h)
			}
			ui.Column().Style(style.Width(style.Fill), style.MinHeight(minH), style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				w := rep.ExpiringWithin
				summary := fmt.Sprintf("%s of %s keys read, taking %s. %s expire: %s within an hour, %s within a day, %s within a week, %s later.",
					widgets.HumanCount(rep.Keys), widgets.HumanCount(rep.Total), widgets.HumanBytes(rep.Memory), widgets.HumanCount(rep.Expiring),
					widgets.HumanCount(w[0]), widgets.HumanCount(w[1]), widgets.HumanCount(w[2]), widgets.HumanCount(w[3]))
				ui.Text(summary).Style(widgets.FontSize(widgets.TextSmall))
				ui.Row().Style(widgets.FlexFill, style.MinHeight(240), style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Stretch)).Children(func() {
					ui.Column().Style(style.Grow(2), style.Shrink(1), style.MinHeight(0), style.MinWidth(0), style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
						ui.Text("Largest keys").Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(style.Bold))
						cols := []ui.TableColumn{{Title: "Key"}, {Title: "Type", Width: 60}, {Title: "Size", Width: 80, Align: style.End}, {Title: "TTL", Width: 90, Align: style.End}}
						ui.Table(rep.Largest, func(k db.KeyStat) string { return k.Key }, cols, func(k db.KeyStat, col int) {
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
							ui.Text(text).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true))
						}).Select(m.row).Style(widgets.FlexFill).Label("Largest keys").OnChange(func() {
							if k := m.row.Peek(); k != "" {
								r.open(k)
							}
						})
					})
					ui.Column().Style(widgets.FlexFill, style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
						ui.Text("Namespaces").Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(style.Bold))
						cols := []ui.TableColumn{{Title: "Prefix"}, {Title: "Keys", Width: 70, Align: style.End}, {Title: "Size", Width: 80, Align: style.End}, {Title: "Share", Width: 60, Align: style.End}}
						ui.Table(rep.Namespaces, func(ns db.NamespaceStat) string { return ns.Prefix }, cols, func(ns db.NamespaceStat, col int) {
							if col == 0 && ns.Prefix != "" && ns.Prefix != db.OtherNamespaces {
								ui.Text(func() string {
									r.a.TrackConn(r.conn)
									return ns.Prefix + r.conn.Config.Separator()
								}).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true))
								return
							}
							var text string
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
							ui.Text(text).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true))
						}).Style(widgets.FlexFill, style.MinHeight(100)).Label("Namespaces")
						ui.Text("Types").Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(style.Bold))
						cols = []ui.TableColumn{{Title: "Type"}, {Title: "Keys", Width: 70, Align: style.End}, {Title: "Size", Width: 80, Align: style.End}, {Title: "Share", Width: 60, Align: style.End}}
						ui.Table(m.byType, func(t string) string { return t }, cols, func(typ string, col int) {
							sum := rep.ByType[typ]
							text := typ
							switch col {
							case 1:
								text = widgets.HumanCount(sum.Keys)
							case 2:
								text = widgets.HumanBytes(sum.Memory)
							case 3:
								text = share(sum.Memory)
							}
							ui.Text(text).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true))
						}).Style(widgets.FlexFill, style.MinHeight(100)).Label("Types")
					})
				})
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
