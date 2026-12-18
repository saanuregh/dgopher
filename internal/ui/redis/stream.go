package redis

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dgopher/internal/db"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// What a stream shows.
const (
	streamEntries = iota
	streamGroups
)

// pendingRead is how many pending entries of a group are read.
const pendingRead = 500

// streamState is a stream's consumer groups, with the chosen group's
// consumers and pending entries.
type streamState struct {
	panel     *ui.Signal[int]
	loading   *ui.Signal[bool]
	loads     int // counts the loads: a slower one's result is dropped
	err       *ui.Signal[string]
	groups    *ui.Signal[[]db.StreamGroup]
	group     *ui.Signal[int] // the chosen group's row
	consumers *ui.Signal[[]db.StreamConsumer]
	consumer  *ui.Signal[int]
	pending   *ui.Signal[[]db.PendingEntry]
	entry     *ui.Signal[int]

	newGroup *ui.Signal[string] // the new group's name
	fromAll  *ui.Signal[bool]   // the new group reads the entries there already too
	claimTo  *ui.Signal[string] // the consumer a pending entry is claimed for
}

func (s *streamState) ensure() {
	if s.panel == nil {
		s.panel = ui.NewSignal(streamEntries)
	}
	if s.loading == nil {
		s.loading = ui.NewSignal(false)
	}
	if s.err == nil {
		s.err = ui.NewSignal("")
	}
	if s.groups == nil {
		s.groups = ui.NewSignalFunc[[]db.StreamGroup](nil, nil)
	}
	if s.group == nil {
		s.group = ui.NewSignal(-1)
	}
	if s.consumers == nil {
		s.consumers = ui.NewSignalFunc[[]db.StreamConsumer](nil, nil)
	}
	if s.consumer == nil {
		s.consumer = ui.NewSignal(-1)
	}
	if s.pending == nil {
		s.pending = ui.NewSignalFunc[[]db.PendingEntry](nil, nil)
	}
	if s.entry == nil {
		s.entry = ui.NewSignal(-1)
	}
	if s.newGroup == nil {
		s.newGroup = ui.NewSignal("")
	}
	if s.fromAll == nil {
		s.fromAll = ui.NewSignal(false)
	}
	if s.claimTo == nil {
		s.claimTo = ui.NewSignal("")
	}
}

func (s *streamState) reset() {
	s.ensure()
	s.loads++
	s.panel.Set(streamEntries)
	s.loading.Set(false)
	s.err.Set("")
	s.groups.Set(nil)
	s.group.Set(-1)
	s.consumers.Set(nil)
	s.consumer.Set(-1)
	s.pending.Set(nil)
	s.entry.Set(-1)
	s.newGroup.Set("")
	s.fromAll.Set(false)
	s.claimTo.Set("")
}

// chosenGroup is the name of the group chosen, "" for none.
func (s *streamState) chosenGroup() string {
	idx := s.group.Get()
	groups := s.groups.Get()
	if idx >= 0 && idx < len(groups) {
		return groups[idx].Name
	}
	return ""
}

func (s *streamState) chosenGroupPeek() string {
	idx := s.group.Peek()
	groups := s.groups.Peek()
	if idx >= 0 && idx < len(groups) {
		return groups[idx].Name
	}
	return ""
}

// loadGroups reads the stream's groups, and the chosen one's consumers
// and pending entries.
func (r *Tab) loadGroups() {
	s := &r.stream
	s.ensure()
	s.loading.Set(true)
	s.err.Set("")
	s.loads++
	key, chosen, load := r.selected.Peek(), s.chosenGroupPeek(), s.loads
	kv := r.requireKV(s.loading, s.err)
	if kv == nil {
		return
	}
	gen := r.valueGen
	r.loadLatest(func() bool { return gen == r.valueGen && load == s.loads }, s.loading, s.err, 30*time.Second, func(ctx context.Context) (func(), error) {
		groups, err := kv.StreamGroups(ctx, key)
		var consumers []db.StreamConsumer
		var pending []db.PendingEntry
		found := false
		for _, g := range groups {
			found = found || g.Name == chosen
		}
		if err == nil && found {
			consumers, err = kv.StreamConsumers(ctx, key, chosen)
		}
		if err == nil && found {
			pending, err = kv.PendingEntries(ctx, key, chosen, pendingRead)
		}
		return func() {
			s.groups.Set(groups)
			s.consumers.Set(consumers)
			s.pending.Set(pending)
			groupIdx := -1
			for i, g := range groups {
				if g.Name == chosen {
					groupIdx = i
				}
			}
			s.group.Set(groupIdx)
			s.consumer.Set(-1)
			s.entry.Set(-1)
		}, err
	})
}

