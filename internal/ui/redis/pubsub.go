package redis

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"dgopher/internal/audit"
	"dgopher/internal/db"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	// pubSubKeep is how many messages the panel keeps, the latest.
	pubSubKeep = 5000
	// pubSubMsgMax is how much of a Pub/Sub message is kept, matching monitorLineMax.
	pubSubMsgMax = 4 << 10
)

// capPubSubMessage truncates s to at most maxBytes on a UTF-8 rune boundary
// with a trailing ellipsis so large Pub/Sub payloads are not retained whole.
func capPubSubMessage(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && maxBytes-cut < utf8.UTFMax && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// subscribe and monitor are the server's, replaced in tests.
var (
	subscribe = (*db.KV).Subscribe
	monitor   = (*db.KV).Monitor
)

type pubSubItem struct {
	id uint64
	db.PubSubMessage
}

type pubSubState struct {
	listenIn  *ui.Signal[string] // channels and patterns as typed, by spaces
	listening *ui.Signal[string] // what the subscription listens to
	running   *ui.Signal[bool]
	cancel    context.CancelFunc // set while it listens
	messages  *ui.Signal[[]pubSubItem]
	seq       uint64
	err       *ui.Signal[string]
	// resume is set when the subscription ended with an error rather
	// than a Stop: Online starts it again.
	resume bool

	channel *ui.Signal[string] // the publish form's
	message *ui.Signal[string]

	channels      *ui.Signal[[]db.ChannelInfo] // those clients listen to, as last read
	channelsAsked bool
}

func (p *pubSubState) ensure() {
	if p.listenIn == nil {
		p.listenIn = ui.NewSignal("")
	}
	if p.listening == nil {
		p.listening = ui.NewSignal("")
	}
	if p.running == nil {
		p.running = ui.NewSignal(false)
	}
	if p.messages == nil {
		p.messages = ui.NewSignalFunc[[]pubSubItem](nil, nil)
	}
	if p.err == nil {
		p.err = ui.NewSignal("")
	}
	if p.channel == nil {
		p.channel = ui.NewSignal("")
	}
	if p.message == nil {
		p.message = ui.NewSignal("")
	}
	if p.channels == nil {
		p.channels = ui.NewSignalFunc[[]db.ChannelInfo](nil, nil)
	}
}

// listen subscribes to the channels and patterns typed.
func (r *Tab) listen() {
	r.pubsub.ensure()
	r.listenTo(r.pubsub.listenIn.Peek())
}

// listenTo subscribes to the channels and patterns of names.
func (r *Tab) listenTo(names string) {
	p := &r.pubsub
	p.ensure()
	var channels, patterns []string
	for _, name := range strings.Fields(names) {
		if db.IsPattern(name) {
			patterns = append(patterns, name)
		} else {
			channels = append(channels, name)
		}
	}
	if len(channels)+len(patterns) == 0 || p.cancel != nil {
		return
	}
	kv, cfg := r.conn.KV(), r.conn.Config
	if kv == nil {
		p.err.Set(cfg.Name + " is not connected.")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel, p.resume = cancel, false
	p.running.Set(true)
	p.err.Set("")
	p.listening.Set(strings.Join(strings.Fields(names), " "))
	messages := feed[db.PubSubMessage]{keep: pubSubKeep}
	go func() {
		defer host.RecoverBackground(r.a.Post, r.a.ShowReport, func() {
			p.cancel = nil
			p.running.Set(false)
		})
		defer cancel()
		done := make(chan struct{})
		defer close(done)
		go messages.run(done, r.a.Post, r.a.ShowReport, func(batch []db.PubSubMessage) {
			r.a.Post(func() {
				items := make([]pubSubItem, len(batch))
				for i, m := range batch {
					p.seq++
					items[i] = pubSubItem{id: p.seq, PubSubMessage: m}
				}
				p.messages.Set(keepLatest(p.messages.Peek(), items, pubSubKeep))
			})
		})
		start := time.Now()
		err := subscribe(kv, ctx, channels, patterns, func(m db.PubSubMessage) {
			m.Message = capPubSubMessage(m.Message, pubSubMsgMax)
			messages.add(m)
		})
		stopped := ctx.Err() != nil
		r.a.RecordRun(cfg, audit.KindCommand, cfg.Database, "SUBSCRIBE "+strings.Join(append(channels, patterns...), " "), -1, time.Since(start), err)
		r.a.Post(func() {
			p.cancel = nil
			p.running.Set(false)
			if err != nil {
				p.err.Set(err.Error())
				p.resume = !stopped
			}
		})
	}()
}

// Online starts again the subscription and the MONITOR that ended with
// an error, as the computer comes back online: MONITOR without asking
// again, as the user agreed to it. A Stop is never undone.
func (r *Tab) Online() {
	if p := &r.pubsub; p.resume && p.cancel == nil {
		r.listenTo(p.listening.Peek())
	}
	if m := &r.monitor; m.resume && m.cancel == nil {
		r.runMonitor()
	}
}

// publish sends the message typed to the channel typed, as the policy
// says.
func (r *Tab) publish() {
	p := &r.pubsub
	channel := strings.TrimSpace(p.channel.Peek())
	if channel == "" {
		return
	}
	r.write([]string{"PUBLISH", channel, p.message.Peek()}, func() {
		p.message.Set("")
		r.loadChannels()
	})
}

// loadChannels reads the channels clients listen to.
func (r *Tab) loadChannels() {
	p := &r.pubsub
	p.ensure()
	p.channelsAsked = true
	kv := r.requireKV(nil, p.err)
	if kv == nil {
		return
	}
	r.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		channels, err := kv.Channels(ctx, "*")
		return func() {
			if err != nil {
				p.err.Set(err.Error())
				return
			}
			p.channels.Set(channels)
		}
	})
}

