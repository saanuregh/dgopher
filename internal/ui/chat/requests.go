package chat

import (
	"cmp"
	"context"
	"slices"
	"time"

	"dgopher/internal/redact"
	"dgopher/internal/ui/host"
	"dgopher/internal/ui/widgets"
	agent "github.com/saanuregh/agent-cli-connector/bindings/go"
)

// request is something the user answers in the chat: a tool the agent
// asks to run, a question it asks, or a read the app's tool asks to run.
type request struct {
	id     string
	title  string
	detail string
	sql    string
	conn   string
	// connName names conn for the card.
	connName string
	// perm is the agent's request; question its question, both of sess;
	// answer the app's tool's, which waits for a decision.
	perm     *agent.PermissionRequest
	question *agent.UserInputRequest
	sess     *agent.Session
	answer   chan decision
	// always offers to allow reads of the connection for the rest of the
	// chat; connect asks to connect a connection, not to run something.
	always  bool
	connect bool
}

type decision int

const (
	deny decision = iota
	allow
	allowAlways
)

// denyAll answers every request waiting with a refusal.
func (t *Chat) denyAll(why string) {
	for _, r := range slices.Clone(t.requests.Peek()) { // answer takes each out
		t.answer(r, deny, why)
	}
	if len(t.requests.Peek()) > 0 {
		t.requests.Set(nil)
		t.bumpContent()
	}
}

// notify tells of the turn begun at turnAt, naming the agent and the
// editor's tab but nothing the agent or the user wrote. A turn never seen
// to start tells nothing.
func (t *Chat) notify(title, detail string) {
	if t.turnAt.IsZero() {
		return
	}
	n := host.Notice{Started: t.turnAt, Title: title, Body: t.providerLabel(t.provider.Peek())}
	if tab, ok := t.ed.(widgets.Tab); ok {
		n.Tab, n.Body = tab, n.Body+" · "+tab.Title()
	}
	if detail != "" {
		n.Body += "\n" + detail
	}
	t.a.Notify(n)
}

// permissionTitle is what a request of the agent asks, on a line.
func permissionTitle(r *agent.PermissionRequest) string {
	switch {
	case r.Title != "":
		return r.Title
	case r.Kind == agent.PermissionKindCommand && r.Command != "":
		return "Run a command"
	case r.Kind == agent.PermissionKindFileChange:
		return "Change files"
	case r.Kind == agent.PermissionKindPlanApproval:
		return "Approve the plan"
	case r.ToolName != "":
		return "Use " + r.ToolName
	}
	return "Allow an action"
}

// answer answers a request: the agent's, or the app's tool's.
func (t *Chat) answer(r *request, d decision, why string) {
	t.removeRequest(r)
	switch {
	case r.answer != nil:
		select {
		case r.answer <- d:
		default:
		}
	case r.perm != nil:
		perm, sess := r.perm, r.sess
		t.goWithin(30*time.Second, func(ctx context.Context) {
			switch d {
			case allow:
				perm.Allow(ctx, sess)
			case allowAlways:
				perm.Respond(ctx, sess, agent.PermissionResponse{Decision: agent.PermissionDecisionAllowSession})
			default:
				perm.Deny(ctx, sess, cmp.Or(why, "The user refused."))
			}
		})
	case r.question != nil:
		q, sess := r.question, r.sess
		t.goWithin(30*time.Second, func(ctx context.Context) { q.Respond(ctx, sess, agent.UserInputResponse{Cancelled: true}) })
	}
}

// answerQuestion answers the agent's question with an option.
func (t *Chat) answerQuestion(r *request, q agent.Question, label string) {
	t.removeRequest(r)
	ui, sess := r.question, r.sess
	t.goWithin(30*time.Second, func(ctx context.Context) { ui.Answer(ctx, sess, map[string][]string{q.ID: {label}}) })
}

func (t *Chat) refuseAgentRequest(sess *agent.Session, what, why string, reply func(context.Context)) {
	t.addNotice("Refused: "+widgets.FirstLine(redact.Secrets(what))+". "+why, false)
	if sess != nil {
		t.goWithin(30*time.Second, reply)
	}
}

// goWithin runs f off the UI thread, its context ending after timeout.
func (t *Chat) goWithin(timeout time.Duration, f func(ctx context.Context)) {
	go func() {
		defer host.RecoverBackground(t.a.Post, t.a.ShowReport, nil)
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		f(ctx)
	}()
}
