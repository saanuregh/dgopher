// Package chat is a SQL editor's AI chat: a conversation with a coding
// agent's command line, Claude Code, Codex, pi or an ACP agent, through
// agent-cli-connector, beside the editor. Each message carries what the
// editor shows: its connection, the selection or the statement at the
// caret, its text and its last error. The agent has the app's tools, which
// read the connections and their schemas, and run reads only once the user
// allows each. Claude Code, Codex and pi have none of their own tools,
// settings, hooks, plugins or MCP servers (lockDown); an ACP agent keeps
// its own, which the user agrees to before it runs (acp.go). SQL it
// writes, the user puts in the editor.
package chat

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/redact"
	"dgopher/internal/ui/chart"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	"github.com/egoist/mygo/ui"
	agent "github.com/saanuregh/agent-cli-connector/bindings/go"
)

// Host is what a chat needs of the app.
type Host interface {
	host.Base
	// Connections are the app's connections, as the navigator lists them.
	Connections() []*connection.Conn
}

// Editor is the SQL editor a chat is about.
type Editor interface {
	Connection() *connection.Conn
	// EditorContext is what the editor shows now, which each message
	// carries.
	EditorContext() EditorContext
	// InsertSQL puts SQL in place of the selection, or at the caret, as
	// a change undo takes back. Nothing runs.
	InsertSQL(sql string)
	// ChartSQL puts a read in the editor, runs it there as the editor
	// runs what the user typed, and shows its rows as a chart drawn as
	// settings say; done is told of the rows, on the UI thread. It
	// returns why it does not, "" when it does.
	ChartSQL(sql string, settings chart.Settings, done func(ChartResult)) string
}

// ChartResult is what a chart in the editor drew: the rows' columns and
// the rows read, or why there are none.
type ChartResult struct {
	Columns []string
	Rows    [][]any
	Err     string
}

// EditorContext is what an editor shows: its file, its text, the
// selection or else the statement at the caret, with their lines
// counted from 1, and its last run's error.
type EditorContext struct {
	File, Database string
	Text           string
	Selection      string
	Statement      string
	// From and To are the lines of the selection, or of the statement.
	From, To  int
	LastError string
}

// Chat is an editor's chat.
type Chat struct {
	a Host
	// provider is the agent's name; ed the editor the chat is about; dir
	// where the agent works.
	provider *ui.Signal[string]
	ed       Editor
	dir      string
	// modelID and effort are those chosen, "" for the agent's default.
	modelID *ui.Signal[string]
	effort  *ui.Signal[agent.Effort]
	// resume is the session of an earlier run of the app that the next
	// start continues, "" for a new one.
	resume string
	// textSent is the editor's text as the last message carried it, nil
	// before one did in this session.
	textSent *string
	// instructions are the system prompt the session's next message
	// carries, "" once one did or where the agent took it as one.
	instructions string

	sess       *agent.Session
	hasSess    *ui.Signal[bool]
	sessCtx    context.Context
	sessCancel context.CancelFunc
	starting   *ui.Signal[bool]
	// gen counts the sessions started, by which the events of one
	// stopped are told from the next's.
	gen      int
	startErr *ui.Signal[string]
	closed   bool

	transcript agent.Transcript
	// rowsByKey and rows hold the visible conversation rows, updated in place
	// so streaming chunks do not remake mounted rows or the composer.
	rowsByKey  map[string]*transcriptRow
	rows       *ui.Signal[[]*transcriptRow]
	writingSig *ui.Signal[bool]
	// sent are the messages sent that the agent did not show back yet,
	// by their turn ID.
	sent []sentMessage
	// waiting are the messages typed before the session started.
	waiting []waitingMessage
	running *ui.Signal[bool]
	turnAt  time.Time
	input   *ui.Signal[string]
	// inputKey remounts the message field only when a prompt chip seeds text
	// so the caret lands at the end of the seeded prompt.
	inputKey *ui.Signal[uint64]
	// focusSeq and focusedSeq carry Focus() requests to the mounted message field.
	focusSeq   *ui.Signal[uint64]
	focusedSeq uint64
	field      ui.Element
	rootEl     ui.Element
	// OnHide hides the chat, nil where it cannot be.
	OnHide func()
	// fx is the chat's motion.
	fx     glow
	picker modelPicker
	// requests wait for the user: the agent's own asking to run a tool,
	// and the app's tools asking to run a read.
	requests *ui.Signal[[]*request]
	notices  *ui.Signal[[]notice]
	model    *ui.Signal[string]
	cost     *ui.Signal[float64]
	// expanded are the tool calls and reasoning shown in full, by item.
	expanded map[string]*ui.Signal[bool]
	// follow keeps the transcript scrolled to its end as it grows,
	// until the user scrolls up.
	scroll     *ui.ScrollState
	follow     bool
	lastLen    int
	contentVer *ui.Signal[uint64]
	// allowReads lets the app's read tool run reads on a connection
	// without asking again, by connection ID, for this chat.
	allowReads map[string]bool
	// connecting are the connections the user is asked to connect, by ID.
	connecting map[string]*connectAsk
	nextID     atomic.Int64
	// idPrefix starts the IDs of the chat's messages: its own, as a
	// conversation continued holds those of the chats before.
	idPrefix string

	// clientMu guards the chat's own client of the agent library, opened
	// off the UI thread and shared with no other chat; clientOpenedFor is
	// the provider it was opened for, and clientProvider that provider in
	// it. clientClosed is set as the chat closes, before its client does,
	// so that nothing opens or uses one after.
	clientMu        sync.Mutex
	client          *agent.Client
	clientOpenedFor ProviderInfo
	clientProvider  *agent.Provider
	clientClosed    atomic.Bool
	openClient      func(ctx context.Context, p ProviderInfo) (*agent.Client, string, error)

	// asking is a question about an ACP agent waiting for the user, and
	// adding the Add ACP Agent form, nil for none.
	asking *ui.Signal[*acpAsk]
	adding *ui.Signal[*acpForm]
}

