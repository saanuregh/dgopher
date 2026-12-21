package chat

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"dgopher/internal/redact"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
	agent "github.com/saanuregh/agent-cli-connector/bindings/go"
)

// transcriptRow is one visible row of the conversation, kept by its key so
// streaming chunks and status changes update its signals in place without
// remaking the row or the composer.
type transcriptRow struct {
	key    string
	kind   agent.ItemKind
	itemID string
	text   *ui.Signal[string]
	done   *ui.Signal[bool]
	status *ui.Signal[agent.ItemStatus]
	tool   *ui.Signal[*agent.ToolCall]
}

type sentMessage struct {
	id, text string
}

type notice struct {
	id   int64
	text string
	err  bool
}

type waitingMessage struct {
	id   int64
	text string
}

// syncTranscript reconciles the visible transcript rows (transcript items,
// optimistic sent messages, and waiting messages) into t.rows without
// replacing existing row pointers whose key and kind are unchanged.
func (t *Chat) syncTranscript() {
	items := t.transcript.Items()
	var next []*transcriptRow
	seen := make(map[string]bool, len(items)+len(t.sent)+len(t.waiting))
	userKeys := map[string]bool{}

	upsert := func(key string, kind agent.ItemKind, itemID, text string, status agent.ItemStatus, tool *agent.ToolCall) {
		seen[key] = true
		done := status != agent.ItemStatusInProgress
		if kind == agent.ItemKindToolCall && tool == nil {
			tool = &agent.ToolCall{Name: "tool"}
		}
		row := t.rowsByKey[key]
		if row == nil || row.kind != kind {
			row = &transcriptRow{
				key:    key,
				kind:   kind,
				itemID: itemID,
				text:   ui.NewSignal(text),
				done:   ui.NewSignal(done),
				status: ui.NewSignal(status),
				tool:   ui.NewSignalFunc(tool, toolCallEqual),
			}
			t.rowsByKey[key] = row
		} else {
			row.itemID = itemID
			row.text.Set(text)
			row.done.Set(done)
			row.status.Set(status)
			if kind == agent.ItemKindToolCall {
				row.tool.Set(tool)
			}
		}
		next = append(next, row)
	}

	for _, it := range items {
		if it.SubagentID != "" {
			continue // a subagent's work shows as its task's call
		}
		if it.Kind == agent.ItemKindUserMessage {
			if !it.Synthetic {
				// Keyed as it was sent, so that it stays in place as the
				// agent shows it back; by its item where an earlier chat's
				// conversation holds the same ID twice.
				key := "msg-" + cmp.Or(it.InputTurnID, it.ID)
				if userKeys[key] {
					key = "item-" + it.ID
				}
				userKeys[key] = true
				upsert(key, it.Kind, it.ID, it.Text, it.Status, nil)
			}
			continue
		}
		upsert("item-"+it.ID, it.Kind, it.ID, it.Text, it.Status, it.Tool)
	}
	for _, s := range t.sent {
		// Shown back by the agent, it is the transcript's.
		key := "msg-" + s.id
		if !userKeys[key] {
			userKeys[key] = true
			upsert(key, agent.ItemKindUserMessage, "", s.text, agent.ItemStatusCompleted, nil)
		}
	}
	for _, w := range t.waiting {
		key := "wait-" + cmp.Or(w.key(), "0")
		upsert(key, agent.ItemKindUserMessage, "", w.text, agent.ItemStatusCompleted, nil)
	}
	for k := range t.rowsByKey {
		if !seen[k] {
			delete(t.rowsByKey, k)
		}
	}
	t.rows.Set(next)
	writing := false
	if len(items) > 0 {
		last := items[len(items)-1]
		writing = last.Status == agent.ItemStatusInProgress && (last.Kind == agent.ItemKindAssistantMessage || last.Kind == agent.ItemKindToolCall)
	}
	t.writingSig.Set(writing)
	t.noteContentLen(items)
}

func (w waitingMessage) key() string {
	return stringInt64(w.id)
}

func stringInt64(n int64) string {
	var buf [20]byte
	i := len(buf)
	if n == 0 {
		return "0"
	}
	u := uint64(n)
	for u > 0 {
		i--
		buf[i] = byte('0' + u%10)
		u /= 10
	}
	return string(buf[i:])
}

func (t *Chat) noteContentLen(items []agent.Item) {
	n := len(t.requests.Peek())
	for _, it := range items {
		n += len(it.Text) + 1
		if it.Tool != nil {
			n += len(it.Tool.Output)
		}
	}
	n += len(t.sent) + len(t.waiting) + len(t.notices.Peek())
	if n != t.lastLen {
		t.lastLen = n
		t.contentVer.Set(t.contentVer.Peek() + 1)
	}
}

func (t *Chat) bumpContent() {
	t.noteContentLen(t.transcript.Items())
}

func toolCallEqual(a, b *agent.ToolCall) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Name == b.Name &&
		a.DisplayName == b.DisplayName &&
		a.Kind == b.Kind &&
		a.Output == b.Output &&
		a.IsError == b.IsError &&
		a.Command == b.Command &&
		a.Path == b.Path &&
		a.Query == b.Query &&
		a.URL == b.URL &&
		bytes.Equal(a.Input, b.Input) &&
		reflect.DeepEqual(a.Changes, b.Changes)
}

// expandedSig returns the reactive expansion signal for item ID.
func (t *Chat) expandedSig(id string) *ui.Signal[bool] {
	sig := t.expanded[id]
	if sig == nil {
		sig = ui.NewSignal(false)
		t.expanded[id] = sig
	}
	return sig
}

