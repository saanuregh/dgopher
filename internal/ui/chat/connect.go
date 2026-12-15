package chat

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"dgopher/internal/connection"
	"dgopher/internal/ui/host"
)

// connectAsk is the user's answer to connecting a connection the agent's
// tools need, which every call waiting for it shares: done closes once it
// connected, or err says why not.
type connectAsk struct {
	done chan struct{}
	err  error
}

// connectWait is how long a connection the user agreed to may take to
// open, its password asked included.
const connectWait = 2 * time.Minute

// askToConnect asks the user to connect cn, once for every call that
// needs it meanwhile, and waits for it to connect.
func (t *Chat) askToConnect(ctx context.Context, cn *connection.Conn) error {
	ask, err := onMainTool(t, ctx, func() *connectAsk {
		if ask := t.connecting[cn.Config.ID]; ask != nil {
			return ask
		}
		r := &request{
			id:      fmt.Sprintf("connect-%d", t.nextID.Add(1)),
			title:   "Connect to " + cn.Config.Name + "?",
			detail:  providerLabel(t.provider) + " needs " + cn.Config.Name + " (" + cn.Config.Env.Label() + ") to answer: its tables, and the reads you allow. DGopher connects as it always does, asking for a password where it needs one.",
			connect: true,
			answer:  make(chan decision, 1),
		}
		ask := &connectAsk{done: make(chan struct{})}
		t.connecting[cn.Config.ID] = ask
		t.requests = append(t.requests, r)
		// Tie the shared prompt/connect watcher to the session context rather
		// than the first caller's ctx so cancelling one caller does not abort
		// others waiting on the same connection.
		go t.connectAnswered(t.sessionCtx(), cn, cn.Config.Name, r, ask)
		return ask
	})
	if err != nil {
		return err
	}
	select {
	case <-ask.done:
		return ask.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// connectAnswered takes the user's answer to connecting, connects, and
// waits until the connection opens or fails.
func (t *Chat) connectAnswered(ctx context.Context, cn *connection.Conn, connName string, r *request, ask *connectAsk) {
	var finishOnce sync.Once
	finish := func(err error) {
		finishOnce.Do(func() {
			t.a.Post(func() {
				ask.err = err
				if t.connecting[cn.Config.ID] == ask {
					delete(t.connecting, cn.Config.ID)
				}
				close(ask.done)
			})
		})
	}
	defer host.RecoverBackground(t.a.Post, t.a.ShowReport, func() {
		finishOnce.Do(func() {
			ask.err = errors.New("connecting stopped on an internal error")
			if t.connecting[cn.Config.ID] == ask {
				delete(t.connecting, cn.Config.ID)
			}
			close(ask.done)
		})
	})
	select {
	case d := <-r.answer:
		if d == deny {
			finish(fmt.Errorf("%s is not connected: the user chose not to connect it now", connName))
			return
		}
	case <-ctx.Done():
		t.a.Post(func() { t.answer(r, deny, "") })
		finish(ctx.Err())
		return
	}
	if _, err := onMain(ctx, t.a.Post, func() struct{} {
		if ctx.Err() == nil && !t.closed {
			t.a.Connect(cn, nil)
		}
		return struct{}{}
	}); err != nil {
		finish(err)
		return
	}
	type state struct {
		status connection.Status
		err    string
		name   string
	}
	// Idle while a prompt asks for its password or its destination: it
	// is waited for.
	deadline := time.Now().Add(connectWait)
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for time.Now().Before(deadline) {
		st, err := onMain(ctx, t.a.Post, func() state { return state{cn.Status, cn.Err, cn.Config.Name} })
		switch {
		case err != nil:
			finish(err)
			return
		case st.status == connection.StatusConnected:
			finish(nil)
			return
		case st.status == connection.StatusFailed:
			finish(fmt.Errorf("%s did not connect: %s", st.name, st.err))
			return
		}
		if timer == nil {
			timer = time.NewTimer(150 * time.Millisecond)
		} else {
			timer.Reset(150 * time.Millisecond)
		}
		select {
		case <-timer.C:
		case <-ctx.Done():
			finish(ctx.Err())
			return
		}
	}
	finish(fmt.Errorf("%s had not connected after %s", connName, connectWait))
}