// New is a chat about an editor with the agent of a provider, working in
// dir, with the model and effort last chosen for it.
func New(a Host, ed Editor, provider, dir string) *Chat {
	sessCtx, sessCancel := context.WithCancel(context.Background())
	t := &Chat{
		a:          a,
		ed:         ed,
		dir:        dir,
		provider:   ui.NewSignal(""),
		modelID:    ui.NewSignal(""),
		effort:     ui.NewSignal(agent.Effort("")),
		hasSess:    ui.NewSignal(false),
		sessCtx:    sessCtx,
		sessCancel: sessCancel,
		starting:   ui.NewSignal(false),
		startErr:   ui.NewSignal(""),
		rowsByKey:  map[string]*transcriptRow{},
		rows:       ui.NewSignalFunc[[]*transcriptRow](nil, slices.Equal),
		writingSig: ui.NewSignal(false),
		running:    ui.NewSignal(false),
		input:      ui.NewSignal(""),
		inputKey:   ui.NewSignal[uint64](0),
		focusSeq:   ui.NewSignal[uint64](0),
		fx:         newGlow(),
		picker:     newModelPicker(),
		requests:   ui.NewSignalFunc[[]*request](nil, slices.Equal),
		notices:    ui.NewSignalFunc[[]notice](nil, slices.Equal),
		model:      ui.NewSignal(""),
		cost:       ui.NewSignal(0.0),
		expanded:   map[string]*ui.Signal[bool]{},
		scroll:     ui.NewScrollState(),
		follow:     true,
		contentVer: ui.NewSignal[uint64](0),
		allowReads: map[string]bool{},
		connecting: map[string]*connectAsk{},
		idPrefix:   fmt.Sprintf("dgopher-%08x-", rand.Uint32()),
		openClient: OpenClient,
		asking:     ui.NewSignal[*acpAsk](nil),
		adding:     ui.NewSignal[*acpForm](nil),
	}
	t.setProvider(provider)
	go presetsOnPath() // for the agent menu, which would wait for it
	return t
}