func (r *Tab) pubSubActions() {
	p := &r.pubsub
	p.ensure()
	ui.Show(p.running, func() {
		ui.Text(func() string {
			return widgets.Count(len(p.messages.Get()), "message")
		}).Style(widgets.FontSize(widgets.TextSmall), style.TextColor(widgets.MutedColor()))
	})
	ui.Link("Clear", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(func() {
		p.messages.Set(nil)
	})
}

func (r *Tab) pubSubView() {
	c := ui.Current()
	p := &r.pubsub
	p.ensure()
	if !p.channelsAsked {
		c.Post(func() {
			if !p.channelsAsked {
				r.loadChannels()
			}
		})
	}
	ui.Row().Style(style.Grow(1), style.Align(style.Stretch)).Children(func() {
		ui.Column().Style(style.Grow(1)).Children(func() {
			ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceSM)), style.Align(style.Center)).Children(func() {
				ui.Show(p.running, func() {
					ui.Text(func() string {
						return "Listening to " + p.listening.Get()
					}).Style(widgets.FontSize(widgets.TextSmall), style.SingleLine(true), style.Grow(1), style.Shrink(1))
				}, func() {
					ui.TextInput(p.listenIn).Placeholder("Channels or patterns, e.g. news orders.*").
						OnSubmit(r.listen).
						Style(style.Font(widgets.MonoFont), style.Grow(1)).
						Label("Channels to listen to")
				})
				label := func() string {
					if p.running.Get() {
						return "Stop"
					}
					return "Listen"
				}
				why := func() string {
					if p.running.Get() {
						return ""
					}
					return widgets.When(strings.TrimSpace(p.listenIn.Get()) == "", "Type a channel or a pattern first")
				}
				widgets.OnClick(widgets.MorphButton(label).Key("listen-run"), why, func() {
					if p.cancel != nil {
						p.cancel()
					} else {
						r.listen()
					}
				})
			})
			ui.Show(func() bool { return p.err.Get() != "" }, func() {
				widgets.FormError(p.err).Style(style.Padding(widgets.Pad(widgets.SpaceXS, widgets.SpaceMD))).Selectable()
			})
			ui.List(p.messages, func(m pubSubItem) uint64 { return m.id }, func(m pubSubItem, _ ui.ListRow) {
				ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceXXS, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceMD))).Children(func() {
					widgets.EventTime(m.At)
					channel := m.Channel
					if m.Pattern != "" {
						channel += " (" + m.Pattern + ")"
					}
					ui.Text(channel).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.TextColor(style.Palette.Accent), style.Width(200), style.SingleLine(true))
					ui.Text(widgets.OneLine(m.Message, 500)).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true), style.Grow(1), style.Shrink(1)).Selectable()
				})
			}).FollowEnd().Style(style.Grow(1)).Label("Messages")
			ui.Show(func() bool { return !r.isReadOnly() }, func() {
				ui.Row().Style(style.Padding(widgets.PadBarY, widgets.PadBarX), style.Gap(widgets.Space(widgets.SpaceSM)), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
					ui.TextInput(p.channel).Placeholder("Channel").Style(style.Font(widgets.MonoFont), style.Width(180)).Label("Channel to publish to")
					ui.TextInput(p.message).Placeholder("Message").OnSubmit(r.publish).Style(style.Font(widgets.MonoFont), style.Grow(1)).Label("Message to publish")
					widgets.OnClick(ui.Button("Publish"), func() string {
						return widgets.When(strings.TrimSpace(p.channel.Get()) == "", "Type a channel first")
					}, r.publish)
				})
			})
		})
		ui.Column().Style(style.Width(240), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 0, 0, 1)).Children(func() {
			ui.Row().Style(style.Padding(widgets.Pad(widgets.SpaceSM, widgets.SpaceMD)), style.Gap(widgets.Space(widgets.SpaceSM))).Children(func() {
				ui.Text("Channels listened to").Style(widgets.FontSize(widgets.TextSmall), style.FontWeight(style.Bold), style.Grow(1))
				ui.Link("Refresh", "").Style(widgets.FontSize(widgets.TextSmall)).OnClick(r.loadChannels)
			})
			ui.List(p.channels, func(ch db.ChannelInfo) string { return ch.Name }, func(ch db.ChannelInfo, _ ui.ListRow) {
				row := widgets.RowButton(ch.Name, false)
				row.Children(func() {
					ui.Row().Style(style.Gap(widgets.Space(widgets.SpaceSM)), style.Width(style.Fill)).Children(func() {
						ui.Text(ch.Name).Style(style.Font(widgets.MonoFont), widgets.FontSize(widgets.TextSmall), style.SingleLine(true), style.Grow(1), style.Shrink(1))
						ui.Text(fmt.Sprint(ch.Subscribers)).Style(widgets.FontSize(widgets.TextMeta), style.TextColor(widgets.MutedColor()))
					})
				})
				row.OnClick(func() {
					p.channel.Set(ch.Name)
				})
			}).Style(style.Grow(1)).Label("Channels listened to")
		})
	})
}
