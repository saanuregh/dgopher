// Package chat is a SQL editor's AI chat: a conversation with a coding
// agent's command line, Claude Code, Codex or pi, through agent-cli-connector,
// beside the editor. Each message carries what the editor shows: its
// connection, the selection or the statement at the caret, its text and
// its last error. The agent has none of its own tools, settings, hooks,
// plugins or MCP servers (lockDown): only the app's, which read the
// connections and their schemas, and run reads only once the user allows
// each. SQL it writes, the user puts in the editor.
package chat

import (
	"cmp"
	"context"
	"errors"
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
	// by their client ID.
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
	// the provider it was opened for, and clientProviderName that
	// provider's name in it. clientClosed is set as the chat closes, before
	// its client does, so that nothing opens or uses one after.
	clientMu           sync.Mutex
	client             *agent.Client
	clientOpenedFor    string
	clientProviderName string
	clientClosed       atomic.Bool
	openClient         func(ctx context.Context, provider string) (*agent.Client, string, error)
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
	}
	t.setProvider(provider)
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

// historyItems is how much of an earlier conversation shows again.
const historyItems = 400

// Resume has the chat continue an earlier run's session: its messages
// show again now, read from the agent's store; the agent starts with the
// next message.
func (t *Chat) Resume(session string) {
	if session == "" || t.sess != nil || t.starting.Peek() {
		return
	}
	t.resume = session
	gen, name := t.gen, t.provider.Peek()
	go func() {
		defer host.RecoverBackground(t.a.Post, t.a.ShowReport, nil)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		client, providerName, err := t.agentClient(ctx, name)
		var items []agent.Item
		if err == nil {
			items, err = client.ReadHistory(ctx, providerName, session, agent.ReadHistoryOptions{Cwd: t.dir, Limit: historyItems})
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

// systemPrompt tells the agent where it is and what the app's tools do.
const systemPrompt = `You are the assistant inside a SQL editor of DGopher, a desktop database client. The user asks about the SQL in the editor, its connection's data, and SQL to write.
You cannot read or change files, or run commands: your only tools are DGopher's, below.
Each user message begins with an <editor> block: the editor's connection, its file, the selection or else the statement at the caret with its lines, the editor's text, and the last run's error. It is what the user sees now; "this", "the query" and "the error" refer to it. Where it says the editor's text is as in the last message, it is the text the last block gave. Do not repeat the block back.
A connection listed with noRowsToAgent keeps its data from you: run_read_query refuses it, and a chart of it tells you its columns and count only. Help from the schema, and write SQL for the user to run.
When a tool needs a connection that is not open, DGopher asks the user to connect it, and the tool goes on once it is; if the user does not, answer without it.
DGopher's own tools: list_connections, list_tables and describe_table read the connections and their schemas; run_read_query runs one read-only statement once the user allows it, on a connection that is not production, and returns at most a few hundred rows. Without a connection named, they use the editor's. chart_in_editor charts a read in the editor itself, once the user allows it: use it when the user asks for a chart or a plot, aggregating in SQL so that the chart has few rows.
Write SQL in fenced sql code blocks, one statement or script per block, for the editor's connection: the user inserts a block in the editor with a click, and runs it there. Never run statements that change data or schema yourself. Do not ask for passwords: DGopher keeps them.`

// start starts the agent's session, then sends what was typed meanwhile.
func (t *Chat) start() {
	if t.sess != nil || t.starting.Peek() || t.closed {
		return
	}
	t.starting.Set(true)
	t.startErr.Set("")
	t.models() // for the effort menu, which shows once they come
	t.gen++
	gen := t.gen
	name := t.provider.Peek()
	cfg := agent.Config{
		Cwd:                t.dir,
		ResumeID:           t.resume,
		Model:              t.modelID.Peek(),
		Effort:             t.effort.Peek(),
		AppendSystemPrompt: systemPrompt + t.contextPrompt(),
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
		client, providerName, err := t.agentClient(ctx, name)
		var sess *agent.Session
		installed := true
		if err == nil {
			sess, err = client.Start(ctx, providerName, cfg, agent.WithTools(tools...))
			if err != nil {
				if st, checkErr := client.Check(ctx, providerName); checkErr == nil && !st.Installed {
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
				t.startErr.Set(startError(t.provider.Peek(), err, installed))
				return
			}
			t.setSess(sess)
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

// contextPrompt names the editor's connection.
func (t *Chat) contextPrompt() string {
	cn := t.conn()
	if cn == nil {
		return ""
	}
	cfg := cn.Config
	return fmt.Sprintf("\nThe editor is on the connection %q (%s, %s).", cfg.Name, cfg.Engine.Label(), cfg.Env.Label())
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
		t.textSent = nil // a new session has had nothing
		if err := sess.Err(); err != nil && !t.closed {
			t.addNotice(providerLabel(t.provider.Peek())+" stopped: "+redact.Secrets(err.Error()), true)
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
			t.sent = slices.DeleteFunc(t.sent, func(s sentMessage) bool { return s.id == p.Item.ClientID || s.text == p.Item.Text })
		}
	case agent.Notice:
		if p.Level != agent.NoticeLevelInfo {
			t.addNotice(redact.Secrets(p.Message), p.Level == agent.NoticeLevelError)
		}
	case agent.PermissionRequest:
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
	case agent.DialogRequest:
		req := p
		t.refuseAgentRequest(sess, cmp.Or(req.Kind, "a dialog"), "DGopher's chat does not support agent dialogs.", func(ctx context.Context) { _ = req.Cancel(ctx, sess) })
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
	t.sent = append(t.sent, sentMessage{id: id, text: text})
	t.syncTranscript()
	in := agent.Text(text)
	in.ClientID = id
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
	t.goWithin(10*time.Second, func(ctx context.Context) { sess.Interrupt(ctx) })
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
	t.resume, t.textSent = "", nil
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