// sessionCtx is the context for background work tied to the current chat
// session, cancelled on Restart and Close.
func (t *Chat) sessionCtx() context.Context {
	if t.sessCtx == nil {
		t.sessCtx, t.sessCancel = context.WithCancel(context.Background())
		if t.closed {
			t.sessCancel()
		}
	}
	return t.sessCtx
}

// resetSessionCtx cancels the current session context and, when active,
// creates a fresh one for the next session.
func (t *Chat) resetSessionCtx(active bool) {
	if t.sessCancel != nil {
		t.sessCancel()
	}
	t.sessCtx, t.sessCancel = context.WithCancel(context.Background())
	if !active {
		t.sessCancel()
	}
}

// setProvider takes an agent, with the model and effort last chosen for
// it.
func (t *Chat) setProvider(provider string) {
	s := t.a.Settings()
	t.provider.Set(provider)
	t.modelID.Set(s.ChatModels[provider])
	t.effort.Set(agent.Effort(s.ChatEfforts[provider]))
}

// conn is the editor's connection.
func (t *Chat) conn() *connection.Conn { return t.ed.Connection() }

// Focus has the message field take the keys.
func (t *Chat) Focus() { t.focusSeq.Set(t.focusSeq.Peek() + 1) }

// HasFocus reports whether keyboard focus is inside the chat panel.
func (t *Chat) HasFocus() bool { return t.rootEl.Valid() && t.rootEl.FocusWithin() }

func (t *Chat) focusInput() {
	if t.field.Valid() {
		t.field.Focus()
	}
}

// Provider is the agent's name.
func (t *Chat) Provider() string { return t.provider.Get() }

// SessionID is the agent's session, to continue in a later run of the
// app: the one running, else the one the chat is to continue; "" for
// none yet.
func (t *Chat) SessionID() string {
	if t.sess != nil {
		return t.sess.ID()
	}
	return t.resume
}

// Busy reports a reply being written.
func (t *Chat) Busy() bool { return t.running.Get() || t.starting.Get() }

// CloseReason says why closing the chat's editor asks first: a reply
// being written.
func (t *Chat) CloseReason() string {
	if t.running.Get() {
		return "The AI chat is still answering. Closing the editor stops it."
	}
	return ""
}

// Close stops the agent, and closes the chat's client.
func (t *Chat) Close() {
	t.closed = true
	t.gen++
	t.clientClosed.Store(true)
	t.resetSessionCtx(false)
	t.connecting = map[string]*connectAsk{}
	t.denyAll("the chat was closed")
	sess := t.sess
	t.setSess(nil)
	t.running.Set(false)
	t.starting.Set(false)
	go func() {
		defer host.RecoverBackground(t.a.Post, t.a.ShowReport, nil)
		if sess != nil {
			sess.Close()
		}
		t.closeClient()
	}()
}

// start starts the agent's session, then sends what was typed meanwhile.
func (t *Chat) start() {
	if t.sess != nil || t.starting.Peek() || t.closed {
		return
	}
	name := t.provider.Peek()
	info, err := t.agentFor(name)
	if err != nil {
		t.startErr.Set(startError(info, err, true))
		return
	}
	t.starting.Set(true)
	t.startErr.Set("")
	t.models() // for the effort menu, which shows once they come
	t.gen++
	gen := t.gen
	cfg := agent.Config{
		Cwd:                t.dir,
		ResumeID:           t.resume,
		Model:              t.modelID.Peek(),
		Effort:             t.effort.Peek(),
		AppendSystemPrompt: systemPromptFor(isACP(name)) + t.contextPrompt(),
		Title:              "DGopher chat",
	}
	lockDown(name, &cfg)
	tools := t.tools(gen)
	go func() {
		defer host.RecoverBackground(t.a.Post, t.a.ShowReport, func() {
			if gen == t.gen && !t.closed {
				t.starting.Set(false)
			}
		})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		p, err := t.agentProvider(ctx, info)
		var sess *agent.Session
		installed := true
		if err == nil {
			sess, err = p.Start(ctx, cfg, agent.WithTools(tools...))
			if err != nil {
				if st, checkErr := p.Check(ctx); checkErr == nil && !st.Installed {
					installed = false
				}
			}
		}
		t.a.Post(func() {
			if gen != t.gen || t.closed {
				if err == nil {
					host.Go(t.a.Post, t.a.ShowReport, func() { sess.Close() }) // a start the chat no longer waits for
				}
				return
			}
			t.starting.Set(false)
			if err != nil && installed && t.resume != "" {
				// The conversation went from the agent's store: a new one,
				// what was typed going to it.
				t.resume, t.textSent = "", nil
				t.addNotice("The earlier conversation could not be continued ("+redact.Secrets(err.Error())+"); this message starts a new one.", false)
				t.start()
				return
			}
			if err != nil {
				t.startErr.Set(startError(info, err, installed))
				return
			}
			t.setSess(sess)
			t.checkHostTools(sess.Capabilities())
			if isACP(name) && !sess.Capabilities().SystemPrompt && cfg.ResumeID == "" {
				t.instructions = cfg.AppendSystemPrompt // the first message carries it
			}
			// Events keeps only what comes after its first call: before the
			// first message, so that no reply goes unseen.
			go t.watch(sess, sess.Events(), gen)
			waiting := t.waiting
			t.waiting = nil
			for _, w := range waiting {
				t.sendNow(w.text)
			}
			t.syncTranscript()
		})
	}()
}

