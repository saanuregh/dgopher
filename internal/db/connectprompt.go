package db

import (
	"context"

	"dgopher/internal/connectwait"
)

// A ConnectPrompt is what a server shows while a connection opens: a
// message, as a gateway's approval link (no Questions), or questions to
// answer, as an SSH server's keyboard-interactive round. Its text is the
// server's, shown as data.
type ConnectPrompt struct {
	Stage       ConnectStage
	Name        string // as Warpgate's "Warpgate authentication"; may be ""
	Instruction string
	Questions   []PromptQuestion
	// FailureReason marks a message that says why the connect is about to
	// fail, as Teleport refusing a one-time code: the failure keeps it.
	FailureReason bool
}

// PromptQuestion is a question of a ConnectPrompt; Echo is false for one
// whose answer is hidden as typed, as a password.
type PromptQuestion struct {
	Text string
	Echo bool
}

// AskFunc shows a ConnectPrompt and returns its answers, one per
// question; for a message it returns at once, and lifts the connect's
// time limits (connectwait) when it shows it: a message it drops, as a
// plain warning, keeps them. An error stops the connect.
type AskFunc func(context.Context, ConnectPrompt) ([]string, error)

type promptKey struct{}

// WithConnectPrompts returns a context under which OpenStore, Open,
// OpenRedis and OpenMongo show what the server asks with ask. ask is
// called on the connecting goroutine, and may be called again after the
// store opened, for a new connection of its pool. A nil ask shows
// nothing.
func WithConnectPrompts(ctx context.Context, ask AskFunc) context.Context {
	if ask == nil {
		return ctx
	}
	return context.WithValue(ctx, promptKey{}, ask)
}

// ConnectPrompts is ctx's AskFunc (WithConnectPrompts), nil for none.
func ConnectPrompts(ctx context.Context) AskFunc {
	ask, _ := ctx.Value(promptKey{}).(AskFunc)
	return ask
}

// connectPrompt shows p with ask, first lifting the connect's time
// limits (connectwait) for a question: the user may take minutes to
// answer. ask lifts them for a message it shows.
func connectPrompt(ctx context.Context, ask AskFunc, p ConnectPrompt) ([]string, error) {
	if len(p.Questions) > 0 {
		connectwait.Lift(ctx)
	}
	return ask(ctx, p)
}