// firstPrompt returns the first pending request that asks to allow or deny
// (not a multiple-choice question), or nil.
func (t *Chat) firstPrompt() *request {
	reqs := t.requests.Peek()
	if i := slices.IndexFunc(reqs, func(r *request) bool { return r.question == nil }); i >= 0 {
		return reqs[i]
	}
	return nil
}

func (t *Chat) addRequest(r *request) {
	next := append(slices.Clone(t.requests.Peek()), r)
	t.requests.Set(next)
	t.bumpContent()
}

func (t *Chat) removeRequest(r *request) {
	t.removeRequests(func(o *request) bool { return o == r })
}

func (t *Chat) removeRequests(match func(*request) bool) {
	cur := t.requests.Peek()
	if !slices.ContainsFunc(cur, match) {
		return
	}
	next := slices.DeleteFunc(slices.Clone(cur), match)
	t.requests.Set(next)
	t.bumpContent()
}

func (t *Chat) addNotice(text string, isErr bool) {
	next := append(slices.Clone(t.notices.Peek()), notice{id: t.nextID.Add(1), text: text, err: isErr})
	t.notices.Set(next)
	t.bumpContent()
}

func (t *Chat) clearNotices() {
	if len(t.notices.Peek()) == 0 {
		return
	}
	t.notices.Set(nil)
	t.bumpContent()
}

func (t *Chat) setSess(sess *agent.Session) {
	t.sess = sess
	t.hasSess.Set(sess != nil)
}

func (t *Chat) thinkingSeconds(now time.Time) int {
	if t.turnAt.IsZero() {
		return 0
	}
	return max(0, int(now.Sub(t.turnAt).Seconds()))
}

func clip(s string) string { return widgets.TextStart(s, maxToolOutput) }

// toolName is a tool call's name as the chat shows it, without the MCP
// server's prefix.
func toolName(call *agent.ToolCall) string {
	name := call.Name
	if call.DisplayName != "" {
		name = call.DisplayName
	}
	if rest, ok := strings.CutPrefix(name, "mcp__"); ok {
		if i := strings.Index(rest, "__"); i >= 0 {
			name = rest[i+2:]
		}
	}
	return name
}

// toolSummary is what a tool call acts on, on a line.
func toolSummary(call *agent.ToolCall) string {
	switch {
	case call.Command != "":
		return call.Command
	case call.Path != "":
		return call.Path
	case call.Query != "":
		return call.Query
	case call.URL != "":
		return call.URL
	case len(call.Changes) > 0:
		return call.Changes[0].Path
	}
	return widgets.OneLine(argsSummary(call.Input), 160)
}

// argsSummary is a call's arguments as their values, as `orders · main`
// for {"table":"orders","schema":"main"}, in the order given; its JSON
// as it is where it is not an object of plain values.
func argsSummary(input json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(input))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return string(input)
	}
	var parts []string
	for dec.More() {
		if _, err := dec.Token(); err != nil { // the key
			return string(input)
		}
		var v any
		if err := dec.Decode(&v); err != nil {
			return string(input)
		}
		switch v := v.(type) {
		case string:
			if v != "" {
				parts = append(parts, v)
			}
		case float64, bool:
			parts = append(parts, fmt.Sprint(v))
		case []any:
			var items []string
			for _, it := range v {
				items = append(items, fmt.Sprint(it))
			}
			parts = append(parts, strings.Join(items, ", "))
		default:
			return string(input)
		}
	}
	return strings.Join(parts, " · ")
}

func toolIcon(k agent.ToolKind) *ui.SVG {
	switch k {
	case agent.ToolKindShell:
		return widgets.IconTerminal
	case agent.ToolKindRead:
		return widgets.IconFile
	case agent.ToolKindEdit:
		return widgets.IconPencil
	case agent.ToolKindSearch, agent.ToolKindWeb:
		return widgets.IconSearch
	case agent.ToolKindHost, agent.ToolKindMcp:
		return widgets.IconDatabase
	}
	return widgets.IconCode
}

// historyItems is how much of an earlier conversation shows again.
const historyItems = 400

// Resume has the chat continue an earlier run's session: its messages
// show again now, read from the agent's store; the agent starts with the
// next message.
func (t *Chat) Resume(session string) {
	if session == "" || t.sess != nil || t.starting.Peek() {
		return
	}
	info, err := t.agentFor(t.provider.Peek())
	if err != nil {
		return // the agent may not run, so the conversation does not show
	}
	t.resume = session
	gen := t.gen
	go func() {
		defer host.RecoverBackground(t.a.Post, t.a.ShowReport, nil)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		p, err := t.agentProvider(ctx, info)
		var items []agent.Item
		if err == nil {
			items, err = p.ReadHistory(ctx, session, agent.ReadHistoryOptions{Cwd: t.dir, Limit: historyItems})
		}
		if errors.Is(err, agent.ErrUnsupported) {
			return
		}
		t.a.Post(func() {
			if gen != t.gen || t.closed || !t.transcriptEmptyPeek() {
				return // started over, or written in, meanwhile
			}
			if err != nil {
				t.addNotice("The earlier conversation did not show: "+redact.Secrets(err.Error()), false)
				return
			}
			t.Load(items)
		})
	}()
}

// Load shows a conversation in place of the chat's, as one resumed
// shows.
func (t *Chat) Load(items []agent.Item) {
	t.transcript.Load(items)
	t.syncTranscript()
}