// watch hands the session's events to the UI thread, in order, until it
// ends.
func (t *Chat) watch(sess *agent.Session, events <-chan agent.Event, gen int) {
	defer host.RecoverBackground(t.a.Post, t.a.ShowReport, nil)
	for ev := range events {
		t.a.Post(func() {
			if gen == t.gen && !t.closed {
				t.apply(sess, ev)
			}
		})
	}
	t.a.Post(func() {
		if gen != t.gen || t.closed || t.sess != sess {
			return
		}
		t.setSess(nil)
		t.running.Set(false)
		t.textSent, t.instructions = nil, "" // a new session has had nothing; its start sets them
		if err := sess.Err(); err != nil && !t.closed {
			t.addNotice(t.providerLabel(t.provider.Peek())+" stopped: "+redact.Secrets(err.Error()), true)
		}
		t.denyAll("the agent stopped")
	})
}

// apply takes an event of the session sess.
func (t *Chat) apply(sess *agent.Session, ev agent.Event) {
	t.transcript.Apply(ev)
	switch p := ev.Payload.(type) {
	case agent.SessionStarted:
		t.model.Set(p.Info.Model)
	case agent.SessionUpdated:
		t.model.Set(p.Info.Model)
	case agent.TurnStarted:
		t.running.Set(true)
		t.turnAt = t.a.Now()
	case agent.TurnCompleted:
		t.running.Set(false)
		r := p.Result
		t.cost.Set(t.cost.Peek() + r.Usage.CostUSD)
		switch e := r.Error; {
		case e == nil:
			t.notify("Chat replied", "")
		case r.Status != agent.TurnStatusInterrupted && e.Kind != agent.ErrorKindInterrupted:
			msg := redact.Secrets(cmp.Or(e.Message, string(e.Kind)))
			t.addNotice(msg, true)
			t.notify("Chat failed", widgets.FirstLine(msg))
		}
		t.turnAt = time.Time{} // ended: a later event without its own start tells nothing
	case agent.ItemCompleted:
		if p.Item.Kind == agent.ItemKindUserMessage {
			t.sent = slices.DeleteFunc(t.sent, func(s sentMessage) bool { return s.id == p.Item.InputTurnID || s.text == p.Item.Text })
		}
	case agent.Notice:
		// On an ACP agent, the settings it ignores are the system prompt,
		// which the chat sends another way, and the title: nothing to say.
		if p.Code == "config_ignored" && t.isACP() {
			break
		}
		if p.Level != agent.NoticeLevelInfo {
			t.addNotice(redact.Secrets(p.Message), p.Level == agent.NoticeLevelError)
		}
	case agent.PermissionRequest:
		if t.hostToolCall(&p) {
			t.answer(&request{id: p.ID, perm: &p, sess: sess}, allow, "")
			break
		}
		// The agent's own tools are not the chat's (lockDown): what one
		// still asks is refused, unasked.
		t.addNotice("Refused: "+redact.Secrets(permissionTitle(&p))+". The chat uses DGopher's tools alone.", false)
		r := &request{id: p.ID, perm: &p, sess: sess}
		t.answer(r, deny, "DGopher's chat allows only DGopher's own tools; write the SQL instead, or use them.")
	case agent.UserInputRequest:
		t.addRequest(&request{id: p.ID, title: cmp.Or(p.Title, "A question"), question: &p, sess: sess})
		t.notify("Chat asks a question", "")
	case agent.ElicitationRequest:
		req := p
		t.refuseAgentRequest(sess, cmp.Or(req.Title, req.Message, req.Server, "an input request"), "DGopher's chat does not support elicitation forms.", func(ctx context.Context) { _ = req.Decline(ctx, sess) })
	case agent.NativeRequest:
		req := p
		t.refuseAgentRequest(sess, cmp.Or(req.Method, "a native request"), "DGopher's chat does not support native requests.", func(ctx context.Context) { _ = req.Fail(ctx, sess, -32601, "unsupported in DGopher chat") })
	case agent.RequestResolved:
		id := p.RequestID
		t.removeRequests(func(r *request) bool { return r.answer == nil && r.id == id })
	}
	t.syncTranscript()
}