// groupWrite runs a command on the stream's groups, then reads them again.
func (r *Tab) groupWrite(args ...string) {
	r.write(args, r.loadGroups)
}

func (r *Tab) groupsView() {
	s := &r.stream
	s.ensure()
	// Actions wait for the rows they act on.
	canAct := func() bool { return !r.isReadOnly() && !s.loading.Get() }
	ui.Column().Style(style.Grow(1), style.Gap(widgets.Space(widgets.SpaceSM)), style.Padding(widgets.Pad(0, widgets.SpaceLG, widgets.SpaceSM))).Children(func() {
		ui.Show(func() bool { return s.err.Get() != "" }, func() {
			widgets.FormError(s.err).Selectable()
		})
		cols := []ui.TableColumn{{Title: "Group"}, {Title: "Consumers", Width: 90, Align: style.End}, {Title: "Pending", Width: 80, Align: style.End},
			{Title: "Last delivered", Width: 160}, {Title: "Lag", Width: 70, Align: style.End}}
		t := ui.Table(func() []indexedRow[db.StreamGroup] { return indexedRows(s.groups.Get()) }, func(it indexedRow[db.StreamGroup]) int { return it.index }, cols, func(it indexedRow[db.StreamGroup], col int) {
			g := it.item
			text := g.Name
			switch col {
			case 1:
				text = fmt.Sprint(g.Consumers)
			case 2:
				text = fmt.Sprint(g.Pending)
			case 3:
				text = g.LastDelivered
			case 4:
				text = ""
				if g.Lag >= 0 {
					text = fmt.Sprint(g.Lag)
				}
			}
			ui.Text(text).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true))
		}).Select(s.group).Style(style.Height(140)).Label("Consumer groups")
		t.OnChange(func() {
			// The rows below are the last group's until the new one's come.
			s.consumers.Set(nil)
			s.pending.Set(nil)
			s.consumer.Set(-1)
			s.entry.Set(-1)
			r.loadGroups()
		})
		ui.Show(canAct, func() {
			ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
				ui.TextInput(s.newGroup).Placeholder("New group").Style(style.Font(widgets.MonoFont), style.Width(180)).Label("New group's name")
				ui.Checkbox(s.fromAll, "Reads the entries there already")
				widgets.OnClick(ui.Button("Create Group"), func() string {
					return widgets.When(strings.TrimSpace(s.newGroup.Get()) == "", "Type the group's name first")
				}, func() {
					from := "$"
					if s.fromAll.Peek() {
						from = "0"
					}
					name := strings.TrimSpace(s.newGroup.Peek())
					r.groupWrite("XGROUP", "CREATE", r.selected.Peek(), name, from)
					s.newGroup.Set("")
				})
				ui.Spacer()
				ui.Show(func() bool { return s.chosenGroup() != "" }, func() {
					ui.Button("Destroy Group").OnClick(func() {
						g := s.chosenGroupPeek()
						if g == "" {
							return
						}
						key := r.selected.Peek()
						r.a.AskDiscard("Destroy the group "+g+"?", "Its consumers and the entries pending with them go; the stream's entries stay.", "Destroy Group", func() {
							r.groupWrite("XGROUP", "DESTROY", key, g)
						})
					})
				})
			})
		})
		ui.Show(func() bool { return s.chosenGroup() == "" }, func() {
			ui.Text("Choose a group to see its consumers and the entries pending with them.").Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
		}, func() {
			ui.Row().Style(style.Grow(1), style.Gap(widgets.Space(widgets.SpaceMD)), style.Align(style.Stretch)).Children(func() {
				ui.Column().Style(style.Width(300), style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
					ui.Text(func() string { return "Consumers of " + s.chosenGroup() }).Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(style.Bold))
					cols := []ui.TableColumn{{Title: "Consumer"}, {Title: "Pending", Width: 70, Align: style.End}, {Title: "Idle", Width: 80, Align: style.End}}
					ui.Table(func() []indexedRow[db.StreamConsumer] { return indexedRows(s.consumers.Get()) }, func(it indexedRow[db.StreamConsumer]) int { return it.index }, cols, func(it indexedRow[db.StreamConsumer], col int) {
						cs := it.item
						text := cs.Name
						switch col {
						case 1:
							text = fmt.Sprint(cs.Pending)
						case 2:
							text = cs.Idle.Round(time.Second).String()
						}
						ui.Text(text).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true))
					}).Select(s.consumer).Style(style.Grow(1)).Label("Consumers")
					ui.Show(func() bool {
						idx := s.consumer.Get()
						return canAct() && idx >= 0 && idx < len(s.consumers.Get())
					}, func() {
						ui.Button("Delete Consumer").OnClick(func() {
							idx := s.consumer.Peek()
							consumers := s.consumers.Peek()
							group := s.chosenGroupPeek()
							if idx < 0 || idx >= len(consumers) || group == "" {
								return
							}
							name, key := consumers[idx].Name, r.selected.Peek()
							r.a.AskDiscard("Delete the consumer "+name+"?", "The entries pending with it are no longer pending with any.", "Delete Consumer", func() {
								r.groupWrite("XGROUP", "DELCONSUMER", key, group, name)
							})
						})
					})
				})
				ui.Column().Style(style.Grow(1), style.Gap(widgets.Space(widgets.SpaceXS))).Children(func() {
					ui.Text("Pending entries").Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(style.Bold))
					cols := []ui.TableColumn{{Title: "ID", Width: 170}, {Title: "Consumer"}, {Title: "Idle", Width: 80, Align: style.End}, {Title: "Deliveries", Width: 80, Align: style.End}}
					ui.Table(func() []indexedRow[db.PendingEntry] { return indexedRows(s.pending.Get()) }, func(it indexedRow[db.PendingEntry]) int { return it.index }, cols, func(it indexedRow[db.PendingEntry], col int) {
						p := it.item
						text := p.ID
						switch col {
						case 1:
							text = p.Consumer
						case 2:
							text = p.Idle.Round(time.Second).String()
						case 3:
							text = fmt.Sprint(p.Deliveries)
						}
						ui.Text(text).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true))
					}).Select(s.entry).Style(style.Grow(1)).Label("Pending entries")
					ui.Show(func() bool {
						idx := s.entry.Get()
						return canAct() && idx >= 0 && idx < len(s.pending.Get())
					}, func() {
						ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
							ui.Button("Acknowledge").OnClick(func() {
								idx, pending, group := s.entry.Peek(), s.pending.Peek(), s.chosenGroupPeek()
								if idx >= 0 && idx < len(pending) && group != "" {
									r.groupWrite("XACK", r.selected.Peek(), group, pending[idx].ID)
								}
							})
							ui.TextInput(s.claimTo).Placeholder("Consumer").Style(style.Font(widgets.MonoFont), style.Width(150)).Label("Consumer to claim for")
							widgets.OnClick(ui.Button("Claim"), func() string {
								return widgets.When(strings.TrimSpace(s.claimTo.Get()) == "", "Type the consumer that claims them first")
							}, func() {
								idx, pending, group := s.entry.Peek(), s.pending.Peek(), s.chosenGroupPeek()
								if idx >= 0 && idx < len(pending) && group != "" {
									r.groupWrite("XCLAIM", r.selected.Peek(), group, strings.TrimSpace(s.claimTo.Peek()), "0", pending[idx].ID)
								}
							})
						})
					})
				})
			})
		})
	})
}
