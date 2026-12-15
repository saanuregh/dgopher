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

type pubSubState struct {
	listenIn  string             // channels and patterns as typed, by spaces
	listening string             // what the subscription listens to
	cancel    context.CancelFunc // set while it listens
	messages  []db.PubSubMessage
	err       string
	list      ui.ListState
	// resume is set when the subscription ended with an error rather
	// than a Stop: Online starts it again.
	resume bool

	channel string // the publish form's
	message string

	channels      []db.ChannelInfo // those clients listen to, as last read
	channelsAsked bool
	channelList   ui.ListState
}

// listen subscribes to the channels and patterns typed.
func (r *Tab) listen() { r.listenTo(r.pubsub.listenIn) }

// listenTo subscribes to the channels and patterns of names.
func (r *Tab) listenTo(names string) {
	p := &r.pubsub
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
		p.err = cfg.Name + " is not connected."
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel, p.err, p.resume, p.listening = cancel, "", false, strings.Join(strings.Fields(names), " ")
	messages := feed[db.PubSubMessage]{keep: pubSubKeep}
	go func() {
		defer host.RecoverBackground(r.a.Post, r.a.ShowReport, func() { p.cancel = nil })
		defer cancel()
		done := make(chan struct{})
		defer close(done)
		go messages.run(done, r.a.Post, r.a.ShowReport, func(batch []db.PubSubMessage) {
			r.a.Post(func() { p.messages = keepLatest(p.messages, batch, pubSubKeep) })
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
			if err != nil {
				p.err = err.Error()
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
		r.listenTo(p.listening)
	}
	if m := &r.monitor; m.resume && m.cancel == nil {
		r.runMonitor()
	}
}

// publish sends the message typed to the channel typed, as the policy
// says.
func (r *Tab) publish() {
	p := &r.pubsub
	channel := strings.TrimSpace(p.channel)
	if channel == "" {
		return
	}
	r.write([]string{"PUBLISH", channel, p.message}, func() {
		p.message = ""
		r.loadChannels()
	})
}

// loadChannels reads the channels clients listen to.
func (r *Tab) loadChannels() {
	p := &r.pubsub
	p.channelsAsked = true
	kv := r.conn.KV()
	r.a.Background(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		channels, err := kv.Channels(ctx, "*")
		return func() {
			if err != nil {
				p.err = err.Error()
				return
			}
			p.channels = channels
		}
	})
}

func (r *Tab) pubSubActions(c *ui.Context) {
	p := &r.pubsub
	pal := widgets.PaletteOf(c)
	if p.cancel != nil {
		ui.Text(c, widgets.Count(len(p.messages), "message")).FontSize(widgets.TextSmall).TextColor(pal.Muted)
	}
	if ui.Link(c, "Clear", "").FontSize(widgets.TextSmall).Clicked() {
		p.messages = nil
	}
}

func (r *Tab) pubSubView(c *ui.Context) {
	p := &r.pubsub
	th := c.Theme()
	pal := widgets.PaletteOf(c)
	if !p.channelsAsked {
		r.loadChannels()
	}
	ui.Row(c).Grow(1).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c).Grow(1).Children(func() {
			ui.Row(c).Padding(6, 10).Gap(6).AlignItems(ui.Center).Children(func() {
				if p.cancel != nil {
					ui.Text(c, "Listening to "+p.listening).FontSize(widgets.TextBody).SingleLine().Grow(1).Shrink(1)
					if widgets.MorphButton(c.Key("listen-run"), "Stop").Clicked() {
						p.cancel()
					}
					return
				}
				in := ui.TextInput(c, &p.listenIn).Placeholder("Channels or patterns, e.g. news orders.*").Font(widgets.MonoFont).FontSize(widgets.TextBody).Grow(1).Label("Channels to listen to")
				if widgets.Clicked(widgets.MorphButton(c.Key("listen-run"), "Listen"), widgets.When(strings.TrimSpace(p.listenIn) == "", "Type a channel or a pattern first")) || in.Submitted() {
					r.listen()
				}
			})
			if p.err != "" {
				ui.Text(c, p.err).TextColor(th.Danger).Padding(4, 12).Selectable()
			}
			p.list.FollowEnd = true
			ui.List(c, &p.list, len(p.messages), func(i int) {
				m := p.messages[i]
				ui.Row(c).Padding(1, 12).Gap(10).Children(func() {
					widgets.EventTime(c, m.At)
					channel := m.Channel
					if m.Pattern != "" {
						channel += " (" + m.Pattern + ")"
					}
					ui.Text(c, channel).Font(widgets.MonoFont).FontSize(widgets.TextSmall).TextColor(th.Accent).Width(200).SingleLine()
					ui.Text(c, widgets.OneLine(m.Message, 500)).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine().Grow(1).Shrink(1).Selectable()
				})
			}).Grow(1).Label("Messages")
			if r.conn.Config.ReadOnly {
				return
			}
			ui.Row(c).Padding(widgets.PadBarY, widgets.PadBarX).Gap(6).BorderWidth(1, 0, 0, 0).BorderColor(th.Border).Children(func() {
				ui.TextInput(c, &p.channel).Placeholder("Channel").Font(widgets.MonoFont).FontSize(widgets.TextBody).Width(180).Label("Channel to publish to")
				in := ui.TextInput(c, &p.message).Placeholder("Message").Font(widgets.MonoFont).FontSize(widgets.TextBody).Grow(1).Label("Message to publish")
				if widgets.Clicked(ui.Button(c, "Publish"), widgets.When(strings.TrimSpace(p.channel) == "", "Type a channel first")) || in.Submitted() {
					r.publish()
				}
			})
		})
		ui.Column(c).Width(240).BorderWidth(0, 0, 0, 1).BorderColor(th.Border).Children(func() {
			ui.Row(c).Padding(6, 10).Gap(6).Children(func() {
				ui.Text(c, "Channels listened to").FontSize(widgets.TextSmall).Bold().Grow(1)
				if ui.Link(c, "Refresh", "").FontSize(widgets.TextSmall).Clicked() {
					r.loadChannels()
				}
			})
			ui.List(c, &p.channelList, len(p.channels), func(i int) {
				ch := p.channels[i]
				row := widgets.RowButton(c, ch.Name, false)
				row.Children(func() {
					ui.Row(c).Gap(6).FillWidth().Children(func() {
						ui.Text(c, ch.Name).Font(widgets.MonoFont).FontSize(widgets.TextSmall).SingleLine().Grow(1).Shrink(1)
						ui.Text(c, fmt.Sprint(ch.Subscribers)).FontSize(widgets.TextMeta).TextColor(pal.Muted)
					})
				})
				if row.Clicked() {
					p.channel = ch.Name
				}
			}).Grow(1).Label("Channels listened to")
		})
	})
}