// Send sends a message, starting the agent first when it has not.
func (t *Chat) Send(text string) {
	text = strings.TrimSpace(text)
	if text == "" || t.closed {
		return
	}
	text = t.withContext(text)
	t.follow = true
	if t.sess == nil {
		t.waiting = append(t.waiting, waitingMessage{id: t.nextID.Add(1), text: text})
		t.syncTranscript()
		t.start()
		return
	}
	t.sendNow(text)
}

// sendNow sends a message to the session started: while a reply is
// written, it waits for the reply's end.
func (t *Chat) sendNow(text string) {
	sess, gen := t.sess, t.gen
	id := t.idPrefix + strconv.FormatInt(t.nextID.Add(1), 10)
	instructions := t.instructions
	t.instructions = ""
	if instructions != "" {
		text = instructionsBlock(instructions) + text
	}
	t.sent = append(t.sent, sentMessage{id: id, text: text})
	t.syncTranscript()
	in := agent.Text(text)
	in.TurnID = id
	go func() {
		defer host.RecoverBackground(t.a.Post, t.a.ShowReport, nil)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if _, err := sess.Send(ctx, in); err != nil {
			t.a.Post(func() {
				if gen != t.gen || t.closed {
					return
				}
				t.sent = slices.DeleteFunc(t.sent, func(s sentMessage) bool { return s.id == id })
				t.addNotice("Not sent: "+redact.Secrets(err.Error()), true)
				t.textSent = nil // the agent did not get it
				if t.instructions == "" && t.sess == sess {
					t.instructions = instructions
				}
				t.syncTranscript()
			})
		}
	}()
}

// Stop interrupts the reply being written.
func (t *Chat) Stop() {
	sess := t.sess
	if sess == nil || !t.running.Peek() {
		return
	}
	t.denyAll("the user stopped the reply")
	t.goWithin(10*time.Second, func(ctx context.Context) { sess.Interrupt(ctx, "") })
}

// Restart ends the conversation and starts a new one, with the same
// agent, or another.
func (t *Chat) Restart(provider string) {
	if t.running.Peek() {
		t.Stop()
	}
	if sess := t.sess; sess != nil {
		host.Go(t.a.Post, t.a.ShowReport, func() { sess.Close() })
	}
	t.denyAll("the chat started over")
	t.setSess(nil)
	t.starting.Set(false)
	t.startErr.Set("")
	t.gen++
	t.resetSessionCtx(!t.closed)
	t.connecting = map[string]*connectAsk{}
	t.resume, t.textSent, t.instructions = "", nil, ""
	t.setProvider(provider)
	t.transcript.Reset()
	clear(t.expanded)
	t.sent, t.waiting = nil, nil
	t.clearNotices()
	t.model.Set("")
	t.cost.Set(0)
	t.running.Set(false)
	t.allowReads = map[string]bool{}
	t.syncTranscript()
}
