package db

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"dgopher/internal/connectwait"
	"dgopher/internal/testutil/servers"

	"github.com/jackc/pgx/v5/pgproto3"
)

// warpgateApproval is the notice Warpgate sends as it waits for the user
// to approve the connection in a browser
// (warpgate-protocol-postgres/src/session.rs:95-117 at v0.32.0).
var warpgateApproval = pgproto3.NoticeResponse{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "WG001",
	Message: "Warpgate authentication: please open the following URL in your browser:",
	Detail:  "https://warpgate.example.com/@warpgate#/login/6b1f",
	Hint:    "Make sure you're seeing this security key: B 7 Q 2 K 9 X 4"}

// promptLog keeps the prompts a connect showed.
type promptLog struct {
	mu   sync.Mutex
	seen []ConnectPrompt
}

// ask shows every prompt, so it lifts the limits for a message, as the
// app's does.
func (l *promptLog) ask(ctx context.Context, p ConnectPrompt) ([]string, error) {
	connectwait.Lift(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, p)
	return nil, nil
}

func (l *promptLog) all() []ConnectPrompt {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.seen)
}

// A server that shows a message while it connects, as Warpgate's approval
// link, gets past the connect's limit, which showing the message lifts;
// one that shows none, or one the ask drops, as a plain warning, and
// waits as long fails at the limit.
func TestPostgresApprovalWaitsPastTheLimit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		notice  bool
		dropped bool
	}{{"approval", true, false}, {"silent", false, false}, {"dropped", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := &pgFake{wait: 1500 * time.Millisecond}
			if c.notice {
				f.notices = []pgproto3.NoticeResponse{warpgateApproval}
			}
			cfg := f.start(t)
			var l promptLog
			ctx, cancel := connectwait.Context(context.Background(), 700*time.Millisecond)
			defer cancel()
			ask := l.ask
			if c.dropped {
				ask = func(context.Context, ConnectPrompt) ([]string, error) { return nil, nil }
			}
			d, err := Open(WithConnectPrompts(ctx, ask), cfg, nil)
			if !c.notice || c.dropped {
				if err == nil || !errors.Is(err, context.DeadlineExceeded) && ClassifyConnectError(err) != ProblemTimeout {
					t.Fatalf("connected, or failed otherwise: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			d.Close()
			seen := l.all()
			if len(seen) != 1 || seen[0].Stage != StageServer || len(seen[0].Questions) != 0 {
				t.Fatalf("prompts %+v", seen)
			}
			want := "WARNING: Warpgate authentication: please open the following URL in your browser:\nDETAIL: https://warpgate.example.com/@warpgate#/login/6b1f\nHINT: Make sure"
			if !strings.HasPrefix(seen[0].Instruction, want) {
				t.Fatalf("instruction %q", seen[0].Instruction)
			}
		})
	}
}

// A session's notices, RAISE NOTICE's, are its messages, read with its
// statement's; none reaches the connect's prompts.
func TestIntegrationPostgresNoticesAreMessages(t *testing.T) {
	servers.Integration(t)
	ctx := context.Background()
	var l promptLog
	d, err := Open(WithConnectPrompts(ctx, l.ask), fixtureOf(t, Postgres).cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s, err := d.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Exec(ctx, "DO $$BEGIN RAISE NOTICE 'copied % rows', 3 USING HINT = 'none lost'; END$$"); err != nil {
		t.Fatal(err)
	}
	got := s.TakeMessages()
	if len(got) != 1 || got[0] != "NOTICE: copied 3 rows\nHINT: none lost" {
		t.Fatalf("messages %q", got)
	}
	if seen := l.all(); len(seen) != 0 {
		t.Fatalf("prompts %+v", seen)
	}
}
